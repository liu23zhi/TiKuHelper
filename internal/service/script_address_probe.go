package service

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

// ScriptAddressAvailableWithDB checks an exact HTTPS launcher address without
// issuing a ticket, changing counters, or acquiring a lease. The launch
// handlers must still recheck authorization when a client actually starts.
func ScriptAddressAvailableWithDB(db *gorm.DB, authority, requestPath string) bool {
	if db == nil || IsReservedScriptHostRoot(authority, requestPath) {
		return false
	}
	host := normalizeScriptLauncherHost(authority)
	path, err := cleanScriptRequestPath(requestPath)
	if host == "" || err != nil || (path != requestPath && requestPath != "/") {
		return false
	}
	fresh := db.Session(&gorm.Session{NewDB: true})
	script, short, address, err := findScriptAddressProbe(fresh, host, path)
	if err != nil {
		return false
	}
	now := time.Now()
	status, _ := storedScriptAuthorizationStatus(script, short, now)
	if status != "active" || validateScriptLaunchActorWithDB(fresh, script, address) != nil {
		return false
	}
	occupancy, err := scriptAddressOccupancy(fresh, script, now)
	return err == nil && occupancy == "free"
}

var ErrScriptInspectAddress = errors.New("invalid script inspection address")

// ScriptAddressInspection is advisory and contains no launcher capability, URL,
// runtime identity or token. Launch handlers must still perform their checks.
type ScriptAddressInspection struct {
	MaskedIdentity string  `json:"maskedIdentity"`
	Status         string  `json:"status"`
	ExpiresAt      *string `json:"expiresAt"`
	Occupancy      string  `json:"occupancy"`
}

