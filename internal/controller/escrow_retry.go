package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry/dbqueue"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Persist only the inputs to the ledger write. Nothing here can dispatch
// another search. Account secrets, headers, prompts and model/client objects
// are deliberately absent. The original rates and order survive config edits.
type escrowBillingBatch struct {
	ScriptID, UserID, AccessTokenID           int32
	RequestID                                 string
	SessionID, MultiplierMicros               int64
	Unknown, UsedDefaultAccount, DeepThinking bool
	AIRoute, ClientIP                         string
	Lines                                     []escrowBillingLine
}

type escrowBillingLine struct {
	Provider, ModelName, Snapshot                             string
	Amount                                                    float64
	InputTokens, CachedInputTokens, OutputTokens, TotalTokens int64
}

func encodeEscrowBatch(ctx searchBillingContext, sessionID int64, charges []searchBillingCharge) (string, error) {
	if !ctx.escrowWorkTracked || ctx.ScriptBilling.mode != entity.ScriptBillingModeEscrow || ctx.ScriptID <= 0 ||
		ctx.UserID <= 0 || ctx.AccessTokenID <= 0 || ctx.RequestID == "" || sessionID <= 0 || ctx.ScriptBilling.multiplierMicros <= 0 {
		return "", service.ErrScriptEscrowInvalid
	}
	b := escrowBillingBatch{
		ScriptID: ctx.ScriptID, UserID: ctx.UserID, AccessTokenID: ctx.AccessTokenID, RequestID: ctx.RequestID,
		SessionID: sessionID, MultiplierMicros: ctx.ScriptBilling.multiplierMicros, Unknown: ctx.escrowWorkUncertain,
		UsedDefaultAccount: ctx.UsedDefaultAccount, DeepThinking: ctx.DeepThinking, AIRoute: ctx.AIRoute, ClientIP: ctx.ClientIP,
		Lines: make([]escrowBillingLine, 0, len(charges)),
	}
	for _, c := range charges {
		b.Lines = append(b.Lines, escrowBillingLine{Provider: c.Provider, ModelName: c.ModelName, Snapshot: c.Snapshot, Amount: c.Amount,
			InputTokens: c.InputTokens, CachedInputTokens: c.CachedInputTokens, OutputTokens: c.OutputTokens, TotalTokens: c.TotalTokens})
	}
	data, err := json.Marshal(b)
	if err != nil {
		return "", service.ErrScriptEscrowInvalid
	}
	sum := sha256.Sum256(data)
	return "v1:" + hex.EncodeToString(sum[:]) + ":" + string(data), nil
}

func decodeEscrowBatch(w entity.ScriptEscrowWork) (searchBillingContext, []searchBillingCharge, error) {
	var b escrowBillingBatch
	version, rest, ok := strings.Cut(w.RetryPayload, ":")
	check, body, found := strings.Cut(rest, ":")
	sum := sha256.Sum256([]byte(body))
	if !ok || !found || version != "v1" || check != hex.EncodeToString(sum[:]) || json.Unmarshal([]byte(body), &b) != nil ||
		b.RequestID != w.RequestID || b.ScriptID != w.ScriptID || b.SessionID != w.SessionID || b.Lines == nil || w.NextAttemptAt == nil ||
		b.UserID <= 0 || b.AccessTokenID <= 0 || b.MultiplierMicros <= 0 || w.RetryCount < 0 {
		return searchBillingContext{}, nil, errSearchBillingRetryConflict
	}
	ctx := searchBillingContext{UserID: b.UserID, AccessTokenID: b.AccessTokenID, ScriptID: w.ScriptID, RequestID: w.RequestID,
		escrowWorkTracked: true, escrowWorkUncertain: b.Unknown, UsedDefaultAccount: b.UsedDefaultAccount, DeepThinking: b.DeepThinking,
		AIRoute: b.AIRoute, ClientIP: b.ClientIP, ScriptBilling: searchScriptBillingPolicy{mode: entity.ScriptBillingModeEscrow, multiplierMicros: b.MultiplierMicros}}
	charges := make([]searchBillingCharge, 0, len(b.Lines))
	for _, line := range b.Lines {
		charges = append(charges, searchBillingCharge{Provider: line.Provider, ModelName: line.ModelName, Snapshot: line.Snapshot,
			Amount: line.Amount, InputTokens: line.InputTokens, CachedInputTokens: line.CachedInputTokens, OutputTokens: line.OutputTokens, TotalTokens: line.TotalTokens})
	}
	return ctx, charges, nil
}

func escrowWorkQuery(db *gorm.DB, ctx searchBillingContext) *gorm.DB {
	return db.Session(&gorm.Session{NewDB: true}).Model(&entity.ScriptEscrowWork{}).
		Where("script_id = ? AND request_id = ?", ctx.ScriptID, ctx.RequestID)
}

