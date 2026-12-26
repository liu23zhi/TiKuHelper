package service

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ─── P1-10: Principal-reclaimed clawback legs must not double-deduct refundable principal ───

func TestGiftConsumedSubtractsPrincipalReclaimedClawbacks(t *testing.T) {
	// Scenario: recharge 100, grant 20 gift, spend 20 gift (balance=100, gift=0, gift_charged=20),
	// then reverse/clawback 20 from principal (balance drops 100 -> 80).
	// Refundable principal MUST be 80 (not 80 - 20 = 60).
	for _, tc := range []struct {
		name       string
		recordType string
		before     float64
		after      float64
		wantGift   int64
		wantRefund int64
	}{
		{
			name:       "admin_grant_reversal principal leg offsets spent gift",
			recordType: AdminGrantReversalBillingRecordType,
			before:     100,
			after:      80,
			wantGift:   0,
			wantRefund: 80_000_000,
		},
		{
			name:       "admin_grant_reversal gift-only leg does not offset spent gift",
			recordType: AdminGrantReversalBillingRecordType,
			before:     100,
			after:      100,
			wantGift:   20_000_000,
			wantRefund: 80_000_000,
		},
		{
			name:       "registration_bonus_clawback principal leg offsets spent gift",
			recordType: RegistrationBonusClawbackBillingRecordType,
			before:     100,
			after:      85,
			wantGift:   5_000_000,
			wantRefund: 80_000_000,
		},
		{
			name:       "principal clawback exceeding gift_charged floors at 0",
			recordType: RegistrationBonusClawbackBillingRecordType,
			before:     100,
			after:      60,
			wantGift:   0,
			wantRefund: 60_000_000,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, owner, _ := newRefundablePrincipalTestDB(t, tc.after, 0)
			seedConsumption(t, db, owner.ID, "gift-spend", 20, 20, 0)
			if err := db.Create(&entity.BillingRecord{
				UserID:        owner.ID,
				Type:          tc.recordType,
				Provider:      "admin",
				Amount:        20,
				BalanceBefore: tc.before,
				BalanceAfter:  tc.after,
				RequestID:     "clawback-" + tc.recordType,
			}).Error; err != nil {
				t.Fatalf("seed clawback bill: %v", err)
			}

			gotGift, err := giftConsumedMicrosWithDB(db, owner.ID)
			if err != nil {
				t.Fatalf("giftConsumedMicrosWithDB: %v", err)
			}
			if gotGift != tc.wantGift {
				t.Fatalf("giftConsumed = %d, want %d", gotGift, tc.wantGift)
			}
			breakdown, err := RefundablePrincipalWithDB(db, owner.ID, 100_000_000)
			if err != nil {
				t.Fatalf("RefundablePrincipalWithDB: %v", err)
			}
			if breakdown.RefundableMicros != tc.wantRefund {
				t.Fatalf("refundable = %d, want %d (breakdown=%+v)", breakdown.RefundableMicros, tc.wantRefund, breakdown)
			}
		})
	}
}

// ─── P1-12: Canonical FOR UPDATE lock order (users BEFORE recharge_orders / ticket_refunds) ───

func installForUpdateOrderSpy(t *testing.T, db *gorm.DB) *[]string {
	t.Helper()
	var lockedTables []string
	cbName := "test_for_update_lock_spy"
	if err := db.Callback().Query().Before("gorm:query").Register(cbName, func(tx *gorm.DB) {
		if tx.Statement == nil {
			return
		}
		if c, ok := tx.Statement.Clauses["FOR"]; ok {
			if locking, ok := c.Expression.(clause.Locking); ok && strings.EqualFold(locking.Strength, "UPDATE") {
				table := tx.Statement.Table
				if table == "" && tx.Statement.Schema != nil {
					table = tx.Statement.Schema.Table
				}
				lockedTables = append(lockedTables, table)
			}
		}
	}); err != nil {
		t.Fatalf("register lock spy callback: %v", err)
	}
	t.Cleanup(func() { _ = db.Callback().Query().Remove(cbName) })
	return &lockedTables
}

func assertUsersLockedFirst(t *testing.T, label string, locked []string, mustContainTable string) {
	t.Helper()
	usersIdx := -1
	otherIdx := -1
	for i, tbl := range locked {
		if tbl == entity.TableNameUser && usersIdx == -1 {
			usersIdx = i
		}
		if tbl == mustContainTable && otherIdx == -1 {
			otherIdx = i
		}
	}
	if usersIdx == -1 || otherIdx == -1 {
		t.Fatalf("%s: expected both %s and %s in FOR UPDATE locks, got %v", label, entity.TableNameUser, mustContainTable, locked)
	}
	if usersIdx > otherIdx {
		t.Fatalf("%s: canonical lock order violated — %s locked at #%d before %s at #%d (locks=%v)",
			label, mustContainTable, otherIdx, entity.TableNameUser, usersIdx, locked)
	}
}

