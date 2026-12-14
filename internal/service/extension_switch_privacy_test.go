package service

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
)

func TestExtensionSwitchUnlinkedHistoryAndRebind(t *testing.T) {
	s := switchFixture(t)
	_, cred := decisionFixtureDevice(t, s, decisionFixtureOwner(t, s.DB, "switch-privacy"))
	d04TestApplyDecision(t, s, cred, "accept", decisionFirst)
	const id = "rebound-extension"
	owner := d04TestLegacyAdmit(t, s, cred, id)
	key := extensionSwitchDeviceKey(id)
	now := time.Now().In(switchZone)
	// Include both a matching legacy bucket and one for another hour.
	hours := []entity.ExtensionSwitchHour{
		{DeviceKey: key, Hour: now.Hour(), LastDay: switchDay(now)},
		{DeviceKey: key, Hour: (now.Hour() + 1) % 24, LastDay: switchDay(now)},
	}
	if err := s.DB.Create(&hours).Error; err != nil {
		t.Fatal(err)
	}
	if err := InitializeExtensionSwitchPrivacy(s.DB); err != nil {
		t.Fatal(err)
	}
	report := func() {
		t.Helper()
		err := s.ReportExtensionSwitch(cred, ExtensionSwitchReport{DeviceID: id, Enabled: true, Changed: true}, func() error { return nil })
		if err != nil {
			t.Fatal(err)
		}
	}
	report()
	var first []entity.ExtensionSwitchHour
	if err := s.DB.Find(&first).Error; err != nil || len(first) != 2 || first[0].DeviceKey == key || first[1].DeviceKey == key || first[0].DeviceKey == first[1].DeviceKey {
		t.Fatal("report was not deduplicated with migrated per-hour keys", err)
	}
	if ok, err := RevokeDeviceBinding(s.DB, owner, id, entity.DeviceBindingRevokeReasonUserRemoved); err != nil || !ok {
		t.Fatal("could not release device", err)
	}
	d04TestRowCount(t, s.DB, &entity.ExtensionSwitchState{}, 0)
	d04TestRowCount(t, s.DB, &entity.ExtensionSwitchHour{}, 2)
	d04TestLegacyAdmit(t, s, cred, id)
	if p := switchProfile(t, s.DB, owner, time.Now()); p.ExtensionSwitch != nil || p.ExtensionSwitchUnavailable {
		t.Fatal("rebind recovered previous state")
	}
	report()
	d04TestRowCount(t, s.DB, &entity.ExtensionSwitchHour{}, 2)
	d04TestRowCount(t, s.DB, &entity.ExtensionSwitchState{}, 1)
	t.Run("independent database", func(t *testing.T) {
		other := switchFixture(t)
		otherSecret, err := readSwitchHistoryKey(other.DB)
		if err != nil || switchHourKey(otherSecret, key, first[0].Hour) == first[0].DeviceKey {
			t.Fatal("history linkable across installations", err)
		}
	})
}

func TestExtensionSwitchInvalidKeyDoesNotStoreUnprotectedData(t *testing.T) {
	s := switchFixture(t)
	_, cred := decisionFixtureDevice(t, s, decisionFixtureOwner(t, s.DB, "switch-invalid-key"))
	d04TestApplyDecision(t, s, cred, "accept", decisionFirst)
	const id = "device-with-damaged-key"
	d04TestLegacyAdmit(t, s, cred, id)
	if err := s.DB.Model(&entity.ExtensionSwitchHistoryKey{}).Where("id=1").UpdateColumn("material", []byte("invalid")).Error; err != nil {
		t.Fatal(err)
	}
	if err := InitializeExtensionSwitchPrivacy(s.DB); !errors.Is(err, errSwitchHistoryKey) {
		t.Fatal("invalid key replaced", err)
	}
	if err := s.ReportExtensionSwitch(cred, ExtensionSwitchReport{DeviceID: id, Enabled: true, Changed: true}, func() error { return nil }); !errors.Is(err, errSwitchHistoryKey) {
		t.Fatal("report was accepted without a working key", err)
	}
	d04TestRowCount(t, s.DB, &entity.ExtensionSwitchState{}, 0)
	d04TestRowCount(t, s.DB, &entity.ExtensionSwitchHour{}, 0)
}

func TestExtensionSwitchLegacyConsentDoesNotSignUpdatedPrivacyNotice(t *testing.T) {
	body, err := os.ReadFile("testdata/diagnostic-v1.3-extension.txt")
	if err != nil {
		t.Fatal(err)
	}
	old := entity.AgreementContent{Version: legacyExtensionVersion, Summary: approvedDiagnosticAgreementSummary, Body: string(body)}
	s := switchFixtureWithTemplate(t, old)
	_, cred := decisionFixtureDevice(t, s, decisionFixtureOwner(t, s.DB, "switch-prior"))
	d04TestApplyDecision(t, s, cred, "accept", decisionFirst)
	const id = "legacy-privacy"
	d04TestLegacyAdmit(t, s, cred, id)
	send := func() error {
		return s.ReportExtensionSwitch(cred, ExtensionSwitchReport{DeviceID: id, Enabled: true, Changed: true}, func() error { return nil })
	}
	if err := send(); err != nil {
		t.Fatal("prior published notice no longer accepted", err)
	}
	decisionFixturePublish(t, s, ApprovedDiagnosticAgreementTemplate())
	if err := send(); !errors.Is(err, ErrDiagnosticConsent) {
		t.Fatal("prior consent inherited", err)
	}
}

func TestExtensionSwitchDatesExpiredBeforeStartupReturns(t *testing.T) {
	db := switchFixture(t).DB
	if err := db.AutoMigrate(&entity.AgreementWebConsent{}); err != nil {
		t.Fatal(err)
	}
	key, err := readSwitchHistoryKey(db)
	if err != nil {
		t.Fatal(err)
	}
	row := entity.ExtensionSwitchHour{DeviceKey: switchHourKey(key, extensionSwitchDeviceKey("fixture"), 9), Hour: 9, LastDay: 20010101}
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	stop := StartWebAgreementReceiptCleanup(db)
	defer stop()
	var got entity.ExtensionSwitchHour
	if err := db.First(&got).Error; err != nil || got.LastDay != 0 || got.DeviceKey != row.DeviceKey || got.Hour != row.Hour {
		t.Fatal("old date was not cleared at startup or history key changed", err)
	}
}
