package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/internal/middleware"
	"gorm.io/gorm"
)

func diagnosticPolicyAuditFixture(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { conn.Close() })
	if err := db.AutoMigrate(&entity.Log{}); err != nil {
		t.Fatal(err)
	}
	old := diagnosticDB
	diagnosticDB = func() *gorm.DB { return db }
	t.Cleanup(func() { diagnosticDB = old })
	return db
}

func TestExtensionLogPolicyAudit(t *testing.T) {
	db := diagnosticPolicyAuditFixture(t)
	old := extensionLogFiles
	root := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	extensionLogFiles = extensionlogs.New(root)
	t.Cleanup(func() { extensionLogFiles = old })

	r := gin.New()
	if err := r.SetTrustedProxies(nil); err != nil {
		t.Fatal(err)
	}
	const route = "/api/admin/extension-logs/settings"
	r.PUT(route, func(c *gin.Context) {
		c.Set("user", &entity.User{ID: 9, Username: "diagnostics admin", Role: c.GetHeader("X-Test-Role")})
		c.Set("transport_request_id", "policy-audit-fixture")
	}, middleware.RequireAdmin, SetExtensionLogPolicy)
	call := func(t *testing.T, role, body string, wantStatus int, wantPolicy extensionlogs.Policy) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPut, route, strings.NewReader(body))
		req.RemoteAddr = "192.0.2.5:8000"
		req.Header.Set("X-Test-Role", role)
		res := httptest.NewRecorder()
		r.ServeHTTP(res, req)
		if res.Code != wantStatus {
			t.Fatalf("policy request %s: got %d want %d body %s", body, res.Code, wantStatus, res.Body)
		}
		p, err := extensionLogFiles.EffectivePolicy()
		if err != nil || p != wantPolicy {
			t.Fatalf("stored policy %+v, want %+v, err=%v", p, wantPolicy, err)
		}
	}
	defaultPolicy := extensionlogs.Policy{Enabled: true, RetentionDays: 7, MaxGB: 10}
	shorter := extensionlogs.Policy{Enabled: false, RetentionDays: 3, MaxGB: 4}
	const change = `{"enabled":false,"retention_days":3,"max_gb":4}`
	const restore = `{"enabled":true,"retention_days":7,"max_gb":10}`

	t.Run("authorization and validation precede audit and mutation", func(t *testing.T) {
		call(t, "user", change, 403, defaultPolicy)
		call(t, "admin", `{"enabled":false,"retention_days":8,"max_gb":4}`, 400, defaultPolicy)
		var n int64
		if err := db.Model(&entity.Log{}).Count(&n).Error; err != nil || n != 0 {
			t.Fatalf("unexpected audit writes: %d (%v)", n, err)
		}
	})

	t.Run("audited change and policy restoration", func(t *testing.T) {
		var auditSaw []extensionlogs.Policy
		if err := db.Callback().Create().Before("gorm:create").Register("test:diagnostic_policy_before_write", func(tx *gorm.DB) {
			if _, ok := tx.Statement.Dest.(*entity.Log); ok {
				current, err := extensionLogFiles.EffectivePolicy()
				if err != nil {
					tx.AddError(err)
				} else {
					auditSaw = append(auditSaw, current)
				}
			}
		}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := db.Callback().Create().Remove("test:diagnostic_policy_before_write"); err != nil {
				t.Error(err)
			}
		})
		call(t, "admin", change, 200, shorter)
		call(t, "admin", restore, 200, defaultPolicy)
		if len(auditSaw) != 2 || auditSaw[0] != defaultPolicy || auditSaw[1] != shorter {
			t.Fatalf("audit must precede each setting write; saw %+v", auditSaw)
		}
		var logs []entity.Log
		if err := db.Where("module = ? AND action = ?", "agreement", logActionUpdate).Order("id").Find(&logs).Error; err != nil || len(logs) != 2 {
			t.Fatalf("expected change + restoration audits, got %d (%v)", len(logs), err)
		}
		for i, row := range logs {
			if row.UserID != 9 || row.Username != "diagnostics admin" || row.ClientIP != "192.0.2.5" || row.CorrelationID != "policy-audit-fixture" {
				t.Fatalf("missing authenticated actor or request correlation in audit %d", i)
			}
			var pair struct {
				Before string `json:"before"`
				After  string `json:"after"`
			}
			var outcome struct {
				Status string `json:"status"`
			}
			if json.Unmarshal([]byte(row.OldAnswer), &pair) != nil || json.Unmarshal([]byte(row.NewAnswer), &outcome) != nil ||
				outcome.Status != "requested" || pair.Before == "" || pair.After == "" || pair.Before == pair.After {
				t.Fatalf("expected typed intent and exact before/after audit: %s %s", row.OldAnswer, row.NewAnswer)
			}
			from, to := []string{"7 天 / 10 GB", "3 天 / 4 GB"}, []string{"3 天 / 4 GB", "7 天 / 10 GB"}
			if !strings.Contains(pair.Before, from[i]) || !strings.Contains(pair.After, to[i]) {
				t.Fatalf("reference values not captured: %+v", pair)
			}
		}
	})

	t.Run("audit outage blocks mutation", func(t *testing.T) {
		if err := db.Migrator().DropTable(&entity.Log{}); err != nil {
			t.Fatal(err)
		}
		call(t, "admin", change, 503, defaultPolicy)
	})
}
