package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	scriptEscrowAdminFreeze   = "admin_freeze"
	scriptEscrowAdminRelease  = "admin_release"
	adminScriptEscrowTransfer = "admin-script-escrow-transfer"
)

var (
	adminScriptEscrowAmount = regexp.MustCompile(`^[0-9]{1,12}(\.[0-9]{1,6})?$`)
	scriptEscrowHash        = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

type AdminUserScriptEscrow struct {
	ScriptID   int32  `json:"scriptId"`
	Name       string `json:"name"`
	Balance    string `json:"balance"`
	Revision   int64  `json:"revision"`
	Modifiable bool   `json:"modifiable"`
}

type AdminScriptEscrowTransferInput struct {
	Direction string `json:"direction"`
	Amount    string `json:"amount"`
	Revision  int64  `json:"revision"`
	Reason    string `json:"reason"`
	ClientIP  string `json:"-"`
}

type AdminScriptEscrowTransferResult struct {
	ScriptID int32  `json:"scriptId"`
	Balance  string `json:"balance"`
	Revision int64  `json:"revision"`
}

// The picker deliberately does not expose script instructions, access keys or
// the wallet of a different target. An eligibility hint is always rechecked
// under the script lock before money moves.
func ListAdminUserScriptEscrowsWithDB(db *gorm.DB, operator entity.User, ownerID int32) ([]AdminUserScriptEscrow, error) {
	if operator.ID <= 0 || !isAdminUser(operator) {
		return nil, ErrScriptForbidden
	}
	if db == nil || ownerID <= 0 {
		return nil, ErrScriptEscrowInvalid
	}
	db = db.Session(&gorm.Session{NewDB: true})
	var user entity.User
	if err := db.Select("id").Take(&user, ownerID).Error; err != nil {
		return nil, err
	}
	var rows []struct {
		ScriptID          int32
		Name              string
		AccessTokenID     int32
		AvailableMicros   int64
		Revision          int64
		EscrowWorkTracked bool
		EscrowClosingAt   *time.Time
	}
	if err := db.Table("user_scripts AS s").Select("s.id AS script_id, s.name, s.access_token_id, e.available_micros, e.revision, s.escrow_work_tracked, s.escrow_closing_at").
		Joins("JOIN script_escrows AS e ON e.script_id = s.id AND e.user_id = s.user_id").
		Where("s.user_id = ? AND s.billing_mode = ? AND s.deleted_at IS NULL", ownerID, entity.ScriptBillingModeEscrow).
		Order("s.id DESC").Scan(&rows).Error; err != nil {
		return nil, err
	}
	items := make([]AdminUserScriptEscrow, 0, len(rows))
	for _, row := range rows {
		if row.AvailableMicros < 0 || row.AvailableMicros > maxScriptEscrowMicros || row.Revision < 1 {
			return nil, ErrScriptEscrowConflict
		}
		items = append(items, AdminUserScriptEscrow{
			ScriptID: row.ScriptID, Name: row.Name, Balance: formatScriptEscrowMicros(row.AvailableMicros), Revision: row.Revision,
			Modifiable: row.EscrowWorkTracked && row.EscrowClosingAt == nil && row.Revision < math.MaxInt64,
		})
	}
	// Bound IN lists without a query per script, including on SQLite.
	now := time.Now()
	const batch = 128
	for start := 0; start < len(rows); start += batch {
		end := min(start+batch, len(rows))
		ids, tokens := make([]int32, 0, end-start), make(map[int32]int32, end-start)
		for i := start; i < end; i++ {
			if items[i].Modifiable {
				ids = append(ids, rows[i].ScriptID)
				tokens[rows[i].ScriptID] = rows[i].AccessTokenID
			}
		}
		if len(ids) == 0 {
			continue
		}
		var sessions []entity.ScriptRunSession
		if err := db.Model(&entity.ScriptRunSession{}).Select("script_id, access_token_id, expires_at, source_zone_hash, lease_slot, last_heartbeat_at").
			Where("script_id IN ? AND user_id = ? AND revoked_at IS NULL AND expires_at > ?", ids, ownerID, now).Find(&sessions).Error; err != nil {
			return nil, err
		}
		for _, session := range sessions {
			if tokens[session.ScriptID] == session.AccessTokenID && ScriptRunSessionUsableAt(session, now) {
				delete(tokens, session.ScriptID)
			}
		}
		var pending []int32
		if err := db.Model(&entity.ScriptEscrowWork{}).Where("script_id IN ? AND done_at IS NULL", ids).Distinct().Pluck("script_id", &pending).Error; err != nil {
			return nil, err
		}
		for _, scriptID := range pending {
			delete(tokens, scriptID)
		}
		for i := start; i < end; i++ {
			_, items[i].Modifiable = tokens[items[i].ScriptID]
		}
	}
	return items, nil
}

func TransferAdminScriptEscrowWithDB(db *gorm.DB, operator entity.User, ownerID, scriptID int32, input AdminScriptEscrowTransferInput, key string) (AdminScriptEscrowTransferResult, error) {
	var result AdminScriptEscrowTransferResult
	if operator.ID <= 0 || !isAdminUser(operator) {
		return result, ErrScriptForbidden
	}
	if key == "" || key != strings.TrimSpace(key) || len(key) > 128 {
		return result, ErrIdempotencyKeyInvalid
	}
	if db == nil || ownerID <= 0 || scriptID <= 0 || input.Revision <= 0 || input.Revision == math.MaxInt64 || !adminScriptEscrowAmount.MatchString(input.Amount) {
		return result, ErrScriptEscrowInvalid
	}
	input.Reason = strings.TrimSpace(input.Reason)
	if input.Reason == "" || utf8.RuneCountInString(input.Reason) > 240 || strings.ContainsFunc(input.Reason, unicode.IsControl) {
		return result, ErrScriptEscrowInvalid
	}
	amount, err := parseScriptEscrowMicros(input.Amount)
	if err != nil || amount <= 0 {
		return result, ErrScriptEscrowInvalid
	}
	input.Amount = formatScriptEscrowMicros(amount)
	var kind string
	switch input.Direction {
	case "freeze":
		kind = scriptEscrowAdminFreeze
	case "release":
		kind = scriptEscrowAdminRelease
	default:
		return result, ErrScriptEscrowInvalid
	}
	payload, err := json.Marshal(struct {
		OwnerID  int32 `json:"ownerId"`
		ScriptID int32 `json:"scriptId"`
		AdminScriptEscrowTransferInput
	}{ownerID, scriptID, input})
	if err != nil {
		return result, err
	}
	operatorScope := fmt.Sprintf("user:%d", operator.ID)
	operationHash := hashScriptSecret(adminScriptEscrowTransfer + ":" + operatorScope + ":" + key)
	err = db.Session(&gorm.Session{NewDB: true}).Transaction(func(tx *gorm.DB) error {
		// Serialize on the script before the idempotency snapshot, matching the
		// runtime/close lock order. A completed transfer remains replayable after
		// close; only a new request must match the current script state.
		var script entity.UserScript
		err := tx.Session(&gorm.Session{NewDB: true}).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND user_id = ?", scriptID, ownerID).Take(&script).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrScriptNotFound
		}
		if err != nil {
			return err
		}
		claimed, fresh, err := ClaimIdempotencyWithDB(tx, operatorScope, adminScriptEscrowTransfer, key, payload)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrIdempotencyPending
		}
		if err != nil {
			return err
		}
		if !fresh {
			if claimed.Status != IdempotencyStatusSucceeded {
				return ErrIdempotencyPending
			}
			if err := json.Unmarshal([]byte(claimed.ResponseJSON), &result); err != nil {
				return err
			}
			balance, err := parseScriptEscrowMicros(result.Balance)
			if err != nil || balance < 0 || result.Balance != formatScriptEscrowMicros(balance) || result.ScriptID != scriptID || result.Revision != input.Revision+1 {
				return ErrScriptEscrowConflict
			}
			return nil
		}
		if script.DeletedAt != nil || script.BillingMode != entity.ScriptBillingModeEscrow {
			return ErrScriptNotFound
		}
		if !script.EscrowWorkTracked || script.EscrowClosingAt != nil {
			return ErrScriptEscrowConflict
		}
		active, err := activeScriptCloseSessionInTx(tx, script, time.Now())
		if err != nil {
			return err
		}
		if active != 0 {
			return ErrScriptEscrowConflict
		}
		wallet, row, err := lockScriptEscrowAndWallet(tx, scriptID, ownerID)
		if err != nil {
			return err
		}
		if row.Revision != input.Revision {
			return ErrScriptEscrowConflict
		}
		// The canonical movement key survives expiry of the HTTP replay cache.
		var previous entity.ScriptEscrowEntry
		err = tx.Session(&gorm.Session{NewDB: true}).Select("id").Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("script_id = ? AND operation_hash = ?", scriptID, operationHash).Take(&previous).Error
		if err == nil {
			return ErrIdempotencyConflict
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		// Start/close take the script lock; settlement locks wallet/escrow
		// before updating admitted work. Use the latter order for this read.
		var work entity.ScriptEscrowWork
		err = tx.Session(&gorm.Session{NewDB: true}).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("script_id = ? AND done_at IS NULL", scriptID).Take(&work).Error
		if err == nil {
			return ErrScriptEscrowConflict
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err := checkAdminScriptEscrowJournal(tx, script, row); err != nil {
			return err
		}
		entry := entity.ScriptEscrowEntry{OperationHash: operationHash, Kind: kind, AmountMicros: amount, EscrowBeforeMicros: row.AvailableMicros}
		if kind == scriptEscrowAdminFreeze {
			if !wallet.enabled || wallet.micros < amount || row.AvailableMicros > maxScriptEscrowMicros-amount {
				return ErrScriptEscrowInsufficient
			}
			entry.EscrowAfterMicros, entry.WalletAfterMicros = row.AvailableMicros+amount, wallet.micros-amount
		} else {
			if row.AvailableMicros < amount || wallet.micros > maxScriptEscrowMicros-amount {
				return ErrScriptEscrowInsufficient
			}
			entry.EscrowAfterMicros, entry.WalletAfterMicros = row.AvailableMicros-amount, wallet.micros+amount
		}
		movement, err := storeScriptEscrowMovement(tx, row, wallet, entry, true)
		if err != nil {
			return err
		}
		result = AdminScriptEscrowTransferResult{ScriptID: scriptID, Balance: formatScriptEscrowMicros(movement.EscrowAfterMicros), Revision: row.Revision + 1}
		before, _ := json.Marshal(map[string]any{"scriptId": scriptID, "ownerId": ownerID, "revision": row.Revision,
			"principal": formatScriptEscrowMicros(movement.WalletBeforeMicros), "escrow": formatScriptEscrowMicros(movement.EscrowBeforeMicros)})
		after, _ := json.Marshal(map[string]any{"scriptId": scriptID, "ownerId": ownerID, "revision": result.Revision,
			"principal": formatScriptEscrowMicros(movement.WalletAfterMicros), "escrow": result.Balance, "direction": input.Direction,
			"amount": input.Amount, "reason": input.Reason, "operationHash": operationHash})
		if err := createBalanceAuditLog(tx, operator, "script_escrow", fmt.Sprintf("管理员调整用户 %d 脚本 %d 的冻结金额：%s → %s", ownerID, scriptID,
			formatScriptEscrowMicros(movement.EscrowBeforeMicros), result.Balance), input.ClientIP, string(before), string(after)); err != nil {
			return err
		}
		response, err := json.Marshal(result)
		if err != nil {
			return err
		}
		return CompleteIdempotencyWithDB(tx, claimed.ID, 200, response)
	})
	if err != nil {
		return AdminScriptEscrowTransferResult{}, err
	}
	return result, nil
}

func checkAdminScriptEscrowJournal(tx *gorm.DB, script entity.UserScript, row entity.ScriptEscrow) error {
	hasRun, err := scriptCloseHasRunInTx(tx, script.ID)
	if err != nil {
		return err
	}
	if !hasRun {
		released, err := verifyNeverRunScriptEscrowJournal(tx, script, row)
		if err != nil {
			return err
		}
		if released != nil {
			return ErrScriptEscrowConflict
		}
		return nil
	}
	var last entity.ScriptEscrowEntry
	err = tx.Session(&gorm.Session{NewDB: true}).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("script_id = ?", script.ID).Order("id DESC").Take(&last).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrScriptEscrowConflict
	}
	if err != nil {
		return err
	}
	if last.UserID != script.UserID || last.EscrowAfterMicros != row.AvailableMicros {
		return ErrScriptEscrowConflict
	}
	switch last.Kind {
	case scriptEscrowFreeze, scriptEscrowTopUp, scriptEscrowSettle, scriptEscrowAdminFreeze, scriptEscrowAdminRelease:
		return nil
	default:
		return ErrScriptEscrowConflict
	}
}

