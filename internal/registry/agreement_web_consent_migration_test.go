package registry

import (
	"database/sql"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

// Legacy schema as installed before the account IP field was introduced.
type agreementWebConsentWithoutIP struct {
	ReleaseID   int64      `gorm:"primaryKey;autoIncrement:false"`
	Subject     string     `gorm:"type:varchar(66);primaryKey"`
	UserID      *int32     `gorm:"index"`
	ContentHash string     `gorm:"type:varchar(64);not null"`
	AcceptedAt  time.Time  `gorm:"not null"`
	ExpiresAt   *time.Time `gorm:"index"`
}

func (agreementWebConsentWithoutIP) TableName() string { return "agreement_web_consents" }

func assertAgreementWebConsentIPMigration(t *testing.T, db *gorm.DB) {
	t.Helper()
	if err := db.AutoMigrate(&agreementWebConsentWithoutIP{}); err != nil {
		t.Fatal(err)
	}
	userID := int32(17)
	accepted := time.Date(2026, 12, 1, 1, 2, 3, 0, time.UTC)
	legacy := agreementWebConsentWithoutIP{
		ReleaseID: 1, Subject: "a:17", UserID: &userID, ContentHash: "fixture", AcceptedAt: accepted,
	}
	if err := db.Create(&legacy).Error; err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := EnsureAgreementSchema(db); err != nil {
			t.Fatal(err)
		}
	}
	var ip sql.NullString
	var storedAt time.Time
	if err := db.Raw("SELECT accepted_ip, accepted_at FROM agreement_web_consents WHERE release_id = ? AND subject = ?", legacy.ReleaseID, legacy.Subject).
		Row().Scan(&ip, &storedAt); err != nil {
		t.Fatal(err)
	}
	if ip.Valid || !storedAt.Equal(accepted) {
		t.Fatalf("legacy timestamp changed or a historical IP was backfilled: %v, %v", storedAt, ip)
	}
	newIP := "2001:db8::31"
	newReceipt := entity.AgreementWebConsent{
		ReleaseID: 2, Subject: legacy.Subject, UserID: &userID, ContentHash: "fixture", AcceptedAt: accepted, AcceptedIP: &newIP,
	}
	if err := db.Create(&newReceipt).Error; err != nil {
		t.Fatal(err)
	}
	var actual entity.AgreementWebConsent
	if err := db.Where("release_id = ? AND subject = ?", newReceipt.ReleaseID, newReceipt.Subject).Take(&actual).Error; err != nil {
		t.Fatal(err)
	}
	if actual.AcceptedIP == nil || *actual.AcceptedIP != newIP {
		t.Fatalf("IPv6 was not preserved: %+v", actual)
	}
}

func TestSQLiteAgreementWebConsentIPMigration(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = pool.Close() })
	assertAgreementWebConsentIPMigration(t, db)
}

func TestMariaDBAgreementWebConsentIPMigration(t *testing.T) {
	assertAgreementWebConsentIPMigration(t, mysqlTestFreshDB(t))
}
