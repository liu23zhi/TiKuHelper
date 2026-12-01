package service

import (
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

func TestD04BindingGenerationIncrementsOnlyOnRestore(t *testing.T) {
	for _, path := range []string{"ordinary rebind", "explicit administrative restore"} {
		t.Run(path, func(t *testing.T) {
			db := newDevicePoolTestDB(t)
			raw, err := db.DB()
			if err != nil {
				t.Fatal(err)
			}
			raw.SetMaxOpenConns(1)
			t.Cleanup(func() { _ = raw.Close() })
			if !db.Migrator().HasColumn(entity.TableNameAccountDeviceBinding, "d04_generation") {
				if err := db.Exec("ALTER TABLE account_device_bindings ADD COLUMN d04_generation bigint NOT NULL DEFAULT 0").Error; err != nil {
					t.Fatal(err)
				}
			}
			if err := db.AutoMigrate(&entity.UserBan{}); err != nil {
				t.Fatal(err)
			}
			const userID = 11
			const deviceID = "generation-test-device"
			seedDevicePoolUser(t, db, userID, 0)
			if err := db.Table(entity.TableNameUser).Where("id = ?", userID).Updates(map[string]any{"status": "enabled", "device_limit_override": 5}).Error; err != nil {
				t.Fatal(err)
			}
			if err := persistDeviceBinding(db, userID, deviceID, DeviceBindingRegisterOptions{}); err != nil {
				t.Fatal(err)
			}
			query := func() *gorm.DB {
				return db.Table(entity.TableNameAccountDeviceBinding).Where("user_id = ? AND device_id = ?", userID, deviceID)
			}
			assertBinding := func(want int64, revoked bool) {
				t.Helper()
				var got struct {
					D04Generation int64
					RevokedAt     *time.Time
				}
				if err := query().Select("d04_generation, revoked_at").Take(&got).Error; err != nil {
					t.Fatal(err)
				}
				if got.D04Generation != want || (got.RevokedAt != nil) != revoked {
					t.Fatalf("generation=%d revoked=%t; want generation=%d revoked=%t", got.D04Generation, got.RevokedAt != nil, want, revoked)
				}
			}
			assertBinding(0, false)
			at := time.Now().UTC().Add(-time.Hour)
			if err := query().Updates(map[string]any{"revoked_at": at, "revoked_reason": entity.DeviceBindingRevokeReasonDeviceBanned}).Error; err != nil {
				t.Fatal(err)
			}
			assertBinding(0, true)

			switch path {
			case "ordinary rebind":
				err = db.Transaction(func(tx *gorm.DB) error {
					return persistDeviceBinding(tx, userID, deviceID, DeviceBindingRegisterOptions{})
				})
			case "explicit administrative restore":
				var row entity.AccountDeviceBinding
				if err := query().Take(&row).Error; err != nil {
					t.Fatal(err)
				}
				err = db.Transaction(func(tx *gorm.DB) error {
					status, reason, err := restoreSelectedDeviceBinding(tx, row, time.Now().UTC())
					if err == nil && (status != "restored" || reason != "") {
						t.Fatalf("restore rejected unexpectedly: %s/%s", status, reason)
					}
					return err
				})
			}
			if err != nil {
				t.Fatal(err)
			}
			assertBinding(1, false)
			if err := persistDeviceBinding(db, userID, deviceID, DeviceBindingRegisterOptions{}); err != nil {
				t.Fatal(err)
			}
			assertBinding(1, false)
		})
	}
}
