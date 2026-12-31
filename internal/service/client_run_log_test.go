package service

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/pkg/util"
	"gorm.io/gorm"
)

func newClientRunLogTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:client-run-log-"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	if err := db.AutoMigrate(&entity.ClientRunLog{}, &entity.IdempotencyRecord{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE TABLE users (id integer PRIMARY KEY, username text)").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO users (id, username) VALUES (12, 'admin')").Error; err != nil {
		t.Fatal(err)
	}
	return db
}

func TestClientRunLogStoresOneCompleteTextPerScriptRun(t *testing.T) {
	db := newClientRunLogTestDB(t)
	grant := ScriptReadyGrant{Owner: 12, Device: "script-device", Launch: "11111111-2222-4333-8444-555555555555", ActivatedAt: time.Date(2026, 12, 25, 1, 2, 3, 0, time.UTC)}
	text := "2026-12-25T01:02:03.000Z [info] [start] Native host started\n2026-12-25T01:02:04.000Z [info] [launch] Owned client started\n"
	if err := SaveScriptClientRunLogWithDB(db, grant, "6.3.0", text, false); err != nil {
		t.Fatal(err)
	}
	if err := SaveScriptClientRunLogWithDB(db, grant, "6.3.0", text, false); err != nil {
		t.Fatalf("identical retry must be idempotent: %v", err)
	}
	rows, next, err := ListClientRunLogsWithDB(db, ClientRunLogFilter{UserID: 12, Mode: "native_exam", LaunchID: grant.Launch}, 50, 0)
	if err != nil || next != 0 || len(rows) != 1 {
		t.Fatalf("list = %+v, next=%d, err=%v", rows, next, err)
	}
	row := rows[0]
	if row.DeviceID != extensionlogs.ReceiptDeviceID(grant.Device) || row.Lines != 2 || row.Bytes != len(text) || row.Truncated || row.InProgress {
		t.Fatalf("unexpected summary: %+v", row)
	}
	if row.Username != "admin" {
		t.Fatalf("admin run log must carry the username: %+v", row)
	}
	if rows, _, _ := ListClientRunLogsWithDB(db, ClientRunLogFilter{UserID: 12, DeviceID: strings.TrimPrefix(row.DeviceID, "h:")}, 50, 0); len(rows) != 1 {
		t.Fatal("device filter must accept the displayed hashed identifier with or without h:")
	}
	if rows, _, _ := ListClientRunLogsWithDB(db, ClientRunLogFilter{UserID: 12, Mode: "native_exam", DeviceID: "other"}, 50, 0); len(rows) != 0 {
		t.Fatal("different device must not show the run log")
	}
	detail, err := ReadClientRunLogWithDB(db, row.ID)
	if err != nil || detail.Text != text || detail.LaunchID != grant.Launch {
		t.Fatalf("detail = %+v, err=%v", detail, err)
	}
	if err := SaveScriptClientRunLogWithDB(db, grant, "6.3.0", text+"new line\n", false); !errors.Is(err, ErrClientRunLogConflict) {
		t.Fatalf("different content for the same launch must conflict, got %v", err)
	}
}

