package registry

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

func TestMariaDBAgreementRecordsAcrossOlderAndNewerTableCollations(t *testing.T) {
	const general, unicode, binary = "utf8mb4_general_ci", "utf8mb4_unicode_ci", "utf8mb4_bin"
	for _, tc := range []struct {
		name, devices, consents, decisions, web string
	}{
		{"uniform", general, general, general, general},
		{"new-web", general, general, general, unicode},
		{"new-decisions", general, general, unicode, unicode},
		{"different-consents", general, unicode, general, unicode},
		{"different-devices", unicode, general, general, unicode},
		{"mixed-binary", binary, unicode, general, unicode},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := mysqlTestFreshDB(t)
			if err := EnsureAgreementSchema(db); err != nil {
				t.Fatal(err)
			}
			for table, collation := range map[string]string{
				"agreement_devices": tc.devices, "agreement_consents": tc.consents,
				"agreement_decisions": tc.decisions, "agreement_web_consents": tc.web,
			} {
				if err := db.Exec("ALTER TABLE " + table + " CONVERT TO CHARACTER SET utf8mb4 COLLATE " + collation).Error; err != nil {
					t.Fatal(err)
				}
			}
			checkAgreementRecordPages(t, db)
		})
	}
}

func TestSQLiteAgreementRecordsWithLegacyWebSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy-records.sqlite")
	db, err := gorm.Open(sqlite.Open(sqliteProductionDSN(path)), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	// Upgrade a populated copy of the original Web table (no accepted_ip).
	if err := db.AutoMigrate(&entity.AgreementRelease{}, &agreementWebConsentWithoutIP{}); err != nil {
		t.Fatal(err)
	}
	when := time.Date(2026, 11, 30, 21, 15, 0, 123000000, time.FixedZone("CST", 8*3600))
	release := entity.AgreementRelease{DraftID: 23, Revision: 1, Version: "legacy-web",
		Summary: "fixture", Body: "legacy", PublishedAt: when.Add(-time.Hour)}
	if err := db.Create(&release).Error; err != nil {
		t.Fatal(err)
	}
	owner := int32(17)
	if err := db.Create(&agreementWebConsentWithoutIP{ReleaseID: release.ID, Subject: "a:17",
		UserID: &owner, ContentHash: service.AgreementContentHash(release.Body), AcceptedAt: when}).Error; err != nil {
		t.Fatal(err)
	}
	if err := EnsureAgreementSchema(db); err != nil {
		t.Fatal(err)
	}
	checkAgreementRecordPages(t, db)
	rows, err := (service.AgreementStore{DB: db}).Records(service.AgreementFilter{Version: release.Version, Limit: 26})
	if err != nil || len(rows) != 3 || rows[0].UserID == nil || *rows[0].UserID != owner ||
		rows[0].AcceptedAt == nil || !rows[0].AcceptedAt.Equal(when) || rows[0].IP != nil ||
		rows[1].DecisionState != "pending" || rows[2].DecisionState != "pending" {
		t.Fatalf("legacy Web receipt or version isolation lost: rows=%v err=%v", rows, err)
	}
}

func checkAgreementRecordPages(t *testing.T, db *gorm.DB) {
	t.Helper()
	s := service.AgreementStore{DB: db}
	draft, err := s.SaveDraft(0, 0, entity.AgreementContent{Version: "collation-fixture", Summary: "fixture", Body: "fixture body"})
	if err != nil {
		t.Fatal(err)
	}
	release, err := s.Publish(draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if rows, err := s.Records(service.AgreementFilter{Limit: 26}); err != nil || rows == nil || len(rows) != 0 {
		t.Fatalf("empty records must be an array: %v %v", rows, err)
	}
	for _, id := range []string{"fixture-device-b", "fixture-device-a"} {
		if err := db.Create(&entity.AgreementDevice{ID: id, SecretHash: id, ClientKind: "extension"}).Error; err != nil {
			t.Fatal(err)
		}
	}
	when := time.Date(2026, 12, 1, 9, 2, 3, 128000000, time.FixedZone("CST", 8*3600))
	withdrawn := when.Add(2 * time.Minute)
	if err := db.Create(&entity.AgreementConsent{
		ReleaseID: release.ID, DeviceID: "fixture-device-a", Version: release.Version,
		ClientKind: "extension", IP: "2001:db8::42", AcceptedAt: when,
	}).Error; err != nil {
		t.Fatal(err)
	}
	for i, action := range []string{"accept", "withdraw"} {
		if err := db.Create(&entity.AgreementDecision{
			ReleaseID: release.ID, DeviceID: "fixture-device-a", RequestID: "fixture-" + action, Epoch: int64(i + 1),
			Action: action, ClientKind: "extension", DecidedAt: when.Add(time.Duration(i+1) * time.Minute),
		}).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, user := range []int32{42, 41} {
		subject := map[int32]string{41: "a:41", 42: "a:42"}[user]
		if err := db.Create(&entity.AgreementWebConsent{ReleaseID: release.ID, Subject: subject, UserID: &user,
			ContentHash: service.AgreementContentHash(release.Body), AcceptedAt: when}).Error; err != nil {
			t.Fatal(err)
		}
	}
	rows, err := s.Records(service.AgreementFilter{Limit: 26, Offset: 0})
	if err != nil || len(rows) != 4 {
		t.Fatalf("default records page failed across collations: rows=%v error=%v", rows, err)
	}
	var users []int32
	var devices []string
	for _, row := range rows {
		switch {
		case row.ClientKind == "web_account" && row.Accepted && row.UserID != nil && row.DeviceID == "" && row.AcceptedAt != nil && row.AcceptedAt.Equal(when):
			users = append(users, *row.UserID)
		case row.DeviceID == "fixture-device-a" && row.ClientKind == "extension" && !row.Accepted &&
			row.DecisionState == "withdrawn" && row.WithdrawnAt != nil && row.WithdrawnAt.Equal(withdrawn) &&
			row.AcceptedAt != nil && row.AcceptedAt.Equal(when) && row.UserID == nil && row.IP != nil && *row.IP == "2001:db8::42":
			devices = append(devices, row.DeviceID)
		case row.ClientKind == "extension" && row.DecisionState == "pending" && row.AcceptedAt == nil && row.WithdrawnAt == nil && row.IP == nil:
			devices = append(devices, row.DeviceID)
		default:
			t.Fatalf("unexpected row: %+v", row)
		}
	}
	if rows[0].ClientKind != "web_account" || rows[1].ClientKind != "web_account" ||
		!reflect.DeepEqual(users, []int32{41, 42}) || !reflect.DeepEqual(devices, []string{"fixture-device-a", "fixture-device-b"}) {
		t.Fatalf("combined order changed: %+v", rows)
	}
	for kind, want := range map[string][]service.AgreementRecord{"extension": rows[2:], "web_account": rows[:2]} {
		filtered, err := s.Records(service.AgreementFilter{Limit: 26, ClientKind: kind})
		if err != nil || !reflect.DeepEqual(filtered, want) {
			t.Fatalf("filtered %s: rows=%v error=%v", kind, filtered, err)
		}
	}
	secondPage, err := s.Records(service.AgreementFilter{Limit: 2, Offset: 2})
	if err != nil || !reflect.DeepEqual(secondPage, rows[2:]) {
		t.Fatalf("deterministic second page: rows=%v error=%v", secondPage, err)
	}
}
