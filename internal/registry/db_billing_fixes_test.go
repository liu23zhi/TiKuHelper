package registry

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/migrator"
)

// ─── P2-1: Money precision widening maps snake_case DB columns & inspects DecimalSize / ColumnType ───

type stubMoneyColumnType struct {
	name      string
	dbType    string
	colType   string
	hasColTyp bool
	precision int64
	scale     int64
	hasDec    bool
}

func (s stubMoneyColumnType) Name() string                { return s.name }
func (s stubMoneyColumnType) DatabaseTypeName() string    { return s.dbType }
func (s stubMoneyColumnType) ColumnType() (string, bool)  { return s.colType, s.hasColTyp }
func (s stubMoneyColumnType) PrimaryKey() (bool, bool)    { return false, false }
func (s stubMoneyColumnType) AutoIncrement() (bool, bool) { return false, false }
func (s stubMoneyColumnType) Length() (int64, bool)       { return 0, false }
func (s stubMoneyColumnType) DecimalSize() (int64, int64, bool) {
	return s.precision, s.scale, s.hasDec
}
func (s stubMoneyColumnType) Nullable() (bool, bool)       { return true, true }
func (s stubMoneyColumnType) Unique() (bool, bool)         { return false, false }
func (s stubMoneyColumnType) ScanType() reflect.Type       { return nil }
func (s stubMoneyColumnType) Comment() (string, bool)      { return "", false }
func (s stubMoneyColumnType) DefaultValue() (string, bool) { return "", false }

type stubMoneyMigrator struct {
	migrator.Migrator
	columns map[string][]gorm.ColumnType
	altered []string
}

func (m *stubMoneyMigrator) HasTable(dst interface{}) bool {
	if table, ok := dst.(string); ok {
		_, exists := m.columns[table]
		return exists
	}
	return false
}

func (m *stubMoneyMigrator) HasColumn(dst interface{}, field string) bool {
	table, ok := dst.(string)
	if !ok {
		return false
	}
	for _, col := range m.columns[table] {
		if strings.EqualFold(col.Name(), field) {
			return true
		}
	}
	return false
}

func (m *stubMoneyMigrator) ColumnTypes(dst interface{}) ([]gorm.ColumnType, error) {
	table, ok := dst.(string)
	if !ok {
		return nil, nil
	}
	return m.columns[table], nil
}

func (m *stubMoneyMigrator) AlterColumn(dst interface{}, field string) error {
	m.altered = append(m.altered, fmt.Sprintf("%T.%s", dst, field))
	return nil
}

type stubMoneyDialector struct {
	gorm.Dialector
	name string
	mig  *stubMoneyMigrator
}

func (d stubMoneyDialector) Name() string                    { return d.name }
func (d stubMoneyDialector) Migrator(*gorm.DB) gorm.Migrator { return d.mig }

func TestMoneyColumnTypeNeedsWideningAcrossDialects(t *testing.T) {
	cases := []struct {
		name string
		col  stubMoneyColumnType
		want bool
	}{
		{"mysql decimal(18,2) via DecimalSize", stubMoneyColumnType{name: "balance", dbType: "decimal", colType: "decimal(18,2)", hasColTyp: true, precision: 18, scale: 2, hasDec: true}, true},
		{"mysql decimal(18,6) via DecimalSize", stubMoneyColumnType{name: "balance", dbType: "decimal", colType: "decimal(18,6)", hasColTyp: true, precision: 18, scale: 6, hasDec: true}, false},
		{"postgres numeric(18,2) via DecimalSize", stubMoneyColumnType{name: "balance_before", dbType: "numeric", precision: 18, scale: 2, hasDec: true}, true},
		{"postgres numeric(18,6) via DecimalSize", stubMoneyColumnType{name: "balance_before", dbType: "numeric", precision: 18, scale: 6, hasDec: true}, false},
		{"ColumnType fallback decimal(18,2)", stubMoneyColumnType{name: "amount", dbType: "decimal", colType: "decimal(18,2)", hasColTyp: true}, true},
		{"ColumnType fallback numeric(18,2)", stubMoneyColumnType{name: "amount", dbType: "numeric", colType: "numeric(18,2)", hasColTyp: true}, true},
		{"non-decimal int with DecimalSize metadata", stubMoneyColumnType{name: "id", dbType: "bigint", precision: 20, scale: 0, hasDec: true}, false},
		{"non-decimal varchar preserved quota", stubMoneyColumnType{name: "total_quota_limit", dbType: "varchar", colType: "varchar(64)", hasColTyp: true}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := moneyColumnTypeNeedsWidening(tc.col); got != tc.want {
				t.Fatalf("moneyColumnTypeNeedsWidening(%+v) = %t, want %t", tc.col, got, tc.want)
			}
		})
	}
}

