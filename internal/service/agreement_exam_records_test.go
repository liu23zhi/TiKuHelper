package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

func examAgreementFixture(t *testing.T) (AgreementStore, entity.AgreementRelease, entity.AgreementRelease, time.Time) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "exam-records.sqlite")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if err := db.AutoMigrate(&entity.AgreementRelease{}, &entity.AgreementHead{}, &entity.User{}, &entity.UserScript{}, &entity.ScriptActivationEntitlement{}); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	older := entity.AgreementRelease{Scope: ClientKindExamClient, DraftID: 11, Revision: 1, Version: "old", Body: "older", PublishedAt: now.Add(-2 * time.Hour)}
	current := entity.AgreementRelease{Scope: ClientKindExamClient, DraftID: 12, Revision: 1, Version: "current", Body: "current", PublishedAt: now.Add(-time.Hour)}
	for _, release := range []*entity.AgreementRelease{&older, &current} {
		if err := db.Create(release).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&entity.AgreementHead{ID: AgreementHeadID(ClientKindExamClient), Scope: ClientKindExamClient, ReleaseID: current.ID}).Error; err != nil {
		t.Fatal(err)
	}
	return AgreementStore{DB: db, Scope: ClientKindExamClient}, current, older, now
}

func TestExamAgreementRecordsFilterAndPreserveSigningEvidence(t *testing.T) {
	s, current, older, now := examAgreementFixture(t)
	signed := now.Add(-30 * time.Minute).In(time.FixedZone("fixture", 8*3600))
	established, future := now.Add(-time.Minute), now.Add(time.Minute)
	windowJSON, err := encodeScriptAuthorizationWindows([]ScriptAuthorizationWindow{
		{StartsAt: established.Add(-time.Minute), ExpiresAt: established},
		{StartsAt: future, ExpiresAt: future.Add(time.Minute)},
	})
	if err != nil {
		t.Fatal(err)
	}
	user := entity.User{ID: 17, Username: "fixture-signer"}
	if err := s.DB.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	add := func(id int32, changes func(*entity.UserScript)) entity.UserScript {
		t.Helper()
		row := entity.UserScript{ID: id, UserID: user.ID, VersionID: 1, Enabled: true, ShortCode: fmt.Sprintf("test%012d", id),
			Name: "private-fixture-name", AccessKey: "private-fixture-key", Instruction: "private-fixture-command", CreatedAt: signed, AgreementReleaseID: &current.ID}
		changes(&row)
		if err := s.DB.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
		return row
	}
	add(1, func(row *entity.UserScript) { row.DeletedAt, row.Enabled = &now, false })
	add(2, func(row *entity.UserScript) { row.LauncherMaxUses, row.LauncherUsedCount = 1, 1 })
	add(3, func(row *entity.UserScript) { row.LauncherMaxUses, row.LauncherExpiresAt = 3, &now })
	add(4, func(row *entity.UserScript) { row.LauncherWindows = windowJSON })
	add(5, func(row *entity.UserScript) { row.LauncherStartsAt = &future })
	add(6, func(row *entity.UserScript) { row.EscrowClosingAt, row.Enabled = &now, false })
	add(7, func(row *entity.UserScript) { row.Enabled = false })
	add(8, func(row *entity.UserScript) { row.LauncherNeedsReplacement = true })
	add(9, func(row *entity.UserScript) { row.BillingMode = entity.ScriptBillingModeActivation })
	add(10, func(row *entity.UserScript) { row.BillingMode = entity.ScriptBillingModeActivation })
	add(11, func(row *entity.UserScript) { row.BillingMode = entity.ScriptBillingModeActivation })
	add(12, func(row *entity.UserScript) {
		key := strings.Repeat("a", 64)
		row.LauncherMaxUses, row.LauncherUsedCount, row.ShortEntryMaxUses, row.ShortEntryUsedCount = 1, 1, 3, 1
		row.ShortEntryAddress, row.ShortEntryAddressKey, row.ShortEntryStartsAt = "https://fixture.invalid/test", &key, &now
	})
	add(13, func(row *entity.UserScript) { row.UserID = 19 })
	add(14, func(row *entity.UserScript) { row.AgreementReleaseID = &older.ID })
	add(15, func(row *entity.UserScript) { row.AgreementReleaseID = &older.ID; row.DeletedAt = &now })
	add(16, func(row *entity.UserScript) { row.AgreementReleaseID = nil })
	add(17, func(row *entity.UserScript) { row.LauncherWindows = `[{"startsAt":false}]` })
	for _, id := range []int32{9, 11} {
		entry := entity.ScriptActivationEntitlement{UserID: 19, RedeemerID: &user.ID, RedeemedAt: &signed, ScriptID: &id,
			PurchaseKeyHash: fmt.Sprintf("purchase-%d", id), CodeHash: fmt.Sprintf("code-%d", id)}
		if id == 9 {
			// An older partial consumption receipt also closes the shared entitlement.
			ticket := int64(77)
			entry.ActivationTicketID = &ticket
		}
		if err := s.DB.Create(&entry).Error; err != nil {
			t.Fatal(err)
		}
	}
	load := func(f AgreementFilter, state, reason, cursor string) ExamAgreementRecordPage {
		t.Helper()
		page, err := s.examRecordsAt(f, state, reason, cursor, now)
		if err != nil {
			t.Fatal(err)
		}
		return page
	}
	ids := func(page ExamAgreementRecordPage) []int32 {
		out := make([]int32, 0, len(page.Items))
		for _, record := range page.Items {
			out = append(out, record.ScriptID)
		}
		return out
	}
	filter := AgreementFilter{Limit: 25}
	available := load(filter, examScriptAvailable, "", "")
	if !slices.Equal(ids(available), []int32{13, 12, 11}) || available.NextCursor != "" || !available.Items[0].LongEntry.Unlimited ||
		available.Items[1].LongEntry.State != "exhausted" || available.Items[1].ShortEntry.State != "active" || *available.Items[1].ShortEntry.RemainingUses != 2 {
		t.Fatalf("available = %+v", available)
	}
	unavailable := load(filter, examScriptUnavailable, "", "")
	for _, row := range unavailable.Items {
		if !row.AcceptedAt.Equal(signed) || row.Version != current.Version || row.State != examScriptUnavailable || row.Username != user.Username {
			t.Fatalf("signed evidence lost: %+v", row)
		}
	}
	if !slices.Equal(ids(unavailable), []int32{17, 10, 9, 8, 7, 6, 5, 4, 3, 2, 1}) {
		t.Fatalf("unavailable = %+v", unavailable)
	}
	byID := make(map[int32]ExamAgreementRecord)
	for _, row := range unavailable.Items {
		byID[row.ScriptID] = row
	}
	for id, want := range map[int32]string{1: "deleted", 6: "closing", 7: "script_disabled", 9: "activation_consumed", 10: "activation_missing"} {
		if byID[id].Reason != want {
			t.Errorf("script %d reason = %q, want %q", id, byID[id].Reason, want)
		}
	}
	for id, want := range map[int32]string{2: "exhausted", 3: "expired", 4: "paused", 5: "scheduled", 8: "replacement_required", 17: "disabled"} {
		if byID[id].LongEntry == nil || byID[id].LongEntry.State != want {
			t.Errorf("script %d entry = %+v, want %q", id, byID[id].LongEntry, want)
		}
	}
	tombstones := load(filter, examScriptUnavailable, examScriptDeleted, "")
	if !slices.Equal(ids(tombstones), []int32{1}) || tombstones.Items[0].DeletedAt == nil || !tombstones.Items[0].DeletedAt.Equal(now) {
		t.Fatalf("deleted = %+v", tombstones)
	}
	if data, err := json.Marshal(available); err != nil || strings.Contains(string(data), "private-fixture-") || strings.Contains(string(data), "fixture.invalid") {
		t.Fatalf("unexpected record payload: %s %v", data, err)
	}
	filter.Version = older.Version
	if old := load(filter, examScriptUnavailable, "", ""); !slices.Equal(ids(old), []int32{15, 14}) || old.Items[1].Reason != "agreement_obsolete" {
		t.Fatalf("historic signatures = %+v", old)
	}
	if old := load(filter, examScriptAvailable, "", ""); len(old.Items) != 0 {
		t.Fatalf("historic version available = %+v", old)
	}
	filter = AgreementFilter{Limit: 1, UserID: &user.ID, AcceptedFrom: &signed, AcceptedTo: &now}
	first := load(filter, examScriptAvailable, "", "")
	if !slices.Equal(ids(first), []int32{12}) || first.NextCursor == "" {
		t.Fatalf("first filtered page = %+v", first)
	}
	if second := load(filter, examScriptAvailable, "", first.NextCursor); !slices.Equal(ids(second), []int32{11}) || second.NextCursor != "" {
		t.Fatalf("second filtered page = %+v", second)
	}
	filter.AcceptedFrom, filter.AcceptedTo = nil, &signed
	if before := load(filter, examScriptAvailable, "", ""); len(before.Items) != 0 {
		t.Fatalf("time boundary should be exclusive: %+v", before)
	}
	if _, err := s.examRecordsAt(AgreementFilter{Limit: 1, Version: older.Version}, examScriptUnavailable, "", first.NextCursor, now); !errors.Is(err, ErrAgreementConflict) {
		t.Fatalf("cross-version cursor accepted: %v", err)
	}
	if err := s.DB.Model(&entity.AgreementHead{}).Where("id = ?", AgreementHeadID(ClientKindExamClient)).Update("release_id", older.ID).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := s.examRecordsAt(AgreementFilter{Limit: 1}, examScriptAvailable, "", first.NextCursor, now); !errors.Is(err, ErrAgreementConflict) {
		t.Fatalf("cursor from old default head accepted: %v", err)
	}
}

