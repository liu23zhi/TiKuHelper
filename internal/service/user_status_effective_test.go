package service

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

func newUserStatusEffectiveTestDB(t *testing.T, withBanTable bool) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:user-status-effective-%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite db: %v", err)
	}
	models := []any{&entity.User{}, &entity.BillingRecord{}, &entity.RechargeOrder{}, &entity.TicketRefund{}}
	if withBanTable {
		models = append(models, &entity.UserBan{})
	}
	if err := db.AutoMigrate(models...); err != nil {
		t.Fatalf("migrate test db: %v", err)
	}
	return db
}

func TestEffectiveUserStatusMatchesDualSourceSemantics(t *testing.T) {
	cases := []struct {
		raw    string
		banned bool
		want   string
	}{
		{"", false, "enabled"},
		{"", true, "banned"},
		{"enabled", false, "enabled"},
		{"enabled", true, "banned"},
		{"banned", true, "banned"},
		{"banned", false, "enabled"},
		{"disabled", false, "disabled"},
		{"disabled", true, "disabled"},
		{"closure_pending", false, "closure_pending"},
		{"closure_pending", true, "closure_pending"},
		{"  DISABLED ", true, "disabled"},
		{"custom_legacy", false, "custom_legacy"},
	}
	for _, tc := range cases {
		if got := EffectiveUserStatus(tc.raw, tc.banned); got != tc.want {
			t.Errorf("EffectiveUserStatus(%q, %v) = %q, want %q", tc.raw, tc.banned, got, tc.want)
		}
	}
}

func TestInspectUserBanStateWithDBCoversAllSourcesAndMissingTable(t *testing.T) {
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	expired := now.Add(-time.Hour)
	future := now.Add(24 * time.Hour)

	db := newUserStatusEffectiveTestDB(t, true)
	seed := []entity.User{
		{ID: 1, Username: "active-ban", Role: "user", Status: "enabled"},
		{ID: 2, Username: "legacy-status", Role: "user", Status: "banned"},
		{ID: 3, Username: "expired-ban", Role: "user", Status: "banned"},
		{ID: 4, Username: "disabled-migrated", Role: "user", Status: "disabled"},
		{ID: 5, Username: "closure-banned", Role: "user", Status: "closure_pending"},
		{ID: 6, Username: "archived-legacy", Role: "user", Status: "banned"},
	}
	for i := range seed {
		if err := db.Create(&seed[i]).Error; err != nil {
			t.Fatalf("seed user %d: %v", seed[i].ID, err)
		}
	}
	if err := db.Delete(&entity.User{}, 6).Error; err != nil {
		t.Fatalf("soft-delete user 6: %v", err)
	}
	bans := []entity.UserBan{
		{UserID: 1, Reason: "旧封禁", BannedAt: now.Add(-48 * time.Hour), ExpiresAt: &expired, BannedBy: 1},
		{UserID: 1, Reason: "新封禁", BannedAt: now.Add(-time.Minute), ExpiresAt: &future, BannedBy: 2},
		{UserID: 3, Reason: "已过期临时封禁", BannedAt: now.Add(-2 * time.Hour), ExpiresAt: &expired, BannedBy: 1},
		{UserID: 4, Reason: LegacyDisabledBanMigrationReason, BannedAt: now.Add(-time.Hour), ExpiresAt: nil, BannedBy: 0},
		{UserID: 5, Reason: "冷静期封禁", BannedAt: now.Add(-time.Minute), ExpiresAt: &future, BannedBy: 1},
	}
	for i := range bans {
		if err := db.Create(&bans[i]).Error; err != nil {
			t.Fatalf("seed ban %d: %v", i, err)
		}
	}

	got1, err := InspectUserBanStateWithDB(db, 1, "enabled", now, 5)
	if err != nil {
		t.Fatalf("inspect 1: %v", err)
	}
	if !got1.Banned || got1.EffectiveStatus != "banned" || got1.BanSource != UserBanSourceActiveRecord ||
		got1.ActiveBan == nil || got1.ActiveBan.Reason != "新封禁" || got1.BanHistoryCount != 2 || len(got1.RecentBans) != 2 || got1.RecentBans[0].Reason != "新封禁" {
		t.Fatalf("unexpected inspect 1: %+v", got1)
	}

	got2, err := InspectUserBanStateWithDB(db, 2, "banned", now, 5)
	if err != nil {
		t.Fatalf("inspect 2: %v", err)
	}
	if !got2.Banned || got2.EffectiveStatus != "banned" || got2.BanSource != UserBanSourceLegacyStatus ||
		got2.ActiveBan != nil || got2.BanHistoryCount != 0 || got2.RecentBans == nil || len(got2.RecentBans) != 0 {
		t.Fatalf("unexpected inspect 2: %+v", got2)
	}

	got3, err := InspectUserBanStateWithDB(db, 3, "banned", now, 5)
	if err != nil {
		t.Fatalf("inspect 3: %v", err)
	}
	if got3.Banned || got3.EffectiveStatus != "enabled" || got3.BanSource != UserBanSourceNone ||
		got3.ActiveBan != nil || got3.BanHistoryCount != 1 {
		t.Fatalf("unexpected inspect 3: %+v", got3)
	}

	got4, err := InspectUserBanStateWithDB(db, 4, "disabled", now, 5)
	if err != nil {
		t.Fatalf("inspect 4: %v", err)
	}
	if !got4.Banned || got4.EffectiveStatus != "disabled" || got4.BanSource != UserBanSourceActiveRecord || got4.ActiveBan == nil {
		t.Fatalf("unexpected inspect 4: %+v", got4)
	}

	got5, err := InspectUserBanStateWithDB(db, 5, "closure_pending", now, 5)
	if err != nil {
		t.Fatalf("inspect 5: %v", err)
	}
	if !got5.Banned || got5.EffectiveStatus != "closure_pending" || got5.BanSource != UserBanSourceActiveRecord {
		t.Fatalf("unexpected inspect 5: %+v", got5)
	}

	got6, err := InspectUserBanStateWithDB(db, 6, "banned", now, 5)
	if err != nil {
		t.Fatalf("inspect archived legacy 6: %v", err)
	}
	if !got6.Banned || got6.EffectiveStatus != "banned" || got6.BanSource != UserBanSourceLegacyStatus {
		t.Fatalf("unexpected inspect archived legacy 6: %+v", got6)
	}

	// Missing user_bans table degrades gracefully.
	noBanDB := newUserStatusEffectiveTestDB(t, false)
	if err := noBanDB.Create(&entity.User{ID: 10, Username: "legacy-only", Role: "user", Status: "banned"}).Error; err != nil {
		t.Fatalf("seed legacy-only: %v", err)
	}
	degraded, err := InspectUserBanStateWithDB(noBanDB, 10, "banned", now, 5)
	if err != nil {
		t.Fatalf("inspect without user_bans table: %v", err)
	}
	if !degraded.Banned || degraded.EffectiveStatus != "banned" || degraded.BanSource != UserBanSourceLegacyStatus || degraded.BanHistoryCount != 0 {
		t.Fatalf("unexpected degraded inspect: %+v", degraded)
	}
}