// InspectOwnedScriptAddressWithDB checks only DB-backed addresses, never the
// network. Authentication must precede the call; not found, foreign addresses
// and domain-policy rejection are deliberately indistinguishable.
func InspectOwnedScriptAddressWithDB(db *gorm.DB, userID int32, raw string) (ScriptAddressInspection, error) {
	var result ScriptAddressInspection
	if db == nil || userID <= 0 {
		return result, ErrScriptNotFound
	}
	if len(raw) > 4096 || strings.ContainsAny(raw, "%?#\\") ||
		strings.IndexFunc(raw, func(r rune) bool { return r <= ' ' || r >= 0x7f }) >= 0 {
		return result, ErrScriptInspectAddress
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Host == "" || u.Opaque != "" ||
		(u.Scheme != "https" && !(u.Scheme == "http" && IsPrivateScriptHost(u.Host))) {
		return result, ErrScriptInspectAddress
	}
	// Keep explicit HTTP ports (including :443) when checking a pasted URL.
	defaultPort := 443
	if u.Scheme == "http" {
		defaultPort = 0
	}
	host := normalizeScriptAuthority(u.Host, defaultPort)
	path, err := cleanScriptRequestPath(u.Path)
	if host == "" || !strings.EqualFold(u.Host, host) || err != nil ||
		(path != u.Path && u.Path != "/") {
		return result, ErrScriptInspectAddress
	}
	if IsReservedScriptHostRoot(host, path) {
		return result, ErrScriptNotFound
	}
	// See the ticket and lease in one snapshot: activation consumes its
	// ticket and creates the lease in the same transaction.
	var opts []*sql.TxOptions
	if db.Dialector.Name() != "sqlite" {
		opts = append(opts, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	}
	err = db.Session(&gorm.Session{NewDB: true}).Transaction(func(tx *gorm.DB) error {
		result, err = inspectOwnedScriptAddress(tx.Session(&gorm.Session{NewDB: true}), userID, host, path)
		return err
	}, opts...)
	if err != nil {
		return ScriptAddressInspection{}, err
	}
	return result, nil
}

func inspectOwnedScriptAddress(fresh *gorm.DB, userID int32, host, path string) (ScriptAddressInspection, error) {
	var result ScriptAddressInspection
	var script entity.UserScript
	var short bool
	var address string
	if id, linkID, ok := ParseScriptLongAddressPath(path); ok {
		// This is a read-only resource. Never accept it in the anonymous
		// locator resolver or treat the submitted host as a service origin.
		err := fresh.Where("id = ? AND long_address_id = ? AND user_id = ? AND enabled = ? AND deleted_at IS NULL", id, linkID, userID, true).Take(&script).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return result, ErrScriptNotFound
		}
		if err != nil {
			return result, err
		}
	} else {
		var err error
		script, short, address, err = findScriptAddressProbe(fresh, host, path)
		if err != nil {
			return result, err
		}
		if script.UserID != userID {
			return result, ErrScriptNotFound
		}
	}
	now := time.Now()
	status, windows := storedScriptAuthorizationStatus(script, short, now)
	if status == "active" && validateScriptLaunchActorWithDB(fresh, script, address) != nil {
		status = "unavailable"
	}
	occupancy, err := scriptAddressOccupancy(fresh, script, now)
	if err != nil {
		return result, err
	}
	if occupancy == "free" {
		// Unlike an unused exchange ticket, an activation ticket does not
		// itself block issuance. Count it only if activation still accepts
		// the captured address under the current settings. Leave the legacy
		// HEAD probe and the authoritative exchange/activation paths alone.
		var tickets []entity.ScriptExchangeToken
		if err := fresh.Distinct("authorization_kind", "authorization_generation", "launch_address").
			Where("script_id = ? AND purpose = ? AND used_at IS NULL AND expires_at > ?", script.ID, "activation", now).
			Find(&tickets).Error; err != nil {
			return result, err
		}
		var currentPolicy *ScriptDomainSettings
		for _, ticket := range tickets {
			if validateIssuedScriptAuthorization(script, ticket, now) != nil {
				continue
			}
			if currentPolicy == nil {
				settings, err := GetScriptDomainSettingsWithDB(fresh)
				if err != nil {
					return result, err
				}
				if settings.validateIssuerDomain(script) != nil {
					break
				}
				currentPolicy = &settings
			}
			if ticket.LaunchAddress == "" && scriptLauncherRootReserved(script) {
				continue
			}
			if ticket.LaunchAddress != "" && currentPolicy.validateAddressNotDenied(ticket.LaunchAddress) != nil {
				continue
			}
			occupancy = "pending"
			break
		}
	}
	expires := script.LauncherExpiresAt
	if short {
		expires = script.ShortEntryExpiresAt
	}
	result = ScriptAddressInspection{
		MaskedIdentity: fmt.Sprintf("****%03d", script.ID%1000), Status: status, Occupancy: occupancy,
		ExpiresAt: scriptAuthorizationDisplayExpiry(expires, windows, now),
	}
	return result, nil
}

func scriptAuthorizationDisplayExpiry(expires *time.Time, windows []ScriptAuthorizationWindow, now time.Time) *string {
	if len(windows) != 0 {
		// Display the current or next window's expiry, never claim that the
		// interval between independently configured windows is still active.
		expires = &windows[len(windows)-1].ExpiresAt
		for i := range windows {
			if now.Before(windows[i].ExpiresAt) {
				expires = &windows[i].ExpiresAt
				break
			}
		}
	}
	if expires == nil {
		return nil
	}
	formatted := expires.UTC().Format(time.RFC3339)
	return &formatted
}

// findScriptAddressProbe is shared by anonymous availability and the owned
// status view. Neither probe has any path into ticket issuance.
func findScriptAddressProbe(fresh *gorm.DB, host, path string) (script entity.UserScript, short bool, address string, err error) {
	if scriptReservedPrefix(scriptFirstPathSegment(path)) {
		return script, false, "", ErrScriptNotFound
	}
	key := shortEntryAddressKey(host, path)
	err = fresh.Where("short_entry_address_key = ? AND enabled = ? AND deleted_at IS NULL", key, true).Take(&script).Error
	short, address = err == nil, "https://"+host+path
	switch {
	case short:
		normalized, _, err := validateScriptShortAddressForUseWithDB(fresh, script.ShortEntryAddress, host, true)
		if err != nil || normalized != address {
			return script, false, "", ErrScriptNotFound
		}
		var blocked int64
		if err := fresh.Model(&entity.ScriptAddressReservation{}).Where("address_key = ? AND script_id = ?", key, blockedScriptAddressOwnerID).Count(&blocked).Error; err != nil {
			return script, false, "", err
		}
		if blocked > 0 {
			return script, false, "", ErrScriptNotFound
		}
	case errors.Is(err, gorm.ErrRecordNotFound):
		script, err = ResolvePublicScriptWithDB(fresh, host, path)
		if err != nil {
			return script, false, "", err
		}
		// Legacy addresses requiring a separate header cannot be tested by URL alone.
		expected := BuildScriptCommandURL(script)
		if scriptLauncherLocalHTTP(script) && expected == "http://"+host+path {
			address = expected
		}
		if script.LauncherLocator == nil || !script.LauncherBearerEnabled || expected != address {
			return script, false, "", ErrScriptNotFound
		}
	default:
		return script, false, "", err
	}
	return script, short, address, nil
}

func scriptAddressOccupancy(fresh *gorm.DB, script entity.UserScript, now time.Time) (string, error) {
	var session entity.ScriptRunSession
	err := fresh.Where("lease_slot = ?", script.ID).Take(&session).Error
	if err == nil && ScriptRunSessionUsableAt(session, now) {
		return "occupied", nil
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", err
	}
	var pending int64
	if err = fresh.Model(&entity.ScriptExchangeToken{}).Where("script_id = ? AND purpose = ? AND used_at IS NULL AND expires_at > ?", script.ID, "exchange", now).Count(&pending).Error; err != nil {
		return "", err
	}
	if pending != 0 {
		return "pending", nil
	}
	return "free", nil
}
