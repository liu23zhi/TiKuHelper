package service

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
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
	ErrScriptAuthorizationWindowInvalid = errors.New("授权时间无效：结束时间须晚于生效时间；长命令最长 365 天，短命令最长 24 小时")
)

type ConfigureScriptShortAuthorizationInput struct {
	Enabled         bool                        `json:"enabled"`
	Address         string                      `json:"address"`
	DomainFormat    string                      `json:"domainFormat"`
	DurationMinutes int                         `json:"durationMinutes"`
	StartsAt        *time.Time                  `json:"startsAt"`
	ExpiresAt       *time.Time                  `json:"expiresAt"`
	MaxUses         int64                       `json:"maxUses"`
	Windows         []ScriptAuthorizationWindow `json:"windows,omitempty"`
	RequestHost     string                      `json:"-"`
	RequestHTTPS    bool                        `json:"-"`
}

type ScriptShortAuthorizationView struct {
	LinkRevision string                      `json:"linkRevision,omitempty"`
	Address      string                      `json:"address"`
	Command      string                      `json:"command"`
	HTACommand   string                      `json:"htaCommand,omitempty"`
	Status       string                      `json:"status"`
	ExpiresAt    *time.Time                  `json:"expiresAt,omitempty"`
	UsedAt       *time.Time                  `json:"usedAt,omitempty"`
	StartsAt     *time.Time                  `json:"startsAt,omitempty"`
	MaxUses      int64                       `json:"maxUses"`
	UsedCount    int64                       `json:"usedCount"`
	Windows      []ScriptAuthorizationWindow `json:"windows,omitempty"`
}

