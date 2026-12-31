package uapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

// TestImageNSFWUploadsFileAndParsesVerdict 覆盖文档给出的 200 响应形状。
func TestImageNSFWUploadsFileAndParsesVerdict(t *testing.T) {
	var gotAuth, gotContentType, gotBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotContentType = r.Header.Get("Content-Type")
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"nsfw_score":0.05,"normal_score":0.95,"is_nsfw":false,"label":"normal","suggestion":"pass","risk_level":"low","confidence":0.95,"inference_time_ms":156,"extra":"kept"}`)
	}))
	defer server.Close()

	client := NewClient("uapi-test-only-key").SetImageNSFWURL(server.URL).SetMaxRetries(0)
	result, err := client.ImageNSFW(context.Background(), ImageNSFWRequest{
		Image:     []byte("\x89PNG\r\n\x1a\nfake-but-nonempty"),
		ImageName: "shot.png",
	})
	if err != nil {
		t.Fatalf("ImageNSFW: %v", err)
	}
	if gotAuth != "Bearer uapi-test-only-key" {
		t.Fatalf("key must travel in Authorization header only, got %q", gotAuth)
	}
	if !strings.HasPrefix(gotContentType, "multipart/form-data") {
		t.Fatalf("expected multipart content type, got %q", gotContentType)
	}
	if !strings.Contains(gotBody, `name="file"; filename="shot.png"`) {
		t.Fatalf("expected file field with the sanitized name, body=%s", gotBody)
	}
	if result.IsNSFW == nil || *result.IsNSFW {
		t.Fatalf("expected is_nsfw=false, got %+v", result)
	}
	if result.Suggestion != "pass" || result.RiskLevel != "low" {
		t.Fatalf("unexpected verdict %+v", result)
	}
	if result.NSFWScore == nil || *result.NSFWScore != 0.05 {
		t.Fatalf("expected nsfw_score 0.05, got %+v", result.NSFWScore)
	}
	// 未知字段必须保留在 RawJSON 里，不能因为结构体没列就丢数据。
	if !strings.Contains(result.RawJSON, `"extra":"kept"`) {
		t.Fatalf("RawJSON must keep unknown fields, got %s", result.RawJSON)
	}
}

// TestImageNSFWAcceptsFractionalInferenceTime 真实上游 uapis.cn 返回的 inference_time_ms
// 为浮点毫秒（如 118.06204），不能因声明为 int64 导致整条 200 判定误判为 JSON 无效。
func TestImageNSFWAcceptsFractionalInferenceTime(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"nsfw_score":0.0023384609,"normal_score":0.99766153,"is_nsfw":false,"label":"normal","suggestion":"pass","risk_level":"low","confidence":0.99766153,"inference_time_ms":118.06204}`)
	}))
	defer server.Close()

	client := NewClient("uapi-test-only-key").SetImageNSFWURL(server.URL).SetMaxRetries(0)
	result, err := client.ImageNSFW(context.Background(), ImageNSFWRequest{
		Image:     []byte("\x89PNG\r\n\x1a\nfake-but-nonempty"),
		ImageName: "shot.png",
	})
	if err != nil {
		t.Fatalf("ImageNSFW with fractional inference_time_ms: %v", err)
	}
	if result.IsNSFW == nil || *result.IsNSFW || result.Suggestion != "pass" || result.RiskLevel != "low" {
		t.Fatalf("unexpected verdict: %+v", result)
	}
	if result.InferenceTimeMS < 118.0 || result.InferenceTimeMS > 118.1 {
		t.Fatalf("expected inference_time_ms ~118.06204, got %v", result.InferenceTimeMS)
	}
}

