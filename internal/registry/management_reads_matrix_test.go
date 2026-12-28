package registry

import (
	"database/sql"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/jackc/pgx/v5"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestManagementReadsDatabaseMatrix(t *testing.T) {
	for _, name := range []string{"sqlite", "mysql", "mariadb", "postgres"} {
		t.Run(name, func(t *testing.T) {
			db := managementReadsTestDB(t, name)
			testSensitiveWordCacheDatabaseReads(t, db)
			testReviewRebateDatabaseReads(t, db)
		})
	}
}

func managementReadsTestDB(t *testing.T, name string) *gorm.DB {
	t.Helper()
	if name == "sqlite" {
		return newSensitiveWordMigrationDB(t)
	}
	env := "MATRIX_" + strings.ToUpper(name) + "_DSN"
	raw := os.Getenv(env)
	if raw == "" {
		t.Skip(env + " is unset")
	}
	var dialector gorm.Dialector
	if name == "postgres" {
		config, err := pgx.ParseConfig(raw)
		if err != nil || config.Database != "tiku_ci" || !net.ParseIP(config.Host).IsLoopback() {
			t.Fatal("PostgreSQL matrix DSN must select loopback tiku_ci")
		}
		for _, fallback := range config.Fallbacks {
			if !net.ParseIP(fallback.Host).IsLoopback() {
				t.Fatal("PostgreSQL matrix DSN includes a non-loopback fallback")
			}
		}
		t.Setenv("TIKU_TEST_POSTGRES_DSN", raw)
		usePostgresTestSchema(t)
		dialector = newPostgresDialector(os.Getenv("SQL_DSN"))
	} else {
		config, err := mysql.ParseDSN(raw)
		if err != nil {
			t.Fatal("invalid MySQL family test DSN")
		}
		host, _, err := net.SplitHostPort(config.Addr)
		if err != nil || config.Net != "tcp" || config.DBName != "tiku_ci" || !net.ParseIP(host).IsLoopback() {
			t.Fatal("MySQL family matrix DSN must select loopback tiku_ci")
		}
		config.DBName = ""
		root, err := sql.Open("mysql", config.FormatDSN())
		if err != nil {
			t.Fatal("open MySQL family test connection")
		}
		t.Cleanup(func() { _ = root.Close() })
		// Never select or write to the database named in the supplied DSN.
		database := "test_management_reads_" + strings.ReplaceAll(uuid.NewString(), "-", "")
		if _, err := root.Exec("CREATE DATABASE " + database + " CHARACTER SET utf8mb4"); err != nil {
			t.Fatalf("create isolated database: %v", err)
		}
		t.Cleanup(func() {
			if _, err := root.Exec("DROP DATABASE " + database); err != nil {
				t.Errorf("drop isolated database: %v", err)
			}
		})
		config.DBName = database
		normalized, _ := normalizeMySQLDSN(config.FormatDSN())
		dialector = openMySQLDialector(normalized)
	}
	db, err := gorm.Open(dialector, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal("open isolated management reads database")
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.AutoMigrate(&entity.SystemSetting{}); err != nil {
		t.Fatal(err)
	}
	return db
}

func testSensitiveWordCacheDatabaseReads(t *testing.T, db *gorm.DB) {
	t.Helper()
	empty, err := service.ListSensitiveWordCacheWithDB(db, service.SensitiveWordCacheListQuery{}, 1, 20)
	if err != nil || empty.Total != 0 || empty.Data == nil {
		t.Fatalf("missing optional cache: %+v %v", empty, err)
	}
	if err := setSystemSettingFlag(db, sensitiveWordCacheSchemaMigrationKey); err != nil {
		t.Fatal(err)
	}
	sensitive := db.Statement.Quote("sensitive")
	if err := db.Exec(`CREATE TABLE sensitive_word_cache (
		text_hash CHAR(64) PRIMARY KEY, ` + sensitive + ` BOOLEAN NOT NULL DEFAULT FALSE,
		words TEXT, api_status VARCHAR(32), error TEXT, attempt_count INTEGER NOT NULL DEFAULT 0
	)`).Error; err != nil {
		t.Fatal(err)
	}
	hitHash := strings.Repeat("a", 64)
	if err := db.Exec(`INSERT INTO sensitive_word_cache (text_hash, `+sensitive+`, words, api_status, error) VALUES (?, ?, ?, ?, ?)`,
		hitHash, true, `["text"]`, "keyword", "\t\u00a0\u3000").Error; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := ensureSensitiveWordCacheSchema(db); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Date(2026, 10, 18, 1, 2, 3, 0, time.UTC)
	if err := db.Model(&entity.SensitiveWordCache{}).Where("text_hash = ?", hitHash).Update("checked_at", now).Error; err != nil {
		t.Fatal(err)
	}
	for _, row := range []entity.SensitiveWordCache{
		{TextHash: strings.Repeat("b", 64), APIStatus: "KEYWORD", CheckedAt: now},
		{TextHash: strings.Repeat("c", 64), Sensitive: true, Error: "timeout", MaskedText: "Keyword", CheckedAt: now},
		{TextHash: strings.Repeat("d", 64), APIStatus: "other", CheckedAt: now.Add(-time.Hour)},
	} {
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	three := service.SensitiveWordCacheStateCounts{Hit: 1, Clean: 1, Failed: 1}
	for i, state := range []string{"hit", "clean", "failed"} {
		query := service.SensitiveWordCacheListQuery{Keyword: "keyword", State: state}
		list, err := service.ListSensitiveWordCacheWithDB(db, query, 1, 1)
		if err != nil || list.Total != 1 || list.States != three || len(list.Data) != 1 || list.Data[0].State != state || list.Data[0].TextHash != strings.Repeat(string('a'+rune(i)), 64) {
			t.Fatalf("filtered %s: %+v, %v", state, list, err)
		}
		query.SkipStates = true
		page, err := service.ListSensitiveWordCacheWithDB(db, query, 1, 1)
		if err != nil || page.Total != list.Total || len(page.Data) != 1 || page.Data[0].TextHash != list.Data[0].TextHash || page.States != (service.SensitiveWordCacheStateCounts{}) {
			t.Fatalf("standalone %s page: %+v, %v", state, page, err)
		}
	}
	list, err := service.ListSensitiveWordCacheWithDB(db, service.SensitiveWordCacheListQuery{}, 2, 1)
	if err != nil || list.Total != 4 || len(list.Data) != 1 || list.Data[0].TextHash != strings.Repeat("b", 64) {
		t.Fatalf("deterministic paging: %+v, %v", list, err)
	}
	counts, latest, err := service.SensitiveWordCacheStatusWithDB(db)
	if err != nil || counts != (service.SensitiveWordCacheStateCounts{Hit: 1, Clean: 2, Failed: 1}) || latest == nil || !latest.Equal(now) {
		t.Fatalf("global status: %+v %v %v", counts, latest, err)
	}
}

func testReviewRebateDatabaseReads(t *testing.T, db *gorm.DB) {
	t.Helper()
	t.Setenv("EXTENSION_EDGE_ID", service.DefaultEdgeExtensionID)
	if enabled, err := service.ReviewRebateAvailabilityWithDB(db); enabled || err != nil {
		t.Fatalf("missing tables: %v %v", enabled, err)
	}
	if err := db.AutoMigrate(&entity.User{}, &entity.ReviewRebateProgram{}, &entity.ReviewRebateRule{}, &entity.ReviewRebateClaim{}, &entity.ReviewRebateAward{}); err != nil {
		t.Fatal(err)
	}
	program := entity.ReviewRebateProgram{Name: "matrix", Source: "edge"}
	if err := db.Create(&program).Error; err != nil {
		t.Fatal(err)
	}
	if enabled, err := service.ReviewRebateAvailabilityWithDB(db); enabled || err != nil {
		t.Fatalf("disabled activity: %v %v", enabled, err)
	}
	if err := db.Model(&program).Update("enabled", true).Error; err != nil {
		t.Fatal(err)
	}
	if enabled, err := service.ReviewRebateAvailabilityWithDB(db); !enabled || err != nil {
		t.Fatalf("enabled activity: %v %v", enabled, err)
	}
}
