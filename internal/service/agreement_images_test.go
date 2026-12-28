package service

import (
	"errors"
	"strings"
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
)

func newImageAgreementStore(t *testing.T, scope string) AgreementStore {
	t.Helper()
	db := newScriptTestDB(t)
	if err := db.AutoMigrate(&entity.AgreementHead{}, &entity.AgreementDraft{}, &entity.AgreementRelease{},
		&entity.AgreementDecision{}, &entity.AgreementConsent{}, &entity.AgreementDevice{}, &entity.AgreementUse{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&entity.AgreementHead{ID: AgreementHeadID(scope), Scope: scope}).Error; err != nil {
		t.Fatal(err)
	}
	return AgreementStore{DB: db, Scope: scope}
}

func TestImageAgreementTemplatesAndGrants(t *testing.T) {
	if AgreementTemplate(AgreementWebUI) != agreementV1Template(AgreementWebUI) {
		t.Fatal("the web site has no new capture permission")
	}
	for _, tc := range []struct{ scope, oldHash, hash string }{
		{ClientKindExtension, extensionAgreementV1Hash, ExtensionAgreementHash},
		{AgreementNativeBrowser, nativeBrowserAgreementV1Hash, NativeBrowserAgreementHash},
		{ClientKindExamClient, examAgreementV1Hash, ExamAgreementHash},
	} {
		t.Run(tc.scope, func(t *testing.T) {
			store := newImageAgreementStore(t, tc.scope)
			old := decisionFixturePublish(t, store, agreementV1Template(tc.scope))
			if AgreementContentHash(old.Body) != tc.oldHash || !isDiagnosticReceiptAgreement(old.Version, tc.oldHash) {
				t.Fatal("historical notice or diagnostic policy changed")
			}
			next := AgreementTemplate(tc.scope)
			for _, term := range []string{"版本 v1.2", "Base64", "原始图片地址", "首次普通搜题不采集或上传整题区域截图", "与各张图片共同提交", "不上传完整标签页", "即使最终没有获得有效答案"} {
				if !strings.Contains(next.Body, term) {
					t.Fatalf("missing disclosure %q", term)
				}
			}
			bad := next
			bad.Body += "!"
			d, err := store.SaveDraft(0, 0, bad)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = store.Publish(d.ID, d.Revision); !errors.Is(err, ErrAgreementReservedContent) {
				t.Fatalf("changed default published: %v", err)
			}
			cur := decisionFixturePublish(t, store, next)
			if cur.ID == old.ID || cur.Version != ImageAgreementVersion || AgreementContentHash(cur.Body) != tc.hash ||
				!isDiagnosticReceiptAgreement(cur.Version, tc.hash) || isDiagnosticStatusAgreement(cur.Version, tc.hash) ||
				isExtensionSwitchAgreement(cur.Version, tc.hash) != (tc.scope == ClientKindExtension) ||
				isAutomaticWindowsAgreement(cur.Version, tc.hash) != (tc.scope != ClientKindExtension) ||
				isDiagnosticReceiptAgreement(cur.Version, tc.oldHash) || isDiagnosticReceiptAgreement(old.Version, tc.hash) {
				t.Fatal("notice, diagnostics or status scoped incorrectly")
			}
		})
	}
}

func TestImageAgreementRequiresFreshDeviceDecision(t *testing.T) {
	for _, scope := range []string{ClientKindExtension, AgreementNativeBrowser} {
		t.Run(scope, func(t *testing.T) {
			s := newImageAgreementStore(t, scope)
			decisionFixturePublish(t, s, agreementV1Template(scope))
			auth := decisionFixtureOwner(t, s.DB, "image-owner")
			_, creds := decisionFixtureDevice(t, s, auth)
			creds.BusinessDevice = "image-test-device"
			var user entity.User
			if err := s.DB.First(&user).Error; err != nil {
				t.Fatal(err)
			}
			check := func(want bool) {
				t.Helper()
				if ImageAgreementCurrent(s.DB, scope, user.ID, creds.BusinessDevice, 0) != want ||
					ImageAgreementCurrent(s.DB, "", user.ID, creds.BusinessDevice, 0) != want ||
					ImageAgreementCurrent(s.DB, scope, user.ID+1, creds.BusinessDevice, 0) ||
					ImageAgreementCurrent(s.DB, scope, user.ID, "another-device", 0) ||
					ImageAgreementCurrent(s.DB, AgreementWebUI, user.ID, creds.BusinessDevice, 0) {
					t.Fatalf("device agreement should allow only current actor: want %v", want)
				}
			}
			decide := func(action, key string) {
				t.Helper()
				before, err := s.DecisionStatus(creds)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = s.ApplyDecision(creds, decisionAction(before, action, key)); err != nil {
					t.Fatal(err)
				}
				if _, err = s.DecisionStatus(creds); err != nil {
					t.Fatal(err)
				}
			}
			decide("accept", decisionFirst)
			check(false)
			decisionFixturePublish(t, s, AgreementTemplate(scope))
			check(false)
			decide("accept", decisionSecond)
			check(true)
			decide("withdraw", decisionThird)
			check(false)
		})
	}
}

func TestImageAgreementExamIsBoundToEnabledSignedScript(t *testing.T) {
	s := newImageAgreementStore(t, ClientKindExamClient)
	old := decisionFixturePublish(t, s, agreementV1Template(s.Scope))
	script := entity.UserScript{AgreementReleaseID: &old.ID, UserID: 23, Enabled: true, ShortCode: "image-example"}
	if err := s.DB.Create(&script).Error; err != nil {
		t.Fatal(err)
	}
	check := func(want bool) {
		t.Helper()
		if ImageAgreementCurrent(s.DB, "", script.UserID, "", script.ID) != want ||
			ImageAgreementCurrent(s.DB, ClientKindExamClient, script.UserID, "", script.ID) != want ||
			ImageAgreementCurrent(s.DB, ClientKindExtension, script.UserID, "", script.ID) ||
			ImageAgreementCurrent(s.DB, "", script.UserID+1, "", script.ID) {
			t.Fatalf("script image grant mismatch: want %v", want)
		}
	}
	check(false)
	cur := decisionFixturePublish(t, s, AgreementTemplate(s.Scope))
	check(false)
	if err := s.DB.Model(&script).Update("agreement_release_id", cur.ID).Error; err != nil {
		t.Fatal(err)
	}
	check(true)
	if err := s.DB.Model(&script).Update("enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	check(false)
}
