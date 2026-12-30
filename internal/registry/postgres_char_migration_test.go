package registry

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"
)

func TestPostgresDialectCharToVarchar(t *testing.T) {
	d := postgresDialect{Dialector: &postgres.Dialector{}}
	cases := []struct {
		in   string
		want string
	}{
		{"char(16)", "varchar(16)"},
		{"CHAR(64)", "varchar(64)"},
		{"character(32)", "varchar(32)"},
		{"bpchar(10)", "varchar(10)"},
		{"char", "varchar(1)"},
		{"varchar(16)", "varchar(16)"},
	}
	for _, tc := range cases {
		got := d.DataTypeOf(&schema.Field{DataType: schema.DataType(tc.in)})
		if got != tc.want {
			t.Fatalf("DataTypeOf(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	defCases := []struct {
		raw  string
		want string
		ok   bool
	}{
		{"''::bpchar", "''", true},
		{"'abc'::bpchar", "'abc'", true},
		{"'a''b'::BPCHAR", "'a''b'", true},
		{"''::character varying", "", false},
		{"'a'::text::bpchar", "", false},
		{"now()::bpchar", "", false},
	}
	for _, tc := range defCases {
		got, ok := normalizePostgresBPCharDefault(tc.raw)
		if ok != tc.ok || got != tc.want {
			t.Fatalf("normalizePostgresBPCharDefault(%q) = (%q, %v), want (%q, %v)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}
}

func TestPostgresCharColumnsConvertedToVarchar(t *testing.T) {
	usePostgresTestSchema(t)
	dsn := os.Getenv("SQL_DSN")

	// 1. Fresh bootstrap must create zero character/bpchar columns or defaults.
	resetRegistryDBState(t)
	cfg, err := ConfigWithError()
	if err != nil {
		t.Fatal(err)
	}
	freshDB, err := RegisterDBWithError(cfg)
	if err != nil || freshDB == nil {
		t.Fatalf("fresh RegisterDBWithError failed: %v", err)
	}
	var freshCharCols int64
	if err := freshDB.Raw(`
		SELECT count(*)
		FROM information_schema.columns c
		JOIN information_schema.tables t
		  ON t.table_schema = c.table_schema AND t.table_name = c.table_name
		WHERE c.table_schema = current_schema()
		  AND t.table_type = 'BASE TABLE'
		  AND (c.data_type = 'character' OR c.column_default ILIKE '%::bpchar')
	`).Scan(&freshCharCols).Error; err != nil {
		t.Fatal(err)
	}
	if freshCharCols != 0 {
		t.Fatalf("fresh bootstrap created %d character/bpchar columns, want 0", freshCharCols)
	}
	if err := CloseDB(); err != nil {
		t.Error(err)
	}
	resetRegistryDBState(t)

	// 2. Downgrade representative production columns back to legacy PostgreSQL
	// character(n)/bpchar with ''::bpchar defaults and insert padded rows.
	rawDB, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	rawPool, err := rawDB.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rawPool.Close() })

	legacyAlters := []string{
		`ALTER TABLE user_scripts ALTER COLUMN short_code TYPE char(16)`,
		`ALTER TABLE user_scripts ALTER COLUMN launcher_locator TYPE char(36)`,
		`ALTER TABLE recharge_orders ALTER COLUMN refund_channel_fingerprint TYPE char(64), ALTER COLUMN refund_channel_fingerprint SET DEFAULT ''::bpchar`,
		`ALTER TABLE script_exchange_tokens ALTER COLUMN end_origin_hash TYPE char(64), ALTER COLUMN end_origin_hash SET DEFAULT ''::bpchar`,
		`ALTER TABLE script_run_sessions ALTER COLUMN end_origin_hash TYPE char(64), ALTER COLUMN end_origin_hash SET DEFAULT ''::bpchar`,
		`ALTER TABLE script_run_sessions ALTER COLUMN source_zone_hash TYPE char(64), ALTER COLUMN source_zone_hash SET DEFAULT ''::bpchar`,
	}
	for _, stmt := range legacyAlters {
		if err := rawDB.Exec(stmt).Error; err != nil {
			t.Fatalf("downgrade to legacy bpchar failed (%s): %v", stmt, err)
		}
	}

	fullHash := strings.Repeat("a", 64)
	fullTokenHash := strings.Repeat("b", 64)
	fullIdentityHash := strings.Repeat("c", 64)
	if err := rawDB.Exec(`
		INSERT INTO user_scripts (user_id, version_id, name, instruction, parameters, enabled, billing_enabled, use_tiku_price, short_code, launcher_locator, access_token_id, access_key)
		VALUES (1, 1, 'legacy-bpchar', '', '{}', true, true, true, 'b', NULL, 1, 'fixture-key')
	`).Error; err != nil {
		t.Fatal(err)
	}
	if err := rawDB.Exec(`
		INSERT INTO recharge_orders (order_no, user_id, payment_provider, amount, status)
		VALUES ('ord-empty-fp', 1, 'epay', 10, 'paid')
	`).Error; err != nil {
		t.Fatal(err)
	}
	if err := rawDB.Exec(`
		INSERT INTO recharge_orders (order_no, user_id, payment_provider, amount, status, refund_channel_fingerprint)
		VALUES ('ord-full-fp', 1, 'epay', 20, 'paid', ?)
	`, fullHash).Error; err != nil {
		t.Fatal(err)
	}
	if err := rawDB.Exec(`
		INSERT INTO script_exchange_tokens (script_id, purpose, token_hash, expires_at)
		VALUES (1, 'exchange', ?, ?)
	`, fullTokenHash, time.Now().Add(time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	if err := rawDB.Exec(`
		INSERT INTO script_run_sessions (script_id, user_id, access_token_id, token_hash, identity_hash, activated_at, expires_at)
		VALUES (1, 1, 1, ?, ?, now(), now() + interval '1 hour')
	`, fullTokenHash, fullIdentityHash).Error; err != nil {
		t.Fatal(err)
	}

	// Confirm the legacy schema really produced space-padded bpchar octets.
	var beforeShortOctets, beforeFPOctets int
	if err := rawDB.Raw(`SELECT octet_length(short_code) FROM user_scripts WHERE rtrim(short_code) = 'b'`).Scan(&beforeShortOctets).Error; err != nil {
		t.Fatal(err)
	}
	if err := rawDB.Raw(`SELECT octet_length(refund_channel_fingerprint) FROM recharge_orders WHERE order_no = 'ord-empty-fp'`).Scan(&beforeFPOctets).Error; err != nil {
		t.Fatal(err)
	}
	if beforeShortOctets != 16 || beforeFPOctets != 64 {
		t.Fatalf("expected legacy bpchar padding before migration, got short_code=%d fp=%d", beforeShortOctets, beforeFPOctets)
	}

	// 3. Boot twice: first converts legacy bpchar & trims data, second verifies idempotency.
	for attempt := 0; attempt < 2; attempt++ {
		resetRegistryDBState(t)
		cfg, err := ConfigWithError()
		if err != nil {
			t.Fatal(err)
		}
		db, err := RegisterDBWithError(cfg)
		if err != nil || db == nil {
			t.Fatalf("attempt %d RegisterDBWithError failed: %v", attempt, err)
		}

		var remainingCharCols int64
		if err := db.Raw(`
			SELECT count(*)
			FROM information_schema.columns c
			JOIN information_schema.tables t
			  ON t.table_schema = c.table_schema AND t.table_name = c.table_name
			WHERE c.table_schema = current_schema()
			  AND t.table_type = 'BASE TABLE'
			  AND (c.data_type = 'character' OR c.column_default ILIKE '%::bpchar')
		`).Scan(&remainingCharCols).Error; err != nil {
			t.Fatal(err)
		}
		if remainingCharCols != 0 {
			t.Fatalf("attempt %d: expected 0 character/bpchar columns remaining, got %d", attempt, remainingCharCols)
		}

		var script entity.UserScript
		if err := db.Where("short_code = ?", "b").First(&script).Error; err != nil {
			t.Fatalf("attempt %d: query user_scripts by short_code='b' failed: %v", attempt, err)
		}
		if script.ShortCode != "b" {
			t.Fatalf("attempt %d: short_code = %q (len=%d), want %q", attempt, script.ShortCode, len(script.ShortCode), "b")
		}
		if script.LauncherLocator != nil {
			t.Fatalf("attempt %d: expected NULL launcher_locator preserved, got %q", attempt, *script.LauncherLocator)
		}
		var afterShortOctets int
		if err := db.Raw(`SELECT octet_length(short_code) FROM user_scripts WHERE id = ?`, script.ID).Scan(&afterShortOctets).Error; err != nil {
			t.Fatal(err)
		}
		if afterShortOctets != 1 {
			t.Fatalf("attempt %d: octet_length(short_code) = %d, want 1", attempt, afterShortOctets)
		}

		var emptyFPOrder, fullFPOrder entity.RechargeOrder
		if err := db.Where("order_no = ?", "ord-empty-fp").First(&emptyFPOrder).Error; err != nil {
			t.Fatal(err)
		}
		if emptyFPOrder.RefundChannelFingerprint != "" {
			t.Fatalf("attempt %d: empty refund_channel_fingerprint = %q (len=%d), want empty", attempt, emptyFPOrder.RefundChannelFingerprint, len(emptyFPOrder.RefundChannelFingerprint))
		}
		if err := db.Where("order_no = ?", "ord-full-fp").First(&fullFPOrder).Error; err != nil {
			t.Fatal(err)
		}
		if fullFPOrder.RefundChannelFingerprint != fullHash {
			t.Fatalf("attempt %d: full refund_channel_fingerprint altered: %q", attempt, fullFPOrder.RefundChannelFingerprint)
		}

		var exToken entity.ScriptExchangeToken
		if err := db.Where("token_hash = ?", fullTokenHash).First(&exToken).Error; err != nil {
			t.Fatal(err)
		}
		if exToken.EndOriginHash != "" {
			t.Fatalf("attempt %d: empty end_origin_hash = %q (len=%d), want empty", attempt, exToken.EndOriginHash, len(exToken.EndOriginHash))
		}

		var runSession entity.ScriptRunSession
		if err := db.Where("token_hash = ?", fullTokenHash).First(&runSession).Error; err != nil {
			t.Fatal(err)
		}
		if runSession.EndOriginHash != "" || runSession.SourceZoneHash != "" {
			t.Fatalf("attempt %d: empty session hashes padded: end=%q zone=%q", attempt, runSession.EndOriginHash, runSession.SourceZoneHash)
		}

		if err := CloseDB(); err != nil {
			t.Error(err)
		}
		resetRegistryDBState(t)
	}
}
