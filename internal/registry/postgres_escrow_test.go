package registry

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

// Use PostgreSQL decimal literals and text reads at both ends. Even float64
// cannot preserve each millionth at the test balance used for the escrow.
func TestPostgresEscrowWalletTransfers(t *testing.T) {
	usePostgresTestSchema(t)
	resetRegistryDBState(t)
	t.Cleanup(func() { resetRegistryDBState(t) })
	cfg, err := ConfigWithError()
	if err != nil {
		t.Fatal(err)
	}
	db, err := RegisterDBWithError(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var admin entity.User
	if err := db.First(&admin, 1).Error; err != nil {
		t.Fatal(err)
	}

	wallet := func(t *testing.T, name, amount string) (entity.User, func(string)) {
		t.Helper()
		owner := entity.User{Username: name, Role: "user", Status: "enabled", Password: "fixture"}
		if err := db.Create(&owner).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Exec("UPDATE users SET balance=?, gift_balance=7.100001 WHERE id=?", amount, owner.ID).Error; err != nil {
			t.Fatal(err)
		}
		return owner, func(want string) {
			t.Helper()
			var principal, gift string
			if err := db.Raw("SELECT balance::text, gift_balance::text FROM users WHERE id=?", owner.ID).Row().Scan(&principal, &gift); err != nil {
				t.Fatal(err)
			}
			if principal != want || gift != "7.100001" {
				t.Fatalf("wallet=%s, gift=%s, want %s and 7.100001", principal, gift, want)
			}
		}
	}
	t.Run("freeze-transfer-settle-close-retry", func(t *testing.T) {
		owner, check := wallet(t, "pg-escrow", "100000000123.456789")
		token := entity.AccessToken{UserID: owner.ID, Name: "test", TokenHash: strings.Repeat("c", 64), TokenPrefix: "fixture"}
		if err := db.Create(&token).Error; err != nil {
			t.Fatal(err)
		}
		script := entity.UserScript{
			UserID: owner.ID, VersionID: 1, Name: "test", Enabled: true, ShortCode: "escrow0123456789",
			BillingMode: entity.ScriptBillingModeEscrow, EscrowWorkTracked: true, AccessTokenID: token.ID,
		}
		if err := db.Create(&script).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Model(&token).Update("script_id", script.ID).Error; err != nil {
			t.Fatal(err)
		}
		for i := range 2 {
			var got service.ScriptEscrowMovement
			err := db.Transaction(func(tx *gorm.DB) error {
				var e error
				got, e = service.FreezeScriptEscrowOnCreateInTx(tx, script.ID, owner.ID)
				return e
			})
			if err != nil || got.Replayed != (i == 1) || got.WalletBeforeMicros != 100_000_000_123_456_789 || got.WalletAfterMicros != 100_000_000_043_456_789 {
				t.Fatalf("freeze %d: %+v %v", i, got, err)
			}
			check("100000000043.456789")
		}
		for _, step := range []struct {
			direction, amount, principal, held string
			revision                           int64
		}{
			{"freeze", "2.000001", "100000000041.456788", "82.000001", 1},
			{"release", "3.000002", "100000000044.456790", "78.999999", 2},
		} {
			in := service.AdminScriptEscrowTransferInput{Direction: step.direction, Amount: step.amount, Revision: step.revision, Reason: "synthetic"}
			for range 2 {
				got, err := service.TransferAdminScriptEscrowWithDB(db, admin, owner.ID, script.ID, in, "test-"+step.direction)
				if err != nil || got.Balance != step.held || got.Revision != step.revision+1 {
					t.Fatalf("admin %s: %+v %v", step.direction, got, err)
				}
				check(step.principal)
			}
		}
		// Close while an admitted request is in flight. A later settlement and
		// retrying the close must return only what that request did not consume.
		now := time.Now()
		run := entity.ScriptRunSession{
			UserID: owner.ID, ScriptID: script.ID, AccessTokenID: script.AccessTokenID, LeaseSlot: &script.ID,
			ActivatedAt: now, ExpiresAt: now.Add(time.Hour), LastHeartbeatAt: &now,
			SourceZoneHash: strings.Repeat("a", 64), TokenHash: strings.Repeat("b", 64),
		}
		if err := db.Create(&run).Error; err != nil {
			t.Fatal(err)
		}
		const request = "pg-pending"
		if err := service.BeginScriptEscrowWorkWithDB(db, script.ID, request, run.ID); err != nil {
			t.Fatal(err)
		}
		closed, err := service.CloseUserScriptWithDB(db, owner, script.ID, run.ID)
		if err != nil || closed.Status != service.ScriptCloseStatusSettling {
			t.Fatalf("close pending: %+v %v", closed, err)
		}
		check("100000000044.456790")
		settle := func(amount int64) (service.ScriptEscrowMovement, error) {
			var got service.ScriptEscrowMovement
			err := db.Transaction(func(tx *gorm.DB) error {
				var e error
				got, e = service.SettleScriptEscrowMicrosInTx(tx, script.ID, owner.ID, request, amount)
				if e != nil {
					return e
				}
				return service.CompleteScriptEscrowWorkInTx(tx, script.ID, request)
			})
			return got, err
		}
		got, err := settle(13_250_001)
		if err != nil || got.Replayed || got.EscrowAfterMicros != 65_749_998 {
			t.Fatalf("settlement: %+v %v", got, err)
		}
		// Reject the actual release INSERT in PostgreSQL, after the wallet
		// update. Roll back this transfer but retain the earlier revocation.
		if err := db.Exec("ALTER TABLE script_escrow_entries ADD CONSTRAINT test_block_release CHECK (kind <> 'release')").Error; err != nil {
			t.Fatal(err)
		}
		if err := service.FinalizeClosingScriptEscrowsWithDB(db, 16); err == nil || !strings.Contains(err.Error(), "test_block_release") {
			t.Fatalf("expected database refusal of release receipt, got %v", err)
		}
		check("100000000044.456790")
		if err := db.First(&token, token.ID).Error; err != nil || token.Status != "disabled" {
			t.Fatalf("credential still active after close: %q %v", token.Status, err)
		}
		if err := db.Exec("ALTER TABLE script_escrow_entries DROP CONSTRAINT test_block_release").Error; err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := service.FinalizeClosingScriptEscrowsWithDB(db, 16); err != nil {
				t.Fatal(err)
			}
			check("100000000110.206788")
			result, err := service.CloseUserScriptWithDB(db, owner, script.ID, 0)
			if err != nil || result.Status != service.ScriptCloseStatusRefunded || result.RefundedMicros != 65_749_998 {
				t.Fatalf("close replay: %+v %v", result, err)
			}
			replay, err := settle(13_250_001)
			if err != nil || !replay.Replayed || replay.WalletBeforeMicros != 100_000_000_044_456_790 {
				t.Fatalf("settle replay: %+v %v", replay, err)
			}
			if _, err := settle(13_250_002); !errors.Is(err, service.ErrScriptEscrowConflict) {
				t.Fatalf("conflicting replay: %v", err)
			}
			check("100000000110.206788")
		}
		var entries []entity.ScriptEscrowEntry
		if err := db.Where("script_id=?", script.ID).Order("id").Find(&entries).Error; err != nil || len(entries) != 5 ||
			entries[4].Kind != "release" || entries[4].WalletAfterMicros != 100_000_000_110_206_788 || entries[4].EscrowAfterMicros != 0 {
			t.Fatalf("escrow journal: %+v %v", entries, err)
		}
	})
	t.Run("refund-review-release-retry", func(t *testing.T) {
		owner, check := wallet(t, "pg-refund", "123.456789")
		refund := entity.TicketRefund{
			UserID: owner.ID, Kind: entity.TicketRefundKindManual, Status: entity.TicketRefundStatusPendingReview,
			RefundNo: "test-pg-manual", RequestedCents: 1105,
		}
		if err := db.Create(&refund).Error; err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if _, err := service.ReviewTicketRefundWithDB(db, admin, refund.ID, true, 1105, nil); err != nil {
				t.Fatal(err)
			}
			check("112.406789")
		}
		for range 2 {
			if _, err := service.ReconcileTicketRefundWithDB(db, admin, refund.ID, entity.TicketRefundStatusFailed, "synthetic-manual-proof"); err != nil {
				t.Fatal(err)
			}
			check("123.456789")
		}
	})
}
