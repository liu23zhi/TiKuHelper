package service

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

func switchFixture(t *testing.T) AgreementStore {
	t.Helper()
	return switchFixtureWithTemplate(t, ApprovedDiagnosticAgreementTemplate())
}

func switchFixtureWithTemplate(t *testing.T, content entity.AgreementContent) AgreementStore {
	t.Helper()
	s := newD04DeviceBindingFixtureWithTemplate(t, content)
	if err := s.DB.AutoMigrate(&entity.ExtensionSwitchState{}, &entity.ExtensionSwitchHour{}, &entity.ExtensionSwitchHistoryKey{}); err != nil {
		t.Fatal(err)
	}
	if err := InitializeExtensionSwitchPrivacy(s.DB); err != nil {
		t.Fatal(err)
	}
	return s
}

func switchProfile(t *testing.T, db *gorm.DB, owner int32, now time.Time) UserPortrait {
	t.Helper()
	p := UserPortrait{TargetUserID: owner, GeneratedAt: now}
	fillExtensionSwitchPortrait(db, &p)
	return p
}

func TestExtensionSwitchBoundDeviceAndAccountHandover(t *testing.T) {
	s := switchFixture(t)
	const id = "extension-device-a"
	const other = "extension-device-b"
	policy := func() error { return nil }
	bearer := decisionFixtureOwner(t, s.DB, "switch-first")
	_, a := decisionFixtureDevice(t, s, bearer)
	_, sibling := decisionFixtureDevice(t, s, bearer)
	_, b := decisionFixtureDevice(t, s, decisionFixtureOwner(t, s.DB, "switch-second"))
	for _, cred := range []AgreementCredentials{a, sibling, b} {
		d04TestApplyDecision(t, s, cred, "accept", decisionFirst)
	}
	post := func(c AgreementCredentials, device string, enabled, changed bool, want error) {
		t.Helper()
		err := s.ReportExtensionSwitch(c, ExtensionSwitchReport{DeviceID: device, Enabled: enabled, Changed: changed}, policy)
		if !errors.Is(err, want) {
			t.Fatalf("report got %v want %v", err, want)
		}
	}
	ownerA := d04TestLegacyAdmit(t, s, a, id)
	// A historical device can associate on its own first valid report. Never
	// register an arbitrary ID or use one proof to claim a second device.
	post(a, id, true, false, nil)
	post(a, other, true, true, ErrExtensionSwitchBinding)
	d04TestRowCount(t, s.DB, &entity.AccountDeviceBinding{}, 1)
	d04TestRowCount(t, s.DB, &entity.ExtensionSwitchHour{}, 0)
	d04TestLegacyAdmit(t, s, a, other)
	post(a, other, true, true, ErrExtensionSwitchBinding)
	post(sibling, id, false, true, ErrExtensionSwitchBinding)
	post(sibling, other, false, true, nil)
	profile := func(uid int32) *PortraitExtensionSwitch {
		return switchProfile(t, s.DB, uid, time.Now()).ExtensionSwitch
	}
	if got := profile(ownerA); got == nil || got.Enabled {
		t.Fatalf("latest device not selected %+v", got)
	}
	totals := func() *PortraitExtensionSwitchTotals {
		return switchProfile(t, s.DB, 0, time.Now()).ExtensionSwitchTotals
	}
	if got := totals(); got == nil || got.Enabled != 1 || got.Disabled != 1 {
		t.Fatalf("counted accounts instead of devices: %+v", got)
	}
	ownerB := d04TestLegacyAdmit(t, s, b, id)
	post(b, id, false, true, ErrExtensionSwitchBinding)
	if err := s.LinkExtensionSwitch(b, id, d04TestInstance, policy); err != nil {
		t.Fatal(err)
	}
	if profile(ownerB) != nil {
		t.Fatal("new owner inherited former state")
	}
	post(b, id, true, true, nil)
	post(a, id, false, true, ErrExtensionSwitchBinding)
	if old, new := profile(ownerA), profile(ownerB); old == nil || old.Enabled || new == nil || !new.Enabled {
		t.Fatalf("mixed owners: old=%+v new=%+v", old, new)
	}
	if got := totals(); got == nil || got.Enabled != 1 || got.Disabled != 1 {
		t.Fatalf("double counted owner change: %+v", got)
	}
	d04TestApplyDecision(t, s, b, "withdraw", decisionSecond)
	post(b, id, false, true, ErrDiagnosticConsent)
	d04TestRowCount(t, s.DB, &entity.ExtensionSwitchState{}, 2)
	d04TestRowCount(t, s.DB, &entity.ExtensionSwitchHour{}, 1)
	d04TestRowCount(t, s.DB, &entity.BillingRecord{}, 0)
	d04TestRowCount(t, s.DB, &entity.D04DiagnosticDeviceBinding{}, 0)
	if changed, err := RevokeDeviceBinding(s.DB, ownerB, id, entity.DeviceBindingRevokeReasonUserRemoved); err != nil || !changed {
		t.Fatal("release", err)
	}
	d04TestRowCount(t, s.DB, &entity.ExtensionSwitchState{}, 1)
	if profile(ownerB) != nil {
		t.Fatal("revoked device retained account linkage")
	}
}

