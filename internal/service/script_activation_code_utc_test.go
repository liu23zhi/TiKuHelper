package service

import (
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
)

func TestAdminScriptActivationCodeNormalizesNonUTCExpiry(t *testing.T) {
	db := newActivationCodeTestDB(t)
	shanghai := time.FixedZone("CST", 8*3600)
	// 1 hour from now in +08:00 — if stored with +08:00 wall-clock string
	// instead of UTC, SQLite lexicographical comparison against UTC now can
	// misclassify codes within the 8-hour timezone offset window.
	futureLocal := time.Now().In(shanghai).Add(1 * time.Hour).Truncate(time.Second)
	pastLocal := time.Now().In(shanghai).Add(-1 * time.Hour).Truncate(time.Second)

	futureCodes, err := GenerateAdminScriptActivationCodes(db, 1, 1, "utc-future", &futureLocal)
	if err != nil || len(futureCodes) != 1 {
		t.Fatalf("generate future code: %v", err)
	}
	pastCodes, err := GenerateAdminScriptActivationCodes(db, 1, 1, "utc-past", &pastLocal)
	if err != nil || len(pastCodes) != 1 {
		t.Fatalf("generate past code: %v", err)
	}
	if futureCodes[0].ExpiresAt == nil || futureCodes[0].ExpiresAt.Location() != time.UTC {
		t.Fatalf("future expiresAt not normalized to UTC: %v", futureCodes[0].ExpiresAt)
	}
	unused, err := ListAdminScriptActivationCodes(db, AdminScriptActivationCodeListQuery{Status: entity.ScriptActivationCodeStatusUnused})
	if err != nil || unused.Total != 1 || unused.Items[0].ID != futureCodes[0].ID {
		t.Fatalf("unused list = %+v err=%v", unused, err)
	}
	expired, err := ListAdminScriptActivationCodes(db, AdminScriptActivationCodeListQuery{Status: entity.ScriptActivationCodeStatusExpired})
	if err != nil || expired.Total != 1 || expired.Items[0].ID != pastCodes[0].ID {
		t.Fatalf("expired list = %+v err=%v", expired, err)
	}
	if _, err := ConsumeAdminScriptActivationCode(db, pastCodes[0].Code, 2, nil, nil); err != ErrAdminScriptActivationCodeExpired {
		t.Fatalf("consuming expired non-UTC code = %v, want ErrAdminScriptActivationCodeExpired", err)
	}
	if _, err := ConsumeAdminScriptActivationCode(db, futureCodes[0].Code, 2, nil, nil); err != nil {
		t.Fatalf("consuming valid non-UTC code failed: %v", err)
	}
	// UpdateAdminScriptActivationCode also normalizes non-UTC expiry
	third, err := GenerateAdminScriptActivationCodes(db, 1, 1, "utc-update", nil)
	if err != nil {
		t.Fatal(err)
	}
	updated, err := UpdateAdminScriptActivationCode(db, third[0].ID, AdminScriptActivationCodeUpdate{ExpiresAt: &pastLocal})
	if err != nil {
		t.Fatal(err)
	}
	if updated.ExpiresAt == nil || updated.ExpiresAt.Location() != time.UTC {
		t.Fatalf("updated expiresAt not normalized to UTC: %v", updated.ExpiresAt)
	}
}
