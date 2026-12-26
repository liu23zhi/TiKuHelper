package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

func TestClientRunLogStorageErrorPreservesExistingSQLBodies(t *testing.T) {
	db, router := runLogAdminFixture(t)
	if err := db.AutoMigrate(&entity.IdempotencyRecord{}); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	extensionLogFiles = extensionlogs.New(root)
	policy := extensionlogs.Policy{Enabled: true, MaxSize: 2, MaxUnit: "KB"}
	if err := extensionLogFiles.SetPolicy(policy); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	oldID := addRunLog(t, db, extensionlogs.ModeExam, 900, now.Add(-time.Minute))
	assertIntact := func() {
		t.Helper()
		var logs []entity.ClientRunLog
		if err := db.Find(&logs).Error; err != nil || len(logs) != 1 || logs[0].ID != oldID || logs[0].Text != strings.Repeat("x", 900) {
			t.Fatalf("storage failure changed SQL history: rows=%d err=%v", len(logs), err)
		}
	}
	dir := filepath.Join(root, "client", ".diagnostic-receipts")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	journal := filepath.Join(dir, "journal.sqlite")
	damage := func(n int) {
		t.Helper()
		if err := os.WriteFile(journal, []byte(strings.Repeat("x", n)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// The corrupt file still leaves 900 bytes by stat. A 600-byte upload
	// would fit by itself, but could evict the previously retained log.
	damage(1100)
	upload := func() error {
		return db.Transaction(func(tx *gorm.DB) error {
			logs, err := currentClientRunLogs(tx, true)
			if err != nil {
				return err
			}
			return logs.SaveScript(service.ScriptReadyGrant{Owner: 7, Device: "fixture", Launch: "test-upload", ActivatedAt: now}, "dev", strings.Repeat("y", 600), false)
		})
	}
	if err := upload(); err == nil {
		t.Fatal("accepted an upload against an unreadable journal")
	}
	assertIntact()
	// Larger than the entire allowance. A failed read cannot establish that
	// the file contains protected proofs or that SQL has zero bytes left.
	damage(3000)
	request := func(method, path, body string, want int) {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		if rec.Code != want {
			t.Fatalf("%s %s: status=%d, want %d", method, path, rec.Code, want)
		}
		assertIntact()
	}
	request(http.MethodGet, adminRunLogs, "", 503)
	request(http.MethodGet, adminRunLogs+"/"+strconv.FormatInt(oldID, 10), "", 503)
	request(http.MethodPut, "/api/admin/extension-logs/settings", `{"enabled":true,"retention_days":0,"max_size":1,"max_unit":"KB"}`, 503)
	if err := CleanupClientRunLogs(context.Background()); err == nil {
		t.Fatal("cleanup used an unverified file budget")
	}
	assertIntact()
	if err := os.Remove(journal); err != nil {
		t.Fatal(err)
	}
	if err := extensionLogFiles.Sweep(); err != nil {
		t.Fatal(err)
	}
	if err := CleanupClientRunLogs(context.Background()); err != nil {
		t.Fatal(err)
	}
	request(http.MethodGet, adminRunLogs, "", 200)
	if err := upload(); err != nil {
		t.Fatalf("valid upload still blocked after successful repair: %v", err)
	}
	var kept []entity.ClientRunLog
	if err := db.Find(&kept).Error; err != nil || len(kept) != 1 || kept[0].LaunchID != "test-upload" {
		t.Fatalf("healthy capacity cleanup did not resume: rows=%d err=%v", len(kept), err)
	}
}
