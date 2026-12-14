package service

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
)

func TestScriptActivationDeleteRestoresOnlyUnredeemedRuntime(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		admin, activate, expire bool
	}{
		{name: "generated", admin: true},
		{name: "generated-expired", admin: true, expire: true},
		{name: "generated-run", admin: true, activate: true},
		{name: "wallet"},
		{name: "wallet-run", activate: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, owner, admin, version := newManagedScriptFixture(t, 10)
			if err := db.AutoMigrate(&entity.AdminScriptActivationCode{}); err != nil {
				t.Fatal(err)
			}
			var code string
			var adminCodeID int64
			if tc.admin {
				generated, err := GenerateAdminScriptActivationCodes(db, admin.ID, 1, "fixture", nil)
				if err != nil {
					t.Fatal(err)
				}
				code, adminCodeID = generated[0].Code, generated[0].ID
			} else {
				setSyntheticActivationPrice(t, db, "2")
				purchase, err := PurchaseScriptActivationCodeWithDB(db, owner.ID, "records-fixture", syntheticActivationSigningKey)
				if err != nil {
					t.Fatal(err)
				}
				code = purchase.Code
			}
			grant, err := RedeemScriptActivationCodeWithDB(db, owner.ID, code)
			if err != nil {
				t.Fatal(err)
			}
			input := CreateUserScriptInput{Name: "first binding", VersionID: version.ID, BaseDomain: "lease.example",
				BillingMode: entity.ScriptBillingModeActivation, EntitlementID: grant.ID}
			first, err := createSignedScriptFixture(t, db, owner, input)
			if err != nil {
				t.Fatal(err)
			}
			ticket, err := IssueScriptExchangeTokenWithDB(db, owner, first.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			exchange, err := ExchangeScriptTokenWithDB(db, first.ShortCode, ticket.Token)
			if err != nil {
				t.Fatal(err)
			}
			identity := strings.Repeat("ab", 32)
			if tc.activate {
				if _, err := ActivateLeasedScriptRunSessionWithDB(db, first.ShortCode, exchange.ActivationToken, identity, "127.0.0.1", 0); err != nil {
					t.Fatal(err)
				}
				if err := db.Where("script_id = ?", first.ID).Delete(&entity.ScriptExchangeToken{}).Error; err != nil {
					t.Fatal(err)
				}
			}
			if tc.expire {
				if err := db.Model(&entity.AdminScriptActivationCode{}).Where("id = ?", adminCodeID).
					Update("expires_at", time.Now().Add(-time.Minute)).Error; err != nil {
					t.Fatal(err)
				}
			}
			other := newActivationRecipient(t, db)
			if _, err := CloseUserScriptWithDB(db, other, first.ID, 0); !errors.Is(err, ErrScriptNotFound) {
				t.Fatalf("other account deleted binding: %v", err)
			}
			for range 2 {
				result, err := CloseUserScriptWithDB(db, owner, first.ID, 0)
				if err != nil || result.Status != ScriptCloseStatusDeleted {
					t.Fatalf("delete result=%+v err=%v", result, err)
				}
			}
			wantRestore := !tc.activate && !tc.expire
			var stored entity.ScriptActivationEntitlement
			if err := db.First(&stored, grant.ID).Error; err != nil {
				t.Fatal(err)
			}
			if wantRestore != (stored.ScriptID == nil) || wantRestore != (stored.RedeemedAt == nil) {
				t.Fatalf("deleted script restore=%v, want %v", stored.ScriptID == nil, wantRestore)
			}
			if tc.admin {
				row, err := GetAdminScriptActivationCodeByID(db, adminCodeID)
				if err != nil || (row.Status == entity.ScriptActivationCodeStatusUnused) != wantRestore {
					t.Fatalf("generated code status=%s restored=%v err=%v", row.Status, wantRestore, err)
				}
			}
			if _, err := ActivateLeasedScriptRunSessionWithDB(db, first.ShortCode, exchange.ActivationToken, identity, "127.0.0.1", 0); !errors.Is(err, ErrScriptTokenInvalid) {
				t.Fatalf("deleted script ticket still accepted: %v", err)
			}
			deleted, err := ListScriptActivationRecordsWithDB(db, owner.ID, ScriptActivationActionDelete, 1, 10)
			if err != nil || deleted.Total != 1 || len(deleted.Records) != 1 {
				t.Fatalf("delete history after retry: %+v err=%v", deleted, err)
			}
			entry := deleted.Records[0]
			if entry.ID != first.ID || entry.ScriptName != input.Name || entry.EntitlementID != grant.ID || entry.Restored == nil || *entry.Restored != wantRestore {
				t.Fatalf("invalid delete record: %+v", entry)
			}
			for _, action := range []string{ScriptActivationActionUse, ScriptActivationActionDelete} {
				empty, err := ListScriptActivationRecordsWithDB(db, other.ID, action, 1, 10)
				if err != nil || empty.Total != 0 || len(empty.Records) != 0 {
					t.Fatalf("history leaked to another account: %+v err=%v", empty, err)
				}
			}
			if !tc.admin {
				assertActivationWallet(t, db, owner.ID, 8, 1)
				wallet, err := ListScriptActivationCodePurchasesWithDB(db, owner.ID, syntheticActivationSigningKey, 1, 10)
				if err != nil || wallet.Total != 1 || wallet.Items[0].Code != code || (wallet.Items[0].Status == "unused") != wantRestore {
					t.Fatalf("wallet purchase did not retain correct status: err=%v", err)
				}
			}
			if !wantRestore {
				if _, err := RedeemScriptActivationCodeWithDB(db, other.ID, code); err == nil {
					t.Fatal("another account reclaimed non-restorable code")
				}
				return
			}
			again, err := RedeemScriptActivationCodeWithDB(db, owner.ID, code)
			if err != nil || again.ID != grant.ID || again.ScriptID != nil || again.FrozenUntil == nil {
				t.Fatalf("could not claim same code again: id=%d err=%v", again.ID, err)
			}
			input.Name = "second binding"
			second, err := createSignedScriptFixture(t, db, owner, input)
			if err != nil || second.ID == first.ID {
				t.Fatalf("could not bind code to replacement: script=%d err=%v", second.ID, err)
			}
			for i, want := range []int32{second.ID, first.ID} {
				use, err := ListScriptActivationRecordsWithDB(db, owner.ID, ScriptActivationActionUse, i+1, 1)
				if err != nil || use.Total != 2 || len(use.Records) != 1 || use.Records[0].ScriptID != want ||
					use.Records[0].EntitlementID != grant.ID || use.Records[0].Restored != nil || use.Records[0].CreatedAt.IsZero() {
					t.Fatalf("binding history page %d: %+v err=%v", i+1, use, err)
				}
			}
		})
	}
}

