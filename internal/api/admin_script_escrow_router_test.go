package api

import (
	"testing"

	"github.com/gin-gonic/gin"
)

func TestSetAPIRouterRegistersAdminScriptEscrowRoutes(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	SetAPIRouter(r)
	want := map[string]bool{
		"GET /api/user/:id/script-escrows":                     false,
		"POST /api/user/:id/script-escrows/:scriptId/transfer": false,
	}
	for _, route := range r.Routes() {
		key := route.Method + " " + route.Path
		if _, ok := want[key]; ok {
			want[key] = true
		}
	}
	for route, found := range want {
		if !found {
			t.Errorf("expected %s in production router", route)
		}
	}
}