func TestCanonicalLockOrderUsersBeforeRechargeOrdersAndRefunds(t *testing.T) {
	db := newRechargeOrderTestDB(t)
	if err := db.AutoMigrate(
		&entity.Ticket{},
		&entity.TicketMessage{},
		&entity.TicketRefund{},
		&entity.TicketRefundOrderLine{},
		&entity.TicketRefundLedger{},
		&entity.TicketRefundProof{},
		&entity.PaymentEvent{},
		&entity.EffectiveAdjustment{},
		&entity.UserLevel{},
		&entity.UserLevelHistory{},
	); err != nil {
		t.Fatalf("migrate tables: %v", err)
	}

	admin := entity.User{ID: 1, Username: "lock_admin", Role: "admin", Status: "enabled"}
	owner := entity.User{ID: 10, Username: "lock_owner", Role: "user", Status: "enabled", Balance: 100}
	if err := db.Create(&[]entity.User{admin, owner}).Error; err != nil {
		t.Fatal(err)
	}
	paidAt := time.Now().Add(-time.Hour)
	o1 := seedRefundableOrder(t, db, 11, owner.ID, 50)
	o2 := seedRefundableOrder(t, db, 12, owner.ID, 50)
	o3 := seedRefundableOrder(t, db, 13, owner.ID, 50)
	// Seed credit billing record for o3 so UpdateRechargeOrderStatusWithDB can transition paid->refunded.
	if err := db.Create(&entity.BillingRecord{
		UserID: owner.ID, Type: rechargeBillingRecordType, Provider: DefaultPaymentProvider,
		Amount: o3.Amount, RequestID: o3.OrderNo, RelatedOrderID: o3.ID,
	}).Error; err != nil {
		t.Fatal(err)
	}
	pendingOrder := entity.RechargeOrder{
		ID: 14, UserID: owner.ID, OrderNo: "notify-lock-order", PaymentProvider: DefaultPaymentProvider,
		Status: rechargeOrderStatusPending, Amount: 25, CreatedAt: paidAt,
	}
	if err := db.Create(&pendingOrder).Error; err != nil {
		t.Fatal(err)
	}

	// Setup RSA keys for HandleRechargePaymentNotifyWithDB.
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pubDER, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	pubPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER}))
	privPEM := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(priv)}))
	for _, kv := range [][2]string{
		{EPayGatewayURLSettingKey, "https://pay.example.invalid"},
		{EPayPartnerIDSettingKey, "1001"},
		{EPayPlatformPublicKeySettingKey, pubPEM},
	} {
		if err := saveSystemSettingValue(db, kv[0], kv[1], "test"); err != nil {
			t.Fatal(err)
		}
	}

	locks := installForUpdateOrderSpy(t, db)

	// 1. HandleRechargePaymentNotifyWithDB
	*locks = nil
	vals := url.Values{
		"pid":          {"1001"},
		"out_trade_no": {pendingOrder.OrderNo},
		"trade_no":     {"tp-lock-14"},
		"trade_status": {rechargeOrderTradeStatusSuccess},
		"money":        {"25.00"},
		"type":         {"alipay"},
	}
	sig, err := signRechargeValues(vals, privPEM)
	if err != nil {
		t.Fatal(err)
	}
	vals.Set("sign", sig)
	vals.Set("sign_type", rechargeOrderSignType)
	if ok, err := HandleRechargePaymentNotifyWithDB(db, vals); err != nil || !ok {
		t.Fatalf("HandleRechargePaymentNotifyWithDB: ok=%t err=%v", ok, err)
	}
	assertUsersLockedFirst(t, "HandleRechargePaymentNotifyWithDB", *locks, entity.TableNameRechargeOrder)

	// 2. UpdateRechargeOrderStatusWithDB
	*locks = nil
	if _, err := UpdateRechargeOrderStatusWithDB(db, admin, o3.ID, rechargeOrderStatusRefunded); err != nil {
		t.Fatalf("UpdateRechargeOrderStatusWithDB: %v", err)
	}
	assertUsersLockedFirst(t, "UpdateRechargeOrderStatusWithDB", *locks, entity.TableNameRechargeOrder)

	// 3. CreateTicketRefundWithDB
	*locks = nil
	oid1 := o1.ID
	refund1, err := CreateTicketRefundWithDB(db, owner, CreateTicketRefundInput{
		Kind: TicketRefundKindOriginal, OrderID: &oid1, RequestedCents: 1000, Reason: "lock test",
	}, testVerifyTicketRefundChannel)
	if err != nil {
		t.Fatalf("CreateTicketRefundWithDB: %v", err)
	}
	assertUsersLockedFirst(t, "CreateTicketRefundWithDB", *locks, entity.TableNameRechargeOrder)

	// 4. EditTicketRefundWithDB
	*locks = nil
	if _, err := EditTicketRefundWithDB(db, owner, refund1.ID, TicketRefundRevisionInput{
		Kind: TicketRefundKindOriginal, RequestedCents: 1200, Reason: "lock edit",
		Allocations: []TicketRefundOrderAllocation{{OrderID: o1.ID, Cents: 1200}},
	}, testVerifyTicketRefundChannel); err != nil {
		t.Fatalf("EditTicketRefundWithDB: %v", err)
	}
	assertUsersLockedFirst(t, "EditTicketRefundWithDB", *locks, entity.TableNameRechargeOrder)
	assertUsersLockedFirst(t, "EditTicketRefundWithDB (vs ticket_refunds)", *locks, (&entity.TicketRefund{}).TableName())

	// 5. ReviewTicketRefundDecisionWithDB (via changeTicketRefundWithDB)
	*locks = nil
	if _, err := ReviewTicketRefundWithDB(db, admin, refund1.ID, true, 1200, testVerifyTicketRefundChannel); err != nil {
		t.Fatalf("ReviewTicketRefundWithDB: %v", err)
	}
	assertUsersLockedFirst(t, "ReviewTicketRefundWithDB", *locks, entity.TableNameRechargeOrder)
	assertUsersLockedFirst(t, "ReviewTicketRefundWithDB (vs ticket_refunds)", *locks, (&entity.TicketRefund{}).TableName())

	// 6. createGroupedOriginalTicketRefundWithDB
	*locks = nil
	if _, err := createGroupedOriginalTicketRefundWithDB(db, owner, CreateTicketRefundInput{
		Kind: TicketRefundKindOriginal, RequestedCents: 1000, Reason: "grouped lock",
		Allocations: []TicketRefundOrderAllocation{{OrderID: o2.ID, Cents: 1000}},
	}); err != nil {
		t.Fatalf("createGroupedOriginalTicketRefundWithDB: %v", err)
	}
	assertUsersLockedFirst(t, "createGroupedOriginalTicketRefundWithDB", *locks, entity.TableNameRechargeOrder)
}

