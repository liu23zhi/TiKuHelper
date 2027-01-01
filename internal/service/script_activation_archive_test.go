package service

import (
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

func TestScriptActivationArchiveTracksEachRenewalAndRestoresOnlyLatestUnusedGrant(t *testing.T) {
	db, owner, admin, version := newManagedScriptFixture(t, 10)
	if err := db.AutoMigrate(&entity.AdminScriptActivationCode{}); err != nil {
		t.Fatal(err)
	}
	codes, err := GenerateAdminScriptActivationCodes(db, admin.ID, 1, "archive", nil)
	if err != nil {
		t.Fatal(err)
	}
	first, err := RedeemScriptActivationCodeWithDB(db, owner.ID, codes[0].Code)
	if err != nil {
		t.Fatal(err)
	}
	buyer := newActivationRecipient(t, db)
	if err := db.Model(&buyer).Update("balance", 10).Error; err != nil {
		t.Fatal(err)
	}
	setSyntheticActivationPrice(t, db, "2")
	shared, err := PurchaseScriptActivationCodeWithDB(db, buyer.ID, "shared", syntheticActivationSigningKey)
	if err != nil {
		t.Fatal(err)
	}
	last, err := PurchaseScriptActivationCodeWithDB(db, owner.ID, "last", syntheticActivationSigningKey)
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{shared.Code, last.Code} {
		if _, err := RedeemScriptActivationCodeWithDB(db, owner.ID, code); err != nil {
			t.Fatal(err)
		}
	}
	// Equal binding timestamps must still produce deterministic pagination.
	now := time.Now().UTC().Truncate(time.Second)
	db = db.Session(&gorm.Session{NowFunc: func() time.Time { return now }})
	item, err := createSignedScriptFixture(t, db, owner, CreateUserScriptInput{
		Name: "first", VersionID: version.ID, BaseDomain: "lease.example",
		BillingMode: entity.ScriptBillingModeActivation, EntitlementID: first.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, cycle := range []struct {
		name, nextName, code string
		oldID, newID         int64
	}{
		{"first", "shared", codes[0].Code, first.ID, shared.EntitlementID},
		{"shared", "last", shared.Code, shared.EntitlementID, last.EntitlementID},
	} {
		exchange, err := IssueScriptExchangeTokenWithDB(db, owner, item.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		activation, err := ExchangeScriptTokenWithDB(db, item.ShortCode, exchange.Token)
		if err != nil {
			t.Fatal(err)
		}
		origin, err := url.Parse(activation.LaunchOrigin)
		if err != nil {
			t.Fatal(err)
		}
		identity := strings.Repeat("ab", 32)
		session, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, activation.ActivationToken, identity, "127.0.0.1", 0)
		if err != nil {
			t.Fatal(err)
		}
		if err := EndScriptRunSessionWithDB(db, item.ShortCode, "Bearer "+session.Token, identity, "127.0.0.1", origin.Host); err != nil {
			t.Fatal(err)
		}
		// Ticket cleanup and subsequent edits must not change historical usage.
		if err := db.Where("script_id = ?", item.ID).Delete(&entity.ScriptExchangeToken{}).Error; err != nil {
			t.Fatal(err)
		}
		item, err = UpdateUserScriptWithDB(db, owner, item.ID, UpdateUserScriptInput{Name: cycle.nextName})
		if err != nil || item.RunConsumedAt == nil {
			t.Fatalf("missing consumption before renewal: %v", err)
		}
		if err := db.Transaction(func(tx *gorm.DB) error {
			if err := archiveConsumedScriptEntitlementInTx(tx, item.UserScript); err != nil {
				return err
			}
			return BindScriptActivationEntitlementInTx(tx, owner.ID, cycle.newID, item.ID)
		}); err != nil {
			t.Fatal(err)
		}
		var saved entity.ScriptActivationEntitlement
		if err := db.First(&saved, cycle.oldID).Error; err != nil || saved.ArchivedScriptID == nil ||
			*saved.ArchivedScriptID != item.ID || saved.ScriptID != nil || saved.ArchivedScriptName != cycle.name ||
			saved.ActivationTicketID == nil || saved.RunSessionID == nil || saved.RunConsumedAt == nil ||
			!saved.RunConsumedAt.Equal(*item.RunConsumedAt) || activeScriptActivationFreeze(saved, now) != nil {
			t.Fatalf("lost spent grant %d: %v", cycle.oldID, err)
		}
		for _, userID := range []int32{owner.ID, buyer.ID} {
			if _, err := RedeemScriptActivationCodeWithDB(db, userID, cycle.code); !errors.Is(err, ErrAdminScriptActivationCodeUsed) {
				t.Fatalf("spent code available to user %d: %v", userID, err)
			}
		}
		if err := db.Transaction(func(tx *gorm.DB) error {
			return BindScriptActivationEntitlementInTx(tx, owner.ID, cycle.oldID, item.ID)
		}); !errors.Is(err, ErrScriptActivationEntitlementUnavailable) {
			t.Fatalf("archived ID reused directly: %v", err)
		}
		current, ok, err := GetScriptActivationEntitlementByScriptWithDB(db, owner.ID, item.ID)
		if err != nil || !ok || current.ID != cycle.newID || current.RunConsumedAt != nil {
			t.Fatalf("wrong current grant after renewal: %v", err)
		}
		fresh, err := loadScriptListItemWithDB(db, item.ID, owner.ID)
		if err != nil || fresh.RunConsumedAt != nil || fresh.Command == "" {
			t.Fatalf("archived grant blocked current command: %v", err)
		}
	}
	if _, err := CloseUserScriptWithDB(db, owner, item.ID, 0); err != nil {
		t.Fatal(err)
	}
	deleted, err := ListScriptActivationRecordsWithDB(db, owner.ID, ScriptActivationActionDelete, 1, 10)
	if err != nil || deleted.Total != 1 || len(deleted.Records) != 1 || deleted.Records[0].EntitlementID != last.EntitlementID ||
		deleted.Records[0].Restored == nil || !*deleted.Records[0].Restored {
		t.Fatalf("deletion restored the wrong code: %+v %v", deleted, err)
	}
	for index, id := range []int64{last.EntitlementID, shared.EntitlementID, first.ID} {
		page, err := ListScriptActivationRecordsWithDB(db, owner.ID, ScriptActivationActionUse, index+1, 1)
		if err != nil || page.Total != 3 || len(page.Records) != 1 || page.Records[0].EntitlementID != id ||
			page.Records[0].ScriptID != item.ID || page.Records[0].ScriptName != []string{"last", "shared", "first"}[index] {
			t.Fatalf("incorrect binding history page %d: %+v %v", index+1, page, err)
		}
	}
	history, err := ListScriptActivationRecordsWithDB(db, buyer.ID, ScriptActivationActionUse, 1, 10)
	if err != nil || history.Total != 0 {
		t.Fatalf("recipient history leaked to purchaser: %v", err)
	}
	purchases, err := ListScriptActivationCodePurchasesWithDB(db, buyer.ID, syntheticActivationSigningKey, 1, 10)
	if err != nil || len(purchases.Items) != 1 || purchases.Items[0].Status != entity.ScriptActivationCodeStatusUsed || purchases.Items[0].ScriptBoundAt == nil {
		t.Fatalf("archived code advertised as reusable: %v", err)
	}
	code, err := GetAdminScriptActivationCodeByID(db, codes[0].ID)
	if err != nil || code.Status != entity.ScriptActivationCodeStatusUsed {
		t.Fatalf("admin code lost its used status: %v", err)
	}
	events, err := ListAdminScriptActivationCodeUsages(db, code)
	if err != nil || len(events) != 3 || events[1].Kind != "bind" || events[2].Kind != "run" {
		t.Fatalf("incomplete admin history: %+v %v", events, err)
	}
	for _, event := range events {
		if event.ScriptID == nil || *event.ScriptID != item.ID || event.ScriptName != "first" {
			t.Fatalf("admin code inherited a later binding: %+v", event)
		}
	}
	if grant, err := RedeemScriptActivationCodeWithDB(db, owner.ID, last.Code); err != nil || grant.FrozenUntil == nil {
		t.Fatalf("latest unused grant was not restored: %v", err)
	}
}

func TestScriptActivationArchiveRequiresCompleteReceiptAndRollsBackHistory(t *testing.T) {
	db, owner, _, version := newManagedScriptFixture(t, 10)
	setSyntheticActivationPrice(t, db, "2")
	bought, err := PurchaseScriptActivationCodeWithDB(db, owner.ID, "old", syntheticActivationSigningKey)
	if err != nil {
		t.Fatal(err)
	}
	grant, err := RedeemScriptActivationCodeWithDB(db, owner.ID, bought.Code)
	if err != nil {
		t.Fatal(err)
	}
	item, err := createSignedScriptFixture(t, db, owner, CreateUserScriptInput{
		Name: "legacy", VersionID: version.ID, BaseDomain: "lease.example",
		BillingMode: entity.ScriptBillingModeActivation, EntitlementID: grant.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	archive := func(script entity.UserScript) error {
		return db.Transaction(func(tx *gorm.DB) error {
			return archiveConsumedScriptEntitlementInTx(tx, script)
		})
	}
	for _, markers := range []map[string]any{
		{"activation_ticket_id": nil, "run_session_id": 12, "run_consumed_at": time.Now()},
		{"activation_ticket_id": 11, "run_session_id": nil, "run_consumed_at": time.Now()},
		{"activation_ticket_id": 11, "run_session_id": 12, "run_consumed_at": nil},
	} {
		if err := db.Model(&grant).Updates(markers).Error; err != nil {
			t.Fatal(err)
		}
		if err := archive(item.UserScript); !errors.Is(err, ErrScriptActivationEntitlementUnavailable) {
			t.Fatalf("archived partial consumption: %v", err)
		}
	}
	if err := db.Model(&grant).Update("run_consumed_at", time.Now()).Error; err != nil {
		t.Fatal(err)
	}
	wrongOwner := item.UserScript
	wrongOwner.UserID++
	if err := archive(wrongOwner); !errors.Is(err, ErrScriptActivationEntitlementUnavailable) {
		t.Fatalf("archived another account's grant: %v", err)
	}
	if err := db.Exec(`CREATE TRIGGER fail_archive BEFORE DELETE ON script_activation_records
		BEGIN SELECT RAISE(ABORT, 'injected archive failure'); END`).Error; err != nil {
		t.Fatal(err)
	}
	if err := archive(item.UserScript); err == nil || !strings.Contains(err.Error(), "injected archive failure") {
		t.Fatalf("archive did not reach the simulated failure: %v", err)
	}
	current, ok, err := GetScriptActivationEntitlementByScriptWithDB(db, owner.ID, item.ID)
	if err != nil || !ok || current.ID != grant.ID || current.ArchivedScriptID != nil {
		t.Fatalf("failed archival lost the current grant: %v", err)
	}
	if err := db.Exec("DROP TRIGGER fail_archive").Error; err != nil {
		t.Fatal(err)
	}
	// A pre-log binding still has script_bound_at. Archive the projected
	// name now so a later rename does not rewrite this history.
	if result := db.Where("script_id = ?", item.ID).Delete(&entity.ScriptActivationRecord{}); result.Error != nil || result.RowsAffected != 1 {
		t.Fatalf("missing original use row: %v", result.Error)
	}
	if err := archive(item.UserScript); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&item.UserScript).Updates(map[string]any{"name": "later", "deleted_at": time.Now()}).Error; err != nil {
		t.Fatal(err)
	}
	history, err := ListScriptActivationRecordsWithDB(db, owner.ID, ScriptActivationActionUse, 1, 10)
	if err != nil || history.Total != 1 || len(history.Records) != 1 || history.Records[0].ScriptName != "legacy" ||
		history.Records[0].EntitlementID != grant.ID || !history.Records[0].CreatedAt.Equal(*current.ScriptBoundAt) {
		t.Fatalf("legacy archive lost its snapshot: %+v %v", history, err)
	}
	deletions, err := ListScriptActivationRecordsWithDB(db, owner.ID, ScriptActivationActionDelete, 1, 10)
	if err != nil || deletions.Total != 0 {
		t.Fatalf("later script deletion fabricated a grant deletion: %+v %v", deletions, err)
	}
}
