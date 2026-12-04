package service

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

func examConsentFixtureUser(t *testing.T, db *gorm.DB, name, role string) entity.User {
	t.Helper()
	user := entity.User{Username: name, Role: role, Status: "enabled"}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	return user
}

func examConsentFixtureDecision(t *testing.T, s AgreementStore, ownerID, decisionOwnerID int32, decisionKind, action string) entity.AgreementConsent {
	t.Helper()
	release, err := s.Current()
	if err != nil {
		t.Fatal(err)
	}
	device, _, err := s.Enroll()
	if err != nil {
		t.Fatal(err)
	}
	if err = s.DB.Model(&device).Updates(map[string]any{"user_id": ownerID, "client_kind": ClientKindExamClient}).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	consent := entity.AgreementConsent{UserID: &decisionOwnerID, ReleaseID: release.ID, Version: release.Version, DeviceID: device.ID,
		ClientKind: decisionKind, IP: "192.0.2.91", AcceptedAt: now.Add(-time.Minute)}
	if err = s.DB.Create(&consent).Error; err != nil {
		t.Fatal(err)
	}
	if action != "" {
		decision := entity.AgreementDecision{UserID: &decisionOwnerID, ReleaseID: release.ID, DeviceID: device.ID, ClientKind: decisionKind,
			Epoch: 1, Action: action, RequestID: uuid.NewString(), DecidedAt: now}
		if err = s.DB.Create(&decision).Error; err != nil {
			t.Fatal(err)
		}
	}
	return consent
}

