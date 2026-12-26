package controller

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	if err := db.AutoMigrate(&entity.Log{}, &entity.ClientRunLog{}); err != nil {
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
	defaultPolicy := extensionlogs.Policy{Enabled: true, RetentionDays: 7, MaxSize: 10}
	shorter := extensionlogs.Policy{Enabled: false, RetentionDays: 3, MaxSize: 4}
	const change = `{"enabled":false,"retention_days":3,"max_gb":4}`
	const restore = `{"enabled":true,"retention_days":7,"max_gb":10}`

	t.Run("authorization and validation precede audit and mutation", func(t *testing.T) {
		call(t, "user", change, 403, defaultPolicy)
		call(t, "admin", `{"enabled":false,"retention_days":-1,"max_gb":4}`, 400, defaultPolicy)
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

func TestExtensionLogPolicyAuditAfterCleanupFailure(t *testing.T) {
	db := diagnosticPolicyAuditFixture(t)
	old := extensionLogFiles
	root := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	store := extensionlogs.New(root)
	extensionLogFiles = store
	t.Cleanup(func() { extensionLogFiles = old })

	const ownerID = 42
	meta := extensionlogs.Session{Mode: extensionlogs.ModeExtension, DeviceID: "owned-retention-fixture", Version: "dev",
		LaunchID: "00000000-0000-4000-8000-000000000000"}
	ctx := context.Background()
	now := time.Now().UTC()
	const oldBatchID = "00000000-0000-4000-8000-000000000001"
	for _, batch := range []extensionlogs.ReceiptBatch{
		{BatchID: oldBatchID, Entries: []extensionlogs.ReceiptEvent{{EventID: "00000000-0000-4000-8000-000000000003",
			EventSeq: 1, Time: now.Format("2006-01-02T15:04:05.000Z"), Level: "info", Event: "sync.failed"}}},
		{BatchID: "00000000-0000-4000-8000-000000000002", Entries: []extensionlogs.ReceiptEvent{{EventID: "00000000-0000-4000-8000-000000000004",
			EventSeq: 2, Time: now.Add(-48 * time.Hour).Format("2006-01-02T15:04:05.000Z"), Level: "info", Event: "sync.success"}}},
	} {
		if proof, err := store.AppendReceipt(ctx, ownerID, meta, batch); err != nil || proof.Stored != 1 {
			t.Fatalf("could not seed private receipt: stored=%d err=%v", proof.Stored, err)
		}
	}

	journalPath := filepath.Join(root, "client", ".diagnostic-receipts", "journal.sqlite")
	withJournal := func(use func(*gorm.DB)) {
		t.Helper()
		journal, err := gorm.Open(sqlite.Open(journalPath), &gorm.Config{})
		if err != nil {
			t.Fatal(err)
		}
		conn, err := journal.DB()
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		use(journal)
	}
	withJournal(func(journal *gorm.DB) {
		// Age only the private fixture's receiving clock. The expired event
		// has the newer event clock, which retention must not use.
		res := journal.Exec("UPDATE receipt_segments SET received_ms = ? WHERE batch_id = ?",
			now.Add(-4*24*time.Hour).UnixMilli(), oldBatchID)
		if res.Error != nil || res.RowsAffected != 1 {
			t.Fatalf("could not age one synthetic receipt: rows=%d err=%v", res.RowsAffected, res.Error)
		}
	})
	if err := store.Sweep(); err != nil {
		t.Fatal(err)
	}
	physicalRows := func(want int64) {
		t.Helper()
		withJournal(func(journal *gorm.DB) {
			var count int64
			if err := journal.Table("receipt_events").Count(&count).Error; err != nil || count != want {
				t.Fatalf("physical journal payloads=%d want=%d err=%v", count, want, err)
			}
		})
	}
	projection := func(wantOld bool) {
		t.Helper()
		paths, err := filepath.Glob(filepath.Join(root, "client", "Browser_extensions", "receipt_*.jsonl"))
		if err != nil || len(paths) != 1 {
			t.Fatalf("expected one private derived file, got %d: %v", len(paths), err)
		}
		raw, err := os.ReadFile(paths[0])
		if err != nil || !strings.Contains(string(raw), `"event":"sync.success"`) ||
			strings.Contains(string(raw), `"event":"sync.failed"`) != wantOld {
			t.Fatalf("derived file did not match the expected live/aged events: %v", err)
		}
	}

	r := gin.New()
	const settingPath = "/api/admin/extension-logs/settings"
	const readPath = "/api/admin/extension-logs/receipts"
	actor := func(c *gin.Context) {
		c.Set("user", &entity.User{ID: 9, Username: "fixture admin", Role: "admin"})
		c.Set("transport_request_id", "policy-cleanup-failure-fixture")
	}
	r.PUT(settingPath, actor, middleware.RequireAdmin, SetExtensionLogPolicy)
	r.GET(settingPath, actor, middleware.RequireAdmin, GetExtensionLogPolicy)
	r.GET(readPath, actor, middleware.RequireAdmin, AdminDiagnosticReceiptLogs)
	call := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		return w
	}
	canonicalRows := func(want int) {
		t.Helper()
		w := call(http.MethodGet, readPath+"?user_id=42", "")
		var page extensionlogs.UnifiedDiagnosticPage
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &page) != nil || len(page.Entries) != want ||
			page.Entries[0].Event != "sync.success" {
			t.Fatalf("canonical listing did not return %d rows with the live event first: %d %s", want, w.Code, w.Body)
		}
	}

	canonicalRows(2)
	physicalRows(2)
	projection(true)
	// The 0700 private root still confines this test file. A local mode
	// misconfiguration makes journal maintenance fail after settings save.
	t.Cleanup(func() {
		if err := os.Chmod(journalPath, 0600); err != nil {
			t.Error(err)
		}
	})
	if err := os.Chmod(journalPath, 0640); err != nil {
		t.Fatal(err)
	}
	put := call(http.MethodPut, settingPath, `{"enabled":true,"retention_days":3,"max_gb":10}`)
	if put.Code != http.StatusServiceUnavailable || !strings.Contains(put.Body.String(), "日志策略未完全应用，请刷新后核实") {
		t.Fatalf("partial policy application must not report success: %d %s", put.Code, put.Body)
	}
	got := call(http.MethodGet, settingPath, "")
	wantPolicy := extensionlogs.Policy{Enabled: true, RetentionDays: 3, MaxSize: 10}
	var policy extensionlogs.Policy
	if got.Code != http.StatusOK || json.Unmarshal(got.Body.Bytes(), &policy) != nil || policy != wantPolicy {
		t.Fatalf("refresh did not show the already-persisted settings: %d %s", got.Code, got.Body)
	}

	assertRequestedOnly := func() {
		t.Helper()
		var rows []entity.Log
		if err := db.Find(&rows).Error; err != nil || len(rows) != 1 ||
			rows[0].Module != "agreement" || rows[0].Action != logActionUpdate || rows[0].UserID != 9 ||
			rows[0].CorrelationID != "policy-cleanup-failure-fixture" {
			t.Fatalf("expected only the authenticated policy intent audit: count=%d err=%v", len(rows), err)
		}
		var audit struct {
			Before string `json:"before"`
			After  string `json:"after"`
		}
		var outcome struct {
			Status string `json:"status"`
		}
		if json.Unmarshal([]byte(rows[0].OldAnswer), &audit) != nil || json.Unmarshal([]byte(rows[0].NewAnswer), &outcome) != nil ||
			audit.Before != "开启 / 7 天 / 10 GB" || audit.After != "开启 / 3 天 / 10 GB" || outcome.Status != "requested" {
			t.Fatal("audit did not distinguish the saved policy intent from completed cleanup")
		}
	}
	assertRequestedOnly()

	if err := os.Chmod(journalPath, 0600); err != nil {
		t.Fatal(err)
	}
	canonicalRows(1) // listing uses the new policy before physical repair
	physicalRows(2)
	projection(true)
	if err := store.Sweep(); err != nil {
		t.Fatal(err)
	}
	canonicalRows(1)
	physicalRows(1)
	projection(false)
	assertRequestedOnly()
	t.Log("admin PUT 503, persisted GET 3d, audit requested only; canonical 2→1 before repair, SQLite/JSONL 2→1 after repair")
}

// Audit attribution uses the same verified transport as agreement operations,
// but only for the policy write; the read, neighboring routes and CORS are not
// agreement credential endpoints.
func TestExtensionLogPolicyAuditVerifiedGatewaySource(t *testing.T) {
	db := diagnosticPolicyAuditFixture(t)
	old := extensionLogFiles
	work := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(work, 0700); err != nil {
		t.Fatal(err)
	}
	extensionLogFiles = extensionlogs.New(work)
	t.Cleanup(func() { extensionLogFiles = old })
	const route = "/api/admin/extension-logs/settings"
	const source = "192.0.2.7"

	type scopeCase struct {
		name, peer, mark, xff, want string
		gateway                     bool
		trusted                     []string
	}
	for _, tc := range []scopeCase{
		{"verified embedded gateway", "127.0.0.1:8031", agreementGatewayMark, source, source, true, []string{"127.0.0.1/32"}},
		{"old gateway no marker", "127.0.0.1:8032", "", source, "", true, []string{"127.0.0.1/32"}},
		{"ambiguous gateway source", "127.0.0.1:8033", agreementGatewayMark, "192.0.2.7, 192.0.2.8", "", true, []string{"127.0.0.1/32"}},
		{"marker not from embedded gateway", "192.0.2.86:8034", agreementGatewayMark, source, "", true, []string{"127.0.0.1/32", "192.0.2.86/32"}},
		{"configured standalone proxy", "198.51.100.20:8035", "", source, source, false, []string{"198.51.100.20/32"}},
		{"direct browser peer", "192.0.2.50:8036", agreementGatewayMark, source, "192.0.2.50", false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := gin.New()
			if err := r.SetTrustedProxies(nil); err != nil {
				t.Fatal(err)
			}
			r.Use(AgreementSourcePolicy(tc.trusted, tc.gateway))
			r.PUT(route, func(c *gin.Context) {
				c.Set("user", &entity.User{ID: 9, Username: "audit admin", Role: "admin"})
			}, middleware.RequireAdmin, SetExtensionLogPolicy)
			r.GET(route, func(c *gin.Context) {
				if _, ok := c.Get(agreementSourceKey); ok {
					t.Error("read route must not enter agreement source policy")
				}
				c.Status(http.StatusNoContent)
			})
			for _, call := range []struct {
				method, payload string
				wantStatus      int
			}{
				{http.MethodGet, "", http.StatusNoContent},
				{http.MethodPut, `{"enabled":false,"retention_days":3,"max_gb":4}`, http.StatusOK},
			} {
				req := httptest.NewRequest(call.method, route, strings.NewReader(call.payload))
				req.RemoteAddr = tc.peer
				if tc.mark != "" {
					req.Header.Set("Forwarded", tc.mark)
				}
				req.Header.Set("X-Forwarded-For", tc.xff)
				res := httptest.NewRecorder()
				r.ServeHTTP(res, req)
				if res.Code != call.wantStatus {
					t.Fatalf("%s = %d, want %d (%s)", call.method, res.Code, call.wantStatus, res.Body)
				}
			}
			var row entity.Log
			if err := db.Where("module = ? AND action = ?", "agreement", logActionUpdate).Last(&row).Error; err != nil {
				t.Fatal("audit does not exist")
			}
			if row.ClientIP != tc.want || row.UserID != 9 {
				t.Fatalf("audit address %q actor %d, want %q actor 9", row.ClientIP, row.UserID, tc.want)
			}
		})
	}
}
