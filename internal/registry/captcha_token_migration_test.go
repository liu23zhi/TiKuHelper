package registry

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

func TestEnsureCaptchaTokenSchemaUpgradesLegacyTableDeduplicatesAndIsIdempotentOnSQLite(t *testing.T) {
	hits := make([]string, 0)
	db, err := gorm.Open(recordingDialector{
		Dialector: sqliteQuietDialector{Dialector: sqlite.Open("file:" + t.Name() + "?mode=memory&cache=shared")},
		hits:      &hits,
	}, &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	// Legacy v1.sql captcha_tokens definition: varchar(64), no provider, non-unique challenge_id index.
	legacyDDLs := []string{
		"CREATE TABLE `captcha_tokens` (`id` integer PRIMARY KEY AUTOINCREMENT,`token` varchar(96) NOT NULL,`scene` varchar(64) NOT NULL,`challenge_id` varchar(64) NOT NULL,`request_ip` varchar(64),`status` varchar(32) NOT NULL,`expires_at` datetime NOT NULL,`consumed_at` datetime,`created_at` datetime,`updated_at` datetime)",
		"CREATE INDEX `idx_captcha_tokens_challenge_id` ON `captcha_tokens`(`challenge_id`)",
		"CREATE INDEX `idx_captcha_tokens_expires_at` ON `captcha_tokens`(`expires_at`)",
		"CREATE INDEX `idx_captcha_tokens_scene` ON `captcha_tokens`(`scene`)",
		"CREATE INDEX `idx_captcha_tokens_status` ON `captcha_tokens`(`status`)",
		"CREATE UNIQUE INDEX `idx_captcha_tokens_token` ON `captcha_tokens`(`token`)",
	}
	for _, stmt := range legacyDDLs {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatalf("seed legacy ddl %q: %v", stmt, err)
		}
	}

	now := time.Now().UTC()
	// Insert historical duplicate challenge_ids (one consumed older row, one active newer row, plus another consumed duplicate).
	for _, row := range []struct {
		token       string
		challengeID string
		status      string
	}{
		{"tok-old-consumed", "remote:dup-1", "consumed"},
		{"tok-active", "remote:dup-1", "active"},
		{"tok-third", "remote:dup-1", "expired"},
		{"tok-unique", "local:unique-1", "consumed"},
	} {
		if err := db.Exec(
			"INSERT INTO captcha_tokens (token, scene, challenge_id, request_ip, status, expires_at, created_at, updated_at) VALUES (?, 'login_password', ?, '127.0.0.1', ?, ?, ?, ?)",
			row.token, row.challengeID, row.status, now.Add(time.Minute), now, now,
		).Error; err != nil {
			t.Fatalf("seed legacy row %s: %v", row.token, err)
		}
	}

	needsWiden, err := captchaTokenChallengeIDNeedsWidening(db, entity.TableNameCaptchaToken)
	if err != nil || !needsWiden {
		t.Fatalf("expected legacy varchar(64) to need widening, got needs=%t err=%v", needsWiden, err)
	}
	exists, unique, err := captchaTokenChallengeIDIndexState(db, entity.TableNameCaptchaToken, "sqlite")
	if err != nil || !exists || unique {
		t.Fatalf("expected legacy non-unique index, got exists=%t unique=%t err=%v", exists, unique, err)
	}

	// Run upgrade + AutoMigrate under sqliteQuietDialector.
	if err := ensureCaptchaTokenSchema(db); err != nil {
		t.Fatalf("ensureCaptchaTokenSchema: %v", err)
	}
	if err := db.AutoMigrate(&entity.CaptchaToken{}); err != nil {
		t.Fatalf("AutoMigrate after ensureCaptchaTokenSchema: %v", err)
	}

	// Verify widened column, provider column, and UNIQUE index.
	needsWidenAfter, err := captchaTokenChallengeIDNeedsWidening(db, entity.TableNameCaptchaToken)
	if err != nil || needsWidenAfter {
		t.Fatalf("expected widened varchar(128) after upgrade, got needs=%t err=%v", needsWidenAfter, err)
	}
	if !db.Migrator().HasColumn(entity.TableNameCaptchaToken, "provider") {
		t.Fatal("expected AutoMigrate to add provider column")
	}
	exists, unique, err = captchaTokenChallengeIDIndexState(db, entity.TableNameCaptchaToken, "sqlite")
	if err != nil || !exists || !unique {
		t.Fatalf("expected unique idx_captcha_tokens_challenge_id after upgrade, got exists=%t unique=%t err=%v", exists, unique, err)
	}
	for _, idx := range []string{"idx_captcha_tokens_token", "idx_captcha_tokens_scene", "idx_captcha_tokens_status", "idx_captcha_tokens_expires_at"} {
		if !db.Migrator().HasIndex(entity.TableNameCaptchaToken, idx) {
			t.Fatalf("expected index %s to be preserved after rebuild", idx)
		}
	}

	// Verify all 4 rows survived, active row retained original challenge_id, and duplicates were rewritten safely.
	var stored []entity.CaptchaToken
	if err := db.Order("id asc").Find(&stored).Error; err != nil {
		t.Fatal(err)
	}
	if len(stored) != 4 {
		t.Fatalf("expected 4 preserved rows, got %d", len(stored))
	}
	var activeRow entity.CaptchaToken
	for _, r := range stored {
		if r.Token == "tok-active" {
			activeRow = r
		}
		if len(r.ChallengeID) > 128 {
			t.Fatalf("rewritten challenge_id exceeds 128 chars: %q", r.ChallengeID)
		}
	}
	if activeRow.ChallengeID != "remote:dup-1" {
		t.Fatalf("expected active row to retain original challenge_id, got %q", activeRow.ChallengeID)
	}

	// Unique constraint must physically reject duplicate challenge_id inserts.
	dupErr := db.Create(&entity.CaptchaToken{
		Token:       "tok-replay",
		Scene:       "login_password",
		ChallengeID: "remote:dup-1",
		Provider:    "remote",
		Status:      "active",
		ExpiresAt:   now.Add(time.Minute),
	}).Error
	if dupErr == nil {
		t.Fatal("expected unique index to reject duplicate challenge_id insert")
	}

	// 128-character challenge_id must insert cleanly.
	longCID := "remote:" + strings.Repeat("x", 121)
	if err := db.Create(&entity.CaptchaToken{
		Token:       "tok-long",
		Scene:       "login_password",
		ChallengeID: longCID,
		Provider:    "remote",
		Status:      "active",
		ExpiresAt:   now.Add(time.Minute),
	}).Error; err != nil {
		t.Fatalf("insert 128-char challenge_id failed: %v", err)
	}

	// Second run must be a clean idempotent no-op with zero AlterColumn calls.
	hits = hits[:0]
	if err := ensureCaptchaTokenSchema(db); err != nil {
		t.Fatalf("second ensureCaptchaTokenSchema: %v", err)
	}
	if err := db.AutoMigrate(&entity.CaptchaToken{}); err != nil {
		t.Fatalf("second AutoMigrate: %v", err)
	}
	if len(hits) != 0 {
		t.Fatalf("expected 0 AlterColumn calls on repeat startup, got %v", hits)
	}
}