func TestEnsureMoneyPrecisionSchemaWidensSnakeCaseColumnsOnMySQLAndPostgres(t *testing.T) {
	for _, driver := range []string{"mysql", "postgres"} {
		t.Run(driver, func(t *testing.T) {
			dbType := "decimal"
			if driver == "postgres" {
				dbType = "numeric"
			}
			mig := &stubMoneyMigrator{
				columns: map[string][]gorm.ColumnType{
					entity.TableNameUser:          {stubMoneyColumnType{name: "balance", dbType: dbType, precision: 18, scale: 2, hasDec: true}},
					entity.TableNameBillingRecord: {stubMoneyColumnType{name: "balance_before", dbType: dbType, precision: 18, scale: 2, hasDec: true}, stubMoneyColumnType{name: "balance_after", dbType: dbType, precision: 18, scale: 2, hasDec: true}},
					entity.TableNameAccessToken:   {stubMoneyColumnType{name: "total_quota_limit", dbType: dbType, precision: 18, scale: 2, hasDec: true}, stubMoneyColumnType{name: "total_amount_used", dbType: dbType, precision: 18, scale: 2, hasDec: true}},
					entity.TableNameRechargeOrder: {stubMoneyColumnType{name: "amount", dbType: dbType, precision: 18, scale: 2, hasDec: true}},
				},
			}
			base, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:p2-1-%s?mode=memory&cache=shared", driver)), &gorm.Config{})
			if err != nil {
				t.Fatalf("open base sqlite: %v", err)
			}
			stubDB := base.Session(&gorm.Session{NewDB: true})
			stubCfg := *base.Config
			stubCfg.Dialector = stubMoneyDialector{name: driver, mig: mig}
			stubDB.Config = &stubCfg
			if err := ensureMoneyPrecisionSchemaWithOptions(stubDB, false); err != nil {
				t.Fatalf("ensureMoneyPrecisionSchemaWithOptions: %v", err)
			}
			if len(mig.altered) != 6 {
				t.Fatalf("expected all 6 snake_case columns to widen, got %d: %v", len(mig.altered), mig.altered)
			}

			// skipAccessTokenQuotaLimit=true must skip TotalQuotaLimit only.
			mig.altered = nil
			if err := ensureMoneyPrecisionSchemaWithOptions(stubDB, true); err != nil {
				t.Fatalf("ensureMoneyPrecisionSchemaWithOptions(skip=true): %v", err)
			}
			if len(mig.altered) != 5 {
				t.Fatalf("expected 5 widened columns when skipping quota limit, got %d: %v", len(mig.altered), mig.altered)
			}
			for _, altered := range mig.altered {
				if strings.Contains(altered, "TotalQuotaLimit") {
					t.Fatalf("TotalQuotaLimit must be skipped, got %v", mig.altered)
				}
			}
		})
	}
}

// ─── P2-2: Widen client_run_logs.browser_id from varchar(64) to varchar(128) ───

