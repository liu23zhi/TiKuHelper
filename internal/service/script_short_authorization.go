package service

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strings"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const ScriptShortAuthorizationMaxMinutes = 24 * 60

var (
	ErrScriptShortDurationInvalid       = errors.New("短命令有效期须为 1 至 1440 分钟的整数")
	ErrScriptShortAddressInvalid        = errors.New("请选择管理员允许的 HTTPS 子域或路径作为短命令入口")
	ErrScriptShortAddressInUse          = errors.New("此短命令入口已被使用，请更换子域或路径")
	ErrScriptShortAuthorizationInactive = fmt.Errorf("%w：短命令尚未生效、已过期、次数已用完或已撤销", ErrScriptNotFound)
	ErrScriptAuthorizationLimitInvalid  = errors.New("使用次数须为 0 至 1000000 的整数，0 表示不限次数")
	ErrScriptAuthorizationConflict      = errors.New("短命令授权或已用次数已变化，请刷新后重试")
	ErrScriptRemainingUsesInvalid       = errors.New("剩余次数须为 0 至 1000000 的整数，尚未使用的短命令请至少设置 1 次或选择不限次数")
	ErrScriptAuthorizationExpired       = errors.New("短命令已过期，请重新设置有效期")
	ErrScriptAuthorizationWindowInvalid = errors.New("授权时间无效：结束时间须晚于生效时间；长命令最长 365 天，短命令最长 24 小时")
)

type ConfigureScriptShortAuthorizationInput struct {
	Enabled           bool                        `json:"enabled"`
	Address           string                      `json:"address"`
	DomainFormat      string                      `json:"domainFormat"`
	DurationMinutes   int                         `json:"durationMinutes"`
	StartsAt          *time.Time                  `json:"startsAt"`
	ExpiresAt         *time.Time                  `json:"expiresAt"`
	MaxUses           int64                       `json:"maxUses"`
	RemainingUses     *int64                      `json:"remainingUses,omitempty"`
	Unlimited         *bool                       `json:"unlimited,omitempty"`
	Revision          string                      `json:"revision,omitempty"`
	ExpectedUsedCount *int64                      `json:"expectedUsedCount,omitempty"`
	PreserveSchedule  bool                        `json:"preserveSchedule,omitempty"`
	Windows           []ScriptAuthorizationWindow `json:"windows,omitempty"`
	RequestHost       string                      `json:"-"`
	RequestHTTPS      bool                        `json:"-"`
}

type ScriptShortAuthorizationView struct {
	LinkRevision string                      `json:"linkRevision,omitempty"`
	Address      string                      `json:"address"`
	Command      string                      `json:"command"`
	Commands     *ScriptCommandSet           `json:"commands,omitempty"`
	HTACommand   string                      `json:"htaCommand,omitempty"`
	Status       string                      `json:"status"`
	ExpiresAt    *time.Time                  `json:"expiresAt,omitempty"`
	UsedAt       *time.Time                  `json:"usedAt,omitempty"`
	StartsAt     *time.Time                  `json:"startsAt,omitempty"`
	MaxUses      int64                       `json:"maxUses"`
	UsedCount    int64                       `json:"usedCount"`
	Windows      []ScriptAuthorizationWindow `json:"windows,omitempty"`
}

func scriptShortAuthorizationView(script entity.UserScript, opts ...any) *ScriptShortAuthorizationView {
	if script.ShortEntryAddress == "" {
		return nil
	}
	cat := DefaultBootstrapReleaseCatalog()
	for _, opt := range opts {
		if c, ok := opt.(BootstrapReleaseCatalog); ok {
			cat = c
		}
	}
	view := &ScriptShortAuthorizationView{Address: script.ShortEntryAddress, ExpiresAt: script.ShortEntryExpiresAt, StartsAt: script.ShortEntryStartsAt, UsedAt: script.ShortEntryUsedAt, MaxUses: script.ShortEntryMaxUses, UsedCount: script.ShortEntryUsedCount}
	view.Status, view.Windows = storedScriptAuthorizationStatus(script, true, time.Now())
	if script.ShortEntryNeedsReplacement || script.ShortEntryProtocolVersion < 2 {
		view.Address = ""
		return view
	}
	if view.Status == "active" || view.Status == "scheduled" || view.Status == "paused" {
		cmds := BuildScriptCommandSet(script.ShortEntryAddress, cat)
		view.Commands = &cmds
		view.Command = cmds.BootstrapHTTP
		view.HTACommand = ""
	}
	return view
}

