package service

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"gorm.io/gorm"
)

func TestClientRunLogRetentionGlobalBeforeFilters(t *testing.T) {
	testRunLogBudget(t, newClientRunLogTestDB(t))
}

func testRunLogBudget(t *testing.T, db *gorm.DB) {
	t.Helper()
	base := time.Date(2026, 12, 24, 1, 0, 0, 0, time.UTC)
	add := func(mode string, owner int32, minute, size int) entity.ClientRunLog {
		t.Helper()
		row := entity.ClientRunLog{
			UserID: owner, Mode: mode, DeviceKey: "log-device", Version: "dev",
			LaunchID: fmt.Sprintf("11111111-1111-4111-8111-%012d", size+minute+int(owner)),
			Text:     strings.Repeat("x", size), ByteCount: size, LineCount: 1,
			StartedAt:  base.Add(-time.Duration(minute) * time.Hour),
			ReceivedAt: base.Add(time.Duration(minute) * time.Minute),
		}
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
		return row
	}
	// The receipt clock wins over the client clock and the insertion order.
	expired := add(extensionlogs.ModeExam, 12, 0, 20)
	tieOld := add(extensionlogs.ModeBrowser, 13, 4, 100)
	kept1 := add(extensionlogs.ModeExam, 12, 4, 500)
	kept2 := add(extensionlogs.ModeBrowser, 13, 5, 500)
	old := add(extensionlogs.ModeExam, 15, 1, 100)
	oversize := add(extensionlogs.ModeBrowser, 16, 6, 1001)
	foreign := add("other", 17, -1, 2000)
	store := ClientRunLogStore{DB: db, Limits: extensionlogs.RunLogLimits{Limited: true, RemainingBytes: 1000, Cutoff: base}}
	entries, next, err := store.List(ClientRunLogFilter{}, 1, 0)
	if err != nil || len(entries) != 1 || entries[0].ID != kept2.ID || next != kept2.ID {
		t.Fatalf("first page=%v, next=%d, err=%v", entries, next, err)
	}
	entries, next, err = store.List(ClientRunLogFilter{}, 1, next)
	if err != nil || len(entries) != 1 || entries[0].ID != kept1.ID || next != 0 {
		t.Fatalf("second page=%v, next=%d, err=%v", entries, next, err)
	}
	for _, row := range []entity.ClientRunLog{expired, old, tieOld, oversize} {
		if _, err := store.Read(row.ID); !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Fatalf("hidden id=%d detail: %v", row.ID, err)
		}
		filtered, _, err := store.List(ClientRunLogFilter{UserID: row.UserID, Mode: row.Mode, LaunchID: row.LaunchID}, 100, 0)
		if err != nil || len(filtered) != 0 {
			t.Fatalf("filtered id=%d escaped global limit: %v %v", row.ID, filtered, err)
		}
	}
	var count int64
	if err := db.Model(&entity.ClientRunLog{}).Count(&count).Error; err != nil || count != 7 {
		t.Fatalf("read changed rows: %d %v", count, err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error { store.DB = tx; return store.Prune() }); err != nil {
		t.Fatal(err)
	}
	var kept []int64
	if err := db.Model(&entity.ClientRunLog{}).Order("id").Pluck("id", &kept).Error; err != nil || len(kept) != 3 ||
		kept[0] != kept1.ID || kept[1] != kept2.ID || kept[2] != foreign.ID {
		t.Fatalf("retained IDs=%v err=%v", kept, err)
	}
}

func TestClientRunLogRetentionIndependentLimits(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	for _, tc := range []struct {
		name   string
		limits extensionlogs.RunLogLimits
		want   int64
	}{
		{"unlimited", extensionlogs.RunLogLimits{}, 3},
		{"age", extensionlogs.RunLogLimits{Cutoff: now.Add(-time.Hour)}, 1},
		{"capacity", extensionlogs.RunLogLimits{Limited: true, RemainingBytes: 2000}, 2},
		{"no remaining capacity", extensionlogs.RunLogLimits{Limited: true}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := newClientRunLogTestDB(t)
			for i := 0; i < 3; i++ {
				if err := db.Create(&entity.ClientRunLog{Mode: extensionlogs.ModeExam, UserID: 12, LaunchID: fmt.Sprint(i), ReceivedAt: now.Add(-time.Duration(i) * time.Hour), StartedAt: now, ByteCount: 1000, Text: strings.Repeat("x", 1000)}).Error; err != nil {
					t.Fatal(err)
				}
			}
			store := ClientRunLogStore{DB: db, Limits: tc.limits}
			rows, _, err := store.List(ClientRunLogFilter{}, 10, 0)
			if err != nil || int64(len(rows)) != tc.want {
				t.Fatalf("visible=%d want=%d err=%v", len(rows), tc.want, err)
			}
			if err := store.Prune(); err != nil {
				t.Fatal(err)
			}
			var n int64
			if err := db.Model(&entity.ClientRunLog{}).Count(&n).Error; err != nil || n != tc.want {
				t.Fatalf("remaining=%d want=%d err=%v", n, tc.want, err)
			}
		})
	}
}