func TestEnsureClientRunLogBrowserIDSchemaWidensAndIsIdempotentOnSQLite(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:p2-2-browser-id?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	legacyDDL := "CREATE TABLE `client_run_logs` (`id` integer PRIMARY KEY AUTOINCREMENT,`user_id` integer NOT NULL,`mode` varchar(24) NOT NULL,`launch_id` varchar(36) NOT NULL,`device_key` varchar(96) NOT NULL,`browser_id` varchar(64),`version` varchar(32) NOT NULL,`text` longtext NOT NULL,`content_hash` char(64) NOT NULL,`byte_count` integer NOT NULL,`line_count` integer NOT NULL,`truncated` numeric NOT NULL,`started_at` datetime NOT NULL,`received_at` datetime NOT NULL,`updated_at` datetime)"
	if err := db.Exec(legacyDDL).Error; err != nil {
		t.Fatalf("create legacy table: %v", err)
	}
	if err := db.Exec("CREATE UNIQUE INDEX `ux_client_run_log_scope` ON `client_run_logs`(`user_id`,`mode`,`launch_id`)").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE INDEX `idx_client_run_log_received` ON `client_run_logs`(`received_at`)").Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	existing := entity.ClientRunLog{
		UserID: 9, Mode: "native_browser", LaunchID: "launch-1", DeviceKey: "dev-1",
		BrowserID: "legacy-browser-id", Version: "1.0.0", Text: "ok",
		ContentHash: strings.Repeat("a", 64), ByteCount: 2, LineCount: 1,
		StartedAt: now, ReceivedAt: now, UpdatedAt: now,
	}
	// 旧表还没有流式日志与辅助设备列。单独补列，避免 AutoMigrate 提前扩宽 browser_id。
	if err := db.Omit("InProgress", "AuxDeviceSN").Create(&existing).Error; err != nil {
		t.Fatalf("seed legacy row: %v", err)
	}
	if err := db.Migrator().AddColumn(&entity.ClientRunLog{}, "InProgress"); err != nil {
		t.Fatalf("add log progress column: %v", err)
	}
	if err := db.Migrator().AddColumn(&entity.ClientRunLog{}, "AuxDeviceSN"); err != nil {
		t.Fatalf("add aux_device_sn column: %v", err)
	}

	needs, err := clientRunLogBrowserIDNeedsWidening(db, "client_run_logs")
	if err != nil || !needs {
		t.Fatalf("expected legacy varchar(64) to need widening, got needs=%t err=%v", needs, err)
	}

	if err := ensureClientRunLogBrowserIDSchema(db); err != nil {
		t.Fatalf("ensureClientRunLogBrowserIDSchema: %v", err)
	}

	needsAfter, err := clientRunLogBrowserIDNeedsWidening(db, "client_run_logs")
	if err != nil || needsAfter {
		t.Fatalf("expected widened varchar(128) to no longer need widening, got needs=%t err=%v", needsAfter, err)
	}

	// Verify existing row, indexes, and 128-char browser_id insert.
	var stored entity.ClientRunLog
	if err := db.Where("launch_id = ? AND in_progress = ?", "launch-1", false).Take(&stored).Error; err != nil || stored.BrowserID != "legacy-browser-id" {
		t.Fatalf("existing row lost or altered: %+v err=%v", stored, err)
	}
	if !db.Migrator().HasIndex("client_run_logs", "ux_client_run_log_scope") || !db.Migrator().HasIndex("client_run_logs", "idx_client_run_log_received") {
		t.Fatal("expected original indexes to be preserved after SQLite table rebuild")
	}
	longID := strings.Repeat("b", 128)
	second := entity.ClientRunLog{
		UserID: 9, Mode: "native_browser", LaunchID: "launch-2", DeviceKey: "dev-1",
		BrowserID: longID, Version: "1.0.0", Text: "ok2",
		ContentHash: strings.Repeat("c", 64), ByteCount: 3, LineCount: 1, InProgress: true,
		StartedAt: now, ReceivedAt: now, UpdatedAt: now,
	}
	if err := db.Create(&second).Error; err != nil {
		t.Fatalf("insert 128-char browser_id: %v", err)
	}

	// Second call must be a clean idempotent no-op.
	if err := ensureClientRunLogBrowserIDSchema(db); err != nil {
		t.Fatalf("second ensureClientRunLogBrowserIDSchema: %v", err)
	}
	var pending entity.ClientRunLog
	if err := db.Where("launch_id = ?", "launch-2").Take(&pending).Error; err != nil || !pending.InProgress || pending.BrowserID != longID {
		t.Fatalf("streaming row lost or altered: %+v err=%v", pending, err)
	}
}

// ─── P2-3: applyTicketTypeSchema wraps DDL through schemaDDL for PostgreSQL ───

