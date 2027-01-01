package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/internal/testfixture/agreements"
	"gorm.io/gorm"
)

func TestScriptRunLogStreamingSnapshotsUpdateOneLaunch(t *testing.T) {
	db, owner, _, version := localHTTPControllerFixture(t)
	if err := db.AutoMigrate(&entity.ClientRunLog{}, &entity.IdempotencyRecord{}); err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	agreements.Publish(t, db)
	release, err := (service.AgreementStore{DB: db, Scope: service.ClientKindExamClient}).Current()
	if err != nil {
		t.Fatal(err)
	}
	item, err := service.CreateUserScriptWithDB(db, owner, service.CreateUserScriptInput{
		Name: "stream log", VersionID: version.ID, BillingMode: entity.ScriptBillingModeEscrow,
		LauncherOrigin: &service.ScriptLauncherOrigin{Host: "runlog.example", HTTPS: true},
		Agreement:      &service.ScriptAgreementAcceptance{Accepted: true, Version: release.Version, ContentHash: service.AgreementContentHash(release.Body)},
	})
	if err != nil {
		t.Fatal(err)
	}
	address, err := url.Parse(item.DownloadURL)
	if err != nil {
		t.Fatal(err)
	}
	grant, err := service.IssuePublicScriptExchangeTokenByLocatorWithDB(db, address.Host, address.Path, 0)
	if err != nil {
		t.Fatal(err)
	}
	exchange, err := service.ExchangeScriptTokenWithDB(db, item.ShortCode, grant.Token)
	if err != nil {
		t.Fatal(err)
	}
	identity := strings.Repeat("ab", 32)
	lease, err := service.ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, exchange.ActivationToken, identity, "127.0.0.1", 0)
	if err != nil {
		t.Fatal(err)
	}
	previousFiles := extensionLogFiles
	extensionLogFiles = extensionlogs.New(filepath.Join(t.TempDir(), "private"))
	t.Cleanup(func() { extensionLogFiles = previousFiles })
	previousPolicy := clientRunLogPolicy
	clientRunLogPolicy = func() (extensionlogs.Policy, error) {
		return extensionlogs.Policy{Enabled: true, RetentionDays: 7, MaxSize: 10, MaxUnit: "MB"}, nil
	}
	t.Cleanup(func() { clientRunLogPolicy = previousPolicy })
	previousDiagnosticDB := diagnosticDB
	diagnosticDB = func() *gorm.DB { return db }
	t.Cleanup(func() { diagnosticDB = previousDiagnosticDB })
	router := gin.New()
	if err := router.SetTrustedProxies(nil); err != nil {
		t.Fatal(err)
	}
	router.POST("/api/extension-logs/script-run-log", ScriptDiagnosticRunLog)
	upload := func(text string, truncated, inProgress bool) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(map[string]any{
			"version": "6.4.0", "text": text, "truncated": truncated, "in_progress": inProgress,
		})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "https://runlog.example/api/extension-logs/script-run-log", strings.NewReader(string(body)))
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("Authorization", "Bearer "+lease.Token)
		req.Header.Set("X-Script-Identity", identity)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	first := "2026-12-31T01:02:03.000Z [info] [start] Native host started\n"
	second := first + "2026-12-31T01:02:04.000Z [info] [launch] Owned client started\n"
	final := second + "2026-12-31T01:03:00.000Z [info] [stop] self-destruct (reason=fullscreen-exit)\n"
	if rec := upload(first, false, true); rec.Code != http.StatusNoContent {
		t.Fatalf("first streaming snapshot returned %d: %s", rec.Code, rec.Body.String())
	}
	if rec := upload(second, false, true); rec.Code != http.StatusNoContent {
		t.Fatalf("grown streaming snapshot returned %d: %s", rec.Code, rec.Body.String())
	}
	var rows []entity.ClientRunLog
	if err := db.Find(&rows).Error; err != nil || len(rows) != 1 || !rows[0].InProgress || rows[0].Text != second || rows[0].LineCount != 2 {
		t.Fatalf("in-progress rows=%+v err=%v", rows, err)
	}
	id := rows[0].ID
	if rec := upload(first, false, true); rec.Code != http.StatusConflict {
		t.Fatalf("stale snapshot returned %d: %s", rec.Code, rec.Body.String())
	}
	if rec := upload(final, false, false); rec.Code != http.StatusNoContent {
		t.Fatalf("final snapshot returned %d: %s", rec.Code, rec.Body.String())
	}
	var finished entity.ClientRunLog
	if err := db.First(&finished, id).Error; err != nil || finished.InProgress || finished.Text != final || finished.LineCount != 3 {
		t.Fatalf("finalized row=%+v err=%v", finished, err)
	}
	if rec := upload(final+"late rewrite\n", false, false); rec.Code != http.StatusConflict {
		t.Fatalf("post-final rewrite returned %d: %s", rec.Code, rec.Body.String())
	}
	var count int64
	if err := db.Model(&entity.ClientRunLog{}).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("streaming rows=%d err=%v", count, err)
	}
}

