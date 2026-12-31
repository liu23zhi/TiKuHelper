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