func TestExtensionSwitchRejectsPreviousNoticeAndAmbiguousDevices(t *testing.T) {
	s := switchFixture(t)
	_, a := decisionFixtureDevice(t, s, decisionFixtureOwner(t, s.DB, "switch-device-a"))
	_, b := decisionFixtureDevice(t, s, decisionFixtureOwner(t, s.DB, "switch-device-b"))
	d04TestApplyDecision(t, s, a, "accept", decisionFirst)
	const id = "legacy-ambiguous"
	d04TestLegacyAdmit(t, s, a, id)
	d04TestLegacyAdmit(t, s, b, id)
	report := ExtensionSwitchReport{DeviceID: id, Changed: true, Enabled: true}
	if err := s.ReportExtensionSwitch(a, report, func() error { return nil }); !errors.Is(err, ErrExtensionSwitchBinding) {
		t.Fatalf("ambiguous binding: %v", err)
	}
	previous, err := os.ReadFile("testdata/diagnostic-v1.2-retention.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, notice := range []entity.AgreementContent{
		{Version: "v1.2-retention", Body: string(previous), Summary: approvedDiagnosticAgreementSummary},
		statusReviewFixture(t),
	} {
		decisionFixturePublish(t, s, notice)
		d04TestApplyDecision(t, s, a, "accept", decisionSecond)
		if err := s.ReportExtensionSwitch(a, report, func() error { return nil }); !errors.Is(err, ErrDiagnosticConsent) {
			t.Fatalf("%s consent: %v", notice.Version, err)
		}
	}
	d04TestRowCount(t, s.DB, &entity.ExtensionSwitchState{}, 0)
}

func TestExtensionSwitchBeijingHourRetention(t *testing.T) {
	s := switchFixture(t)
	now := time.Date(2026, 12, 31, 16, 30, 0, 0, time.UTC) // Jan 1, 00:30 in Beijing
	stamp := func(key string, at time.Time, enabled, changed bool) {
		t.Helper()
		row := entity.ExtensionSwitchState{DeviceKey: key, InstallationKey: "test" + key}
		if err := s.DB.Where("device_key=?", key).FirstOrCreate(&row).Error; err != nil {
			t.Fatal(err)
		}
		if err := storeExtensionSwitch(s.DB, row, ExtensionSwitchReport{Changed: changed, Enabled: enabled}, at); err != nil {
			t.Fatal(err)
		}
	}
	stamp("a", now, true, false)
	stamp("a", now, false, true)
	d04TestRowCount(t, s.DB, &entity.ExtensionSwitchHour{}, 0)
	stamp("a", now.AddDate(0, 0, -30), true, true)
	stamp("a", now.AddDate(0, 0, -1), true, true)
	stamp("a", now, true, true)
	stamp("a", now, true, true)
	stamp("a", now.Add(-time.Hour), true, true)
	stamp("b", now.AddDate(0, 0, -29), true, true)
	stamp("expired", now.AddDate(0, 0, -30), true, true)
	d04TestRowCount(t, s.DB, &entity.ExtensionSwitchHour{}, 4)
	totals := switchProfile(t, s.DB, 0, now).ExtensionSwitchTotals
	if totals == nil || totals.Hours[0].Devices != 2 || totals.Hours[23].Devices != 1 || totals.AllHours[0].Devices != 3 || totals.Unknown != nil {
		t.Fatalf("wrong timezone or duplicate devices %+v", totals)
	}
	if err := expireExtensionSwitchDates(s.DB, now); err != nil {
		t.Fatal(err)
	}
	d04TestRowCount(t, s.DB, &entity.ExtensionSwitchHour{}, 4)
	var expired entity.ExtensionSwitchHour
	if err := s.DB.Where("last_day = 0").First(&expired).Error; err != nil || expired.LastDay != 0 {
		t.Fatal("old timestamp retained", err)
	}
	stamp("expired", now, true, true)
	after := switchProfile(t, s.DB, 0, now).ExtensionSwitchTotals
	if after.Hours[0].Devices != 3 || after.AllHours[0].Devices != 3 {
		t.Fatal("reopened device counted twice")
	}
}