func TestScriptRunLogFinalUploadSucceedsAfterClientEndedLeaseWithoutBlockingRestart(t *testing.T) {
	db, owner, _, version := localHTTPControllerFixture(t)
	if err := db.AutoMigrate(&entity.ClientRunLog{}, &entity.IdempotencyRecord{}); err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	agreements.Publish(t, db)
	release, err := (service.AgreementStore{DB: db, Scope: service.ClientKindExamClient}).Current()
	if err != nil {
		t.Fatal(err)
	}
	item, err := service.CreateUserScriptWithDB(db, owner, service.CreateUserScriptInput{
		Name: "grace log", VersionID: version.ID, BillingMode: entity.ScriptBillingModeEscrow,
		LauncherOrigin: &service.ScriptLauncherOrigin{Host: "runlog.example", HTTPS: true},
		Agreement:      &service.ScriptAgreementAcceptance{Accepted: true, Version: release.Version, ContentHash: service.AgreementContentHash(release.Body)},
	})
	if err != nil {
		t.Fatal(err)
	}
	address, err := url.Parse(item.DownloadURL)
	if err != nil {
		t.Fatal(err)
	}
	issueAndActivate := func(id string) service.ScriptRunSessionGrant {
		t.Helper()
		grant, err := service.IssuePublicScriptExchangeTokenByLocatorWithDB(db, address.Host, address.Path, 0)
		if err != nil {
			t.Fatal(err)
		}
		ex, err := service.ExchangeScriptTokenWithDB(db, item.ShortCode, grant.Token)
		if err != nil {
			t.Fatal(err)
		}
		lease, err := service.ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, ex.ActivationToken, id, "127.0.0.1", 0)
		if err != nil {
			t.Fatal(err)
		}
		return lease
	}
	idA, idB := strings.Repeat("aa", 32), strings.Repeat("bb", 32)
	leaseA := issueAndActivate(idA)

	// Old EXE releases lease FIRST immediately on crash/exit.
	if err := service.EndScriptRunSessionWithDB(db, item.ShortCode, "Bearer "+leaseA.Token, idA, "127.0.0.1", address.Host); err != nil {
		t.Fatalf("end leaseA: %v", err)
	}
	// User immediately restarts on weak network -> new lease B activates right away with zero 409!
	leaseB := issueAndActivate(idB)
	if leaseB.Token == leaseA.Token {
		t.Fatal("expected distinct replacement lease")
	}

	previousFiles := extensionLogFiles
	extensionLogFiles = extensionlogs.New(filepath.Join(t.TempDir(), "private"))
	t.Cleanup(func() { extensionLogFiles = previousFiles })
	previousPolicy := clientRunLogPolicy
	clientRunLogPolicy = func() (extensionlogs.Policy, error) {
		return extensionlogs.Policy{Enabled: true, RetentionDays: 7, MaxSize: 10, MaxUnit: "MB"}, nil
	}
	t.Cleanup(func() { clientRunLogPolicy = previousPolicy })
	previousDiagnosticDB := diagnosticDB
	diagnosticDB = func() *gorm.DB { return db }
	t.Cleanup(func() { diagnosticDB = previousDiagnosticDB })
	router := gin.New()
	if err := router.SetTrustedProxies(nil); err != nil {
		t.Fatal(err)
	}
	router.GET("/api/extension-logs/script-ready", ScriptDiagnosticReady)
	router.POST("/api/extension-logs/script-run-log", ScriptDiagnosticRunLog)

	// GET script-ready remains strictly active-lease-only (returns 401 once ended).
	readyReq := httptest.NewRequest(http.MethodGet, "https://runlog.example/api/extension-logs/script-ready", nil)
	readyReq.RemoteAddr = "127.0.0.1:1234"
	readyReq.Header.Set("Authorization", "Bearer "+leaseA.Token)
	readyReq.Header.Set("X-Script-Identity", idA)
	readyRec := httptest.NewRecorder()
	router.ServeHTTP(readyRec, readyReq)
	if readyRec.Code != http.StatusUnauthorized {
		t.Fatalf("GET script-ready after client_ended returned %d, want 401", readyRec.Code)
	}

	postLog := func(inProgress bool, text string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{"version": "6.4.0", "text": text, "truncated": false, "in_progress": inProgress})
		req := httptest.NewRequest(http.MethodPost, "https://runlog.example/api/extension-logs/script-run-log", strings.NewReader(string(body)))
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("Authorization", "Bearer "+leaseA.Token)
		req.Header.Set("X-Script-Identity", idA)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	// Streaming in_progress=true on an already-ended lease must still be rejected.
	if rec := postLog(true, "streaming line\n"); rec.Code == http.StatusNoContent {
		t.Fatalf("in_progress upload must not be admitted after client_ended")
	}
	// Final sealed upload (in_progress=false) succeeds even though leaseB is now active!
	if rec := postLog(false, "2026-12-31T13:50:00.000Z [错误] [进程崩溃] 闪退后封口日志\n"); rec.Code != http.StatusNoContent {
		t.Fatalf("final log upload within 60s post-end grace returned %d: %s", rec.Code, rec.Body.String())
	}
}

