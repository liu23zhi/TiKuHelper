package service_test

import (
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestPostgresReports(t *testing.T) {
	runIsolatedPostgresTest(t, runPostgresReports)
}

func TestPostgresServiceConflicts(t *testing.T) {
	runIsolatedPostgresTest(t, service.CheckPostgresServiceConflicts)
}

// The registry owns process-global services. Start the real bootstrap in a
// child so repeated runs cannot reuse another test's pool or administrator.
func runIsolatedPostgresTest(t *testing.T, run func(*testing.T, *gorm.DB)) {
	t.Helper()
	raw := os.Getenv("TIKU_TEST_POSTGRES_DSN")
	if raw == "" {
		t.Skip("TIKU_TEST_POSTGRES_DSN is unset")
	}
	if schema := os.Getenv("TIKU_PG_SERVICE_SCHEMA"); schema != "" {
		run(t, bootstrapPostgresTest(t, schema))
		return
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		t.Fatal("invalid PostgreSQL test URI")
	}
	root, err := gorm.Open(postgres.Open(raw), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal("cannot connect to PostgreSQL test server")
	}
	pool, err := root.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	schema := "test_service_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if err := root.Exec("CREATE SCHEMA " + schema).Error; err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := root.Exec("DROP SCHEMA " + schema + " CASCADE").Error; err != nil {
			t.Error(err)
		}
	}()
	q := u.Query()
	q.Set("search_path", schema)
	q.Set("TimeZone", "UTC")
	u.RawQuery = q.Encode()
	child := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+t.Name()+"$")
	child.Dir = t.TempDir()
	child.Env = append(os.Environ(), "TIKU_PG_SERVICE_SCHEMA="+schema, "SQL_DSN="+u.String())
	if output, err := child.CombinedOutput(); err != nil {
		for _, line := range strings.Split(string(output), "\n") {
			if strings.Contains(line, "_test.go:") || strings.Contains(line, "SQLSTATE") {
				t.Log(line)
			}
		}
		t.Fatal("PostgreSQL child failed", err)
	}
}

func bootstrapPostgresTest(t *testing.T, schema string) *gorm.DB {
	t.Helper()
	config, err := registry.ConfigWithError()
	if err != nil || config.Database.Driver != "postgres" {
		t.Fatal("expected temporary PostgreSQL schema")
	}
	u, err := url.Parse(config.Database.DSN)
	if err != nil || u.Query().Get("search_path") != schema || !strings.HasPrefix(schema, "test_service_") {
		t.Fatal("expected temporary PostgreSQL schema")
	}
	if _, err := uuid.Parse(strings.TrimPrefix(schema, "test_service_")); err != nil {
		t.Fatal("invalid PostgreSQL test schema")
	}
	db, err := registry.RegisterDBWithError(config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = registry.CloseDB() })
	var current string
	if err := db.Raw("SELECT current_schema()").Scan(&current).Error; err != nil || current != schema {
		t.Fatal("expected private PostgreSQL schema")
	}
	return db
}