// Commit the batch before attempting the debit. It is still recoverable if the
// process stops in the next transaction or after a lost commit acknowledgement.
func stageEscrowBatch(db *gorm.DB, ctx searchBillingContext, charges []searchBillingCharge) error {
	var w entity.ScriptEscrowWork
	if err := escrowWorkQuery(db, ctx).Take(&w).Error; err != nil {
		return err
	}
	if w.DoneAt != nil {
		// The idempotent ledger check still runs.
		return nil
	}
	payload, err := encodeEscrowBatch(ctx, w.SessionID, charges)
	if err != nil {
		return err
	}
	if w.State == entity.EscrowWorkRetry && w.RetryPayload == payload {
		return nil
	}
	if w.State != entity.EscrowWorkRunning {
		return errSearchBillingRetryConflict
	}
	change := escrowWorkQuery(db, ctx).Where("session_id = ? AND done_at IS NULL AND state = ?", w.SessionID, entity.EscrowWorkRunning).
		UpdateColumns(map[string]any{"state": entity.EscrowWorkRetry, "retry_payload": payload, "next_attempt_at": time.Now().Add(searchBillingRetryAttemptLimit)})
	if change.Error != nil {
		return change.Error
	}
	if change.RowsAffected != 1 {
		return errSearchBillingRetryConflict
	}
	return nil
}

// Called with the key and wallet locked in the normal billing transaction.
// The lease may have ended since admission. Its identity must still match.
func lockEscrowBatch(tx *gorm.DB, ctx searchBillingContext, original []searchBillingCharge) (bool, error) {
	var w entity.ScriptEscrowWork
	if err := escrowWorkQuery(tx, ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&w).Error; err != nil {
		return false, err
	}
	if w.DoneAt != nil {
		return true, nil
	}
	switch w.State {
	case entity.EscrowWorkRetry:
		payload, err := encodeEscrowBatch(ctx, w.SessionID, original)
		if err != nil || w.RetryPayload != payload {
			return false, errSearchBillingRetryConflict
		}
	case entity.EscrowWorkRunning:
		// A direct transactional write may be the first and only attempt.
		if w.RetryPayload != "" || w.NextAttemptAt != nil {
			return false, errSearchBillingRetryConflict
		}
	default:
		return false, errSearchBillingRetryConflict
	}
	var n int64
	err := tx.Table("script_run_sessions AS r").Joins("JOIN user_scripts AS s ON s.id = r.script_id AND s.user_id = r.user_id AND s.access_token_id = r.access_token_id").
		Where("r.id = ? AND r.script_id = ? AND r.user_id = ? AND r.access_token_id = ? AND s.billing_mode = ? AND s.deleted_at IS NULL",
			w.SessionID, ctx.ScriptID, ctx.UserID, ctx.AccessTokenID, entity.ScriptBillingModeEscrow).Count(&n).Error
	if err != nil {
		return false, err
	}
	if n != 1 {
		return false, errSearchBillingRetryConflict
	}
	return false, nil
}

func persistBillingAttempt(db *gorm.DB, ctx searchBillingContext, charges []searchBillingCharge) error {
	if ctx.escrowWorkTracked {
		if err := stageEscrowBatch(db, ctx, charges); err != nil {
			return err
		}
	}
	return persistSearchBillingRecordsWithDB(db, ctx, charges)
}

// A failed update cannot advance done_at or destroy a committed receipt.
// If even the initial staging write failed, make a separate bounded attempt
// with a fresh context. The live queue can retry while the DB is unreachable.
func retainEscrowFailure(db *gorm.DB, ctx searchBillingContext, charges []searchBillingCharge, err error, attempts int) {
	if db == nil || !ctx.escrowWorkTracked {
		return
	}
	if !retryableSearchBillingPersistenceError(err) && !errors.Is(err, context.Canceled) {
		recordEscrowReview(db, ctx, escrowFailureState(err))
		return
	}
	c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	fresh := withDatabasePriority(db, c, dbqueue.PriorityHigh)
	e := stageEscrowBatch(fresh, ctx, charges)
	if e == nil {
		e = escrowWorkQuery(fresh, ctx).Where("done_at IS NULL AND state = ? AND retry_count < ?", entity.EscrowWorkRetry, attempts).
			UpdateColumns(map[string]any{"retry_count": attempts, "next_attempt_at": time.Now().Add(searchBillingRetryBackoff(attempts))}).Error
	}
	if e != nil {
		logger.SysWarn("脚本结算重试进度未能确认，保留原工单和冻结金")
	}
}

func (q *searchBillingRetryQueue) recoverEscrowBatches(ctx context.Context, db *gorm.DB, now time.Time) error {
	limited, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	fresh := withDatabasePriority(db, limited, dbqueue.PriorityLow)
	var rows []entity.ScriptEscrowWork
	if err := fresh.Where("state = ? AND done_at IS NULL AND (next_attempt_at IS NULL OR next_attempt_at <= ?)", entity.EscrowWorkRetry, now).
		Order("next_attempt_at, script_id, request_id").Limit(32).Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		billing, charges, err := decodeEscrowBatch(row)
		if err != nil {
			if err = service.MarkEscrowWorkReviewInTx(fresh, row.ScriptID, row.RequestID, entity.EscrowWorkConflict); err != nil {
				return err
			}
			continue
		}
		q.enqueue(&searchBillingRetryJob{db: db, ctx: billing, charges: charges, attempts: row.RetryCount, nextAttemptAt: now})
	}
	return nil
}