func TestScriptRunLogDebugModeUploadsWhenGlobalPolicyDisabled(t *testing.T) {
	db, owner, admin, version := localHTTPControllerFixture(t)
	if err := db.AutoMigrate(&entity.ClientRunLog{}, &entity.IdempotencyRecord{}); err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	agreements.Publish(t, db)
	release, err := (service.AgreementStore{DB: db, Scope: service.ClientKindExamClient}).Current()
	if err != nil {
		t.Fatal(err)
	}
	// Normal script (debugMode off) and admin-debugged script (debugMode on).
	normalScript, err := service.CreateUserScriptWithDB(db, owner, service.CreateUserScriptInput{
		Name: "normal script", VersionID: version.ID, BillingMode: entity.ScriptBillingModeEscrow,
		LauncherOrigin: &service.ScriptLauncherOrigin{Host: "runlog.example", HTTPS: true},
		Agreement:      &service.ScriptAgreementAcceptance{Accepted: true, Version: release.Version, ContentHash: service.AgreementContentHash(release.Body)},
	})
	if err != nil {
		t.Fatal(err)
	}
	debugScript, err := service.CreateUserScriptWithDB(db, owner, service.CreateUserScriptInput{
		Name: "debug script", VersionID: version.ID, BillingMode: entity.ScriptBillingModeEscrow,
		LauncherOrigin: &service.ScriptLauncherOrigin{Host: "runlog.example", HTTPS: true},
		Agreement:      &service.ScriptAgreementAcceptance{Accepted: true, Version: release.Version, ContentHash: service.AgreementContentHash(release.Body)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.UpdateUserScriptWithDB(db, admin, debugScript.ID, service.UpdateUserScriptInput{
		Parameters: map[string]any{service.ScriptDebugModeParameterKey: true},
	}); err != nil {
		t.Fatalf("admin enable debugMode: %v", err)
	}

	activate := func(item service.ScriptListItem, id string) service.ScriptRunSessionGrant {
		t.Helper()
		address, err := url.Parse(item.DownloadURL)
		if err != nil {
			t.Fatal(err)
		}
		grant, err := service.IssuePublicScriptExchangeTokenByLocatorWithDB(db, address.Host, address.Path, 0)
		if err != nil {
			t.Fatal(err)
		}
		ex, err := service.ExchangeScriptTokenWithDB(db, item.ShortCode, grant.Token)
		if err != nil {
			t.Fatal(err)
		}
		lease, err := service.ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, ex.ActivationToken, id, "127.0.0.1", 0)
		if err != nil {
			t.Fatal(err)
		}
		return lease
	}
	normalID, debugID := strings.Repeat("11", 32), strings.Repeat("22", 32)
	normalLease := activate(normalScript, normalID)
	debugLease := activate(debugScript, debugID)

	previousFiles := extensionLogFiles
	extensionLogFiles = extensionlogs.New(filepath.Join(t.TempDir(), "private"))
	t.Cleanup(func() { extensionLogFiles = previousFiles })
	// Global diagnostic log collection is OFF!
	if err := extensionLogFiles.SetPolicy(extensionlogs.Policy{Enabled: false, RetentionDays: 7, MaxSize: 10, MaxUnit: "MB"}); err != nil {
		t.Fatal(err)
	}
	previousPolicy := clientRunLogPolicy
	clientRunLogPolicy = func() (extensionlogs.Policy, error) {
		return extensionlogs.Policy{Enabled: false, RetentionDays: 7, MaxSize: 10, MaxUnit: "MB"}, nil
	}
	t.Cleanup(func() { clientRunLogPolicy = previousPolicy })
	previousDiagnosticDB := diagnosticDB
	diagnosticDB = func() *gorm.DB { return db }
	t.Cleanup(func() { diagnosticDB = previousDiagnosticDB })

	router := gin.New()
	if err := router.SetTrustedProxies(nil); err != nil {
		t.Fatal(err)
	}
	router.GET("/api/extension-logs/script-ready", ScriptDiagnosticReady)
	router.POST("/api/extension-logs/script-run-log", ScriptDiagnosticRunLog)

	getReady := func(token, identity string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "https://runlog.example/api/extension-logs/script-ready", nil)
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Script-Identity", identity)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	postRunLog := func(token, identity, text string, inProgress bool) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{"version": "6.4.0", "text": text, "truncated": false, "in_progress": inProgress})
		req := httptest.NewRequest(http.MethodPost, "https://runlog.example/api/extension-logs/script-run-log", strings.NewReader(string(body)))
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Script-Identity", identity)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// Normal script respects disabled policy.
	if rec := getReady(normalLease.Token, normalID); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"enabled":false`) {
		t.Fatalf("normal script ready should be disabled when policy is off, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := postRunLog(normalLease.Token, normalID, "normal line\n", false); rec.Code == http.StatusNoContent {
		t.Fatalf("normal script run-log must be rejected when global policy is off")
	}

	// Debug script bypasses disabled global policy and preserves exact 2-field ready JSON contract.
	debugReady := getReady(debugLease.Token, debugID)
	var readyBody map[string]any
	if debugReady.Code != http.StatusOK || json.Unmarshal(debugReady.Body.Bytes(), &readyBody) != nil ||
		len(readyBody) != 2 || readyBody["enabled"] != true || readyBody["content_hash"] != service.AgreementContentHash(release.Body) {
		t.Fatalf("debug script ready response = %d %s", debugReady.Code, debugReady.Body.String())
	}
	rawDebugLog := "2026-12-31T14:00:00.000Z [信息] [控制台] console.log（上下文=1）：unfiltered debug output https://example.test/exam?a=1\n"
	finalDebugLog := rawDebugLog + "2026-12-31T14:00:01.000Z [错误] [页面运行] TypeError: raw error stack at thirdParty (https://cdn.example/app.js:10:2)\n"
	if rec := postRunLog(debugLease.Token, debugID, rawDebugLog, true); rec.Code != http.StatusNoContent {
		t.Fatalf("debug script streaming run-log failed with policy off: %d %s", rec.Code, rec.Body.String())
	}
	if rec := postRunLog(debugLease.Token, debugID, finalDebugLog, false); rec.Code != http.StatusNoContent {
		t.Fatalf("debug script final run-log failed with policy off: %d %s", rec.Code, rec.Body.String())
	}
	var rows []entity.ClientRunLog
	if err := db.Find(&rows).Error; err != nil || len(rows) != 1 || rows[0].Text != finalDebugLog || rows[0].InProgress {
		t.Fatalf("expected persisted full debug log, got rows=%+v err=%v", rows, err)
	}
}
