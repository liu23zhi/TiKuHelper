package service

import (
	"errors"
	"strings"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrScriptRenewalBusy            = errors.New("原客户端仍在线，请先退出客户端再续用脚本。")
	ErrScriptRenewalStale           = errors.New("脚本授权或计费状态已变化，请刷新后重新确认。")
	ErrScriptRenewalPolicyChanged   = errors.New("冻结金政策已变化，请核对最新金额和倍率后重新确认。")
	ErrScriptRenewalConfirmRequired = errors.New("请确认原长短命令仍可使用新资格或冻结金。")
)

// Only an explicit renewal can change how a previously consumed script is funded.
type ScriptRenewalInput struct {
	BillingMode   string `json:"billingMode"`
	Revision      string `json:"revision"`
	EntitlementID int64  `json:"entitlementId,omitempty"`
	ConfirmReuse  bool   `json:"confirmReuse"`
	ScriptEscrowPolicy
}

func scriptOwnerBound(user entity.User) bool {
	return user.Phone != nil && strings.TrimSpace(*user.Phone) != "" &&
		user.WechatID != nil && strings.TrimSpace(*user.WechatID) != ""
}

// The caller holds the owned script lock and idempotency claim. A failed
// price check, binding, metadata write or receipt rolls back the entire change.
func renewConsumedScriptInTx(tx *gorm.DB, script entity.UserScript, input UpdateUserScriptInput, updates map[string]any) error {
	r := input.Renewal
	if !r.ConfirmReuse {
		return ErrScriptRenewalConfirmRequired
	}
	if script.BillingMode != entity.ScriptBillingModeActivation || r.Revision != scriptLinkRevision(script) {
		return ErrScriptRenewalStale
	}
	escrow := r.BillingMode == entity.ScriptBillingModeEscrow
	switch r.BillingMode {
	case entity.ScriptBillingModeActivation:
		if r.EntitlementID <= 0 || r.ScriptEscrowPolicy != (ScriptEscrowPolicy{}) {
			return ErrScriptBillingModeInvalid
		}
	case entity.ScriptBillingModeEscrow:
		if r.EntitlementID != 0 || !validScriptEscrowPolicy(r.ScriptEscrowPolicy) {
			return ErrScriptBillingModeInvalid
		}
	default:
		return ErrScriptBillingModeInvalid
	}
	now := time.Now()
	active, err := activeScriptCloseSessionInTx(tx, script, now)
	if err != nil {
		return err
	}
	if active != 0 {
		return ErrScriptRenewalBusy
	}
	if err := claimScriptLeaseSlot(tx, script.ID, now); err != nil {
		if errors.Is(err, ErrScriptDeviceBusy) {
			return ErrScriptRenewalBusy
		}
		return err
	}
	if err := validateScriptLaunchKeyWithDB(tx, script); err != nil {
		if errors.Is(err, ErrScriptTokenInvalid) {
			return ErrScriptForbidden
		}
		return err
	}
	var owner entity.User
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id", "role", "phone", "wechat_id", "status").
		Where("id = ? AND status = ?", script.UserID, "enabled").Take(&owner).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrScriptForbidden
		}
		return err
	}
	if banned, err := IsBanned(tx, owner.ID); err != nil {
		return err
	} else if banned {
		return ErrScriptForbidden
	}
	if !scriptOwnerBound(owner) && !(input.SkipOwnerBindingCheck && isAdminUser(owner)) {
		return ErrScriptBindingsRequired
	}
	if err := archiveConsumedScriptEntitlementInTx(tx, script); err != nil {
		return err
	}
	if escrow {
		movement, err := freezeScriptEscrowInTx(tx, script.ID, owner.ID, &r.ScriptEscrowPolicy)
		if err != nil {
			return err
		}
		if movement.Replayed {
			return ErrScriptRenewalStale
		}
	}
	updates["billing_mode"] = r.BillingMode
	updates["auto_top_up"] = escrow && input.AutoTopUp != nil && *input.AutoTopUp
	updates["billing_enabled"], updates["escrow_work_tracked"] = escrow, escrow
	updates["reserved_fee"], updates["use_tiku_price"] = 0, false
	updates["answer_price"], updates["answer_price_multiplier"] = 0, 0
	// The compatibility command embeds a header tied to LauncherGeneration.
	// Keep it valid. Advancing ShortEntryGeneration also changes the shared
	// link revision, including for scripts without a short entry.
	updates["short_entry_generation"] = script.ShortEntryGeneration + 1
	if input.Enabled != nil {
		script.Enabled = *input.Enabled
	}
	if err := replenishScriptEntryUsesInTx(tx, script, updates, now); err != nil {
		return err
	}
	// All unspent exchange and activation tickets (including unversioned ones)
	// expire at this boundary. Avoid rounding up on lower precision databases.
	return tx.Model(&entity.ScriptExchangeToken{}).Where("script_id = ? AND used_at IS NULL", script.ID).
		Update("expires_at", now.Truncate(time.Second)).Error
}
