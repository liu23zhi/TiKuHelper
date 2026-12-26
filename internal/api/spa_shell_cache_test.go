package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	f01static "github.com/itihey/tikuAdapter/internal/api/testdata/f01static"
)

func TestSPAShellAlwaysReloadsCurrentHashedBundles(t *testing.T) {
	// /scripts also goes through the public script lookup. Other router
	// tests may have closed their process-wide manager before this test.
	if !hostAdmissionChild(t) {
		return
	}
	gin.SetMode(gin.TestMode)
	index, err := f01static.Files.ReadFile("dist/index.html")
	if err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	SetWebRouter(f01static.Files, index, router)

	shell := httptest.NewRecorder()
	router.ServeHTTP(shell, httptest.NewRequest(http.MethodGet, "/scripts", nil))
	if shell.Code != http.StatusOK || shell.Body.String() != string(index) || shell.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("SPA shell returned %d with Cache-Control %q", shell.Code, shell.Header().Get("Cache-Control"))
	}
	asset := httptest.NewRecorder()
	router.ServeHTTP(asset, httptest.NewRequest(http.MethodGet, "/js/app.a1b2c3d4.js", nil))
	if asset.Code != http.StatusOK || asset.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Fatalf("hashed JS asset returned %d with Cache-Control %q", asset.Code, asset.Header().Get("Cache-Control"))
	}
}

func TestMissingFrontendPageIsSelfContained(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	SetWebRouter(f01static.Files, nil, router)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/adapter/profile", nil))
	if response.Code != http.StatusServiceUnavailable || !strings.HasPrefix(response.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("missing frontend returned %d %q", response.Code, response.Header().Get("Content-Type"))
	}
	page := response.Body.String()
	for _, text := range []string{"前端资源未就绪", "width=device-width", "npm run build", "cmd/adapter-service/dist/", "go build"} {
		if !strings.Contains(page, text) {
			t.Errorf("missing fallback text %q", text)
		}
	}
	if strings.Contains(page, "<script") || strings.Contains(page, "<link") {
		t.Error("missing frontend cannot rely on external bundles")
	}
}
