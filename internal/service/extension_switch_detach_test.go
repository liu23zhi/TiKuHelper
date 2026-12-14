package service

import (
	"errors"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

func switchDetachFixture(t *testing.T, db *gorm.DB, owner int32, device string) entity.AccountDeviceBinding {
	t.Helper()
	row := entity.AccountDeviceBinding{DeviceID: device, UserID: owner, LastSeenAt: time.Now()}
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	state := entity.ExtensionSwitchState{BindingID: row.ID, DeviceKey: extensionSwitchDeviceKey(device), InstallationKey: agreementDigest("proof:" + device), Enabled: true, ReceivedUS: time.Now().UnixMicro()}
	if err := db.Create(&state).Error; err != nil {
		t.Fatal(err)
	}
	return row
}

func TestExtensionSwitchDetachRollsBackRevocationOnDeleteFailure(t *testing.T) {
	for _, method := range []string{"owner", "admin", "by-device", "idle", "ban-device", "archive"} {
		t.Run(method, func(t *testing.T) {
			db := switchFixture(t).DB
			user := entity.User{Username: "test-switch", Role: "user", Status: "enabled"}
			if err := db.Create(&user).Error; err != nil {
				t.Fatal(err)
			}
			row := switchDetachFixture(t, db, user.ID, "protected")
			sentinel := errors.New("interrupted current association delete")
			if err := db.Callback().Delete().Before("gorm:delete").Register("test:switch-delete", func(tx *gorm.DB) {
				if tx.Statement.Table == "extension_switch_states" {
					tx.AddError(sentinel)
				}
			}); err != nil {
				t.Fatal(err)
			}
			var err error
			switch method {
			case "owner":
				_, _, err = RemoveAccountDevice(db, row.ID, DeviceHistoryActor{UserID: user.ID, Username: user.Username})
			case "admin":
				_, err = UnbindDeviceBindingWithDB(db, row.ID, time.Now())
			case "by-device":
				_, err = RevokeAllDeviceBindings(db, row.DeviceID, entity.DeviceBindingRevokeReasonUserRemoved)
			case "idle":
				_, err = RunDeviceIdleRevokeOnce(db, time.Now().Add(DeviceIdleRevokeAfter+time.Hour))
			case "ban-device":
				_, err = BanDevice(db, DeviceBanRequest{DeviceID: row.DeviceID, Reason: "fixture"})
			case "archive":
				err = db.Transaction(func(tx *gorm.DB) error { return ArchiveUserInTx(tx, user, entity.UserArchivedReasonAdminDelete, 123) })
			}
			if !errors.Is(err, sentinel) {
				t.Fatalf("delete failure not returned: %v", err)
			}
			var got entity.AccountDeviceBinding
			if err := db.Take(&got, row.ID).Error; err != nil || got.RevokedAt != nil {
				t.Fatal("revoked despite failed detach", err)
			}
			var account entity.User
			if err := db.Take(&account, user.ID).Error; err != nil || account.Status != "enabled" {
				t.Fatal("account changed despite failed detach", err)
			}
			d04TestRowCount(t, db, &entity.ExtensionSwitchState{}, 1)
			d04TestRowCount(t, db, &entity.BlacklistEntry{}, 0)
		})
	}
}

func TestExtensionSwitchDetachOnlyRevokedBindings(t *testing.T) {
	db := switchFixture(t).DB
	actor := DeviceHistoryActor{UserID: 42, Username: "fixture"}
	now := time.Now()
	stale := switchDetachFixture(t, db, actor.UserID, "stale")
	fresh := switchDetachFixture(t, db, actor.UserID, "recent")
	hidden := switchDetachFixture(t, db, actor.UserID, "pre-upgrade")
	other := switchDetachFixture(t, db, actor.UserID+1, "other-owner")
	if err := db.Model(&stale).UpdateColumn("last_seen_at", now.Add(-DeviceIdleRevokeAfter-time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&hidden).UpdateColumns(map[string]any{"revoked_at": now, "revoked_reason": entity.DeviceBindingRevokeReasonUserRemoved}).Error; err != nil {
		t.Fatal(err)
	}
	if n, err := RunDeviceIdleRevokeOnce(db, now); err != nil || n != 1 {
		t.Fatal("wrong idle count", n, err)
	}
	if _, err := ClearDeviceHistory(db, hidden.ID, actor.UserID, actor); err != nil {
		t.Fatal(err)
	}
	var rows []entity.ExtensionSwitchState
	if err := db.Order("binding_id").Find(&rows).Error; err != nil || len(rows) != 2 || rows[0].BindingID != fresh.ID || rows[1].BindingID != other.ID {
		t.Fatal("unrelated device affected or stale state remains", err)
	}
	d04TestRowCount(t, db, &entity.AccountDeviceBinding{}, 4)
}

func TestExtensionSwitchFormerOwnerCannotDetachNewAssociation(t *testing.T) {
	db := switchFixture(t).DB
	const sameID = "shared-device"
	former := entity.AccountDeviceBinding{UserID: 100, DeviceID: sameID, LastSeenAt: time.Now()}
	if err := db.Create(&former).Error; err != nil {
		t.Fatal(err)
	}
	current := switchDetachFixture(t, db, 101, sameID)
	if removed, err := RevokeDeviceBinding(db, former.UserID, sameID, entity.DeviceBindingRevokeReasonUserRemoved); err != nil || !removed {
		t.Fatal(removed, err)
	}
	if _, err := ClearDeviceHistory(db, former.ID, former.UserID, DeviceHistoryActor{UserID: former.UserID, Username: "former"}); err != nil {
		t.Fatal(err)
	}
	var row entity.ExtensionSwitchState
	if err := db.First(&row).Error; err != nil || row.BindingID != current.ID {
		t.Fatal("a prior owner's history cleanup affected current state", err)
	}
}

func TestExtensionSwitchLegacyBlockFinalizesRevocation(t *testing.T) {
	db := switchFixture(t).DB
	binding := switchDetachFixture(t, db, 88, "before-atomic-blocks")
	block := entity.UserDeviceBlock{DeviceID: binding.DeviceID, UserID: binding.UserID, Reason: "legacy"}
	if err := db.Create(&block).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := UnblockAccountDevice(db, block.ID, DeviceHistoryActor{UserID: binding.UserID}); err != nil {
		t.Fatal(err)
	}
	d04TestRowCount(t, db, &entity.ExtensionSwitchState{}, 0)
	var saved entity.AccountDeviceBinding
	if err := db.Take(&saved, binding.ID).Error; err != nil || saved.RevokedAt == nil {
		t.Fatal("legacy account block resurrected a binding", err)
	}
}
