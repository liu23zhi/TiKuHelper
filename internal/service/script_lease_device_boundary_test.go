package service

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
)

func TestScriptLeaseKeepsOrdinaryDevicePoolSeparate(t *testing.T) {
	db, script := newScriptLeaseFixture(t)
	if err := db.AutoMigrate(&entity.AccountDeviceBinding{}, &entity.DeviceLifecycleLock{},
		&entity.UserLevel{}, &entity.UserBan{}, &entity.UserDeviceBlock{}, &entity.BlacklistEntry{}); err != nil {
		t.Fatal(err)
	}
	for _, schema := range []struct{ column, ddl string }{
		{"level_id", "ADD COLUMN level_id integer NOT NULL DEFAULT 0"},
		{"device_limit_override", "ADD COLUMN device_limit_override integer NOT NULL DEFAULT -1"},
	} {
		if !db.Migrator().HasColumn(entity.TableNameUser, schema.column) {
			if err := db.Exec("ALTER TABLE " + entity.TableNameUser + " " + schema.ddl).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	levelID := seedDevicePoolLevel(t, db, 1, 3)
	if err := db.Table(entity.TableNameUser).Where("id = ?", script.UserID).Update("level_id", levelID).Error; err != nil {
		t.Fatal(err)
	}
	const accountKey = "synthetic-ordinary-device-boundary-test"
	const ticket = "synthetic-lease-device-boundary-test"
	const ip = "127.0.0.1"
	identity := strings.Repeat("a1", 32)
	token := entity.AccessToken{UserID: script.UserID, Name: "fixture", TokenHash: hashAccessTokenValue(accountKey), Status: "enabled"}
	if err := db.Create(&token).Error; err != nil {
		t.Fatal(err)
	}
	ordinary, err := ResolveDeviceHostAccessToken(db, "Bearer "+accountKey)
	if err != nil {
		t.Fatalf("ordinary credential did not resolve: %v", err)
	}
	// Compatibility permits opaque device IDs, so exercise identical text as
	// the worst case rather than treating differing encodings as isolation.
	device, decision, err := AdmitDeviceHost(db, ordinary, identity, "fixture-ordinary-instance", ip)
	if err != nil || !decision.Allowed || device != identity {
		t.Fatalf("ordinary admission fixture failed: allowed=%t, error=%v", decision.Allowed, err)
	}
	if err := ReportDeviceSessionCount(db, script.UserID, device, 3, time.Now()); err != nil {
		t.Fatal(err)
	}
	var before []entity.AccountDeviceBinding
	if err := db.Order("id").Find(&before).Error; err != nil || len(before) != 1 {
		t.Fatalf("expected exactly one preexisting binding: rows=%d, error=%v", len(before), err)
	}
	if used, err := CountDevices(db, script.UserID); err != nil || used != 3 {
		t.Fatalf("ordinary fixture must start full: used=%d, error=%v", used, err)
	}
	insertLeaseTicket(t, db, script, ticket)
	if _, err := ActivateLeasedScriptRunSessionWithDB(db, script.ShortCode, ticket,
		"56f61fe0-ad53-439b-81e5-3545ff2eb210", ip, 0); !errors.Is(err, ErrScriptRunIdentityRequired) {
		t.Fatalf("ordinary UUID must not be accepted as script identity: %v", err)
	}
	grant, err := ActivateLeasedScriptRunSessionWithDB(db, script.ShortCode, ticket, identity, ip, 0)
	if err != nil {
		t.Fatalf("ordinary slot and same-text binding must not consume the scoped script lease: %v", err)
	}
	scriptBearer := "Bearer " + grant.Token
	if owner, err := ResolveLeasedDiagnosticOwner(db, scriptBearer, identity, ip); err != nil || owner != script.UserID {
		t.Fatalf("lease did not resolve its own diagnostic principal: owner=%d, error=%v", owner, err)
	}
	if _, err := ResolveLeasedDiagnosticOwner(db, "Bearer "+accountKey, identity, ip); !errors.Is(err, ErrInvalidAccessTokenAuthorization) {
		t.Fatalf("ordinary credential authorized script diagnostics: %v", err)
	}
	if _, err := ResolveDeviceHostAccessToken(db, scriptBearer); !errors.Is(err, ErrInvalidAccessTokenAuthorization) {
		t.Fatalf("script session credential authorized ordinary host access: %v", err)
	}
	scriptAuth, _, err := ResolveScriptRunSessionWithDB(db, scriptBearer, identity, ip)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := AdmitDeviceHost(db, scriptAuth, device, "fixture-script-instance", ip); !errors.Is(err, ErrInvalidAccessTokenAuthorization) {
		t.Fatalf("script-scope access context authorized ordinary host admission: %v", err)
	}
	var after []entity.AccountDeviceBinding
	if err := db.Order("id").Find(&after).Error; err != nil || !reflect.DeepEqual(before, after) {
		t.Fatalf("script lifecycle changed ordinary binding rows: before=%d, after=%d, error=%v", len(before), len(after), err)
	}
	if used, err := CountDevices(db, script.UserID); err != nil || used != 3 {
		t.Fatalf("script lifecycle changed ordinary slot usage: used=%d, error=%v", used, err)
	}
}
