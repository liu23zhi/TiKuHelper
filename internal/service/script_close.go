package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/pkg/util"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	ScriptCloseStatusSettling = "settling"
	ScriptCloseStatusRefunded = "refunded"
	ScriptCloseStatusDeleted  = "deleted"
)

var ErrScriptActiveCloseConfirmationRequired = errors.New("脚本客户端正在运行，需要再次确认关闭")

type ScriptCloseResult struct {
	Status                string `json:"status"`
	RefundedMicros        int64  `json:"refundedMicros"`
	ActiveRunSessionID    int64  `json:"activeRunSessionId,omitempty"`
	NeedsReconciliation   bool   `json:"needsReconciliation,omitempty"`
	EscrowSettlementState string `json:"escrowSettlementState,omitempty"`
}

// CloseUserScriptWithDB serializes close with runtime activation and paid work
// admission on the script row. The client must confirm the currently active
// lease, not a boolean that could also approve a replacement lease.
func CloseUserScriptWithDB(db *gorm.DB, operator entity.User, scriptID int32, confirmedRunSessionID int64) (ScriptCloseResult, error) {
	var result ScriptCloseResult
	var settleOwnerID int32
	if db == nil || scriptID <= 0 || operator.ID <= 0 || confirmedRunSessionID < 0 {
		return result, ErrScriptNotFound
	}
	err := db.Session(&gorm.Session{NewDB: true}).Transaction(func(tx *gorm.DB) error {
		var script entity.UserScript
		query := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", scriptID)
		if !isAdminUser(operator) {
			query = query.Where("user_id = ?", operator.ID)
		}
		if err := query.Take(&script).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrScriptNotFound
			}
			return err
		}
		now := time.Now()
		if script.DeletedAt != nil {
			if err := releaseDeletedScriptAddressesInTx(tx, script.ID); err != nil {
				return err
			}
		}
		if script.BillingMode != entity.ScriptBillingModeEscrow {
			if err := deleteNonEscrowScriptInTx(tx, script, now); err != nil {
				return err
			}
			result.Status = ScriptCloseStatusDeleted
			return nil
		}
		if script.DeletedAt != nil {
			var err error
			result, err = closedScriptEscrowRefundInTx(tx, script)
			return err
		}
		if script.EscrowClosingAt == nil {
			activeID, err := activeScriptCloseSessionInTx(tx, script, now)
			if err != nil {
				return err
			}
			if activeID != 0 && confirmedRunSessionID != activeID {
				result.ActiveRunSessionID = activeID
				return ErrScriptActiveCloseConfirmationRequired
			}
			if err := tx.Model(&script).Updates(map[string]any{
				"escrow_closing_at": now, "enabled": false, "access_key": "", "instruction": "",
			}).Error; err != nil {
				return err
			}
			if err := revokeClosedScriptCredentialsInTx(tx, script, now); err != nil {
				return err
			}
			script.EscrowClosingAt = &now
		}
		hadRun, err := scriptCloseHasRunInTx(tx, script.ID)
		if err != nil {
			return err
		}
		if hadRun {
			// Do not couple Key revocation to a later wallet or billing
			// failure. Settle only after this transaction has committed.
			if script.EscrowWorkTracked {
				settleOwnerID = script.UserID
				result = pendingEscrowResult(entity.EscrowWorkRetry)
			} else {
				result = pendingEscrowResult(escrowLegacy)
			}
			return nil
		}
		result, err = finalizeEscrowScriptInTx(tx, script, now)
		return err
	})
	if err != nil && !errors.Is(err, ErrScriptActiveCloseConfirmationRequired) {
		return ScriptCloseResult{}, err
	}
	if err == nil && settleOwnerID > 0 {
		// Try the normal finalizer once rather than unnecessarily returning
		// pending when all admitted work is already accounted for. A lock
		// wait or wallet failure must not undo revocation or stall DELETE.
		ctx := context.Background()
		if db.Statement != nil && db.Statement.Context != nil {
			ctx = db.Statement.Context
		}
		ctx, cancel := context.WithTimeout(ctx, 750*time.Millisecond)
		defer cancel()
		if settled, settleErr := tryFinalizeClosingScriptEscrowWithDB(db.WithContext(ctx), scriptID, settleOwnerID); settleErr == nil {
			result = settled
		} else if escrowJournalConflict(settleErr) {
			result = pendingEscrowResult(entity.EscrowWorkConflict)
		}
	}
	return result, err
}