func TestExtensionSwitchAllHoursGreaterOrEqualRecentHoursConservation(t *testing.T) {
	s := switchFixture(t)
	now := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC) // Beijing 18:00
	stamp := func(key string, at time.Time, enabled, changed bool) {
		t.Helper()
		row := entity.ExtensionSwitchState{DeviceKey: key, InstallationKey: "cons-" + key}
		if err := s.DB.Where("device_key = ?", key).FirstOrCreate(&row).Error; err != nil {
			t.Fatal(err)
		}
		if err := storeExtensionSwitch(s.DB, row, ExtensionSwitchReport{Changed: changed, Enabled: enabled}, at); err != nil {
			t.Fatal(err)
		}
	}
	// Default-enabled snapshot (changed:false) must NOT write any hour bucket.
	stamp("snap-only", now, true, false)
	// Recent active opening (within 30d)
	stamp("recent-dev", now.AddDate(0, 0, -2), true, true)
	// Historical opening (>30d ago)
	stamp("old-dev", now.AddDate(0, 0, -45), true, true)

	totals := switchProfile(t, s.DB, 0, now).ExtensionSwitchTotals
	if totals == nil {
		t.Fatal("expected extension switch totals")
	}
	for h := 0; h < 24; h++ {
		if totals.Hours[h].Devices < 0 || totals.AllHours[h].Devices < totals.Hours[h].Devices {
			t.Fatalf("hour %d violated conservation: all=%d recent=%d", h, totals.AllHours[h].Devices, totals.Hours[h].Devices)
		}
	}
	if totals.Hours[18].Devices != 1 || totals.AllHours[18].Devices != 2 {
		t.Fatalf("expected Beijing 18:00 recent=1 all=2 (snapshot excluded), got recent=%d all=%d",
			totals.Hours[18].Devices, totals.AllHours[18].Devices)
	}
}

func TestExtensionSwitchDistinguishesAdmissionAndReadFailure(t *testing.T) {
	s := switchFixture(t)
	_, a := decisionFixtureDevice(t, s, decisionFixtureOwner(t, s.DB, "switch-revoked"))
	d04TestApplyDecision(t, s, a, "accept", decisionFirst)
	const id = "owned-switch"
	owner := d04TestLegacyAdmit(t, s, a, id)
	report := ExtensionSwitchReport{DeviceID: id, Enabled: true, Changed: true}
	policy := func() error { return nil }
	if err := s.LinkExtensionSwitch(a, id, "wrong-instance", policy); !errors.Is(err, ErrExtensionSwitchBinding) {
		t.Fatal(err)
	}
	if err := s.LinkExtensionSwitch(a, id, d04TestInstance, policy); err != nil {
		t.Fatal(err)
	}
	if got := switchProfile(t, s.DB, owner, time.Now()); got.ExtensionSwitch != nil || got.ExtensionSwitchUnavailable {
		t.Fatal("admission invented a switch state")
	}
	if err := s.ReportExtensionSwitch(a, report, policy); err != nil {
		t.Fatal(err)
	}
	// A storage outage must not be displayed as a device that never reported.
	if err := s.DB.Migrator().DropTable(&entity.ExtensionSwitchState{}); err != nil {
		t.Fatal(err)
	}
	if got := switchProfile(t, s.DB, owner, time.Now()); got.ExtensionSwitch != nil || !got.ExtensionSwitchUnavailable {
		t.Fatal("missing storage reported as a known absence")
	}
}