// ─── P1-13: ClaimIdempotencyWithDB uses FOR UPDATE before and after OnConflict ───

func TestClaimIdempotencyWithDBUsesLockingReads(t *testing.T) {
	db := newAdminGrantTestDB(t)
	locks := installForUpdateOrderSpy(t, db)

	// First claim: pre-lookup runs with FOR UPDATE, then inserts.
	rec, fresh, err := ClaimIdempotencyWithDB(db, "scope:1", "op", "key-lock", []byte(`{"x":1}`))
	if err != nil || !fresh || rec.ID <= 0 {
		t.Fatalf("first claim: rec=%+v fresh=%t err=%v", rec, fresh, err)
	}
	if len(*locks) == 0 || (*locks)[0] != entity.TableNameIdempotencyRecord {
		t.Fatalf("expected FOR UPDATE lookup on %s before insert, got %v", entity.TableNameIdempotencyRecord, *locks)
	}

	// Simulate a concurrent winner inserting right after our pre-insert lookup returns
	// ErrRecordNotFound and before our OnConflict{DoNothing} Create runs, so RowsAffected == 0
	// and the post-conflict lookup MUST run with FOR UPDATE and return the winner's row.
	*locks = nil
	injected := false
	hookName := "test_idempotency_race_inject"
	if err := db.Callback().Query().After("gorm:query").Register(hookName, func(tx *gorm.DB) {
		if injected || tx.Statement == nil || tx.Statement.Table != entity.TableNameIdempotencyRecord {
			return
		}
		if !errors.Is(tx.Error, gorm.ErrRecordNotFound) {
			return
		}
		injected = true
		winner := entity.IdempotencyRecord{
			ScopeHash:   hashIdempotencyValue("scope:race"),
			Operation:   "op",
			KeyHash:     hashIdempotencyValue("key-race"),
			RequestHash: hashIdempotencyValue(`{"x":2}`),
			Status:      IdempotencyStatusProcessing,
			ExpiresAt:   time.Now().Add(time.Hour),
		}
		_ = db.Session(&gorm.Session{NewDB: true}).Create(&winner).Error
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Callback().Query().Remove(hookName) })

	got, fresh2, err := ClaimIdempotencyWithDB(db, "scope:race", "op", "key-race", []byte(`{"x":2}`))
	if err != nil || fresh2 || got.ID <= 0 {
		t.Fatalf("post-conflict lookup must return winner: rec=%+v fresh=%t err=%v", got, fresh2, err)
	}
	idemLocks := 0
	for _, tbl := range *locks {
		if tbl == entity.TableNameIdempotencyRecord {
			idemLocks++
		}
	}
	if idemLocks < 2 {
		t.Fatalf("expected FOR UPDATE on BOTH pre-insert and post-conflict lookups, got %d locks: %v", idemLocks, *locks)
	}
}

