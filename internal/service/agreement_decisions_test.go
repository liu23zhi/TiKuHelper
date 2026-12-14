package service

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

func newDecisionFixture(t *testing.T) AgreementStore {
	t.Helper()
	return newDecisionFixtureWithTemplate(t, ApprovedDiagnosticAgreementTemplate())
}

func newDecisionFixtureWithTemplate(t *testing.T, content entity.AgreementContent) AgreementStore {
	t.Helper()
	db := newScriptTestDB(t)
	sql, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sql.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sql.Close() })
	if err = db.AutoMigrate(&entity.AgreementHead{}, &entity.AgreementDraft{}, &entity.AgreementRelease{}, &entity.AgreementDevice{}, &entity.AgreementConsent{}, &entity.AgreementDecision{}); err != nil {
		t.Fatal(err)
	}
	if err = db.Create(&entity.AgreementHead{ID: 1}).Error; err != nil {
		t.Fatal(err)
	}
	s := AgreementStore{DB: db}
	if _, err = s.SetPublicContacts(AgreementContacts{Channels: []AgreementContact{{Kind: "email", Value: "fixture@example.invalid"}}}); err != nil {
		t.Fatal(err)
	}
	decisionFixturePublish(t, s, content)
	return s
}

func decisionFixturePublish(t *testing.T, s AgreementStore, content entity.AgreementContent) entity.AgreementRelease {
	t.Helper()
	d, err := s.SaveDraft(0, 0, content)
	if err != nil {
		t.Fatal(err)
	}
	r, err := s.Publish(d.ID, d.Revision)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func decisionFixtureOwner(t *testing.T, db *gorm.DB, account string) string {
	t.Helper()
	u := entity.User{Username: account, Role: "user", Status: "enabled"}
	if err := db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	token := account + "-fixture"
	k := entity.AccessToken{UserID: u.ID, TokenHash: hashAccessTokenValue(token), Status: "enabled", TotalQuotaLimit: 100}
	if err := db.Create(&k).Error; err != nil {
		t.Fatal(err)
	}
	return "Bearer " + token
}

func decisionFixtureDevice(t *testing.T, s AgreementStore, bearer string) (entity.AgreementDevice, AgreementCredentials) {
	t.Helper()
	dev, key, err := s.Enroll()
	if err != nil {
		t.Fatal(err)
	}
	return dev, AgreementCredentials{Secret: key, Authorization: bearer, IP: "192.0.2.10"}
}

func decisionAction(s AgreementDecisionState, action string, requestID string) AgreementDecisionInput {
	epoch := s.Epoch
	return AgreementDecisionInput{Version: s.Version, ContentHash: s.ContentHash, Epoch: &epoch, Action: action, RequestID: requestID}
}

const (
	decisionFirst  = "71cc7fae-4cf6-4904-91e8-9aa21522ea54"
	decisionSecond = "f919f3fb-4d05-4de1-bfd0-a2ebbfca9fa5"
	decisionThird  = "58ece5d4-c7b1-438d-b02e-ae18cef240a5"
)

func TestAgreementDecisionWithdrawOnlyProvenDevice(t *testing.T) {
	s := newDecisionFixture(t)
	owner := decisionFixtureOwner(t, s.DB, "same-owner")
	foreign := decisionFixtureOwner(t, s.DB, "foreign-owner")
	dev, first := decisionFixtureDevice(t, s, owner)
	other, second := decisionFixtureDevice(t, s, owner)
	original, err := s.Accept(first, ApprovedDiagnosticAgreementVersion)
	if err != nil {
		t.Fatal(err)
	}
	otherReceipt, err := s.Accept(second, ApprovedDiagnosticAgreementVersion)
	if err != nil {
		t.Fatal(err)
	}
	status, err := s.Status(first)
	if err != nil || status.NeedsAcceptance || status.AcceptedAt == nil ||
		!status.AcceptedAt.Equal(original.AcceptedAt) || status.AcceptedAt.Location() != time.UTC {
		t.Fatalf("legacy device acceptance time: %+v %v", status, err)
	}
	before, err := s.DecisionStatus(first)
	if err != nil || !before.Accepted || before.Epoch != 0 || before.DeviceID != dev.ID || before.ContentHash != approvedDiagnosticAgreementHash {
		t.Fatalf("legacy consent not migrated in place: %+v %v", before, err)
	}
	input := decisionAction(before, "withdraw", decisionFirst)
	wrong := first
	wrong.Authorization = foreign
	if denied, err := s.Status(wrong); !errors.Is(err, ErrAgreementProof) || !denied.NeedsAcceptance || denied.AcceptedAt != nil {
		t.Fatalf("foreign owner can read bound device acceptance time: %+v %v", denied, err)
	}
	if _, err = s.ApplyDecision(wrong, input); !errors.Is(err, ErrAgreementProof) {
		t.Fatalf("foreign owner withdrawal: %v", err)
	}
	wrong.Secret = dev.ID
	if _, err = s.ApplyDecision(wrong, input); !errors.Is(err, ErrAgreementProof) {
		t.Fatalf("identifier used as proof: %v", err)
	}
	withdrawn, err := s.ApplyDecision(first, input)
	if err != nil || withdrawn.Accepted || withdrawn.Epoch != 1 || withdrawn.DeviceID != dev.ID || withdrawn.RequestID != decisionFirst || withdrawn.DecidedAt == nil {
		t.Fatalf("withdrawal result %+v %v", withdrawn, err)
	}
	replay, err := s.ApplyDecision(first, input)
	if err != nil || replay.Accepted || replay.RequestID != withdrawn.RequestID || replay.Epoch != withdrawn.Epoch || replay.DecidedAt == nil || !replay.DecidedAt.Equal(*withdrawn.DecidedAt) {
		t.Fatalf("receipt retry not exact: %+v %v", replay, err)
	}
	status, err = s.Status(first)
	if err != nil || !status.NeedsAcceptance || status.AcceptedAt != nil {
		t.Fatalf("legacy status reflects revoked device: %+v %v", status, err)
	}
	status, err = s.Status(second)
	if err != nil || status.NeedsAcceptance || status.DeviceID != other.ID ||
		status.AcceptedAt == nil || !status.AcceptedAt.Equal(otherReceipt.AcceptedAt) {
		t.Fatalf("same account other device changed: %+v %v", status, err)
	}
	if _, err = s.Accept(first, input.Version); !errors.Is(err, ErrAgreementConflict) {
		t.Fatalf("legacy stale accept revived withdrawal: %v", err)
	}
	uses := 0
	use := func(int32) error { uses++; return nil }
	if err = s.WithDiagnosticConsent(first, use); !errors.Is(err, ErrDiagnosticConsent) || uses != 0 {
		t.Fatalf("withdrawn diagnostics still allowed: %v (%d)", err, uses)
	}
	if err = s.WithDiagnosticConsent(second, use); err != nil || uses != 1 {
		t.Fatalf("other device blocked: %v (%d)", err, uses)
	}
	accepted, err := s.ApplyDecision(first, decisionAction(withdrawn, "accept", decisionSecond))
	if err != nil || !accepted.Accepted || accepted.Epoch != 2 || accepted.RequestID != decisionSecond {
		t.Fatalf("fresh read can't accept same release: %+v %v", accepted, err)
	}
	status, err = s.Status(first)
	if err != nil || status.NeedsAcceptance || status.AcceptedAt == nil || accepted.DecidedAt == nil ||
		!status.AcceptedAt.Equal(*accepted.DecidedAt) || status.AcceptedAt.Equal(original.AcceptedAt) {
		t.Fatalf("reacceptance should return latest persisted decision time: %+v %v", status, err)
	}
	if _, err = s.ApplyDecision(first, input); !errors.Is(err, ErrAgreementConflict) {
		t.Fatalf("delayed withdrawn receipt mutated currently accepted state: %v", err)
	}
	if _, err = s.ApplyDecision(first, decisionAction(accepted, "withdraw", decisionFirst)); !errors.Is(err, ErrAgreementConflict) {
		t.Fatalf("history request ID allowed reuse with fresh epoch: %v", err)
	}
	if err = s.WithDiagnosticConsent(first, use); err != nil || uses != 2 {
		t.Fatalf("reconsent did not restore current diagnostics: %v (%d)", err, uses)
	}
	var history entity.AgreementConsent
	if err = s.DB.First(&history, original.ID).Error; err != nil || !history.AcceptedAt.Equal(original.AcceptedAt) || history.IP != original.IP {
		t.Fatalf("original consent overwritten: %+v %v", history, err)
	}
}

func TestAgreementDecisionRequiresCurrentObservedEpoch(t *testing.T) {
	s := newDecisionFixture(t)
	_, c := decisionFixtureDevice(t, s, "")
	before, err := s.DecisionStatus(c)
	if err != nil || before.Accepted || before.Epoch != 0 {
		t.Fatalf("unconfirmed device: %+v %v", before, err)
	}
	input := decisionAction(before, "accept", decisionFirst)
	bad := input
	bad.Epoch = nil
	if _, err = s.ApplyDecision(c, bad); !errors.Is(err, ErrAgreementInput) {
		t.Fatalf("missing epoch: %v", err)
	}
	bad = input
	bad.ContentHash = strings.Repeat("f", 64)
	if _, err = s.ApplyDecision(c, bad); !errors.Is(err, ErrAgreementConflict) {
		t.Fatalf("wrong draft hash: %v", err)
	}
	bad = input
	bad.RequestID = "unbounded user input"
	if _, err = s.ApplyDecision(c, bad); !errors.Is(err, ErrAgreementInput) {
		t.Fatalf("invalid action request ID: %v", err)
	}
	if _, err = s.ApplyDecision(c, decisionAction(before, "withdraw", decisionThird)); !errors.Is(err, ErrAgreementConflict) {
		t.Fatalf("no-decision device recorded false withdrawal: %v", err)
	}
	first, err := s.ApplyDecision(c, input)
	if err != nil || !first.Accepted || first.Epoch != 1 {
		t.Fatalf("first explicit approval: %+v %v", first, err)
	}
	off, err := s.ApplyDecision(c, decisionAction(first, "withdraw", decisionSecond))
	if err != nil || off.Accepted || off.Epoch != 2 {
		t.Fatalf("withdrawal state: %+v %v", off, err)
	}
	if _, err = s.ApplyDecision(c, input); !errors.Is(err, ErrAgreementConflict) {
		t.Fatalf("stale accept replay: %v", err)
	}
	decisionFixturePublish(t, s, entity.AgreementContent{Version: "v2", Summary: "updated notice", Body: "Version 2 decision fixture"})
	if _, err = s.ApplyDecision(c, decisionAction(off, "accept", decisionThird)); !errors.Is(err, ErrAgreementConflict) {
		t.Fatalf("historical release modified: %v", err)
	}
	next, err := s.DecisionStatus(c)
	if err != nil || next.Accepted || next.Epoch != 0 || next.Version != "v2" {
		t.Fatalf("new release ancestor consent used: %+v %v", next, err)
	}
}

func TestAgreementDecisionRecordsDistinguishWithdrawalFromAbsentConsent(t *testing.T) {
	s := newDecisionFixture(t)
	dev, cred := decisionFixtureDevice(t, s, "")
	pending, _ := decisionFixtureDevice(t, s, "")
	original, err := s.Accept(cred, ApprovedDiagnosticAgreementVersion)
	if err != nil {
		t.Fatal(err)
	}
	state, err := s.DecisionStatus(cred)
	if err != nil {
		t.Fatal(err)
	}
	withdrawn, err := s.ApplyDecision(cred, decisionAction(state, "withdraw", decisionFirst))
	if err != nil || withdrawn.DecidedAt == nil {
		t.Fatalf("withdrawal before records query: %+v %v", withdrawn, err)
	}
	no := false
	filter := AgreementFilter{Accepted: &no, Limit: 10}
	rows, err := s.Records(filter)
	if err != nil || len(rows) != 2 {
		t.Fatalf("non-accepted filter didn't include both rows: %+v %v", rows, err)
	}
	byID := make(map[string]AgreementRecord)
	for _, row := range rows {
		byID[row.DeviceID] = row
	}
	row := byID[dev.ID]
	if row.DecisionState != "withdrawn" || row.Accepted || row.WithdrawnAt == nil || !row.WithdrawnAt.Equal(*withdrawn.DecidedAt) ||
		row.AcceptedAt == nil || !row.AcceptedAt.Equal(original.AcceptedAt) || row.IP == nil || *row.IP != original.IP {
		t.Fatalf("lost withdrawal or original consent: %+v", row)
	}
	row = byID[pending.ID]
	if row.DecisionState != "pending" || row.Accepted || row.AcceptedAt != nil || row.WithdrawnAt != nil || row.IP != nil {
		t.Fatalf("invented a decision for unconfirmed installation: %+v", row)
	}
	filter.DeviceID = dev.ID
	filter.IP = original.IP
	rows, err = s.Records(filter)
	if err != nil || len(rows) != 1 || rows[0].DecisionState != "withdrawn" {
		t.Fatalf("historical acceptance-IP filter not preserved: %+v %v", rows, err)
	}
	if _, err = s.ApplyDecision(cred, decisionAction(withdrawn, "accept", decisionSecond)); err != nil {
		t.Fatal(err)
	}
	yes := true
	filter.Accepted = &yes
	rows, err = s.Records(filter)
	if err != nil || len(rows) != 1 || rows[0].DecisionState != "accepted" || rows[0].WithdrawnAt != nil {
		t.Fatalf("current state does not reflect fresh acceptance: %+v %v", rows, err)
	}
}
