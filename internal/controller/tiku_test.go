package controller

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/dao"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/middleware"
	"github.com/itihey/tikuAdapter/pkg/model"
	"gorm.io/gorm"
)

func newTikuControllerTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	dsn := fmt.Sprintf("file:tiku-controller-%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}

	if err := db.AutoMigrate(&entity.Tiku{}, &entity.User{}, &entity.Log{}); err != nil {
		t.Fatalf("migrate test db: %v", err)
	}
	// 归档四列（deleted_at / archived_reason / archived_at / archived_by_user_id）在生产由
	// registry.ensureTikuArchiveSchema 用显式 ALTER 补齐；那是包内私有函数，测试无法直接调，
	// 这里用 entity.TikuArchive 声明同一张表的四列做等价补列（与 openTikuArchiveTestDB 同款做法）。
	//
	// ⚠️ 不补这一步，任何走「删除 = 归档」的用例都会在 UPDATE 时炸
	// `no such column: archived_at` —— 看起来像实现坏了，其实是测试库缺列。
	if err := db.AutoMigrate(&entity.TikuArchive{}); err != nil {
		t.Fatalf("migrate tiku archive columns: %v", err)
	}

	dao.SetDefault(db)
	return db
}

func ensureTikuControllerSourceColumn(t *testing.T, db *gorm.DB) {
	t.Helper()

	if err := db.Exec("ALTER TABLE tiku ADD COLUMN source_name TEXT").Error; err != nil {
		if !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
			t.Fatalf("add tiku source_name column: %v", err)
		}
	}
}

func seedTikuControllerUser(t *testing.T, db *gorm.DB, id int32, username string) entity.User {
	t.Helper()

	user := entity.User{
		ID:             id,
		Username:       username,
		Password:       "123456",
		Role:           "admin",
		Status:         "enabled",
		RegisterSource: "system",
	}
	if err := db.Create(&user).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}
	return user
}

func seedTikuControllerQuestion(t *testing.T, db *gorm.DB, id int32, question string, sourceName string) {
	t.Helper()

	payloadOptions, _ := json.Marshal([]string{"A", "B"})
	payloadAnswer, _ := json.Marshal([]string{"答案"})
	row := entity.Tiku{
		ID:       id,
		Question: question,
		Type:     0,
		Options:  string(payloadOptions),
		Answer:   string(payloadAnswer),
	}
	middleware.FillHash(&row)
	if err := db.Create(&row).Error; err != nil {
		t.Fatalf("create tiku row: %v", err)
	}
	if err := db.Exec("UPDATE tiku SET source_name = ? WHERE id = ?", sourceName, id).Error; err != nil {
		t.Fatalf("update tiku source_name: %v", err)
	}
}

// cacheEntryCount 返回全局搜题结果缓存里的条目数（测试辅助）。
// 直接复用 size()：它自己会加读锁，这里**不要**再包一层锁，否则同 goroutine 自死锁。
func cacheEntryCount() int {
	return searchResultCache.size()
}

// seedSearchResultCacheEntry 直接塞一条缓存，模拟「已经缓存过某个问题的答案」。
func seedSearchResultCacheEntry(t *testing.T, question string) {
	t.Helper()

	key, epoch := buildSearchAnswerCacheKeyForTest(searchResultCache, 101, model.SearchRequest{Question: question})
	searchResultCache.put(key, searchAnswerPayload{answers: [][]string{{"旧答案"}}}, epoch, searchAnswerPayloadUsable)
	if cacheEntryCount() == 0 {
		t.Fatal("expected the seed to write a cache entry")
	}
}

