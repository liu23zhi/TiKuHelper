package tikuindex

import (
	"errors"
	"net"
	"net/url"
	"os"
	"strings"
	"testing"

	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry/dbqueue"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func fixtureLoopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || (ip != nil && ip.IsLoopback())
}

func openCaptureFixture(t *testing.T, dialect gorm.Dialector, prepared bool) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(dialect, &gorm.Config{PrepareStmt: prepared, Logger: logger.Discard})
	if err != nil {
		t.Fatal("unable to open isolated capture fixture")
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal("unable to open isolated capture fixture pool")
	}
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	return db
}

func captureFixtureDDL(t *testing.T, db *gorm.DB, statements ...string) {
	t.Helper()
	for _, stmt := range statements {
		if err := db.Exec(stmt).Error; err != nil {
			t.Fatal("isolated capture fixture SQL failed", err)
		}
	}
}

func captureFixtureTables(t *testing.T, db *gorm.DB) {
	t.Helper()
	captureFixtureDDL(t, db,
		"CREATE TABLE tiku (id BIGINT PRIMARY KEY, question TEXT, deleted_at TIMESTAMP NULL)",
		"CREATE TABLE tiku_answer_evidence (id BIGINT PRIMARY KEY, question TEXT)")
	if err := db.AutoMigrate(&entity.SystemSetting{}); err != nil {
		t.Fatal(err)
	}
}

func TestMySQLFamilyProvisionWithBinaryLogs(t *testing.T) {
	for _, env := range []string{"TIKU_TEST_INDEX_MARIADB_DSN", "TIKU_TEST_INDEX_MYSQL_DSN"} {
		t.Run(env, func(t *testing.T) {
			raw := os.Getenv(env)
			if raw == "" {
				t.Skip("isolated MySQL-family fixture not configured")
			}
			adminConfig, err := mysqldriver.ParseDSN(raw)
			if err != nil {
				t.Fatal("invalid isolated MySQL-family fixture")
			}
			host, _, err := net.SplitHostPort(adminConfig.Addr)
			if err != nil || adminConfig.Net != "tcp" || !fixtureLoopback(host) {
				t.Fatal("isolated MySQL-family fixture must use loopback")
			}
			open := func(config *mysqldriver.Config, prepared bool) *gorm.DB {
				local := config.Clone()
				local.ParseTime = true
				return openCaptureFixture(t, mysql.New(mysql.Config{DSN: local.FormatDSN(), DisableWithReturning: true}), prepared)
			}
			root := open(adminConfig, false)
			var settings struct {
				Binlog, Trust bool
				Version       string
			}
			if err := root.Raw("SELECT @@log_bin AS binlog, @@log_bin_trust_function_creators AS trust, VERSION() AS version").Scan(&settings).Error; err != nil ||
				!settings.Binlog || settings.Trust {
				t.Fatal("fixture requires binary logging and untrusted trigger creators", err)
			}
			t.Log(settings.Version)
			suffix := strings.ReplaceAll(uuid.NewString()[:13], "-", "")
			database, username := "tiku_index_runtime_"+suffix, "tiku_runtime_"+suffix
			identity := mysqlIdentifier(username) + "@'%'"
			dbScope := mysqlIdentifier(database)
			const password = "fixture-password-for-outbox-test"
			captureFixtureDDL(t, root, "CREATE DATABASE "+dbScope, "CREATE USER "+identity+" IDENTIFIED BY '"+password+"'")
			t.Cleanup(func() {
				root.Exec("DROP DATABASE " + dbScope)
				root.Exec("DROP USER " + identity)
			})
			captureFixtureDDL(t, root, "GRANT CREATE, SELECT, INSERT, UPDATE, DELETE ON "+dbScope+".* TO "+identity)
			adminConfig.DBName = database
			admin := open(adminConfig, false)
			appConfig := adminConfig.Clone()
			appConfig.User, appConfig.Passwd = username, password
			app := open(appConfig, true)
			// The registry wraps a prepared-statement pool in production.
			managed := dbqueue.Wrap(app.ConnPool, dbqueue.NewScheduler(1))
			app.ConnPool, app.Config.ConnPool, app.Statement.ConnPool = managed, managed, managed
			captureFixtureTables(t, app)
			if n, err := ProvisionMySQLTriggers(app, root); n || !errors.Is(err, errProvisionTarget) {
				t.Fatal("wrong selected database was accepted", n, err)
			}
			if n, err := ProvisionMySQLTriggers(app, admin); n || !errors.Is(err, errDefinerGrants) {
				t.Fatal("unusable definer was accepted", n, err)
			}
			var n int64
			if err := app.Model(&entity.SystemSetting{}).Where(map[string]any{"key": pendingRebuild}).Count(&n).Error; err != nil || n != 0 {
				t.Fatal("rejected admin provisioning must not mutate state", n, err)
			}
			captureFixtureDDL(t, root,
				"GRANT TRIGGER ON "+dbScope+".tiku TO "+identity,
				"GRANT TRIGGER ON "+dbScope+".tiku_answer_evidence TO "+identity)
			// Reconnect so newly granted privileges are visible to the app.
			pool, _ := app.DB()
			pool.SetMaxIdleConns(0)
			worker := index{db: app}
			if err := worker.checkCapture(); err == nil || !strings.Contains(err.Error(), "1419") {
				t.Fatal("expected scoped binlog restriction", err)
			}
			if markerValue(t, app) == "" {
				t.Fatal("runtime did not retain pending repair on 1419")
			}
			if created, err := ProvisionMySQLTriggers(app, admin); !created || err != nil {
				t.Fatal("admin provisioning failed", created, err)
			}
			if created, err := ProvisionMySQLTriggers(app, admin); created || err != nil {
				t.Fatal("admin provisioning did not converge", created, err)
			}
			var definers []string
			if err := app.Raw("SELECT definer FROM information_schema.triggers WHERE trigger_schema=database()").Scan(&definers).Error; err != nil || len(definers) != 6 {
				t.Fatal("wrong trigger count", len(definers), err)
			}
			for _, definer := range definers {
				if definer != username+"@%" {
					t.Fatal("unexpected trigger definer", definer)
				}
			}
			for _, table := range []string{"tiku", "tiku_answer_evidence"} {
				captureFixtureDDL(t, app, "INSERT INTO "+table+" (id,question) VALUES (1,'fixture')",
					"UPDATE "+table+" SET question='updated' WHERE id=1", "DELETE FROM "+table+" WHERE id=1")
			}
			if err := app.Model(&change{}).Count(&n).Error; err != nil || n != 6 {
				t.Fatal("application changes were not captured", n, err)
			}
		})
	}
}

