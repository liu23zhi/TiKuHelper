package registry

import (
	"github.com/google/uuid"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"net/url"
	"os"
	"strings"
	"testing"
)

// Run inside a new disposable schema so this test can exercise real DDL
// without dropping or writing into a caller's existing tables.
func usePostgresTestSchema(t *testing.T) {
	t.Helper()
	raw := os.Getenv("TIKU_TEST_POSTGRES_DSN")
	if raw == "" {
		t.Skip("TIKU_TEST_POSTGRES_DSN is unset")
	}
	u, e := url.Parse(raw)
	if e != nil || !strings.HasPrefix(u.Scheme, "postgres") {
		t.Fatal("invalid PostgreSQL test URL")
	}
	root, e := gorm.Open(newPostgresDialector(raw), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if e != nil {
		t.Fatal("cannot connect to test server")
	}
	base, _ := root.DB()
	t.Cleanup(func() { _ = base.Close() })
	sc := "test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if e = root.Exec("CREATE SCHEMA " + sc).Error; e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if err := root.Exec("DROP SCHEMA " + sc + " CASCADE").Error; err != nil {
			t.Error(err)
		}
	})
	q := u.Query()
	q.Set("search_path", sc)
	u.RawQuery = q.Encode()
	t.Setenv("SQL_DSN", u.String())
	t.Setenv("TIKU_APP_MODE", "production")
}

func TestPostgresBootstrapAndLogin(t *testing.T) {
	usePostgresTestSchema(t)
	for i := 0; i < 2; i++ {
		resetRegistryDBState(t)
		c, e := ConfigWithError()
		if e != nil {
			t.Fatal(e)
		}
		d, e := RegisterDBWithError(c)
		if e != nil || d == nil {
			t.Fatal("bootstrap failed", e)
		}
		var user entity.User
		if e := d.First(&user, 1).Error; e != nil || user.Role != "admin" || StorageStatusForDB(d).Driver != "postgres" {
			t.Fatal("missing admin", e)
		}
		if _, e := service.IssueUserLoginJWTWithDB(d, &user, "127.0.0.1", ""); e != nil {
			t.Fatal(e)
		}
		if _, e := service.GetSystemSettingDetailWithDB(d); e != nil {
			t.Fatal(e)
		}
		if i == 0 {
			next := entity.User{Username: "unprivileged_pg_test", Password: "fixture", Nickname: "测试"}
			if e := d.Create(&next).Error; e != nil || next.ID != 2 {
				t.Fatalf("bootstrap next id=%d, want 2: %v", next.ID, e)
			}
			// The migration tool preserves an allocated high-water mark even
			// when the rows with higher user IDs have since been removed.
			if e := d.Exec("SELECT setval(pg_get_serial_sequence('users','id'),101,false)").Error; e != nil {
				t.Fatal(e)
			}
		} else {
			next := entity.User{Username: "after_migration", Password: "fixture"}
			if e := d.Create(&next).Error; e != nil || next.ID != 101 {
				t.Fatalf("migrated next id=%d, want 101: %v", next.ID, e)
			}
		}
		if e := CloseDB(); e != nil {
			t.Error(e)
		}
		resetRegistryDBState(t)
	}
}

// A minimal database for migration tests that must start before full bootstrap.
func newPostgresMigrationTestDB(t *testing.T, models ...any) *gorm.DB {
	t.Helper()
	usePostgresTestSchema(t)
	db, err := gorm.Open(newPostgresDialector(os.Getenv("SQL_DSN")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	if err := db.AutoMigrate(models...); err != nil {
		t.Fatal(err)
	}
	return db
}