// TestImageNSFWURLModeSendsOnlyAddress url 模式只发地址字段，不发任何字节。
//
// 这是「url 模式能绕过网关 10 MiB 请求体限制」的实现前提：
// 一旦这里退化成「url + file 都发」，请求体又带上图片本体，上限立刻回到 10 MiB，
// 而表面现象仍是 200 —— 所以必须断言 body 里**没有** file 字段。
func TestImageNSFWURLModeSendsOnlyAddress(t *testing.T) {
	var gotBody string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		gotBody = string(raw)
		_, _ = io.WriteString(w, `{"is_nsfw":false,"label":"normal","suggestion":"pass","risk_level":"low"}`)
	}))
	defer server.Close()

	client := NewClient("uapi-test-only-key").SetImageNSFWURL(server.URL).SetMaxRetries(0)
	address := "http://guangzhou.zelly.cn:10086/api/public/sensitive-image-relay/deadbeef"
	result, err := client.ImageNSFW(context.Background(), ImageNSFWRequest{URL: address})
	if err != nil {
		t.Fatalf("ImageNSFW: %v", err)
	}
	if !strings.Contains(gotBody, `name="url"`) {
		t.Fatalf("url 模式必须发 url 字段，body=%s", gotBody)
	}
	if !strings.Contains(gotBody, address) {
		t.Fatalf("body 里必须带完整地址，body=%s", gotBody)
	}
	if strings.Contains(gotBody, `name="file"`) {
		t.Fatalf("url 模式不得附带 file 字段（否则请求体又受网关上限约束），body=%s", gotBody)
	}
	if result.HTTPStatus != http.StatusOK {
		t.Fatalf("期望 200，实际 %d", result.HTTPStatus)
	}
}

// TestImageNSFWDirectMaxBytesBelowGateway 直传上限必须严格小于实测网关边界。
//
// 实测：总 body 10,485,760 → 200；10,485,761 → 413（nginx）。
// 文件上限必须留出 multipart 信封余量，否则「恰好等于上限的图」会在网关被 413，
// 而本地校验却放行 —— 表现为「诊断码说没超限，上游却报 413」。
func TestImageNSFWDirectMaxBytesBelowGateway(t *testing.T) {
	const gatewayLimit = 10 * 1024 * 1024
	if MaxImageNSFWDirectBytes >= gatewayLimit {
		t.Fatalf("直传上限 %d 必须小于网关边界 %d", MaxImageNSFWDirectBytes, gatewayLimit)
	}
	// 余量不能大得离谱，也不能小于最坏 boundary+part 头部（实测约 253 字节）。
	slack := gatewayLimit - MaxImageNSFWDirectBytes
	if slack < 512 || slack > 64*1024 {
		t.Fatalf("信封余量 %d 不合理（应在 512B ~ 64KiB）", slack)
	}
}

// TestImageNSFWRejectsBadInputLocally 断言本地校验在发请求之前完成（不白花钱）。
func TestImageNSFWRejectsBadInputLocally(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_, _ = io.WriteString(w, `{"is_nsfw":false}`)
	}))
	defer server.Close()
	client := NewClient("uapi-test-only-key").SetImageNSFWURL(server.URL).SetMaxRetries(0)

	cases := []struct {
		name string
		req  ImageNSFWRequest
	}{
		{name: "empty", req: ImageNSFWRequest{Image: nil, ImageName: "a.png"}},
		{name: "bad_ext", req: ImageNSFWRequest{Image: []byte("x"), ImageName: "a.txt"}},
		{name: "too_large", req: ImageNSFWRequest{Image: make([]byte, MaxImageNSFWDirectBytes+1), ImageName: "a.png"}},
		// 带上 URL 同时又给字节：必须本地拒绝，不能静默二选一。
		{name: "url_with_bytes", req: ImageNSFWRequest{Image: []byte("x"), ImageName: "a.png", URL: "https://example.com/a.png"}},
		// 非 http(s) 地址不能交给上游去取。
		{name: "bad_url_scheme", req: ImageNSFWRequest{URL: "file:///etc/passwd"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := client.ImageNSFW(context.Background(), tc.req)
			if !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("expected ErrInvalidArgument, got %v", err)
			}
		})
	}
	if calls != 0 {
		t.Fatalf("local validation must not call upstream, got %d calls", calls)
	}
}

// TestImageNSFWMissingKeyDoesNotCallUpstream 没有密钥时本地失败，不发请求。
func TestImageNSFWMissingKeyDoesNotCallUpstream(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
	}))
	defer server.Close()
	client := NewClient("").SetImageNSFWURL(server.URL)
	_, err := client.ImageNSFW(context.Background(), ImageNSFWRequest{Image: []byte("x"), ImageName: "a.png"})
	if !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got %v", err)
	}
	if calls != 0 {
		t.Fatalf("missing key must not call upstream, got %d calls", calls)
	}
}

