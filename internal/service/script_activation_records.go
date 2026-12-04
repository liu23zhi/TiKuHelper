package service

import (
	"errors"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	ScriptActivationActionUse    = "use"
	ScriptActivationActionDelete = "delete"
)

var ErrScriptActivationRecordAction = errors.New("激活码记录类型无效")

type ScriptActivationRecordItem struct {
	entity.ScriptActivationRecord
	ID int32 `json:"id"`
}

type ScriptActivationRecordList struct {
	Records  []ScriptActivationRecordItem `json:"records"`
	Total    int64                        `json:"total"`
	Page     int                          `json:"page"`
	PageSize int                          `json:"pageSize"`
}

func ListScriptActivationRecordsWithDB(db *gorm.DB, userID int32, action string, page, pageSize int) (ScriptActivationRecordList, error) {
	if db == nil || userID <= 0 {
		return ScriptActivationRecordList{}, ErrScriptForbidden
	}
	// Include verifiable legacy bindings/deletions, without assigning them a
	// restoration that never happened. Recorded actions supersede projections.
	var timestamp, restored string
	switch action {
	case ScriptActivationActionUse:
		timestamp, restored = "e.script_bound_at", "NULL"
	case ScriptActivationActionDelete:
		timestamp, restored = "s.deleted_at", "0"
	default:
		return ScriptActivationRecordList{}, ErrScriptActivationRecordAction
	}
	if page <= 0 || page > 1_000_000 {
		page = 1
	}
	if pageSize <= 0 {
		pageSize = 10
	}
	if pageSize > 50 {
		pageSize = 50
	}
	result := ScriptActivationRecordList{Records: make([]ScriptActivationRecordItem, 0, pageSize), Page: page, PageSize: pageSize}
	fresh := db.Session(&gorm.Session{NewDB: true})
	history := fresh.Raw(`
		SELECT script_id, action, entitlement_id, script_name, created_at, restored
		FROM script_activation_records WHERE user_id = ? AND action = ?
		UNION ALL
		SELECT e.script_id, ?, e.id, s.name, `+timestamp+`, `+restored+`
		FROM script_activation_entitlements e JOIN user_scripts s ON s.id = e.script_id
		WHERE s.user_id = ? AND COALESCE(e.redeemer_id, e.user_id) = ? AND e.redeemed_at IS NOT NULL
		  AND `+timestamp+` IS NOT NULL
		  AND NOT EXISTS (SELECT 1 FROM script_activation_records r WHERE r.script_id = e.script_id AND r.action = ?)
	`, userID, action, action, userID, userID, action)
	query := func() *gorm.DB { return fresh.Table("(?) AS activation_history", history) }
	if err := query().Count(&result.Total).Error; err != nil {
		return ScriptActivationRecordList{}, err
	}
	if err := query().Order("created_at DESC, script_id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Scan(&result.Records).Error; err != nil {
		return ScriptActivationRecordList{}, err
	}
	for i := range result.Records {
		result.Records[i].ID = result.Records[i].ScriptID
	}
	return result, nil
}

// recordScriptActivationDeletionInTx runs under the script lock, which also
// serializes successful redemption of the runtime ticket against deletion.
func recordScriptActivationDeletionInTx(tx *gorm.DB, script entity.UserScript, now time.Time) error {
	// Determine the source, then lock admin code (if any) before the
	// entitlement, matching claim and bind. The script lock pins the binding.
	var source entity.ScriptActivationEntitlement
	err := tx.Select("id", "purchase_price").Scopes(scriptActivationRedeemedBy(script.UserID)).
		Where("script_id = ? AND redeemed_at IS NOT NULL", script.ID).Take(&source).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	var adminCode entity.AdminScriptActivationCode
	if source.PurchasePrice == 0 {
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("used_entitlement_id = ? AND used_script_id = ? AND used_by = ? AND status = ?",
				source.ID, script.ID, script.UserID, entity.ScriptActivationCodeStatusUsed).Take(&adminCode).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
	}
	var grant entity.ScriptActivationEntitlement
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Scopes(scriptActivationRedeemedBy(script.UserID)).
		Where("id = ? AND script_id = ? AND redeemed_at IS NOT NULL", source.ID, script.ID).Take(&grant).Error; err != nil {
		return err
	}

	// Snapshot an older binding before restoring it erases its link. Never
	// overwrite a newer-version use record, which stores the name at binding.
	record := entity.ScriptActivationRecord{
		ScriptID: script.ID, UserID: script.UserID, EntitlementID: grant.ID, ScriptName: script.Name,
	}
	if grant.ScriptBoundAt != nil {
		record.Action, record.CreatedAt = ScriptActivationActionUse, *grant.ScriptBoundAt
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&record).Error; err != nil {
			return err
		}
	}
	reusableSource := grant.PurchasePrice > 0 ||
		(adminCode.ID != 0 && (adminCode.ExpiresAt == nil || adminCode.ExpiresAt.After(now)))
	// Temporary exchange/activation tickets may be pruned. The grant is the
	// durable consumption receipt; partial markers must also block reuse.
	restored := reusableSource && grant.ActivationTicketID == nil && grant.RunSessionID == nil && grant.RunConsumedAt == nil
	if restored {
		updated := tx.Model(&entity.ScriptActivationEntitlement{}).
			Where("id = ? AND script_id = ? AND activation_ticket_id IS NULL AND run_session_id IS NULL AND run_consumed_at IS NULL", grant.ID, script.ID).
			Updates(map[string]any{"script_id": nil, "script_bound_at": nil, "redeemer_id": nil, "redeemed_at": nil, "redeem_expires_at": nil})
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return ErrScriptActivationEntitlementUnavailable
		}
		if adminCode.ID != 0 {
			if err := tx.Model(&adminCode).Updates(map[string]any{
				"status": entity.ScriptActivationCodeStatusUnused, "used_at": nil, "used_by": nil,
				"used_script_id": nil, "used_entitlement_id": nil,
			}).Error; err != nil {
				return err
			}
		}
	}
	record.Action, record.CreatedAt, record.Restored = ScriptActivationActionDelete, now, &restored
	return tx.Create(&record).Error
}