// 回归：题目被人工修改后，必须立刻作废搜题结果缓存。
//
// 历史实现只有 TTL 没有失效入口，改完答案后用户最长 10 分钟仍拿到旧答案。
func TestUpdateQuestionInvalidatesSearchResultCache(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newTikuControllerTestDB(t)
	ensureTikuControllerSourceColumn(t, db)
	user := seedTikuControllerUser(t, db, 1, "admin")
	seedTikuControllerQuestion(t, db, 11, "待修正题目", "人工导入")
	seedSearchResultCacheEntry(t, "待修正题目")
	defer invalidateSearchResultCaches("")

	payload := []byte(`{"question":"待修正题目","type":0,"options":"[\"A\",\"B\"]","answer":"[\"新答案\"]","plat":1}`)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	request := httptest.NewRequest(http.MethodPut, "/api/questions/11", bytes.NewReader(payload))
	request.Header.Set("Content-Type", "application/json")
	ctx.Request = request
	// 路径参数需要显式注入，httptest 不会解析 :id。
	ctx.Params = gin.Params{{Key: "id", Value: "11"}}
	ctx.Set("user", &user)

	UpdateQuestions(ctx)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d with body %s", recorder.Code, recorder.Body.String())
	}
	if got := cacheEntryCount(); got != 0 {
		t.Fatalf("expected the cache to be invalidated after editing a question, still %d entries", got)
	}
}

// 回归：题目被删除后同样必须作废缓存。
//
// 本用例随「删除 = 归档（软删除）」口径一并更新（Q77-1），两处变化都是**语义变更**，
// 不是为了让测试变绿而放宽断言：
//
//  1. 请求必须带 `reason` —— §11.8 规定删除原因强制填写（去空格后 ≥ archiveReasonMinLength）。
//     旧请求不带 reason，在新接口下必然 400；这本身是「接口契约变了」而非「实现坏了」。
//  2. 断言从「行没了」改成「默认查询查不到 + Unscoped 仍可见」两件事同时成立。
//     只断言「Unscoped 里还在」会把「归档后仍参与搜题」这种真实缺陷一起放过去；
//     只断言「默认查不到」则无法区分「软删除」与「物理删除」，软删除口径就守不住了。
func TestDeleteQuestionInvalidatesSearchResultCache(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newTikuControllerTestDB(t)
	ensureTikuControllerSourceColumn(t, db)
	user := seedTikuControllerUser(t, db, 1, "admin")
	seedTikuControllerQuestion(t, db, 12, "待删除题目", "人工导入")
	seedSearchResultCacheEntry(t, "待删除题目")
	defer invalidateSearchResultCaches("")

	const reason = "题目重复导入"

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodDelete,
		"/api/questions/12?reason="+url.QueryEscape(reason), nil)
	ctx.Params = gin.Params{{Key: "id", Value: "12"}}
	ctx.Set("user", &user)

	DeleteQuestion(ctx)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d with body %s", recorder.Code, recorder.Body.String())
	}
	if got := cacheEntryCount(); got != 0 {
		t.Fatalf("expected the cache to be invalidated after deleting a question, still %d entries", got)
	}

	// ① 业务路径视角：默认查询（走 dao.Tiku，带 gorm.DeletedAt 自动过滤）必须查不到。
	var visible int64
	if err := db.Model(&entity.Tiku{}).Where("id = ?", 12).Count(&visible).Error; err != nil {
		t.Fatalf("count visible rows: %v", err)
	}
	if visible != 0 {
		t.Fatalf("archived question must be invisible to default queries, still %d visible rows", visible)
	}

	// ② 归档视角：行必须还在（软删除而非物理删除），且归档元数据与原因已落库。
	//
	// ⚠️ 归档四列（deleted_at / archived_reason / archived_at / archived_by_user_id）
	// 只声明在 entity.TikuArchive 上，entity.Tiku 只有 DeletedAt —— 读归档元数据必须用前者。
	var archived entity.TikuArchive
	if err := db.Where("id = ?", 12).Take(&archived).Error; err != nil {
		t.Fatalf("archived row must still exist: %v", err)
	}
	if archived.DeletedAt == nil {
		t.Fatal("archived row must have deleted_at set")
	}
	if archived.ArchivedAt == nil {
		t.Fatal("archived_at must be recorded")
	}
	if archived.ArchivedByUserID == nil || *archived.ArchivedByUserID != user.ID {
		t.Fatalf("archived_by_user_id = %v, want %d", archived.ArchivedByUserID, user.ID)
	}
	// 归档来源分类（不是自由文本原因，后者在 logs.Description 里）。
	if archived.ArchivedReason == nil || *archived.ArchivedReason != entity.TikuArchivedReasonAdminDelete {
		t.Fatalf("archived_reason = %v, want %q", archived.ArchivedReason, entity.TikuArchivedReasonAdminDelete)
	}

	// ③ 删除原因必须真的落进审计日志（§11.8 要求「强制填」的意义就在这里：
	//    填了不写等于没填）。自由文本原因写 logs.Description，完整快照写 logs.OldAnswer。
	var auditLog entity.Log
	if err := db.Where("qid = ? AND action = ?", 12, TikuActionArchive).Take(&auditLog).Error; err != nil {
		t.Fatalf("archive must write an audit log row: %v", err)
	}
	if !strings.Contains(auditLog.Description, reason) {
		t.Fatalf("audit log description must carry the reason %q, got %q", reason, auditLog.Description)
	}
	if strings.TrimSpace(auditLog.OldAnswer) == "" {
		t.Fatal("audit log must keep the full snapshot in OldAnswer")
	}
}