func closedScriptEscrowRefundInTx(tx *gorm.DB, script entity.UserScript) (ScriptCloseResult, error) {
	receipt, err := currentScriptEscrowReleaseReceipt(tx, script.ID, script.UserID)
	if err != nil {
		return ScriptCloseResult{}, err
	}
	if receipt == nil {
		return ScriptCloseResult{}, ErrScriptEscrowClosePending
	}
	return ScriptCloseResult{Status: ScriptCloseStatusRefunded, RefundedMicros: receipt.AmountMicros}, nil
}

func tryFinalizeClosingScriptEscrowWithDB(db *gorm.DB, scriptID, ownerID int32) (ScriptCloseResult, error) {
	var result ScriptCloseResult
	err := db.Session(&gorm.Session{NewDB: true}).Transaction(func(tx *gorm.DB) error {
		var script entity.UserScript
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND user_id = ? AND billing_mode = ? AND escrow_closing_at IS NOT NULL",
				scriptID, ownerID, entity.ScriptBillingModeEscrow).Take(&script).Error; err != nil {
			return err
		}
		var err error
		if script.DeletedAt != nil {
			// The worker may have won between the two transactions. Return
			// that exact refund, not an amount inferred from a tombstone.
			result, err = closedScriptEscrowRefundInTx(tx, script)
		} else {
			result, err = finalizeEscrowScriptInTx(tx, script, time.Now())
		}
		return err
	})
	if err != nil {
		return ScriptCloseResult{}, err
	}
	return result, nil
}

func activeScriptCloseSessionInTx(tx *gorm.DB, script entity.UserScript, now time.Time) (int64, error) {
	var sessions []entity.ScriptRunSession
	err := tx.Session(&gorm.Session{NewDB: true}).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("script_id = ? AND user_id = ? AND access_token_id = ? AND revoked_at IS NULL", script.ID, script.UserID, script.AccessTokenID).
		Order("id DESC").Find(&sessions).Error
	if err != nil {
		return 0, err
	}
	for _, session := range sessions {
		if ScriptRunSessionUsableAt(session, now) {
			return session.ID, nil
		}
	}
	return 0, nil
}

func revokeClosedScriptCredentialsInTx(tx *gorm.DB, script entity.UserScript, now time.Time) error {
	if script.AccessTokenID > 0 {
		// Keep the disabled accounting identity, not the plaintext credential.
		// Already admitted charges still reference its ID and quota history.
		if err := tx.Model(&entity.AccessToken{}).
			Where("id = ? AND user_id = ? AND script_id = ?", script.AccessTokenID, script.UserID, script.ID).
			Updates(map[string]any{"status": "disabled", "token_value": "", "token_prefix": ""}).Error; err != nil {
			return err
		}
	}
	// 撤销在跑的会话，并写明原因（2026-11-17）。
	//
	// 只对**尚未撤销**的行写原因：已经因心跳超时被撤销的会话，它的
	// heartbeat_timeout 才是用户最需要看到的信息（那才是异常），
	// 用户随后关闭脚本不该把那条原因抹成 user_closed。
	return tx.Model(&entity.ScriptRunSession{}).Where("script_id = ? AND revoked_at IS NULL", script.ID).
		Updates(map[string]any{
			"revoked_at":     now,
			"revoked_reason": entity.ScriptRevokeReasonUserClosed,
			"lease_slot":     nil,
		}).Error
}

