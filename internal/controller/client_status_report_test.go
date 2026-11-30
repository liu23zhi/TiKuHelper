package controller

import (
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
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