// No run means only the canonical initial freeze, explicit administrator
// transfers on a tracked script and one terminal release are admissible.
// Reject unknown receipts, inconsistent revisions and wallet/escrow deltas.
// A user's wallet may otherwise have changed between these movements.
func verifyNeverRunScriptEscrowJournal(tx *gorm.DB, script entity.UserScript, row entity.ScriptEscrow) (*entity.ScriptEscrowEntry, error) {
	var entries []entity.ScriptEscrowEntry
	if err := tx.Session(&gorm.Session{NewDB: true}).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("script_id = ?", script.ID).Order("id ASC").Find(&entries).Error; err != nil {
		return nil, err
	}
	if int64(len(entries)) != row.Revision || len(entries) == 0 {
		return nil, ErrScriptEscrowClosePending
	}
	freeze := entries[0]
	freezeHash := hashScriptSecret(scriptEscrowFreeze)
	releaseHash := hashScriptSecret(scriptEscrowRelease)
	if freeze.UserID != script.UserID || freeze.Kind != scriptEscrowFreeze || freeze.OperationHash != freezeHash ||
		freeze.AmountMicros <= 0 || freeze.AmountMicros > maxScriptEscrowMicros ||
		freeze.EscrowBeforeMicros != 0 || freeze.EscrowAfterMicros != freeze.AmountMicros ||
		freeze.WalletAfterMicros < 0 || freeze.WalletAfterMicros > maxScriptEscrowMicros ||
		freeze.WalletBeforeMicros < 0 || freeze.WalletBeforeMicros > maxScriptEscrowMicros ||
		freeze.WalletBeforeMicros-freeze.WalletAfterMicros != freeze.AmountMicros {
		return nil, ErrScriptEscrowClosePending
	}
	held := freeze.EscrowAfterMicros
	var release *entity.ScriptEscrowEntry
	for i := 1; i < len(entries); i++ {
		entry := &entries[i]
		if entry.UserID != script.UserID || entry.EscrowBeforeMicros != held || entry.EscrowAfterMicros < 0 || entry.EscrowAfterMicros > maxScriptEscrowMicros ||
			entry.WalletBeforeMicros < -maxScriptEscrowMicros || entry.WalletBeforeMicros > maxScriptEscrowMicros ||
			entry.WalletAfterMicros < -maxScriptEscrowMicros || entry.WalletAfterMicros > maxScriptEscrowMicros {
			return nil, ErrScriptEscrowClosePending
		}
		if entry.Kind == scriptEscrowRelease {
			if i != len(entries)-1 || entry.OperationHash != releaseHash || entry.AmountMicros != held || entry.EscrowAfterMicros != 0 ||
				entry.WalletAfterMicros-entry.WalletBeforeMicros != held {
				return nil, ErrScriptEscrowClosePending
			}
			release = entry
		} else {
			if !script.EscrowWorkTracked || !scriptEscrowHash.MatchString(entry.OperationHash) || entry.OperationHash == releaseHash || entry.OperationHash == freezeHash ||
				entry.AmountMicros <= 0 || entry.AmountMicros > maxScriptEscrowMicros {
				return nil, ErrScriptEscrowClosePending
			}
			switch entry.Kind {
			case scriptEscrowAdminFreeze:
				if entry.WalletAfterMicros < 0 || entry.WalletBeforeMicros-entry.WalletAfterMicros != entry.AmountMicros ||
					entry.EscrowAfterMicros-held != entry.AmountMicros {
					return nil, ErrScriptEscrowClosePending
				}
			case scriptEscrowAdminRelease:
				if entry.WalletAfterMicros-entry.WalletBeforeMicros != entry.AmountMicros || held-entry.EscrowAfterMicros != entry.AmountMicros {
					return nil, ErrScriptEscrowClosePending
				}
			default:
				return nil, ErrScriptEscrowClosePending
			}
		}
		held = entry.EscrowAfterMicros
	}
	if held != row.AvailableMicros {
		return nil, ErrScriptEscrowClosePending
	}
	return release, nil
}