func TestExamAgreementRecordsBoundSparseCandidateScan(t *testing.T) {
	s, current, _, now := examAgreementFixture(t)
	var scripts []entity.UserScript
	for id := int32(1); id <= examRecordScanLimit+1; id++ {
		row := entity.UserScript{ID: id, UserID: 1, VersionID: 1, ShortCode: fmt.Sprintf("test%012d", id), Enabled: true, AgreementReleaseID: &current.ID}
		if id > 1 {
			row.LauncherExpiresAt = &now
		}
		scripts = append(scripts, row)
	}
	if err := s.DB.CreateInBatches(&scripts, 20).Error; err != nil {
		t.Fatal(err)
	}
	filter := AgreementFilter{Limit: 25}
	first, err := s.examRecordsAt(filter, examScriptAvailable, "", "", now)
	if err != nil || len(first.Items) != 0 || first.NextCursor != fmt.Sprintf("%d.2", current.ID) {
		t.Fatalf("sparse page = %+v, %v", first, err)
	}
	second, err := s.examRecordsAt(filter, examScriptAvailable, "", first.NextCursor, now)
	if err != nil || len(second.Items) != 1 || second.Items[0].ScriptID != 1 || second.NextCursor != "" {
		t.Fatalf("sparse continuation = %+v, %v", second, err)
	}
}
