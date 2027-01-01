package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/internal/middleware"
	"github.com/itihey/tikuAdapter/internal/service"
)

func TestGetExtensionLogPolicyDegradesOnCorruptSettingsFile(t *testing.T) {
	gin.SetMode(gin.TestMode)
	keepFiles := extensionLogFiles
	t.Cleanup(func() { extensionLogFiles = keepFiles })

	root := filepath.Join(t.TempDir(), "private")
	if err := os.MkdirAll(filepath.Join(root, "extension"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "extension", "settings.json"), []byte("{corrupt-policy"), 0o600); err != nil {
		t.Fatal(err)
	}
	extensionLogFiles = extensionlogs.New(root)

	// Underlying store still reports ErrPolicy so audit/receipt/run-log gates stay strict.
	if _, err := extensionLogFiles.EffectivePolicy(); err != extensionlogs.ErrPolicy {
		t.Fatalf("EffectivePolicy() = %v, want ErrPolicy", err)
	}

	r := gin.New()
	r.GET("/api/admin/extension-logs/settings", func(c *gin.Context) {
		c.Set("user", &entity.User{ID: 1, Role: "admin"})
	}, middleware.RequireAdmin, GetExtensionLogPolicy)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/admin/extension-logs/settings", nil))
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("GET corrupt settings = %d cc=%q body=%s", w.Code, w.Header().Get("Cache-Control"), w.Body.String())
	}
	var policy extensionlogs.Policy
	if err := json.Unmarshal(w.Body.Bytes(), &policy); err != nil {
		t.Fatalf("unmarshal degraded policy: %v (%s)", err, w.Body.String())
	}
	want := extensionlogs.Policy{Enabled: false, RetentionDays: 7, MaxSize: 10}
	if policy != want {
		t.Fatalf("degraded policy = %+v, want %+v", policy, want)
	}
}

func TestWriteAsyncTaskErrorUnsupportedTypeReturns500Not503(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	writeAsyncTaskError(c, service.ErrAsyncTaskTypeUnsupported)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("ErrAsyncTaskTypeUnsupported returned %d, want 500 (body=%s)", w.Code, w.Body.String())
	}
}
