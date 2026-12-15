package service

import (
	"errors"
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

const d04TestInstance = "d04-owned-runtime-fixture"

func newD04DeviceBindingFixture(t *testing.T) AgreementStore {
	t.Helper()
	return newD04DeviceBindingFixtureWithTemplate(t, ApprovedDiagnosticAgreementTemplate())
}

func newD04DeviceBindingFixtureWithTemplate(t *testing.T, content entity.AgreementContent) AgreementStore {
	t.Helper()
	s := newDecisionFixtureWithTemplate(t, content)
	if err := s.DB.AutoMigrate(&entity.AccountDeviceBinding{}, &entity.D04DiagnosticDeviceBinding{},
		&entity.DeviceLifecycleLock{}, &entity.UserLevel{}, &entity.UserBan{}, &entity.UserDeviceBlock{},
		&entity.BlacklistEntry{}, &entity.Log{}); err != nil {
		t.Fatal(err)
	}
	// The users entity does not own these additive device/quota migrations.
	for _, field := range []struct{ name, definition string }{
		{"level_id", "INTEGER NOT NULL DEFAULT 0"},
		{"device_limit_override", "INTEGER NOT NULL DEFAULT -1"},
	} {
		if !s.DB.Migrator().HasColumn(entity.TableNameUser, field.name) {
			if err := s.DB.Exec("ALTER TABLE users ADD COLUMN " + field.name + " " + field.definition).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	return s
}

func d04TestApplyDecision(t *testing.T, s AgreementStore, c AgreementCredentials, action, requestID string) AgreementDecisionState {
	t.Helper()
	before, err := s.DecisionStatus(c)
	if err != nil {
		t.Fatal(err)
	}
	after, err := s.ApplyDecision(c, decisionAction(before, action, requestID))
	if err != nil || after.Accepted != (action == "accept") {
		t.Fatalf("decision %s: accepted=%v err=%v", action, after.Accepted, err)
	}
	return after
}

func d04TestAdmit(t *testing.T, s AgreementStore, c AgreementCredentials, deviceID string) {
	t.Helper()
	d, decision, err := AdmitD04DeviceHost(s.DB, c, deviceID, d04TestInstance)
	if err != nil || d != deviceID || !decision.Allowed {
		t.Fatalf("expected exact admitted D04 device: id=%q decision=%+v err=%v", d, decision, err)
	}
}

func d04TestLegacyAdmit(t *testing.T, s AgreementStore, c AgreementCredentials, deviceID string) int32 {
	t.Helper()
	auth, err := ResolveDeviceHostAccessToken(s.DB, c.Authorization)
	if err != nil {
		t.Fatal(err)
	}
	d, decision, err := AdmitDeviceHost(s.DB, auth, deviceID, d04TestInstance, c.IP)
	if err != nil || d != deviceID || !decision.Allowed {
		t.Fatalf("ordinary admission changed: id=%q decision=%+v err=%v", d, decision, err)
	}
	return auth.User.ID
}

func d04TestGrant(t *testing.T, s AgreementStore, c AgreementCredentials, deviceID string, owner int32, want bool) {
	t.Helper()
	called := 0
	err := s.WithD04AdmittedDevice(c, deviceID, func(gotOwner int32, gotDevice string) error {
		if !want || owner <= 0 || gotOwner != owner || gotDevice != deviceID {
			t.Fatalf("unexpected D04 callback for owner=%d running device=%q", gotOwner, gotDevice)
		}
		called++
		return nil
	})
	switch {
	case want && (err != nil || called != 1):
		t.Fatalf("verified runtime did not enter guarded callback once: %v calls=%d", err, called)
	case !want && (err == nil || called != 0):
		t.Fatalf("unproved scope authorized: %v calls=%d", err, called)
	}
}

func d04TestRowCount(t *testing.T, db *gorm.DB, model any, want int64) {
	t.Helper()
	var got int64
	if err := db.Model(model).Count(&got).Error; err != nil || got != want {
		t.Fatalf("%T rows=%d want=%d err=%v", model, got, want, err)
	}
}

func TestD04DeviceBindingNeedsAtomicProofAndDoesNotClaimLegacy(t *testing.T) {
	s := newD04DeviceBindingFixture(t)
	token := decisionFixtureOwner(t, s.DB, "d04-owned")
	auth, err := ResolveDeviceHostAccessToken(s.DB, token)
	if err != nil {
		t.Fatal(err)
	}
	ownInstall, own := decisionFixtureDevice(t, s, token)
	_, sibling := decisionFixtureDevice(t, s, token)
	foreignToken := decisionFixtureOwner(t, s.DB, "d04-foreign")
	const primary = "d04-owned-primary"
	const existing = "d04-owned-legacy"
	const second = "d04-owned-second"

	d04TestApplyDecision(t, s, own, "accept", decisionFirst)
	if _, d, err := AdmitD04DeviceHost(s.DB, own, primary, d04TestInstance); err == nil && d.Allowed {
		t.Fatal("default event notice admitted D04")
	}
	d04TestRowCount(t, s.DB, &entity.AccountDeviceBinding{}, 0)
	d04TestRowCount(t, s.DB, &entity.D04DiagnosticDeviceBinding{}, 0)
	d04TestLegacyAdmit(t, s, own, existing)

	rel := decisionFixturePublish(t, s, statusReviewFixture(t))
	accepted := d04TestApplyDecision(t, s, own, "accept", decisionSecond)
	d04TestApplyDecision(t, s, sibling, "accept", decisionFirst)
	if _, d, err := AdmitD04DeviceHost(s.DB, own, existing, d04TestInstance); err == nil && d.Allowed {
		t.Fatal("claimed legacy unlinked row using only same-account/private-installation proof")
	}
	d04TestGrant(t, s, own, existing, 0, false)
	d04TestRowCount(t, s.DB, &entity.D04DiagnosticDeviceBinding{}, 0)

	d04TestAdmit(t, s, own, primary)
	d04TestAdmit(t, s, own, primary)
	var b entity.AccountDeviceBinding
	if err := s.DB.Where("user_id = ? AND device_id = ?", auth.User.ID, primary).Take(&b).Error; err != nil {
		t.Fatal(err)
	}
	var link entity.D04DiagnosticDeviceBinding
	if err := s.DB.Where("binding_id = ?", b.ID).Take(&link).Error; err != nil {
		t.Fatal(err)
	}
	if link.AgreementDeviceID != ownInstall.ID || link.ReleaseID != rel.ID ||
		link.ConsentEpoch != accepted.Epoch || link.BindingGeneration != b.D04Generation ||
		link.TokenID != auth.AccessToken.ID {
		t.Fatalf("link did not name the exact server records: %+v", link)
	}
	d04TestGrant(t, s, own, primary, auth.User.ID, true)
	d04TestGrant(t, s, own, second, 0, false)
	d04TestGrant(t, s, sibling, primary, 0, false)
	if _, d, err := AdmitD04DeviceHost(s.DB, sibling, primary, d04TestInstance); err == nil && d.Allowed {
		t.Fatal("another same-owner installation replaced the original proof")
	}
	if _, d, err := AdmitD04DeviceHost(s.DB, own, second, d04TestInstance); err == nil && d.Allowed {
		t.Fatal("same installation implicitly moved to another admission")
	}
	foreign := own
	foreign.Authorization = foreignToken
	d04TestGrant(t, s, foreign, primary, 0, false)
	const siblingKey = "d04-same-owner-second-token"
	if err := s.DB.Create(&entity.AccessToken{UserID: auth.User.ID, TokenHash: hashAccessTokenValue(siblingKey),
		Status: "enabled", TotalQuotaLimit: 100}).Error; err != nil {
		t.Fatal(err)
	}
	differentToken := own
	differentToken.Authorization = "Bearer " + siblingKey
	otherAuth, err := ResolveDeviceHostAccessToken(s.DB, differentToken.Authorization)
	if err != nil || otherAuth.User.ID != auth.User.ID || otherAuth.AccessToken.ID == auth.AccessToken.ID {
		t.Fatalf("expected distinct, valid token for the same owner: %v", err)
	}
	d04TestGrant(t, s, differentToken, primary, 0, false)
	if id, d, err := AdmitD04DeviceHost(s.DB, differentToken, primary, d04TestInstance); err == nil || id != "" || d.Allowed {
		t.Fatalf("D04 rejected admission leaked a successful result: Allowed=%v IDPresent=%v ErrorPresent=%v", d.Allowed, id != "", err != nil)
	}
	var afterBinding entity.AccountDeviceBinding
	var afterLink entity.D04DiagnosticDeviceBinding
	if err := s.DB.Where("id = ?", b.ID).Take(&afterBinding).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Where("binding_id = ?", b.ID).Take(&afterLink).Error; err != nil {
		t.Fatal(err)
	}
	if afterLink != link || afterBinding.TokenID != b.TokenID || afterBinding.D04Generation != b.D04Generation ||
		!afterBinding.LastSeenAt.Equal(b.LastSeenAt) || !afterBinding.UpdatedAt.Equal(b.UpdatedAt) {
		t.Fatal("rejected re-admission changed binding or authorization records")
	}
	publicOnly := own
	publicOnly.Secret = ownInstall.ID
	d04TestGrant(t, s, publicOnly, primary, 0, false)
	malformed := own
	malformed.Identity = "not-an-ordinary-mode"
	d04TestGrant(t, s, malformed, primary, 0, false)
	d04TestGrant(t, s, own, primary, auth.User.ID, true)
	d04TestRowCount(t, s.DB, &entity.AccountDeviceBinding{}, 2)
	d04TestRowCount(t, s.DB, &entity.D04DiagnosticDeviceBinding{}, 1)
	d04TestRowCount(t, s.DB, &entity.DeviceLifecycleLock{}, 2)
	d04TestRowCount(t, s.DB, &entity.BillingRecord{}, 0)
}

func TestD04DeviceBindingAssociationFailureRollsBackAdmission(t *testing.T) {
	s := newD04DeviceBindingFixture(t)
	token := decisionFixtureOwner(t, s.DB, "d04-link-failure")
	_, own := decisionFixtureDevice(t, s, token)
	decisionFixturePublish(t, s, statusReviewFixture(t))
	d04TestApplyDecision(t, s, own, "accept", decisionFirst)

	sentinel := errors.New("fixture link write interruption")
	stmt := &gorm.Statement{DB: s.DB}
	if err := stmt.Parse(&entity.D04DiagnosticDeviceBinding{}); err != nil {
		t.Fatal(err)
	}
	callbacks := s.DB.Callback().Create()
	const hook = "d04:interrupt-link-fixture"
	if err := callbacks.Before("gorm:create").Register(hook, func(tx *gorm.DB) {
		if tx.Statement.Table == stmt.Schema.Table {
			tx.AddError(sentinel)
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = callbacks.Remove(hook) })

	const running = "d04-failed-link-host"
	if _, _, err := AdmitD04DeviceHost(s.DB, own, running, d04TestInstance); !errors.Is(err, sentinel) {
		t.Fatalf("expected injected association failure: %v", err)
	}
	d04TestGrant(t, s, own, running, 0, false)
	d04TestRowCount(t, s.DB, &entity.AccountDeviceBinding{}, 0)
	d04TestRowCount(t, s.DB, &entity.D04DiagnosticDeviceBinding{}, 0)
	d04TestRowCount(t, s.DB, &entity.DeviceLifecycleLock{}, 0)
}

func TestD04DeviceBindingDoesNotReviveOldEpochOrAdmission(t *testing.T) {
	s := newD04DeviceBindingFixture(t)
	token := decisionFixtureOwner(t, s.DB, "d04-generation")
	_, own := decisionFixtureDevice(t, s, token)
	decisionFixturePublish(t, s, statusReviewFixture(t))
	d04TestApplyDecision(t, s, own, "accept", decisionFirst)
	const running = "d04-generation-host"
	d04TestAdmit(t, s, own, running)
	auth, err := ResolveDeviceHostAccessToken(s.DB, token)
	if err != nil {
		t.Fatal(err)
	}
	owner := auth.User.ID
	d04TestGrant(t, s, own, running, owner, true)
	d04TestApplyDecision(t, s, own, "withdraw", decisionSecond)
	d04TestGrant(t, s, own, running, 0, false)
	if _, d, err := AdmitD04DeviceHost(s.DB, own, running, d04TestInstance); err == nil && d.Allowed {
		t.Fatal("withdrawn installation admitted")
	}
	d04TestApplyDecision(t, s, own, "accept", decisionThird)
	d04TestGrant(t, s, own, running, 0, false)
	d04TestAdmit(t, s, own, running)
	d04TestGrant(t, s, own, running, owner, true)

	changed, err := RevokeDeviceBinding(s.DB, owner, running, entity.DeviceBindingRevokeReasonUserRemoved)
	if err != nil || !changed {
		t.Fatalf("ordinary device revocation setup: %v %v", changed, err)
	}
	d04TestGrant(t, s, own, running, 0, false)
	d04TestLegacyAdmit(t, s, own, running)
	d04TestGrant(t, s, own, running, 0, false)
	d04TestAdmit(t, s, own, running)
	d04TestGrant(t, s, own, running, owner, true)
	d04TestRowCount(t, s.DB, &entity.AccountDeviceBinding{}, 1)
	d04TestRowCount(t, s.DB, &entity.D04DiagnosticDeviceBinding{}, 1)
}

func TestD04AdmissionCapacityDenialKeepsExistingBinding(t *testing.T) {
	s := newD04DeviceBindingFixture(t)
	token := decisionFixtureOwner(t, s.DB, "d04-capacity")
	_, own := decisionFixtureDevice(t, s, token)
	decisionFixturePublish(t, s, statusReviewFixture(t))
	d04TestApplyDecision(t, s, own, "accept", decisionFirst)
	uid := d04TestLegacyAdmit(t, s, own, "ordinary-existing")
	seedDeviceLimitOverride(t, s.DB, uid, 1)
	_, denied, err := AdmitD04DeviceHost(s.DB, own, "new-d04", d04TestInstance)
	if err != nil || denied.Allowed || denied.Reason != "limit-exceeded" || denied.Limit != 1 || denied.Used != 1 ||
		DeviceLimitDecisionBody(denied)["limitSource"] != "user_override" {
		t.Fatalf("expected personal 1/1 denial, got %+v %v", denied, err)
	}
	d04TestRowCount(t, s.DB, &entity.AccountDeviceBinding{}, 1)
	d04TestRowCount(t, s.DB, &entity.D04DiagnosticDeviceBinding{}, 0)
	seedDeviceLimitOverride(t, s.DB, uid, 0)
	d04TestAdmit(t, s, own, "new-d04")
	d04TestRowCount(t, s.DB, &entity.AccountDeviceBinding{}, 2)
	d04TestRowCount(t, s.DB, &entity.D04DiagnosticDeviceBinding{}, 1)
}