func TestUnbanResetsLegacyDisabledMigrationButPreservesOtherDisabledAndClosure(t *testing.T) {
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	expired := now.Add(-time.Hour)
	future := now.Add(24 * time.Hour)
	db := newUserStatusEffectiveTestDB(t, true)

	users := []entity.User{
		{ID: 101, Username: "migrated-disabled", Role: "user", Status: "disabled"},
		{ID: 102, Username: "manual-disabled", Role: "user", Status: "disabled"},
		{ID: 103, Username: "expired-migrated-disabled", Role: "user", Status: "disabled"},
		{ID: 104, Username: "closure-banned", Role: "user", Status: "closure_pending"},
		{ID: 105, Username: "pure-legacy-banned", Role: "user", Status: "banned"},
	}
	for i := range users {
		if err := db.Create(&users[i]).Error; err != nil {
			t.Fatalf("create user %d: %v", users[i].ID, err)
		}
	}
	bans := []entity.UserBan{
		{UserID: 101, Reason: LegacyDisabledBanMigrationReason, BannedAt: now.Add(-time.Hour), ExpiresAt: nil, BannedBy: 0},
		{UserID: 102, Reason: "人工封禁", BannedAt: now.Add(-time.Hour), ExpiresAt: &future, BannedBy: 9},
		{UserID: 103, Reason: LegacyDisabledBanMigrationReason, BannedAt: now.Add(-2 * time.Hour), ExpiresAt: &expired, BannedBy: 0},
		{UserID: 104, Reason: "冷静期封禁", BannedAt: now.Add(-time.Hour), ExpiresAt: &future, BannedBy: 9},
	}
	for i := range bans {
		if err := db.Create(&bans[i]).Error; err != nil {
			t.Fatalf("create ban %d: %v", i, err)
		}
	}

	wantStatus := map[int32]string{
		101: "enabled",         // migrated disabled + active migration ban -> auto reset to enabled
		102: "disabled",        // manual ban on disabled -> stays disabled
		103: "disabled",        // already-expired migration ban -> repeat Unban stays disabled
		104: "closure_pending", // closure_pending -> never overwritten
		105: "enabled",         // pure legacy status='banned' -> reset to enabled
	}
	for uid, want := range wantStatus {
		if err := Unban(db, UserUnbanRequest{UserID: uid, OperatorUserID: 1, Reason: "核验解封", Now: now}); err != nil {
			t.Fatalf("unban %d: %v", uid, err)
		}
		var u entity.User
		if err := db.First(&u, uid).Error; err != nil {
			t.Fatalf("reload %d: %v", uid, err)
		}
		if u.Status != want {
			t.Errorf("user %d status after Unban = %q, want %q", uid, u.Status, want)
		}
		banned, err := IsBannedAt(db, uid, now)
		if err != nil || banned {
			t.Errorf("user %d after Unban: banned=%v err=%v, want false/nil", uid, banned, err)
		}
	}
}

