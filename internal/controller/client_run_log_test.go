package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/internal/testfixture/agreements"
	"gorm.io/gorm"
)

func TestScriptRunLogUploadAndAdminView(t *testing.T) {
	db, owner, _, version := localHTTPControllerFixture(t)
	if err := db.AutoMigrate(&entity.ClientRunLog{}, &entity.IdempotencyRecord{}); err != nil {
		t.Fatal(err)
	}
	// Match the production SQLite pool. Writing through the outer DB handle
	// while WithScriptReadyConsent holds this only connection would deadlock
	// until the client's HTTP timeout.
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
		Name: "run log", VersionID: version.ID, BillingMode: entity.ScriptBillingModeEscrow,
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
	if err := db.Create(&entity.ClientRunLog{UserID: owner.ID, Mode: extensionlogs.ModeBrowser, LaunchID: "11111111-1111-4111-8111-111111111100",
		Text: strings.Repeat("x", 980), ByteCount: 980, ReceivedAt: time.Now().UTC().Add(-time.Minute), StartedAt: time.Now().UTC()}).Error; err != nil {
		t.Fatal(err)
	}
	previousPolicy := clientRunLogPolicy
	clientRunLogPolicy = func() (extensionlogs.Policy, error) {
		return extensionlogs.Policy{Enabled: true, RetentionDays: 7, MaxSize: 1, MaxUnit: "KB"}, nil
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
	router.GET("/api/admin/extension-logs/run-logs", AdminClientRunLogs)
	router.GET("/api/admin/extension-logs/run-logs/:id", AdminClientRunLog)
	text := "2026-12-25T01:02:03.000Z [info] [start] Native host started\n2026-12-25T01:02:04.000Z [info] [stop] client-exit\n"
	upload := func(token, proof, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "https://runlog.example/api/extension-logs/script-run-log", strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Script-Identity", proof)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	body, _ := json.Marshal(map[string]any{"version": "6.3.0", "text": text, "truncated": false})
	if rec := upload(lease.Token, identity, string(body)); rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
		t.Fatalf("upload returned %d: %s", rec.Code, rec.Body.String())
	}
	if rec := upload(lease.Token, identity, string(body)); rec.Code != http.StatusNoContent {
		t.Fatalf("idempotent retry returned %d: %s", rec.Code, rec.Body.String())
	}
	var logs []entity.ClientRunLog
	if err := db.Find(&logs).Error; err != nil || len(logs) != 1 {
		t.Fatalf("stored run logs=%d err=%v", len(logs), err)
	}
	entry := logs[0]
	if entry.Text != text || entry.LineCount != 2 || entry.ByteCount != len(text) ||
		!strings.HasPrefix(entry.DeviceKey, "h:") || len(entry.DeviceKey) != 66 {
		t.Fatalf("unexpected stored run log: %+v", entry)
	}
	if rec := upload(lease.Token, identity, strings.Replace(string(body), `Native host started`, `Native host changed`, 1)); rec.Code != http.StatusConflict {
		t.Fatalf("conflicting content returned %d: %s", rec.Code, rec.Body.String())
	}
	if rec := upload(lease.Token, strings.Repeat("cd", 32), string(body)); rec.Code == http.StatusNoContent {
		t.Fatal("wrong run identity uploaded a run log")
	}
	query := "/api/admin/extension-logs/run-logs?user_id=" + strconv.Itoa(int(owner.ID)) + "&mode=native_exam&launch_id=" + entry.LaunchID
	list := httptest.NewRecorder()
	router.ServeHTTP(list, httptest.NewRequest(http.MethodGet, query, nil))
	if list.Code != http.StatusOK {
		t.Fatalf("admin list returned %d: %s", list.Code, list.Body.String())
	}
	var listed struct {
		Entries []service.ClientRunLogSummary `json:"entries"`
		Next    string                        `json:"next_cursor"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &listed); err != nil || len(listed.Entries) != 1 || listed.Next != "" {
		t.Fatalf("admin list = %s, err=%v", list.Body.String(), err)
	}
	if listed.Entries[0].Lines != 2 || listed.Entries[0].Bytes != len(text) || strings.Contains(list.Body.String(), `"text"`) {
		t.Fatalf("admin list exposed wrong metadata: %s", list.Body.String())
	}
	detailRec := httptest.NewRecorder()
	router.ServeHTTP(detailRec, httptest.NewRequest(http.MethodGet, "/api/admin/extension-logs/run-logs/"+strconv.FormatInt(entry.ID, 10), nil))
	var detail service.ClientRunLogDetail
	if detailRec.Code != http.StatusOK || json.Unmarshal(detailRec.Body.Bytes(), &detail) != nil || detail.Text != text {
		t.Fatalf("admin detail returned %d: %s", detailRec.Code, detailRec.Body.String())
	}
}
