package controller

import (
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/internal/registry"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// 客户端状态上报接口的接线判据（D04 阶段 (b) 上报层）。
//
// 这层只测**接线与校验**，不测鉴权通过后的落盘 —— 那需要完整的协议同意链
// （版本、哈希、设备 consent、owner 一致性），由既有 agreement_review_test
// 覆盖同一套 diagnosticGrant。在这里重复搭一遍只会造出第二套可能过时的夹具。
//
// 因此本文件的断言集中在三件只有本 handler 才负责的事：
//   - 请求体形状（多字段必须拒绝、超大必须拒绝）；
//   - device_id 缺失必须 400；
//   - 无凭据时必须 401（走既有 Bearer 校验，不能被新 handler 绕过）。

func newStatusReportRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/extension-logs/status", UploadClientStatusReport)
	return r
}

// postStatus 用 TLS 请求发。
//
// diagnosticGrant 的第一道闸是 agreementTLS：非 TLS 直接 403 https_required。
// 不用 TLS 发会让所有断言都停在 403，看起来像 handler 写错，实际是前置条件没满足。
func postStatus(r *gin.Engine, query, body, auth string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/extension-logs/status"+query, strings.NewReader(body))
	req.TLS = &tls.ConnectionState{}
	req.Header.Set("Content-Type", "application/json")
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	r.ServeHTTP(w, req)
	return w
}

// 无凭据 → 401。新 handler 不能绕过既有 Bearer 校验。
func TestUploadClientStatusReportRequiresBearer(t *testing.T) {
	r := newStatusReportRouter()
	w := postStatus(r, "?mode=extension&device_id=aaaaaaaa-1111-4222-8333-444444444444",
		`{"queued_batches":1}`, "")
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401: %s", w.Code, w.Body.String())
	}
}

// 缺 device_id → 400，且必须在鉴权之前就拒掉（不消耗同意校验）。
func TestUploadClientStatusReportRequiresDeviceID(t *testing.T) {
	r := newStatusReportRouter()
	for _, query := range []string{"?mode=extension", "?mode=extension&device_id=", "?mode=extension&device_id=%20"} {
		w := postStatus(r, query, `{"queued_batches":1}`, "Bearer token-value")
		if w.Code != http.StatusBadRequest {
			t.Fatalf("query %q got %d, want 400: %s", query, w.Code, w.Body.String())
		}
	}
}

// 多字段必须拒绝 —— 这条通道只允许 queued_batches / last_error。
//
// 为什么用 DisallowUnknownFields 而不是「忽略多余字段」：忽略意味着某个
// 客户端版本塞进来的字段会被静默接受，从此变成事实上的契约，
// 而字段白名单是逐字审过的（见协议正文）。宁可让它在联调期报错。
func TestUploadClientStatusReportRejectsUnknownFields(t *testing.T) {
	r := newStatusReportRouter()
	const q = "?mode=extension&device_id=aaaaaaaa-1111-4222-8333-444444444444"
	bad := []string{
		`{"queued_batches":1,"logs":["secret body"]}`,
		`{"queued_batches":1,"event":"sync.success"}`,
		`{"queued_batches":1,"stack":"panic: x"}`,
	}
	for _, body := range bad {
		w := postStatus(r, q, body, "Bearer token-value")
		if w.Code != http.StatusBadRequest {
			t.Fatalf("body %s got %d, want 400 (unknown field must be rejected)", body, w.Code)
		}
		var resp struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &resp)
		if resp.Code != "invalid_status_report" {
			t.Fatalf("body %s code = %q, want invalid_status_report", body, resp.Code)
		}
	}
}

// 超大请求体必须拒绝，避免这条通道被用来塞大文件。
func TestUploadClientStatusReportRejectsOversizedBody(t *testing.T) {
	r := newStatusReportRouter()
	const q = "?mode=extension&device_id=aaaaaaaa-1111-4222-8333-444444444444"
	body := `{"queued_batches":1,"last_error":"` + strings.Repeat("a", 4096) + `"}`
	w := postStatus(r, q, body, "Bearer token-value")
	if w.Code == http.StatusOK {
		t.Fatalf("oversized body was accepted: %s", w.Body.String())
	}
}