func TestClientRunLogStreamingSnapshotsGrowUntilFinalized(t *testing.T) {
	db := newClientRunLogTestDB(t)
	grant := ScriptReadyGrant{Owner: 12, Device: "script-device", Launch: "11111111-2222-4333-8444-555555555556", ActivatedAt: time.Date(2026, 12, 31, 1, 2, 3, 0, time.UTC)}
	store := ClientRunLogStore{DB: db}
	first := "2026-12-31T01:02:03.000Z [info] [start] Native host started\n"
	second := first + "2026-12-31T01:02:04.000Z [info] [launch] Owned client started\n"
	final := second + "2026-12-31T01:03:00.000Z [info] [stop] client-exit\n"
	if err := store.SaveScriptSnapshot(grant, "6.4.0", first, false, true); err != nil {
		t.Fatal(err)
	}
	var created entity.ClientRunLog
	if err := db.First(&created).Error; err != nil {
		t.Fatal(err)
	}
	if !created.InProgress || created.Text != first || created.LineCount != 1 {
		t.Fatalf("first streaming snapshot: %+v", created)
	}
	if err := store.SaveScriptSnapshot(grant, "6.4.0", first, false, true); err != nil {
		t.Fatalf("identical in-progress retry: %v", err)
	}
	var retried entity.ClientRunLog
	if err := db.First(&retried).Error; err != nil {
		t.Fatal(err)
	}
	if retried.ID != created.ID || !retried.ReceivedAt.Equal(created.ReceivedAt) {
		t.Fatal("identical snapshot retry must not create a row or refresh receive time")
	}
	if err := store.SaveScriptSnapshot(grant, "6.4.0", second, false, true); err != nil {
		t.Fatalf("append snapshot: %v", err)
	}
	var grown entity.ClientRunLog
	if err := db.First(&grown).Error; err != nil {
		t.Fatal(err)
	}
	if grown.ID != created.ID || grown.Text != second || !grown.InProgress || grown.LineCount != 2 || grown.ByteCount != len(second) {
		t.Fatalf("grown snapshot did not update in place: %+v", grown)
	}
	if grown.ReceivedAt.Before(created.ReceivedAt) {
		t.Fatal("a grown snapshot must advance receive time")
	}
	if err := store.SaveScriptSnapshot(grant, "6.4.0", first, false, true); !errors.Is(err, ErrClientRunLogConflict) {
		t.Fatalf("stale shorter snapshot must not rewrite newer bytes, got %v", err)
	}
	different := strings.Replace(second, "Owned client started", "Changed client body", 1)
	if err := store.SaveScriptSnapshot(grant, "6.4.0", different, false, true); !errors.Is(err, ErrClientRunLogConflict) {
		t.Fatalf("divergent same-length snapshot must conflict, got %v", err)
	}
	if err := store.SaveScriptSnapshot(grant, "6.4.0", final, false, false); err != nil {
		t.Fatalf("final snapshot: %v", err)
	}
	var finished entity.ClientRunLog
	if err := db.First(&finished).Error; err != nil {
		t.Fatal(err)
	}
	if finished.ID != created.ID || finished.InProgress || finished.Text != final || finished.LineCount != 3 {
		t.Fatalf("final snapshot did not finalize same row: %+v", finished)
	}
	var count int64
	if err := db.Model(&entity.ClientRunLog{}).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("streaming snapshots must keep one row, count=%d err=%v", count, err)
	}
	if err := store.SaveScriptSnapshot(grant, "6.4.0", final, false, false); err != nil {
		t.Fatalf("final retry must be idempotent: %v", err)
	}
	if err := store.SaveScriptSnapshot(grant, "6.4.0", final+"late line\n", false, false); !errors.Is(err, ErrClientRunLogConflict) {
		t.Fatalf("finalized row must be immutable, got %v", err)
	}
	if err := store.SaveScriptSnapshot(grant, "6.4.0", second, false, true); !errors.Is(err, ErrClientRunLogConflict) {
		t.Fatalf("partial retry must not reopen a finalized row, got %v", err)
	}
}

func TestClientRunLogSingleFinalSnapshotCanCreateCompletedRow(t *testing.T) {
	db := newClientRunLogTestDB(t)
	grant := ScriptReadyGrant{Owner: 12, Device: "script-device", Launch: "11111111-2222-4333-8444-555555555557", ActivatedAt: time.Now().UTC()}
	text := "one complete final snapshot\n"
	if err := (ClientRunLogStore{DB: db}).SaveScriptSnapshot(grant, "6.4.0", text, false, false); err != nil {
		t.Fatal(err)
	}
	rows, _, err := ListClientRunLogsWithDB(db, ClientRunLogFilter{LaunchID: grant.Launch}, 10, 0)
	if err != nil || len(rows) != 1 || rows[0].InProgress {
		t.Fatalf("legacy one-shot rows must remain completed: rows=%+v err=%v", rows, err)
	}
}