func TestPostgresKeepsExistingCaptureFunctionOwner(t *testing.T) {
	raw := os.Getenv("TIKU_TEST_INDEX_POSTGRES_DSN")
	if raw == "" {
		t.Skip("isolated PostgreSQL fixture not configured")
	}
	base, err := url.Parse(raw)
	if err != nil || !fixtureLoopback(base.Hostname()) {
		t.Fatal("isolated PostgreSQL fixture must use loopback")
	}
	root := openCaptureFixture(t, postgres.Open(base.String()), false)
	suffix := strings.ReplaceAll(uuid.NewString()[:13], "-", "")
	namespace, username := "tiku_index_runtime_"+suffix, "tiku_runtime_"+suffix
	const password = "fixture-password-for-outbox-test"
	captureFixtureDDL(t, root, "CREATE ROLE "+username+" LOGIN PASSWORD '"+password+"'",
		"CREATE SCHEMA "+namespace+" AUTHORIZATION "+username)
	t.Cleanup(func() {
		root.Exec("DROP SCHEMA " + namespace + " CASCADE")
		root.Exec("DROP ROLE " + username)
	})
	q := base.Query()
	q.Set("search_path", namespace)
	base.RawQuery = q.Encode()
	admin := openCaptureFixture(t, postgres.Open(base.String()), false)
	adminAccount := base.User.Username()
	base.User = url.UserPassword(username, password)
	app := openCaptureFixture(t, postgres.Open(base.String()), false)

	captureFixtureTables(t, app)
	if created, err := InstallOutbox(app); !created || err != nil {
		t.Fatal("initial PostgreSQL trigger installation", created, err)
	}
	if adminAccount != "postgres" {
		t.Fatal("isolated PostgreSQL fixture expects postgres administrator")
	}
	captureFixtureDDL(t, admin, "ALTER FUNCTION tiku_es_capture() OWNER TO postgres")
	var original int64
	if err := app.Raw("SELECT 'tiku_es_capture()'::regprocedure::oid").Scan(&original).Error; err != nil {
		t.Fatal(err)
	}
	if created, err := InstallOutbox(app); created || err != nil {
		t.Fatal("healthy PostgreSQL check should not require function ownership", created, err)
	}
	captureFixtureDDL(t, app, "DROP TRIGGER tiku_es_tiku_update ON tiku")
	if created, err := InstallOutbox(app); !created || err != nil {
		t.Fatal("repair when app only owns trigger tables", created, err)
	}
	var current int64
	if err := app.Raw("SELECT 'tiku_es_capture()'::regprocedure::oid").Scan(&current).Error; err != nil || current != original {
		t.Fatal("capture function was replaced", current, original, err)
	}
	captureFixtureDDL(t, app, "ALTER TABLE tiku DISABLE TRIGGER tiku_es_tiku_update")
	if created, err := InstallOutbox(app); created || !errors.Is(err, errOutboxConflict) {
		t.Fatal("disabled canonical trigger must fail closed", created, err)
	}
}
