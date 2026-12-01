package registry

import (
	"errors"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

func TestDefaultAgreementDraftInitialization(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		priorDraft, priorRelease bool
	}{
		{name: "edit-and-delete-survive-startup"},
		{name: "existing-draft-untouched", priorDraft: true},
		{name: "existing-release-untouched", priorRelease: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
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
			store := service.AgreementStore{DB: db}
			fixture := entity.AgreementContent{Version: "custom", Summary: "existing", Body: "administrator draft"}
			if tc.priorDraft || tc.priorRelease {
				saved, err := store.SaveDraft(0, 0, fixture)
				if err != nil {
					t.Fatal(err)
				}
				if tc.priorRelease {
					if _, err := store.Publish(saved.ID, saved.Revision); err != nil {
						t.Fatal(err)
					}
					if err := store.DeleteDraft(saved.ID); err != nil {
						t.Fatal(err)
					}
				}
			}
			for range 2 {
				if err := EnsureDefaultAgreementDraft(db); err != nil {
					t.Fatal(err)
				}
			}
			var rows []entity.AgreementDraft
			all := func() []entity.AgreementDraft {
				t.Helper()
				rows = nil
				if err := db.Find(&rows).Error; err != nil {
					t.Fatal(err)
				}
				return rows
			}
			got := all()
			if tc.priorRelease {
				current, err := store.Current()
				if err != nil || current.Body != fixture.Body || len(got) != 0 {
					t.Fatal("overwrote historical workspace", err)
				}
				return
			}
			if len(got) != 1 {
				t.Fatalf("expected one draft, got %d", len(got))
			}
			if tc.priorDraft {
				if got[0].AgreementContent != fixture {
					t.Fatal("overwrote existing draft")
				}
				return
			}
			if _, err := store.Current(); !errors.Is(err, gorm.ErrRecordNotFound) {
				t.Fatal("startup published a release", err)
			}
			start := got[0]
			if start.AgreementContent != service.ApprovedDiagnosticAgreementTemplate() {
				t.Fatal("incorrect official template")
			}
			changed := start.AgreementContent
			changed.Body += "\neditor fixture"
			edited, err := store.SaveDraft(start.ID, start.Revision, changed)
			if err != nil {
				t.Fatal(err)
			}
			if err := EnsureDefaultAgreementDraft(db); err != nil {
				t.Fatal(err)
			}
			got = all()
			if len(got) != 1 || got[0] != edited {
				t.Fatal("startup lost edited draft")
			}
			if err := store.DeleteDraft(edited.ID); err != nil {
				t.Fatal(err)
			}
			if err := EnsureDefaultAgreementDraft(db); err != nil {
				t.Fatal(err)
			}
			if len(all()) != 0 {
				t.Fatal("startup restored deleted draft")
			}
		})
	}
}
