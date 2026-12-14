package registry

import (
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

func TestScriptAgreementUpgradeSQLite(t *testing.T) {
	db, err := gorm.Open(sqliteQuietDialector{Dialector: sqlite.Open(t.TempDir() + "/legacy.db")}, &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	checkScriptAgreementUpgrade(t, db)
}

func TestScriptAgreementUpgradeMariaDB(t *testing.T) {
	checkScriptAgreementUpgrade(t, mysqlTestFreshDB(t))
}

func checkScriptAgreementUpgrade(t *testing.T, db *gorm.DB) {
	t.Helper()
	// Reconstruct the previous table, including its unique address indexes.
	if err := db.AutoMigrate(&entity.UserScript{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("ALTER TABLE user_scripts DROP COLUMN agreement_release_id").Error; err != nil {
		t.Fatal(err)
	}
	old := entity.UserScript{UserID: 42, VersionID: 15, Name: "legacy", ShortCode: "synthetic-old", BaseDomain: "fixture.invalid", Instruction: "fixture", Parameters: "{}"}
	if err := db.Omit("AgreementReleaseID").Create(&old).Error; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := db.AutoMigrate(&entity.UserScript{}); err != nil {
			t.Fatal(err)
		}
		var row entity.UserScript
		if err := db.First(&row, old.ID).Error; err != nil || row.AgreementReleaseID != nil || row.UserID != old.UserID || row.ShortCode != old.ShortCode || row.VersionID != old.VersionID {
			t.Fatalf("existing script changed or signed during migration: %v", err)
		}
	}
}
