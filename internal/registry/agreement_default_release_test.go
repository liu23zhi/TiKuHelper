package registry

import (
	"errors"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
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

func TestDefaultAgreementReleaseInitialization(t *testing.T) {
	template := service.ApprovedDiagnosticAgreementTemplate()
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
		{name: "untouched-legacy-seed", legacy: true, drafts: []entity.AgreementDraft{{Revision: 1, AgreementContent: template}}, wantDefault: true},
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
			if tc.priorRelease {
				// Model old servers which kept a published draft next to its immutable release.
				saved, err := store.SaveDraft(0, 0, custom)
				if err != nil {
					t.Fatal(err)
				}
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

			current, err := store.Current()
			switch {
			case tc.wantDefault:
				if err != nil || current.Version != template.Version || current.Summary != template.Summary || current.Body != template.Body || current.PublishedAt.IsZero() {
					t.Fatalf("current is not the exact published built-in v1.0: version=%q id=%d published=%v, err=%v", current.Version, current.ID, current.PublishedAt, err)
				}
				if tc.legacy && current.DraftID != wantDrafts[0].ID {
					t.Fatalf("legacy draft was not used: draft ID %d, want %d", current.DraftID, wantDrafts[0].ID)
				}
				wantDrafts = nil
			case tc.priorRelease && !tc.historyWithoutHead:
				if err != nil || current.Version != custom.Version || current.Body != custom.Body {
					t.Fatalf("existing current release was replaced: version=%q id=%d err=%v", current.Version, current.ID, err)
				}
			default:
				if !errors.Is(err, gorm.ErrRecordNotFound) {
					t.Fatalf("published unexpectedly: version=%q id=%d err=%v", current.Version, current.ID, err)
				}
			}

			var releaseCount int64
			if err := db.Model(&entity.AgreementRelease{}).Count(&releaseCount).Error; err != nil {
				t.Fatal(err)
			}
			var wantReleaseCount int64
			if tc.wantDefault || tc.priorRelease {
				wantReleaseCount = 1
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
				if _, err := store.Current(); !errors.Is(err, gorm.ErrRecordNotFound) {
					t.Fatalf("later deletion of a custom draft was treated as first use: %v", err)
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
	if release, err := store.Current(); err != nil || release.Version != "v1.0" {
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
			template := service.ApprovedDiagnosticAgreementTemplate()
			if legacy {
				if err := db.Create(&entity.SystemSetting{Key: defaultAgreementDraftMarker, Value: "1"}).Error; err != nil {
					t.Fatal(err)
				}
				if err := db.Create(&entity.AgreementDraft{Revision: 1, AgreementContent: template}).Error; err != nil {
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
				{&entity.AgreementRelease{}, 1},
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
