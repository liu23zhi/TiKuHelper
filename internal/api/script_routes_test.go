package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestSetAPIRouterRegistersPublicScriptExchangeRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	SetAPIRouter(router)
	want := map[string]bool{
		"GET /api/script-command/:shortCode/exchange-script":  false,
		"POST /api/script-command/:shortCode/exchange-script": false,
		"GET /api/script-command/:shortCode/file":             false,
	}
	for _, route := range router.Routes() {
		if route.Path == "/api/script-long-addresses/:id/:linkID" || route.Path == "/api/script-long-addresses/:id/:linkID/" {
			t.Fatalf("removed status-query route %s %s must not be registered", route.Method, route.Path)
		}
		if _, ok := want[route.Method+" "+route.Path]; ok {
			want[route.Method+" "+route.Path] = true
		}
	}
	for route, found := range want {
		if !found {
			t.Fatalf("expected public script route %s", route)
		}
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/script-long-addresses/1/0123456789abcdef0123456789abcdef", nil)
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected removed status-query route to return 404, got %d", rec.Code)
	}
}