func runPostgresReports(t *testing.T, db *gorm.DB) {
	admin := entity.User{ID: 1, Role: "admin"}
	// UTC evening, next calendar day in Shanghai. Do not rely on process TZ.
	yesterday := time.Now().UTC().AddDate(0, 0, -2)
	at := time.Date(yesterday.Year(), yesterday.Month(), yesterday.Day(), 19, 4, 5, 0, time.UTC)
	bills := []entity.BillingRecord{
		{UserID: 1, Type: "normal_search", Amount: 12.345678, PrincipalCharged: 12.345678, CreatedAt: at},
		{UserID: 1, Type: "normal_search", AccessTokenID: 2, Amount: 1.125, UnitPriceSnapshot: "source=dummy script_mode=escrow script_multiplier=1", CreatedAt: at},
		{UserID: 1, Type: "balance_adjustment", Provider: "admin", Amount: 7.25, UnitPriceSnapshot: "walletBucket=gift giftBalanceBefore=0.000000 giftBalanceAfter=7.250000", CreatedAt: at},
		{UserID: 1, Type: "balance_adjustment", Provider: "admin", Amount: 1.125, UnitPriceSnapshot: "walletBucket=gift giftBalanceBefore=7.250000 giftBalanceAfter=6.125000", CreatedAt: at},
		{UserID: 1, Type: "balance_adjustment", Provider: "admin", Amount: 20, UnitPriceSnapshot: "walletBucket=gift giftBalanceBefore=broken giftBalanceAfter=3", CreatedAt: at},
	}
	if err := db.Create(&bills).Error; err != nil {
		t.Fatal(err)
	}
	t.Run("gift", func(t *testing.T) {
		result, err := service.ListGiftRecordsWithDB(db, service.GiftRecordListQuery{UserID: 1}, 1, 20)
		if err != nil || result.Total != 2 || len(result.Data) != 2 || result.Summary.TotalAmount != 6.125 || result.Data[0].Amount != -1.125 {
			t.Fatalf("gift total %v, rows %d, %v", result.Summary.TotalAmount, result.Total, err)
		}
	})
	t.Run("ledger", func(t *testing.T) {
		result, err := service.ReviewEffectiveLedger(db, admin, 1, 0)
		if err != nil || result.Totals.Exact.Consumption != "13.470678" || len(result.Sources) != 2 {
			t.Fatalf("total = %q, sources = %d, %v", result.Totals.Exact.Consumption, len(result.Sources), err)
		}
		preview, err := service.RebuildEffectiveLevels(db, admin, service.EffectiveRebuildInput{Limit: 20})
		if err != nil || preview.Examined != 1 {
			t.Fatalf("rebuild: %d, %v", preview.Examined, err)
		}
	})
	t.Run("portrait", func(t *testing.T) {
		view, err := service.BuildUserPortraitWithDB(db, service.PortraitScope{UserID: 1})
		local := at.Add(8 * time.Hour)
		if err != nil || len(view.Daily) != 1 || view.Daily[0].Date != local.Format("2006-01-02") || len(view.Hours) != 1 || view.Hours[0].Bucket != 3 || view.Hours[0].Count != 5 || len(view.Weekdays) != 1 || view.Weekdays[0].Bucket != int(local.Weekday()) || view.Weekdays[0].Count != 5 {
			t.Fatalf("day %v, %v", view.Daily, err)
		}
	})
	t.Run("device", func(t *testing.T) {
		if err := db.Create(&entity.AccountDeviceBinding{UserID: 1, DeviceID: "Unit-test_ID"}).Error; err != nil {
			t.Fatal(err)
		}
		result, err := service.ListAdminDeviceBindingsWithDB(db, service.AdminDeviceListQuery{Keyword: "TEST_id"}, 1, 10)
		if err != nil || result.Total != 1 {
			t.Fatalf("device total = %d, %v", result.Total, err)
		}
	})
	t.Run("ip-segments", func(t *testing.T) {
		segment := entity.IPSegment{
			BeginIP: 0, EndIP: 1<<32 - 1, BeginText: "0.0.0.0", EndText: "255.255.255.255",
			SampleIP: "192.0.2.1", Source: "standard", ASN: "AS64500", FetchedAt: at,
		}
		if err := db.Create(&segment).Error; err != nil {
			t.Fatal(err)
		}
		list, err := service.ListIPSegmentsWithDB(db, service.IPSegmentListQuery{ASN: segment.ASN}, 1, 20)
		if err != nil || list.Total != 1 || list.Summary.CoveredAddresses != 1<<32 || list.Summary.ASNCount != 1 {
			t.Fatalf("IPv4 summary = %+v, total = %d, %v", list.Summary, list.Total, err)
		}
	})
	t.Run("risk", func(t *testing.T) {
		for _, kind := range []string{"phone", "wechat"} {
			if err := db.Create(&entity.UserBindingRecord{UserID: 1, Kind: kind, Value: "synthetic", ValueHash: kind, State: "released", ReleaseSource: entity.BindingReleaseSourceUserUnbind, ReleasedAt: &at}).Error; err != nil {
				t.Fatal(err)
			}
		}
		if err := db.Model(&entity.RiskRule{}).Where("rule_id IN ?", []string{entity.RiskRuleIDBindingChurn, entity.RiskRuleIDOffhoursActivity}).Update("enabled", true).Error; err != nil {
			t.Fatal(err)
		}
		eval, err := service.EvaluateDebtAlerts(db, at.Add(30*time.Minute))
		if err != nil || eval.Created != 2 {
			t.Fatalf("expected two warnings, got %d, %v", eval.Created, err)
		}
	})
}