// ─── P1-14 / P2-15 / P2-16: Batch grant level filter, Mode B cap, pause/abort lifecycle ───

func TestBatchGrantLevelIDFiltersCurrentUsersLevelIDNotHistory(t *testing.T) {
	db := newAdminGrantTestDB(t)
	if err := db.AutoMigrate(&entity.UserLevel{}, &entity.UserLevelHistory{}); err != nil {
		t.Fatal(err)
	}
	if !db.Migrator().HasColumn(entity.TableNameUser, "level_id") {
		if err := db.Exec("ALTER TABLE users ADD COLUMN level_id integer NOT NULL DEFAULT 0").Error; err != nil {
			t.Fatal(err)
		}
	}
	seedBatchGrantUsers(t, db, []struct {
		ID      int32
		Name    string
		Status  string
		Balance float64
		Gift    float64
	}{
		{10, "demoted-user", "enabled", 0, 0},
		{11, "current-level2", "enabled", 0, 0},
	})
	// User 10 USED to be level 2 in history, but is currently level 1.
	// User 11 is currently level 2 (even without history).
	if err := db.Table(entity.TableNameUser).Where("id = ?", 10).Update("level_id", 1).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Table(entity.TableNameUser).Where("id = ?", 11).Update("level_id", 2).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&entity.UserLevelHistory{
		UserID: 10, FromLevelID: 0, ToLevelID: 2, Trigger: "recharge", EventKey: "hist-old-2",
	}).Error; err != nil {
		t.Fatal(err)
	}

	preview, err := BatchGrantPreview(db, BatchGrantSelector{All: true, LevelID: 2})
	if err != nil {
		t.Fatalf("BatchGrantPreview: %v", err)
	}
	if preview.Total != 1 || len(preview.Eligible) != 1 || preview.Eligible[0].UserID != 11 {
		t.Fatalf("LevelID=2 must match only current users.level_id=2 (user 11), got %+v", preview.Eligible)
	}
}

func TestBatchGrantModeBEnforcesMaxUsersCapInPreviewAndExecute(t *testing.T) {
	withFastBatchGrant(t)
	db := newAdminGrantTestDB(t)
	admin := seedAdminGrantAdmin(t, db)
	// Seed batchGrantMaxUsers+1 users so Mode B (All=true) exceeds the 1000-user cap.
	batch := make([]entity.User, 0, batchGrantMaxUsers+1)
	for i := 0; i <= batchGrantMaxUsers; i++ {
		batch = append(batch, entity.User{
			ID: int32(2000 + i), Username: fmt.Sprintf("cap_%d", i),
			Password: "x", Role: "user", Status: "enabled", RegisterSource: "admin",
		})
	}
	if err := db.CreateInBatches(&batch, 200).Error; err != nil {
		t.Fatal(err)
	}

	if _, err := BatchGrantPreview(db, BatchGrantSelector{All: true}); !errors.Is(err, ErrBatchGrantInvalid) {
		t.Fatalf("Mode B preview over cap must fail with ErrBatchGrantInvalid, got %v", err)
	}
	if _, err := BatchGrantExecute(db, BatchGrantExecuteRequest{
		Operator: admin, BatchID: "mode-b-over-cap", Amount: 1,
		Selector: BatchGrantSelector{All: true}, Confirmed: true,
	}); !errors.Is(err, ErrBatchGrantInvalid) {
		t.Fatalf("Mode B execute over cap must fail with ErrBatchGrantInvalid, got %v", err)
	}
}

