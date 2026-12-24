package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	f01static "github.com/itihey/tikuAdapter/internal/api/testdata/f01static"
)

func TestSPAShellAlwaysReloadsCurrentHashedBundles(t *testing.T) {
	gin.SetMode(gin.TestMode)
	index, err := f01static.Files.ReadFile("dist/index.html")
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	SetWebRouter(f01static.Files, index, router)

	shell := httptest.NewRecorder()
	router.ServeHTTP(shell, httptest.NewRequest(http.MethodGet, "/scripts", nil))
	if shell.Code != http.StatusOK || shell.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("SPA shell returned %d with Cache-Control %q", shell.Code, shell.Header().Get("Cache-Control"))
	}
	asset := httptest.NewRecorder()
	router.ServeHTTP(asset, httptest.NewRequest(http.MethodGet, "/js/app.a1b2c3d4.js", nil))
	if asset.Code != http.StatusOK || asset.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Fatalf("hashed JS asset returned %d with Cache-Control %q", asset.Code, asset.Header().Get("Cache-Control"))
	}
}