func TestAdminExamConsentListAndWithdrawalPreserveOwnerAndAuditActor(t *testing.T) {
	s := newDecisionFixture(t)
	if err := s.DB.AutoMigrate(&entity.Log{}); err != nil {
		t.Fatal(err)
	}
	admin := examConsentFixtureUser(t, s.DB, "fixture-admin", "admin")
	first := examConsentFixtureUser(t, s.DB, "fixture-first", "user")
	second := examConsentFixtureUser(t, s.DB, "fixture-second", "user")
	initial := examConsentFixtureDecision(t, s, first.ID, first.ID, ClientKindExamClient, "")
	active := examConsentFixtureDecision(t, s, second.ID, second.ID, ClientKindExamClient, agreementDecisionAccept)
	rebinding := examConsentFixtureDecision(t, s, first.ID, first.ID, ClientKindExamClient, agreementDecisionAccept)
	wrongKind := examConsentFixtureDecision(t, s, first.ID, first.ID, ClientKindUnknown, agreementDecisionAccept)
	_ = examConsentFixtureDecision(t, s, first.ID, first.ID, ClientKindExamClient, agreementDecisionWithdraw)

	firstPage, err := s.AdminExamConsents(nil, 1, 0)
	if err != nil || !firstPage.More || len(firstPage.Items) != 1 || firstPage.Items[0].DeviceID != rebinding.DeviceID {
		t.Fatalf("first page: %+v, %v", firstPage, err)
	}
	rest, err := s.AdminExamConsents(nil, 2, 1)
	if err != nil || rest.More || len(rest.Items) != 2 || rest.Items[0].DeviceID != active.DeviceID ||
		rest.Items[0].UserID != second.ID || rest.Items[0].Epoch != 1 || rest.Items[1].DeviceID != initial.DeviceID || rest.Items[1].Epoch != 0 {
		t.Fatalf("second page: %+v, %v", rest, err)
	}
	filtered, err := s.AdminExamConsents(&second.ID, 10, 0)
	if err != nil || filtered.More || len(filtered.Items) != 1 || filtered.Items[0] != rest.Items[0] {
		t.Fatalf("filtered list: %+v, %v", filtered, err)
	}
	if _, err = s.AdminExamConsents(nil, 101, 0); !errors.Is(err, ErrAgreementInput) {
		t.Fatalf("overlong page = %v", err)
	}

	target := filtered.Items[0]
	if err = s.WithdrawAdminExamConsent(second.ID, target.ConsentRef, &target.Epoch); !errors.Is(err, ErrAgreementAdminRequired) {
		t.Fatalf("non-admin withdrew: %v", err)
	}
	if err = s.DB.Model(&entity.AgreementDevice{}).Where("id = ?", rebinding.DeviceID).Update("user_id", second.ID).Error; err != nil {
		t.Fatal(err)
	}
	stale := firstPage.Items[0]
	if err = s.WithdrawAdminExamConsent(admin.ID, stale.ConsentRef, &stale.Epoch); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("accepted consent of previous device owner could be withdrawn: %v", err)
	}
	if err = s.WithdrawAdminExamConsent(admin.ID, strconv.FormatInt(wrongKind.ID, 10), &target.Epoch); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("ordinary decision through exam administration: %v", err)
	}
	if err = s.WithdrawAdminExamConsent(admin.ID, target.ConsentRef, &target.Epoch); err != nil {
		t.Fatal(err)
	}
	if err = s.WithdrawAdminExamConsent(admin.ID, target.ConsentRef, &target.Epoch); !errors.Is(err, ErrAgreementConflict) {
		t.Fatalf("stale withdrawal repeated: %v", err)
	}
	remaining, err := s.AdminExamConsents(nil, 10, 0)
	if err != nil || remaining.More || len(remaining.Items) != 1 || remaining.Items[0].DeviceID != initial.DeviceID {
		t.Fatalf("wrong decision changed: %+v, %v", remaining, err)
	}
	own, err := s.OwnerExamConsents(second.ID)
	if err != nil || own.More || len(own.Items) != 0 {
		t.Fatalf("owner API can still see withdrawn decision: %+v, %v", own, err)
	}
	var decision entity.AgreementDecision
	if err = s.DB.Where("device_id = ? AND epoch = 2", active.DeviceID).Take(&decision).Error; err != nil || decision.UserID == nil ||
		*decision.UserID != second.ID || decision.Action != agreementDecisionWithdraw || decision.ClientKind != ClientKindExamClient {
		t.Fatalf("decision must retain actual owner: %+v, %v", decision, err)
	}
	var audits []entity.Log
	if err = s.DB.Find(&audits).Error; err != nil || len(audits) != 1 {
		t.Fatalf("expected one successful admin audit, got %d, %v", len(audits), err)
	}
	audit := audits[0]
	if audit.UserID != admin.ID || audit.Username != admin.Username || audit.Module != "agreement" || audit.Action != 1 ||
		audit.CorrelationID != decision.RequestID || !strings.Contains(audit.OldAnswer, `"targetUserId":`+strconv.Itoa(int(second.ID))) ||
		strings.Contains(audit.OldAnswer+audit.NewAnswer, active.DeviceID) || audit.ClientIP != "" {
		t.Fatalf("unexpected audit detail: %+v", audit)
	}
}

func TestAdminExamConsentAuditFailureKeepsExistingConsent(t *testing.T) {
	s := newDecisionFixture(t) // logs intentionally absent: audit write must fail.
	admin := examConsentFixtureUser(t, s.DB, "fixture-admin", "admin")
	owner := examConsentFixtureUser(t, s.DB, "fixture-owner", "user")
	row := examConsentFixtureDecision(t, s, owner.ID, owner.ID, ClientKindExamClient, agreementDecisionAccept)
	before, err := s.AdminExamConsents(&owner.ID, 10, 0)
	if err != nil || len(before.Items) != 1 {
		t.Fatalf("test needs one consent: %+v, %v", before, err)
	}
	item := before.Items[0]
	if err = s.WithdrawAdminExamConsent(admin.ID, item.ConsentRef, &item.Epoch); err == nil {
		t.Fatal("withdraw succeeded without its audit row")
	}
	var count int64
	if err = s.DB.Model(&entity.AgreementDecision{}).Where("device_id = ?", row.DeviceID).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("failed audit left withdrawal behind: %d, %v", count, err)
	}
	after, err := s.AdminExamConsents(&owner.ID, 10, 0)
	if err != nil || len(after.Items) != 1 || after.Items[0] != item {
		t.Fatalf("failed audit changed existing consent: %+v, %v", after, err)
	}
}
