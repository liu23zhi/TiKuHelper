// Package agreements prepares the isolated databases used by HTTP tests.
package agreements

import (
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

// Publish runs the production migrations without creating any receipts.
func Publish(t testing.TB, db *gorm.DB) {
	t.Helper()
	if err := db.AutoMigrate(&entity.SystemSetting{}); err != nil {
		t.Fatal(err)
	}
	if err := registry.EnsureAgreementSchema(db); err != nil {
		t.Fatal(err)
	}
	if err := registry.EnsureDefaultAgreementRelease(db); err != nil {
		t.Fatal(err)
	}
}

// AcceptWebUI represents an explicit action by each listed fixture user.
// These tests use a local DAO database separate from the manager's router.
func AcceptWebUI(t testing.TB, db *gorm.DB, userIDs ...int32) {
	t.Helper()
	store := service.AgreementStore{DB: db, Scope: service.AgreementWebUI}
	notice, err := store.Current()
	if err != nil || notice.Scope != service.AgreementWebUI {
		t.Fatalf("missing WebUI publication: %v", err)
	}
	for _, id := range userIDs {
		var user entity.User
		if id <= 0 || db.Select("id").First(&user, id).Error != nil {
			t.Fatalf("missing fixture user %d", id)
		}
		receipt, err := store.AcceptWebAgreement(service.WebAgreementPrincipal{UserID: id}, notice.Version,
			service.AgreementContentHash(notice.Body), time.Now().UTC(), "127.0.0.1")
		if err != nil || receipt.ReleaseID != notice.ID || receipt.UserID == nil || *receipt.UserID != id {
			t.Fatalf("WebUI receipt for fixture user %d: %v", id, err)
		}
	}
}