// 回归：新增题目后必须作废缓存。
func TestCreateQuestionInvalidatesSearchResultCache(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newTikuControllerTestDB(t)
	ensureTikuControllerSourceColumn(t, db)
	user := seedTikuControllerUser(t, db, 1, "admin")
	seedSearchResultCacheEntry(t, "已有缓存题目")
	defer invalidateSearchResultCaches("")

	payload := []byte(`[{"question":"新导入题目","type":0,"options":"[\"A\",\"B\"]","answer":"[\"答案\"]","plat":1}]`)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	request := httptest.NewRequest(http.MethodPost, "/api/questions", bytes.NewReader(payload))
	request.Header.Set("Content-Type", "application/json")
	ctx.Request = request
	ctx.Set("user", &user)

	CreateQuestion(ctx)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d with body %s", recorder.Code, recorder.Body.String())
	}
	if got := cacheEntryCount(); got != 0 {
		t.Fatalf("expected the cache to be invalidated after creating a question, still %d entries", got)
	}
}

// dryRun 导入不写库，不应该白白清空缓存。
func TestImportQuestionsDryRunKeepsSearchResultCache(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newTikuControllerTestDB(t)
	ensureTikuControllerSourceColumn(t, db)
	seedSearchResultCacheEntry(t, "已有缓存题目")
	defer invalidateSearchResultCaches("")

	payload := []byte(`{"dryRun":true,"items":[{"question":"预演题目","type":0,"options":"[\"A\",\"B\"]","answer":"[\"答案\"]","plat":1}]}`)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	request := httptest.NewRequest(http.MethodPost, "/api/questions/import", bytes.NewReader(payload))
	request.Header.Set("Content-Type", "application/json")
	ctx.Request = request

	ImportQuestions(ctx)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d with body %s", recorder.Code, recorder.Body.String())
	}
	if got := cacheEntryCount(); got == 0 {
		t.Fatal("expected a dry-run import to keep the cache")
	}
}

func TestCreateQuestionDefaultsSourceNameToManualImport(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newTikuControllerTestDB(t)
	ensureTikuControllerSourceColumn(t, db)
	user := seedTikuControllerUser(t, db, 1, "admin")

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	payload := []byte(`[{"question":"人工导入题目","type":0,"options":"[\"A\",\"B\"]","answer":"[\"答案\"]","plat":1}]`)
	request := httptest.NewRequest(http.MethodPost, "/api/questions", bytes.NewReader(payload))
	request.Header.Set("Content-Type", "application/json")
	ctx.Request = request
	ctx.Set("user", &user)

	CreateQuestion(ctx)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d with body %s", recorder.Code, recorder.Body.String())
	}

	var sourceName sql.NullString
	if err := db.Raw("SELECT source_name FROM tiku LIMIT 1").Row().Scan(&sourceName); err != nil {
		t.Fatalf("scan source_name: %v", err)
	}
	if strings.TrimSpace(sourceName.String) != "人工导入" {
		t.Fatalf("expected source_name 人工导入, got %q", sourceName.String)
	}
}