func TestBatchGrantPauseRetryAndAbortSemantics(t *testing.T) {
	withFastBatchGrant(t)
	resetBatchGrantStatesForTest()
	db := newAdminGrantTestDB(t)
	admin := seedAdminGrantAdmin(t, db)
	seedBatchGrantUsers(t, db, []struct {
		ID      int32
		Name    string
		Status  string
		Balance float64
		Gift    float64
	}{
		{301, "p-u1", "enabled", 0, 0},
		{302, "p-u2", "enabled", 0, 0},
	})

	// 1. Seed a paused batch state (simulating mid-run pause before user 302 was processed).
	updateBatchGrantProgress("retry-paused", func(p *BatchGrantProgress) {
		p.Status = batchGrantStatusRunning
	})
	if err := BatchGrantPause("retry-paused"); err != nil {
		t.Fatalf("BatchGrantPause: %v", err)
	}
	// Direct runBatchGrant while paused must stop early AND preserve paused status.
	early := runBatchGrant(db, "retry-paused", []int32{301, 302}, 2, BatchGrantExecuteRequest{Operator: admin, Amount: 2})
	if early.Status != batchGrantStatusPaused || early.Processed != 0 {
		t.Fatalf("early-stopped runBatchGrant must preserve paused status, got %+v", early)
	}
	// Explicit BatchGrantExecute retry must clear paused=false and finish all targets.
	resumed, err := BatchGrantExecute(db, BatchGrantExecuteRequest{
		Operator: admin, BatchID: "retry-paused", Amount: 2,
		Selector: BatchGrantSelector{UserIDs: []int32{301, 302}}, Confirmed: true,
	})
	if err != nil {
		t.Fatalf("explicit retry on paused batch must succeed: %v", err)
	}
	if resumed.Status != batchGrantStatusCompleted || resumed.Succeeded != 2 {
		t.Fatalf("expected completed with 2 succeeded after retry, got %+v", resumed)
	}

	// 2. Aborted batch must reject BatchGrantExecute and preserve aborted status.
	updateBatchGrantProgress("aborted-batch", func(p *BatchGrantProgress) {
		p.Status = batchGrantStatusRunning
	})
	if err := BatchGrantAbort("aborted-batch"); err != nil {
		t.Fatalf("BatchGrantAbort: %v", err)
	}
	earlyAborted := runBatchGrant(db, "aborted-batch", []int32{301}, 2, BatchGrantExecuteRequest{Operator: admin, Amount: 2})
	if earlyAborted.Status != batchGrantStatusAborted {
		t.Fatalf("early-stopped aborted batch must preserve aborted status, got %+v", earlyAborted)
	}
	if _, err := BatchGrantExecute(db, BatchGrantExecuteRequest{
		Operator: admin, BatchID: "aborted-batch", Amount: 2,
		Selector: BatchGrantSelector{UserIDs: []int32{301}}, Confirmed: true,
	}); !errors.Is(err, ErrBatchGrantInvalid) {
		t.Fatalf("BatchGrantExecute on aborted batch must be rejected, got %v", err)
	}
	prog, err := BatchGrantProgressWithDB(db, "aborted-batch")
	if err != nil || prog.Status != batchGrantStatusAborted {
		t.Fatalf("aborted batch status must remain aborted, got %+v err=%v", prog, err)
	}
}

// ─── P2-13: ResetAIModelPricesWithDB atomic transaction & post-commit cache refresh ───

func TestResetAIModelPricesWithDBRollsBackAtomicallyOnFailure(t *testing.T) {
	db := newAdminGrantTestDB(t)
	if err := db.AutoMigrate(&entity.AIModelPrice{}, &entity.SystemSetting{}); err != nil {
		t.Fatal(err)
	}
	if err := EnsureDefaultAIModelPricesWithDB(db); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateAIModelPriceWithDB(db, CreateAIModelPriceInput{
		ModelName: "custom-keep-on-rollback", InputPrice: 7, OutputPrice: 14, Multiplier: 1,
	}); err != nil {
		t.Fatal(err)
	}
	var beforeCount int64
	if err := db.Model(&entity.AIModelPrice{}).Count(&beforeCount).Error; err != nil {
		t.Fatal(err)
	}

	// Force re-seed insert to fail mid-reset; transaction must roll back the DELETE.
	if err := db.Exec(`CREATE TRIGGER reject_ai_price_insert BEFORE INSERT ON ai_model_prices
		BEGIN SELECT RAISE(ABORT, 'synthetic reset failure'); END`).Error; err != nil {
		t.Fatal(err)
	}
	if err := ResetAIModelPricesWithDB(db); err == nil {
		t.Fatal("expected ResetAIModelPricesWithDB to fail when re-seed trigger aborts")
	}

	var afterFailCount int64
	if err := db.Model(&entity.AIModelPrice{}).Count(&afterFailCount).Error; err != nil {
		t.Fatal(err)
	}
	if afterFailCount != beforeCount {
		t.Fatalf("failed reset must roll back delete: before=%d after=%d", beforeCount, afterFailCount)
	}
	var custom entity.AIModelPrice
	if err := db.Where("model_name = ?", "custom-keep-on-rollback").First(&custom).Error; err != nil {
		t.Fatalf("custom model price must survive rolled-back reset: %v", err)
	}

	// Remove failure trigger; reset must succeed and restore clean defaults.
	if err := db.Exec(`DROP TRIGGER reject_ai_price_insert`).Error; err != nil {
		t.Fatal(err)
	}
	if err := ResetAIModelPricesWithDB(db); err != nil {
		t.Fatalf("ResetAIModelPricesWithDB after dropping trigger: %v", err)
	}
	if err := db.Where("model_name = ?", "custom-keep-on-rollback").First(&custom).Error; !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("custom model price must be cleared after successful reset, got err=%v", err)
	}
	items, err := ListAIModelPricesWithDB(db)
	if err != nil || len(items) == 0 {
		t.Fatalf("default model prices must be re-seeded, got len=%d err=%v", len(items), err)
	}
}

