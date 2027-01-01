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

// Exercise a database initialized with the older built-in body without
// changing a published release or relaxing the scope/version unique key.
func seedPreImageRelease(t *testing.T, s AgreementStore) entity.AgreementRelease {
	t.Helper()
	base := baseAgreementTemplate(s.Scope)
	old := entity.AgreementRelease{Scope: s.Scope, DraftID: 101, Revision: 1, Version: base.Version, Summary: base.Summary, Body: base.Body}
	if err := s.DB.Create(&old).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Model(&entity.AgreementHead{}).Where("id = ?", AgreementHeadID(s.Scope)).Update("release_id", old.ID).Error; err != nil {
		t.Fatal(err)
	}
	return old
}

func TestBuiltInAgreementVersionAlwaysV10(t *testing.T) {
	for _, scope := range []string{"", AgreementWebUI, ClientKindExtension, AgreementNativeBrowser, ClientKindExamClient} {
		c := AgreementTemplate(scope)
		if c.Version != "v1.0" || !strings.Contains(c.Body, "版本 v1.0\n") && !strings.Contains(c.Body, "版本：v1.0\n") {
			t.Fatalf("built-in %q must keep v1.0 in metadata and displayed body", scope)
		}
	}
}

func TestImageAgreementTemplatesAndGrants(t *testing.T) {
	if AgreementTemplate(AgreementWebUI) != baseAgreementTemplate(AgreementWebUI) {
		t.Fatal("the web site has no new capture permission")
	}
	for _, tc := range []struct{ scope, oldHash, imageV1Hash, hash string }{
		{ClientKindExtension, extensionAgreementV1Hash, extensionAgreementImageV1Hash, ExtensionAgreementHash},
		{AgreementNativeBrowser, nativeBrowserAgreementV1Hash, nativeBrowserAgreementImageV1Hash, NativeBrowserAgreementHash},
		{ClientKindExamClient, examAgreementV1Hash, ExamAgreementImageV1Hash, ExamAgreementHash},
	} {
		t.Run(tc.scope, func(t *testing.T) {
			store := newImageAgreementStore(t, tc.scope)
			old := baseAgreementTemplate(tc.scope)
			imgV1 := imageV1AgreementTemplate(tc.scope)
			if AgreementContentHash(old.Body) != tc.oldHash || !isDiagnosticReceiptAgreement(old.Version, tc.oldHash) ||
				AgreementContentHash(imgV1.Body) != tc.imageV1Hash || !isDiagnosticReceiptAgreement(imgV1.Version, tc.imageV1Hash) ||
				isStackDiagnosticAgreement(old.Version, tc.oldHash) || isStackDiagnosticAgreement(imgV1.Version, tc.imageV1Hash) {
				t.Fatal("historical notice or diagnostic policy changed")
			}
			next := AgreementTemplate(tc.scope)
			for _, term := range []string{"版本 v1.0", "Base64", "原始图片地址", "首次普通搜题不采集或上传整题区域截图", "与各张图片共同提交", "不上传完整标签页", "即使最终没有获得有效答案", "白名单错误类型", "仅限本客户端自身脚本的脱敏调用帧", "第三方脚本堆栈或原始异常消息文本"} {
				if !strings.Contains(next.Body, term) {
					t.Fatalf("missing disclosure %q", term)
				}
			}
			if tc.scope == ClientKindExamClient {
				stackV1 := stackV1AgreementTemplate(tc.scope)
				if AgreementContentHash(stackV1.Body) != examAgreementStackV1Hash ||
					!isDiagnosticReceiptAgreement(stackV1.Version, examAgreementStackV1Hash) ||
					!isAutomaticWindowsAgreement(stackV1.Version, examAgreementStackV1Hash) ||
					!isStackDiagnosticAgreement(stackV1.Version, examAgreementStackV1Hash) ||
					isAuxDeviceDiagnosticAgreement(stackV1.Version, examAgreementStackV1Hash) {
					t.Fatal("preserved 2026-12-31 exam stack notice changed or inherited aux-device rights")
				}
				if !strings.Contains(next.Body, "aux_device_sn") || !isAuxDeviceDiagnosticAgreement(next.Version, tc.hash) {
					t.Fatal("current v1.0 exam agreement must disclose aux_device_sn and authorize it")
				}
				for _, forbidden := range []string{"2027-01-02", "2027-01-01", "2026-12-31", "2026-12-28"} {
					if strings.Contains(next.Body, forbidden) || strings.Contains(next.Summary, forbidden) || strings.Contains(next.Version, forbidden) {
						t.Fatalf("user-facing exam agreement must not embed revision date %q", forbidden)
					}
				}
			}
			if tc.scope == ClientKindExtension {
				stackV1 := stackV1AgreementTemplate(tc.scope)
				if AgreementContentHash(stackV1.Body) != extensionAgreementStackV1Hash ||
					!isDiagnosticReceiptAgreement(stackV1.Version, extensionAgreementStackV1Hash) ||
					!isExtensionSwitchAgreement(stackV1.Version, extensionAgreementStackV1Hash) ||
					!isStackDiagnosticAgreement(stackV1.Version, extensionAgreementStackV1Hash) {
					t.Fatal("preserved 2026-12-31 extension stack notice changed")
				}
				if !strings.Contains(next.Body, extensionWithdrawalLocalSettingsClause) ||
					strings.Contains(next.Body, legacyExtensionWithdrawalSettingsClause) {
					t.Fatal("extension agreement must clarify local tiku settings remain available after withdrawal")
				}
				for _, forbidden := range []string{"2027-01-01", "2026-12-31", "2026-12-28"} {
					if strings.Contains(next.Body, forbidden) || strings.Contains(next.Summary, forbidden) || strings.Contains(next.Version, forbidden) {
						t.Fatalf("user-facing agreement must not embed revision date %q", forbidden)
					}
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
			if cur.Version != "v1.0" || cur.Version != old.Version || tc.hash == tc.oldHash || tc.hash == tc.imageV1Hash || AgreementContentHash(cur.Body) != tc.hash ||
				!isDiagnosticReceiptAgreement(cur.Version, tc.hash) || isDiagnosticStatusAgreement(cur.Version, tc.hash) ||
				!isStackDiagnosticAgreement(cur.Version, tc.hash) ||
				isExtensionSwitchAgreement(cur.Version, tc.hash) != (tc.scope == ClientKindExtension) ||
				isAutomaticWindowsAgreement(cur.Version, tc.hash) != (tc.scope != ClientKindExtension) ||
				isDiagnosticReceiptAgreement("other", tc.oldHash) || isDiagnosticReceiptAgreement("other", tc.hash) ||
				isStackDiagnosticAgreement("other", tc.hash) {
				t.Fatal("notice, diagnostics or status scoped incorrectly")
			}
		})
	}
}

func TestImageAgreementRequiresFreshDeviceDecision(t *testing.T) {
	for _, scope := range []string{ClientKindExtension, AgreementNativeBrowser} {
		t.Run(scope, func(t *testing.T) {
			s := newImageAgreementStore(t, scope)
			decisionFixturePublish(t, s, AgreementTemplate(scope))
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
			check(false)
			before, err := s.DecisionStatus(creds)
			if err != nil {
				t.Fatal(err)
			}
			stale := decisionAction(before, "accept", decisionFirst)
			stale.ContentHash = AgreementContentHash(baseAgreementTemplate(scope).Body)
			if _, err = s.ApplyDecision(creds, stale); err == nil {
				t.Fatal("old v1.0 digest accepted")
			}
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
	cur := decisionFixturePublish(t, s, AgreementTemplate(s.Scope))
	oldID := cur.ID + 100
	script := entity.UserScript{AgreementReleaseID: &oldID, UserID: 23, Enabled: true, ShortCode: "image-example"}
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
	if err := s.DB.Model(&script).Update("agreement_release_id", cur.ID).Error; err != nil {
		t.Fatal(err)
	}
	check(true)
	if err := s.DB.Model(&script).Update("enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	check(false)
}

func TestHistoricalV10CannotGrantImagesOrBeReplaced(t *testing.T) {
	for _, scope := range []string{ClientKindExtension, AgreementNativeBrowser, ClientKindExamClient} {
		t.Run(scope, func(t *testing.T) {
			s := newImageAgreementStore(t, scope)
			old := seedPreImageRelease(t, s)
			if old.Version != "v1.0" || old.Body == AgreementTemplate(scope).Body {
				t.Fatal("invalid historical fixture")
			}
			if scope == ClientKindExamClient {
				script := entity.UserScript{AgreementReleaseID: &old.ID, UserID: 23, Enabled: true, ShortCode: "old-images"}
				if err := s.DB.Create(&script).Error; err != nil {
					t.Fatal(err)
				}
				if ImageAgreementCurrent(s.DB, scope, script.UserID, "", script.ID) {
					t.Fatal("historical script gained image rights")
				}
			} else {
				auth := decisionFixtureOwner(t, s.DB, "previous-owner")
				_, creds := decisionFixtureDevice(t, s, auth)
				creds.BusinessDevice = "old-device"
				before, err := s.DecisionStatus(creds)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = s.ApplyDecision(creds, decisionAction(before, "accept", decisionFirst)); err != nil {
					t.Fatal(err)
				}
				if _, err = s.DecisionStatus(creds); err != nil {
					t.Fatal(err)
				}
				var user entity.User
				if err = s.DB.First(&user).Error; err != nil {
					t.Fatal(err)
				}
				if ok, err := ClientAgreementCurrent(s.DB, scope, user.ID, creds.BusinessDevice); err != nil || !ok || ImageAgreementCurrent(s.DB, scope, user.ID, creds.BusinessDevice, 0) {
					t.Fatal("historical v1.0 must retain only its original permissions")
				}
			}
			draft, err := s.SaveDraft(0, 0, AgreementTemplate(scope))
			if err != nil {
				t.Fatal(err)
			}
			if _, err = s.Publish(draft.ID, draft.Revision); !errors.Is(err, ErrAgreementVersionPublished) {
				t.Fatalf("unexpected publication: %v", err)
			}
			if cur, err := s.Current(); err != nil || cur.ID != old.ID || cur.Body != old.Body {
				t.Fatal("historical publication was replaced")
			}
		})
	}
}

func TestImageOnlyV10RetainsImagesButCannotGrantStackDiagnostics(t *testing.T) {
	for _, scope := range []string{ClientKindExtension, AgreementNativeBrowser, ClientKindExamClient} {
		t.Run(scope, func(t *testing.T) {
			s := newImageAgreementStore(t, scope)
			imgV1 := imageV1AgreementTemplate(scope)
			old := entity.AgreementRelease{Scope: scope, DraftID: 102, Revision: 1, Version: imgV1.Version, Summary: imgV1.Summary, Body: imgV1.Body}
			if err := s.DB.Create(&old).Error; err != nil {
				t.Fatal(err)
			}
			if err := s.DB.Model(&entity.AgreementHead{}).Where("id = ?", AgreementHeadID(scope)).Update("release_id", old.ID).Error; err != nil {
				t.Fatal(err)
			}
			if scope == ClientKindExamClient {
				script := entity.UserScript{AgreementReleaseID: &old.ID, UserID: 29, Enabled: true, ShortCode: "img-v1-only"}
				if err := s.DB.Create(&script).Error; err != nil {
					t.Fatal(err)
				}
				if !ImageAgreementCurrent(s.DB, scope, script.UserID, "", script.ID) {
					t.Fatal("image-only v1.0 script should keep image rights")
				}
				if StackDiagnosticAgreementCurrent(s.DB, scope, script.UserID, "", script.ID) {
					t.Fatal("image-only v1.0 script must NOT inherit stack diagnostic rights")
				}
				if got := CurrentImageAgreementHash(s.DB, scope, script.UserID, "", script.ID); got != ExamAgreementImageV1Hash {
					t.Fatalf("unexpected image-v1 hash: %s", got)
				}
			} else {
				auth := decisionFixtureOwner(t, s.DB, "img-v1-owner")
				_, creds := decisionFixtureDevice(t, s, auth)
				creds.BusinessDevice = "img-v1-device"
				before, err := s.DecisionStatus(creds)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = s.ApplyDecision(creds, decisionAction(before, "accept", decisionFirst)); err != nil {
					t.Fatal(err)
				}
				if _, err = s.DecisionStatus(creds); err != nil {
					t.Fatal(err)
				}
				var user entity.User
				if err = s.DB.First(&user).Error; err != nil {
					t.Fatal(err)
				}
				if !ImageAgreementCurrent(s.DB, scope, user.ID, creds.BusinessDevice, 0) {
					t.Fatal("image-only v1.0 device should keep image rights")
				}
				if StackDiagnosticAgreementCurrent(s.DB, scope, user.ID, creds.BusinessDevice, 0) {
					t.Fatal("image-only v1.0 device must NOT inherit stack diagnostic rights")
				}
			}
		})
	}
}

func TestPreservedExtensionStackV1RetainsRightsWithoutOverwriting(t *testing.T) {
	s := newImageAgreementStore(t, ClientKindExtension)
	stackV1 := stackV1AgreementTemplate(ClientKindExtension)
	old := entity.AgreementRelease{Scope: ClientKindExtension, DraftID: 103, Revision: 1, Version: stackV1.Version, Summary: stackV1.Summary, Body: stackV1.Body}
	if err := s.DB.Create(&old).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Model(&entity.AgreementHead{}).Where("id = ?", AgreementHeadID(ClientKindExtension)).Update("release_id", old.ID).Error; err != nil {
		t.Fatal(err)
	}
	auth := decisionFixtureOwner(t, s.DB, "stack-v1-owner")
	_, creds := decisionFixtureDevice(t, s, auth)
	creds.BusinessDevice = "stack-v1-device"
	before, err := s.DecisionStatus(creds)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ApplyDecision(creds, decisionAction(before, "accept", decisionFirst)); err != nil {
		t.Fatal(err)
	}
	if _, err = s.DecisionStatus(creds); err != nil {
		t.Fatal(err)
	}
	var user entity.User
	if err = s.DB.First(&user).Error; err != nil {
		t.Fatal(err)
	}
	if !ImageAgreementCurrent(s.DB, ClientKindExtension, user.ID, creds.BusinessDevice, 0) {
		t.Fatal("preserved stack-v1 extension release should keep image rights")
	}
	if !StackDiagnosticAgreementCurrent(s.DB, ClientKindExtension, user.ID, creds.BusinessDevice, 0) {
		t.Fatal("preserved stack-v1 extension release should keep stack diagnostic rights")
	}
	draft, err := s.SaveDraft(0, 0, AgreementTemplate(ClientKindExtension))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Publish(draft.ID, draft.Revision); !errors.Is(err, ErrAgreementVersionPublished) {
		t.Fatalf("unexpected publication over existing v1.0 release: %v", err)
	}
	if cur, err := s.Current(); err != nil || cur.ID != old.ID || cur.Body != old.Body {
		t.Fatal("preserved stack-v1 publication was overwritten")
	}
}

func TestPreservedExamStackV1RetainsStackButNotAuxDevicePermission(t *testing.T) {
	s := newImageAgreementStore(t, ClientKindExamClient)
	stackV1 := stackV1AgreementTemplate(ClientKindExamClient)
	old := entity.AgreementRelease{Scope: ClientKindExamClient, DraftID: 104, Revision: 1, Version: stackV1.Version, Summary: stackV1.Summary, Body: stackV1.Body}
	if err := s.DB.Create(&old).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.DB.Model(&entity.AgreementHead{}).Where("id = ?", AgreementHeadID(ClientKindExamClient)).Update("release_id", old.ID).Error; err != nil {
		t.Fatal(err)
	}
	script := entity.UserScript{AgreementReleaseID: &old.ID, UserID: 37, Enabled: true, ShortCode: "exam-stack-v1"}
	if err := s.DB.Create(&script).Error; err != nil {
		t.Fatal(err)
	}
	if !ImageAgreementCurrent(s.DB, ClientKindExamClient, script.UserID, "", script.ID) {
		t.Fatal("preserved stack-v1 exam script must keep image rights")
	}
	if !StackDiagnosticAgreementCurrent(s.DB, ClientKindExamClient, script.UserID, "", script.ID) {
		t.Fatal("preserved stack-v1 exam script must keep stack diagnostic rights")
	}
	if AuxDeviceDiagnosticAgreementCurrent(s.DB, script.UserID, script.ID) {
		t.Fatal("preserved stack-v1 exam script must NOT inherit CH552 aux_device_sn permission")
	}
}
