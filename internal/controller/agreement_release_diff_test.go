package controller

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry"
	"gorm.io/gorm"
)

// 协议版本只读对比的接口层（D04 / B1）。
//
// 为什么这层要单独测：service 层已有 9 条纯函数用例钉住 diff 语义，但
// 「接口能不能真的从库里取到两个版本、参数错了会不会 500、缺版本是不是 404」
// 是另一回事。**实现层与接线层是两个作用域** —— 只测纯函数会漏掉
// 「接口压根没查询正文」这种缺陷。

func newAgreementDiffTestRouter(t *testing.T) (*gin.Engine, *gorm.DB) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := registry.EnsureAgreementSchema(db); err != nil {
		t.Fatal(err)
	}
	// agreementAdmin 包装器会在事务里写审计日志到 logs 表。
	// 不建这张表，事务会因 SQL 错误回滚，接口返回一个看不出原因的 503
	// （实测踩过：body 只有 code=unavailable，只有日志里看得到 no such table）。
	if err := db.AutoMigrate(&entity.Log{}); err != nil {
		t.Fatal(err)
	}
	previous := agreementDB
	agreementDB = func() *gorm.DB { return db }
	t.Cleanup(func() { agreementDB = previous })

	gin.SetMode(gin.TestMode)
	r := gin.New()
	// agreementAdmin 内部会调 requireAdmin，而它从 gin context 取 "user"。
	// 这里注入一个管理员；鉴权本身由既有用例覆盖，本文件只测对比逻辑。
	r.Use(func(c *gin.Context) {
		c.Set("user", &entity.User{ID: 9, Username: "diff-test-admin", Role: "admin"})
		c.Next()
	})
	r.GET("/api/admin/agreements/releases/diff", AgreementReleaseDiff)
	return r, db
}

// seedAgreementRelease 直接落一行发布版本 —— 不走 Publish 流程，
// 因为本条测的是「读两个已保存版本做对比」，不是发布逻辑。
func seedAgreementRelease(t *testing.T, db *gorm.DB, id int64, version, body string) {
	t.Helper()
	row := entity.AgreementRelease{
		ID: id, DraftID: id, Revision: 1, Version: version,
		Summary: "synthetic", Body: body, PublishedAt: time.Now(),
	}
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
}

// agreementDiffResponse 是接口的响应形状。
//
// 注意：agreementAdmin 用 `c.JSON(200, out)` 直接回，**没有 data 外层** ——
// 与既有的 /releases、/records 一致。写成 data 嵌套会得到全是零值的断言。
type agreementDiffResponse struct {
	From struct {
		ID      int64  `json:"id"`
		Version string `json:"version"`
	} `json:"from"`
	To struct {
		ID      int64  `json:"id"`
		Version string `json:"version"`
	} `json:"to"`
	Changes []struct {
		Kind    string `json:"kind"`
		NewLine int    `json:"new_line"`
		Text    string `json:"text"`
	} `json:"changes"`
	Added   int `json:"added"`
	Removed int `json:"removed"`
}

func decodeAgreementDiff(t *testing.T, raw []byte) agreementDiffResponse {
	t.Helper()
	var body agreementDiffResponse
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("decode: %v (%s)", err, string(raw))
	}
	return body
}

// 正常对比：两个都存在的版本 → 200，且 changes 反映真实差异。
func TestAgreementReleaseDiffReturnsChanges(t *testing.T) {
	r, db := newAgreementDiffTestRouter(t)
	seedAgreementRelease(t, db, 1, "v1.0", "第一段。\n第二段。")
	seedAgreementRelease(t, db, 2, "v1.1", "第一段。\n第二段。\n第三段：新增。")

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/admin/agreements/releases/diff?from=1&to=2", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
	body := decodeAgreementDiff(t, w.Body.Bytes())

	// 版本标识必须原样带出：管理员要确认「我比的是这两个版本」。
	if body.From.Version != "v1.0" || body.To.Version != "v1.1" {
		t.Fatalf("from/to version = %q/%q, want v1.0/v1.1", body.From.Version, body.To.Version)
	}
	if body.Added != 1 || body.Removed != 0 {
		t.Fatalf("added/removed = %d/%d, want 1/0", body.Added, body.Removed)
	}
	if len(body.Changes) != 1 || body.Changes[0].NewLine != 3 {
		t.Fatalf("changes = %+v, want one added line at 3", body.Changes)
	}
	if body.Changes[0].Kind != "added" {
		t.Fatalf("kind = %q, want added", body.Changes[0].Kind)
	}
}