// fallbackHost limits a new short entry to the console host when no formats
// are configured. A persisted grant passes its own already validated host.
func validateScriptShortAddressWithDB(db *gorm.DB, address, fallbackHost string) (string, string, error) {
	return validateScriptShortAddressForUseWithDB(db, address, fallbackHost, false)
}

// The exception is only used after loading an existing grant/ticket. Missing
// static resources used to be valid entry paths; new grants may not claim them.
func legacyScriptResourcePrefix(prefix string) bool {
	switch strings.ToLower(prefix) {
	case "css", "js", "img", "fonts", "adapter":
		return true
	}
	return false
}

func validateScriptShortAddressForUseWithDB(db *gorm.DB, address, fallbackHost string, existing bool) (string, string, error) {
	address = strings.TrimSpace(address)
	if !strings.Contains(address, "://") {
		address = "https://" + address
	}
	parsed, err := url.Parse(address)
	if err != nil || parsed.Scheme != "https" || parsed.User != nil || parsed.Host == "" || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || parsed.RawPath != "" || strings.Contains(address, "%") {
		return "", "", ErrScriptShortAddressInvalid
	}
	host := normalizeScriptLauncherHost(parsed.Host)
	if host == "" {
		return "", "", ErrScriptShortAddressInvalid
	}
	path, err := cleanScriptRequestPath(parsed.Path)
	if err != nil || (path != "" && path != parsed.Path) {
		return "", "", ErrScriptShortAddressInvalid
	}
	if prefix := scriptFirstPathSegment(path); scriptReservedPrefix(prefix) && !(existing && legacyScriptResourcePrefix(prefix)) {
		return "", "", fmt.Errorf("%w：/%s 不能用作短命令，请更换路径", ErrScriptReservedPrefix, strings.ToLower(prefix))
	}
	if path != "" {
		if !existing {
			for _, segment := range scriptPathSegments(path) {
				if strings.EqualFold(segment, "payload.hta") {
					return "", "", fmt.Errorf("%w：payload.hta 不能用作短命令路径", ErrScriptReservedPrefix)
				}
			}
		}
		normalized, err := normalizeScriptDomainSlot(ScriptDomainFormatPath, strings.TrimPrefix(path, "/"))
		if err != nil || "/"+normalized != path {
			return "", "", ErrScriptShortAddressInvalid
		}
	}
	settings, err := GetScriptDomainSettingsWithDB(db)
	if err != nil {
		return "", "", err
	}
	if IsConfiguredSiteAuthority(host) || IsReservedScriptHostRoot(host, path) {
		return "", "", fmt.Errorf("%w：该 Host 已保留给站点，请更换短地址域名", ErrScriptDomainDenied)
	}
	if err := settings.validateHostNotDenied(host); err != nil {
		return "", "", err
	}
	formats := settings.Formats()
	if len(formats) == 0 && path != "" && host == normalizeScriptLauncherHost(fallbackHost) {
		return "https://" + host + path, "https://" + host, nil
	}
	// host 已保留非默认端口，由路径格式精确匹配；不带端口的格式不会命中。
	for _, format := range formats {
		if scriptDomainEntryCovers(format, host, path) {
			return "https://" + host + path, "https://" + host, nil
		}
	}
	return "", "", ErrScriptShortAddressInvalid
}

func shortEntryAddressKey(host, path string) string { return hashScriptSecret(host + "\x00" + path) }

// New allocations cannot reuse even the same owner's retired address.
func reserveNewScriptShortAddress(tx *gorm.DB, scriptID int32, address string) (string, string, error) {
	if err := checkScriptAddressAvailable(tx, address, scriptAddressShort, 0); err != nil {
		return "", "", err
	}
	if err := reserveScriptAddress(tx, address, scriptAddressShort, scriptID); err != nil {
		return "", "", err
	}
	_, _, key := parseScriptReservedAddress(address)
	return address, key, nil
}

