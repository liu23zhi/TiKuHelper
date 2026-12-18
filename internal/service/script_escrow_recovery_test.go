package service

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func recordHistoricalEscrowCharge(t *testing.T, db *gorm.DB, script ScriptListItem, run entity.ScriptRunSession, request, state string, amounts ...int64) {
	t.Helper()
	if err := BeginScriptEscrowWorkWithDB(db, script.ID, request, run.ID); err != nil {
		t.Fatal(err)
	}
	var total int64
	for _, a := range amounts {
		total += a
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		move, err := SettleScriptEscrowMicrosInTx(tx, script.ID, script.UserID, request, total)
		if err != nil {
			return err
		}
		balance, held := move.WalletBeforeMicros, move.EscrowBeforeMicros
		for _, amount := range amounts {
			before := balance
			deduct := min(held, amount)
			held -= deduct
			balance -= amount - deduct
			bill := entity.BillingRecord{
				UserID: script.UserID, AccessTokenID: script.AccessTokenID, RequestID: request, Type: normalSearchBillingRecordType, Provider: "ai",
				Amount: ScriptEscrowYuan(amount), BalanceBefore: ScriptEscrowYuan(before), BalanceAfter: ScriptEscrowYuan(balance),
				UnitPriceSnapshot: fmt.Sprintf("provider=ai script_mode=escrow script_multiplier=1.000000 script_base_amount=%.8f script_charge_amount=%s", ScriptEscrowYuan(amount), formatScriptEscrowMicros(amount)),
			}
			if err := tx.Create(&bill).Error; err != nil {
				return err
			}
		}
		return tx.Model(&entity.ScriptEscrowWork{}).Where("script_id=? AND request_id=?", script.ID, request).UpdateColumn("state", state).Error
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestEscrowHistoricalMultipleReceiptsReleaseExactlyOnce(t *testing.T) {
	db, owner, script, run, _ := activateEscrowCloseFixture(t)
	recordHistoricalEscrowCharge(t, db, script, run, "historical-a", "", 10_000, 1_300, 22)
	recordHistoricalEscrowCharge(t, db, script, run, "historical-b", entity.EscrowWorkDone, 80_000, 7_200, 30)
	const refund = 80_000_000 - 11_322 - 87_230
	for i := range 2 {
		result, err := CloseUserScriptWithDB(db, owner, script.ID, run.ID)
		if err != nil || result.Status != ScriptCloseStatusRefunded || result.RefundedMicros != refund {
			t.Fatalf("close %d %+v: %v", i, result, err)
		}
		if err := FinalizeClosingScriptEscrowsWithDB(db, 32); err != nil {
			t.Fatal(err)
		}
	}
	assertEscrowClosingBalances(t, db, owner.ID, script.ID, ScriptEscrowYuan(20_000_000+refund), 0, true)
	for _, check := range []struct {
		table  any
		filter string
		count  int64
	}{
		{&entity.ScriptEscrowWork{}, "state='done' AND done_at IS NOT NULL", 2},
		{&entity.BillingRecord{}, "type='normal_search'", 6},
		{&entity.ScriptEscrowEntry{}, "kind='settle'", 2},
	} {
		var count int64
		if err := db.Model(check.table).Where(check.filter).Count(&count).Error; err != nil || count != check.count {
			t.Fatalf("%T expected %d got %d: %v", check.table, check.count, count, err)
		}
	}
}

func TestEscrowHistoricalRecoveryMatchesSplitEscrowAndWallet(t *testing.T) {
	db, owner, script, run, _ := activateEscrowCloseFixture(t)
	recordHistoricalEscrowCharge(t, db, script, run, "split", "", 79_000_000, 2_500_001)
	if err := db.Transaction(func(tx *gorm.DB) error {
		for _, tc := range []struct {
			request string
			owner   int32
			amount  int64
			match   bool
		}{
			{"split", owner.ID, 81_500_001, true}, {"split", owner.ID, 81_500_002, false},
			{"split", owner.ID + 1, 81_500_001, false}, {"different", owner.ID, 81_500_001, false},
		} {
			got, err := EscrowSettlementMatchesInTx(tx, script.ID, tc.owner, tc.request, tc.amount)
			if err != nil || got != tc.match {
				t.Fatalf("lookup %+v got %v err=%v", tc, got, err)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	result, err := CloseUserScriptWithDB(db, owner, script.ID, run.ID)
	if err != nil || result.Status != ScriptCloseStatusRefunded || result.RefundedMicros != 0 {
		t.Fatalf("%+v %v", result, err)
	}
	assertEscrowClosingBalances(t, db, owner.ID, script.ID, 18.499999, 0, true)
}

func TestEscrowHistoricalRecoveryRejectsInsufficientEvidence(t *testing.T) {
	for _, tc := range []struct{ name, sql, want string }{
		{"wrong session", "UPDATE script_escrow_work SET session_id=99999", "conflict"},
		{"wrong session key", "UPDATE script_run_sessions SET access_token_id=99999", "conflict"},
		{"token ownership", "UPDATE access_tokens SET user_id=99999", "conflict"},
		{"billing owner", "UPDATE billing_records SET user_id=99999", "conflict"},
		{"billing key", "UPDATE billing_records SET access_token_id=99999", "conflict"},
		{"billing request", "UPDATE billing_records SET request_id='other'", "conflict"},
		{"ordinary bill", "UPDATE billing_records SET unit_price_snapshot='provider=ai'", "conflict"},
		{"altered tariff", "UPDATE billing_records SET unit_price_snapshot=REPLACE(unit_price_snapshot,'script_multiplier=1.000000','script_multiplier=2.000000')", "conflict"},
		{"wallet imbalance", "UPDATE billing_records SET balance_after=balance_after+1", "conflict"},
		{"gift double charge", "UPDATE billing_records SET gift_charged=0.001", "conflict"},
		{"rounding would hide mismatch", "UPDATE billing_records SET amount=amount+0.00000001", "conflict"},
		{"extra bill", "INSERT INTO billing_records(user_id,access_token_id,type,request_id,amount) VALUES(999,999,'normal_search','broken',0.5)", "conflict"},
		{"receipt only", "DELETE FROM billing_records", "conflict"},
		{"bill only", "DELETE FROM script_escrow_entries WHERE kind='settle'", "conflict"},
		{"wrong operation hash", "UPDATE script_escrow_entries SET operation_hash='wrong' WHERE kind='settle'", "conflict"},
		{"wrong receipt owner", "UPDATE script_escrow_entries SET user_id=999 WHERE kind='settle'", "conflict"},
		{"wrong receipt amount", "UPDATE script_escrow_entries SET amount_micros=12 WHERE kind='settle'", "conflict"},
		{"incorrect escrow delta", "UPDATE script_escrow_entries SET escrow_before_micros=10 WHERE kind='settle'", "conflict"},
		{"incorrect wallet delta", "UPDATE script_escrow_entries SET wallet_before_micros=10 WHERE kind='settle'", "conflict"},
		{"no evidence", "", "unknown"}, {"only free lines", "", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, owner, script, run, _ := activateEscrowCloseFixture(t)
			switch tc.name {
			case "no evidence":
				if err := db.Create(&entity.ScriptEscrowWork{ScriptID: script.ID, RequestID: "broken", SessionID: run.ID}).Error; err != nil {
					t.Fatal(err)
				}
			case "only free lines":
				recordHistoricalEscrowCharge(t, db, script, run, "broken", "", 0)
			default:
				recordHistoricalEscrowCharge(t, db, script, run, "broken", entity.EscrowWorkDone, 123_456)
				if err := db.Exec(tc.sql).Error; err != nil {
					t.Fatal(err)
				}
			}
			result, err := CloseUserScriptWithDB(db, owner, script.ID, run.ID)
			if err != nil || result.Status != ScriptCloseStatusSettling || !result.NeedsReconciliation || result.EscrowSettlementState != tc.want {
				t.Fatalf("expected %s, got %+v %v", tc.want, result, err)
			}
			if err := FinalizeClosingScriptEscrowsWithDB(db, 32); err != nil {
				t.Fatal(err)
			}
			var work entity.ScriptEscrowWork
			if err := db.First(&work, "script_id=?", script.ID).Error; err != nil || work.DoneAt != nil || work.State != tc.want {
				t.Fatalf("work state=%s done=%v err=%v", work.State, work.DoneAt, err)
			}
			assertEscrowCloseList(t, db, owner, script.ID, true, true)
			var releases int64
			if err := db.Model(&entity.ScriptEscrowEntry{}).Where("kind='release'").Count(&releases).Error; err != nil || releases != 0 {
				t.Fatalf("unsafe release %d: %v", releases, err)
			}
		})
	}
}

func TestEscrowRestartWorkerRepairsProvenHistoricalWork(t *testing.T) {
	db, owner, script, run, _ := activateEscrowCloseFixture(t)
	recordHistoricalEscrowCharge(t, db, script, run, "on-restart", entity.EscrowWorkRunning, 300_000)
	closing, err := CloseUserScriptWithDB(db, owner, script.ID, run.ID)
	if err != nil || closing.EscrowSettlementState != entity.EscrowWorkRunning || closing.NeedsReconciliation {
		t.Fatalf("live work changed: %+v %v", closing, err)
	}
	// Model a pre-upgrade database already in settling, with no live queue.
	if err := db.Model(&entity.ScriptEscrowWork{}).Where("script_id=?", script.ID).UpdateColumn("state", "").Error; err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "legacy.db")
	if err := db.Exec("VACUUM INTO ?", path).Error; err != nil {
		t.Fatal(err)
	}
	fresh, err := gorm.Open(sqlite.Open(path), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := fresh.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	done := StartScriptEscrowCloseWorker(ctx, fresh)
	defer func() { cancel(); <-done }()
	for {
		var n int64
		if err := fresh.Model(&entity.ScriptEscrowEntry{}).Where("kind='release'").Count(&n).Error; err != nil {
			t.Fatal(err)
		}
		if n == 1 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("startup worker skipped old pending work")
		case <-time.After(10 * time.Millisecond):
		}
	}
	assertEscrowClosingBalances(t, fresh, owner.ID, script.ID, 99.7, 0, true)
}

// A closing script whose admission finished after DELETE has no caller left
// to trigger its normal immediate finalizer. It depends on worker fairness.
func blockedEscrowBatch(t *testing.T, bad int) (*gorm.DB, entity.User, ScriptListItem) {
	t.Helper()
	db, owner, _, version := newManagedScriptFixture(t, 100)
	now := time.Now()
	for id := 1; id <= bad; id++ {
		s := entity.UserScript{UserID: owner.ID, BillingMode: entity.ScriptBillingModeEscrow, EscrowClosingAt: &now, EscrowWorkTracked: true, ShortCode: fmt.Sprintf("bad%d", id)}
		if err := db.Create(&s).Error; err != nil {
			t.Fatal(err)
		}
	}
	script, err := createSignedScriptFixture(t, db, owner, CreateUserScriptInput{Name: "healthy", VersionID: version.ID, BaseDomain: "lease.example", BillingMode: entity.ScriptBillingModeEscrow})
	if err != nil {
		t.Fatal(err)
	}
	insertLeaseTicket(t, db, script, "healthy-ticket")
	if _, err := ActivateLeasedScriptRunSessionWithDB(db, script.ShortCode, "healthy-ticket", strings.Repeat("ab", 32), "127.0.0.1", 0); err != nil {
		t.Fatal(err)
	}
	var run entity.ScriptRunSession
	if err := db.Where("script_id=?", script.ID).First(&run).Error; err != nil {
		t.Fatal(err)
	}
	if err := BeginScriptEscrowWorkWithDB(db, script.ID, "late-no-charge", run.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := CloseUserScriptWithDB(db, owner, script.ID, run.ID); err != nil {
		t.Fatal(err)
	}
	if err := CompleteScriptEscrowWorkWithDB(db, script.ID, "late-no-charge"); err != nil {
		t.Fatal(err)
	}
	return db, owner, script
}

func TestEscrowCloseWorkerAdvancesPastPersistentErrors(t *testing.T) {
	db, owner, script := blockedEscrowBatch(t, 32)
	if err := FinalizeClosingScriptEscrowsWithDB(db, 32); !errors.Is(err, ErrScriptEscrowMissing) {
		t.Fatalf("expected missing escrows: %v", err)
	}
	assertEscrowClosingBalances(t, db, owner.ID, script.ID, 20, 80_000_000, false)
	if err := FinalizeClosingScriptEscrowsWithDB(db, 32); err != nil {
		t.Fatal(err)
	}
	assertEscrowClosingBalances(t, db, owner.ID, script.ID, 100, 0, true)
	if err := FinalizeClosingScriptEscrowsWithDB(db, 32); !errors.Is(err, ErrScriptEscrowMissing) {
		t.Fatalf("worker failed to wrap: %v", err)
	}
}

func TestEscrowCloseWorkerAdvancesOnlyAttemptedIDsOnTimeout(t *testing.T) {
	db, owner, script := blockedEscrowBatch(t, 1)
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	// Retain the in-memory database if database/sql discards a canceled connection.
	anchor, err := pool.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer anchor.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	const callback = "test:escrow-close-budget"
	if err := db.Callback().Query().Before("gorm:query").Register(callback, func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*entity.UserScript); ok {
			cancel()
			tx.AddError(context.DeadlineExceeded)
		}
	}); err != nil {
		t.Fatal(err)
	}
	var cursor escrowCloseCursor
	err = cursor.finalizeBatch(db.WithContext(ctx), 32)
	if !errors.Is(err, context.DeadlineExceeded) || cursor.after != 1 {
		t.Fatalf("first row did not advance on deadline: %+v %v", cursor, err)
	}
	if err := db.Callback().Query().Remove(callback); err != nil {
		t.Fatal(err)
	}
	if err := cursor.finalizeBatch(db, 32); err != nil {
		t.Fatal(err)
	}
	assertEscrowClosingBalances(t, db, owner.ID, script.ID, 100, 0, true)
}

func TestEscrowBacklogStaysInAutomaticRecoveryUntilLastBatch(t *testing.T) {
	db, owner, script, run, _ := activateEscrowCloseFixture(t)
	if err := db.Model(&owner).UpdateColumn("balance", "828.669353").Error; err != nil {
		t.Fatal(err)
	}
	// Reproduce the documented journal totals with a larger missing-marker
	// backlog. Each pass is limited to 32 requests, not 32 billing lines.
	for i := range 80 {
		recordHistoricalEscrowCharge(t, db, script, run, fmt.Sprintf("historical-%03d", i), "", 20_000)
	}
	recordHistoricalEscrowCharge(t, db, script, run, "historical-080", "", 98_271)
	recordHistoricalEscrowCharge(t, db, script, run, "historical-081", "", 10_000, 1_300, 22)
	recordHistoricalEscrowCharge(t, db, script, run, "historical-082", "", 80_000, 7_200, 30)
	first, err := CloseUserScriptWithDB(db, owner, script.ID, run.ID)
	if err != nil || first.Status != ScriptCloseStatusSettling || first.NeedsReconciliation || first.EscrowSettlementState != entity.EscrowWorkRetry {
		t.Fatalf("unprocessed receipts should keep polling: %+v %v", first, err)
	}
	assertEscrowCloseList(t, db, owner, script.ID, true, false)
	for range 3 {
		if err := FinalizeClosingScriptEscrowsWithDB(db, 32); err != nil {
			t.Fatal(err)
		}
	}
	replay, err := CloseUserScriptWithDB(db, owner, script.ID, run.ID)
	if err != nil || replay.Status != ScriptCloseStatusRefunded || replay.RefundedMicros != 78_203_177 {
		t.Fatalf("bad refund: %+v %v", replay, err)
	}
	assertEscrowClosingBalances(t, db, owner.ID, script.ID, 906.872530, 0, true)
	var receipts int64
	if err := db.Model(&entity.ScriptEscrowEntry{}).Where("script_id=? AND kind='release'", script.ID).Count(&receipts).Error; err != nil || receipts != 1 {
		t.Fatal("duplicate release", receipts, err)
	}
}
