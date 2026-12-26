package service

import (
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/pkg/util"
)

func TestAdminGrantReversalDoesNotSpendNewGiftOnPrincipalOnlyReplay(t *testing.T) {
	db := newAdminGrantTestDB(t)
	admin := seedAdminGrantAdmin(t, db)
	user := seedAdminGrantUser(t, db, 2, "debt-owner", -2, 0)
	grant := func(anchor string, amount float64) {
		t.Helper()
		if _, err := AdminGrant(db, AdminGrantRequest{Operator: admin, UserID: user.ID, Amount: amount, Anchor: anchor}); err != nil {
			t.Fatal(err)
		}
	}
	grant("first", 2)
	request := AdminGrantReverseRequest{Operator: admin, UserID: user.ID, Amount: 2, Anchor: "first"}
	first, err := AdminGrantReverse(db, request)
	if err != nil || first.FromBalance != 2 || first.GiftRecordID != 0 || first.BalanceAfter != -2 {
		t.Fatalf("principal-only reversal: %+v, %v", first, err)
	}
	grant("second", 5)
	var logsBefore, logsAfter int64
	if err := db.Model(&entity.Log{}).Count(&logsBefore).Error; err != nil {
		t.Fatal(err)
	}
	replay, err := AdminGrantReverse(db, request)
	if err != nil || !replay.Skipped || replay.PrincipalRecordID != first.PrincipalRecordID ||
		replay.FromGift != 0 || replay.GiftRecordID != 0 || replay.FromBalance != 2 || replay.Shortfall != 2 ||
		replay.GiftBefore != 3 || replay.GiftAfter != 3 || replay.BalanceAfter != 0 {
		t.Fatalf("principal-only replay: %+v, %v", replay, err)
	}
	stored := reloadAdminGrantUser(t, db, user.ID)
	if stored.Balance != 0 || stored.GiftBalance != 3 || len(adminGrantBills(t, db, user.ID, AdminGrantReversalBillingRecordType)) != 1 {
		t.Fatalf("replay spent later credit: balance=%v, gift=%v", stored.Balance, stored.GiftBalance)
	}
	if err := db.Model(&entity.Log{}).Count(&logsAfter).Error; err != nil || logsBefore != logsAfter {
		t.Fatalf("audit was duplicated: before=%d after=%d err=%v", logsBefore, logsAfter, err)
	}
	request.Amount = 3
	if _, err := AdminGrantReverse(db, request); !errors.Is(err, ErrIdempotencyConflict) {
		t.Fatalf("changed amount should conflict: %v", err)
	}
}

func TestAdminGrantReversalLegacyReceipts(t *testing.T) {
	anchor := "batch-" + strings.Repeat("d", 42)
	for _, tc := range []struct {
		name, bucket, snapshot     string
		amount                     float64
		truncate, conflict, resume bool
	}{
		{name: "old gift only", bucket: "gift", amount: 2},
		{name: "old principal only", bucket: "principal", amount: 2},
		{name: "truncated with evidence", bucket: "principal", amount: 2, truncate: true, snapshot: "expected=2.000000 anchor=" + anchor},
		{name: "truncated without evidence", bucket: "principal", amount: 2, truncate: true, conflict: true},
		{name: "ambiguous anchor", bucket: "principal", amount: 2, truncate: true, snapshot: "anchor=" + anchor + " anchor=other", conflict: true},
		{name: "unrelated snapshot", bucket: "gift", amount: 2, snapshot: "anchor=other", conflict: true},
		{name: "amount mismatch", bucket: "gift", amount: 2, snapshot: "expected=3", conflict: true},
		{name: "partial gift without evidence", bucket: "gift", amount: 1, conflict: true},
		{name: "inconsistent shortfall", bucket: "gift", amount: 1, snapshot: "expected=2 shortfall=0", conflict: true},
		{name: "partial gift can finish principal", bucket: "gift", amount: 1, snapshot: "expected=2 shortfall=1", resume: true},
		{name: "incomplete principal", bucket: "principal", amount: 1, snapshot: "expected=2", conflict: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := newAdminGrantTestDB(t)
			admin := seedAdminGrantAdmin(t, db)
			user := seedAdminGrantUser(t, db, 2, "legacy-owner", 4, 7)
			id := "admin_grant_reversal_" + tc.bucket + "_2_" + anchor
			if tc.truncate {
				id = id[:64]
			}
			row := entity.BillingRecord{UserID: user.ID, Type: AdminGrantReversalBillingRecordType,
				RequestID: id, Amount: tc.amount, UnitPriceSnapshot: tc.snapshot}
			if err := db.Create(&row).Error; err != nil {
				t.Fatal(err)
			}
			request := AdminGrantReverseRequest{Operator: admin, UserID: user.ID, Amount: 2, Anchor: anchor}
			result, err := AdminGrantReverse(db, request)
			if tc.conflict {
				if !errors.Is(err, ErrIdempotencyConflict) {
					t.Fatalf("want conflict, got %+v %v", result, err)
				}
			} else if err != nil || result.Skipped == tc.resume || result.FromBalance+result.FromGift != 2 {
				t.Fatalf("legacy result %+v, err=%v", result, err)
			}
			wantBalance, wantRows := 4.0, 1
			if tc.resume {
				wantBalance, wantRows = 3, 2
				again, err := AdminGrantReverse(db, request)
				if err != nil || !again.Skipped || again.FromBalance != 1 || again.FromGift != 1 {
					t.Fatalf("resumed reversal did not become idempotent: %+v, %v", again, err)
				}
			}
			got := reloadAdminGrantUser(t, db, user.ID)
			bills := adminGrantBills(t, db, user.ID, AdminGrantReversalBillingRecordType)
			if got.Balance != wantBalance || got.GiftBalance != 7 || len(bills) != wantRows || bills[0].RequestID != id {
				t.Fatalf("wrong historical wallet or record count: balance=%v gift=%v rows=%d", got.Balance, got.GiftBalance, len(bills))
			}
		})
	}
}