func markUserScriptDeletedInTx(tx *gorm.DB, scriptID int32, now time.Time) error {
	fresh := tx.Session(&gorm.Session{NewDB: true})
	updates := deletedScriptAddressUpdates(scriptID)
	updates["deleted_at"], updates["enabled"], updates["access_key"] = now, false, ""
	if err := fresh.Model(&entity.UserScript{}).Where("id = ? AND deleted_at IS NULL", scriptID).
		Updates(updates).Error; err != nil {
		return err
	}
	return releaseScriptAddressesInTx(tx, scriptID)
}

func deleteNonEscrowScriptInTx(tx *gorm.DB, script entity.UserScript, now time.Time) error {
	if script.DeletedAt != nil {
		return nil
	}
	if script.BillingMode != "" && script.BillingMode != entity.ScriptBillingModeActivation {
		return ErrScriptBillingModeInvalid
	}
	if err := markUserScriptDeletedInTx(tx, script.ID, now); err != nil {
		return err
	}
	if err := revokeClosedScriptCredentialsInTx(tx, script, now); err != nil {
		return err
	}
	if script.BillingMode == entity.ScriptBillingModeActivation {
		return recordScriptActivationDeletionInTx(tx, script, now)
	}
	var user entity.User
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&user, script.UserID).Error; err != nil {
		return err
	}
	before := util.RoundMoney(user.Balance)
	after := util.RoundMoney(before + script.ReservedFee)
	if err := tx.Model(&entity.User{}).Where("id = ?", user.ID).Update("balance", after).Error; err != nil {
		return err
	}
	return tx.Create(&entity.BillingRecord{UserID: user.ID, Type: "script_refund", Provider: "script", Amount: script.ReservedFee, BalanceBefore: before, BalanceAfter: after, RequestID: fmt.Sprintf("script_delete_%d", script.ID), Remark: "删除脚本释放预扣费用"}).Error
}

func finalizeEscrowScriptInTx(tx *gorm.DB, script entity.UserScript, now time.Time) (ScriptCloseResult, error) {
	pending := ScriptCloseResult{Status: ScriptCloseStatusSettling}
	if script.EscrowClosingAt == nil || script.DeletedAt != nil || script.BillingMode != entity.ScriptBillingModeEscrow {
		return pending, ErrScriptEscrowClosePending
	}
	hadRun, err := scriptCloseHasRunInTx(tx, script.ID)
	if err != nil {
		return pending, err
	}
	if hadRun && !script.EscrowWorkTracked {
		// A pre-journal run can have a late provider result that cannot be
		// inferred from lease expiry or an empty work table.
		return pendingEscrowResult(escrowLegacy), nil
	}
	if script.EscrowWorkTracked {
		if err := recoverHistoricalEscrowWorkInTx(tx, script); err != nil {
			return pending, err
		}
		states, err := pendingEscrowStates(tx, []int32{script.ID}, now)
		if err != nil {
			return pending, err
		}
		if state := states[script.ID]; state != "" {
			return pendingEscrowResult(state), nil
		}
	}
	// Tombstone and money movement are atomic. Never let the ordinary delete
	// path credit the legacy fixed reserve for a managed escrow.
	if err := markUserScriptDeletedInTx(tx, script.ID, now); err != nil {
		return pending, err
	}
	var movement ScriptEscrowMovement
	if hadRun {
		movement, err = releaseTrackedScriptEscrowInTx(tx, script.ID, script.UserID)
	} else {
		movement, err = ReleaseNeverRunScriptEscrowInTx(tx, script.ID, script.UserID)
	}
	if err != nil {
		return pending, err
	}
	return ScriptCloseResult{Status: ScriptCloseStatusRefunded, RefundedMicros: movement.AmountMicros}, nil
}

func scriptCloseHasRunInTx(tx *gorm.DB, scriptID int32) (bool, error) {
	var run entity.ScriptRunSession
	err := tx.Session(&gorm.Session{NewDB: true}).Select("id").Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("script_id = ?", scriptID).Take(&run).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	return err == nil, err
}