func TestClientRunLogRetentionAcrossNativeModesAndRetry(t *testing.T) {
	db := newClientRunLogTestDB(t)
	limits := extensionlogs.RunLogLimits{Limited: true, RemainingBytes: 1000}
	start := time.Now().Add(-2 * time.Hour)
	grant := ScriptReadyGrant{Owner: 12, Device: "script-device", Launch: "11111111-1111-4111-8111-111111111110", ActivatedAt: start}
	browser := extensionlogs.Session{Mode: extensionlogs.ModeBrowser, DeviceID: "native-device", BrowserID: "browser", Version: "dev", LaunchID: "11111111-1111-4111-8111-111111111111"}
	saveScript := func(text string) error {
		return db.Transaction(func(tx *gorm.DB) error {
			return (ClientRunLogStore{DB: tx, Limits: limits}).SaveScript(grant, "dev", text, false)
		})
	}
	saveBrowser := func(text string) error {
		return db.Transaction(func(tx *gorm.DB) error {
			return (ClientRunLogStore{DB: tx, Limits: limits}).SaveNativeBrowser(13, browser, text, false, start.Add(-time.Hour))
		})
	}
	if err := saveScript(strings.Repeat("a", 500)); err != nil {
		t.Fatal(err)
	}
	if err := saveBrowser(strings.Repeat("题", 334)); !errors.Is(err, extensionlogs.ErrReceiptCapacity) {
		t.Fatalf("oversized UTF-8 entry: %v", err)
	}
	var old entity.ClientRunLog
	if err := db.First(&old).Error; err != nil || old.Mode != extensionlogs.ModeExam {
		t.Fatalf("oversized upload evicted retained log: %v", err)
	}
	text := strings.Repeat("题", 200)
	if err := saveBrowser(text); err != nil {
		t.Fatal(err)
	}
	var first entity.ClientRunLog
	if err := db.First(&first).Error; err != nil || first.Mode != extensionlogs.ModeBrowser || first.ByteCount != 600 {
		t.Fatalf("browser log byte budget: %v %+v", err, first)
	}
	if err := saveBrowser(text); err != nil {
		t.Fatal(err)
	}
	if err := saveBrowser(text + "different"); !errors.Is(err, ErrClientRunLogConflict) {
		t.Fatalf("changed retry=%v", err)
	}
	var rows []entity.ClientRunLog
	if err := db.Find(&rows).Error; err != nil || len(rows) != 1 || first.ID != rows[0].ID || !first.ReceivedAt.Equal(rows[0].ReceivedAt) || rows[0].Text != text {
		t.Fatalf("retry changed immutable entry: %v, %d rows", err, len(rows))
	}
	// An earlier upload's response can be lost even after its body was evicted.
	if err := saveScript(strings.Repeat("a", 500)); err != nil {
		t.Fatal(err)
	}
	if err := saveScript(strings.Repeat("b", 500)); !errors.Is(err, ErrClientRunLogConflict) {
		t.Fatalf("changed content after eviction: %v", err)
	}
	if err := db.Find(&rows).Error; err != nil || len(rows) != 1 || rows[0].ID != first.ID || rows[0].Text != text {
		t.Fatal("replay of an evicted script log displaced the newer browser log")
	}
	grant.Launch = "11111111-1111-4111-8111-111111111112"
	if err := saveScript(strings.Repeat("b", 1000)); err != nil {
		t.Fatal(err)
	}
	if err := db.Find(&rows).Error; err != nil || len(rows) != 1 || rows[0].Mode != extensionlogs.ModeExam || rows[0].ByteCount != 1000 {
		t.Fatalf("exact limit: %v, %d rows", err, len(rows))
	}
}
