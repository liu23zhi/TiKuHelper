package controller

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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

func TestNativeBrowserRunLogUploadAndAdminView(t *testing.T) {
	db := newSearchControllerTestDB(t)
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	if err := db.AutoMigrate(&entity.ClientRunLog{}); err != nil {
		t.Fatal(err)
	}
	agreements.Publish(t, db)
	owner := seedControllerUser(t, db, 0, "native-browser-owner", "user")
	const token = "tk_native_browser_run_log_fixture"
	digest := sha256.Sum256([]byte(token))
	if err := db.Create(&entity.AccessToken{UserID: owner.ID, TokenHash: hex.EncodeToString(digest[:]), Status: "enabled", TotalQuotaLimit: 20}).Error; err != nil {
		t.Fatal(err)
	}
	store := service.AgreementStore{DB: db, Scope: service.AgreementNativeBrowser}
	_, proof, err := store.Enroll()
	if err != nil {
		t.Fatal(err)
	}
	credentials := service.AgreementCredentials{Secret: proof, Authorization: "Bearer " + token, IP: "127.0.0.1"}
	pending, err := store.DecisionStatus(credentials)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ApplyDecision(credentials, service.AgreementDecisionInput{Version: pending.Version,
		ContentHash: pending.ContentHash, Epoch: &pending.Epoch, Action: "accept", RequestID: "71cc7fae-4cf6-4904-91e8-9aa21522ea54"}); err != nil {
		t.Fatal(err)
	}
	previousPolicy := clientRunLogPolicy
	clientRunLogPolicy = func() (extensionlogs.Policy, error) {
		return extensionlogs.Policy{Enabled: true, RetentionDays: 7}, nil
	}
	t.Cleanup(func() { clientRunLogPolicy = previousPolicy })
	previousDB := diagnosticDB
	diagnosticDB = func() *gorm.DB { return db }
	t.Cleanup(func() { diagnosticDB = previousDB })
	router := gin.New()
	if err := router.SetTrustedProxies(nil); err != nil {
		t.Fatal(err)
	}
	router.POST(nativeBrowserRunLogPath, NativeBrowserDiagnosticRunLog)
	router.GET("/api/admin/extension-logs/run-logs", AdminClientRunLogs)
	router.GET("/api/admin/extension-logs/run-logs/:id", AdminClientRunLog)
	started := time.Now().Add(-time.Minute).UTC().Truncate(time.Second)
	text := "2026-12-25T01:02:03.000Z [info] [start] Native multi-browser session started\n2026-12-25T01:02:04.000Z [info] [stop] Browser process exited\n"
	body, _ := json.Marshal(map[string]any{"version": "6.3.1", "text": text, "truncated": false,
		"device_id": "host-fixture", "browser_id": "22222222-3333-4444-8555-666666666666",
		"launch_id": "11111111-1111-4111-8111-111111111111", "started_at": started.Format(time.RFC3339Nano)})
	upload := func(secret, mode, raw string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "https://runlog.example"+nativeBrowserRunLogPath, strings.NewReader(raw))
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Agreement-Device", secret)
		if mode != "" {
			req.Header.Set("X-Client-Mode", mode)
		}
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	if rec := upload(proof, "native_browser", string(body)); rec.Code != http.StatusNoContent || rec.Body.Len() != 0 {
		t.Fatalf("upload returned %d: %s", rec.Code, rec.Body.String())
	}
	if rec := upload(proof, "native_browser", string(body)); rec.Code != http.StatusNoContent {
		t.Fatalf("idempotent retry returned %d: %s", rec.Code, rec.Body.String())
	}
	var rows []entity.ClientRunLog
	if err := db.Find(&rows).Error; err != nil || len(rows) != 1 {
		t.Fatalf("stored native browser logs=%d err=%v", len(rows), err)
	}
	entry := rows[0]
	if entry.UserID != owner.ID || entry.Mode != extensionlogs.ModeBrowser || entry.Text != text ||
		entry.LineCount != 2 || entry.ByteCount != len(text) || !strings.HasPrefix(entry.DeviceKey, "h:") ||
		entry.BrowserID != "22222222-3333-4444-8555-666666666666" ||
		entry.LaunchID != "11111111-1111-4111-8111-111111111111" || !entry.StartedAt.Equal(started) {
		t.Fatalf("unexpected native browser log: %+v", entry)
	}
	if rec := upload(proof, "native_browser", strings.Replace(string(body), "Browser process exited", "Browser process changed", 1)); rec.Code != http.StatusConflict {
		t.Fatalf("conflicting content returned %d: %s", rec.Code, rec.Body.String())
	}
	if rec := upload(strings.Repeat("a", len(proof)), "native_browser", string(body)); rec.Code == http.StatusNoContent {
		t.Fatal("wrong agreement proof uploaded a native-browser log")
	}
	if rec := upload(proof, "", string(body)); rec.Code == http.StatusNoContent {
		t.Fatal("missing X-Client-Mode uploaded a native-browser log")
	}
	if rec := upload(proof, "native_browser", strings.Replace(string(body), `"browser_id":"22222222-3333-4444-8555-666666666666"`, `"browser_id":"../bad"`, 1)); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid browser id returned %d: %s", rec.Code, rec.Body.String())
	}
	query := "/api/admin/extension-logs/run-logs?user_id=" + strconv.Itoa(int(owner.ID)) + "&mode=native_browser&device_id=" + entry.DeviceKey + "&launch_id=" + entry.LaunchID
	list := httptest.NewRecorder()
	router.ServeHTTP(list, httptest.NewRequest(http.MethodGet, query, nil))
	if list.Code != http.StatusOK {
		t.Fatalf("admin list returned %d: %s", list.Code, list.Body.String())
	}
	var listed struct {
		Entries []service.ClientRunLogSummary `json:"entries"`
		Next    string                        `json:"next_cursor"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &listed); err != nil || len(listed.Entries) != 1 || listed.Next != "" ||
		listed.Entries[0].Mode != extensionlogs.ModeBrowser || listed.Entries[0].Username != owner.Username ||
		listed.Entries[0].BrowserID != entry.BrowserID ||
		strings.Contains(list.Body.String(), `"text"`) {
		t.Fatalf("admin list = %s, err=%v", list.Body.String(), err)
	}
	detailRec := httptest.NewRecorder()
	router.ServeHTTP(detailRec, httptest.NewRequest(http.MethodGet, "/api/admin/extension-logs/run-logs/"+strconv.FormatInt(entry.ID, 10), nil))
	var detail service.ClientRunLogDetail
	if detailRec.Code != http.StatusOK || json.Unmarshal(detailRec.Body.Bytes(), &detail) != nil || detail.Text != text {
		t.Fatalf("admin detail returned %d: %s", detailRec.Code, detailRec.Body.String())
	}
}
