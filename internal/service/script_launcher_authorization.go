package service

import (
	"errors"
	"math"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func scriptAuthorizationStatus(enabled bool, starts, expires *time.Time, maximum, used int64, now time.Time) string {
	if !enabled {
		return "disabled"
	}
	if expires != nil && !now.Before(*expires) {
		return "expired"
	}
	if maximum > 0 && used >= maximum {
		return "exhausted"
	}
	if starts != nil && now.Before(*starts) {
		return "scheduled"
	}
	return "active"
}

// The billing transaction already holds the script lock and invalidates its
// tickets. Only replenish spent grants that can still be used in this term.
// A scheduled start or an upcoming window stays scheduled.
func replenishScriptEntryUsesInTx(tx *gorm.DB, script entity.UserScript, updates map[string]any, now time.Time) error {
	if status, _ := storedScriptAuthorizationStatus(script, false, now); status == "exhausted" && scriptLauncherSchemeAllowed(script) {
		if err := validateScriptLauncherDomainWithDB(tx, script); err == nil {
			if script.LauncherUsedCount == math.MaxInt64 {
				return ErrScriptAuthorizationLimitInvalid
			}
			updates["launcher_max_uses"] = script.LauncherUsedCount + 1
		} else if !errors.Is(err, ErrScriptDomainUnavailable) {
			return err
		}
	}
	if status, _ := storedScriptAuthorizationStatus(script, true, now); status != "exhausted" || normalizeScriptScheme(script.Scheme) != "https" {
		return nil
	}
	host, _, key := parseScriptReservedAddress(script.ShortEntryAddress)
	owned, err := ownsCurrentShortEntry(tx, script, key)
	if err != nil || !owned {
		return err
	}
	address, _, err := validateScriptShortAddressWithDB(tx, script.ShortEntryAddress, host)
	if errors.Is(err, ErrScriptDomainUnavailable) || errors.Is(err, ErrScriptReservedPrefix) || errors.Is(err, ErrScriptShortAddressInvalid) {
		return nil
	}
	if err != nil || address != script.ShortEntryAddress {
		return err
	}
	if err := validateScriptLauncherDomainWithDB(tx, script, address); err != nil {
		if errors.Is(err, ErrScriptDomainUnavailable) {
			return nil
		}
		return err
	}
	if err := checkScriptAddressAvailable(tx, address, scriptAddressShort, script.ID); err != nil {
		if errors.Is(err, ErrScriptShortAddressInUse) {
			return nil
		}
		return err
	}
	if script.ShortEntryUsedCount == math.MaxInt64 {
		return ErrScriptAuthorizationLimitInvalid
	}
	updates["short_entry_max_uses"] = script.ShortEntryUsedCount + 1
	updates["short_entry_address_key"] = key
	return nil
}

var ErrScriptFullNeverExpireDisabled = errors.New("管理员未允许长命令永不过期，请设置结束时间")

func scriptAuthorizationWindow(db *gorm.DB, input ConfigureScriptShortAuthorizationInput, short bool) (*time.Time, *time.Time, error) {
	if input.MaxUses < 0 || input.MaxUses > 1000000 {
		return nil, nil, ErrScriptAuthorizationLimitInvalid
	}
	limit := 365 * 24 * 60
	if short {
		limit = ScriptShortAuthorizationMaxMinutes
	}
	if input.DurationMinutes < 0 || input.DurationMinutes > limit {
		if short {
			return nil, nil, ErrScriptShortDurationInvalid
		}
		return nil, nil, ErrScriptAuthorizationWindowInvalid
	}
	if input.DurationMinutes == 0 && input.ExpiresAt == nil {
		settings, err := GetScriptDomainSettingsWithDB(db)
		if err != nil {
			return nil, nil, err
		}
		if short && !*settings.AllowShortNeverExpire {
			return nil, nil, ErrScriptShortDurationInvalid
		}
		if !short && !*settings.AllowFullNeverExpire {
			return nil, nil, ErrScriptFullNeverExpireDisabled
		}
	}
	now, base := time.Now(), time.Now()
	var starts, expires *time.Time
	if input.StartsAt != nil {
		// Existing GORM timestamps and conditional SQL writes use the server's
		// local clock. Preserve the instant while normalizing RFC3339 input so
		// SQLite does not compare UTC and local wall-clock strings as different
		// deadlines (MySQL DATETIME likewise has no stored timezone).
		value := input.StartsAt.In(time.Local)
		starts = &value
		if value.After(now.Add(365 * 24 * time.Hour)) {
			return nil, nil, ErrScriptAuthorizationWindowInvalid
		}
		if value.After(base) {
			base = value
		}
	}
	if input.ExpiresAt != nil {
		value := input.ExpiresAt.In(time.Local)
		expires = &value
	} else if input.DurationMinutes > 0 {
		value := base.Add(time.Duration(input.DurationMinutes) * time.Minute)
		expires = &value
	}
	if expires != nil && (!expires.After(base) || expires.After(base.Add(time.Duration(limit)*time.Minute))) {
		return nil, nil, ErrScriptAuthorizationWindowInvalid
	}
	return starts, expires, nil
}

func scriptLauncherAuthorizationView(script entity.UserScript, opts ...any) *ScriptShortAuthorizationView {
	cat := DefaultBootstrapReleaseCatalog()
	for _, opt := range opts {
		if c, ok := opt.(BootstrapReleaseCatalog); ok {
			cat = c
		}
	}
	view := &ScriptShortAuthorizationView{Address: BuildScriptCommandURL(script), StartsAt: script.LauncherStartsAt, ExpiresAt: script.LauncherExpiresAt, MaxUses: script.LauncherMaxUses, UsedCount: script.LauncherUsedCount}
	view.Status, view.Windows = storedScriptAuthorizationStatus(script, false, time.Now())
	if script.LauncherNeedsReplacement || scriptLauncherRootReserved(script) || script.LauncherProtocolVersion < 2 {
		view.Address = ""
		return view
	}
	if view.Status == "active" || view.Status == "scheduled" || view.Status == "paused" {
		if script.LauncherProtocolVersion >= 2 && ScriptLauncherAddressAllowed(view.Address) {
			cmds := BuildScriptCommandSet(view.Address, cat)
			view.Commands = &cmds
			view.Command = cmds.BootstrapHTTP
		}
		view.HTACommand = ""
	}
	return view
}

func ConfigureScriptLauncherAuthorizationWithDB(db *gorm.DB, operator entity.User, scriptID int32, input ConfigureScriptShortAuthorizationInput) (ScriptShortAuthorizationView, error) {
	var result ScriptShortAuthorizationView
	err := db.Session(&gorm.Session{NewDB: true}).Transaction(func(tx *gorm.DB) error {
		var script entity.UserScript
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND user_id = ? AND deleted_at IS NULL", scriptID, operator.ID).First(&script).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrScriptNotFound
			}
			return err
		}
		if script.LauncherNeedsReplacement && input.Enabled {
			return ErrLinkReplacementRequired
		}
		updates := map[string]any{"launcher_disabled": !input.Enabled, "launcher_generation": gorm.Expr("launcher_generation + 1")}
		if input.Enabled {
			if !script.Enabled || script.EscrowClosingAt != nil || !scriptLauncherSchemeAllowed(script) {
				return ErrScriptNotFound
			}
			if err := validateScriptLaunchActorWithDB(tx, script); err != nil {
				return err
			}
			starts, expires, windows, err := configureScriptAuthorizationSchedule(tx, input, false)
			if err != nil {
				return err
			}
			updates["launcher_starts_at"], updates["launcher_expires_at"], updates["launcher_max_uses"], updates["launcher_used_count"] = starts, expires, input.MaxUses, 0
			updates["launcher_windows"] = windows
			updates["launcher_protocol_version"] = 2
			updates["launcher_needs_replacement"] = false
			if script.LauncherLocator != nil {
				locator, err := rotateScriptLocatorInTx(tx, script)
				if err != nil {
					return err
				}
				updates["launcher_locator"] = locator
				updates["launcher_bearer_enabled"] = true
			}
		}
		if err := tx.Model(&script).Updates(updates).Error; err != nil {
			return err
		}
		if tx.Migrator().HasTable(&entity.ScriptExchangeToken{}) {
			if err := tx.Model(&entity.ScriptExchangeToken{}).
				Where("script_id = ? AND purpose = ? AND used_at IS NULL AND launch_address = ''", script.ID, "exchange").
				Update("expires_at", time.Now()).Error; err != nil {
				return err
			}
		}
		if err := tx.First(&script, script.ID).Error; err != nil {
			return err
		}
		cat, _ := GetBootstrapReleaseCatalogWithDB(tx)
		result = *scriptLauncherAuthorizationView(script, scriptDisplaySettings(tx), cat)
		result.LinkRevision = scriptLinkRevision(script)
		return nil
	})
	return result, err
}

