package registry

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

// This is the deployed ScriptVersion schema: GORM creates a separately named
// unique index for version rather than an inline UNIQUE constraint.
type indexedScriptVersion struct {
	ID                  int32     `gorm:"primaryKey;autoIncrement"`
	Version             string    `gorm:"type:varchar(64);not null;uniqueIndex"`
	Filename            string    `gorm:"type:varchar(255);not null"`
	SHA256              string    `gorm:"type:char(64);not null;index"`
	SizeBytes           int64     `gorm:"not null"`
	Data                []byte    `gorm:"type:longblob;not null"`
	IsCurrent           bool      `gorm:"not null;default:false;index"`
	NativeLeaseProtocol bool      `gorm:"not null;default:false;index"`
	CreatedBy           int32     `gorm:"not null;index"`
	CreatedAt           time.Time `gorm:"autoCreateTime"`
}

func (indexedScriptVersion) TableName() string { return entity.TableNameScriptVersion }

func TestScriptVersionLabelMigrationSQLite(t *testing.T) {
	db, err := gorm.Open(sqliteQuietDialector{Dialector: sqlite.Open(t.TempDir() + "/scripts.db")}, &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	checkScriptVersionLabelUpgrade(t, db)
}

func TestScriptVersionLabelMigrationMariaDB(t *testing.T) {
	checkScriptVersionLabelUpgrade(t, mysqlTestFreshDB(t))
}

func checkScriptVersionLabelUpgrade(t *testing.T, db *gorm.DB) {
	t.Helper()
	const oldLabelIndex = "idx_script_versions_version"
	if err := db.AutoMigrate(&indexedScriptVersion{}); err != nil {
		t.Fatal(err)
	}
	migrator := db.Migrator()
	if !migrator.HasIndex(&indexedScriptVersion{}, oldLabelIndex) {
		t.Fatal("old model must create the deployed unique index")
	}
	old := indexedScriptVersion{Version: "1.0.0", Filename: "existing.exe", SHA256: strings.Repeat("1", 64), SizeBytes: 3, Data: []byte("MZ1"), IsCurrent: true, NativeLeaseProtocol: true, CreatedBy: 17}
	if err := db.Create(&old).Error; err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := migrateScriptVersionSchema(db); err != nil {
			t.Fatal(err)
		}
	}
	if migrator.HasIndex(&entity.ScriptVersion{}, oldLabelIndex) {
		t.Fatal("legacy unique version index still present")
	}
	if !migrator.HasColumn(&entity.ScriptVersion{}, "upload_history_hidden_at") {
		t.Fatal("nullable upload-history marker was not added")
	}
	if !migrator.HasIndex(&entity.ScriptVersion{}, "idx_script_versions_sha256") {
		t.Fatal("unrelated artifact hash index was lost")
	}
	var current entity.ScriptVersion
	if err := db.First(&current, old.ID).Error; err != nil {
		t.Fatal(err)
	}
	if current.Version != old.Version || current.Filename != old.Filename || current.SHA256 != old.SHA256 ||
		current.SizeBytes != old.SizeBytes || !bytes.Equal(current.Data, old.Data) || !current.IsCurrent ||
		!current.NativeLeaseProtocol || current.CreatedBy != old.CreatedBy || current.UploadHistoryHiddenAt != nil {
		t.Fatalf("upgrade changed existing release: %+v", current)
	}
	labels := []string{old.Version, "", strings.Repeat("测试/版本", 150)}
	for _, label := range labels {
		release := entity.ScriptVersion{Version: label, Filename: "new.exe", SHA256: strings.Repeat("2", 64), SizeBytes: 3, Data: []byte("MZ2"), CreatedBy: 17}
		if err := db.Create(&release).Error; err != nil {
			t.Fatalf("store new label (%d bytes): %v", len(label), err)
		}
		var restored entity.ScriptVersion
		if err := db.First(&restored, release.ID).Error; err != nil || restored.Version != label {
			t.Fatalf("label (%d bytes) did not round-trip: %v", len(label), err)
		}
	}
}
