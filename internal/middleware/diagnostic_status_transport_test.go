package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/service"
)

func TestDiagnosticStatusScopedCORS(t *testing.T) {
	const edge = "chrome-extension://aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const chrome = "chrome-extension://bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	const approved = "authorization, content-type, x-agreement-device"
	t.Setenv("EXTENSION_EDGE_ID", strings.TrimPrefix(edge, "chrome-extension://"))
	t.Setenv("EXTENSION_CHROME_ID", strings.TrimPrefix(chrome, "chrome-extension://"))

	for _, route := range []struct{ path, query string }{
		{"/api/extension-logs/status", "&device_id=fixture-device"},
		{"/api/extension-logs/status/admission", ""},
	} {
		t.Run(route.path, func(t *testing.T) {
			var businessCalls int
			r := gin.New()
			r.Use(CORS)
			r.POST(route.path, func(c *gin.Context) {
				businessCalls++
				c.Status(http.StatusAccepted)
			})
			for _, tc := range []struct {
				name, method, query, preflightMethod, preflightHeaders, cookie string
				origins                                                        []string
				want                                                           int
				shared                                                         string
				reachesBusiness                                                bool
			}{
				{name: "Edge POST", method: "POST", query: "mode=extension", origins: []string{edge}, want: 202, shared: edge, reachesBusiness: true},
				{name: "Chrome POST", method: "POST", query: "mode=extension", origins: []string{chrome}, want: 202, shared: chrome, reachesBusiness: true},
				{name: "Edge preflight", method: "OPTIONS", query: "mode=extension", origins: []string{edge}, preflightMethod: "POST", preflightHeaders: approved, want: 204, shared: edge},
				{name: "native POST", method: "POST", query: "mode=native_browser", want: 202, reachesBusiness: true},
				{name: "native preflight disabled", method: "OPTIONS", query: "mode=native_browser", preflightMethod: "POST", want: 403},
				{name: "native does not take an Origin", method: "POST", query: "mode=native_browser", origins: []string{edge}, want: 403},
				{name: "empty Origin not absence", method: "POST", query: "mode=native_browser", origins: []string{""}, want: 403},
				{name: "extension Origin required", method: "POST", query: "mode=extension", want: 403},
				{name: "ordinary webpage not approved", method: "POST", query: "mode=extension", origins: []string{"https://example.invalid"}, want: 403},
				{name: "other extension not approved", method: "OPTIONS", query: "mode=extension", origins: []string{"chrome-extension://cccccccccccccccccccccccccccccccc"}, preflightMethod: "POST", preflightHeaders: approved, want: 403},
				{name: "opaque origin not approved", method: "POST", query: "mode=extension", origins: []string{"null"}, want: 403},
				{name: "duplicate origin not approved", method: "POST", query: "mode=extension", origins: []string{edge, edge}, want: 403},
				{name: "origin cannot have path", method: "POST", query: "mode=extension", origins: []string{edge + "/"}, want: 403},
				{name: "extension cookie prohibited", method: "POST", query: "mode=extension", origins: []string{edge}, cookie: "example=1", want: 403},
				{name: "native cookie prohibited", method: "POST", query: "mode=native_browser", cookie: "example=1", want: 403},
				{name: "preflight without requested method rejected", method: "OPTIONS", query: "mode=extension", origins: []string{edge}, want: 400},
				{name: "preflight for wrong method rejected", method: "OPTIONS", query: "mode=extension", origins: []string{edge}, preflightMethod: "PUT", want: 400},
				{name: "preflight with other header rejected", method: "OPTIONS", query: "mode=extension", origins: []string{edge}, preflightMethod: "POST", preflightHeaders: approved + ", X-Device-Id", want: 400},
				{name: "mode missing", method: "POST", query: "mode=", origins: []string{edge}, want: 400},
				{name: "mode duplicate", method: "POST", query: "mode=extension&mode=extension", origins: []string{edge}, want: 400},
				{name: "extra query fields forbidden", method: "POST", query: "mode=extension&unrelated=1", origins: []string{edge}, want: 400},
				{name: "duplicate status or extra admission device", method: "POST", query: "mode=extension&device_id=other-device", origins: []string{edge}, want: 400},
				{name: "query malformed", method: "POST", query: "mode=extension%xy", origins: []string{edge}, want: 400},
				{name: "unsupported mode", method: "POST", query: "mode=native_exam", origins: []string{edge}, want: 400},
				{name: "unsupported HTTP method", method: "GET", query: "mode=extension", origins: []string{edge}, want: 405},
			} {
				t.Run(tc.name, func(t *testing.T) {
					req := httptest.NewRequest(tc.method, route.path+"?"+tc.query+route.query, nil)
					for _, origin := range tc.origins {
						req.Header.Add("Origin", origin)
					}
					for name, value := range map[string]string{
						"Access-Control-Request-Method":  tc.preflightMethod,
						"Access-Control-Request-Headers": tc.preflightHeaders,
						"Cookie":                         tc.cookie,
					} {
						if value != "" {
							req.Header.Set(name, value)
						}
					}
					before := businessCalls
					res := httptest.NewRecorder()
					r.ServeHTTP(res, req)
					if res.Code != tc.want || res.Header().Get("Access-Control-Allow-Origin") != tc.shared {
						t.Fatalf("status %d headers %v, want %d and ACAO %q", res.Code, res.Header(), tc.want, tc.shared)
					}
					if (businessCalls == before+1) != tc.reachesBusiness || (!tc.reachesBusiness && businessCalls != before) {
						t.Fatalf("business calls %d→%d, expected reached=%v", before, businessCalls, tc.reachesBusiness)
					}
					if v := res.Header().Get("Access-Control-Allow-Credentials"); v != "" {
						t.Fatalf("unexpected credentialed CORS: %q", v)
					}
					if tc.want == http.StatusNoContent {
						if res.Header().Get("Access-Control-Allow-Headers") != "Authorization, Content-Type, X-Agreement-Device" ||
							res.Header().Get("Access-Control-Allow-Methods") != "POST" {
							t.Fatalf("wrong authorized CORS method/headers: %v", res.Header())
						}
						for _, vary := range []string{"Origin", "Access-Control-Request-Method", "Access-Control-Request-Headers"} {
							if !strings.Contains(strings.Join(res.Header().Values("Vary"), ", "), vary) {
								t.Fatalf("preflight must vary by %q: %v", vary, res.Header())
							}
						}
					} else if res.Header().Get("Access-Control-Allow-Headers") != "" || res.Header().Get("Access-Control-Allow-Methods") != "" {
						t.Fatalf("preflight metadata unexpectedly returned: %v", res.Header())
					}
				})
			}
		})
	}
}