func TestAdminGrantReversalSerializesContendingRequests(t *testing.T) {
	// 共享内存库的表锁不等 busy_timeout，文件库才会按生产设置等待前一事务。
	db := newAdminGrantDBWithDSN(t, util.SQLiteProductionDSN(filepath.Join(t.TempDir(), "grants.db")))
	admin := seedAdminGrantAdmin(t, db)
	user := seedAdminGrantUser(t, db, 2, "concurrent", 12, 3)
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sqlDB.SetMaxOpenConns(4)
	const attempts = 8
	start := make(chan struct{})
	type outcome struct {
		result AdminGrantReverseResult
		err    error
	}
	done := make(chan outcome, attempts)
	for range attempts {
		go func() {
			<-start
			result, err := AdminGrantReverse(db, AdminGrantReverseRequest{Operator: admin, UserID: user.ID, Amount: 5, Anchor: "batch-concurrent"})
			done <- outcome{result, err}
		}()
	}
	close(start)
	applied := 0
	for range attempts {
		got := <-done
		if got.err != nil || got.result.FromGift != 3 || got.result.FromBalance != 2 {
			t.Errorf("contended reversal: %+v, err=%v", got.result, got.err)
		}
		if got.err == nil && !got.result.Skipped {
			applied++
		}
	}
	wallet := reloadAdminGrantUser(t, db, user.ID)
	if applied != 1 || wallet.Balance != 10 || wallet.GiftBalance != 0 || len(adminGrantBills(t, db, user.ID, AdminGrantReversalBillingRecordType)) != 2 {
		t.Fatalf("%d reversals applied: balance=%v gift=%v", applied, wallet.Balance, wallet.GiftBalance)
	}
}

