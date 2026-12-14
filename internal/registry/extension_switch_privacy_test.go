package registry

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

func TestSQLiteExtensionSwitchPrivacyUpgrade(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	handle, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	handle.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = handle.Close() })
	checkExtensionSwitchPrivacyUpgrade(t, db)
}

func TestMariaDBExtensionSwitchPrivacyUpgrade(t *testing.T) {
	checkExtensionSwitchPrivacyUpgrade(t, mysqlTestFreshDB(t))
}

func checkExtensionSwitchPrivacyUpgrade(t *testing.T, db *gorm.DB) {
	t.Helper()
	// Pre-upgrade rows used the same unkeyed digest in both tables, even
	// for devices whose binding was subsequently revoked or removed.
	if err := db.AutoMigrate(&entity.User{}, &entity.UserDeviceBlock{}, &entity.AccountDeviceBinding{}, &entity.ExtensionSwitchState{}, &entity.ExtensionSwitchHour{}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	today := now.In(time.FixedZone("CST", 8*3600))
	date := today.Year()*10000 + int(today.Month())*100 + today.Day()
	create := func(record any) {
		t.Helper()
		if err := db.Create(record).Error; err != nil {
			t.Fatal(err)
		}
	}
	user := entity.User{Username: "switch-active", Role: "user", Status: "enabled"}
	create(&user)
	var before []entity.ExtensionSwitchState
	for i, name := range []string{"live", "revoked", "rebound", "missing", "blocked"} {
		b := entity.AccountDeviceBinding{ID: int64(i + 1), UserID: user.ID, DeviceID: name, OwnerKind: "token", LastSeenAt: now}
		switch name {
		case "revoked":
			b.RevokedAt = &now
		case "rebound":
			b.D04Generation = 1
		case "blocked":
			create(&entity.UserDeviceBlock{UserID: user.ID, DeviceID: name})
		}
		if name != "missing" {
			create(&b)
		}
		row := entity.ExtensionSwitchState{DeviceKey: service.AgreementContentHash("extension-device:" + name),
			InstallationKey: service.AgreementContentHash("proof:" + name), BindingID: b.ID, Enabled: true, ReceivedUS: now.UnixMicro()}
		create(&row)
		before = append(before, row)
	}
	hours := []entity.ExtensionSwitchHour{
		{DeviceKey: before[1].DeviceKey, Hour: 0, LastDay: date},
		{DeviceKey: before[1].DeviceKey, Hour: 13, LastDay: 20010101},
		{DeviceKey: before[0].DeviceKey, Hour: 0, LastDay: date},
	}
	// Cross a batch boundary with no corresponding active devices.
	for i := 0; i < 260; i++ {
		hours = append(hours, entity.ExtensionSwitchHour{DeviceKey: service.AgreementContentHash(fmt.Sprint(i)), Hour: 9})
	}
	create(&hours)
	upgrade := func() []entity.ExtensionSwitchHour {
		t.Helper()
		if err := EnsureAgreementSchema(db); err != nil {
			t.Fatal(err)
		}
		var current []entity.ExtensionSwitchState
		if err := db.Find(&current).Error; err != nil || !reflect.DeepEqual(current, before[:1]) {
			t.Fatal("upgrade retained a detached identity or altered the active state", err)
		}
		var got []entity.ExtensionSwitchHour
		if err := db.Order("device_key, hour").Find(&got).Error; err != nil || len(got) != len(hours) {
			t.Fatal("unexpected historical population", len(got), err)
		}
		return got
	}
	converted := upgrade()
	seen := make(map[string]bool)
	for _, h := range converted {
		if !strings.HasPrefix(h.DeviceKey, "h1-") || seen[h.DeviceKey] || h.Hour == 0 && h.LastDay != date || h.Hour != 0 && h.LastDay != 0 {
			t.Fatal("raw or cross-hour identifier, or wrong retention after migration")
		}
		seen[h.DeviceKey] = true
	}
	// A second startup also handles a restored duplicate without counting
	// twice or replacing the newer date with the older one.
	duplicate := hours[0]
	duplicate.LastDay = 0
	create(&duplicate)
	if !reflect.DeepEqual(upgrade(), converted) {
		t.Fatal("migration changed already protected historical data")
	}
	if err := db.Delete(&entity.ExtensionSwitchHistoryKey{}, 1).Error; err != nil {
		t.Fatal(err)
	}
	if err := EnsureAgreementSchema(db); err == nil {
		t.Fatal("a lost key was silently replaced")
	}
	var count int64
	if err := db.Model(&entity.ExtensionSwitchHistoryKey{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatal("unexpected replacement key", err)
	}
}
