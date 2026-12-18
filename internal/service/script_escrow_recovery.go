package service

import (
	"errors"
	"strconv"
	"strings"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// EscrowSettlementMatchesInTx verifies the independent escrow receipt on a
// billing replay. Missing or inconsistent evidence is never a new debit.
func EscrowSettlementMatchesInTx(tx *gorm.DB, scriptID, ownerID int32, requestID string, micros int64) (bool, error) {
	if err := requireScriptEscrowTx(tx, scriptID, ownerID); err != nil {
		return false, err
	}
	if !validScriptWorkRequest(scriptID, requestID) || micros < 0 || micros > maxScriptEscrowMicros {
		return false, nil
	}
	entry, err := escrowSettlementReceiptInTx(tx, scriptID, requestID)
	if err != nil || entry == nil {
		return false, err
	}
	return matchesEscrowDebit(*entry, scriptID, ownerID, requestID, micros), nil
}

func escrowSettlementReceiptInTx(tx *gorm.DB, scriptID int32, requestID string) (*entity.ScriptEscrowEntry, error) {
	hash, err := scriptEscrowOperationHash(scriptEscrowSettle, requestID)
	if err != nil {
		return nil, err
	}
	var entry entity.ScriptEscrowEntry
	err = tx.Session(&gorm.Session{NewDB: true}).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("script_id = ? AND operation_hash = ?", scriptID, hash).Take(&entry).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &entry, err
}

func matchesEscrowDebit(entry entity.ScriptEscrowEntry, scriptID, ownerID int32, requestID string, micros int64) bool {
	hash, err := scriptEscrowOperationHash(scriptEscrowSettle, requestID)
	if err != nil || entry.ScriptID != scriptID || entry.UserID != ownerID || entry.Kind != scriptEscrowSettle ||
		entry.OperationHash != hash || entry.AmountMicros != micros || micros < 0 || micros > maxScriptEscrowMicros ||
		entry.EscrowBeforeMicros < 0 || entry.EscrowBeforeMicros > maxScriptEscrowMicros ||
		entry.WalletBeforeMicros < -maxScriptEscrowMicros || entry.WalletBeforeMicros > maxScriptEscrowMicros ||
		entry.WalletAfterMicros < -maxScriptEscrowMicros || entry.WalletAfterMicros > maxScriptEscrowMicros {
		return false
	}
	fromEscrow := min(micros, entry.EscrowBeforeMicros)
	return entry.EscrowAfterMicros == entry.EscrowBeforeMicros-fromEscrow &&
		entry.WalletAfterMicros == entry.WalletBeforeMicros-(micros-fromEscrow)
}

// Scan SQL decimals as strings, so a fractional millionth must not be rounded
// into an apparent match. Escrow bills leave both ordinary wallet buckets zero.
type historicalEscrowBill struct {
	UserID, AccessTokenID               int32
	RequestID, Type, UnitPriceSnapshot  string
	Amount, BalanceBefore, BalanceAfter string
	GiftCharged, PrincipalCharged       string
}

// multiplyScriptEscrowCharges appends these server-owned fields to the
// snapshot. Validate the recorded tariff rather than using today's price.
func historicalEscrowTariff(snapshot string, amount int64) (int64, bool) {
	fields := strings.Fields(snapshot)
	if len(fields) < 4 {
		return 0, false
	}
	fields = fields[len(fields)-4:]
	if fields[0] != "script_mode=escrow" || fields[3] != "script_charge_amount="+formatScriptEscrowMicros(amount) {
		return 0, false
	}
	mult, ok := strings.CutPrefix(fields[1], "script_multiplier=")
	base, hasBase := strings.CutPrefix(fields[2], "script_base_amount=")
	if !ok || !hasBase {
		return 0, false
	}
	multiplier, err := parseScriptEscrowMicros(mult)
	if err != nil || multiplier <= 0 {
		return 0, false
	}
	price, err := strconv.ParseFloat(base, 64)
	if err != nil {
		return 0, false
	}
	expected, err := ScriptChargeMicros(price, multiplier)
	return multiplier, err == nil && expected == amount
}

func matchesHistoricalEscrowBills(script entity.UserScript, work entity.ScriptEscrowWork, receipt entity.ScriptEscrowEntry, bills []historicalEscrowBill) bool {
	if len(bills) == 0 || !matchesEscrowDebit(receipt, script.ID, script.UserID, work.RequestID, receipt.AmountMicros) {
		return false
	}
	total, held, wallet := int64(0), receipt.EscrowBeforeMicros, receipt.WalletBeforeMicros
	var multiplier int64
	for _, bill := range bills {
		if bill.UserID != script.UserID || bill.AccessTokenID != script.AccessTokenID || bill.RequestID != work.RequestID ||
			bill.Type != normalSearchBillingRecordType {
			return false
		}
		amount, err := parseScriptEscrowMicros(bill.Amount)
		if err != nil || amount < 0 || amount > receipt.AmountMicros-total {
			return false
		}
		rate, ok := historicalEscrowTariff(bill.UnitPriceSnapshot, amount)
		if !ok || (multiplier != 0 && multiplier != rate) {
			return false
		}
		multiplier = rate
		before, e1 := parseScriptEscrowMicros(bill.BalanceBefore)
		after, e2 := parseScriptEscrowMicros(bill.BalanceAfter)
		gift, e3 := parseScriptEscrowMicros(bill.GiftCharged)
		principal, e4 := parseScriptEscrowMicros(bill.PrincipalCharged)
		if e1 != nil || e2 != nil || e3 != nil || e4 != nil || gift != 0 || principal != 0 || before != wallet {
			return false
		}
		fromEscrow := min(held, amount)
		held -= fromEscrow
		wallet -= amount - fromEscrow
		if after != wallet {
			return false
		}
		total += amount
	}
	return total == receipt.AmountMicros && held == receipt.EscrowAfterMicros && wallet == receipt.WalletAfterMicros
}

func historicalEscrowOutcome(tx *gorm.DB, script entity.UserScript, work entity.ScriptEscrowWork) (string, error) {
	if work.ScriptID != script.ID || work.SessionID <= 0 || !validScriptWorkRequest(work.ScriptID, work.RequestID) ||
		(work.State != "" && work.State != entity.EscrowWorkDone) || work.DoneAt != nil ||
		work.RetryPayload != "" || work.NextAttemptAt != nil {
		return entity.EscrowWorkConflict, nil
	}
	var session entity.ScriptRunSession
	err := tx.Session(&gorm.Session{NewDB: true}).Select("id", "user_id", "script_id", "access_token_id").
		Where("id = ?", work.SessionID).Take(&session).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return entity.EscrowWorkConflict, nil
	}
	if err != nil {
		return "", err
	}
	if session.UserID != script.UserID || session.ScriptID != script.ID || session.AccessTokenID != script.AccessTokenID {
		return entity.EscrowWorkConflict, nil
	}
	entry, err := escrowSettlementReceiptInTx(tx, script.ID, work.RequestID)
	if err != nil {
		return "", err
	}
	var bills []historicalEscrowBill
	// Inspect the entire request, including rows with a different owner or Key.
	// Narrowing by owner here could hide a conflicting batch.
	if err := tx.Session(&gorm.Session{NewDB: true}).Model(&entity.BillingRecord{}).
		Select("user_id, access_token_id, request_id, type, unit_price_snapshot, amount, balance_before, balance_after, gift_charged, principal_charged").
		Where("request_id = ?", work.RequestID).Order("id").Find(&bills).Error; err != nil {
		return "", err
	}
	if entry == nil && len(bills) == 0 {
		return entity.EscrowWorkUnknown, nil
	}
	if entry == nil || !matchesHistoricalEscrowBills(script, work, *entry, bills) {
		return entity.EscrowWorkConflict, nil
	}
	// A free line cannot establish the cost of another uncertain provider.
	// Fresh definitive no-charge results are completed by the live writer.
	if entry.AmountMicros == 0 {
		return entity.EscrowWorkUnknown, nil
	}
	return entity.EscrowWorkDone, nil
}