// ─── P2-14 / P2-17 / P3-5: User level validation, atomic delete, and cycle event_key ───

func TestValidateUserLevelInputRejectsInvalidThresholds(t *testing.T) {
	badValues := []struct {
		name  string
		value float64
	}{
		{"NaN", math.NaN()},
		{"+Inf", math.Inf(1)},
		{"-Inf", math.Inf(-1)},
		{"negative", -0.01},
		{"7 decimals small", 0.0000001},
		{"7 decimals", 12.1234567},
		{"2^33 SQLite float64 ULP >= 1e-6", 8_589_934_592},
		{"1e10 exceeds SQLite micro spacing", 1e10},
		{"1e12 exceeds DECIMAL(18,6)", 1e12},
	}
	for _, tc := range badValues {
		t.Run("recharge_"+tc.name, func(t *testing.T) {
			in := UserLevelInput{Name: "VIP", Rank: 1, MinRechargeTotal: tc.value}
			if err := validateUserLevelInput(&in); !errors.Is(err, ErrUserLevelThresholdInvalid) {
				t.Fatalf("value %v must be rejected with ErrUserLevelThresholdInvalid, got %v", tc.value, err)
			}
		})
		t.Run("consumption_"+tc.name, func(t *testing.T) {
			in := UserLevelInput{Name: "VIP", Rank: 1, MinConsumptionTotal: tc.value}
			if err := validateUserLevelInput(&in); !errors.Is(err, ErrUserLevelThresholdInvalid) {
				t.Fatalf("value %v must be rejected with ErrUserLevelThresholdInvalid, got %v", tc.value, err)
			}
		})
	}

	// Valid thresholds must pass validation AND round-trip through SQLite without ErrLedgerPrecision.
	db := newUserLevelTestDB(t)
	validValues := []float64{0, 100, 12.345678, 1_000_000.123456, 8_000_000_000}
	for i, val := range validValues {
		if _, err := CreateUserLevelWithDB(db, UserLevelInput{
			Name:                fmt.Sprintf("Valid-%d", i),
			Rank:                int32(i + 1),
			MinRechargeTotal:    val,
			MinConsumptionTotal: val,
		}); err != nil {
			t.Fatalf("valid threshold %v rejected: %v", val, err)
		}
	}
	levels, err := ListUserLevelsWithDB(db)
	if err != nil || len(levels) != len(validValues) {
		t.Fatalf("saved valid levels must read back without ErrLedgerPrecision: len=%d err=%v", len(levels), err)
	}
}

func TestDeleteUserLevelWithDBRollsBackAtomicallyOnFailure(t *testing.T) {
	db := newUserLevelTestDB(t)
	seedLevelUser(t, db, 401)
	lvl := mustCreateLevel(t, db, entity.UserLevel{Name: "金卡", Rank: 1, Enabled: true})
	if err := db.Table(entity.TableNameUser).Where("id = ?", 401).Update("level_id", lvl.ID).Error; err != nil {
		t.Fatal(err)
	}

	// Reject history insert to verify the level delete + user reset both roll back.
	if err := db.Exec(`CREATE TRIGGER reject_level_history BEFORE INSERT ON user_level_histories
		BEGIN SELECT RAISE(ABORT, 'synthetic history write failure'); END`).Error; err != nil {
		t.Fatal(err)
	}
	if err := DeleteUserLevelWithDB(db, lvl.ID); err == nil {
		t.Fatal("DeleteUserLevelWithDB must fail when history write fails")
	}

	var count int64
	if err := db.Model(&entity.UserLevel{}).Where("id = ?", lvl.ID).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("rolled-back delete must keep user_levels row, got count=%d err=%v", count, err)
	}
	if cur, err := CurrentUserLevelIDWithDB(db, 401); err != nil || cur != lvl.ID {
		t.Fatalf("rolled-back delete must keep users.level_id=%d, got %d err=%v", lvl.ID, cur, err)
	}

	if err := db.Exec(`DROP TRIGGER reject_level_history`).Error; err != nil {
		t.Fatal(err)
	}
	if err := DeleteUserLevelWithDB(db, lvl.ID); err != nil {
		t.Fatalf("DeleteUserLevelWithDB after dropping trigger: %v", err)
	}
	if cur, err := CurrentUserLevelIDWithDB(db, 401); err != nil || cur != 0 {
		t.Fatalf("expected user level reset to 0, got %d err=%v", cur, err)
	}
	histories, err := ListUserLevelHistoriesWithDB(db, 401, 10)
	if err != nil || len(histories) != 1 || histories[0].FromLevelID != lvl.ID || histories[0].ToLevelID != 0 {
		t.Fatalf("expected 1 delete fallback history, got %+v err=%v", histories, err)
	}
}

