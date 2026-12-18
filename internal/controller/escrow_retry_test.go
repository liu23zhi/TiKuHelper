package controller

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

func admittedEscrowRequest(t *testing.T) (*gorm.DB, entity.User, entity.ScriptRunSession, searchBillingContext) {
	t.Helper()
	db, user, token, run := newScriptRuntimeBillingFixture(t, entity.ScriptBillingModeEscrow, 80)
	if err := db.AutoMigrate(&entity.ScriptEscrowWork{}, &entity.ScriptAddressReservation{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&entity.UserScript{}).Where("id = ?", run.ScriptID).Update("escrow_work_tracked", true).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		_, err := service.FreezeScriptEscrowOnCreateInTx(tx, run.ScriptID, user.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	ctx, err := loadAIFallbackBillingContextWithDB(db, user.ID, token.ID, run)
	if err != nil {
		t.Fatal(err)
	}
	ctx.escrowWorkTracked, ctx.RequestID = true, "synthetic-durable-batch"
	ctx.DeepThinking = true
	ctx.ClientIP = "127.0.0.1"
	ctx.ScriptBilling.multiplierMicros = 1_500_000
	if err := service.BeginScriptEscrowWorkWithDB(db, run.ScriptID, ctx.RequestID, run.ID); err != nil {
		t.Fatal(err)
	}
	return db, user, run, ctx
}

func escrowRows(t *testing.T, db *gorm.DB, table string, condition string) int64 {
	t.Helper()
	var count int64
	if err := db.Table(table).Where(condition).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	return count
}

func reopenEscrowTestDatabase(t *testing.T, db *gorm.DB) *gorm.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "restart.db")
	if err := db.Exec("VACUUM INTO ?", path).Error; err != nil {
		t.Fatal(err)
	}
	restarted, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := restarted.DB()
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = pool.Close() })
	return restarted
}