// TestImageNSFWRejectsResponseWithoutVerdict 200 但没有判定字段必须报错（不假装通过）。
func TestImageNSFWRejectsResponseWithoutVerdict(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"label":"normal"}`)
	}))
	defer server.Close()
	client := NewClient("uapi-test-only-key").SetImageNSFWURL(server.URL).SetMaxRetries(0)
	_, err := client.ImageNSFW(context.Background(), ImageNSFWRequest{Image: []byte("x"), ImageName: "a.png"})
	if !errors.Is(err, ErrUpstream) {
		t.Fatalf("expected ErrUpstream for verdict-less 200, got %v", err)
	}
}

// A response can fail after HTTP succeeds. Keep correlation in typed metadata,
// but do not cause it (or upstream payload) to be interpolated into error strings.
func TestImageNSFWResponseFailureKeepsDiagnosticMetadata(t *testing.T) {
	for _, tc := range []struct {
		label, body, code string
	}{
		{"malformed", `{"is_nsfw":`, "NSFW_RESPONSE_JSON_INVALID"},
		{"untyped", `{"is_nsfw":"fixture-response-note"}`, "NSFW_RESPONSE_JSON_INVALID"},
		{"missing", `{"is_nsfw":null,"other":"fixture-response-note"}`, "NSFW_RESPONSE_VERDICT_MISSING"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			const requestID = "fixture-owned-correlation"
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Request-ID", requestID)
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			client := NewClient("uapi-test-only-key").SetImageNSFWURL(server.URL).SetMaxRetries(0)
			_, err := client.ImageNSFW(context.Background(), ImageNSFWRequest{Image: []byte("fixture"), ImageName: "a.png"})
			if !errors.Is(err, ErrUpstream) {
				t.Fatalf("response failure must continue to match ErrUpstream: %T", err)
			}
			var upstream *APIError
			if !errors.As(err, &upstream) || upstream.HTTPStatus != http.StatusOK || upstream.Code != tc.code || upstream.RequestID != requestID {
				t.Fatalf("expected typed HTTP/status and unchanged correlation for %s, got %T", tc.code, err)
			}
			if strings.Contains(err.Error(), "fixture-response-note") || strings.Contains(err.Error(), requestID) {
				t.Fatal("plain parse error includes untrusted upstream information")
			}
		})
	}
}

// TestImageNSFWDoesNotRetryBillablePost 断言内部不重放可能计费的 POST。
func TestImageNSFWDoesNotRetryBillablePost(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"error":"boom"}`)
	}))
	defer server.Close()
	client := NewClient("uapi-test-only-key").SetImageNSFWURL(server.URL)
	if _, err := client.ImageNSFW(context.Background(), ImageNSFWRequest{Image: []byte("x"), ImageName: "a.png"}); err == nil {
		t.Fatal("expected error on 500")
	}
	if calls != 1 {
		t.Fatalf("billable POST must not be replayed, got %d calls", calls)
	}
}

func TestImageNSFWRequiresDocumentedVerdictWithoutBoolean(t *testing.T) {
	for _, tt := range []struct {
		name, body string
		valid      bool
	}{
		{"unknown_suggestion_is_not_a_verdict", `{"suggestion":"fixture-response-note","label":"normal"}`, false},
		{"unknown_risk_is_not_a_verdict", `{"is_nsfw":null,"risk_level":"fixture-response-note"}`, false},
		{"recognized_review", `{"suggestion":" review ","label":"fixture-response-note"}`, true},
		{"recognized_risk", `{"risk_level":"HIGH","other":"future"}`, true},
		{"explicit_false_with_supported_schema_and_unknown_values", `{"is_nsfw":false,"risk_level":"future","other":"extension"}`, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			const ref = "fixture-returned-ref"
			var n atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n.Add(1)
				w.Header().Set("X-Request-ID", ref)
				_, _ = io.WriteString(w, tt.body)
			}))
			defer s.Close()
			o, err := NewClient("uapi-fixture-local-only").SetMaxRetries(4).SetImageNSFWURL(s.URL).
				ImageNSFW(context.Background(), ImageNSFWRequest{Image: []byte("synthetic"), ImageName: "owned.png"})
			if n.Load() != 1 {
				t.Fatalf("potentially billable POST count=%d, want 1", n.Load())
			}
			if tt.valid {
				if err != nil || o.HTTPStatus != 200 || o.RequestID != ref {
					t.Fatalf("known verdict was lost: %v", err)
				}
				return
			}
			var e *APIError
			if !errors.As(err, &e) || e.Code != NSFWResponseVerdictMissing || e.RequestID != ref || !errors.Is(err, ErrUpstream) {
				t.Fatalf("unsupported verdict accepted; status=%d error=%T", o.HTTPStatus, err)
			}
			if strings.Contains(err.Error(), ref) || strings.Contains(err.Error(), "fixture-response-note") {
				t.Fatal("untrusted response leaked in diagnostic")
			}
		})
	}
}