func TestBatchGrantLongIDsAndReplay(t *testing.T) {
	withFastBatchGrant(t)
	db := newAdminGrantTestDB(t)
	admin := seedAdminGrantAdmin(t, db)
	const userID int32 = 2147483647
	seedAdminGrantUser(t, db, userID, "long-key-owner", -2, 0)
	// SQLite 默认不检查 varchar(64) 的长度，在插入点补上同样的边界。
	if err := db.Exec("CREATE TRIGGER limit_request_id BEFORE INSERT ON billing_records WHEN length(NEW.request_id)>64 BEGIN SELECT RAISE(ABORT,'request ID too long'); END").Error; err != nil {
		t.Fatal(err)
	}
	batchID := strings.Repeat("L", 42)
	anchor := "batch-" + batchID
	for _, tc := range []struct{ got, want string }{
		{AdminGrantRequestID(userID, anchor), "ag_2147483647_" + anchor},
		{AdminGrantReversalGiftRequestID(userID, anchor), "agrg_2147483647_" + anchor},
		{AdminGrantReversalPrincipalRequestID(userID, anchor), "agrp_2147483647_" + anchor},
		{AdminGrantRequestID(2, "abc"), "admin_grant_2_abc"},
		{AdminGrantReversalGiftRequestID(2, "abc"), "admin_grant_reversal_gift_2_abc"},
		{AdminGrantReversalPrincipalRequestID(2, "abc"), "admin_grant_reversal_principal_2_abc"},
	} {
		if tc.got != tc.want || len(tc.got) > 64 {
			t.Fatalf("wrong identifier: %q", tc.got)
		}
	}
	grant := BatchGrantExecuteRequest{Operator: admin, BatchID: batchID, Selector: BatchGrantSelector{UserIDs: []int32{userID}}, Amount: 2, Confirmed: true}
	if out, err := BatchGrantExecute(db, grant); err != nil || out.Succeeded != 1 {
		t.Fatalf("grant %+v %v", out, err)
	}
	if count, amount, err := countBatchGrantRecordsWithDB(db, batchID); err != nil || count != 1 || amount != 2 {
		t.Fatalf("count=%d sum=%v err=%v", count, amount, err)
	}
	grant.OnlyFailed = true
	if out, err := BatchGrantExecute(db, grant); err != nil || out.Total != 0 {
		t.Fatalf("retry %+v %v", out, err)
	}
	rollback := BatchGrantRollbackRequest{Operator: admin, BatchID: batchID}
	if first, err := BatchGrantRollback(db, rollback); err != nil || first.Failed != 0 || first.PrincipalTotal != 2 {
		t.Fatalf("first %+v %v", first, err)
	}
	if _, err := AdminGrant(db, AdminGrantRequest{Operator: admin, UserID: userID, Amount: 5, Anchor: BuildAdminGrantAnchor("")}); err != nil {
		t.Fatal(err)
	}
	next, err := BatchGrantRollback(db, rollback)
	if err != nil || next.Succeeded != 1 || len(next.Items) != 1 || !next.Items[0].Skipped || next.GiftTotal != 0 || next.PrincipalTotal != 2 {
		t.Fatalf("replayed batch: %+v %v", next, err)
	}
	if stored := reloadAdminGrantUser(t, db, userID); stored.GiftBalance != 3 || stored.Balance != 0 {
		t.Fatalf("later gift spent: balance=%v gift=%v", stored.Balance, stored.GiftBalance)
	}
}

func TestBatchGrantLegacyLookupUsesAnchorEvidence(t *testing.T) {
	withFastBatchGrant(t)
	batchID := strings.Repeat("L", 42)
	anchor := "batch-" + batchID
	for _, tc := range []struct {
		name            string
		truncate, known bool
	}{
		{"full old key", false, false}, {"known truncated key", true, true}, {"ambiguous truncated key", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := newAdminGrantTestDB(t)
			admin := seedAdminGrantAdmin(t, db)
			uid := int32(2147483647)
			user := seedAdminGrantUser(t, db, uid, "stored", 10, 2)
			key := "admin_grant_" + strconv.Itoa(int(uid)) + "_" + anchor
			if tc.truncate {
				key = key[:64]
			}
			row := entity.BillingRecord{Type: AdminGrantBillingRecordType, UserID: uid, Amount: 2, RequestID: key}
			if tc.known {
				row.UnitPriceSnapshot = "anchor=" + anchor
			}
			if err := db.Create(&row).Error; err != nil {
				t.Fatal(err)
			}
			original, grantErr := AdminGrant(db, AdminGrantRequest{Operator: admin, UserID: uid, Amount: 2, Anchor: anchor})
			out, rollbackErr := BatchGrantRollback(db, BatchGrantRollbackRequest{Operator: admin, BatchID: batchID})
			expectedGift := 0.0
			if tc.truncate && !tc.known {
				if !errors.Is(grantErr, ErrIdempotencyConflict) || !errors.Is(rollbackErr, ErrIdempotencyConflict) {
					t.Fatalf("want conflict: %v / %v", grantErr, rollbackErr)
				}
				expectedGift = 2
			} else if grantErr != nil || !original.AlreadyGranted || original.RequestID != key || rollbackErr != nil || out.GiftTotal != 2 {
				t.Fatalf("legacy grant %+v %v rollback %+v %v", original, grantErr, out, rollbackErr)
			}
			stored := reloadAdminGrantUser(t, db, user.ID)
			if stored.Balance != 10 || stored.GiftBalance != expectedGift {
				t.Fatalf("balance=%v gift=%v", stored.Balance, stored.GiftBalance)
			}
		})
	}
}