// 无效 mode → 400，走既有 diagnosticGrant 的模式校验。
func TestUploadClientStatusReportRejectsUnknownMode(t *testing.T) {
	r := newStatusReportRouter()
	w := postStatus(r, "?mode=definitely_not_a_mode&device_id=aaaaaaaa-1111-4222-8333-444444444444",
		`{"queued_batches":1}`, "Bearer token-value")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: %s", w.Code, w.Body.String())
	}
}

// 格式错误的 JSON → 400，且不能 500。
func TestUploadClientStatusReportRejectsMalformedJSON(t *testing.T) {
	r := newStatusReportRouter()
	const q = "?mode=extension&device_id=aaaaaaaa-1111-4222-8333-444444444444"
	for _, body := range []string{``, `{`, `not json`, `{"queued_batches":"three"}`} {
		w := postStatus(r, q, body, "Bearer token-value")
		if w.Code != http.StatusBadRequest {
			t.Fatalf("body %q got %d, want 400", body, w.Code)
		}
	}
}

func TestUploadClientStatusReportRequiresOneObjectWithExplicitQueue(t *testing.T) {
	r := newStatusReportRouter()
	const query = "?mode=extension&device_id=status-fixture"
	for _, item := range []struct{ name, body string }{
		{"missing", `{}`}, {"null-object", `null`}, {"null-queue", `{"queued_batches":null}`},
		{"null-error", `{"queued_batches":1,"last_error":null}`},
		{"extra-object", `{"queued_batches":1}{}`}, {"trailing-junk", `{"queued_batches":1}x`},
		{"duplicate-queue", `{"queued_batches":1,"queued_batches":2}`},
		{"duplicate-error", `{"queued_batches":1,"last_error":"","last_error":""}`},
		{"noncanonical-key", `{"QUEUED_BATCHES":1}`},
		{"unapproved-error", `{"queued_batches":1,"last_error":"unclassified"}`},
	} {
		t.Run(item.name, func(t *testing.T) {
			w := postStatus(r, query, item.body, "")
			if w.Code != http.StatusBadRequest || w.Body.String() != `{"code":"invalid_status_report"}` {
				t.Fatalf("response HTTP %d %s, want invalid_status_report", w.Code, w.Body)
			}
			if got := w.Header().Get("Cache-Control"); got != "no-store" {
				t.Errorf("Cache-Control = %q, want no-store", got)
			}
		})
	}
	if w := postStatus(r, query, `{"queued_batches":0}`+" \n", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("explicit zero with trailing whitespace must reach auth, got HTTP %d", w.Code)
	}
}

