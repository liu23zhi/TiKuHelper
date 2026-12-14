package registry

import (
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
)

// Start from an existing site with an immutable notice, a receipt and an
// active ordinary device. Startup must not infer a switch position for it.
func TestMariaDBExtensionSwitchUpgradeAndDedup(t *testing.T) {
	db := mysqlTestFreshDB(t)
	if err := db.AutoMigrate(&entity.SystemSetting{}, &entity.User{}, &entity.AccessToken{},
		&entity.AccountDeviceBinding{}, &entity.DeviceLifecycleLock{}, &entity.UserBan{}, &entity.UserDeviceBlock{}, &entity.BlacklistEntry{},
		&entity.AgreementHead{}, &entity.AgreementDraft{}, &entity.AgreementRelease{}, &entity.AgreementDevice{}, &entity.AgreementDecision{},
		&entity.AgreementConsent{}, &entity.AgreementWebConsent{}, &entity.BillingRecord{}, &entity.Ticket{}, &entity.LocationCache{}, &entity.IPSegment{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&entity.AgreementHead{ID: 1}).Error; err != nil {
		t.Fatal(err)
	}
	store := service.AgreementStore{DB: db}
	publish := func(content entity.AgreementContent) {
		t.Helper()
		draft, err := store.SaveDraft(0, 0, content)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = store.Publish(draft.ID, draft.Revision); err != nil {
			t.Fatal(err)
		}
	}
	old := legacyDefaultTemplate(t, "v1.2-retention")
	publish(old)
	const id = "migration-device"
	seed := func(key string) service.AgreementCredentials {
		t.Helper()
		user := entity.User{Username: key, Role: "user", Status: "enabled"}
		if err := db.Create(&user).Error; err != nil {
			t.Fatal(err)
		}
		token := entity.AccessToken{UserID: user.ID, TokenHash: service.AgreementContentHash(key), Status: "enabled"}
		if err := db.Create(&token).Error; err != nil {
			t.Fatal(err)
		}
		binding := entity.AccountDeviceBinding{UserID: user.ID, DeviceID: id, ClientInstance: "migration-instance", OwnerKind: "token", TokenID: token.ID, LastSeenAt: time.Now()}
		if err := db.Create(&binding).Error; err != nil {
			t.Fatal(err)
		}
		_, secret, err := store.Enroll()
		if err != nil {
			t.Fatal(err)
		}
		return service.AgreementCredentials{Authorization: "Bearer " + key, Secret: secret, IP: "127.0.0.1"}
	}
	a := seed("switch-a")
	if _, err := store.Accept(a, old.Version); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := EnsureAgreementSchema(db); err != nil {
			t.Fatal(err)
		}
		if err := EnsureDefaultAgreementRelease(db); err != nil {
			t.Fatal(err)
		}
	}
	if current, err := store.Current(); err != nil || current.Body != old.Body {
		t.Fatal("startup replaced the published notice", err)
	}
	requireCount := func(row any, want int64) {
		t.Helper()
		var n int64
		if err := db.Model(row).Count(&n).Error; err != nil || n != want {
			t.Fatalf("rows of %T: got %d, want %d: %v", row, n, want, err)
		}
	}
	requireCount(&entity.ExtensionSwitchState{}, 0)
	requireCount(&entity.ExtensionSwitchHour{}, 0)
	requireCount(&entity.AgreementConsent{}, 1)
	publish(service.ApprovedDiagnosticAgreementTemplate())
	policy := func() error { return nil }
	for i := 0; i < 2; i++ {
		credential := a
		if i == 1 {
			credential = seed("switch-b")
		}
		if _, err := store.Accept(credential, service.ApprovedDiagnosticAgreementVersion); err != nil {
			t.Fatal(err)
		}
		if err := store.LinkExtensionSwitch(credential, id, "migration-instance", policy); err != nil {
			t.Fatal(err)
		}
		for _, change := range []bool{false, true, true} {
			if err := store.ReportExtensionSwitch(credential, service.ExtensionSwitchReport{DeviceID: id, Enabled: true, Changed: change}, policy); err != nil {
				t.Fatal(err)
			}
		}
	}
	requireCount(&entity.ExtensionSwitchState{}, 1)
	requireCount(&entity.ExtensionSwitchHour{}, 1)
	requireCount(&entity.AccountDeviceBinding{}, 2)
	all, err := service.BuildUserPortraitWithDB(db, service.PortraitScope{})
	if err != nil || all.ExtensionSwitchTotals == nil || all.ExtensionSwitchTotals.Enabled != 1 || all.ExtensionSwitchTotals.Disabled != 0 {
		t.Fatal("wrong active device total", err)
	}

	var state entity.ExtensionSwitchState
	if err := db.First(&state).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := service.UnbindDeviceBindingWithDB(db, state.BindingID, time.Now()); err != nil {
		t.Fatal(err)
	}
	requireCount(&entity.ExtensionSwitchState{}, 0)
	var history entity.ExtensionSwitchHour
	if err := db.First(&history).Error; err != nil || history.DeviceKey == state.DeviceKey {
		t.Fatal("history reused the live device key", err)
	}
	if err := db.Model(&entity.ExtensionSwitchHour{}).Where("device_key = ?", history.DeviceKey).UpdateColumn("last_day", 0).Error; err != nil {
		t.Fatal(err)
	}
	all, err = service.BuildUserPortraitWithDB(db, service.PortraitScope{})
	if err != nil || all.ExtensionSwitchTotals == nil || all.ExtensionSwitchTotals.Enabled+all.ExtensionSwitchTotals.Disabled != 0 {
		t.Fatal("unbound device counted", err)
	}
	var recent, lifetime int64
	for i, h := range all.ExtensionSwitchTotals.Hours {
		recent += h.Devices
		lifetime += all.ExtensionSwitchTotals.AllHours[i].Devices
	}
	if recent != 0 || lifetime != 1 {
		t.Fatalf("after unbind: recent %d lifetime %d", recent, lifetime)
	}
}