func scriptShortAuthorizationView(script entity.UserScript, settings ...ScriptDomainSettings) *ScriptShortAuthorizationView {
	if script.ShortEntryAddress == "" {
		return nil
	}
	view := &ScriptShortAuthorizationView{Address: script.ShortEntryAddress, ExpiresAt: script.ShortEntryExpiresAt, StartsAt: script.ShortEntryStartsAt, UsedAt: script.ShortEntryUsedAt, MaxUses: script.ShortEntryMaxUses, UsedCount: script.ShortEntryUsedCount}
	view.Status, view.Windows = storedScriptAuthorizationStatus(script, true, time.Now())
	if script.ShortEntryNeedsReplacement {
		view.Address = ""
		return view
	}
	if script.ShortEntryMaxUses > 0 && script.ShortEntryUsedCount >= script.ShortEntryMaxUses {
		view.Status = "exhausted"
	}
	if view.Status == "active" || view.Status == "scheduled" || view.Status == "paused" {
		allowHTTP := len(settings) > 0 && settings[0].HTAHTTPAllowed()
		view.Command = buildScriptAddressCommand(script.ShortEntryAddress)
		view.HTACommand = buildScriptAddressHTACommand(script.ShortEntryAddress, allowHTTP)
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

func allocateScriptShortAddress(tx *gorm.DB, scriptID int32, input ConfigureScriptShortAuthorizationInput) (string, string, error) {
	reserve := func(address string) (string, string, error) {
		if err := checkScriptAddressAvailable(tx, address, scriptAddressShort, scriptID); err != nil {
			return "", "", err
		}
		if err := reserveScriptAddress(tx, address, scriptAddressShort, scriptID); err != nil {
			return "", "", err
		}
		_, _, key := parseScriptReservedAddress(address)
		return address, key, nil
	}
	if strings.TrimSpace(input.Address) != "" {
		address, _, err := validateScriptShortAddressWithDB(tx, input.Address, input.RequestHost)
		if err != nil {
			return "", "", err
		}
		return reserve(address)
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
		// Automatic issuance always rotates the address, even for the same script.
		if err := checkScriptAddressAvailable(tx, address, scriptAddressShort, 0); err != nil {
			if errors.Is(err, ErrScriptShortAddressInUse) {
				continue
			}
			return "", "", err
		}
		if err := reserveScriptAddress(tx, address, scriptAddressShort, scriptID); err != nil {
			if errors.Is(err, ErrScriptShortAddressInUse) {
				continue
			}
			return "", "", err
		}
		_, _, key := parseScriptReservedAddress(address)
		return address, key, nil
	}
	return "", "", ErrScriptShortAddressInUse
}

// Only the owner may make a script publicly launchable. Administrators may
// still manage scripts through the normal endpoints, which never grant them
// another owner's launcher capability.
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
		if script.ShortEntryNeedsReplacement && input.Enabled {
			return ErrLinkReplacementRequired
		}
		updates := map[string]any{"short_entry_address_key": nil, "short_entry_generation": gorm.Expr("short_entry_generation + 1")}
		if input.Enabled {
			starts, expires, windows, err := configureScriptAuthorizationSchedule(tx, input, true)
			if err != nil {
				return err
			}
			if !script.Enabled || script.EscrowClosingAt != nil || normalizeScriptScheme(script.Scheme) != "https" {
				return ErrScriptNotFound
			}
			if err := preservePreviousScriptAddress(tx, script.ShortEntryAddress, scriptAddressShort, script.ID); err != nil {
				return err
			}
			if strings.TrimSpace(input.Address) != "" {
				normalized, _, err := validateScriptShortAddressWithDB(tx, input.Address, input.RequestHost)
				if err != nil {
					return err
				}
				_, _, key := parseScriptReservedAddress(normalized)
				if err := releaseDeletedShortAddressInTx(tx, key); err != nil {
					return err
				}
				var prior int64
				if err := tx.Model(&entity.ScriptAddressReservation{}).Where("address_key = ?", key).Count(&prior).Error; err != nil {
					return err
				}
				status, _ := storedScriptAuthorizationStatus(script, true, time.Now())
				live := script.ShortEntryAddress == normalized && script.ShortEntryAddressKey != nil && *script.ShortEntryAddressKey == key && (status == "active" || status == "scheduled" || status == "paused")
				if prior > 0 && !live {
					return ErrScriptShortAddressInUse
				}
			}
			address, key, err := allocateScriptShortAddress(tx, script.ID, input)
			if err != nil {
				return err
			}
			if err := validateScriptLaunchActorWithDB(tx, script, address); err != nil {
				return err
			}
			updates["short_entry_address"], updates["short_entry_address_key"], updates["short_entry_expires_at"] = address, key, expires
			updates["short_entry_starts_at"], updates["short_entry_max_uses"], updates["short_entry_used_count"], updates["short_entry_used_at"] = starts, input.MaxUses, 0, nil
			updates["short_entry_windows"] = windows
		}
		if err := tx.Model(&script).Updates(updates).Error; err != nil {
			if errors.Is(err, gorm.ErrDuplicatedKey) {
				return ErrScriptShortAddressInUse
			}
			return err
		}
		if tx.Migrator().HasTable(&entity.ScriptExchangeToken{}) {
			if err := tx.Model(&entity.ScriptExchangeToken{}).
				Where("script_id = ? AND purpose = ? AND used_at IS NULL AND launch_address <> ''", script.ID, "exchange").
				Update("expires_at", time.Now()).Error; err != nil {
				return err
			}
		}
		if err := tx.First(&script, script.ID).Error; err != nil {
			return err
		}
		if view := scriptShortAuthorizationView(script, scriptDisplaySettings(tx)); view != nil {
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
func IssueScriptShortExchangeTokenWithDB(db *gorm.DB, requestHost, requestPath string, htaHTTP ...bool) (entity.UserScript, ScriptExchangeGrant, error) {
	var script entity.UserScript
	var grant ScriptExchangeGrant
	allowHTAHTTP := len(htaHTTP) == 1 && htaHTTP[0]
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
		grant, err = issueScriptExchangeTokenAt(tx, owner, script.ID, ScriptExchangeTokenTTL, address)
		if err != nil {
			return err
		}
		if err := tx.Model(&entity.ScriptExchangeToken{}).Where("token_hash = ?", hashScriptSecret(grant.Token)).Updates(map[string]any{"launch_address": address, "authorization_kind": scriptAuthorizationShortRun, "authorization_generation": script.ShortEntryGeneration, "hta_http": allowHTAHTTP}).Error; err != nil {
			return err
		}
		grant.LaunchOrigin = origin
		return nil
	})
	return script, grant, err
}
