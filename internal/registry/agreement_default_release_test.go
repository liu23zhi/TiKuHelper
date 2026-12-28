package registry

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/internal/testfixture"
	"gorm.io/gorm"
)

func newAgreementBootstrapTestDB(t *testing.T) *gorm.DB {
	t.Helper()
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
	if err := db.AutoMigrate(&entity.SystemSetting{}); err != nil {
		t.Fatal(err)
	}
	if err := EnsureAgreementSchema(db); err != nil {
		t.Fatal(err)
	}
	return db
}

func legacyDefaultTemplate(t *testing.T, version string) entity.AgreementContent {
	t.Helper()
	body, err := os.ReadFile("../service/testdata/diagnostic-" + version + ".txt")
	if err != nil {
		t.Fatal(err)
	}
	return entity.AgreementContent{Version: version, Summary: "用户协议与必要运行日志告知", Body: string(body)}
}

func TestDefaultAgreementReleaseInitialization(t *testing.T) {
	old := legacyDefaultTemplate(t, "v1.0")
	retention := legacyDefaultTemplate(t, "v1.2-retention")
	extension := legacyDefaultTemplate(t, "v1.3-extension")
	optional := testfixture.OptionalWindowsNotice()
	template := service.ApprovedDiagnosticAgreementTemplate()
	if template.Version != "v1.0" || service.AgreementContentHash(template.Body) != "3f4434fa3d06ba0dc285ed3ad9cafa27b4046440c4e11a788f57de9eac643ca0" {
		t.Fatalf("wrong default template: %q", template.Version)
	}
	custom := entity.AgreementContent{Version: "custom", Summary: "existing", Body: "administrator draft"}
	for _, tc := range []struct {
		name               string
		legacy             bool
		drafts             []entity.AgreementDraft
		priorRelease       bool
		wantDefault        bool
		historyWithoutHead bool
	}{
		{name: "fresh-start", wantDefault: true},
		{name: "untouched-legacy-seed", legacy: true, drafts: []entity.AgreementDraft{{Revision: 1, AgreementContent: old}}, wantDefault: true},
		{name: "edited-legacy-seed", legacy: true, drafts: []entity.AgreementDraft{{Revision: 2, AgreementContent: old}}},
		{name: "unmarked-legacy-seed", drafts: []entity.AgreementDraft{{Revision: 1, AgreementContent: old}}},
		{name: "same-version-different-body", legacy: true, drafts: []entity.AgreementDraft{{Revision: 1, AgreementContent: entity.AgreementContent{Version: old.Version, Summary: old.Summary, Body: old.Body + "!"}}}},
		{name: "same-body-different-summary", legacy: true, drafts: []entity.AgreementDraft{{Revision: 1, AgreementContent: entity.AgreementContent{Version: old.Version, Summary: "我的草稿", Body: old.Body}}}},
		{name: "untouched-retention-seed", legacy: true, drafts: []entity.AgreementDraft{{Revision: 1, AgreementContent: retention}}, wantDefault: true},
		{name: "edited-retention-seed", legacy: true, drafts: []entity.AgreementDraft{{Revision: 2, AgreementContent: retention}}},
		{name: "unmarked-retention-seed", drafts: []entity.AgreementDraft{{Revision: 1, AgreementContent: retention}}},
		{name: "retention-body-changed", legacy: true, drafts: []entity.AgreementDraft{{Revision: 1, AgreementContent: entity.AgreementContent{Version: retention.Version, Summary: retention.Summary, Body: retention.Body + "!"}}}},
		{name: "retention-summary-changed", legacy: true, drafts: []entity.AgreementDraft{{Revision: 1, AgreementContent: entity.AgreementContent{Version: retention.Version, Summary: "自定义", Body: retention.Body}}}},
		{name: "untouched-extension-seed", legacy: true, drafts: []entity.AgreementDraft{{Revision: 1, AgreementContent: extension}}, wantDefault: true},
		{name: "edited-extension-seed", legacy: true, drafts: []entity.AgreementDraft{{Revision: 2, AgreementContent: extension}}},
		{name: "unmarked-extension-seed", drafts: []entity.AgreementDraft{{Revision: 1, AgreementContent: extension}}},
		{name: "extension-body-changed", legacy: true, drafts: []entity.AgreementDraft{{Revision: 1, AgreementContent: entity.AgreementContent{Version: extension.Version, Summary: extension.Summary, Body: extension.Body + "!"}}}},
		{name: "extension-summary-changed", legacy: true, drafts: []entity.AgreementDraft{{Revision: 1, AgreementContent: entity.AgreementContent{Version: extension.Version, Summary: "自定义", Body: extension.Body}}}},
		{name: "untouched-optional-windows-seed", legacy: true, drafts: []entity.AgreementDraft{{Revision: 1, AgreementContent: optional}}, wantDefault: true},
		{name: "edited-optional-windows-seed", legacy: true, drafts: []entity.AgreementDraft{{Revision: 2, AgreementContent: optional}}},
		{name: "unmarked-optional-windows-seed", drafts: []entity.AgreementDraft{{Revision: 1, AgreementContent: optional}}},
		{name: "untouched-automatic-windows-seed", legacy: true, drafts: []entity.AgreementDraft{{Revision: 1, AgreementContent: testfixture.AutomaticWindowsNotice()}}, wantDefault: true},
		{name: "edited-automatic-windows-seed", legacy: true, drafts: []entity.AgreementDraft{{Revision: 2, AgreementContent: testfixture.AutomaticWindowsNotice()}}},
		{name: "untouched-current-seed", legacy: true, drafts: []entity.AgreementDraft{{Revision: 1, AgreementContent: template}}, wantDefault: true},
		{name: "deleted-legacy-seed", legacy: true},
		{name: "edited-legacy-draft", legacy: true, drafts: []entity.AgreementDraft{{Revision: 2, AgreementContent: custom}}},
		{name: "byte-identical-but-edited-legacy-draft", legacy: true, drafts: []entity.AgreementDraft{{Revision: 2, AgreementContent: template}}},
		{name: "custom-legacy-draft", legacy: true, drafts: []entity.AgreementDraft{{Revision: 1, AgreementContent: custom}}},
		{name: "multiple-legacy-drafts", legacy: true, drafts: []entity.AgreementDraft{{Revision: 1, AgreementContent: template}, {Revision: 1, AgreementContent: custom}}},
		{name: "unmarked-exact-draft", drafts: []entity.AgreementDraft{{Revision: 1, AgreementContent: template}}},
		{name: "unmarked-custom-draft", drafts: []entity.AgreementDraft{{Revision: 1, AgreementContent: custom}}},
		{name: "existing-release", priorRelease: true, legacy: true, drafts: []entity.AgreementDraft{{Revision: 1, AgreementContent: template}}},
		{name: "historic-release-without-head", priorRelease: true, historyWithoutHead: true, legacy: true, drafts: []entity.AgreementDraft{{Revision: 1, AgreementContent: template}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := newAgreementBootstrapTestDB(t)
			store := service.AgreementStore{DB: db}
			if tc.legacy {
				if err := db.Create(&entity.SystemSetting{Key: defaultAgreementDraftMarker, Value: "1"}).Error; err != nil {
					t.Fatal(err)
				}
			}
			var prior entity.AgreementRelease
			var archivedDraft entity.AgreementDraft
			if tc.priorRelease {
				// Model old servers which kept a published draft next to its immutable release.
				saved, err := store.SaveDraft(0, 0, custom)
				if err != nil {
					t.Fatal(err)
				}
				archivedDraft = saved
				prior = entity.AgreementRelease{
					DraftID: saved.ID, Revision: saved.Revision, Version: custom.Version,
					Body: custom.Body, Summary: custom.Summary, PublishedAt: time.Date(2025, 3, 6, 5, 4, 3, 0, time.UTC),
				}
				if err := db.Create(&prior).Error; err != nil {
					t.Fatal(err)
				}
				if !tc.historyWithoutHead {
					if err := db.Model(&entity.AgreementHead{}).Where("id = ?", 1).Update("release_id", prior.ID).Error; err != nil {
						t.Fatal(err)
					}
				}
			}
			wantDrafts := append([]entity.AgreementDraft(nil), tc.drafts...)
			for i := range wantDrafts {
				if err := db.Create(&wantDrafts[i]).Error; err != nil {
					t.Fatal(err)
				}
			}

			for range 2 {
				if err := EnsureDefaultAgreementRelease(db); err != nil {
					t.Fatal(err)
				}
			}

			digests := map[string]bool{}
			for _, scope := range clientAgreementScopes {
				current, err := (service.AgreementStore{DB: db, Scope: scope}).Current()
				want := service.AgreementTemplate(scope)
				hash := service.AgreementContentHash(current.Body)
				if err != nil || current.Scope != scope || current.Version != want.Version || current.Summary != want.Summary || current.Body != want.Body || current.PublishedAt.IsZero() || digests[hash] {
					t.Fatalf("incorrect or shared default %s: %+v %v", scope, current.Version, err)
				}
				digests[hash] = true
			}
			if tc.wantDefault {
				wantDrafts = nil
			}
			var releaseCount int64
			if err := db.Model(&entity.AgreementRelease{}).Count(&releaseCount).Error; err != nil {
				t.Fatal(err)
			}
			wantReleaseCount := int64(len(clientAgreementScopes))
			if tc.priorRelease {
				wantReleaseCount++
			}
			if releaseCount != wantReleaseCount {
				t.Fatalf("got %d releases, want %d", releaseCount, wantReleaseCount)
			}
			if tc.priorRelease {
				var preserved entity.AgreementRelease
				if err := db.First(&preserved, prior.ID).Error; err != nil ||
					preserved.DraftID != prior.DraftID || preserved.Revision != prior.Revision ||
					preserved.Version != prior.Version || preserved.Summary != prior.Summary ||
					preserved.Body != prior.Body || !preserved.PublishedAt.Equal(prior.PublishedAt) {
					t.Fatalf("one-time startup changed the immutable release history: %v", err)
				}
			}
			if tc.wantDefault {
				for _, model := range []any{&entity.AgreementDevice{}, &entity.AgreementConsent{}, &entity.AgreementDecision{}, &entity.AgreementWebConsent{}} {
					var count int64
					if err := db.Model(model).Count(&count).Error; err != nil || count != 0 {
						t.Fatalf("publication created consent or a device in %T: count=%d err=%v", model, count, err)
					}
				}
			}
			if tc.priorRelease {
				wantDrafts = append([]entity.AgreementDraft{archivedDraft}, wantDrafts...)
			} else {
				var heads int64
				if err := db.Model(&entity.AgreementHead{}).Count(&heads).Error; err != nil || heads != 4 {
					t.Fatalf("expected only four active client heads, got %d: %v", heads, err)
				}
			}
			var drafts []entity.AgreementDraft
			if err := db.Order("id").Find(&drafts).Error; err != nil {
				t.Fatal(err)
			}
			if len(drafts) != len(wantDrafts) {
				t.Fatalf("got %d drafts, want %d", len(drafts), len(wantDrafts))
			}
			for i, want := range wantDrafts {
				if drafts[i] != want {
					t.Fatalf("draft %d was replaced or modified", want.ID)
				}
			}
			if tc.name == "unmarked-custom-draft" {
				if err := store.DeleteDraft(wantDrafts[0].ID); err != nil {
					t.Fatal(err)
				}
				if err := EnsureDefaultAgreementRelease(db); err != nil {
					t.Fatal(err)
				}
				if current, err := store.Current(); err != nil || current.Scope != service.ClientKindExtension || !digests[service.AgreementContentHash(current.Body)] {
					t.Fatalf("later deletion of an old draft changed the new release: %v", err)
				}
			}
		})
	}
}