func TestClientRunLogRejectsInvalidTextAndPaginates(t *testing.T) {
	db := newClientRunLogTestDB(t)
	grant := ScriptReadyGrant{Owner: 12, Device: "script-device", Launch: "11111111-2222-4333-8444-555555555555", ActivatedAt: time.Now().UTC()}
	for name, text := range map[string]string{"empty": "", "oversized": strings.Repeat("a", MaxClientRunLogTextBytes+1), "nul": "ok\x00bad"} {
		if err := SaveScriptClientRunLogWithDB(db, grant, "6.3.0", text, false); !errors.Is(err, ErrClientRunLogInvalid) {
			t.Errorf("%s text returned %v, want ErrClientRunLogInvalid", name, err)
		}
	}
	for i, launch := range []string{"11111111-2222-4333-8444-555555555551", "11111111-2222-4333-8444-555555555552", "11111111-2222-4333-8444-555555555553"} {
		grant.Launch = launch
		if err := SaveScriptClientRunLogWithDB(db, grant, "6.3.0", strings.Repeat("line\n", i+1), false); err != nil {
			t.Fatal(err)
		}
	}
	first, next, err := ListClientRunLogsWithDB(db, ClientRunLogFilter{UserID: 12}, 2, 0)
	if err != nil || len(first) != 2 || next == 0 {
		t.Fatalf("first page = %d rows, next=%d, err=%v", len(first), next, err)
	}
	second, next, err := ListClientRunLogsWithDB(db, ClientRunLogFilter{UserID: 12}, 2, next)
	if err != nil || len(second) != 1 || next != 0 {
		t.Fatalf("second page = %d rows, next=%d, err=%v", len(second), next, err)
	}
	if first[0].ID <= second[0].ID {
		t.Fatal("run logs must be newest first")
	}
}

func TestClientRunLogSurvivesReopenAndRepeatedAutoMigrate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run-log.db")
	open := func() *gorm.DB {
		t.Helper()
		db, err := gorm.Open(sqlite.Open(util.SQLiteProductionDSN(path)), &gorm.Config{})
		if err != nil {
			t.Fatal(err)
		}
		if err := db.AutoMigrate(&entity.ClientRunLog{}, &entity.IdempotencyRecord{}); err != nil {
			t.Fatal(err)
		}
		return db
	}
	db := open()
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(1)
	if err := db.Exec("PRAGMA wal_autocheckpoint=0").Error; err != nil {
		t.Fatal(err)
	}
	grant := ScriptReadyGrant{Owner: 12, Device: "script-device", Launch: "11111111-2222-4333-8444-555555555555", ActivatedAt: time.Now().UTC()}
	if err := SaveScriptClientRunLogWithDB(db, grant, "6.3.0", "first line\n", false); err != nil {
		t.Fatal(err)
	}
	if info, statErr := os.Stat(path + "-wal"); statErr != nil || info.Size() == 0 {
		t.Fatalf("WAL should contain the committed log before checkpoint: info=%v err=%v", info, statErr)
	}
	if err := CheckpointClientRunLogs(db); err != nil {
		t.Fatalf("checkpoint committed run log: %v", err)
	}
	if info, statErr := os.Stat(path + "-wal"); statErr == nil && info.Size() != 0 {
		t.Fatalf("checkpoint should truncate WAL, size=%d", info.Size())
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatal(err)
	}

	// A service restart reruns AutoMigrate. The existing complete log must not be
	// replaced by an empty table or lost with an uncheckpointed WAL generation.
	db = open()
	var count int64
	if err := db.Model(&entity.ClientRunLog{}).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("run log count after reopen = %d, want 1", count)
	}
	sqlDB, err = db.DB()
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatal(err)
	}
}