func allocateScriptShortAddress(tx *gorm.DB, scriptID int32, input ConfigureScriptShortAuthorizationInput) (string, string, error) {
	if strings.TrimSpace(input.Address) != "" {
		address, _, err := validateScriptShortAddressWithDB(tx, input.Address, input.RequestHost)
		if err != nil {
			return "", "", err
		}
		return reserveNewScriptShortAddress(tx, scriptID, address)
	}
	const entropyBytes = 16
	const prefix = "s-"
	origin := ScriptLauncherOrigin{Host: input.RequestHost, HTTPS: input.RequestHTTPS}
	settings, err := GetScriptDomainSettingsWithDB(tx)
	if err != nil {
		return "", "", err
	}
	if len(settings.Domains) == 0 {
		// Older consoles send their synthetic same-host path template.
		// It is never authority to select a different host or protocol.
		if input.DomainFormat != "" {
			authority, ok := strings.CutSuffix(input.DomainFormat, "/*")
			host := normalizeScriptLauncherHost(authority)
			if !ok || host == "" || host != normalizeScriptLauncherHost(origin.Host) {
				return "", "", ErrScriptDomainUnavailable
			}
			input.DomainFormat = ""
		}
	} else {
		settings.Domains = settings.AllowedShortDomains()
		if len(settings.Domains) == 0 {
			return "", "", ErrScriptDomainDenied
		}
	}
	domain, wildcard, err := selectScriptAddressDomain(settings, input.DomainFormat, origin, len(prefix)+2*entropyBytes)
	if err != nil {
		return "", "", err
	}
	for range 10 {
		var secret [entropyBytes]byte
		if _, err := rand.Read(secret[:]); err != nil {
			return "", "", err
		}
		address := scriptAddressWithSlot(domain, prefix+hex.EncodeToString(secret[:]), wildcard)
		if parsed, e := url.Parse(address); e != nil || IsConfiguredSiteAuthority(parsed.Host) {
			if wildcard {
				continue
			}
			return "", "", fmt.Errorf("%w：该 Host 已保留给站点，请更换短地址域名", ErrScriptDomainDenied)
		}
		if err := settings.validateAddressNotDenied(address); err != nil {
			return "", "", err
		}
		reserved, key, err := reserveNewScriptShortAddress(tx, scriptID, address)
		if errors.Is(err, ErrScriptShortAddressInUse) {
			continue
		}
		return reserved, key, err
	}
	return "", "", ErrScriptShortAddressInUse
}

// Older clients send a total (zero means unlimited). The editor sends the
// desired remaining budget, relative to the count under the script lock.
func shortAuthorizationMaximum(input ConfigureScriptShortAuthorizationInput, used int64) (int64, error) {
	if input.RemainingUses == nil && input.Unlimited == nil {
		if input.MaxUses < 0 || input.MaxUses > 1000000 {
			return 0, ErrScriptAuthorizationLimitInvalid
		}
		return input.MaxUses, nil
	}
	if input.MaxUses != 0 || used < 0 {
		return 0, ErrScriptRemainingUsesInvalid
	}
	if input.Unlimited != nil && *input.Unlimited {
		if input.RemainingUses != nil && *input.RemainingUses != 0 {
			return 0, ErrScriptRemainingUsesInvalid
		}
		return 0, nil
	}
	if input.RemainingUses == nil {
		return 0, ErrScriptRemainingUsesInvalid
	}
	remaining := *input.RemainingUses
	if remaining < 0 || remaining > 1000000 || used > math.MaxInt64-remaining || used+remaining == 0 {
		return 0, ErrScriptRemainingUsesInvalid
	}
	return used + remaining, nil
}

// A reservation for a different script, a retired URL, or an ambiguous
// historical owner is never evidence that this entry can be renewed.
func ownsCurrentShortEntry(tx *gorm.DB, script entity.UserScript, key string) (bool, error) {
	if script.ShortEntryDisabled || script.ShortEntryNeedsReplacement || key == "" {
		return false, nil
	}
	if script.ShortEntryAddressKey != nil {
		if *script.ShortEntryAddressKey != key {
			return false, nil
		}
	} else if script.ShortEntryMaxUses <= 0 || script.ShortEntryUsedCount < script.ShortEntryMaxUses {
		return false, nil
	}
	var reservation entity.ScriptAddressReservation
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("address_key = ?", key).Take(&reservation).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	return err == nil && reservation.ScriptID == script.ID && reservation.Kind == scriptAddressShort, err
}

// Updating a grant may retain the script's current address, unlike replacing
// the link. A spent legacy address must still have a verifiable reservation.
func shortAuthorizationAddressInTx(tx *gorm.DB, script entity.UserScript, input ConfigureScriptShortAuthorizationInput) (string, string, error) {
	var address, key string
	if strings.TrimSpace(input.Address) != "" {
		normalized, _, err := validateScriptShortAddressWithDB(tx, input.Address, input.RequestHost)
		if err != nil {
			return "", "", err
		}
		address = normalized
		_, _, key = parseScriptReservedAddress(address)
		if address == script.ShortEntryAddress {
			owned, err := ownsCurrentShortEntry(tx, script, key)
			if err != nil {
				return "", "", err
			}
			if !owned {
				return "", "", ErrScriptShortAddressInUse
			}
			return address, key, checkScriptAddressAvailable(tx, address, scriptAddressShort, script.ID)
		}
	}
	if input.PreserveSchedule {
		return "", "", ErrScriptAuthorizationConflict
	}
	if address == "" {
		return allocateScriptShortAddress(tx, script.ID, input)
	}
	if err := releaseReclaimableShortAddressInTx(tx, script.ID, key); err != nil {
		return "", "", err
	}
	return reserveNewScriptShortAddress(tx, script.ID, address)
}

