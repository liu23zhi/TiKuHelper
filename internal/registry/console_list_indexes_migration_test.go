package registry

import (
	"testing"
)

func TestConsoleListIndexesUpgradeExistingLargeTableMarker(t *testing.T) {
	db := newBillingIndexesMigrationTestDB(t)
	for _, statement := range []string{
		`CREATE TABLE access_tokens (id INTEGER PRIMARY KEY, user_id INTEGER, script_id INTEGER, total_quota_limit TEXT)`,
		`CREATE TABLE user_scripts (id INTEGER PRIMARY KEY, user_id INTEGER, deleted_at DATETIME, agreement_release_id INTEGER)`,
		`CREATE TABLE script_run_sessions (id INTEGER PRIMARY KEY, script_id INTEGER)`,
		`INSERT INTO access_tokens VALUES (1,2,NULL,'unchanged historical quota')`,
	} {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := setSystemSettingFlag(db, largeTableQueryIndexesMigrationKey); err != nil {
		t.Fatal(err)
	}
	for run := 0; run < 2; run++ {
		if err := ensureConsoleListIndexes(db); err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
	}
	for _, expected := range []struct{ table, index, columns string }{
		{"access_tokens", "idx_access_tokens_script_id_id", "script_id,id"},
		{"access_tokens", "idx_access_tokens_user_script_id_id", "user_id,script_id,id"},
		{"user_scripts", "idx_user_scripts_deleted_id", "deleted_at,id"},
		{"user_scripts", "idx_user_scripts_user_deleted_id", "user_id,deleted_at,id"},
		{"user_scripts", "idx_user_scripts_agreement_release_id", "agreement_release_id,id"},
		{"script_run_sessions", "idx_script_run_sessions_script_id_id", "script_id,id"},
	} {
		var columns string
		if !db.Migrator().HasIndex(expected.table, expected.index) {
			t.Fatalf("index absent from %s: %s", expected.table, expected.index)
		}
		if err := db.Raw("SELECT GROUP_CONCAT(name, ',') FROM (SELECT name FROM pragma_index_info(?) ORDER BY seqno)", expected.index).Scan(&columns).Error; err != nil || columns != expected.columns {
			t.Fatalf("index %s has columns %s, want %s (%v)", expected.index, columns, expected.columns, err)
		}
	}
	var quota string
	if err := db.Raw("SELECT total_quota_limit FROM access_tokens WHERE id=1 AND script_id IS NULL").Scan(&quota).Error; err != nil || quota != "unchanged historical quota" {
		t.Fatalf("legacy row changed: %q %v", quota, err)
	}
	if !systemSettingFlagIsSet(db, consoleListIndexesMigrationKey) {
		t.Fatal("console list index marker missing")
	}
	const requiredIndex = "idx_access_tokens_script_id_id"
	if err := db.Migrator().DropIndex("access_tokens", requiredIndex); err != nil {
		t.Fatal(err)
	}
	if err := ensureConsoleListIndexes(db); err != nil || !db.Migrator().HasIndex("access_tokens", requiredIndex) {
		t.Fatalf("a restored marker must not hide a missing index: %v", err)
	}
}
