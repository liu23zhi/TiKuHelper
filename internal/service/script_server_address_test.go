package service

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

func TestScriptServerAddressIsOneOrigin(t *testing.T) {
	for raw, want := range map[string]string{
		"":                           "",
		"  HOST.Example.:00443/ ":    "https://host.example",
		"HTTPS://EXAMPLE.test:8443/": "https://example.test:8443",
		"localhost:8060":             "https://localhost:8060",
		"192.0.2.36:9443":            "https://192.0.2.36:9443",
		"127.0.0.1":                  "https://127.0.0.1",
		"[::1]:8060":                 "https://[::1]:8060",
		"https://[2001:0db8::7]/":    "https://[2001:db8::7]",
		"[::ffff:192.0.2.19]:10086":  "https://192.0.2.19:10086",
		"http://127.0.0.1:8060":      "http://127.0.0.1:8060",
		" HTTP://LOCALHOST.:00080/ ": "http://localhost",
		"http://app.localhost:8080":  "http://app.localhost:8080",
		"http://127.1.2.3":           "http://127.1.2.3",
		"http://10.0.0.8:443":        "http://10.0.0.8:443",
		"http://172.16.0.1:8680":     "http://172.16.0.1:8680",
		"http://172.31.255.254":      "http://172.31.255.254",
		"http://192.168.0.1:080/":    "http://192.168.0.1",
		"http://169.254.1.2":         "http://169.254.1.2",
		"http://[::1]:8060":          "http://[::1]:8060",
		"http://[fd00:0::7]:80":      "http://[fd00::7]",
		"http://[fe80::1]:8680/":     "http://[fe80::1]:8680",
		"http://[::ffff:10.0.0.8]":   "http://10.0.0.8",
		"https://127.0.0.1:80":       "https://127.0.0.1:80",
	} {
		if got, err := normalizeScriptServerAddress(raw); err != nil || got != want {
			t.Errorf("normalize %q = %q, %v, want %q", raw, got, err, want)
		}
	}
	for _, bad := range []string{"http://site.test", "ftp://site.test", "//site.test", "https://", "site.test/path", "site.test//", "site.test/*", "*.test", "https://user@site.test", "a.test?a=b", "site.test#", "[::]", "0.0.0.0", "::1", "[site.test]", "[127.0.0.1]", "site.test:", "site.test:0", "site.test:65536", "a b", "a.test\nb.test", "site.test%2F", "010.1.2.3", "192.168.1", "1.2.3.500", "0xc0000201", "3232235777", "[fe80::1%25eth0]"} {
		if got, err := normalizeScriptServerAddress(bad); !errors.Is(err, ErrScriptServerAddressInvalid) || got != "" {
			t.Errorf("invalid %q returned %q %v", bad, got, err)
		}
	}
}

func TestScriptServerAddressHTTPRequiresLocalHost(t *testing.T) {
	for _, host := range []string{
		"localhost.example.test", "local", "192.168.0.1.example.test", "10.0.0.1@example.test",
		"example.test@127.0.0.1", "127.0.0.1?url=x", "127.0.0.1#fragment", "127.0.0.1/path",
		"8.8.8.8", "172.15.255.255", "172.32.0.1", "192.169.1.2", "[2001:db8::1]",
		"[::ffff:192.0.2.1]", "[::]", "0.0.0.0", "127.1", "0177.0.0.1", "0x7f000001",
		"127.0.0.1:0", "[::1]:65536", "[::1.]", "[fe80::1%25eth0]", "127.0.0.1//",
	} {
		if got, err := normalizeScriptServerAddress("http://" + host); !errors.Is(err, ErrScriptServerAddressInvalid) || got != "" {
			t.Errorf("invalid HTTP host %q returned %q %v", host, got, err)
		}
	}
}