// 参数缺失或非法 → 400，不能落到 500，也不能默认比「最新两个」。
//
// 最后那条很重要：默认行为会让管理员以为自己在看 A/B，实际看的是别的两版。
func TestAgreementReleaseDiffRejectsBadParams(t *testing.T) {
	r, db := newAgreementDiffTestRouter(t)
	seedAgreementRelease(t, db, 1, "v1.0", "正文。")

	for _, query := range []string{
		"",               // 两个都没给
		"?from=1",        // 缺 to
		"?to=1",          // 缺 from
		"?from=abc&to=1", // 非数字
		"?from=0&to=1",   // 0 不是有效 id
		"?from=1&to=-2",  // 负数
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/admin/agreements/releases/diff"+query, nil))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("query %q got %d, want 400: %s", query, w.Code, w.Body.String())
		}
	}
}

// 版本不存在 → 404，且不能是 503。
//
// 只说「找不到」会让管理员在两版之间反复猜，但至少不能把「版本不存在」
// 报成「服务不可用」——那会让他去查数据库状态。
func TestAgreementReleaseDiffReturns404ForMissingRelease(t *testing.T) {
	r, db := newAgreementDiffTestRouter(t)
	seedAgreementRelease(t, db, 1, "v1.0", "正文。")

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/admin/agreements/releases/diff?from=1&to=99", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404: %s", w.Code, w.Body.String())
	}
}

// 同一个版本比自己 → 200 且零变更（管理员手滑点两次不该报错）。
func TestAgreementReleaseDiffSameVersionHasNoChanges(t *testing.T) {
	r, db := newAgreementDiffTestRouter(t)
	seedAgreementRelease(t, db, 1, "v1.0", "第一段。\n第二段。")

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/admin/agreements/releases/diff?from=1&to=1", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
	var raw struct {
		Changes json.RawMessage `json:"changes"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
		t.Fatalf("decode: %v", err)
	}
	// changes 必须是 [] 而不是 null：前端对 null 做 .map 会炸。
	if string(raw.Changes) == "null" {
		t.Fatalf("changes must be [] not null: %s", w.Body.String())
	}
	body := decodeAgreementDiff(t, w.Body.Bytes())
	if len(body.Changes) != 0 {
		t.Fatalf("changes = %d, want 0 for the same version", len(body.Changes))
	}
}

// 对比结果不得包含正文全文 —— 只回变更行。
//
// 为什么这条要单独钉：最省事的实现是「把两个 body 都塞进响应」，
// 那会让一份 100 KB 的协议在接口里传输两遍，且把「哪些行变了」推给前端算。
func TestAgreementReleaseDiffDoesNotEchoFullBodies(t *testing.T) {
	r, db := newAgreementDiffTestRouter(t)
	// 造一段很长的正文，只改最后一行。
	var oldBody, newBody string
	for i := 0; i < 50; i++ {
		oldBody += fmt.Sprintf("第 %d 段：这是用于测试的较长正文内容。\n", i)
		newBody += fmt.Sprintf("第 %d 段：这是用于测试的较长正文内容。\n", i)
	}
	newBody += "第 50 段：新增的一行。\n"
	seedAgreementRelease(t, db, 1, "v1.0", oldBody)
	seedAgreementRelease(t, db, 2, "v1.1", newBody)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/admin/agreements/releases/diff?from=1&to=2", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
	fullSize := len(oldBody) + len(newBody)
	if w.Body.Len() > fullSize/2 {
		t.Fatalf("response %d bytes is not much smaller than both bodies (%d) — it is echoing full text",
			w.Body.Len(), fullSize)
	}
}
