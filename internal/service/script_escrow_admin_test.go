package service

import (
	"errors"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

func adminEscrowFixture(t *testing.T) (*gorm.DB, entity.User, entity.User, ScriptListItem) {
	t.Helper()
	db, owner, admin, version := newManagedScriptFixture(t, 100)
	if err := db.AutoMigrate(&entity.Log{}, &entity.IdempotencyRecord{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&owner).Update("gift_balance", "7.100001").Error; err != nil {
		t.Fatal(err)
	}
	script, err := createSignedScriptFixture(t, db, owner, CreateUserScriptInput{
		Name: "admin transfer fixture", VersionID: version.ID, BaseDomain: "lease.example", BillingMode: entity.ScriptBillingModeEscrow,
	})
	if err != nil {
		t.Fatal(err)
	}
	return db, owner, admin, script
}

func checkAdminEscrowAudit(t *testing.T, db *gorm.DB, target int64) {
	t.Helper()
	var count int64
	if err := db.Model(&entity.Log{}).Where("module = ?", "script_escrow").Count(&count).Error; err != nil || count != target {
		t.Fatalf("audit count = %d (%v), want %d", count, err, target)
	}
}

func TestAdminScriptEscrowTransferMaintainsWalletJournalAndClosesNeverRun(t *testing.T) {
	db, owner, admin, script := adminEscrowFixture(t)
	items, err := ListAdminUserScriptEscrowsWithDB(db, admin, owner.ID)
	if err != nil || len(items) != 1 || items[0] != (AdminUserScriptEscrow{ScriptID: script.ID, Name: script.Name, Balance: "80.000000", Revision: 1, Modifiable: true}) {
		t.Fatalf("list before transfer: %+v %v", items, err)
	}
	if _, err := ListAdminUserScriptEscrowsWithDB(db, owner, owner.ID); !errors.Is(err, ErrScriptForbidden) {
		t.Fatalf("non-admin picker: %v", err)
	}
	input := AdminScriptEscrowTransferInput{Direction: "freeze", Amount: "2.000001", Revision: 1, Reason: "synthetic trial"}
	if _, err := TransferAdminScriptEscrowWithDB(db, owner, owner.ID, script.ID, input, "normal-user"); !errors.Is(err, ErrScriptForbidden) {
		t.Fatalf("non-admin transfer: %v", err)
	}
	if _, err := TransferAdminScriptEscrowWithDB(db, admin, admin.ID, script.ID, input, "wrong-owner"); !errors.Is(err, ErrScriptNotFound) {
		t.Fatalf("wrong target owner: %v", err)
	}
	if _, err := TransferAdminScriptEscrowWithDB(db, admin, owner.ID, script.ID, input, ""); !errors.Is(err, ErrIdempotencyKeyInvalid) {
		t.Fatalf("missing idempotency key: %v", err)
	}
	want := AdminScriptEscrowTransferResult{ScriptID: script.ID, Balance: "82.000001", Revision: 2}
	for i := range 2 {
		got, err := TransferAdminScriptEscrowWithDB(db, admin, owner.ID, script.ID, input, "transfer-1")
		if err != nil || got != want {
			t.Fatalf("freeze/replay %d: %+v %v", i, got, err)
		}
	}
	changed := input
	changed.Reason = "other reason"
	if _, err := TransferAdminScriptEscrowWithDB(db, admin, owner.ID, script.ID, changed, "transfer-1"); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("changed payload replay: %v", err)
	}
	if _, err := TransferAdminScriptEscrowWithDB(db, admin, owner.ID, script.ID, input, "stale-revision"); !errors.Is(err, ErrScriptEscrowConflict) {
		t.Fatalf("stale revision: %v", err)
	}
	assertScriptEscrowState(t, db, owner.ID, script.ID, 17_999_999, 82_000_001, 2)
	checkAdminEscrowAudit(t, db, 1)
	input.Direction, input.Amount, input.Revision = "release", "3.000002", 2
	want = AdminScriptEscrowTransferResult{ScriptID: script.ID, Balance: "78.999999", Revision: 3}
	got, err := TransferAdminScriptEscrowWithDB(db, admin, owner.ID, script.ID, input, "transfer-2")
	if err != nil || got != want {
		t.Fatalf("release: %+v %v", got, err)
	}
	assertScriptEscrowState(t, db, owner.ID, script.ID, 21_000_001, 78_999_999, 3)
	checkAdminEscrowAudit(t, db, 2)
	listed, err := ListUserScriptsWithDB(db, admin, true)
	if err != nil || len(listed) != 1 || listed[0].EscrowAvailableMicros == nil || *listed[0].EscrowAvailableMicros != 78_999_999 || listed[0].EscrowBalance != "78.999999" {
		t.Fatalf("script manager readback: %+v %v", listed, err)
	}
	for range 2 {
		closed, err := CloseUserScriptWithDB(db, owner, script.ID, 0)
		if err != nil || closed.Status != ScriptCloseStatusRefunded || closed.RefundedMicros != 78_999_999 {
			t.Fatalf("close/replay after admin transfer: %+v %v", closed, err)
		}
	}
	assertScriptEscrowState(t, db, owner.ID, script.ID, 100_000_000, 0, 4)
	var user entity.User
	if err := db.First(&user, owner.ID).Error; err != nil || user.GiftBalance != 7.100001 {
		t.Fatalf("gift changed: %+v %v", user.GiftBalance, err)
	}
	if afterClose, err := TransferAdminScriptEscrowWithDB(db, admin, owner.ID, script.ID, input, "transfer-2"); err != nil || afterClose != want {
		t.Fatalf("an old committed receipt remains replayable after close: %+v %v", afterClose, err)
	}
}

func TestAdminScriptEscrowTransferClosesTrackedUsedScriptAfterLeaseEnds(t *testing.T) {
	db, owner, item, run, _ := activateEscrowCloseFixture(t)
	if err := db.AutoMigrate(&entity.Log{}, &entity.IdempotencyRecord{}); err != nil {
		t.Fatal(err)
	}
	var admin entity.User
	if err := db.Where("role = ?", "admin").First(&admin).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&run).Update("revoked_at", time.Now()).Error; err != nil {
		t.Fatal(err)
	}
	input := AdminScriptEscrowTransferInput{Direction: "release", Amount: "5", Revision: 1, Reason: "synthetic settled script"}
	got, err := TransferAdminScriptEscrowWithDB(db, admin, owner.ID, item.ID, input, "release-after-lease")
	if err != nil || got.Balance != "75.000000" {
		t.Fatalf("used script transfer: %+v %v", got, err)
	}
	closed, err := CloseUserScriptWithDB(db, owner, item.ID, 0)
	if err != nil || closed.Status != ScriptCloseStatusRefunded || closed.RefundedMicros != 75_000_000 || closed.NeedsReconciliation {
		t.Fatalf("tracked close should immediately refund only the amount remaining after transfer: %+v %v", closed, err)
	}
	if err := FinalizeClosingScriptEscrowsWithDB(db, 16); err != nil {
		t.Fatal(err)
	}
	assertScriptEscrowState(t, db, owner.ID, item.ID, 100_000_000, 0, 3)
	closed, err = CloseUserScriptWithDB(db, owner, item.ID, 0)
	if err != nil || closed.Status != ScriptCloseStatusRefunded || closed.RefundedMicros != 75_000_000 {
		t.Fatalf("only the remaining escrow was returned: %+v %v", closed, err)
	}
}