// The caller holds the closing script lock. Follow the normal billing lock
// order (dedicated Key → owner → escrow → work) before inspecting old outcomes.
func recoverHistoricalEscrowWorkInTx(tx *gorm.DB, script entity.UserScript) error {
	var work []entity.ScriptEscrowWork
	pending := func() *gorm.DB {
		return tx.Session(&gorm.Session{NewDB: true}).Model(&entity.ScriptEscrowWork{}).
			Where("script_id = ? AND done_at IS NULL AND state IN ?", script.ID, []string{"", entity.EscrowWorkDone})
	}
	// The common case should not wait for a running execution's wallet lock.
	if err := pending().Select("script_id").Limit(1).Find(&work).Error; err != nil || len(work) == 0 {
		return err
	}
	var key entity.AccessToken
	err := tx.Session(&gorm.Session{NewDB: true}).Clauses(clause.Locking{Strength: "UPDATE"}).
		Select("id", "script_id", "user_id").Where("id = ?", script.AccessTokenID).Take(&key).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	consistent := err == nil && key.ID > 0 && key.ScriptID == script.ID && key.UserID == script.UserID
	if consistent {
		_, row, err := lockScriptEscrowAndWallet(tx, script.ID, script.UserID)
		if err == nil {
			err = checkAdminScriptEscrowJournal(tx, script, row)
		}
		if err != nil && !escrowJournalConflict(err) {
			return err
		}
		consistent = err == nil
	}
	// Large historical backlogs make progress in bounded, independently
	// committed batches. An unclassified remainder still blocks the refund.
	if err := pending().Clauses(clause.Locking{Strength: "UPDATE"}).Order("request_id").Limit(32).Find(&work).Error; err != nil {
		return err
	}
	for _, w := range work {
		state := entity.EscrowWorkConflict
		if consistent {
			state, err = historicalEscrowOutcome(tx, script, w)
			if err != nil {
				return err
			}
		}
		if state == entity.EscrowWorkDone {
			err = CompleteScriptEscrowWorkInTx(tx, script.ID, w.RequestID)
		} else {
			err = MarkEscrowWorkReviewInTx(tx, script.ID, w.RequestID, state)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func escrowJournalConflict(err error) bool {
	return errors.Is(err, ErrScriptEscrowConflict) || errors.Is(err, ErrScriptEscrowMissing) ||
		errors.Is(err, ErrScriptEscrowInvalid) || errors.Is(err, ErrScriptEscrowClosePending)
}
