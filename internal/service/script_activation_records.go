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
		timestamp, restored = "s.deleted_at", "FALSE"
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
	sql := `
		SELECT script_id, action, entitlement_id, script_name, created_at, restored
		FROM script_activation_records WHERE user_id = ? AND action = ?
		UNION ALL
		SELECT e.script_id, ?, e.id, s.name, ` + timestamp + `, ` + restored + `
		FROM script_activation_entitlements e JOIN user_scripts s ON s.id = e.script_id
		WHERE s.user_id = ? AND COALESCE(e.redeemer_id, e.user_id) = ? AND e.redeemed_at IS NOT NULL
		  AND ` + timestamp + ` IS NOT NULL
		  AND NOT EXISTS (SELECT 1 FROM script_activation_records r WHERE r.script_id = s.id AND r.action = ? AND r.entitlement_id = e.id)
	`
	args := []any{userID, action, action, userID, userID, action}
	if action == ScriptActivationActionUse {
		// Keep the two script ID joins independently indexable. A spent binding
		// is a use event, never a deletion of the still-live script.
		sql += `
			UNION ALL
			SELECT e.archived_script_id, ?, e.id, e.archived_script_name, e.script_bound_at, NULL
			FROM script_activation_entitlements e JOIN user_scripts s ON s.id = e.archived_script_id
			WHERE s.user_id = ? AND COALESCE(e.redeemer_id, e.user_id) = ? AND e.redeemed_at IS NOT NULL
			  AND e.script_id IS NULL AND e.script_bound_at IS NOT NULL
			  AND NOT EXISTS (SELECT 1 FROM script_activation_records r WHERE r.script_id = s.id AND r.action = ? AND r.entitlement_id = e.id)
		`
		args = append(args, action, userID, userID, action)
	}
	history := fresh.Raw(sql, args...)
	query := func() *gorm.DB { return fresh.Table("(?) AS activation_history", history) }
	if err := query().Count(&result.Total).Error; err != nil {
		return ScriptActivationRecordList{}, err
	}
	if err := query().Order("created_at DESC, script_id DESC, entitlement_id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Scan(&result.Records).Error; err != nil {
		return ScriptActivationRecordList{}, err
	}
	for i := range result.Records {
		result.Records[i].ID = result.Records[i].ScriptID
	}
	return result, nil
}

// The caller locks the script and owner, and must roll back both the archive
// and the new binding or escrow freeze if any part of renewal fails.
func archiveConsumedScriptEntitlementInTx(tx *gorm.DB, script entity.UserScript) error {
	if tx == nil || tx.Statement == nil || script.ID <= 0 || script.UserID <= 0 || script.BillingMode != entity.ScriptBillingModeActivation {
		return ErrScriptActivationEntitlementUnavailable
	}
	if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok {
		return ErrScriptActivationEntitlementUnavailable
	}
	var grant entity.ScriptActivationEntitlement
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Scopes(scriptActivationRedeemedBy(script.UserID)).
		Where("script_id = ? AND archived_script_id IS NULL AND redeemed_at IS NOT NULL", script.ID).Take(&grant).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrScriptActivationEntitlementUnavailable
	}
	if err != nil {
		return err
	}
	if grant.ActivationTicketID == nil || *grant.ActivationTicketID <= 0 || grant.RunSessionID == nil || *grant.RunSessionID <= 0 ||
		grant.RunConsumedAt == nil || grant.RunConsumedAt.IsZero() {
		return ErrScriptActivationEntitlementUnavailable
	}

	// Older bindings may predate the use log. Preserve its original name when
	// present, otherwise keep the same name as the legacy list projection.
	var use entity.ScriptActivationRecord
	err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("script_id = ? AND action = ?", script.ID, ScriptActivationActionUse).Take(&use).Error
	name := script.Name
	if err == nil {
		if use.UserID != script.UserID || use.EntitlementID != grant.ID {
			return ErrScriptActivationEntitlementUnavailable
		}
		name = use.ScriptName
		if grant.ScriptBoundAt == nil {
			grant.ScriptBoundAt = &use.CreatedAt
		}
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	updated := tx.Model(&entity.ScriptActivationEntitlement{}).Scopes(scriptActivationRedeemedBy(script.UserID)).
		Where("id = ? AND script_id = ? AND archived_script_id IS NULL", grant.ID, script.ID).
		Where("activation_ticket_id = ? AND run_session_id = ? AND run_consumed_at IS NOT NULL", *grant.ActivationTicketID, *grant.RunSessionID).
		Updates(map[string]any{
			"archived_script_id": script.ID, "archived_script_name": name,
			"script_id": nil, "script_bound_at": grant.ScriptBoundAt,
		})
	if updated.Error != nil {
		return updated.Error
	}
	if updated.RowsAffected != 1 {
		return ErrScriptActivationEntitlementUnavailable
	}
	if use.ScriptID == 0 {
		return nil
	}
	// Release only this grant's (script_id, action) slot for the new use row.
	deleted := tx.Where("script_id = ? AND action = ? AND entitlement_id = ? AND user_id = ?",
		script.ID, ScriptActivationActionUse, grant.ID, script.UserID).Delete(&entity.ScriptActivationRecord{})
	if deleted.Error != nil {
		return deleted.Error
	}
	if deleted.RowsAffected != 1 {
		return ErrScriptActivationEntitlementUnavailable
	}
	return nil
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
	restored := reusableSource && !scriptActivationSpent(grant)
	if restored {
		updated := tx.Model(&entity.ScriptActivationEntitlement{}).Scopes(unspentScriptActivation).
			Where("id = ? AND script_id = ?", grant.ID, script.ID).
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