func TestEvaluateUserLevelRecordsRepeatedUpgradeDowngradeCycles(t *testing.T) {
	db := newUserLevelTestDB(t)
	if err := db.AutoMigrate(&entity.TicketRefundLedger{}); err != nil {
		t.Fatal(err)
	}
	seedLevelUser(t, db, 501)
	basic := mustCreateLevel(t, db, entity.UserLevel{Name: "基础", Rank: 1, Enabled: true})
	senior := mustCreateLevel(t, db, entity.UserLevel{Name: "资深", Rank: 2, Enabled: true, MinRechargeTotal: 500})

	// 1. First upgrade: 0 -> senior (recharge 600).
	o1 := entity.RechargeOrder{UserID: 501, OrderNo: "cyc-1", PaymentProvider: "fixture", Amount: 600, Status: rechargeOrderStatusPaid}
	seedLevelPaidOrder(t, db, o1)
	if err := db.Where("order_no = ?", o1.OrderNo).Take(&o1).Error; err != nil {
		t.Fatal(err)
	}
	r1, err := EvaluateUserLevelWithDB(db, 501, entity.UserLevelTriggerRecharge)
	if err != nil || !r1.Changed || r1.ToLevelID != senior.ID {
		t.Fatalf("step 1 upgrade failed: %+v err=%v", r1, err)
	}

	// 2. Downgrade: senior -> basic (refund 500 -> net 100).
	oid1 := o1.ID
	ref1 := entity.TicketRefund{
		UserID: 501, Kind: TicketRefundKindOriginal, Status: TicketRefundStatusSucceeded,
		OrderID: &oid1, OrderNo: o1.OrderNo, OrderPaidCents: 60000, RequestedCents: 50000, ApprovedCents: 50000,
		RefundNo: "tr-cyc-1",
	}
	if err := db.Create(&ref1).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&entity.TicketRefundLedger{
		RefundID: ref1.ID, UserID: 501, Kind: ticketRefundLedgerConsume, AmountMicros: 500_000_000,
		WalletBeforeMicros: 600_000_000, WalletAfterMicros: 100_000_000, OperatorID: 1,
	}).Error; err != nil {
		t.Fatal(err)
	}
	r2, err := EvaluateUserLevelWithDB(db, 501, entity.UserLevelTriggerRefund)
	if err != nil || !r2.Changed || r2.FromLevelID != senior.ID || r2.ToLevelID != basic.ID {
		t.Fatalf("step 2 downgrade failed: %+v err=%v", r2, err)
	}

	// 3. Second upgrade: basic -> senior (recharge another 500 -> net 600).
	o2 := entity.RechargeOrder{UserID: 501, OrderNo: "cyc-2", PaymentProvider: "fixture", Amount: 500, Status: rechargeOrderStatusPaid}
	seedLevelPaidOrder(t, db, o2)
	if err := db.Where("order_no = ?", o2.OrderNo).Take(&o2).Error; err != nil {
		t.Fatal(err)
	}
	r3, err := EvaluateUserLevelWithDB(db, 501, entity.UserLevelTriggerRecharge)
	if err != nil || !r3.Changed || r3.FromLevelID != basic.ID || r3.ToLevelID != senior.ID {
		t.Fatalf("step 3 repeat upgrade must record history and return Changed=true: %+v err=%v", r3, err)
	}

	// 4. Second downgrade: senior -> basic (refund o2 -> net 100).
	oid2 := o2.ID
	ref2 := entity.TicketRefund{
		UserID: 501, Kind: TicketRefundKindOriginal, Status: TicketRefundStatusSucceeded,
		OrderID: &oid2, OrderNo: o2.OrderNo, OrderPaidCents: 50000, RequestedCents: 50000, ApprovedCents: 50000,
		RefundNo: "tr-cyc-2",
	}
	if err := db.Create(&ref2).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&entity.TicketRefundLedger{
		RefundID: ref2.ID, UserID: 501, Kind: ticketRefundLedgerConsume, AmountMicros: 500_000_000,
		WalletBeforeMicros: 600_000_000, WalletAfterMicros: 100_000_000, OperatorID: 1,
	}).Error; err != nil {
		t.Fatal(err)
	}
	r4, err := EvaluateUserLevelWithDB(db, 501, entity.UserLevelTriggerRefund)
	if err != nil || !r4.Changed || r4.FromLevelID != senior.ID || r4.ToLevelID != basic.ID {
		t.Fatalf("step 4 repeat downgrade must record history and return Changed=true: %+v err=%v", r4, err)
	}

	// 5. Repeat evaluation without state change remains a no-op.
	r5, err := EvaluateUserLevelWithDB(db, 501, entity.UserLevelTriggerRefund)
	if err != nil || r5.Changed {
		t.Fatalf("unchanged evaluation must return Changed=false, got %+v err=%v", r5, err)
	}

	histories, err := ListUserLevelHistoriesWithDB(db, 501, 20)
	if err != nil || len(histories) != 4 {
		t.Fatalf("expected 4 distinct history rows across 2 full cycles, got %d (%+v) err=%v", len(histories), histories, err)
	}
}

