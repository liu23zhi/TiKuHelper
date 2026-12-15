package service

import (
	"errors"
	"strings"
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/testfixture"
)

func TestAgreementDecisionCannotReuseInstallationAcrossClientKinds(t *testing.T) {
	db := newScriptTestDB(t)
	if err := db.AutoMigrate(&entity.AgreementHead{}, &entity.AgreementDraft{}, &entity.AgreementRelease{}, &entity.AgreementDevice{}, &entity.AgreementConsent{}, &entity.AgreementDecision{}, &entity.Log{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&entity.AgreementHead{ID: 1}).Error; err != nil {
		t.Fatal(err)
	}
	s := AgreementStore{DB: db}
	decisionFixturePublish(t, s, testfixture.OptionalWindowsNotice())
	script := seedLeaseScript(t, db)
	const ip = "127.0.0.1"
	const ordinaryKey = "tk_synthetic_agreement_scope"
	if err := db.Create(&entity.AccessToken{UserID: script.UserID, TokenHash: hashAccessTokenValue(ordinaryKey), Status: "enabled", TotalQuotaLimit: 20}).Error; err != nil {
		t.Fatal(err)
	}
	insertLeaseTicket(t, db, script, "agreement-scope-fixture")
	id := strings.Repeat("68", 32)
	lease, err := ActivateLeasedScriptRunSessionWithDB(db, script.ShortCode, "agreement-scope-fixture", id, ip, 5)
	if err != nil {
		t.Fatal(err)
	}
	enroll := func(t *testing.T) (ordinary, exam AgreementCredentials) {
		t.Helper()
		_, proof, err := s.Enroll()
		if err != nil {
			t.Fatal(err)
		}
		return AgreementCredentials{Secret: proof, IP: ip, Authorization: "Bearer " + ordinaryKey},
			AgreementCredentials{Secret: proof, IP: ip, Authorization: "Bearer " + lease.Token, Identity: id}
	}
	apply := func(t *testing.T, c AgreementCredentials, action, request string) AgreementDecisionState {
		t.Helper()
		before, err := s.DecisionStatus(c)
		if err != nil {
			t.Fatal(err)
		}
		result, err := s.ApplyDecision(c, decisionAction(before, action, request))
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	t.Run("historical exam consent requires current explicit decision and unmixed history", func(t *testing.T) {
		_, exam := enroll(t)
		var device entity.AgreementDevice
		if err := db.Where("secret_hash = ?", agreementDigest(exam.Secret)).First(&device).Error; err != nil {
			t.Fatal(err)
		}
		current, err := s.Current()
		if err != nil {
			t.Fatal(err)
		}
		// Historical version-only exam consent has a proper owner but no
		// decision containing the digest of the reviewed document.
		if err = db.Model(&device).Updates(map[string]any{"user_id": script.UserID, "client_kind": ClientKindExamClient}).Error; err != nil {
			t.Fatal(err)
		}
		if err = db.Create(&entity.AgreementConsent{ReleaseID: current.ID, DeviceID: device.ID,
			Version: current.Version, UserID: &script.UserID, IP: ip, ClientKind: ClientKindExamClient}).Error; err != nil {
			t.Fatal(err)
		}
		n := 0
		verify := func(want error) {
			t.Helper()
			err := s.WithDiagnosticConsent(exam, func(int32) error { n++; return nil })
			if !errors.Is(err, want) {
				t.Fatalf("consent gate result %v, want %v", err, want)
			}
		}
		verify(ErrDiagnosticConsent)
		apply(t, exam, "withdraw", decisionFirst)
		apply(t, exam, "accept", decisionSecond)
		verify(nil)
		if n != 1 {
			t.Fatalf("diagnostic write callback count %d", n)
		}
		// Simulate a proof marked as exam by an old client after it was
		// already used in another mode, under a different release.
		if err = db.Create(&entity.AgreementConsent{ReleaseID: current.ID + 100, DeviceID: device.ID,
			Version: "synthetic-prior-release", UserID: &script.UserID, IP: ip, ClientKind: ClientKindUnknown}).Error; err != nil {
			t.Fatal(err)
		}
		verify(ErrDiagnosticConsent)
		if n != 1 {
			t.Fatal("historical mixed proof performed a write")
		}
		// A legacy mix should fail closed for upload without taking away
		// the owner's ability to withdraw an existing exam consent.
		revoked := apply(t, exam, "withdraw", decisionThird)
		if revoked.Accepted {
			t.Fatal("historical exam consent was not withdrawn")
		}
		bad := decisionAction(revoked, "accept", "cfe1c29c-f7b5-46c8-b14a-ec2a739823c1")
		if _, err = s.ApplyDecision(exam, bad); !errors.Is(err, ErrAgreementProof) {
			t.Fatalf("historical mixed proof reaccepted consent: %v", err)
		}
	})
	t.Run("withdrawn ordinary consent does not make a fresh exam installation", func(t *testing.T) {
		ordinary, exam := enroll(t)
		apply(t, ordinary, "accept", decisionFirst)
		withdrawn := apply(t, ordinary, "withdraw", decisionSecond)
		if _, err := s.ApplyDecision(exam, decisionAction(withdrawn, "accept", decisionThird)); !errors.Is(err, ErrAgreementProof) {
			t.Errorf("foreign client scope changed a withdrawn decision: %v", err)
		}
		fresh, err := s.DecisionStatus(ordinary)
		if err != nil || fresh.Accepted || fresh.Epoch != withdrawn.Epoch {
			t.Errorf("cross-scope rejection did not preserve withdrawal: %+v / %v", fresh, err)
		}
	})
	t.Run("historically converted installation cannot upload as ordinary", func(t *testing.T) {
		ordinary, _ := enroll(t)
		agreement := apply(t, ordinary, "accept", decisionFirst)
		if err := db.Model(&entity.AgreementDevice{}).Where("id = ?", agreement.DeviceID).
			UpdateColumn("client_kind", ClientKindExamClient).Error; err != nil {
			t.Fatal(err)
		}
		called := false
		err := s.WithDiagnosticConsent(ordinary, func(int32) error { called = true; return nil })
		if !errors.Is(err, ErrDiagnosticConsent) || called {
			t.Fatalf("mixed installation authorized ordinary upload: called=%t, error=%v", called, err)
		}
	})
	t.Run("anonymous ordinary history survives publication and cannot become exam", func(t *testing.T) {
		ordinary, exam := enroll(t)
		anonymous := AgreementCredentials{Secret: ordinary.Secret, IP: ip}
		if _, err := s.Accept(anonymous, ApprovedDiagnosticAgreementVersion); err != nil {
			t.Fatal(err)
		}
		decisionFixturePublish(t, s, entity.AgreementContent{Version: "fresh-release", Summary: "Isolated scope fixture", Body: "New current terms."})
		state, err := s.DecisionStatus(anonymous)
		if err != nil || state.Accepted || state.Version != "fresh-release" {
			t.Fatalf("expected pending new release: %+v / %v", state, err)
		}
		if _, err := s.Accept(exam, state.Version); !errors.Is(err, ErrAgreementProof) {
			t.Errorf("legacy accept repurposed an anonymous ordinary installation: %v", err)
		}
		if _, err := s.ApplyDecision(exam, decisionAction(state, "accept", decisionFirst)); !errors.Is(err, ErrAgreementProof) {
			t.Errorf("explicit accept repurposed an anonymous ordinary installation: %v", err)
		}
		// The established anonymous → proven ordinary account transition remains valid.
		got := apply(t, ordinary, "accept", decisionFirst)
		if !got.Accepted || got.Epoch != 1 {
			t.Fatalf("ordinary backfill failed: %+v", got)
		}
	})
	t.Run("exam decision only mutable by exam credentials", func(t *testing.T) {
		ordinary, exam := enroll(t)
		accepted := apply(t, exam, "accept", decisionFirst)
		if _, err := s.ApplyDecision(ordinary, decisionAction(accepted, "withdraw", decisionSecond)); !errors.Is(err, ErrAgreementProof) {
			t.Errorf("ordinary credentials modified exam proof: %v", err)
		}
		if !t.Failed() {
			withdrawn := apply(t, exam, "withdraw", decisionSecond)
			readopt := apply(t, exam, "accept", decisionThird)
			if withdrawn.Accepted || !readopt.Accepted || readopt.Epoch != 3 {
				t.Fatalf("same-scope consent lifecycle regressed: %+v / %+v", withdrawn, readopt)
			}
		}
	})
}
