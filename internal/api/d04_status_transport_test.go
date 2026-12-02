package api

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/controller"
)

func TestD04StatusPreflightRequiresVerifiedTransport(t *testing.T) {
	origin := "chrome-extension://" + strings.Repeat("a", 32)
	t.Setenv("EXTENSION_CHROME_ID", strings.Repeat("a", 32))
	r := gin.New()
	r.Use(controller.ScriptProxyHTTPS([]string{"127.0.0.1"}), controller.AgreementSourcePolicy([]string{"127.0.0.1"}, true))
	SetAPIRouter(r)
	for _, tc := range []struct {
		name   string
		direct bool
		mark   bool
		proto  []string
		code   int
	}{
		{"direct verified TLS and source", true, true, nil, 204},
		{"verified proxy HTTPS", false, true, []string{"https"}, 204},
		{"plain HTTP", false, true, nil, 403},
		{"unverified source", true, false, nil, 503},
		{"ambiguous proxy scheme", false, true, []string{"https", "http"}, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodOptions, "/api/extension-logs/status?mode=extension&device_id=fixture-device", nil)
			req.RemoteAddr = "127.0.0.1:45678"
			req.Header.Set("Origin", origin)
			req.Header.Set("Access-Control-Request-Method", http.MethodPost)
			if tc.direct {
				req.TLS = &tls.ConnectionState{}
			}
			if tc.mark {
				req.Header.Set("Forwarded", "by=_tiku_agreement_gateway")
				req.Header.Set("X-Forwarded-For", "192.0.2.81")
			}
			for _, proto := range tc.proto {
				req.Header.Add("X-Forwarded-Proto", proto)
			}
			rr := httptest.NewRecorder()
			r.ServeHTTP(rr, req)
			if rr.Code != tc.code {
				t.Fatalf("HTTP %d, want %d; body %s", rr.Code, tc.code, rr.Body)
			}
			wantOrigin := ""
			if tc.code == 204 {
				wantOrigin = origin
			}
			if got := rr.Header().Get("Access-Control-Allow-Origin"); got != wantOrigin {
				t.Fatalf("allowed origin %q, want %q", got, wantOrigin)
			}
		})
	}
}
