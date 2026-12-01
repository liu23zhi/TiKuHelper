package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/middleware"
	"github.com/itihey/tikuAdapter/internal/service"
)

func TestDiagnosticStatusRequiresConfiguredSiteHostBeforeCORS(t *testing.T) {
	if err := service.ConfigureSiteHosts([]string{"fixture.example.test"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.ConfigureSiteHosts(nil) })
	extensionID := strings.Repeat("a", 32)
	t.Setenv("EXTENSION_EDGE_ID", extensionID)
	t.Setenv("EXTENSION_CHROME_ID", "")
	origin := "chrome-extension://" + extensionID
	router := gin.New()
	router.Use(ScriptHostBoundary(nil), middleware.CORS)
	for _, path := range []string{"/api/extension-logs/status", "/api/extension-logs/status/admission"} {
		var calls int
		router.POST(path, func(c *gin.Context) {
			calls++
			c.Status(http.StatusAccepted)
		})
		for _, tc := range []struct {
			host, method string
			status       int
			shared       string
			reached      bool
		}{
			{"fixture.example.test", "POST", 202, origin, true},
			{"fixture.example.test", "OPTIONS", 204, origin, false},
			{"localhost", "POST", 404, "", false},
			{"localhost", "OPTIONS", 404, "", false},
			{"unlisted.example.test", "POST", 404, "", false},
			{"unlisted.example.test", "OPTIONS", 404, "", false},
		} {
			query := "?mode=extension"
			if path == "/api/extension-logs/status" {
				query += "&device_id=fixture-device"
			}
			req := httptest.NewRequest(tc.method, "https://"+tc.host+path+query, nil)
			req.Header.Set("Origin", origin)
			req.Header.Set("X-Forwarded-Host", "fixture.example.test")
			if tc.method == http.MethodOptions {
				req.Header.Set("Access-Control-Request-Method", "POST")
			}
			before := calls
			w := httptest.NewRecorder()
			router.ServeHTTP(w, req)
			if w.Code != tc.status || w.Header().Get("Access-Control-Allow-Origin") != tc.shared || (calls != before) != tc.reached {
				t.Errorf("%s %s%s status=%d headers=%v reached=%v", tc.method, tc.host, path, w.Code, w.Header(), calls != before)
			}
		}
	}
}

func TestDiagnosticStatusUsesOnlyVerifiedForwardedSource(t *testing.T) {
	for _, path := range []string{"/api/extension-logs/status", "/api/extension-logs/status/admission"} {
		for _, tc := range []struct {
			name, peer, mark, want string
			trusted, xff           []string
			gateway                bool
		}{
			{name: "direct", peer: "192.0.2.100:8080", xff: []string{"203.0.113.10"}, want: "192.0.2.100"},
			{name: "trusted standalone proxy", peer: "192.0.2.100:8080", xff: []string{"2001:db8::7"}, trusted: []string{"192.0.2.100"}, want: "2001:db8::7"},
			{name: "trusted standalone proxy missing forward", peer: "192.0.2.100:8080", trusted: []string{"192.0.2.100"}},
			{name: "trusted standalone proxy duplicate forward", peer: "192.0.2.100:8080", trusted: []string{"192.0.2.100"}, xff: []string{"203.0.113.10", "203.0.113.10"}},
			{name: "trusted standalone proxy malformed forward", peer: "192.0.2.100:8080", trusted: []string{"192.0.2.100"}, xff: []string{"203.0.113.10, 203.0.113.11"}},
			{name: "verified embedded gateway", peer: "127.0.0.1:8080", xff: []string{"203.0.113.10"}, trusted: []string{"127.0.0.1"}, mark: agreementGatewayMark, gateway: true, want: "203.0.113.10"},
			{name: "embedded gateway missing provenance", peer: "127.0.0.1:8080", xff: []string{"203.0.113.10"}, trusted: []string{"127.0.0.1"}, gateway: true},
			{name: "embedded gateway missing source", peer: "127.0.0.1:8080", trusted: []string{"127.0.0.1"}, mark: agreementGatewayMark, gateway: true},
			{name: "embedded gateway invalid source", peer: "127.0.0.1:8080", xff: []string{"192.0.2.999"}, trusted: []string{"127.0.0.1"}, mark: agreementGatewayMark, gateway: true},
			{name: "non-gateway peer", peer: "192.0.2.100:8080", xff: []string{"203.0.113.10"}, trusted: []string{"192.0.2.100"}, mark: agreementGatewayMark, gateway: true},
		} {
			t.Run(path+"/"+tc.name, func(t *testing.T) {
				r := gin.New()
				r.Use(AgreementSourcePolicy(tc.trusted, tc.gateway))
				for _, method := range []string{"POST", "OPTIONS", "GET"} {
					r.Handle(method, path, func(c *gin.Context) {
						got, set := c.Get(agreementSourceKey)
						if method == http.MethodGet {
							if set {
								t.Errorf("source marked for unrelated method: %v", got)
							}
						} else if !set || got != tc.want {
							t.Errorf("%s source=%v set=%v want %q", method, got, set, tc.want)
						}
						c.Status(http.StatusNoContent)
					})
					req := httptest.NewRequest(method, path, nil)
					req.RemoteAddr = tc.peer
					if tc.mark != "" {
						req.Header.Set("Forwarded", tc.mark)
					}
					for _, xff := range tc.xff {
						req.Header.Add("X-Forwarded-For", xff)
					}
					w := httptest.NewRecorder()
					r.ServeHTTP(w, req)
					if w.Code != http.StatusNoContent {
						t.Fatalf("source probe failed: %d", w.Code)
					}
				}
			})
		}
	}
}