const (
	// Existing "full"/"short" tickets were already counted when issued.
	// Version the kind within the existing column; do not count those twice.
	scriptAuthorizationFullRun  = "full_v2"
	scriptAuthorizationShortRun = "short_v2"
)

func countScriptActivationInTx(tx *gorm.DB, script entity.UserScript, grant entity.ScriptExchangeToken, now time.Time) error {
	short := grant.AuthorizationKind == scriptAuthorizationShortRun
	if !short && grant.AuthorizationKind != scriptAuthorizationFullRun {
		return nil
	}
	rejected := ErrScriptNotFound
	if short {
		rejected = ErrScriptShortAuthorizationInactive
	}
	if status, _ := storedScriptAuthorizationStatus(script, short, now); status != "active" {
		return rejected
	}
	query := tx.Model(&entity.UserScript{}).Where("id = ? AND enabled = ? AND deleted_at IS NULL AND escrow_closing_at IS NULL", script.ID, true)
	var claimed *gorm.DB
	if short {
		// Exhaustion closes admission via the counter, not by retiring the
		// address. Its owner can edit the remaining budget in-place.
		updates := map[string]any{"short_entry_used_at": now, "short_entry_used_count": gorm.Expr("short_entry_used_count + 1")}
		claimed = query.Where("short_entry_generation = ? AND short_entry_address_key = ? AND short_entry_used_count = ?",
			grant.AuthorizationGeneration, *script.ShortEntryAddressKey, script.ShortEntryUsedCount).UpdateColumns(updates)
	} else {
		claimed = query.Where("launcher_generation = ? AND launcher_used_count = ? AND launcher_disabled = ?",
			grant.AuthorizationGeneration, script.LauncherUsedCount, false).UpdateColumn("launcher_used_count", gorm.Expr("launcher_used_count + 1"))
	}
	if claimed.Error != nil {
		return claimed.Error
	}
	if claimed.RowsAffected != 1 {
		return rejected
	}
	return nil
}