func TestGetQuestionsAuditLogStoresUsername(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newTikuControllerTestDB(t)
	user := seedTikuControllerUser(t, db, 1, "topic-admin")

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(
		http.MethodPost,
		"/api/questions/search",
		bytes.NewReader([]byte(`{"pageNo":0,"pageSize":11}`)),
	)
	ctx.Request.Header.Set("Content-Type", "application/json")
	ctx.Set("user", &user)

	GetQuestions(ctx)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d with body %s", recorder.Code, recorder.Body.String())
	}

	var entry entity.Log
	if err := db.Where("user_id = ? AND action = ?", user.ID, logActionSearch).First(&entry).Error; err != nil {
		t.Fatalf("load question query log: %v", err)
	}
	if entry.Username != "topic-admin" {
		t.Fatalf("expected username topic-admin, got %q", entry.Username)
	}
}

func TestPostgresQuestionImportSequence(t *testing.T) {
	withPostgresController(t, func(t *testing.T, db *gorm.DB, _ *url.URL) {
		row := func(id int32, title string) *entity.Tiku {
			return &entity.Tiku{ID: id, Question: title, Options: "[]", Answer: "[]", CourseName: "数学"}
		}
		checkImport := func(explicit, next int32) {
			t.Helper()
			manual := row(explicit, fmt.Sprintf("指定题号 %d", explicit))
			auto := row(0, fmt.Sprintf("自动题号 %d", next))
			result, err := importQuestionsWithOverwrite([]*entity.Tiku{manual, auto}, false, false)
			if err != nil || result.Created != 2 || manual.ID != explicit || auto.ID != next {
				t.Fatalf("import (%d,%d) returned (%d,%d), created=%d, err=%v", explicit, next, manual.ID, auto.ID, result.Created, err)
			}
		}
		checkImport(1, 2)
		checkImport(9, 10)
		if err := db.Exec("SELECT setval(pg_get_serial_sequence('tiku','id'), 101, false)").Error; err != nil {
			t.Fatal(err)
		}
		checkImport(8, 101)
		// A rejected explicit insert must not poison an enclosing transaction.
		if err := db.Transaction(func(tx *gorm.DB) error {
			dao.SetDefault(tx)
			defer dao.SetDefault(db)
			if err := createQuestionRow(row(9, "重复题号")); err == nil {
				t.Fatal("duplicate question ID was accepted")
			}
			return tx.Exec("SELECT 1").Error
		}); err != nil {
			t.Fatal(err)
		}
		if err := db.Exec("ALTER TABLE tiku ALTER COLUMN id DROP DEFAULT").Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Exec("ALTER SEQUENCE tiku_id_seq OWNED BY NONE").Error; err != nil {
			t.Fatal(err)
		}
		legacy := row(301, "无自增序列的旧题库")
		if err := createQuestionRow(legacy); err != nil {
			t.Fatal(err)
		}
	})
}

func TestImportQuestionsDryRunReturnsExistingIDs(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newTikuControllerTestDB(t)
	ensureTikuControllerSourceColumn(t, db)
	user := seedTikuControllerUser(t, db, 1, "admin")
	seedTikuControllerQuestion(t, db, 7, "已存在题目", "万能题库")

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	payload := []byte(`{"dryRun":true,"items":[{"id":7,"question":"已存在题目","type":0,"options":"[\"A\"]","answer":"[\"答案\"]","plat":1},{"id":9,"question":"新增题目","type":0,"options":"[\"A\"]","answer":"[\"答案\"]","plat":1}]}`)
	request := httptest.NewRequest(http.MethodPost, "/api/questions/import", bytes.NewReader(payload))
	request.Header.Set("Content-Type", "application/json")
	ctx.Request = request
	ctx.Set("user", &user)

	ImportQuestions(ctx)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d with body %s", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), `"existingIds":[7]`) {
		t.Fatalf("expected existingIds [7], got %s", recorder.Body.String())
	}
}

