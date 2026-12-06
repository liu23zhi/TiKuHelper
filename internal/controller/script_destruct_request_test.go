package controller

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

// Deliberately only send invalid inputs. The DB accessor cannot return a
// connection, so even a regression cannot modify a session or contact a client.
func TestScriptDestructHandlersRejectUnexpectedInputBeforeDB(t *testing.T) {
	old := scriptDB
	t.Cleanup(func() { scriptDB = old })
	dbCalls := 0
	scriptDB = func() *gorm.DB { dbCalls++; return nil }

	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("user", &entity.User{ID: 12, Role: "admin"}) })
	router.POST("/api/scripts/:id/destroy-clients", DestroyScriptClients)
	router.POST("/api/scripts/destroy-clients", DestroyAllScriptClients)
	const row = "/api/scripts/41/destroy-clients"
	const batch = "/api/scripts/destroy-clients"
	for _, test := range []struct {
		label, path, body string
		lengthZero        bool
	}{
		{label: "row query", path: row + "?scope=account"},
		{label: "row empty query", path: row + "?"},
		{label: "row JSON body", path: row, body: "{}"},
		{label: "row whitespace body", path: row, body: " "},
		{label: "row misleading body length", path: row, body: "x", lengthZero: true},
		{label: "batch query", path: batch + "?scope=account", body: `{"scope":"account"}`},
		{label: "batch empty query", path: batch + "?", body: `{"scope":"account"}`},
		{label: "batch missing body", path: batch},
		{label: "batch missing scope", path: batch, body: "{}"},
		{label: "batch wrong value type", path: batch, body: `{"scope":false}`},
		{label: "batch null value", path: batch, body: `{"scope":null}`},
		{label: "batch mis-cased field", path: batch, body: `{"Scope":"account"}`},
		{label: "batch unsupported scope", path: batch, body: `{"scope":"other"}`},
		{label: "batch extra field", path: batch, body: `{"scope":"account","payload":"synthetic input"}`},
		{label: "batch extra leading field", path: batch, body: `{"flag":true,"scope":"account"}`},
		{label: "batch duplicate scope", path: batch, body: `{"scope":"account","scope":"all"}`},
		{label: "batch trailing data", path: batch, body: `{"scope":"account"}null`},
		{label: "batch malformed end", path: batch, body: `{"scope":"account"}x`},
		{label: "batch arrays rejected", path: batch, body: `[{"scope":"account"}]`},
		{label: "batch oversized", path: batch, body: strings.Repeat(" ", 1024) + `{"scope":"account"}`},
	} {
		t.Run(test.label, func(t *testing.T) {
			var body io.Reader
			if test.body != "" {
				body = strings.NewReader(test.body)
			}
			req := httptest.NewRequest(http.MethodPost, test.path, body)
			if test.lengthZero {
				req.ContentLength = 0
			}
			resp := httptest.NewRecorder()
			before := dbCalls
			router.ServeHTTP(resp, req)
			if resp.Code != http.StatusBadRequest || dbCalls != before {
				t.Fatalf("invalid input: HTTP %d, DB accessor calls %d; want 400 and no DB access", resp.Code, dbCalls-before)
			}
		})
	}
}
