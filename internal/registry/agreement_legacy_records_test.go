package registry

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

func TestSQLiteLegacyAgreementReceiptHistory(t *testing.T) {
	checkLegacyAgreementReceiptHistory(t, newAgreementBootstrapTestDB(t))
}

func TestMariaDBLegacyAgreementReceiptHistory(t *testing.T) {
	db := mysqlTestFreshDB(t)
	mustAutoMigrate(t, db, &entity.SystemSetting{})
	if err := EnsureAgreementSchema(db); err != nil {
		t.Fatal(err)
	}
	for table, collation := range map[string]string{
		"agreement_devices":      "utf8mb4_general_ci",
		"agreement_consents":     "utf8mb4_unicode_ci",
		"agreement_decisions":    "utf8mb4_bin",
		"agreement_web_consents": "utf8mb4_unicode_ci",
	} {
		if err := db.Exec("ALTER TABLE " + table + " CONVERT TO CHARACTER SET utf8mb4 COLLATE " + collation).Error; err != nil {
			t.Fatal(err)
		}
	}
	checkLegacyAgreementReceiptHistory(t, db)
}

func checkLegacyAgreementReceiptHistory(t *testing.T, db *gorm.DB) {
	t.Helper()
	start := time.Date(2026, 12, 12, 1, 0, 0, 0, time.UTC)
	middle := start.Add(2 * time.Minute)
	release := entity.AgreementRelease{Version: service.ImageAgreementVersion, DraftID: 31, Revision: 1, Summary: "prior release", Body: "old", PublishedAt: start.Add(-24 * time.Hour)}
	create := func(row any) {
		t.Helper()
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	create(&release)
	if err := db.Model(&entity.AgreementHead{}).Where("id=1").Update("release_id", release.ID).Error; err != nil {
		t.Fatal(err)
	}
	owner := int32(41)
	for _, id := range []string{"historical", "withdrawn", "never-signed"} {
		d := entity.AgreementDevice{ID: id, SecretHash: "test-" + id, ClientKind: "unknown"}
		if id == "withdrawn" {
			d.UserID = &owner
		}
		create(&d)
	}
	create(&entity.AgreementConsent{ReleaseID: release.ID, Version: release.Version, DeviceID: "historical",
		AcceptedAt: middle, IP: "192.0.2.1", ClientKind: "unknown"})
	create(&entity.AgreementConsent{ReleaseID: release.ID, Version: release.Version, DeviceID: "withdrawn",
		AcceptedAt: start, IP: "192.0.2.2", ClientKind: "extension", UserID: &owner})
	withdrawn := start.Add(4 * time.Minute)
	create(&entity.AgreementDecision{ReleaseID: release.ID, DeviceID: "withdrawn", Epoch: 1, RequestID: "old-withdraw",
		UserID: &owner, Action: "withdraw", ClientKind: "extension", DecidedAt: withdrawn})
	create(&entity.AgreementWebConsent{ReleaseID: release.ID, Subject: "a:41", UserID: &owner, AcceptedAt: middle,
		ContentHash: service.AgreementContentHash(release.Body)})
	if err := EnsureDefaultAgreementRelease(db); err != nil {
		t.Fatal(err)
	}
	newStore := service.AgreementStore{DB: db, Scope: service.AgreementNativeBrowser}
	if _, _, err := newStore.Enroll(); err != nil {
		t.Fatal(err)
	}
	newRelease, err := newStore.Current()
	if err != nil || newRelease.Version != release.Version || newRelease.ID == release.ID {
		t.Fatalf("same-version split: %+v %v", newRelease, err)
	}
	old := service.AgreementStore{DB: db, Scope: "legacy"}
	for _, f := range []service.AgreementFilter{{Limit: 25}, {Limit: 1, Version: release.Version}, {Limit: 1, UserID: &owner}} {
		if _, err := old.Records(f); !errors.Is(err, service.ErrAgreementInput) {
			t.Fatalf("retired records still readable: %v", err)
		}
	}

	// The old script foreign key must survive upgrade, but can never be
	// interpreted as a signature on the current exam notice.
	const table = entity.TableNameUserScript
	if err := db.Exec("CREATE TABLE " + table + " (id INT PRIMARY KEY, user_id INT, created_at DATETIME, deleted_at DATETIME, agreement_release_id BIGINT, FOREIGN KEY (agreement_release_id) REFERENCES agreement_releases(id))").Error; err != nil {
		t.Fatal(err)
	}
	addScript := func(id int, stamp time.Time, rel, retired any) {
		t.Helper()
		if err := db.Exec("INSERT INTO "+table+" (id,user_id,created_at,agreement_release_id,deleted_at) VALUES (?,?,?,?,?)", id, owner, stamp, rel, retired).Error; err != nil {
			t.Fatal(err)
		}
	}
	addScript(99, middle, release.ID, nil)
	if err := EnsureDefaultAgreementRelease(db); err != nil {
		t.Fatal(err)
	}
	var saved int64
	if err := db.Table(table).Select("agreement_release_id").Where("id = ?", 99).Scan(&saved).Error; err != nil || saved != release.ID {
		t.Fatalf("lost historical script reference %d: %v", saved, err)
	}
	for model, count := range map[any]int64{&entity.AgreementConsent{}: 2, &entity.AgreementDecision{}: 1, &entity.AgreementWebConsent{}: 1} {
		var got int64
		if err := db.Model(model).Where("release_id = ?", release.ID).Count(&got).Error; err != nil || got != count {
			t.Fatalf("historical %T lost or duplicated: %d %v", model, got, err)
		}
	}
	for _, scope := range clientAgreementScopes {
		s := service.AgreementStore{DB: db, Scope: scope}
		reviewed := true
		if rows, err := s.Records(service.AgreementFilter{Version: service.AgreementTemplate(scope).Version, Accepted: &reviewed, Limit: 10}); err != nil || len(rows) != 0 {
			t.Fatalf("common receipt leaked to %s: %+v %v", scope, rows, err)
		}
	}
	exam := service.AgreementStore{DB: db, Scope: service.ClientKindExamClient}
	examRelease, err := exam.Current()
	if err != nil {
		t.Fatal(err)
	}
	check := func(f service.AgreementFilter, expected ...int32) {
		t.Helper()
		if f.Limit == 0 {
			f.Limit = 25
		}
		rows, err := exam.Records(f)
		if err != nil {
			t.Fatal(err)
		}
		var got []int32
		for _, row := range rows {
			if row.ScriptID == nil || row.ClientKind != service.ClientKindExamClient || row.UserID == nil || *row.UserID != owner ||
				row.DeviceID != "" || row.IP != nil || !row.Accepted || row.AcceptedAt == nil || row.Version != examRelease.Version {
				t.Fatalf("incorrect script receipt %+v", row)
			}
			got = append(got, *row.ScriptID)
		}
		if !reflect.DeepEqual(got, expected) {
			t.Fatalf("filter %+v got %v want %v", f, got, expected)
		}
	}
	addScript(102, middle, examRelease.ID, nil)
	addScript(101, middle, examRelease.ID, withdrawn)
	addScript(100, start.Add(-time.Minute).In(time.FixedZone("CST", 8*3600)), examRelease.ID, nil)
	addScript(103, start.Add(3*time.Minute), examRelease.ID, nil)
	addScript(104, start.Add(6*time.Minute), nil, nil)
	addScript(105, start.Add(8*time.Minute), newRelease.ID, nil)
	want := []int32{103, 102, 101, 100}
	check(service.AgreementFilter{}, want...)
	for i := range want {
		check(service.AgreementFilter{Version: release.Version, Offset: i, Limit: 1}, want[i])
	}
	yes, no := true, false
	check(service.AgreementFilter{Accepted: &yes}, want...)
	check(service.AgreementFilter{Accepted: &no})
	check(service.AgreementFilter{Unbound: true})
	check(service.AgreementFilter{UserID: &owner}, want...)
	check(service.AgreementFilter{IP: "192.0.2.2"})
	check(service.AgreementFilter{DeviceID: "historical"})
	check(service.AgreementFilter{AcceptedFrom: &start, AcceptedTo: &middle})
	check(service.AgreementFilter{ClientKind: service.ClientKindExamClient}, want...)
	check(service.AgreementFilter{ClientKind: "web_account"})
	check(service.AgreementFilter{ClientKind: service.AgreementNativeBrowser})
	if db.Dialector.Name() == "sqlite" {
		one := middle.Add(151 * time.Microsecond)
		two := middle.Add(152 * time.Microsecond)
		addScript(110, one.In(time.FixedZone("CST", 8*3600)), examRelease.ID, nil)
		addScript(111, two, examRelease.ID, nil)
		check(service.AgreementFilter{AcceptedFrom: &one, AcceptedTo: &two}, 110)
		check(service.AgreementFilter{Offset: 1, Limit: 2}, 111, 110)
	}
}