func TestImportQuestionsAddsOnlyMissingRowsWhenOverwriteDisabled(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newTikuControllerTestDB(t)
	ensureTikuControllerSourceColumn(t, db)
	user := seedTikuControllerUser(t, db, 1, "admin")
	seedTikuControllerQuestion(t, db, 7, "旧题目", "万能题库")

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	payload := []byte(`{"overwrite":false,"items":[{"id":7,"question":"覆盖失败题目","type":0,"options":"[\"A\"]","answer":"[\"新答案\"]","plat":1,"source_name":"人工导入"},{"id":9,"question":"新增题目","type":0,"options":"[\"A\"]","answer":"[\"新增答案\"]","plat":1}]}`)
	request := httptest.NewRequest(http.MethodPost, "/api/questions/import", bytes.NewReader(payload))
	request.Header.Set("Content-Type", "application/json")
	ctx.Request = request
	ctx.Set("user", &user)

	ImportQuestions(ctx)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d with body %s", recorder.Code, recorder.Body.String())
	}

	var existingQuestion string
	if err := db.Raw("SELECT question FROM tiku WHERE id = ?", 7).Row().Scan(&existingQuestion); err != nil {
		t.Fatalf("scan existing question: %v", err)
	}
	if existingQuestion != "旧题目" {
		t.Fatalf("expected existing question to stay unchanged, got %q", existingQuestion)
	}

	var newQuestion string
	var newSourceName sql.NullString
	if err := db.Raw("SELECT question, source_name FROM tiku WHERE id = ?", 9).Row().Scan(&newQuestion, &newSourceName); err != nil {
		t.Fatalf("scan new question: %v", err)
	}
	if newQuestion != "新增题目" {
		t.Fatalf("expected new question 新增题目, got %q", newQuestion)
	}
	if strings.TrimSpace(newSourceName.String) != "人工导入" {
		t.Fatalf("expected new source_name 人工导入, got %q", newSourceName.String)
	}
}

func TestImportQuestionsOverwritesExistingRowsWhenRequested(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newTikuControllerTestDB(t)
	ensureTikuControllerSourceColumn(t, db)
	user := seedTikuControllerUser(t, db, 1, "admin")
	seedTikuControllerQuestion(t, db, 7, "旧题目", "万能题库")

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	payload := []byte(`{"overwrite":true,"items":[{"id":7,"question":"覆盖后的题目","type":0,"options":"[\"A\"]","answer":"[\"覆盖答案\"]","plat":1,"source_name":"人工导入"}]}`)
	request := httptest.NewRequest(http.MethodPost, "/api/questions/import", bytes.NewReader(payload))
	request.Header.Set("Content-Type", "application/json")
	ctx.Request = request
	ctx.Set("user", &user)

	ImportQuestions(ctx)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d with body %s", recorder.Code, recorder.Body.String())
	}

	var question string
	var sourceName sql.NullString
	if err := db.Raw("SELECT question, source_name FROM tiku WHERE id = ?", 7).Row().Scan(&question, &sourceName); err != nil {
		t.Fatalf("scan overwritten row: %v", err)
	}
	if question != "覆盖后的题目" {
		t.Fatalf("expected overwritten question 覆盖后的题目, got %q", question)
	}
	if strings.TrimSpace(sourceName.String) != "人工导入" {
		t.Fatalf("expected overwritten source_name 人工导入, got %q", sourceName.String)
	}
}

func TestImportQuestionsNormalizesBlankSourceNameToManualImport(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newTikuControllerTestDB(t)
	ensureTikuControllerSourceColumn(t, db)
	user := seedTikuControllerUser(t, db, 1, "admin")

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	payload := []byte(`{"items":[{"id":11,"question":"空来源题目","type":0,"options":"[\"A\"]","answer":"[\"答案\"]","plat":1,"source_name":"   "}]}`)
	request := httptest.NewRequest(http.MethodPost, "/api/questions/import", bytes.NewReader(payload))
	request.Header.Set("Content-Type", "application/json")
	ctx.Request = request
	ctx.Set("user", &user)

	ImportQuestions(ctx)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d with body %s", recorder.Code, recorder.Body.String())
	}

	var sourceName sql.NullString
	if err := db.Raw("SELECT source_name FROM tiku WHERE id = ?", 11).Row().Scan(&sourceName); err != nil {
		t.Fatalf("scan imported source_name: %v", err)
	}
	if strings.TrimSpace(sourceName.String) != "人工导入" {
		t.Fatalf("expected imported source_name 人工导入, got %q", sourceName.String)
	}
}