// Only the owner may make a script publicly launchable.
func ConfigureScriptShortAuthorizationWithDB(db *gorm.DB, operator entity.User, scriptID int32, input ConfigureScriptShortAuthorizationInput) (ScriptShortAuthorizationView, error) {
	linkPolicyMu.RLock()
	defer linkPolicyMu.RUnlock()
	var result ScriptShortAuthorizationView
	err := db.Session(&gorm.Session{NewDB: true}).Transaction(func(tx *gorm.DB) error {
		var script entity.UserScript
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND user_id = ? AND deleted_at IS NULL", scriptID, operator.ID).First(&script).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrScriptNotFound
			}
			return err
		}
		// A successful activation changes the used count without changing the
		// link revision. Both snapshots are needed to set a remaining budget.
		hasBudget := input.RemainingUses != nil || input.Unlimited != nil
		if hasBudget || input.PreserveSchedule || input.Revision != "" || input.ExpectedUsedCount != nil {
			if input.Revision != scriptLinkRevision(script) || input.ExpectedUsedCount == nil || *input.ExpectedUsedCount != script.ShortEntryUsedCount {
				return ErrScriptAuthorizationConflict
			}
			if input.Enabled != hasBudget {
				return ErrScriptRemainingUsesInvalid
			}
		}
		if script.ShortEntryNeedsReplacement && input.Enabled {
			return ErrLinkReplacementRequired
		}
		if input.PreserveSchedule && (!input.Enabled || input.StartsAt != nil || input.ExpiresAt != nil || input.DurationMinutes != 0 ||
			input.Windows != nil || input.DomainFormat != "" || strings.TrimSpace(input.Address) == "") {
			return ErrScriptAuthorizationWindowInvalid
		}
		updates := map[string]any{"short_entry_address_key": nil, "short_entry_disabled": !input.Enabled, "short_entry_generation": gorm.Expr("short_entry_generation + 1")}
		previousAddress := script.ShortEntryAddress
		var nextAddress string
		if input.Enabled {
			if !script.Enabled || script.EscrowClosingAt != nil || normalizeScriptScheme(script.Scheme) != "https" {
				return ErrScriptNotFound
			}
			if !input.PreserveSchedule {
				starts, expires, windows, err := configureScriptAuthorizationSchedule(tx, input, true)
				if err != nil {
					return err
				}
				updates["short_entry_starts_at"], updates["short_entry_expires_at"], updates["short_entry_windows"] = starts, expires, windows
			}
			address, key, err := shortAuthorizationAddressInTx(tx, script, input)
			if err != nil {
				return err
			}
			nextAddress = address
			if input.PreserveSchedule {
				status, _ := storedScriptAuthorizationStatus(script, true, time.Now())
				if status == "expired" {
					return ErrScriptAuthorizationExpired
				}
				if status == "disabled" {
					return ErrScriptAuthorizationWindowInvalid
				}
			}
			var used int64
			if address == script.ShortEntryAddress {
				used = script.ShortEntryUsedCount
			} else {
				updates["short_entry_used_count"], updates["short_entry_used_at"] = 0, nil
			}
			maximum, err := shortAuthorizationMaximum(input, used)
			if err != nil {
				return err
			}
			if err := validateScriptLaunchActorWithDB(tx, script, address); err != nil {
				return err
			}
			updates["short_entry_address"], updates["short_entry_address_key"], updates["short_entry_max_uses"] = address, key, maximum
			updates["short_entry_protocol_version"] = 2
			updates["short_entry_needs_replacement"] = false
		}
		changed := tx.Model(&script).Where("short_entry_generation = ? AND short_entry_used_count = ?", script.ShortEntryGeneration, script.ShortEntryUsedCount).Updates(updates)
		if changed.Error != nil {
			if errors.Is(changed.Error, gorm.ErrDuplicatedKey) || postgresUniqueConflict(changed.Error, entity.TableNameUserScript, "ux_user_scripts_short_entry") {
				return ErrScriptShortAddressInUse
			}
			return changed.Error
		}
		if changed.RowsAffected != 1 {
			return ErrScriptAuthorizationConflict
		}
		if input.Enabled && previousAddress != "" && nextAddress != "" && nextAddress != previousAddress {
			if err := releaseOwnedShortAddressInTx(tx, script.ID, previousAddress); err != nil {
				return err
			}
		}
		if tx.Migrator().HasTable(&entity.ScriptExchangeToken{}) {
			if err := tx.Model(&entity.ScriptExchangeToken{}).
				Where("script_id = ? AND used_at IS NULL AND launch_address <> ''", script.ID).
				Update("expires_at", time.Now()).Error; err != nil {
				return err
			}
		}
		if err := tx.First(&script, script.ID).Error; err != nil {
			return err
		}
		cat, _ := GetBootstrapReleaseCatalogWithDB(tx)
		if view := scriptShortAuthorizationView(script, scriptDisplaySettings(tx), cat); view != nil {
			result = *view
		} else {
			result.Status = "disabled"
		}
		result.LinkRevision = scriptLinkRevision(script)
		return nil
	})
	return result, err
}

