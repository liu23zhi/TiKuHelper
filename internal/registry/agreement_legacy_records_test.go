package registry

import (
	"fmt"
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
	release := entity.AgreementRelease{Version: "v1.0", DraftID: 31, Revision: 1, Summary: "prior release", Body: "old", PublishedAt: start.Add(-24 * time.Hour)}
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
	legacy := service.AgreementStore{DB: db, Scope: service.AgreementLegacy}
	check := func(f service.AgreementFilter, want ...string) {
		t.Helper()
		if f.Limit == 0 {
			f.Limit = 50
		}
		rows, err := legacy.Records(f)
		if err != nil {
			t.Fatalf("history filter %+v: %v", f, err)
		}
		var got []string
		for _, row := range rows {
			if row.Version != release.Version || row.AcceptedAt == nil {
				t.Fatalf("pending device or unrelated release entered history: %+v", row)
			}
			label := row.DeviceID
			if row.ScriptID != nil {
				label = fmt.Sprintf("script-%d", *row.ScriptID)
				if row.ClientKind != service.ClientKindExamClient || row.UserID == nil || *row.UserID != owner ||
					row.DeviceID != "" || row.IP != nil {
					t.Fatalf("unexpected script identity: %+v", row)
				}
			} else if row.ClientKind == "web_account" {
				label = "account"
				if row.DeviceID != "" || row.UserID == nil || *row.UserID != owner {
					t.Fatal("web identity changed")
				}
			}
			if row.DeviceID == "withdrawn" {
				if row.Accepted || row.DecisionState != "withdrawn" || row.WithdrawnAt == nil ||
					!row.WithdrawnAt.Equal(withdrawn) || !row.AcceptedAt.Equal(start) {
					t.Fatal("lost withdrawal or original signing time")
				}
			} else if !row.Accepted || row.DecisionState != "accepted" || row.WithdrawnAt != nil {
				t.Fatalf("unexpected receipt state: %+v", row)
			}
			got = append(got, label)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("history filter %+v got %v want %v", f, got, want)
		}
	}
	const table = entity.TableNameUserScript
	base := service.AgreementFilter{}
	check(base, "account", "historical", "withdrawn")
	if err := db.Exec("CREATE TABLE " + table + " (id INT PRIMARY KEY, user_id INT, created_at DATETIME, deleted_at DATETIME)").Error; err != nil {
		t.Fatal(err)
	}
	check(base, "account", "historical", "withdrawn")
	if err := db.Exec("ALTER TABLE " + table + " ADD COLUMN agreement_release_id BIGINT").Error; err != nil {
		t.Fatal(err)
	}
	addScript := func(id int, stamp time.Time, rel, retired any) {
		t.Helper()
		if err := db.Exec("INSERT INTO "+table+" (id,user_id,created_at,agreement_release_id,deleted_at) VALUES (?,?,?,?,?)", id, owner, stamp, rel, retired).Error; err != nil {
			t.Fatal(err)
		}
	}
	addScript(102, middle, release.ID, nil)
	addScript(101, middle, release.ID, withdrawn)
	addScript(100, start.Add(-time.Minute).In(time.FixedZone("CST", 8*3600)), release.ID, nil)
	addScript(103, start.Add(3*time.Minute), release.ID, nil)
	addScript(104, start.Add(6*time.Minute), nil, nil)
	addScript(105, start.Add(8*time.Minute), newRelease.ID, nil)
	want := []string{"script-103", "account", "historical", "script-102", "script-101", "withdrawn", "script-100"}
	check(base, want...)
	for i := range want {
		check(service.AgreementFilter{Version: release.Version, Offset: i, Limit: 1}, want[i])
	}
	yes, no := true, false
	check(service.AgreementFilter{Accepted: &yes}, "script-103", "account", "historical", "script-102", "script-101", "script-100")
	check(service.AgreementFilter{Accepted: &no}, "withdrawn")
	check(service.AgreementFilter{Unbound: true}, "historical")
	check(service.AgreementFilter{UserID: &owner}, "script-103", "account", "script-102", "script-101", "withdrawn", "script-100")
	check(service.AgreementFilter{IP: "192.0.2.2"}, "withdrawn")
	check(service.AgreementFilter{DeviceID: "historical"}, "historical")
	check(service.AgreementFilter{AcceptedFrom: &start, AcceptedTo: &middle}, "withdrawn")
	check(service.AgreementFilter{ClientKind: service.ClientKindExamClient}, "script-103", "script-102", "script-101", "script-100")
	check(service.AgreementFilter{ClientKind: "web_account"}, "account")
	check(service.AgreementFilter{ClientKind: service.AgreementNativeBrowser})
	if db.Dialector.Name() == "sqlite" {
		// Different offsets and non-millisecond fractions must not round into
		// a single instant when applying inclusive/exclusive time filters.
		one := middle.Add(151 * time.Microsecond)
		two := middle.Add(152 * time.Microsecond)
		addScript(110, one.In(time.FixedZone("CST", 8*3600)), release.ID, nil)
		addScript(111, two, release.ID, nil)
		check(service.AgreementFilter{AcceptedFrom: &one, AcceptedTo: &two}, "script-110")
		check(service.AgreementFilter{Offset: 1, Limit: 2}, "script-111", "script-110")
	}
}
