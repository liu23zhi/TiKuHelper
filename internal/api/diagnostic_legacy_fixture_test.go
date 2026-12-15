package api

import (
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/internal/testfixture"
	"gorm.io/gorm"
)

// Model a pre-upgrade site in an isolated fresh database before any user
// or script signs. The old and current releases share an immutable version.
func createLegacyExamScriptFixture(t *testing.T, db *gorm.DB, owner entity.User, input service.CreateUserScriptInput) (service.ScriptListItem, entity.AgreementRelease) {
	t.Helper()
	release := requireBuiltInAgreementRelease(t, db)
	old := testfixture.OptionalWindowsNotice()
	if old.Version != release.Version || old.Summary != release.Summary || old.Body == release.Body {
		t.Fatal("expected the earlier Windows notice")
	}
	if err := db.Model(&release).UpdateColumn("body", old.Body).Error; err != nil {
		t.Fatal(err)
	}
	input.Agreement = &service.ScriptAgreementAcceptance{Accepted: true, Version: old.Version, ContentHash: service.AgreementContentHash(old.Body)}
	script, err := service.CreateUserScriptWithDB(db, owner, input)
	if err != nil {
		t.Fatal(err)
	}
	return script, release
}