func TestBatchGrantSharedTruncatedPrefixStillSeparatesBatches(t *testing.T) {
	withFastBatchGrant(t)
	db := newAdminGrantTestDB(t)
	admin := seedAdminGrantAdmin(t, db)
	user := seedAdminGrantUser(t, db, 2147483647, "shared-prefix", 5, 0)
	common := strings.Repeat("X", 41)
	oldBatch, newBatch := common+"A", common+"B"
	oldAnchor := "batch-" + oldBatch
	rows := []entity.BillingRecord{
		{UserID: user.ID, Type: AdminGrantBillingRecordType, Amount: 2, RequestID: ("admin_grant_2147483647_" + oldAnchor)[:64], UnitPriceSnapshot: "anchor=" + oldAnchor},
		{UserID: user.ID, Type: AdminGrantReversalBillingRecordType, Amount: 2, RequestID: ("admin_grant_reversal_principal_2147483647_" + oldAnchor)[:64], UnitPriceSnapshot: "expected=2 anchor=" + oldAnchor},
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	rollback := BatchGrantRollbackRequest{Operator: admin, BatchID: newBatch}
	if _, err := BatchGrantRollback(db, rollback); !errors.Is(err, ErrBatchGrantNotFound) {
		t.Fatalf("old truncated grant assigned to new batch: %v", err)
	}
	if result, err := AdminGrant(db, AdminGrantRequest{Operator: admin, UserID: user.ID, Amount: 1, Anchor: "batch-" + newBatch}); err != nil || result.AlreadyGranted {
		t.Fatalf("new grant should be independent: %+v %v", result, err)
	}
	if out, err := BatchGrantRollback(db, rollback); err != nil || out.Failed != 0 || out.ExpectedTotal != 1 || out.GiftTotal != 1 || out.PrincipalTotal != 0 {
		t.Fatalf("new rollback consumed another batch: %+v, %v", out, err)
	}
	rollback.BatchID = oldBatch
	if out, err := BatchGrantRollback(db, rollback); err != nil || len(out.Items) != 1 || !out.Items[0].Skipped || out.PrincipalTotal != 2 {
		t.Fatalf("old rollback not recognized: %+v %v", out, err)
	}
	if stored := reloadAdminGrantUser(t, db, user.ID); stored.Balance != 5 || stored.GiftBalance != 0 {
		t.Fatalf("unexpected balance=%v gift=%v", stored.Balance, stored.GiftBalance)
	}
}

func TestAdminGrantReverseRequiresExplicitAnchor(t *testing.T) {
	db := newAdminGrantTestDB(t)
	admin := seedAdminGrantAdmin(t, db)
	user := seedAdminGrantUser(t, db, 2, "missing-anchor", 10, 1)
	for _, anchor := range []string{"", " ", "\t\n", "\u3000"} {
		_, err := AdminGrantReverse(db, AdminGrantReverseRequest{
			Operator: admin, UserID: user.ID, Amount: 2, Anchor: anchor,
		})
		if !errors.Is(err, ErrInvalidAdminGrant) {
			t.Fatalf("empty reversal anchor %q: %v", anchor, err)
		}
	}
	got := reloadAdminGrantUser(t, db, user.ID)
	if got.Balance != 10 || got.GiftBalance != 1 || len(adminGrantBills(t, db, user.ID, AdminGrantReversalBillingRecordType)) != 0 {
		t.Fatalf("rejected reversal changed wallet or billing records: balance=%v gift=%v", got.Balance, got.GiftBalance)
	}
	// Automatic single-use anchors remain valid for new grants only.
	grant, err := AdminGrant(db, AdminGrantRequest{Operator: admin, UserID: user.ID, Amount: 2})
	if err != nil || !strings.Contains(grant.RequestID, "_single-") || grant.GiftAfter != 3 {
		t.Fatalf("grant without an anchor: %+v %v", grant, err)
	}
}

func TestAdminGrantReversalCannotExceedIdentifiedGrant(t *testing.T) {
	db := newAdminGrantTestDB(t)
	admin := seedAdminGrantAdmin(t, db)
	user := seedAdminGrantUser(t, db, 2, "grant-amount", 5, 0)
	anchor := BuildAdminGrantAnchor("")
	if _, err := AdminGrant(db, AdminGrantRequest{Operator: admin, UserID: user.ID, Amount: 1, Anchor: anchor}); err != nil {
		t.Fatal(err)
	}
	req := AdminGrantReverseRequest{Operator: admin, UserID: user.ID, Amount: 3, Anchor: anchor}
	if _, err := AdminGrantReverse(db, req); !errors.Is(err, ErrInvalidAdminGrant) {
		t.Fatalf("expected rejection for a reversal larger than the original grant, got %v", err)
	}
	current := reloadAdminGrantUser(t, db, user.ID)
	if current.Balance != 5 || current.GiftBalance != 1 || len(adminGrantBills(t, db, user.ID, AdminGrantReversalBillingRecordType)) > 0 {
		t.Fatal("an invalid reversal must not change either balance or create a reversal record")
	}
	req.Amount = 1
	result, err := AdminGrantReverse(db, req)
	if err != nil || result.Skipped || result.FromGift != 1 || result.FromBalance != 0 {
		t.Fatalf("correcting the rejected amount should succeed: %+v %v", result, err)
	}
}