func TestScriptServerAddressSettingsIndependence(t *testing.T) {
	db := newScriptTestDB(t)
	stored := entity.SystemSetting{Key: ScriptDomainSettingsKey, Value: `{"domains":["*.short.test"],"deniedDomains":["blocked.test"],"allowFullNeverExpire":false,"allowShortNeverExpire":true}`}
	if err := db.Create(&stored).Error; err != nil {
		t.Fatal(err)
	}
	old, err := GetScriptDomainSettingsWithDB(db)
	if err != nil || old.ServerAddress == nil || *old.ServerAddress != "" || old.LongAddress(7, "0123456789abcdef0123456789abcdef") != "" {
		t.Fatalf("unconfigured API address: %+v %v", old, err)
	}
	next, err := scriptDeniedSettings(t, db, `{"serverAddress":"Example.test:8443/"}`)
	if err != nil || next.LongAddress(7, "0123456789abcdef0123456789abcdef") != "https://example.test:8443/api/script-long-addresses/7/0123456789abcdef0123456789abcdef" || next.LongAddress(0, "0123456789abcdef0123456789abcdef") != "" || ScriptLongAddressPath(-2, "") != "" {
		t.Fatalf("address: %+v %v", next, err)
	}
	old.ServerAddress = next.ServerAddress
	old.issuerDomains = old.Domains
	if !reflect.DeepEqual(next, old) {
		t.Fatalf("server update replaced other settings")
	}
	next, err = scriptDeniedSettings(t, db, `{"domains":["short.test:10086/*"]}`)
	if err != nil || next.LongAddress(7, "0123456789abcdef0123456789abcdef") != old.LongAddress(7, "0123456789abcdef0123456789abcdef") || len(next.Formats()) != 1 || next.Formats()[0].Host != "short.test:10086" {
		t.Fatalf("partial template update lost field: %v", err)
	}
	for _, body := range []string{`{"serverAddress":"   ","domains":[]}`, `{"serverAddress":"https://unrelated.test/not-an-origin","domains":[]}`, `{"serverAddress":"new.test","domains":["bad"]}`} {
		if _, err := scriptDeniedSettings(t, db, body); err == nil {
			t.Errorf("invalid batch accepted: %s", body)
		}
		read, err := GetScriptDomainSettingsWithDB(db)
		if err != nil || !reflect.DeepEqual(read, next) {
			t.Fatalf("invalid update changed settings: %v", err)
		}
	}
	if err := db.Model(&entity.SystemSetting{}).Where("key = ?", ScriptDomainSettingsKey).Update("value", `{"serverAddress":"bad/with/path","domains":["ok.example/*"]}`).Error; err != nil {
		t.Fatal(err)
	}
	read, err := GetScriptDomainSettingsWithDB(db)
	if err != nil || read.LongAddress(7, "0123456789abcdef0123456789abcdef") != "" || len(read.Formats()) != 1 {
		t.Fatal("malformed stored origin escaped or prevented repair")
	}
}

func TestScriptLongAddressDisplayFollowsSettingsWithoutChangingOwnership(t *testing.T) {
	db, owner, admin, seed := shortAuthorizationFixture(t)
	if seed.LongAddress != "" {
		t.Fatal("unconfigured UI must not guess an origin")
	}
	before := seed.UserScript
	for _, origin := range []string{"https://api.example.test", "https://[2001:db8::5]:8080", "https://192.0.2.10", "http://127.0.0.1:8060", "http://192.168.1.8:8680", "http://[fd00::1]:443"} {
		_, err := UpdateScriptDomainSettingsWithDB(db, ScriptDomainSettings{ServerAddress: &origin})
		if err != nil {
			t.Fatal(err)
		}
		raw := origin + fmt.Sprintf("/api/script-long-addresses/%d/%s", seed.ID, seed.LongAddressID)
		if _, err := InspectOwnedScriptAddressWithDB(db, owner.ID, raw); err != nil {
			t.Fatalf("cannot inspect configured URL on %s: %v", origin, err)
		}
		for _, user := range []entity.User{owner, admin} {
			list, err := ListUserScriptsWithDB(db, user, true)
			if err != nil || len(list) != 1 || list[0].LongAddress != raw {
				t.Fatalf("long address for %s: rows=%d, err=%v", origin, len(list), err)
			}
			if user.ID != owner.ID && (list[0].Command != "" || list[0].DownloadURL != "" || list[0].LauncherAuthorization != nil) {
				t.Fatal("status link exposed privileged fields")
			}
			if list[0].LauncherLocator != nil && strings.Contains(raw, *list[0].LauncherLocator) {
				t.Fatal("launcher identifier disclosed in API path")
			}
		}
		item, err := loadScriptListItemWithDB(db, seed.ID, owner.ID)
		if err != nil || item.LongAddress != raw {
			t.Fatalf("idempotent replay did not follow display configuration: %v", err)
		}
		var saved entity.UserScript
		if err := db.First(&saved, seed.ID).Error; err != nil || saved.BaseDomain != before.BaseDomain || saved.LauncherGeneration != before.LauncherGeneration || saved.ShortEntryAddress != before.ShortEntryAddress {
			t.Fatalf("display-only update changed a script: %v", err)
		}
	}
}

