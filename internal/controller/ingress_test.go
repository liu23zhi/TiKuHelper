package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/pkg/model"
)

func executeSearchTask(request *http.Request) (model.SearchResponse, error) {
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = request
	return runDetachedSearch(ctx, recorder)
}

func TestVerifiedSchemeAppliesToCookieIssuanceAndSameOrigin(t *testing.T) {
	router := gin.New()
	router.Use(ScriptProxyHTTPS([]string{"192.0.2.8", "fd00::/64"}))
	router.GET("/", func(c *gin.Context) {
		setAuthCookie(c, "synthetic")
		clearAuthCookie(c)
		if !cookieRequestContextAllowed(c) {
			c.AbortWithStatus(403)
			return
		}
		c.Status(204)
	})
	for _, tc := range []struct {
		name, url, peer string
		proto           []string
		secure          bool
	}{
		{"direct TLS", "https://fixture.invalid/", "192.0.2.9:4788", []string{"http"}, true},
		{"spoofed header", "http://fixture.invalid/", "192.0.2.9:4788", []string{"https"}, false},
		{"trusted peer", "http://fixture.invalid/", "192.0.2.8:4788", []string{"https"}, true},
		{"trusted IPv6", "http://fixture.invalid/", "[fd00::1]:4788", []string{"https"}, true},
		{"ambiguous protocol", "http://fixture.invalid/", "192.0.2.8:4788", []string{"https", "https"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", tc.url, nil)
			r.RemoteAddr = tc.peer
			for _, v := range tc.proto {
				r.Header.Add("X-Forwarded-Proto", v)
			}
			r.Header.Set("Origin", "http://fixture.invalid")
			w := httptest.NewRecorder()
			router.ServeHTTP(w, r)
			if (w.Code == 403) != tc.secure {
				t.Fatalf("mismatched origin check: %d", w.Code)
			}
			cookies := w.Result().Cookies()
			if len(cookies) != 2 || cookies[0].Secure != tc.secure || cookies[1].Secure != tc.secure {
				t.Fatalf("incorrect Secure cookie for %s", tc.name)
			}
		})
	}
}

func TestDetachedSearchCarriesOnlyAdmittedClientIP(t *testing.T) {
	router := gin.New()
	router.TrustedPlatform = "X-Test-Resolved-IP"
	if err := router.SetTrustedProxies(nil); err != nil {
		t.Fatal(err)
	}
	var worker *gin.Context
	router.POST("/api/search/tasks", func(c *gin.Context) {
		c.Set(privateClientHTTPKey, true)
		worker, _, _ = snapshotSearchExecution(c, "{}", context.WithoutCancel(c.Request.Context()))
		c.Request.Header.Set("X-Test-Resolved-IP", "192.0.2.99")
		c.Status(202)
	})
	r := httptest.NewRequest("POST", "http://[::1]:8060/api/search/tasks", nil)
	r.Header.Set("X-Test-Resolved-IP", "fd12::55")
	r.Header.Set("X-Forwarded-For", "198.51.100.2")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	if worker == nil || worker.ClientIP() != "fd12::55" || !worker.GetBool(privateClientHTTPKey) {
		t.Fatal("worker lost admitted source")
	}
}
