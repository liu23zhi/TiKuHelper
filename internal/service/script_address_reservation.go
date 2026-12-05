package service

import (
	"errors"
	"net/url"
	"strconv"
	"strings"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	scriptAddressFull           = "full"
	scriptAddressShort          = "short"
	blockedScriptAddressOwnerID = 0
	scriptAddressBackfillKey    = "script_address_reservations_backfilled_v1"
	scriptAddressReleaseKey     = "deleted_script_addresses_released_v1"
)

// BackfillScriptAddressReservationsWithDB runs at startup before an exchange
// request can clean up old tickets. Conflicting historical owners leave a
// reservation with no owner, so neither can claim the address again. Deleted
// owners no longer reserve any current or historical addresses.
func BackfillScriptAddressReservationsWithDB(db *gorm.DB) error {
	_, done, err := getSystemSettingByKey(db, scriptAddressBackfillKey)
	if err != nil {
		return err
	}
	_, released, err := getSystemSettingByKey(db, scriptAddressReleaseKey)
	if err != nil {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		// The v1 completion marker only describes rows present at that
		// startup. An older node can still have soft-deleted a row later.
		if err := backfillDeletedScriptAddressReleaseInTx(tx); err != nil {
			return err
		}
		if !released {
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&entity.SystemSetting{Key: scriptAddressReleaseKey, Value: "1"}).Error; err != nil {
				return err
			}
		}
		if done {
			return nil
		}
		preserve := func(address string, scriptID int32) error {
			_, _, key := parseScriptReservedAddress(address)
			if key == "" {
				return nil
			}
			err := reserveScriptAddress(tx, address, scriptAddressShort, scriptID)
			if errors.Is(err, ErrScriptShortAddressInUse) {
				return tx.Model(&entity.ScriptAddressReservation{}).Where("address_key = ?", key).
					Updates(map[string]any{"script_id": blockedScriptAddressOwnerID, "kind": scriptAddressShort}).Error
			}
			return err
		}
		var scripts []entity.UserScript
		result := tx.Select("id", "short_entry_address").Where("deleted_at IS NULL AND short_entry_address <> ''").
			FindInBatches(&scripts, 500, func(_ *gorm.DB, _ int) error {
				for _, script := range scripts {
					if err := preserve(script.ShortEntryAddress, script.ID); err != nil {
						return err
					}
				}
				return nil
			})
		if result.Error != nil {
			return result.Error
		}
		var tickets []entity.ScriptExchangeToken
		liveScripts := tx.Model(&entity.UserScript{}).Select("id").Where("deleted_at IS NULL")
		result = tx.Select("id", "script_id", "launch_address").
			Where("launch_address <> '' AND script_id IN (?)", liveScripts).
			FindInBatches(&tickets, 500, func(_ *gorm.DB, _ int) error {
				for _, ticket := range tickets {
					if err := preserve(ticket.LaunchAddress, ticket.ScriptID); err != nil {
						return err
					}
				}
				return nil
			})
		if result.Error != nil {
			return result.Error
		}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&entity.SystemSetting{Key: scriptAddressBackfillKey, Value: "1"}).Error
	})
}

func backfillDeletedScriptAddressReleaseInTx(tx *gorm.DB) error {
	// Skip clean tombstones on subsequent startups, but still detect one
	// whose address fields were cleared without clearing its reservations.
	owners := tx.Model(&entity.ScriptAddressReservation{}).Select("script_id").Where("script_id > 0")
	var scripts []entity.UserScript
	return tx.Select("id").Where("deleted_at IS NOT NULL").
		Where("(short_code NOT LIKE ? OR launcher_locator IS NOT NULL OR launcher_bearer_enabled = ? OR short_entry_address <> '' OR short_entry_address_key IS NOT NULL OR instruction <> '' OR id IN (?))", "~%", true, owners).
		FindInBatches(&scripts, 500, func(_ *gorm.DB, _ int) error {
			for _, script := range scripts {
				if err := releaseDeletedScriptAddressesInTx(tx, script.ID); err != nil {
					return err
				}
			}
			return nil
		}).Error
}

// An older instance can leave a deleted owner's reservation after the new
// instance has already run its startup repair. Recover the requested key in
// the authorization transaction, including legacy rows with only the unique
// short-entry column left. Unknown/ambiguous reservations aren't proof of a
// deleted owner and are left to the normal conflict check.
func releaseDeletedShortAddressInTx(tx *gorm.DB, key string) error {
	var reservation entity.ScriptAddressReservation
	if err := tx.Session(&gorm.Session{NewDB: true}).Select("script_id").Where("address_key = ?", key).Find(&reservation).Error; err != nil {
		return err
	}
	query := tx.Session(&gorm.Session{NewDB: true}).Select("id").Where("deleted_at IS NOT NULL")
	if reservation.ScriptID > 0 {
		query = query.Where("(short_entry_address_key = ? OR id = ?)", key, reservation.ScriptID)
	} else {
		query = query.Where("short_entry_address_key = ?", key)
	}
	var deleted []entity.UserScript
	if err := query.Clauses(clause.Locking{Strength: "UPDATE"}).Order("id").Find(&deleted).Error; err != nil {
		return err
	}
	for _, owner := range deleted {
		if err := releaseDeletedScriptAddressesInTx(tx, owner.ID); err != nil {
			return err
		}
	}
	return nil
}