func TestPreviewUserBanImportTicketAppealAndExportUseEffectiveStatus(t *testing.T) {
	now := time.Now().UTC()
	expired := now.Add(-time.Hour)
	future := now.Add(24 * time.Hour)
	db := newUserStatusEffectiveTestDB(t, true)

	users := []entity.User{
		{ID: 201, Username: "u201", Role: "user", Status: "enabled"},
		{ID: 202, Username: "u202", Role: "user", Status: "banned"},
		{ID: 203, Username: "u203", Role: "user", Status: "disabled"},
		{ID: 204, Username: "u204", Role: "user", Status: "closure_pending"},
		{ID: 205, Username: "u205", Role: "user", Status: "banned"},
	}
	for i := range users {
		if err := db.Create(&users[i]).Error; err != nil {
			t.Fatalf("seed user %d: %v", users[i].ID, err)
		}
	}
	bans := []entity.UserBan{
		{UserID: 201, Reason: "活跃封禁", BannedAt: now.Add(-time.Minute), ExpiresAt: &future, BannedBy: 1},
		{UserID: 202, Reason: "已过期封禁", BannedAt: now.Add(-2 * time.Hour), ExpiresAt: &expired, BannedBy: 1},
		{UserID: 203, Reason: LegacyDisabledBanMigrationReason, BannedAt: now.Add(-time.Hour), ExpiresAt: nil, BannedBy: 0},
		{UserID: 204, Reason: "冷静期叠封", BannedAt: now.Add(-time.Minute), ExpiresAt: &future, BannedBy: 1},
	}
	for i := range bans {
		if err := db.Create(&bans[i]).Error; err != nil {
			t.Fatalf("seed ban %d: %v", i, err)
		}
	}

	// 1. PreviewUserBanImportWithDB
	csvInput := []byte("user_id,reason,expires_at\n201,复核,\n202,复核,\n203,复核,\n204,复核,\n205,复核,\n")
	targets, err := PreviewUserBanImportWithDB(db, "csv", csvInput, now)
	if err != nil {
		t.Fatalf("preview import: %v", err)
	}
	wantPreview := map[int32]struct {
		status string
		banned bool
	}{
		201: {"banned", true},
		202: {"enabled", false},
		203: {"disabled", true},
		204: {"closure_pending", true},
		205: {"banned", true},
	}
	for _, target := range targets {
		w := wantPreview[target.UserID]
		if target.Status != w.status || target.Banned != w.banned {
			t.Errorf("preview user %d: status=%q banned=%v, want status=%q banned=%v", target.UserID, target.Status, target.Banned, w.status, w.banned)
		}
	}

	// 2. ticketUserBanState
	st203, err := ticketUserBanState(db, 203, "disabled")
	if err != nil || st203.Status != "disabled" || !st203.Banned || st203.BanReason != LegacyDisabledBanMigrationReason {
		t.Fatalf("ticketUserBanState 203: %+v err=%v", st203, err)
	}
	st204, err := ticketUserBanState(db, 204, "closure_pending")
	if err != nil || st204.Status != "closure_pending" || !st204.Banned || st204.BanReason != "冷静期叠封" {
		t.Fatalf("ticketUserBanState 204: %+v err=%v", st204, err)
	}
	st202, err := ticketUserBanState(db, 202, "banned")
	if err != nil || st202.Status != "enabled" || st202.Banned {
		t.Fatalf("ticketUserBanState 202: %+v err=%v", st202, err)
	}

	// 3. ExportResourceUsers
	exported, err := ExportCSVWithDB(db, ExportDataOptions{Resource: ExportResourceUsers})
	if err != nil {
		t.Fatalf("export users csv: %v", err)
	}
	body := bytes.TrimPrefix(exported.Content, []byte{0xEF, 0xBB, 0xBF})
	records, err := csv.NewReader(bytes.NewReader(body)).ReadAll()
	if err != nil {
		t.Fatalf("parse exported csv: %v", err)
	}
	if len(records) != len(users)+1 {
		t.Fatalf("expected %d csv rows, got %d", len(users)+1, len(records))
	}
	gotStatuses := map[string]string{}
	for _, row := range records[1:] {
		gotStatuses[row[0]] = row[2]
	}
	for uid, w := range wantPreview {
		idKey := fmt.Sprintf("%d", uid)
		if gotStatuses[idKey] != w.status {
			t.Errorf("exported csv user %s status = %q, want %q", idKey, gotStatuses[idKey], w.status)
		}
	}
}