func TestAdminScriptEscrowTransferDoesNotAuthorizeCorruptNeverRunClose(t *testing.T) {
	db, owner, admin, script := adminEscrowFixture(t)
	input := AdminScriptEscrowTransferInput{Direction: "release", Amount: "1", Revision: 1, Reason: "synthetic checked transfer"}
	if _, err := TransferAdminScriptEscrowWithDB(db, admin, owner.ID, script.ID, input, "before-corruption"); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&entity.ScriptEscrowEntry{}).Where("script_id = ? AND kind = ?", script.ID, scriptEscrowAdminRelease).
		Update("wallet_after_micros", gorm.Expr("wallet_after_micros + 1")).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := CloseUserScriptWithDB(db, owner, script.ID, 0); !errors.Is(err, ErrScriptEscrowClosePending) {
		t.Fatalf("manual adjustment with inconsistent journal must fail closed, got %v", err)
	}
	assertScriptEscrowState(t, db, owner.ID, script.ID, 21_000_000, 79_000_000, 2)
	var actual entity.UserScript
	if err := db.First(&actual, script.ID).Error; err != nil || actual.DeletedAt != nil || actual.EscrowClosingAt != nil {
		t.Fatalf("script not restored atomically after failed release: %+v %v", actual, err)
	}
}

