package service

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The direct and internal listeners share this snapshot publication boundary.
var linkPolicyMu sync.RWMutex
var ErrLinkReplacementRequired = errors.New("链接已暂停或版本已变更，请刷新并更换地址或重新生成")

func scriptLinkRevision(s entity.UserScript) string {
	return hashScriptSecret(fmt.Sprintf("link:%d:%d:%d:%s", s.ID, s.LauncherGeneration, s.ShortEntryGeneration, s.LongAddressID))
}

func (settings ScriptDomainSettings) AllowedShortDomains() []string {
	list := []string{}
	for _, f := range settings.Formats() {
		if f.Kind == ScriptDomainFormatPath && (IsConfiguredSiteAuthority(f.Host) || settings.validateHostNotDenied(f.Host) != nil) {
			continue
		}
		if f.Kind == ScriptDomainFormatWildcard {
			blocked := false
			for _, d := range settings.DeniedDomains {
				base, ok := strings.CutPrefix(d, "*.")
				if ok && (f.Host == base || strings.HasSuffix(f.Host, "."+base)) {
					blocked = true
					break
				}
			}
			if blocked {
				continue
			}
		}
		list = append(list, f.Raw)
	}
	return list
}

func (settings ScriptDomainSettings) ShortFallbackAllowed(host string) bool {
	return len(settings.Domains) == 0 && normalizeScriptLauncherHost(host) != "" && !IsConfiguredSiteAuthority(host) && settings.validateHostNotDenied(host) == nil
}

// PauseLegacyScriptLinks runs exactly once. Keep the old reservation and
// schedule, including all spent uses. Existing sessions are never revoked.
func PauseLegacyScriptLinks(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		marker := entity.SystemSetting{Key: "script_link_policy_v2", Value: "0", Remark: "旧脚本链接已暂停"}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&marker).Error; err != nil {
			return err
		}
		// A duplicate insert may report a matched row on MySQL with
		// clientFoundRows. Only the first transition is allowed to retire links.
		claim := tx.Model(&entity.SystemSetting{}).Where(map[string]any{"key": marker.Key, "value": "0"}).Update("value", "1")
		if claim.Error != nil || claim.RowsAffected == 0 {
			return claim.Error
		}
		// Old short URLs carry no generation in the path. Keep these keys
		// unavailable even if their former owner deletes the script later.
		if err := tx.Model(&entity.ScriptAddressReservation{}).Where("kind = ? AND script_id > 0", scriptAddressShort).Update("script_id", blockedScriptAddressOwnerID).Error; err != nil {
			return err
		}
		if err := tx.Model(&entity.UserScript{}).Where("deleted_at IS NULL").Updates(map[string]any{
			"long_address_id": "", "launcher_needs_replacement": true, "launcher_generation": gorm.Expr("launcher_generation + 1"),
			"short_entry_needs_replacement": gorm.Expr("CASE WHEN short_entry_address <> '' THEN TRUE ELSE FALSE END"),
			"short_entry_generation":        gorm.Expr("short_entry_generation + 1"),
		}).Error; err != nil {
			return err
		}
		return tx.Model(&entity.ScriptExchangeToken{}).Where("used_at IS NULL AND expires_at > ?", time.Now()).Update("expires_at", time.Now()).Error
	})
}

func matchingShortScripts(tx *gorm.DB, hosts []string) ([]int32, error) {
	ids := []int32{}
	if len(hosts) == 0 || !tx.Migrator().HasTable(&entity.UserScript{}) {
		return ids, nil
	}
	reserved := make(map[string]bool, len(hosts))
	for _, host := range hosts {
		reserved[host] = true
	}
	var rows []entity.UserScript
	err := tx.Select("id", "short_entry_address").Where("deleted_at IS NULL AND short_entry_needs_replacement = ? AND short_entry_address <> ''", false).FindInBatches(&rows, 500, func(batch *gorm.DB, _ int) error {
		for _, row := range rows {
			u, e := url.Parse(row.ShortEntryAddress)
			if e == nil && reserved[normalizePublicScriptHost(normalizeScriptLauncherHost(u.Host))] {
				ids = append(ids, row.ID)
			}
		}
		return nil
	}).Error
	return ids, err
}

func CountSiteConflicts(db *gorm.DB, values []string) (int, error) {
	hosts, e := normalizeSiteHosts(values)
	if e != nil {
		return 0, e
	}
	ids, e := matchingShortScripts(db, hosts)
	return len(ids), e
}
func pauseConflictingShortLinks(tx *gorm.DB, hosts []string) error {
	ids, e := matchingShortScripts(tx, hosts)
	if e != nil {
		return e
	}
	for len(ids) > 0 {
		n := min(400, len(ids))
		group := ids[:n]
		ids = ids[n:]
		current := tx.Model(&entity.UserScript{}).Select("short_entry_address_key").Where("id IN ?", group)
		if e := tx.Model(&entity.ScriptAddressReservation{}).Where("kind = ? AND script_id IN ? AND address_key IN (?)", scriptAddressShort, group, current).Update("script_id", blockedScriptAddressOwnerID).Error; e != nil {
			return e
		}
		if e := tx.Model(&entity.UserScript{}).Where("id IN ?", group).Updates(map[string]any{
			"short_entry_needs_replacement": true, "short_entry_generation": gorm.Expr("short_entry_generation+1"),
		}).Error; e != nil {
			return e
		}
		if e := tx.Model(&entity.ScriptExchangeToken{}).Where("script_id IN ? AND used_at IS NULL AND launch_address <> ''", group).Update("expires_at", time.Now()).Error; e != nil {
			return e
		}
	}
	return nil
}