func TestUpdateQuestionPersistsZeroTypeAndExplicitEmptyFieldsWithoutClearingOmitted(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newTikuControllerTestDB(t)
	ensureTikuControllerSourceColumn(t, db)
	user := seedTikuControllerUser(t, db, 1, "admin")

	seed := entity.Tiku{
		ID:         31,
		Question:   "多选改单选题目",
		Type:       1,
		Options:    `["A","B"]`,
		Answer:     `["A","B"]`,
		CourseName: "高等数学",
		Extra:      "原始备注",
	}
	middleware.FillHash(&seed)
	if err := db.Create(&seed).Error; err != nil {
		t.Fatalf("seed question: %v", err)
	}
	if err := db.Exec("UPDATE tiku SET source_name = ? WHERE id = ?", "人工导入", seed.ID).Error; err != nil {
		t.Fatalf("seed source_name: %v", err)
	}

	// 1. 显式修改 type=0（单选题）并清空 course_name / extra，同时省略 source_name。
	payload := []byte(`{"question":"多选改单选题目","type":0,"options":"[\"A\",\"B\"]","answer":"[\"A\"]","course_name":"","extra":""}`)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	req := httptest.NewRequest(http.MethodPut, "/api/questions/31", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	ctx.Request = req
	ctx.Params = gin.Params{{Key: "id", Value: "31"}}
	ctx.Set("user", &user)

	UpdateQuestions(ctx)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d with body %s", recorder.Code, recorder.Body.String())
	}

	var got entity.Tiku
	if err := db.Where("id = ?", 31).First(&got).Error; err != nil {
		t.Fatalf("reload question: %v", err)
	}
	expectedHashRow := entity.Tiku{Question: "多选改单选题目", Type: 0, Options: `["A","B"]`, Answer: `["A"]`}
	middleware.FillHash(&expectedHashRow)
	if got.Type != 0 {
		t.Fatalf("expected type to update to 0 (single-choice), got %d", got.Type)
	}
	if got.Hash != expectedHashRow.Hash {
		t.Fatalf("expected hash %s matching type=0, got %s", expectedHashRow.Hash, got.Hash)
	}
	if got.CourseName != "" || got.Extra != "" {
		t.Fatalf("expected explicit empty course_name and extra to be persisted, got course=%q extra=%q", got.CourseName, got.Extra)
	}
	if got.SourceName != "人工导入" {
		t.Fatalf("expected omitted source_name to stay intact, got %q", got.SourceName)
	}

	// 2. 局部更新只改 answer 且省略 type/course_name：保留原有 type=1 与对应 hash。
	if err := db.Model(&entity.Tiku{}).Where("id = ?", 31).Updates(map[string]any{"type": int32(1), "course_name": "线性代数"}).Error; err != nil {
		t.Fatalf("reset row: %v", err)
	}
	partial := []byte(`{"answer":"[\"B\"]"}`)
	recorder = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(recorder)
	req = httptest.NewRequest(http.MethodPut, "/api/questions/31", bytes.NewReader(partial))
	req.Header.Set("Content-Type", "application/json")
	ctx.Request = req
	ctx.Params = gin.Params{{Key: "id", Value: "31"}}
	ctx.Set("user", &user)

	UpdateQuestions(ctx)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected status 200 on partial update, got %d with body %s", recorder.Code, recorder.Body.String())
	}
	if err := db.Where("id = ?", 31).First(&got).Error; err != nil {
		t.Fatalf("reload partial question: %v", err)
	}
	expectedPartialHash := entity.Tiku{Question: "多选改单选题目", Type: 1, Options: `["A","B"]`, Answer: `["B"]`}
	middleware.FillHash(&expectedPartialHash)
	if got.Type != 1 || got.CourseName != "线性代数" || got.Hash != expectedPartialHash.Hash {
		t.Fatalf("partial update corrupted omitted fields: got type=%d course=%q hash=%s want hash=%s", got.Type, got.CourseName, got.Hash, expectedPartialHash.Hash)
	}
}