func TestDefaultAgreementReleaseInitializationRollsBackOnMarkerFailure(t *testing.T) {
	db := newAgreementBootstrapTestDB(t)
	if err := db.Exec(`CREATE TRIGGER fail_release_init_marker BEFORE INSERT ON system_settings
		WHEN NEW.key = 'agreement_default_v1_release_initialized'
		BEGIN SELECT RAISE(ABORT, 'synthetic marker insert error'); END`).Error; err != nil {
		t.Fatal(err)
	}
	if err := EnsureDefaultAgreementRelease(db); err == nil {
		t.Fatal("bootstrap returned success after marker insert failed")
	}
	for _, model := range []any{&entity.AgreementRelease{}, &entity.AgreementDraft{}, &entity.SystemSetting{}} {
		var count int64
		if err := db.Model(model).Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("initialization leaked rows in %T after failure: count=%d err=%v", model, count, err)
		}
	}
	store := service.AgreementStore{DB: db}
	if _, err := store.Current(); !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("bootstrap published despite marker failure: %v", err)
	}
	if err := db.Exec("DROP TRIGGER fail_release_init_marker").Error; err != nil {
		t.Fatal(err)
	}
	if err := EnsureDefaultAgreementRelease(db); err != nil {
		t.Fatal(err)
	}
	if release, err := store.Current(); err != nil || release.Version != service.ImageAgreementVersion || release.Body != service.AgreementTemplate(service.ClientKindExtension).Body {
		t.Fatalf("bootstrap did not retry after rollback: version=%q err=%v", release.Version, err)
	}
}

