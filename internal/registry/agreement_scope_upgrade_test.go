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

// Model the previous release table, including its global version index.
// An upgrade must support four independent releases without losing the old one.
type priorCommonRelease struct {
	ID          int64     `gorm:"primaryKey"`
	DraftID     int64     `gorm:"uniqueIndex;not null"`
	Revision    int64     `gorm:"not null"`
	Version     string    `gorm:"type:varchar(48);not null;uniqueIndex"`
	Summary     string    `gorm:"type:text;not null"`
	Body        string    `gorm:"type:mediumtext;not null"`
	PublishedAt time.Time `gorm:"not null"`
}

func (*priorCommonRelease) TableName() string { return "agreement_releases" }

type priorCommonHead struct {
	ID        int   `gorm:"primaryKey;autoIncrement:false"`
	ReleaseID int64 `gorm:"not null;default:0"`
}

func (*priorCommonHead) TableName() string { return "agreement_heads" }

func testScopeUpgrade(t *testing.T, db *gorm.DB) {
	t.Helper()
	if err := db.AutoMigrate(&entity.SystemSetting{}, &priorCommonHead{}, &priorCommonRelease{}); err != nil {
		t.Fatal(err)
	}
	r := priorCommonRelease{DraftID: 481, Revision: 1, Version: "v1.0", Body: "immutable old common body", Summary: "old", PublishedAt: time.Now().UTC()}
	if err := db.Create(&r).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&priorCommonHead{ID: 1, ReleaseID: r.ID}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&entity.SystemSetting{Key: defaultAgreementReleaseMarker, Value: "1"}).Error; err != nil {
		t.Fatal(err)
	}
	if !db.Migrator().HasIndex(&priorCommonRelease{}, "idx_agreement_releases_version") {
		t.Fatal("missing baseline version index")
	}
	for range 2 {
		if err := EnsureAgreementSchema(db); err != nil {
			t.Fatal(err)
		}
		if err := EnsureDefaultAgreementRelease(db); err != nil {
			t.Fatal(err)
		}
	}
	var n int64
	if err := db.Model(&entity.AgreementRelease{}).Count(&n).Error; err != nil || n != 5 {
		t.Fatalf("stored releases %d %v", n, err)
	}
	var got entity.AgreementRelease
	if err := db.First(&got, r.ID).Error; err != nil || got.ID != r.ID || got.DraftID != 481 || got.Body != r.Body || got.Scope != "" {
		t.Fatalf("lost original publication %v", err)
	}
	old := service.AgreementStore{DB: db, Scope: "legacy"}
	if _, err := old.Current(); !errors.Is(err, service.ErrAgreementInput) {
		t.Fatalf("retired scope remains addressable: %v", err)
	}
	if _, err := old.SaveDraft(0, 0, service.ApprovedDiagnosticAgreementTemplate()); !errors.Is(err, service.ErrAgreementInput) {
		t.Fatal("legacy is no longer writable")
	}
	for _, scope := range clientAgreementScopes {
		s := service.AgreementStore{DB: db, Scope: scope}
		current, err := s.Current()
		if err != nil || current.Scope != scope || current.Version != service.AgreementTemplate(scope).Version || current.DraftID <= r.DraftID || current.Body != service.AgreementTemplate(scope).Body {
			t.Fatalf("scope %s release %+v %v", scope, current.ID, err)
		}
		other := service.AgreementStore{DB: db, Scope: service.AgreementWebUI}
		if scope == service.AgreementWebUI {
			other.Scope = service.AgreementNativeBrowser
		}
		draft, err := s.CopyReleaseToDraft(current.ID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = other.Publish(draft.ID, draft.Revision); !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Fatal("cross-scope publish", err)
		}
		if _, err = s.Publish(draft.ID, draft.Revision); !errors.Is(err, service.ErrAgreementVersionPublished) {
			t.Fatal("duplicate version", err)
		}
		if err = other.DeleteDraft(draft.ID); !errors.Is(err, gorm.ErrRecordNotFound) {
			t.Fatal("cross-scope delete", err)
		}
		if err = s.DeleteDraft(draft.ID); err != nil {
			t.Fatal(err)
		}
	}
}
func TestSQLiteAgreementScopeUpgrade(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sql, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sql.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sql.Close() })
	testScopeUpgrade(t, db)
}
func TestMariaDBAgreementScopeUpgrade(t *testing.T) {
	testScopeUpgrade(t, mysqlTestFreshDB(t))
}

func TestMissingOrCrossedPublicationDoesNotRestoreOldAccess(t *testing.T) {
	db := newAgreementBootstrapTestDB(t)
	before := service.AgreementStore{DB: db}
	old, err := before.SaveDraft(0, 0, entity.AgreementContent{Version: "legacy", Summary: "old", Body: "pre-split"})
	if err != nil {
		t.Fatal(err)
	}
	common, err := before.Publish(old.ID, old.Revision)
	if err != nil {
		t.Fatal(err)
	}
	account := service.WebAgreementPrincipal{UserID: 73}
	if _, err := before.AcceptWebAgreement(account, common.Version, service.AgreementContentHash(common.Body), time.Now().UTC(), "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	if err := EnsureDefaultAgreementRelease(db); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&entity.AgreementHead{}).Where("id = ?", service.AgreementHeadID(service.AgreementWebUI)).Update("release_id", common.ID).Error; err != nil {
		t.Fatal(err)
	}
	if allowed, err := service.WebAgreementCurrent(db, account.UserID); allowed || err == nil {
		t.Fatalf("wrong publication accepted: %t %v", allowed, err)
	}
	if err := db.Where("id IN ?", []int{1, service.AgreementHeadID(service.AgreementNativeBrowser)}).Delete(&entity.AgreementHead{}).Error; err != nil {
		t.Fatal(err)
	}
	verify := func(label string) {
		t.Helper()
		if allowed, e := service.ClientAgreementCurrent(db, service.AgreementNativeBrowser, account.UserID, "owned"); allowed || e == nil {
			t.Fatalf("%s: %t %v", label, allowed, e)
		}
	}
	verify("missing heads")
	if err := db.Create(&entity.AgreementHead{ID: 1}).Error; err != nil {
		t.Fatal(err)
	}
	verify("incomplete split")
	if err := db.Where("id <> 1").Delete(&entity.AgreementHead{}).Error; err != nil {
		t.Fatal(err)
	}
	verify("lost client pointers with existing releases")
	if err := EnsureDefaultAgreementRelease(db); err == nil {
		t.Fatal("a damaged database must not be reseeded")
	}
	raw, _ := db.DB()
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	verify("closed database")
}