func TestLegacyAdditiveAuthAndHTAColumnsMigrateCleanlyUnderSQLiteQuietDialector(t *testing.T) {
	db, err := gorm.Open(sqliteQuietDialector{
		Dialector: sqlite.Open("file:" + t.Name() + "?mode=memory&cache=shared"),
	}, &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	// Legacy tables without fail_count / hta_http.
	for _, stmt := range []string{
		"CREATE TABLE `captcha_challenges` (`id` integer PRIMARY KEY AUTOINCREMENT,`challenge_id` varchar(64) NOT NULL,`scene` varchar(64) NOT NULL,`answer_hash` char(64) NOT NULL,`status` varchar(32) NOT NULL,`request_ip` varchar(64),`verified_at` datetime,`expires_at` datetime NOT NULL,`created_at` datetime,`updated_at` datetime)",
		"CREATE TABLE `sms_verification_codes` (`id` integer PRIMARY KEY AUTOINCREMENT,`phone` varchar(32) NOT NULL,`scene` varchar(32) NOT NULL,`code_hash` char(64) NOT NULL,`status` varchar(32) NOT NULL,`expires_at` datetime NOT NULL,`consumed_at` datetime,`request_ip` varchar(64),`captcha_challenge_id` varchar(128) NOT NULL DEFAULT '',`created_at` datetime,`updated_at` datetime)",
		"CREATE INDEX `idx_sms_verification_codes_scene` ON `sms_verification_codes`(`scene`)",
		"CREATE TABLE `script_exchange_tokens` (`id` integer PRIMARY KEY AUTOINCREMENT,`script_id` integer NOT NULL,`version_id` integer NOT NULL DEFAULT 0,`purpose` varchar(16) NOT NULL DEFAULT 'exchange',`launch_address` varchar(512) NOT NULL DEFAULT '',`end_origin_hash` char(64) NOT NULL DEFAULT '',`authorization_kind` varchar(8) NOT NULL DEFAULT '',`authorization_generation` integer NOT NULL DEFAULT 0,`token_hash` char(64) NOT NULL,`expires_at` datetime NOT NULL,`used_at` datetime,`created_at` datetime)",
	} {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatalf("seed legacy table: %v", err)
		}
	}
	now := time.Now().UTC()
	if err := db.Exec("INSERT INTO captcha_challenges (challenge_id, scene, answer_hash, status, expires_at) VALUES ('cid-1', 'login_password', ?, 'pending', ?)", strings.Repeat("a", 64), now).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO sms_verification_codes (phone, scene, code_hash, status, expires_at) VALUES ('13800000000', 'login', ?, 'pending', ?)", strings.Repeat("b", 64), now).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO script_exchange_tokens (script_id, purpose, token_hash, expires_at) VALUES (1, 'exchange', ?, ?)", strings.Repeat("c", 64), now).Error; err != nil {
		t.Fatal(err)
	}

	if err := ensureSMSVerificationSchema(db); err != nil {
		t.Fatalf("ensureSMSVerificationSchema: %v", err)
	}
	if err := db.AutoMigrate(&entity.CaptchaChallenge{}, &entity.SMSVerificationCode{}, &entity.ScriptExchangeToken{}); err != nil {
		t.Fatalf("AutoMigrate legacy tables: %v", err)
	}

	var ch entity.CaptchaChallenge
	if err := db.Where("challenge_id = ?", "cid-1").First(&ch).Error; err != nil || ch.FailCount != 0 {
		t.Fatalf("captcha_challenges fail_count upgrade failed: %+v err=%v", ch, err)
	}
	var sms entity.SMSVerificationCode
	if err := db.Where("phone = ?", "13800000000").First(&sms).Error; err != nil || sms.FailCount != 0 {
		t.Fatalf("sms_verification_codes fail_count upgrade failed: %+v err=%v", sms, err)
	}
	var tok entity.ScriptExchangeToken
	if err := db.Where("script_id = ?", 1).First(&tok).Error; err != nil || tok.HTAHTTP {
		t.Fatalf("script_exchange_tokens hta_http upgrade failed: %+v err=%v", tok, err)
	}
}

func TestFormatLegacyDuplicateChallengeIDRespectsTargetLength(t *testing.T) {
	short := formatLegacyDuplicateChallengeID(42, "remote:abc")
	if short != "legacy-dup:42:remote:abc" {
		t.Fatalf("unexpected short format: %q", short)
	}
	longInput := "remote:" + strings.Repeat("a", 121)
	rewritten := formatLegacyDuplicateChallengeID(999999, longInput)
	if len(rewritten) > captchaTokenChallengeIDTargetLength {
		t.Fatalf("len=%d exceeds %d: %q", len(rewritten), captchaTokenChallengeIDTargetLength, rewritten)
	}
	if !strings.HasPrefix(rewritten, fmt.Sprintf("legacy-dup:%d:", 999999)) {
		t.Fatalf("missing id prefix: %q", rewritten)
	}
}