func TestScriptActivationRecordsProjectLegacyAndRollbackFailedWrite(t *testing.T) {
	db, owner, _, version := newManagedScriptFixture(t, 10)
	setSyntheticActivationPrice(t, db, "2")
	purchased, err := PurchaseScriptActivationCodeWithDB(db, owner.ID, "legacy-fixture", syntheticActivationSigningKey)
	if err != nil {
		t.Fatal(err)
	}
	grant, err := RedeemScriptActivationCodeWithDB(db, owner.ID, purchased.Code)
	if err != nil {
		t.Fatal(err)
	}
	first, err := createSignedScriptFixture(t, db, owner, CreateUserScriptInput{Name: "legacy binding", VersionID: version.ID,
		BaseDomain: "lease.example", BillingMode: entity.ScriptBillingModeActivation, EntitlementID: grant.ID})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Where("script_id = ?", first.ID).Delete(&entity.ScriptActivationRecord{}).Error; err != nil {
		t.Fatal(err)
	}
	use, err := ListScriptActivationRecordsWithDB(db, owner.ID, ScriptActivationActionUse, 1, 10)
	if err != nil || use.Total != 1 || len(use.Records) != 1 || use.Records[0].ScriptName != "legacy binding" ||
		use.Records[0].CreatedAt.IsZero() || use.Records[0].Restored != nil {
		t.Fatalf("legacy binding projection: %+v err=%v", use, err)
	}

	if err := db.Exec(`CREATE TRIGGER fixture_fail_delete_audit BEFORE INSERT ON script_activation_records
		WHEN NEW.action = 'delete' BEGIN SELECT RAISE(ABORT, 'fixture audit insert failed'); END`).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := CloseUserScriptWithDB(db, owner, first.ID, 0); err == nil || !strings.Contains(err.Error(), "fixture audit insert failed") {
		t.Fatalf("expected audit write failure, got %v", err)
	}
	var script entity.UserScript
	if err := db.First(&script, first.ID).Error; err != nil || script.DeletedAt != nil || !script.Enabled {
		t.Fatalf("script changed despite rollback: deleted=%v enabled=%v err=%v", script.DeletedAt != nil, script.Enabled, err)
	}
	if bound, found, err := GetScriptActivationEntitlementByScriptWithDB(db, owner.ID, first.ID); err != nil || !found || bound.ID != grant.ID {
		t.Fatalf("activation was detached despite rollback: found=%v err=%v", found, err)
	}
	var snapshots int64
	if err := db.Model(&entity.ScriptActivationRecord{}).Where("script_id = ?", first.ID).Count(&snapshots).Error; err != nil || snapshots != 0 {
		t.Fatalf("rolled-back snapshot count=%d err=%v", snapshots, err)
	}

	// Simulate a script already deleted by an older release. Listing it does
	// not perform a retroactive restoration or manufacture an audit snapshot.
	if err := db.Model(&script).Update("deleted_at", time.Now()).Error; err != nil {
		t.Fatal(err)
	}
	legacy, err := ListScriptActivationRecordsWithDB(db, owner.ID, ScriptActivationActionDelete, 1, 10)
	if err != nil || legacy.Total != 1 || len(legacy.Records) != 1 || legacy.Records[0].Restored == nil ||
		*legacy.Records[0].Restored || legacy.Records[0].CreatedAt.IsZero() {
		t.Fatalf("legacy deletion projection: %+v err=%v", legacy, err)
	}
	if _, found, err := GetScriptActivationEntitlementByScriptWithDB(db, owner.ID, first.ID); err != nil || !found {
		t.Fatalf("historical deletion was retroactively altered: found=%v err=%v", found, err)
	}
}