func TestScriptShortAddressSettingsNeverChangeIssuedOrigins(t *testing.T) {
	db, owner, _, script := shortAuthorizationFixture(t)
	previous, err := GetScriptDomainSettingsWithDB(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := previous.validateLauncherDomain(script.UserScript); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		`{"serverAddress":"https://api.example.test","domains":["s.example.test:1234/*"]}`,
		`{"domains":[]}`,
		`{"serverAddress":"[2001:db8::1]:8443","domains":["*.short.example.test"]}`,
		`{"domains":["s.example.test:1234/*"]}`,
	} {
		updated, err := scriptDeniedSettings(t, db, body)
		if err != nil {
			t.Fatal(err)
		}
		stored, err := GetScriptDomainSettingsWithDB(db)
		if err != nil || !reflect.DeepEqual(stored, updated) {
			t.Fatalf("round trip: %v", err)
		}
		if !reflect.DeepEqual(previous.Domains, stored.issuerPolicy().Domains) || stored.validateLauncherDomain(script.UserScript) != nil {
			t.Fatal("short template changed authority for an existing script")
		}
		if len(updated.Domains) > 0 && strings.Contains(updated.Domains[0], ":1234") {
			if _, _, err := validateScriptShortAddressWithDB(db, "s.example.test:1234/example", "console.test"); err != nil {
				t.Fatal(err)
			}
			if _, _, err := validateScriptShortAddressWithDB(db, "s.example.test/example", "console.test"); err == nil {
				t.Fatal("short entry ignored the port")
			}
		}
		list, err := ListUserScriptsWithDB(db, owner, false)
		if err != nil || len(list) != 1 || list[0].LongAddress != stored.LongAddress(script.ID, script.LongAddressID) || list[0].DownloadURL != script.DownloadURL {
			t.Fatalf("display/existing address changed: %v", err)
		}
	}
	if _, err := scriptDeniedSettings(t, db, `{"deniedDomains":["*.muioi.com"]}`); err != nil {
		t.Fatal(err)
	}
	settings, err := GetScriptDomainSettingsWithDB(db)
	if err != nil || !errors.Is(settings.validateLauncherDomain(script.UserScript), ErrScriptDomainDenied) {
		t.Fatal("the shared deny rule must still take precedence")
	}
}

func TestScriptLongAddressSettingsConcurrentShortTemplateEdit(t *testing.T) {
	db := newScriptTestDB(t)
	server := "https://first.test"
	if _, err := UpdateScriptDomainSettingsWithDB(db, ScriptDomainSettings{ServerAddress: &server, Domains: []string{"short.test/*"}}); err != nil {
		t.Fatal(err)
	}
	const callback = "test:change_short_template_while_saving_origin"
	if err := db.Callback().Update().Before("gorm:begin_transaction").Register(callback, func(statement *gorm.DB) {
		if statement.Statement.Table != entity.TableNameSystemSetting {
			return
		}
		if err := db.Callback().Update().Remove(callback); err != nil {
			t.Fatal(err)
		}
		block := false
		if _, err := UpdateScriptDomainSettingsWithDB(db, ScriptDomainSettings{Domains: []string{"second.test/*"}, AllowFullNeverExpire: &block}); err != nil {
			t.Fatal(err)
		}
	}); err != nil {
		t.Fatal(err)
	}
	newAddress := "192.0.2.9:443"
	cfg, err := UpdateScriptDomainSettingsWithDB(db, ScriptDomainSettings{ServerAddress: &newAddress})
	if err != nil || cfg.LongAddress(2, "0123456789abcdef0123456789abcdef") != "https://192.0.2.9/api/script-long-addresses/2/0123456789abcdef0123456789abcdef" ||
		!reflect.DeepEqual(cfg.Domains, []string{"second.test/*"}) || *cfg.AllowFullNeverExpire || len(cfg.issuerPolicy().Domains) != 0 {
		t.Fatalf("lost concurrent update: %+v %v", cfg, err)
	}
}
