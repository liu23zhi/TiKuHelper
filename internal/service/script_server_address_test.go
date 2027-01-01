package service

import (
	"errors"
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

func TestScriptServerAddressExistingSettings(t *testing.T) {
	db := newScriptTestDB(t)
	stored := entity.SystemSetting{Key: ScriptDomainSettingsKey, Value: `{
		"serverAddress":"http://192.168.1.8:8680/",
		"domains":["*.issuer.test"],"shortDomains":["short.test:9443/*"],
		"allowHtaHttp":true
	}`}
	if err := db.Create(&stored).Error; err != nil {
		t.Fatal(err)
	}
	settings, err := GetScriptDomainSettingsWithDB(db)
	if err != nil || settings.ServerAddress == nil || *settings.ServerAddress != "http://192.168.1.8:8680" ||
		!reflect.DeepEqual(settings.issuerPolicy().Domains, []string{"*.issuer.test"}) ||
		!reflect.DeepEqual(settings.Domains, []string{"short.test:9443/*"}) || settings.HTAHTTPAllowed() {
		t.Fatalf("existing server address or policy not restored (HTA HTTP must remain disabled): %+v %v", settings, err)
	}
	updated, err := scriptDeniedSettings(t, db, `{"domains":["next.test/*"]}`)
	if err != nil {
		t.Fatal(err)
	}
	settings.Domains = []string{"next.test/*"}
	if !reflect.DeepEqual(settings, updated) {
		t.Fatal("legacy client changed settings outside of the short templates")
	}
}

func TestScriptServerAddressOptionalOnFirstSave(t *testing.T) {
	db := newScriptTestDB(t)
	if err := db.Create(&entity.SystemSetting{Key: ScriptDomainSettingsKey, Value: `{"domains":["issuer.test/*"]}`}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := scriptDeniedSettings(t, db, `{"serverAddress":"","domains":["short.test/*"],"allowFullNeverExpire":false}`); err != nil {
		t.Fatal(err)
	}
	saved, err := GetScriptDomainSettingsWithDB(db)
	if err != nil || saved.ServerAddress == nil || *saved.ServerAddress != "" || *saved.AllowFullNeverExpire ||
		!reflect.DeepEqual(saved.issuerPolicy().Domains, []string{"issuer.test/*"}) ||
		!reflect.DeepEqual(saved.Domains, []string{"short.test/*"}) {
		t.Fatalf("empty server address blocked or changed a separate policy: %+v %v", saved, err)
	}
}

func TestScriptServerAddressSettingsIndependence(t *testing.T) {
	db := newScriptTestDB(t)
	stored := entity.SystemSetting{Key: ScriptDomainSettingsKey, Value: `{"domains":["*.short.test"],"deniedDomains":["blocked.test"],"allowFullNeverExpire":false,"allowShortNeverExpire":true}`}
	if err := db.Create(&stored).Error; err != nil {
		t.Fatal(err)
	}
	old, err := GetScriptDomainSettingsWithDB(db)
	if err != nil || old.ServerAddress == nil || *old.ServerAddress != "" {
		t.Fatalf("unconfigured server address: %+v %v", old, err)
	}
	next, err := scriptDeniedSettings(t, db, `{"serverAddress":"Example.test:8443/"}`)
	if err != nil || next.ServerAddress == nil || *next.ServerAddress != "https://example.test:8443" {
		t.Fatalf("address: %+v %v", next, err)
	}
	old.ServerAddress = next.ServerAddress
	old.issuerDomains = old.Domains
	if !reflect.DeepEqual(next, old) {
		t.Fatalf("server update replaced other settings")
	}
	next, err = scriptDeniedSettings(t, db, `{"domains":["short.test:10086/*"]}`)
	if err != nil || next.ServerAddress == nil || *next.ServerAddress != *old.ServerAddress || len(next.Formats()) != 1 || next.Formats()[0].Host != "short.test:10086" {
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
	if err != nil || read.ServerAddress == nil || *read.ServerAddress != "" || len(read.Formats()) != 1 {
		t.Fatal("malformed stored origin escaped or prevented repair")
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
		if err != nil || len(list) != 1 || list[0].Command != script.Command || list[0].DownloadURL != script.DownloadURL {
			t.Fatalf("issued command or download URL changed: %v", err)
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

func TestScriptServerAddressSettingsConcurrentShortTemplateEdit(t *testing.T) {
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
	if err != nil || cfg.ServerAddress == nil || *cfg.ServerAddress != "https://192.0.2.9" ||
		!reflect.DeepEqual(cfg.Domains, []string{"second.test/*"}) || *cfg.AllowFullNeverExpire || len(cfg.issuerPolicy().Domains) != 0 {
		t.Fatalf("lost concurrent update: %+v %v", cfg, err)
	}
}