// resolveScriptShortEntry is read-only unless the caller requests a row lock
// in its ticket-issuance transaction. Known inactive short addresses must not
// fall through to the long launcher.
func resolveScriptShortEntry(db *gorm.DB, requestHost, requestPath string, lock bool) (script entity.UserScript, address, origin string, err error) {
	host := normalizeScriptLauncherHost(requestHost)
	path, err := cleanScriptRequestPath(requestPath)
	prefix := scriptFirstPathSegment(path)
	if host == "" || err != nil || (scriptReservedPrefix(prefix) && !legacyScriptResourcePrefix(prefix)) {
		return script, "", "", ErrScriptNotFound
	}
	key := shortEntryAddressKey(host, path)
	query := db
	if lock {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	err = query.Where("short_entry_address_key = ? AND deleted_at IS NULL AND enabled = ?", key, true).Take(&script).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		var known int64
		if err := db.Model(&entity.ScriptAddressReservation{}).Where("address_key = ? AND kind = ?", key, scriptAddressShort).Count(&known).Error; err != nil {
			return script, "", "", err
		}
		if known == 0 {
			if err := db.Model(&entity.UserScript{}).Where("short_entry_address = ? AND deleted_at IS NULL", "https://"+host+path).Count(&known).Error; err != nil {
				return script, "", "", err
			}
		}
		if known > 0 {
			return script, "", "", ErrScriptShortAuthorizationInactive
		}
		return script, "", "", ErrScriptNotFound
	}
	if err != nil {
		return script, "", "", err
	}
	var blocked int64
	if err := db.Model(&entity.ScriptAddressReservation{}).Where("address_key = ? AND script_id = ?", key, blockedScriptAddressOwnerID).Count(&blocked).Error; err != nil {
		return script, "", "", err
	}
	status, _ := storedScriptAuthorizationStatus(script, true, time.Now())
	if blocked > 0 || status != "active" {
		return script, "", "", ErrScriptShortAuthorizationInactive
	}
	address, origin, err = validateScriptShortAddressForUseWithDB(db, script.ShortEntryAddress, host, true)
	if err != nil {
		return script, "", "", ErrScriptShortAuthorizationInactive
	}
	if address != "https://"+host+path {
		return script, "", "", ErrScriptNotFound
	}
	return script, address, origin, nil
}

// The compact URL is itself the explicitly enabled, limited capability. A
// ticket only prepares a start; the client's successful activation counts it.
func IssueScriptShortExchangeTokenWithDB(db *gorm.DB, requestHost, requestPath string, _ ...bool) (entity.UserScript, ScriptExchangeGrant, error) {
	var script entity.UserScript
	var grant ScriptExchangeGrant
	err := db.Session(&gorm.Session{NewDB: true}).Transaction(func(tx *gorm.DB) error {
		var address, origin string
		var err error
		script, address, origin, err = resolveScriptShortEntry(tx, requestHost, requestPath, true)
		if err != nil {
			return err
		}
		var owner entity.User
		if err := tx.First(&owner, script.UserID).Error; err != nil {
			return err
		}
		grant, err = issueScriptExchangeTokenAt(tx, owner, script.ID, ScriptPublicExchangeTokenTTL, address)
		if err != nil {
			return err
		}
		if err := tx.Model(&entity.ScriptExchangeToken{}).Where("token_hash = ?", hashScriptSecret(grant.Token)).Updates(map[string]any{"launch_address": address, "authorization_kind": scriptAuthorizationShortRun, "authorization_generation": script.ShortEntryGeneration, "protocol_version": 2, "hta_http": false}).Error; err != nil {
			return err
		}
		grant.LaunchOrigin = origin
		return nil
	})
	return script, grant, err
}