func TestAdminScriptEscrowTransferRejectsIneligibleStatesAndAuditFailure(t *testing.T) {
	for _, state := range []string{"closing", "untracked", "active", "pending", "wrong-mode", "deleted", "insufficient-principal", "over-release", "audit-error"} {
		t.Run(state, func(t *testing.T) {
			db, owner, admin, script := adminEscrowFixture(t)
			input := AdminScriptEscrowTransferInput{Direction: "freeze", Amount: "1", Revision: 1, Reason: "synthetic test"}
			var writeErr error
			var wantErr error = ErrScriptEscrowConflict
			switch state {
			case "closing":
				writeErr = db.Model(&entity.UserScript{}).Where("id = ?", script.ID).Update("escrow_closing_at", time.Now()).Error
			case "untracked":
				writeErr = db.Model(&entity.UserScript{}).Where("id = ?", script.ID).Update("escrow_work_tracked", false).Error
			case "active":
				writeErr = db.Create(&entity.ScriptRunSession{ScriptID: script.ID, UserID: owner.ID, AccessTokenID: script.AccessTokenID, TokenHash: "synthetic-test-" + state, ExpiresAt: time.Now().Add(time.Hour)}).Error
			case "pending":
				writeErr = db.Create(&entity.ScriptEscrowWork{ScriptID: script.ID, RequestID: "synthetic-admitted", SessionID: 123}).Error
			case "wrong-mode", "deleted":
				wantErr = ErrScriptNotFound
				if state == "deleted" {
					writeErr = db.Model(&entity.UserScript{}).Where("id = ?", script.ID).Update("deleted_at", time.Now()).Error
				} else {
					writeErr = db.Model(&entity.UserScript{}).Where("id = ?", script.ID).Update("billing_mode", entity.ScriptBillingModeActivation).Error
				}
			case "insufficient-principal":
				input.Amount, wantErr = "20.000001", ErrScriptEscrowInsufficient
			case "over-release":
				input.Direction, input.Amount, wantErr = "release", "80.000001", ErrScriptEscrowInsufficient
			case "audit-error":
				wantErr = errors.New("synthetic audit failure")
				writeErr = db.Callback().Create().Before("gorm:create").Register("test:admin-escrow-audit", func(tx *gorm.DB) {
					if _, ok := tx.Statement.Dest.(*entity.Log); ok {
						tx.AddError(wantErr)
					}
				})
			}
			if writeErr != nil {
				t.Fatal(writeErr)
			}
			if _, err := TransferAdminScriptEscrowWithDB(db, admin, owner.ID, script.ID, input, "test-"+state); !errors.Is(err, wantErr) {
				t.Fatalf("transfer error = %v, want %v", err, wantErr)
			}
			assertScriptEscrowState(t, db, owner.ID, script.ID, 20_000_000, 80_000_000, 1)
			checkAdminEscrowAudit(t, db, 0)
			items, err := ListAdminUserScriptEscrowsWithDB(db, admin, owner.ID)
			if err != nil {
				t.Fatal(err)
			}
			if state == "closing" || state == "untracked" || state == "active" || state == "pending" {
				if len(items) != 1 || items[0].Modifiable {
					t.Fatalf("picker enabled ineligible script: %+v", items)
				}
			} else if (state == "wrong-mode" || state == "deleted") && len(items) != 0 {
				t.Fatalf("picker included invalid script: %+v", items)
			}
		})
	}
}