// The existing lease remains bound to its original origin and identity.
// Explicit administrator denials still apply to running clients.
func validateExistingLeaseDomain(db *gorm.DB, script entity.UserScript, session entity.ScriptRunSession) error {
	if session.EndOriginHash == "" || session.SourceZoneHash == "" {
		return validateScriptLauncherDomainWithDB(db, script, session.LaunchAddress)
	}
	settings, err := GetScriptDomainSettingsWithDB(db)
	if err != nil {
		return err
	}
	if err = settings.validateIssuerDomain(script); err != nil {
		return err
	}
	if session.LaunchAddress != "" {
		u, e := url.Parse(session.LaunchAddress)
		if e != nil || u.Host == "" {
			return ErrScriptDomainUnavailable
		}
		if scriptEndOriginHash(session.LaunchAddress) != session.EndOriginHash {
			return ErrScriptDomainUnavailable
		}
		return settings.validateHostNotDenied(u.Host)
	}
	return nil
}

type ReplaceScriptLinkInput struct {
	Kind         string `json:"kind"`
	Revision     string `json:"revision"`
	Address      string `json:"address"`
	DomainFormat string `json:"domainFormat"`
	RequestHost  string `json:"-"`
	RequestHTTPS bool   `json:"-"`
}

// Replacing an address never renews an authorization window or refunds uses.
func ReplaceScriptLinkWithDB(db *gorm.DB, operator entity.User, id int32, input ReplaceScriptLinkInput) (ScriptListItem, error) {
	linkPolicyMu.RLock()
	defer linkPolicyMu.RUnlock()
	if input.Kind != "short" && input.Kind != "launcher" {
		return ScriptListItem{}, ErrScriptShortAddressInvalid
	}
	var item ScriptListItem
	err := db.Session(&gorm.Session{NewDB: true}).Transaction(func(tx *gorm.DB) error {
		var script entity.UserScript
		q := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND user_id = ? AND deleted_at IS NULL", id, operator.ID)
		if err := q.Take(&script).Error; err != nil {
			return ErrScriptNotFound
		}
		if input.Revision != scriptLinkRevision(script) {
			return ErrLinkReplacementRequired
		}
		updates := map[string]any{}
		if !script.Enabled || script.EscrowClosingAt != nil ||
			(input.Kind == "short" && normalizeScriptScheme(script.Scheme) != "https") ||
			!scriptLauncherSchemeAllowed(script) {
			return ErrScriptNotFound
		}
		short := input.Kind == "short"
		previousShortAddress := script.ShortEntryAddress
		var nextShortAddress string
		// Renewing a link never renews its grant. Even an expired or
		// revoked grant must be able to leave replacement_required.
		if short {
			if script.ShortEntryAddress == "" {
				return ErrScriptNotFound
			}
			inputCfg := ConfigureScriptShortAuthorizationInput{Address: input.Address, DomainFormat: input.DomainFormat, RequestHost: input.RequestHost, RequestHTTPS: input.RequestHTTPS}
			if strings.TrimSpace(input.Address) != "" {
				candidate, _, e := validateScriptShortAddressWithDB(tx, input.Address, input.RequestHost)
				if e != nil {
					return e
				}
				if candidate == script.ShortEntryAddress {
					return ErrScriptShortAddressInUse
				}
				_, _, candidateKey := parseScriptReservedAddress(candidate)
				if e := releaseReclaimableShortAddressInTx(tx, id, candidateKey); e != nil {
					return e
				}
				if e = checkScriptAddressAvailable(tx, candidate, scriptAddressShort, 0); e != nil {
					return e
				}
			}
			address, key, e := allocateScriptShortAddress(tx, id, inputCfg)
			if e != nil {
				return e
			}
			if address == script.ShortEntryAddress {
				return ErrScriptShortAddressInUse
			}
			if e := validateScriptLaunchActorWithDB(tx, script, address); e != nil {
				return e
			}
			nextShortAddress = address
			updates["short_entry_address"] = address
			if script.ShortEntryAddressKey != nil {
				updates["short_entry_address_key"] = key
			}
			updates["short_entry_generation"] = script.ShortEntryGeneration + 1
			updates["short_entry_needs_replacement"] = false
			updates["short_entry_protocol_version"] = 2
		} else {
			locator, e := rotateScriptLocatorInTx(tx, script)
			if e != nil {
				return e
			}
			script.LauncherLocator = &locator
			if e := validateScriptLaunchActorWithDB(tx, script); e != nil {
				return e
			}
			updates["launcher_locator"], updates["launcher_bearer_enabled"] = locator, true
			updates["instruction"] = BuildScriptCommandURL(script)
			updates["launcher_generation"] = script.LauncherGeneration + 1
			updates["launcher_needs_replacement"] = false
			updates["launcher_protocol_version"] = 2
		}
		ticket := tx.Model(&entity.ScriptExchangeToken{}).Where("script_id=? AND used_at IS NULL", id)
		if short {
			ticket = ticket.Where("launch_address <> ''")
		} else {
			ticket = ticket.Where("launch_address = ''")
		}
		if err := ticket.Update("expires_at", time.Now()).Error; err != nil {
			return err
		}
		result := tx.Model(&entity.UserScript{}).Where("id=? AND long_address_id=? AND launcher_generation=? AND short_entry_generation=?", id, script.LongAddressID, script.LauncherGeneration, script.ShortEntryGeneration).Updates(updates)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrLinkReplacementRequired
		}
		if short && previousShortAddress != "" && nextShortAddress != "" && nextShortAddress != previousShortAddress {
			if err := releaseOwnedShortAddressInTx(tx, id, previousShortAddress); err != nil {
				return err
			}
		}
		var e error
		item, e = loadScriptListItemWithDB(tx, id, script.UserID)
		return e
	})
	return item, err
}