// A sweep has a fixed upper bound so newly arriving higher IDs cannot
// indefinitely delay a retry of a lower ID. A cursor is only a scheduling
// hint: every eligibility and refund decision is rechecked under lock.
type escrowCloseCursor struct{ after, through int32 }

// FinalizeClosingScriptEscrowsWithDB preserves progress across repeated
// maintenance passes on this DB handle, without global cross-database state.
func FinalizeClosingScriptEscrowsWithDB(db *gorm.DB, limit int) error {
	if db == nil || db.Statement == nil {
		return ErrScriptEscrowInvalid
	}
	const key = "tiku:escrow-close-cursor"
	stored, _ := db.Statement.Settings.Load(key)
	cursor, _ := stored.(escrowCloseCursor)
	err := cursor.finalizeBatch(db, limit)
	db.Statement.Settings.Store(key, cursor)
	return err
}

func (cursor *escrowCloseCursor) candidates(db *gorm.DB, limit int) ([]int32, error) {
	fresh := func() *gorm.DB { return db.Session(&gorm.Session{NewDB: true}) }
	closing := func() *gorm.DB {
		return fresh().Model(&entity.UserScript{}).
			Where("billing_mode = ? AND escrow_closing_at IS NOT NULL AND deleted_at IS NULL", entity.ScriptBillingModeEscrow)
	}
	runs := fresh().Model(&entity.ScriptRunSession{}).Select("1").Where("script_id = user_scripts.id")
	pending := func() *gorm.DB {
		return fresh().Model(&entity.ScriptEscrowWork{}).Select("1").Where("script_id = user_scripts.id AND done_at IS NULL")
	}
	historical := pending().Where("state IN ?", []string{"", entity.EscrowWorkDone})
	// Wrap once if the previous sweep's remaining rows have disappeared.
	for range 2 {
		if cursor.after >= cursor.through {
			cursor.after = 0
			if err := closing().Select("COALESCE(MAX(id), 0)").Scan(&cursor.through).Error; err != nil {
				return nil, err
			}
			if cursor.through == 0 {
				return nil, nil
			}
		}
		var ids []int32
		err := closing().Where("id > ? AND id <= ?", cursor.after, cursor.through).
			Where("escrow_work_tracked = ? OR NOT EXISTS (?)", true, runs).
			Where("NOT EXISTS (?) OR (escrow_work_tracked = ? AND EXISTS (?))", pending(), true, historical).
			Order("id").Limit(limit).Pluck("id", &ids).Error
		if err != nil || len(ids) > 0 {
			return ids, err
		}
		wrapped := cursor.after == 0
		*cursor = escrowCloseCursor{}
		if wrapped {
			break
		}
	}
	return nil, nil
}

func (cursor *escrowCloseCursor) finalizeBatch(db *gorm.DB, limit int) error {
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	ids, err := cursor.candidates(db, limit)
	if err != nil {
		return err
	}
	var result error
	for _, id := range ids {
		if err := db.Statement.Context.Err(); err != nil {
			return errors.Join(result, err)
		}
		// Advance only for an attempted row, including errors or a lock wait
		// that consumes the batch deadline. Never skip the unvisited suffix.
		cursor.after = id
		ctx, cancel := context.WithTimeout(db.Statement.Context, 750*time.Millisecond)
		err := db.Session(&gorm.Session{NewDB: true, Context: ctx}).Transaction(func(tx *gorm.DB) error {
			var script entity.UserScript
			err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND billing_mode = ? AND escrow_closing_at IS NOT NULL AND deleted_at IS NULL", id, entity.ScriptBillingModeEscrow).Take(&script).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			_, err = finalizeEscrowScriptInTx(tx, script, time.Now())
			return err
		})
		cancel()
		if err != nil {
			result = errors.Join(result, fmt.Errorf("finalize script %d: %w", id, err))
		}
	}
	return result
}
