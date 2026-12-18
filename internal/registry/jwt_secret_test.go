package registry

import (
	"maps"
	"path/filepath"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/pkg/util"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestSystemManagedSigningKeyLifecycle(t *testing.T) {
	d := signingTestDB(t)
	old := "synthetic-legacy-key-for-upgrade-tests-only"
	t.Setenv("JWT_SECRET", old)
	if e := saveSigningKey(d, JWTSecretSettingKey, old); e != nil {
		t.Fatal(e)
	}
	util.ConfigureJWT(old)
	oldToken := util.GenerateJwt(1)
	now := time.Now()
	util.ConfigureBrowserKeys(old, old, "", now)
	cookie, _ := util.NewWebAgreementBrowserCookie(now)
	if e := InitializeSigningKeys(d); e != nil {
		t.Fatal(e)
	}
	if _, e := util.ParseJwtWithClaims(oldToken); e == nil {
		t.Fatal("old login accepted")
	}
	if digest, _ := util.WebAgreementBrowserProof(cookie, now.Add(time.Second)); digest == "" {
		t.Fatal("lost consent cookie")
	}
	current, _ := readSigningSetting(d, JWTSecretSettingKey)
	activation, _ := readSigningSetting(d, ActivationSigningKey)
	if current == old || activation == current || !generatedKeyOK(current) || !generatedKeyOK(activation) {
		t.Fatal("no independent keys")
	}
	token := util.GenerateJwt(1)
	if e := InitializeSigningKeys(d); e != nil {
		t.Fatal(e)
	}
	if _, e := util.ParseJwtWithClaims(token); e != nil {
		t.Fatal("restart rotated key")
	}
	if e := RotateJWT(d); e != nil {
		t.Fatal(e)
	}
	if _, e := util.ParseJwtWithClaims(token); e == nil {
		t.Fatal("token survived rotation")
	}
	if next, _ := readSigningSetting(d, ActivationSigningKey); next != activation {
		t.Error("receipt key changed")
	}
	if e := saveSigningKey(d, JWTSecretSettingKey, "corrupted"); e != nil {
		t.Fatal(e)
	}
	if InitializeSigningKeys(d) == nil {
		t.Error("silent reinitialization")
	}
}

func signingTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(util.SQLiteConcurrentDSN(filepath.Join(t.TempDir(), "signing.db"))), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	if err := db.AutoMigrate(&entity.SystemSetting{}); err != nil {
		t.Fatal(err)
	}
	return db
}

func signingSnapshot(t *testing.T, db *gorm.DB) map[string]string {
	t.Helper()
	var rows []entity.SystemSetting
	if err := db.Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	result := make(map[string]string, len(rows))
	for _, row := range rows {
		result[row.Key] = row.Value
	}
	return result
}

func TestSigningCorruptionPreservesExistingMaterial(t *testing.T) {
	for _, tc := range []struct{ name, key, value string }{
		{"missing marker", signingGeneration, ""},
		{"numeric marker", signingGeneration, "123"},
		{"broken marker", signingGeneration, "unknown"},
		{"missing login", JWTSecretSettingKey, ""},
		{"missing receipt", ActivationSigningKey, ""},
		{"broken browser", webBrowserKey, "broken"},
		{"invalid migration time", signingMigratedAt, "-1"},
		{"invalid legacy", legacySigningKey, "broken"},
		{"shared key", ActivationSigningKey, "same-as-login"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := signingTestDB(t)
			if err := saveSigningKey(db, JWTSecretSettingKey, "legacy-synthetic-test-key-before-v2-12345678"); err != nil {
				t.Fatal(err)
			}
			if err := InitializeSigningKeys(db); err != nil {
				t.Fatal(err)
			}
			token := util.GenerateJwt(7)
			now := time.Now()
			cookie, err := util.NewWebAgreementBrowserCookie(now)
			if err != nil {
				t.Fatal(err)
			}
			if tc.value == "" {
				if err := db.Where(map[string]any{"key": tc.key}).Delete(&entity.SystemSetting{}).Error; err != nil {
					t.Fatal(err)
				}
			} else {
				value := tc.value
				if value == "same-as-login" {
					value = signingSnapshot(t, db)[JWTSecretSettingKey]
				}
				if err := saveSigningKey(db, tc.key, value); err != nil {
					t.Fatal(err)
				}
			}
			before := signingSnapshot(t, db)
			for _, operation := range []func(*gorm.DB) error{InitializeSigningKeys, RotateJWT} {
				if err := operation(db); err == nil {
					t.Fatal("accepted damaged v2 signing state")
				}
				if !maps.Equal(before, signingSnapshot(t, db)) {
					t.Fatal("persisted key material changed")
				}
				if _, err := util.ParseJwtWithClaims(token); err != nil {
					t.Fatal("published a new signing key on failure")
				}
				if digest, _ := util.WebAgreementBrowserProof(cookie, now); digest == "" {
					t.Fatal("browser key changed on failure")
				}
			}
		})
	}
}

// Exercise the database claim without the same-process mutex. The cross-process
// boundary must protect the active keyset even for fresh simultaneous starts.
func TestConcurrentSigningKeyClaim(t *testing.T) {
	checkConcurrentSigningClaim(t, signingTestDB(t))
}

func TestMariaDBConcurrentSigningKeyClaim(t *testing.T) {
	db := mysqlTestFreshDB(t)
	mustAutoMigrate(t, db, &entity.SystemSetting{})
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(8)
	checkConcurrentSigningClaim(t, db)
}

func checkConcurrentSigningClaim(t *testing.T, db *gorm.DB) {
	t.Helper()
	const legacy = "legacy-synthetic-concurrent-only-key-246813579"
	if err := saveSigningKey(db, JWTSecretSettingKey, legacy); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	type result struct {
		values map[string]string
		err    error
	}
	results := make(chan result, 6)
	for i := 0; i < cap(results); i++ {
		go func() {
			<-start
			var res result
			res.values, _, res.err = initializeSigningState(db)
			results <- res
		}()
	}
	close(start)
	var first map[string]string
	for i := 0; i < cap(results); i++ {
		result := <-results
		if result.err != nil {
			t.Error(result.err)
			continue
		}
		if first == nil {
			first = result.values
		}
		if !maps.Equal(result.values, first) || result.values[legacySigningKey] != legacy {
			t.Error("concurrent initialization changed existing keys")
		}
	}
	if first == nil || signingSnapshot(t, db)[signingGeneration] != "ready" {
		t.Fatal("missing completed signing state")
	}
}

func TestSigningCreationRollsBackOnWriteFailure(t *testing.T) {
	db := signingTestDB(t)
	const legacy = "synthetic-only-legacy-key-before-migration"
	if err := saveSigningKey(db, JWTSecretSettingKey, legacy); err != nil {
		t.Fatal(err)
	}
	before := signingSnapshot(t, db)
	if err := db.Exec("CREATE TRIGGER stop_activation BEFORE INSERT ON system_settings WHEN NEW.key = 'activation_signing_key' BEGIN SELECT RAISE(ABORT,'injected rollback'); END").Error; err != nil {
		t.Fatal(err)
	}
	if InitializeSigningKeys(db) == nil || !maps.Equal(before, signingSnapshot(t, db)) {
		t.Fatal("incomplete keyset was persisted")
	}
	if err := db.Exec("DROP TRIGGER stop_activation").Error; err != nil {
		t.Fatal(err)
	}
	if err := InitializeSigningKeys(db); err != nil {
		t.Fatal(err)
	}
	if signingSnapshot(t, db)[legacySigningKey] != legacy {
		t.Fatal("legacy key lost after retry")
	}
}