func TestDiagnosticStatusCORSNoDefaultAndPreservesNeighbor(t *testing.T) {
	t.Setenv("EXTENSION_EDGE_ID", "")
	t.Setenv("EXTENSION_CHROME_ID", strings.Repeat("z", 32))
	r := gin.New()
	r.Use(CORS)
	for _, tc := range []struct {
		path, id string
		status   int
		origin   string
	}{
		{"/api/extension-logs/status?mode=extension&device_id=x", service.DefaultEdgeExtensionID, 403, ""},
		{"/api/extension-logs/status/admission?mode=extension", strings.Repeat("z", 32), 403, ""},
		{"/api/extension-logs/receipt-policy", service.DefaultEdgeExtensionID, 204, "*"},
		{"/api/extension-logs/batches", service.DefaultEdgeExtensionID, 204, "*"},
		{"/api/extension-logs/status/sibling", service.DefaultEdgeExtensionID, 204, "*"},
	} {
		req := httptest.NewRequest("OPTIONS", tc.path, nil)
		req.Header.Set("Origin", "chrome-extension://"+tc.id)
		req.Header.Set("Access-Control-Request-Method", "POST")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != tc.status || w.Header().Get("Access-Control-Allow-Origin") != tc.origin {
			t.Errorf("%s status=%d headers=%v, want %d ACAO %q", tc.path, w.Code, w.Header(), tc.status, tc.origin)
		}
	}
}
