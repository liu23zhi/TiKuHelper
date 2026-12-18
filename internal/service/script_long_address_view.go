package service

import (
	"errors"
	"fmt"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

// ScriptLongAddressView describes the saved full authorization schedule.
// It does not establish whether a client can start or identify the owner.
type ScriptLongAddressView struct {
	MaskedIdentity      string  `json:"maskedIdentity"`
	Enabled             bool    `json:"enabled"`
	AuthorizationStatus string  `json:"authorizationStatus"`
	ExpiresAt           *string `json:"expiresAt"`
}

// ReadScriptLongAddressWithDB reads one account-scoped row. Do not load
// credentials, commands or addresses just to display the saved status.
func ReadScriptLongAddressWithDB(db *gorm.DB, operator entity.User, id int32, linkID string) (ScriptLongAddressView, error) {
	var result ScriptLongAddressView
	if operator.ID <= 0 || id <= 0 || !validLongAddressID(linkID) {
		return result, ErrScriptNotFound
	}
	q := db.Session(&gorm.Session{NewDB: true}).
		Select("id", "enabled", "escrow_closing_at", "launcher_disabled", "launcher_needs_replacement", "launcher_starts_at",
			"launcher_expires_at", "launcher_windows", "launcher_max_uses", "launcher_used_count").
		Where("id = ? AND long_address_id = ? AND deleted_at IS NULL", id, linkID)
	if !isAdminUser(operator) {
		q = q.Where("user_id = ?", operator.ID)
	}
	var script entity.UserScript
	if err := q.Take(&script).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return result, ErrScriptNotFound
		}
		return result, err
	}
	now := time.Now()
	status, windows := storedScriptAuthorizationStatus(script, false, now)
	return ScriptLongAddressView{
		MaskedIdentity:      fmt.Sprintf("****%03d", script.ID%1000),
		Enabled:             script.Enabled,
		AuthorizationStatus: status,
		ExpiresAt:           scriptAuthorizationDisplayExpiry(script.LauncherExpiresAt, windows, now),
	}, nil
}