// Use separate connections to exercise MariaDB's startup serialization instead of
// relying on SQLite's single-connection fixture to serialize the transactions.
func TestMariaDBAgreementReleaseInitialization(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		name := "fresh"
		if legacy {
			name = "legacy_seed"
		}
		t.Run(name, func(t *testing.T) {
			db := mysqlTestFreshDB(t)
			raw, err := db.DB()
			if err != nil {
				t.Fatal(err)
			}
			raw.SetMaxOpenConns(4)
			if err := db.AutoMigrate(&entity.SystemSetting{}); err != nil {
				t.Fatal(err)
			}
			if err := EnsureAgreementSchema(db); err != nil {
				t.Fatal(err)
			}
			template := service.AgreementTemplate(service.ClientKindExtension)
			if legacy {
				if err := db.Create(&entity.SystemSetting{Key: defaultAgreementDraftMarker, Value: "1"}).Error; err != nil {
					t.Fatal(err)
				}
				if err := db.Create(&entity.AgreementDraft{Revision: 1, AgreementContent: legacyDefaultTemplate(t, "v1.0")}).Error; err != nil {
					t.Fatal(err)
				}
			}
			start := make(chan struct{})
			out := make(chan error, 2)
			for range 2 {
				go func() {
					<-start
					out <- EnsureDefaultAgreementRelease(db)
				}()
			}
			close(start)
			for range 2 {
				if err := <-out; err != nil {
					t.Errorf("concurrent initializer returned %v", err)
				}
			}
			current, err := (service.AgreementStore{DB: db}).Current()
			if err != nil || current.Version != template.Version || current.Summary != template.Summary ||
				current.Body != template.Body || current.PublishedAt.IsZero() {
				t.Fatalf("wrong initialized MariaDB current agreement: version=%q err=%v", current.Version, err)
			}
			for _, tc := range []struct {
				model any
				want  int64
			}{
				{&entity.AgreementRelease{}, 4},
				{&entity.AgreementDraft{}, 0},
			} {
				var got int64
				if err := db.Model(tc.model).Count(&got).Error; err != nil || got != tc.want {
					t.Fatalf("MariaDB %T count=%d want=%d err=%v", tc.model, got, tc.want, err)
				}
			}
		})
	}
}