// Release residual routing data without changing the original deletion
// timestamp or re-running wallet/lease finalization. Callers have selected an
// already-deleted script; reservations owned by a replacement are untouched.
func releaseDeletedScriptAddressesInTx(tx *gorm.DB, scriptID int32) error {
	fresh := tx.Session(&gorm.Session{NewDB: true})
	if err := fresh.Model(&entity.UserScript{}).Where("id = ? AND deleted_at IS NOT NULL", scriptID).
		UpdateColumns(deletedScriptAddressUpdates(scriptID)).Error; err != nil {
		return err
	}
	return releaseScriptAddressesInTx(fresh, scriptID)
}

func deletedScriptAddressUpdates(scriptID int32) map[string]any {
	// The internal short code is non-nullable. Release the original value
	// by moving the tombstone to a unique, non-routable namespace.
	return map[string]any{
		"short_code":              "~" + strconv.FormatInt(int64(scriptID), 10),
		"launcher_locator":        nil,
		"launcher_bearer_enabled": false,
		"short_entry_address":     "",
		"short_entry_address_key": nil,
		"instruction":             "",
	}
}

func releaseScriptAddressesInTx(tx *gorm.DB, scriptID int32) error {
	// Reservations with unknown/ambiguous provenance (owner 0) are not
	// deleted. A replacement may already own any formerly released address.
	return tx.Where("script_id = ?", scriptID).Delete(&entity.ScriptAddressReservation{}).Error
}

func parseScriptReservedAddress(address string) (host, path, key string) {
	parsed, err := url.Parse(address)
	if err != nil || parsed.Host == "" {
		return "", "", ""
	}
	host = normalizeScriptLauncherHost(parsed.Host)
	path, err = cleanScriptRequestPath(parsed.Path)
	if host == "" || err != nil {
		return "", "", ""
	}
	return host, path, shortEntryAddressKey(host, path)
}

func checkScriptAddressAvailable(db *gorm.DB, address, kind string, scriptID int32) error {
	host, path, key := parseScriptReservedAddress(address)
	if key == "" {
		return ErrScriptShortAddressInvalid
	}
	var reservation entity.ScriptAddressReservation
	err := db.Where("address_key = ?", key).Take(&reservation).Error
	if err == nil && (reservation.ScriptID == blockedScriptAddressOwnerID || reservation.ScriptID != scriptID || reservation.Kind != kind) {
		return ErrScriptShortAddressInUse
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	// Existing installations may have live addresses assigned before reservations
	// were introduced. Replacement saves the old address before writing the new one.
	short := db.Model(&entity.UserScript{}).Where("deleted_at IS NULL AND short_entry_address = ?", "https://"+host+path)
	if kind == scriptAddressShort {
		short = short.Where("id <> ?", scriptID)
	}
	var count int64
	if err := short.Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return ErrScriptShortAddressInUse
	}
	var locator string
	if path == "" {
		locator, _, _ = strings.Cut(host, ".")
	} else {
		segments := scriptPathSegments(path)
		locator = segments[len(segments)-1]
	}
	if isScriptLauncherLocator(locator) {
		existing, err := findGeneratedScriptLauncherWithDB(db, host, path, locator)
		if err == nil && existing.DeletedAt == nil && (kind != scriptAddressFull || existing.ID != scriptID) {
			return ErrScriptShortAddressInUse
		}
		if err != nil && !errors.Is(err, ErrScriptNotFound) {
			return err
		}
		return nil
	}
	if !isScriptShortCodeSegment(locator) {
		return nil
	}
	var existing entity.UserScript
	err = db.Where("short_code = ? AND launcher_locator IS NULL AND use_wildcard_domain = ? AND deleted_at IS NULL", locator, path == "").Take(&existing).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if kind == scriptAddressFull && existing.ID == scriptID {
		return nil
	}
	existingHost, _, _ := parseScriptReservedAddress(BuildScriptCommandURL(existing))
	if existingHost == host {
		return ErrScriptShortAddressInUse
	}
	return nil
}

// Insert or keep the reservation under the unique key inside the script write
// transaction. The locking read also sees a concurrent winner on MySQL, even
// if the earlier availability check used an older transaction snapshot.
func reserveScriptAddress(db *gorm.DB, address, kind string, scriptID int32) error {
	_, _, key := parseScriptReservedAddress(address)
	if key == "" {
		return ErrScriptShortAddressInvalid
	}
	reservation := entity.ScriptAddressReservation{AddressKey: key, ScriptID: scriptID, Kind: kind}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&reservation).Error; err != nil {
		return err
	}
	var stored entity.ScriptAddressReservation
	if err := db.Clauses(clause.Locking{Strength: "UPDATE"}).Where("address_key = ?", key).Take(&stored).Error; err != nil {
		return err
	}
	if stored.ScriptID != scriptID || stored.Kind != kind {
		return ErrScriptShortAddressInUse
	}
	return nil
}

func preservePreviousScriptAddress(db *gorm.DB, address, kind string, scriptID int32) error {
	if _, _, key := parseScriptReservedAddress(address); key == "" {
		return nil
	}
	// Some old rows could have already shared one address. Keeping the
	// existing reservation is enough to prevent it being handed out again.
	err := reserveScriptAddress(db, address, kind, scriptID)
	if errors.Is(err, ErrScriptShortAddressInUse) {
		return nil
	}
	return err
}
