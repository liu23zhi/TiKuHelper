package service

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

// The old unkeyed digest is the input so even a device that no longer has
// a binding can be migrated without reconstructing the original identifier.
// The hour is part of the MAC, the date is not: deduplication survives both
// a new day and a rebind, with no shared identifier across different hours.
func switchHourKey(secret []byte, deviceDigest string, hour int) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("extension-switch-hour/v1\x00"))
	mac.Write([]byte{byte(hour)})
	mac.Write([]byte(deviceDigest))
	return "h1-" + base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(mac.Sum(nil))
}

var errSwitchHistoryKey = errors.New("extension switch history key missing or invalid")

func readSwitchHistoryKey(db *gorm.DB) ([]byte, error) {
	var row entity.ExtensionSwitchHistoryKey
	r := db.Where("id = 1").Limit(1).Find(&row)
	if r.Error != nil {
		return nil, r.Error
	}
	if r.RowsAffected == 0 {
		return nil, nil
	}
	if len(row.Material) != sha256.Size {
		return nil, errSwitchHistoryKey
	}
	return row.Material, nil
}

// InitializeExtensionSwitchPrivacy runs during startup before serving requests.
// Serialize upgrades on the existing agreement head. Commit the key, the
// historical conversion and removal of obsolete associations together.
func InitializeExtensionSwitchPrivacy(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if _, err := publicationHead(tx, ClientKindExtension, "UPDATE"); err != nil {
			return err
		}
		secret, err := readSwitchHistoryKey(tx)
		if err != nil {
			return err
		}
		if secret == nil {
			// Lost keys cannot be silently regenerated: that would count the
			// same device twice. A fresh or v1.3 database has no keyed rows.
			var existing entity.ExtensionSwitchHour
			r := tx.Where("device_key >= ?", "h").Limit(1).Find(&existing)
			if r.Error != nil {
				return r.Error
			}
			if r.RowsAffected != 0 {
				return errSwitchHistoryKey
			}
			secret = make([]byte, sha256.Size)
			if _, err = rand.Read(secret); err != nil {
				return err
			}
			key := entity.ExtensionSwitchHistoryKey{ID: 1, Material: secret}
			if err = tx.Session(&gorm.Session{Logger: logger.Discard}).Create(&key).Error; err != nil {
				return err
			}
		}
		if err = migrateSwitchHours(tx, secret, time.Now()); err != nil {
			return err
		}
		// An old release left the full state behind when a binding ceased
		// to be active. A fresh installation creates the device pool later.
		var state entity.ExtensionSwitchState
		r := tx.Select("binding_id").Limit(1).Find(&state)
		if r.Error != nil || r.RowsAffected == 0 {
			return r.Error
		}
		current := tx.Model(&entity.AccountDeviceBinding{}).Select("1").
			Joins("JOIN users u ON u.id = account_device_bindings.user_id AND u.deleted_at IS NULL").
			Where("account_device_bindings.id = extension_switch_states.binding_id").
			Where("account_device_bindings.d04_generation = extension_switch_states.binding_generation")
		return tx.Where("NOT EXISTS (?)", ActiveOrdinaryDeviceBindings(tx, current)).
			Delete(&entity.ExtensionSwitchState{}).Error
	})
}

func migrateSwitchHours(tx *gorm.DB, secret []byte, now time.Time) error {
	// The legacy column is lowercase hexadecimal. The h1- prefix sorts
	// after it so subsequent starts can use an empty primary-key range.
	firstDay := switchFirstDay(now)
	for {
		var old []entity.ExtensionSwitchHour
		if err := tx.Where("device_key < ?", "h").Limit(256).Find(&old).Error; err != nil || len(old) == 0 {
			return err
		}
		next := make([]entity.ExtensionSwitchHour, len(old))
		for i, row := range old {
			digest, err := hex.DecodeString(row.DeviceKey)
			if err != nil || len(digest) != sha256.Size || row.Hour < 0 || row.Hour > 23 {
				return errors.New("invalid legacy extension switch hour")
			}
			row.DeviceKey = switchHourKey(secret, row.DeviceKey, row.Hour)
			if row.LastDay < firstDay {
				row.LastDay = 0
			}
			next[i] = row
		}
		// A restored or mixed-version database can already contain the same
		// keyed bucket. Keep the newer date, and never append a second device.
		update := gorm.Expr("MAX(last_day, excluded.last_day)")
		if tx.Dialector.Name() == "postgres" {
			update = gorm.Expr("GREATEST(extension_switch_hours.last_day, excluded.last_day)")
		} else if tx.Dialector.Name() == "mysql" {
			update = gorm.Expr("GREATEST(last_day, VALUES(last_day))")
		}
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "device_key"}, {Name: "hour"}},
			DoUpdates: clause.Assignments(map[string]any{"last_day": update}),
		}).Create(&next).Error; err != nil {
			return err
		}
		if r := tx.Delete(&old); r.Error != nil {
			return r.Error
		} else if r.RowsAffected != int64(len(old)) {
			return errors.New("incomplete extension switch hour migration")
		}
	}
}