func TestDefaultAgreementUpgradePreservesPublishedNoticesAndTheirReceipts(t *testing.T) {
	t.Run("optional-windows", func(t *testing.T) { testDefaultUpgrade(t, testfixture.OptionalWindowsNotice()) })
	for _, version := range []string{"v1.0", "v1.2-retention", "v1.3-extension"} {
		t.Run(version, func(t *testing.T) { testDefaultUpgrade(t, legacyDefaultTemplate(t, version)) })
	}
}

func testDefaultUpgrade(t *testing.T, old entity.AgreementContent) {
	t.Helper()
	db := newAgreementBootstrapTestDB(t)
	store := service.AgreementStore{DB: db}
	draft, err := store.SaveDraft(0, 0, old)
	if err != nil {
		t.Fatal(err)
	}
	release, err := store.Publish(draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	owner := service.WebAgreementPrincipal{UserID: 21}
	receipt, err := store.AcceptWebAgreement(owner, old.Version, service.AgreementContentHash(old.Body), time.Now().UTC(), "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := EnsureDefaultAgreementRelease(db); err != nil {
			t.Fatal(err)
		}
	}
	current, accepted, err := store.WebAgreementStatus(owner, time.Now().UTC())
	if err != nil || accepted != nil || current.Scope != service.AgreementWebUI || current.ID == release.ID || current.Version != "v1.0" {
		t.Fatalf("common receipt must not authorize the new WebUI terms: %v", err)
	}
	var historical entity.AgreementRelease
	err = db.First(&historical, release.ID).Error
	if err != nil || historical.ID != release.ID || historical.Body != old.Body || historical.Version != old.Version {
		t.Fatalf("old release not preserved: %v", err)
	}
	var saved entity.AgreementWebConsent
	if err := db.Where("release_id=? AND subject=?", receipt.ReleaseID, receipt.Subject).First(&saved).Error; err != nil || saved.ContentHash != receipt.ContentHash || !saved.AcceptedAt.Equal(receipt.AcceptedAt) {
		t.Fatalf("historical receipt changed: %v", err)
	}
	if _, err := store.AcceptWebAgreement(owner, old.Version, service.AgreementContentHash(old.Body), time.Now().UTC(), "127.0.0.1"); !errors.Is(err, service.ErrAgreementConflict) {
		t.Fatalf("old document replay %v", err)
	}
	if _, err := store.AcceptWebAgreement(owner, current.Version, service.AgreementContentHash(current.Body), time.Now().UTC(), "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	for _, scope := range []string{service.ClientKindExtension, service.AgreementNativeBrowser, service.ClientKindExamClient} {
		selected := service.AgreementStore{DB: db, Scope: scope}
		draft, err := selected.SaveDraft(0, 0, entity.AgreementContent{Version: "v2", Summary: "new", Body: scope + " new"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = selected.Publish(draft.ID, draft.Revision); err != nil {
			t.Fatal(err)
		}
	}
	after, signed, err := store.WebAgreementStatus(owner, time.Now().UTC())
	if err != nil || after.ID != current.ID || signed == nil {
		t.Fatalf("unrelated publication invalidated WebUI: %v", err)
	}
}