func TestApplyTicketTypeSchemaUsesSchemaDDLForPostgres(t *testing.T) {
	base, err := gorm.Open(sqlite.Open("file:p2-3-ticket-type?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := base.Exec(`CREATE TABLE tickets (id integer PRIMARY KEY, subject varchar(120))`).Error; err != nil {
		t.Fatal(err)
	}
	pgNamed := &gorm.DB{Config: &gorm.Config{Dialector: stubMoneyDialector{name: "postgres"}}}
	for _, stmt := range []string{
		"ALTER TABLE `" + entity.TableNameTicket + "` ADD COLUMN `origin` varchar(16) NOT NULL DEFAULT 'user'",
		"ALTER TABLE `" + entity.TableNameTicket + "` ADD COLUMN `category` varchar(32) NOT NULL DEFAULT 'general'",
		"ALTER TABLE `" + entity.TableNameTicket + "` ADD COLUMN `context` text",
	} {
		adapted := schemaDDL(pgNamed, stmt)
		if strings.Contains(adapted, "`") {
			t.Fatalf("postgres schemaDDL left backticks in %q", adapted)
		}
		if !strings.Contains(adapted, `ALTER TABLE "tickets" ADD COLUMN "`) {
			t.Fatalf("unexpected postgres DDL: %q", adapted)
		}
	}

	// Also verify end-to-end SQLite execution still succeeds cleanly.
	applied, err := applyTicketTypeSchema(base)
	if err != nil || !applied {
		t.Fatalf("applyTicketTypeSchema: applied=%t err=%v", applied, err)
	}
	for _, col := range []string{"origin", "category", "context"} {
		if !base.Migrator().HasColumn(entity.TableNameTicket, col) {
			t.Fatalf("expected column %s on tickets", col)
		}
	}
}

// ─── P3-9: referral_migration uses HasIndex + plain CREATE INDEX (no IF NOT EXISTS) ───

func TestEnsureUserReferralAttributionColumnsUsesPlainCreateIndex(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:p3-9-referral-idx?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`CREATE TABLE users (id integer PRIMARY KEY, username varchar(64))`).Error; err != nil {
		t.Fatal(err)
	}

	var executedSQL []string
	if err := db.Callback().Raw().Before("gorm:raw").Register("capture_referral_idx_sql", func(tx *gorm.DB) {
		if tx.Statement != nil {
			executedSQL = append(executedSQL, tx.Statement.SQL.String())
		}
	}); err != nil {
		t.Fatal(err)
	}

	if err := ensureUserReferralAttributionColumns(db); err != nil {
		t.Fatalf("ensureUserReferralAttributionColumns: %v", err)
	}
	foundCreateIndex := false
	for _, sql := range executedSQL {
		upper := strings.ToUpper(sql)
		if strings.Contains(upper, "IDX_USERS_INVITED_BY_USER_ID") {
			foundCreateIndex = true
			if strings.Contains(upper, "IF NOT EXISTS") {
				t.Fatalf("MySQL 8.0 incompatible IF NOT EXISTS found in %q", sql)
			}
		}
	}
	if !foundCreateIndex {
		t.Fatalf("expected plain CREATE INDEX for idx_users_invited_by_user_id, saw SQL=%v", executedSQL)
	}
	if !db.Migrator().HasIndex(entity.TableNameUser, "idx_users_invited_by_user_id") {
		t.Fatal("expected idx_users_invited_by_user_id to exist")
	}

	// Second call must skip CREATE INDEX because HasIndex returns true.
	executedSQL = nil
	if err := ensureUserReferralAttributionColumns(db); err != nil {
		t.Fatalf("second ensureUserReferralAttributionColumns: %v", err)
	}
	for _, sql := range executedSQL {
		if strings.Contains(strings.ToUpper(sql), "CREATE INDEX") {
			t.Fatalf("second run must not re-run CREATE INDEX when HasIndex is true, got %q", sql)
		}
	}
}

// ─── P3-10: backfillBillingQuestionText paginates with keyset cursor id > lastID ───

func TestBackfillBillingQuestionTextUsesKeysetCursorPastUnparseableBatch(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:p3-10-backfill-cursor?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&entity.BillingRecord{}); err != nil {
		t.Fatal(err)
	}

	// Insert a full batch (500 rows) that match LIKE '%question=%' but yield empty extracted question,
	// followed by 5 parseable rows past the first batch boundary.
	rows := make([]entity.BillingRecord, 0, billingQuestionTextBackfillBatchSize+5)
	for i := 0; i < billingQuestionTextBackfillBatchSize; i++ {
		rows = append(rows, entity.BillingRecord{
			UserID:            1,
			Type:              "normal_search",
			Provider:          "ai",
			UnitPriceSnapshot: "provider=ai question= amount=0.000001",
			QuestionText:      "",
		})
	}
	for i := 0; i < 5; i++ {
		rows = append(rows, entity.BillingRecord{
			UserID:            1,
			Type:              "normal_search",
			Provider:          "ai",
			UnitPriceSnapshot: fmt.Sprintf("provider=ai question=real-question-%d amount=0.000001", i),
			QuestionText:      "",
		})
	}
	if err := db.CreateInBatches(&rows, 100).Error; err != nil {
		t.Fatalf("seed billing records: %v", err)
	}

	if err := backfillBillingQuestionText(db); err != nil {
		t.Fatalf("backfillBillingQuestionText: %v", err)
	}

	var filled []entity.BillingRecord
	if err := db.Where("question_text <> ''").Order("id asc").Find(&filled).Error; err != nil {
		t.Fatal(err)
	}
	if len(filled) != 5 {
		t.Fatalf("keyset pagination must reach all 5 parseable rows past the 500 unparseable rows, got %d", len(filled))
	}
	for i, row := range filled {
		want := fmt.Sprintf("real-question-%d", i)
		if row.QuestionText != want {
			t.Fatalf("row %d question_text = %q, want %q", i, row.QuestionText, want)
		}
	}
}