func TestExtensionSwitchReleasesExpiredBindingAndRetainsHistory(t *testing.T) {
	s := switchFixture(t)
	_, c := decisionFixtureDevice(t, s, decisionFixtureOwner(t, s.DB, "switch-expiry"))
	d04TestApplyDecision(t, s, c, "accept", decisionFirst)
	const id = "reused-host"
	owner := d04TestLegacyAdmit(t, s, c, id)
	policy := func() error { return nil }
	post := func(device string, changed bool) {
		t.Helper()
		if err := s.ReportExtensionSwitch(c, ExtensionSwitchReport{DeviceID: device, Enabled: true, Changed: changed}, policy); err != nil {
			t.Fatal(err)
		}
	}
	absent := func() {
		t.Helper()
		if p := switchProfile(t, s.DB, owner, time.Now()); p.ExtensionSwitch != nil || p.ExtensionSwitchUnavailable {
			t.Fatal("stale state visible")
		}
		totals := switchProfile(t, s.DB, 0, time.Now()).ExtensionSwitchTotals
		if totals == nil || totals.Enabled+totals.Disabled != 0 {
			t.Fatal("stale counts")
		}
		count := int64(0)
		for _, bucket := range totals.AllHours {
			count += bucket.Devices
		}
		if count != 1 {
			t.Fatal("lost hour history")
		}
	}
	post(id, true)
	if n, err := RunDeviceIdleRevokeOnce(s.DB, time.Now().Add(DeviceIdleRevokeAfter+time.Hour)); err != nil || n != 1 {
		t.Fatal("idle release", n, err)
	}
	d04TestRowCount(t, s.DB, &entity.ExtensionSwitchState{}, 0)
	absent()
	d04TestLegacyAdmit(t, s, c, id)
	absent()
	post(id, false)
	if changed, err := RevokeDeviceBinding(s.DB, owner, id, entity.DeviceBindingRevokeReasonUserRemoved); err != nil || !changed {
		t.Fatal(err)
	}
	absent()
	d04TestRowCount(t, s.DB, &entity.ExtensionSwitchState{}, 0)
	const replacement = "replacement-host"
	d04TestLegacyAdmit(t, s, c, replacement)
	if err := s.LinkExtensionSwitch(c, replacement, d04TestInstance, policy); err != nil {
		t.Fatal(err)
	}
	absent()
	post(replacement, true)
	d04TestRowCount(t, s.DB, &entity.ExtensionSwitchState{}, 1)
	d04TestRowCount(t, s.DB, &entity.ExtensionSwitchHour{}, 2)
	next := switchProfile(t, s.DB, owner, time.Now())
	if next.ExtensionSwitch == nil || !next.ExtensionSwitch.Enabled {
		t.Fatal("replacement installation was not accepted")
	}
}

func TestExtensionSwitchBlocksAndArchivePreserveOnlyHourStatistics(t *testing.T) {
	for _, test := range []string{"personal-block", "global-ban", "account-archive", "all-bindings"} {
		t.Run(test, func(t *testing.T) {
			s := switchFixture(t)
			_, c := decisionFixtureDevice(t, s, decisionFixtureOwner(t, s.DB, "switch-blocked"))
			d04TestApplyDecision(t, s, c, "accept", decisionFirst)
			const id = "removed-host"
			owner := d04TestLegacyAdmit(t, s, c, id)
			policy := func() error { return nil }
			report := ExtensionSwitchReport{DeviceID: id, Enabled: true, Changed: true}
			if err := s.ReportExtensionSwitch(c, report, policy); err != nil {
				t.Fatal(err)
			}
			var binding entity.AccountDeviceBinding
			if err := s.DB.Where("user_id=? AND device_id=?", owner, id).Take(&binding).Error; err != nil {
				t.Fatal(err)
			}
			switch test {
			case "personal-block":
				if _, err := BlockAccountDevice(s.DB, binding.ID, DeviceHistoryActor{UserID: owner, Username: "switch-blocked"}, "fixture"); err != nil {
					t.Fatal(err)
				}
			case "global-ban":
				if _, err := BanDevice(s.DB, DeviceBanRequest{DeviceID: id, Reason: "fixture"}); err != nil {
					t.Fatal(err)
				}
			case "account-archive":
				if err := s.DB.Transaction(func(tx *gorm.DB) error {
					return ArchiveUserInTx(tx, entity.User{ID: owner, Username: "switch-blocked"}, entity.UserArchivedReasonAdminDelete, 123)
				}); err != nil {
					t.Fatal(err)
				}
			case "all-bindings":
				if n, err := RevokeAllDeviceBindings(s.DB, id, entity.DeviceBindingRevokeReasonUserRemoved); err != nil || n != 1 {
					t.Fatal(n, err)
				}
			}
			d04TestRowCount(t, s.DB, &entity.ExtensionSwitchState{}, 0)
			if err := s.ReportExtensionSwitch(c, report, policy); err == nil {
				t.Fatal("accepted report from removed binding")
			}
			if got := switchProfile(t, s.DB, owner, time.Now()); got.ExtensionSwitch != nil || got.ExtensionSwitchUnavailable {
				t.Fatal("removed device on personal profile")
			}
			totals := switchProfile(t, s.DB, 0, time.Now()).ExtensionSwitchTotals
			if totals == nil || totals.Enabled+totals.Disabled != 0 {
				t.Fatal("removed device in overview")
			}
			d04TestRowCount(t, s.DB, &entity.ExtensionSwitchHour{}, 1)
		})
	}
}
