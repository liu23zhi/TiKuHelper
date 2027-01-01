package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/gin-gonic/gin"
	f01static "github.com/itihey/tikuAdapter/internal/api/testdata/f01static"
)

func TestEmbedFileSystemExistsRejectsDirectoriesDotfilesAndRootIndex(t *testing.T) {
	fs := embedFileSystem{
		FileSystem: http.FS(fstest.MapFS{
			"index.html":                      {Data: []byte("<html></html>")},
			".gitkeep":                        {Data: []byte("")},
			"firmware/.gitkeep":               {Data: []byte("")},
			"firmware/ch552-webhid/fw.bin":    {Data: []byte("bin")},
			"js/app.a1b2c3d4.js":              {Data: []byte("console.log(1)")},
			".well-known/acme-challenge/test": {Data: []byte("ok")},
		}),
	}

	for _, reject := range []string{
		"/",
		"/index.html",
		"/js",
		"/js/",
		"/firmware",
		"/firmware/",
		"/firmware/ch552-webhid",
		"/firmware/ch552-webhid/",
		"/.gitkeep",
		"/firmware/.gitkeep",
		"/missing.js",
	} {
		if fs.Exists("", reject) {
			t.Errorf("embedFileSystem.Exists(%q) = true, want false", reject)
		}
	}
	for _, allow := range []string{
		"/js/app.a1b2c3d4.js",
		"/firmware/ch552-webhid/fw.bin",
		"/.well-known/acme-challenge/test",
	} {
		if !fs.Exists("", allow) {
			t.Errorf("embedFileSystem.Exists(%q) = false, want true", allow)
		}
	}
}

func TestWebRouterRootNoStoreMissingFrontend503AndStaticAsset404(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	gin.SetMode(gin.TestMode)
	index, err := f01static.Files.ReadFile("dist/index.html")
	if err != nil {
		t.Fatal(err)
	}

	t.Run("built_frontend_root_gets_no_store_and_missing_assets_get_404", func(t *testing.T) {
		router := gin.New()
		SetWebRouter(f01static.Files, index, router)

		for _, spaPath := range []string{"/", "/index.html", "/login", "/scripts", "/adapter/tiku"} {
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, spaPath, nil))
			if w.Code != http.StatusOK || w.Body.String() != string(index) || w.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("SPA %s: code=%d cc=%q body=%q", spaPath, w.Code, w.Header().Get("Cache-Control"), w.Body.String())
			}
		}

		for _, assetPath := range []string{
			"/js", "/js/", "/css", "/css/", "/img", "/img/", "/fonts/", "/assets/",
			"/firmware", "/firmware/", "/firmware/ch552-webhid/", "/firmware/ch552-webhid/missing.bin",
			"/.gitkeep", "/firmware/.gitkeep",
			"/js/6262.7b0e412e.js", "/css/route-extension-updates.93b6fadd.css",
			"/js/app.a1b2c3d4.js.map", "/js/directory.aabbccdd.js",
			"/missing.js", "/missing.mjs", "/missing.css", "/missing.png", "/missing.svg",
			"/missing.woff2", "/missing.wasm", "/missing.hex", "/missing.json",
		} {
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, assetPath, nil))
			if w.Code != http.StatusNotFound {
				t.Errorf("missing static/dir %s: got %d (%q), want 404", assetPath, w.Code, w.Header().Get("Content-Type"))
			}
			if strings.Contains(w.Body.String(), "<html") {
				t.Errorf("missing static/dir %s leaked HTML body", assetPath)
			}
			if strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
				t.Errorf("missing static/dir %s must not be cached as immutable", assetPath)
			}
		}
	})

	t.Run("missing_frontend_root_and_index_return_503_while_missing_assets_return_404", func(t *testing.T) {
		router := gin.New()
		SetWebRouter(f01static.Files, nil, router)

		for _, spaPath := range []string{"/", "/index.html", "/adapter/profile"} {
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, spaPath, nil))
			if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "前端资源未就绪") {
				t.Errorf("missing frontend %s: got %d body=%q, want 503 missingFrontendHTML", spaPath, w.Code, w.Body.String())
			}
		}

		for _, assetPath := range []string{"/js/", "/css/", "/firmware/", "/.gitkeep", "/js/missing.12345678.js"} {
			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, assetPath, nil))
			if w.Code != http.StatusNotFound {
				t.Errorf("missing frontend asset %s: got %d, want 404", assetPath, w.Code)
			}
		}
	})
}
