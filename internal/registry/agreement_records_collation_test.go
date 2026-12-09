package registry

import (
	"reflect"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
)

func TestMariaDBAgreementRecordsAcrossOlderAndNewerTableCollations(t *testing.T) {
	db := mysqlTestFreshDB(t)
	if err := EnsureAgreementSchema(db); err != nil {
		t.Fatal(err)
	}
	// Simulate a Web-consent table added after the database default collation
	// changed. The other device tables keep a consistent older comparison.
	for _, query := range []string{
		"ALTER TABLE agreement_devices CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_general_ci",
		"ALTER TABLE agreement_consents CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_general_ci",
		"ALTER TABLE agreement_decisions CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_general_ci",
		"ALTER TABLE agreement_web_consents CONVERT TO CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci",
	} {
		if err := db.Exec(query).Error; err != nil {
			t.Fatal(err)
		}
	}
	s := service.AgreementStore{DB: db}
	draft, err := s.SaveDraft(0, 0, entity.AgreementContent{Version: "collation-fixture", Summary: "fixture", Body: "fixture body"})
	if err != nil {
		t.Fatal(err)
	}
	release, err := s.Publish(draft.ID, draft.Revision)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"fixture-device-b", "fixture-device-a"} {
		if err := db.Create(&entity.AgreementDevice{ID: id, SecretHash: id, ClientKind: "extension"}).Error; err != nil {
			t.Fatal(err)
		}
	}
	when := time.Date(2026, 12, 1, 1, 2, 3, 0, time.UTC)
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
		case row.ClientKind == "extension" && row.DecisionState == "pending":
			devices = append(devices, row.DeviceID)
		default:
			t.Fatalf("unexpected row: %+v", row)
		}
	}
	if rows[0].ClientKind != "web_account" || rows[1].ClientKind != "web_account" ||
		!reflect.DeepEqual(users, []int32{41, 42}) || !reflect.DeepEqual(devices, []string{"fixture-device-a", "fixture-device-b"}) {
		t.Fatalf("combined order changed: %+v", rows)
	}
	secondPage, err := s.Records(service.AgreementFilter{Limit: 2, Offset: 2})
	if err != nil || !reflect.DeepEqual(secondPage, rows[2:]) {
		t.Fatalf("deterministic second page: rows=%v error=%v", secondPage, err)
	}
}