func TestEscrowRetryRecoversAfterRollbackAndRestart(t *testing.T) {
	db, user, run, ctx := admittedEscrowRequest(t)
	ctx.escrowWorkUncertain = true
	charges := []searchBillingCharge{
		{Provider: "ai", ModelName: "fixture", InputTokens: 100, CachedInputTokens: 15, OutputTokens: 2, TotalTokens: 102, Amount: .20, Snapshot: "provider=ai question=sample"},
		{Provider: "tiku_search", Amount: .30, Snapshot: "provider=tiku_search question=sample"},
	}
	// Fail the final marker after the bills, journal and quota have all been
	// written. The whole debit must roll back, but its input must survive.
	failed := false
	if err := db.Callback().Update().Before("gorm:update").Register("test:escrow-final-marker", func(tx *gorm.DB) {
		fields, ok := tx.Statement.Dest.(map[string]any)
		if ok && tx.Statement.Table == "script_escrow_work" && fields["done_at"] != nil && !failed {
			failed = true
			tx.AddError(context.DeadlineExceeded)
		}
	}); err != nil {
		t.Fatal(err)
	}
	memory := newSearchBillingRetryQueue()
	queued, err := persistSearchBillingRecordsWithRetry(db, ctx, charges, memory)
	if !failed || !queued || !errors.Is(err, context.DeadlineExceeded) || memory.pendingCount() != 1 {
		t.Fatalf("not queued: %v", err)
	}
	work := loadEscrowWork(t, db, run.ScriptID, ctx.RequestID)
	if work.State != entity.EscrowWorkRetry || work.NextAttemptAt == nil || work.RetryCount != 1 || work.DoneAt != nil || work.RetryPayload == "" {
		t.Fatal("batch was not durably scheduled")
	}
	raw, _ := json.Marshal(work)
	if strings.Contains(string(raw), "provider=ai") || strings.Contains(string(raw), "RetryPayload") {
		t.Fatal("retry details exposed in JSON")
	}
	if escrowRows(t, db, "billing_records", "1=1") != 0 || escrowRows(t, db, "script_escrow_entries", "kind='settle'") != 0 {
		t.Fatal("partial debit survived rollback")
	}
	result, err := service.CloseUserScriptWithDB(db, user, run.ScriptID, run.ID)
	if err != nil || result.Status != service.ScriptCloseStatusSettling || result.NeedsReconciliation || result.EscrowSettlementState != entity.EscrowWorkRetry {
		t.Fatalf("premature release or wrong status: %+v %v", result, err)
	}

	// Only SQL crosses this boundary: no retry object, task, DAO or prices.
	fresh := reopenEscrowTestDatabase(t, db)
	if err := fresh.Model(&entity.ScriptEscrowWork{}).Where("script_id=?", run.ScriptID).UpdateColumn("next_attempt_at", time.Now().Add(-time.Second)).Error; err != nil {
		t.Fatal(err)
	}
	stale := newSearchBillingRetryQueue()
	for range 2 {
		if err := stale.recoverEscrowBatches(t.Context(), fresh, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if stale.pendingCount() != 1 {
		t.Fatal("duplicate jobs scheduled")
	}
	// Use the production DAO lookup: a recovered billing job must not
	// accidentally inherit the Log model when it locks the script Key.
	withEscrowTestPersistenceDB(t, fresh)
	previous := searchBillingRetries
	searchBillingRetries = newSearchBillingRetryQueue()
	t.Cleanup(func() { searchBillingRetries = previous })
	life, cancel := context.WithCancel(t.Context())
	worker := make(chan error, 1)
	go func() { worker <- RunSearchBillingRetryWorker(life) }()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && escrowRows(t, fresh, "script_escrow_work", "done_at IS NULL") > 0 {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-worker; err != nil {
		t.Fatal(err)
	}
	work = loadEscrowWork(t, fresh, run.ScriptID, ctx.RequestID)
	if work.State != entity.EscrowWorkDone || work.DoneAt == nil || work.NextAttemptAt != nil || work.RetryPayload != "" {
		t.Fatal("successful retry not acknowledged")
	}
	for range 2 {
		if err := service.FinalizeClosingScriptEscrowsWithDB(fresh, 32); err != nil {
			t.Fatal(err)
		}
	}
	if !stale.processDue(t.Context(), time.Now().Add(time.Minute)) {
		t.Fatal("second worker didn't replay")
	}
	if err := persistSearchBillingRecordsWithDB(fresh, ctx, charges); err != nil {
		t.Fatal("exact replay rejected", err)
	}
	var entries []entity.BillingRecord
	if err := fresh.Order("id").Find(&entries).Error; err != nil || len(entries) != 2 || entries[0].Amount != .30 || entries[1].Amount != .45 || entries[0].CachedInputTokens != 15 || entries[0].ClientIP != ctx.ClientIP {
		t.Fatal("restored billing differs", err)
	}
	var wallet entity.User
	var token entity.AccessToken
	var escrow entity.ScriptEscrow
	if fresh.First(&wallet, user.ID).Error != nil || fresh.First(&token, ctx.AccessTokenID).Error != nil || fresh.First(&escrow, run.ScriptID).Error != nil ||
		wallet.Balance != 79.25 || token.TotalAmountUsed != .75 || escrow.AvailableMicros != 0 || escrowRows(t, fresh, "script_escrow_entries", "kind='settle'") != 1 || escrowRows(t, fresh, "script_escrow_entries", "kind='release'") != 1 {
		t.Fatal("restart, stale worker or repeated close changed the financial result")
	}
}

func TestEscrowRecoveryRejectsCorruptAndMismatchedBatches(t *testing.T) {
	for _, kind := range []string{"damaged", "missing due date", "wrong session", "other owner", "other script", "missing receipt", "quota"} {
		t.Run(kind, func(t *testing.T) {
			db, user, run, ctx := admittedEscrowRequest(t)
			charges := []searchBillingCharge{{Provider: "ai", Amount: .25, Snapshot: "question=known"}}
			if err := stageEscrowBatch(db, ctx, charges); err != nil {
				t.Fatal(err)
			}
			query := func() *gorm.DB { return escrowWorkQuery(db, ctx) }
			desired := entity.EscrowWorkConflict
			switch kind {
			case "damaged":
				work := loadEscrowWork(t, db, run.ScriptID, ctx.RequestID)
				if err := query().UpdateColumn("retry_payload", strings.Replace(work.RetryPayload, "known", "other", 1)).Error; err != nil {
					t.Fatal(err)
				}
			case "missing due date":
				if err := query().UpdateColumn("next_attempt_at", nil).Error; err != nil {
					t.Fatal(err)
				}
			case "wrong session":
				if err := query().UpdateColumn("session_id", run.ID+1).Error; err != nil {
					t.Fatal(err)
				}
			case "other owner":
				if err := db.Model(&entity.ScriptRunSession{}).Where("id=?", run.ID).UpdateColumn("user_id", user.ID+1).Error; err != nil {
					t.Fatal(err)
				}
			case "other script":
				if err := db.Model(&entity.ScriptRunSession{}).Where("id=?", run.ID).UpdateColumn("script_id", run.ScriptID+1).Error; err != nil {
					t.Fatal(err)
				}
			case "missing receipt":
				if err := persistSearchBillingRecordsWithDB(db, ctx, charges); err != nil {
					t.Fatal(err)
				}
				if err := db.Where("kind='settle'").Delete(&entity.ScriptEscrowEntry{}).Error; err != nil {
					t.Fatal(err)
				}
				if err := persistSearchBillingRecordsWithDB(db, ctx, charges); !errors.Is(err, errSearchBillingRetryConflict) {
					t.Fatal("unverified bill accepted", err)
				}
				return
			case "quota":
				if err := db.Model(&entity.AccessToken{}).Where("id=?", ctx.AccessTokenID).UpdateColumn("total_quota_limit", .01).Error; err != nil {
					t.Fatal(err)
				}
				desired = entity.EscrowWorkRejected
			}
			q := newSearchBillingRetryQueue()
			for range 2 {
				due := time.Now().Add(time.Hour)
				if err := q.recoverEscrowBatches(t.Context(), db, due); err != nil {
					t.Fatal(err)
				}
				q.processDue(t.Context(), due)
			}
			work := loadEscrowWork(t, db, run.ScriptID, ctx.RequestID)
			if work.State != desired || work.NextAttemptAt != nil || work.DoneAt != nil || q.pendingCount() != 0 || escrowRows(t, db, "billing_records", "1=1") != 0 || escrowRows(t, db, "script_escrow_entries", "kind='settle'") != 0 {
				t.Fatalf("incorrect disposition %s", work.State)
			}
		})
	}
}

func TestEscrowZeroLineDoesNotResolveUnrelatedUnknownCost(t *testing.T) {
	for _, unresolved := range []bool{false, true} {
		t.Run(map[bool]string{true: "unknown", false: "known"}[unresolved], func(t *testing.T) {
			db, user, run, ctx := admittedEscrowRequest(t)
			ctx.escrowWorkUncertain = unresolved
			q := newSearchBillingRetryQueue()
			if _, err := persistSearchBillingRecordsWithRetry(db, ctx, []searchBillingCharge{{Provider: "local", Amount: 0}}, q); err != nil {
				t.Fatal(err)
			}
			result, err := service.CloseUserScriptWithDB(db, user, run.ScriptID, run.ID)
			if err != nil {
				t.Fatal(err)
			}
			if unresolved {
				if !result.NeedsReconciliation || result.EscrowSettlementState != entity.EscrowWorkUnknown || result.Status != service.ScriptCloseStatusSettling {
					t.Fatalf("unknown cost was released: %+v", result)
				}
			} else if result.Status != service.ScriptCloseStatusRefunded || result.RefundedMicros != 80_000_000 {
				t.Fatalf("confirmed free hit wasn't settled: %+v", result)
			}
		})
	}
}