// ─── P1-15: Service callers emit STRPOS (never INSTR) under PostgreSQL dialector ───

type stubPostgresServiceDialector struct{ gorm.Dialector }

func (stubPostgresServiceDialector) Name() string { return "postgres" }

func newPostgresNamedDryRunDB(t *testing.T) *gorm.DB {
	t.Helper()
	base := newAdminGrantTestDB(t)
	cfg := *base.Config
	cfg.Dialector = stubPostgresServiceDialector{Dialector: base.Config.Dialector}
	cfg.DryRun = true
	dry := base.Session(&gorm.Session{NewDB: true, DryRun: true})
	dry.Config = &cfg
	return dry
}

func TestServiceSearchCallersUseStrposOnPostgres(t *testing.T) {
	pg := newPostgresNamedDryRunDB(t)

	// 1. ticketKeywordCondition
	if cond, _ := ticketKeywordCondition(pg, "alice", true); !strings.Contains(cond, "STRPOS(") || strings.Contains(cond, "INSTR(") {
		t.Fatalf("ticketKeywordCondition must emit STRPOS on postgres, got %q", cond)
	}

	// 2. applyRechargeOrderFilters
	rcgSQL := applyRechargeOrderFilters(rechargeOrderRows(pg), RechargeOrderListQuery{Keyword: "alice"}, "recharge_orders.status").
		Find(&[]entity.RechargeOrder{}).Statement.SQL.String()
	if !strings.Contains(rcgSQL, "STRPOS(") || strings.Contains(rcgSQL, "INSTR(") {
		t.Fatalf("applyRechargeOrderFilters must emit STRPOS on postgres, got %q", rcgSQL)
	}

	// 3. applySensitiveWordCacheFilters
	swQ, err := applySensitiveWordCacheFilters(pg.Model(&entity.SensitiveWordCache{}), SensitiveWordCacheListQuery{Keyword: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	swSQL := swQ.Find(&[]entity.SensitiveWordCache{}).Statement.SQL.String()
	if !strings.Contains(swSQL, "STRPOS(") || strings.Contains(swSQL, "INSTR(") {
		t.Fatalf("applySensitiveWordCacheFilters must emit STRPOS on postgres, got %q", swSQL)
	}

	// 4. applyLocationCacheFilters
	locQ, err := applyLocationCacheFilters(pg.Model(&entity.LocationCache{}), "", "alice", "", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	locSQL := locQ.Find(&[]entity.LocationCache{}).Statement.SQL.String()
	if !strings.Contains(locSQL, "STRPOS(") || strings.Contains(locSQL, "INSTR(") {
		t.Fatalf("applyLocationCacheFilters must emit STRPOS on postgres, got %q", locSQL)
	}

	// 5. applyAIOCRCacheFilters
	ocrQ, err := applyAIOCRCacheFilters(pg.Model(&entity.AIOCRCache{}), AIOCRCacheListQuery{Keyword: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	ocrSQL := ocrQ.Find(&[]entity.AIOCRCache{}).Statement.SQL.String()
	if !strings.Contains(ocrSQL, "STRPOS(") || strings.Contains(ocrSQL, "INSTR(") {
		t.Fatalf("applyAIOCRCacheFilters must emit STRPOS on postgres, got %q", ocrSQL)
	}
}
