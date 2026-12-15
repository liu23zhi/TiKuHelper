package api

import (
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/internal/testfixture"
	"gorm.io/gorm"
)

// Only pre-split transport fixtures call this before the first signature.
// Their private SQLite database must not contain any of the four new
// releases: the cold reader exercises the real upgrade from that state.
func publishHistoricalNotice(t *testing.T, db *gorm.DB, old entity.AgreementContent) entity.AgreementRelease {
	t.Helper()
	if db.Dialector.Name() != "sqlite" {
		t.Fatal("historical fixture requires a disposable SQLite database")
	}
	for _, m := range []any{&entity.AgreementDevice{}, &entity.AgreementConsent{}, &entity.AgreementWebConsent{}, &entity.AgreementDecision{}, &entity.UserScript{}} {
		var n int64
		if err := db.Model(m).Count(&n).Error; err != nil || n != 0 {
			t.Fatalf("expected an unused historical fixture for %T", m)
		}
	}
	var current []entity.AgreementHead
	if err := db.Order("id").Find(&current).Error; err != nil || len(current) != 5 || current[0].Scope != service.AgreementLegacy {
		t.Fatal("expected five startup heads in a fresh fixture")
	}
	var releases []entity.AgreementRelease
	for _, h := range current[1:] {
		r := requireBuiltInAgreementRelease(t, db, h.Scope)
		if h.ID != service.AgreementHeadID(h.Scope) || h.ReleaseID != r.ID {
			t.Fatal("unexpected initial agreement head")
		}
		releases = append(releases, r)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Delete(&current).Error; err != nil {
			return err
		}
		if err := tx.Delete(&releases).Error; err != nil {
			return err
		}
		return registry.EnsureAgreementSchema(tx)
	}); err != nil {
		t.Fatal(err)
	}
	store := service.AgreementStore{DB: db}
	draft, err := store.SaveDraft(0, 0, old)
	if err != nil {
		t.Fatal(err)
	}
	release, err := store.Publish(draft.ID, draft.Revision)
	if err != nil || release.Scope != "" || release.Body != old.Body {
		t.Fatal("unable to publish the old shared fixture", err)
	}
	return release
}

func createLegacyExamScriptFixture(t *testing.T, db *gorm.DB, owner entity.User, input service.CreateUserScriptInput) (service.ScriptListItem, entity.AgreementRelease) {
	t.Helper()
	old := testfixture.OptionalWindowsNotice()
	release := publishHistoricalNotice(t, db, old)
	input.Agreement = &service.ScriptAgreementAcceptance{Accepted: true, Version: old.Version, ContentHash: service.AgreementContentHash(old.Body)}
	script, err := service.CreateUserScriptWithDB(db, owner, input)
	if err != nil {
		t.Fatal(err)
	}
	return script, release
}