// Generations and time windows apply from issuance through activation. Older
// tickets were pre-counted and remain valid without consuming a second use.
func validateIssuedScriptAuthorization(script entity.UserScript, grant entity.ScriptExchangeToken, now time.Time) error {
	var starts, expires *time.Time
	var raw string
	switch grant.AuthorizationKind {
	case "full", scriptAuthorizationFullRun:
		if script.LauncherNeedsReplacement || script.LauncherDisabled || script.LauncherGeneration != grant.AuthorizationGeneration {
			return ErrScriptTokenInvalid
		}
		starts, expires = script.LauncherStartsAt, script.LauncherExpiresAt
		raw = script.LauncherWindows
	case "short", scriptAuthorizationShortRun:
		if script.ShortEntryDisabled || script.ShortEntryNeedsReplacement || script.ShortEntryGeneration != grant.AuthorizationGeneration {
			return ErrScriptTokenInvalid
		}
		starts, expires = script.ShortEntryStartsAt, script.ShortEntryExpiresAt
		raw = script.ShortEntryWindows
	default:
		return nil
	}
	if raw != "" {
		windows, err := decodeScriptAuthorizationWindows(raw, grant.AuthorizationKind == "short" || grant.AuthorizationKind == scriptAuthorizationShortRun)
		if err != nil || scriptAuthorizationWindowsStatus(true, windows, 0, 0, now) != "active" {
			return ErrScriptTokenInvalid
		}
		return nil
	}
	if (starts != nil && now.Before(*starts)) || (expires != nil && !now.Before(*expires)) {
		return ErrScriptTokenInvalid
	}
	return nil
}