func TestUploadClientStatusReportCurrentAgreementDoesNotAuthorizeStatus(t *testing.T) {
	db, e := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if e != nil {
		t.Fatal(e)
	}
	rawDB, e := db.DB()
	if e != nil {
		t.Fatal(e)
	}
	rawDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = rawDB.Close() })
	if e = db.AutoMigrate(&entity.User{}, &entity.AccessToken{}, &entity.UserBan{}, &entity.SystemSetting{}); e != nil {
		t.Fatal(e)
	}
	if e = registry.EnsureAgreementSchema(db); e != nil {
		t.Fatal(e)
	}
	const token = "owned-synthetic-status-key"
	const auth = "Bearer " + token
	seedControllerAccessToken(t, db, token)
	const otherToken = "owned-synthetic-status-other-key"
	seedControllerTokenForUser(t, db, seedControllerUser(t, db, 19, "status-fixture-other", "user"), otherToken, 0)
	store := service.AgreementStore{DB: db}
	if _, e := store.SetPublicContacts(service.AgreementContacts{Channels: []service.AgreementContact{{Kind: "email", Value: "fixture@example.invalid"}}}); e != nil {
		t.Fatal(e)
	}
	draft, e := store.SaveDraft(0, 0, service.ApprovedDiagnosticAgreementTemplate())
	if e != nil {
		t.Fatal(e)
	}
	if _, e = store.Publish(draft.ID, draft.Revision); e != nil {
		t.Fatal(e)
	}
	_, proof, e := store.Enroll()
	if e != nil {
		t.Fatal(e)
	}
	logRoot := filepath.Join(t.TempDir(), "diagnostics")
	if e = os.Mkdir(logRoot, 0700); e != nil {
		t.Fatal(e)
	}
	oldDB, oldStore := diagnosticDB, extensionLogFiles
	diagnosticDB, extensionLogFiles = func() *gorm.DB { return db }, extensionlogs.New(logRoot)
	t.Cleanup(func() { diagnosticDB, extensionLogFiles = oldDB, oldStore })
	r := newStatusReportRouter()

	call := func(tlsEnabled bool, bearer, installation string, code int, body string) {
		t.Helper()
		q := httptest.NewRequest(http.MethodPost, "/api/extension-logs/status?mode=extension&device_id=status-fixture", strings.NewReader(`{"queued_batches":2,"last_error":"network.timeout"}`))
		q.RemoteAddr = "127.0.0.1:4491"
		q.Header.Set("Authorization", bearer)
		q.Header.Set(agreementDeviceHeader, installation)
		if tlsEnabled {
			q.TLS = &tls.ConnectionState{}
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, q)
		if w.Code != code || (body != "" && w.Body.String() != body) {
			t.Errorf("response HTTP %d %s, want %d %s", w.Code, w.Body, code, body)
		}
		if got := w.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("Cache-Control on HTTP %d = %q, want no-store", w.Code, got)
		}
	}
	call(false, auth, proof, http.StatusForbidden, `{"code":"https_required","operation":"diagnostic_receipt"}`)
	call(true, auth, "", http.StatusUnauthorized, `{"code":"proof_required"}`)
	call(true, auth, proof, http.StatusUnprocessableEntity, `{"code":"consent_required"}`)
	if _, e = store.Accept(service.AgreementCredentials{Secret: proof, Authorization: auth, IP: "127.0.0.1"}, draft.Version); e != nil {
		t.Fatal(e)
	}
	call(true, "Bearer "+otherToken, proof, http.StatusUnauthorized, `{"code":"proof_required"}`)
	call(true, auth, proof, http.StatusForbidden, `{"code":"status_notice_required"}`)
	// Write the policy into the private fixture without running receipt-journal
	// cleanup, which has a separate platform-specific filesystem contract.
	policyDir := filepath.Join(logRoot, "extension")
	if e = os.Mkdir(policyDir, 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(policyDir, "settings.json"), []byte(`{"enabled":false,"retention_days":7,"max_gb":10}`), 0600); e != nil {
		t.Fatal(e)
	}
	call(true, auth, proof, http.StatusOK, `{"accepted":false}`)
	next, e := store.SaveDraft(0, 0, entity.AgreementContent{Version: "fixture-rotation-2", Summary: "Fixture only", Body: "Fixture only"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = store.Publish(next.ID, next.Revision); e != nil {
		t.Fatal(e)
	}
	call(true, auth, proof, http.StatusUnprocessableEntity, `{"code":"consent_required"}`)
	if _, e = os.Stat(filepath.Join(logRoot, "client", "status")); !os.IsNotExist(e) {
		t.Fatalf("status request wrote an unauthorized directory: %v", e)
	}
}

func TestD04StatusBodyRejectsUnapprovedAndContradictoryValues(t *testing.T) {
	r := newStatusReportRouter()
	const query = "?mode=extension&device_id=status-fixture"
	for _, tc := range []struct{ name, payload string }{
		{"negative", `{"queued_batches":-1}`},
		{"above maximum", `{"queued_batches":65}`},
		{"zero with failure", `{"queued_batches":0,"last_error":"network.timeout"}`},
		{"empty optional code", `{"queued_batches":1,"last_error":""}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := postStatus(r, query, tc.payload, "")
			if w.Code != http.StatusBadRequest || w.Body.String() != `{"code":"invalid_status_report"}` {
				t.Fatalf("HTTP %d %s, expected invalid_status_report", w.Code, w.Body)
			}
		})
	}
	for _, body := range []string{`{"queued_batches":0}`, `{"queued_batches":64,"last_error":"sync.failed"}`} {
		if w := postStatus(r, query, body, ""); w.Code != http.StatusUnauthorized {
			t.Fatalf("valid body %s must still reach authentication, got %d %s", body, w.Code, w.Body)
		}
	}
}
