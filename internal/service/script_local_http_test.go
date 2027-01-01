package service

import (
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
)

func TestPrivateScriptHostRecognition(t *testing.T) {
	for _, host := range []string{"localhost", "localhost:8680", "app.localhost:8060", "127.0.0.1:8060", "127.8.9.10", "[::1]:8680", "10.0.0.8:8060", "172.16.4.9:8680", "192.168.1.8:8060", "[fd00::8]:8680", "[fe80::1]:8680"} {
		if !IsPrivateScriptHost(host) {
			t.Errorf("expected local/private host %q", host)
		}
	}
	for _, host := range []string{"", "console.test:8680", "8.8.8.8:8060", "192.168.1.8.example.com", "localhost.example.com", "127.0.0.1.example.com", "[2001:db8::1]:8680"} {
		if IsPrivateScriptHost(host) {
			t.Errorf("public or malformed host %q must not be treated as local/private", host)
		}
	}
	for address, want := range map[string]bool{
		"https://console.test/uuid":     true,
		"http://127.0.0.1:8060/uuid":    true,
		"http://localhost:8680/uuid":    true,
		"http://192.168.1.8:8680/uuid":  true,
		"http://console.test:8060/uuid": false,
		"http://8.8.8.8/uuid":           false,
		"http://user@127.0.0.1/uuid":    false,
		"ftp://127.0.0.1/uuid":          false,
	} {
		if got := ScriptLauncherAddressAllowed(address); got != want {
			t.Errorf("ScriptLauncherAddressAllowed(%q) = %t, want %t", address, got, want)
		}
	}
}

func TestLocalHTTPLauncherAutomaticGenerationAndLeaseLifecycle(t *testing.T) {
	for _, host := range []string{"127.0.0.1:8060", "localhost:8680", "192.168.1.8:8680", "[fd00::8]:8060"} {
		t.Run(host, func(t *testing.T) {
			db, owner, _, version := newManagedScriptFixture(t, 200)
			item, err := createSignedScriptFixture(t, db, owner, CreateUserScriptInput{
				Name: "local http", VersionID: version.ID, BillingMode: entity.ScriptBillingModeEscrow,
				LauncherOrigin: &ScriptLauncherOrigin{Host: host, HTTPS: false},
			})
			if err != nil {
				t.Fatalf("create local HTTP script: %v", err)
			}
			if item.Scheme != "http" || !strings.HasPrefix(item.DownloadURL, "http://"+host+"/") || item.LauncherLocator == nil {
				t.Fatalf("created local script not HTTP/locator based: scheme=%q url=%q", item.Scheme, item.DownloadURL)
			}
			if item.Commands == nil || !strings.Contains(item.Command, "--entry 'http://"+host+"/") || !strings.Contains(item.Command, "TikuBootstrap") || item.CompatibilityCommand != "" || item.HTACommand != "" {
				t.Fatalf("local script commands missing v2 HTTP launcher: command=%q compatibility=%q", item.Command, item.CompatibilityCommand)
			}
		})
	}
}

func TestLocalHTTPLauncherCompletesExchangeLeaseAndEnd(t *testing.T) {
	const host = "127.0.0.1:8060"
	db, owner, _, version := newManagedScriptFixture(t, 200)
	item, err := createSignedScriptFixture(t, db, owner, CreateUserScriptInput{
		Name: "local lease", VersionID: version.ID, BillingMode: entity.ScriptBillingModeEscrow,
		LauncherOrigin: &ScriptLauncherOrigin{Host: host, HTTPS: false},
	})
	if err != nil {
		t.Fatal(err)
	}
	address, err := url.Parse(item.DownloadURL)
	if err != nil || address.Scheme != "http" || address.Host != host {
		t.Fatalf("unexpected local launcher address %q: %v", item.DownloadURL, err)
	}
	preview, err := PublicScriptStartAddressWithDB(db, host, address.Path, "")
	if err != nil || preview != item.DownloadURL {
		t.Fatalf("GET preview = %q, %v; want %q", preview, err, item.DownloadURL)
	}
	inspection, err := InspectOwnedScriptAddressWithDB(db, owner.ID, item.DownloadURL)
	if err != nil || inspection.Status != "active" || inspection.Occupancy != "free" {
		t.Fatalf("owned inspection rejected local HTTP launcher: %+v, %v", inspection, err)
	}
	if addressWithCapability, err := PublicScriptStartAddressWithDB(db, host, address.Path, scriptLauncherCapability(item.UserScript)); err != nil || addressWithCapability != item.DownloadURL {
		t.Fatalf("capability preview = %q, %v; want %q", addressWithCapability, err, item.DownloadURL)
	}
	grant, err := IssuePublicScriptExchangeTokenByLocatorWithDB(db, host, address.Path, 0)
	if err != nil {
		t.Fatalf("issue local exchange token: %v", err)
	}
	exchanged, err := ExchangeScriptTokenWithDB(db, grant.ShortCode, grant.Token)
	if err != nil {
		t.Fatalf("exchange local ticket: %v", err)
	}
	if exchanged.LaunchOrigin != "http://"+host || exchanged.CommandURL != item.DownloadURL || exchanged.ActivationToken == "" {
		t.Fatalf("unexpected local exchange result: %+v", exchanged)
	}
	if loader := BuildManagedScriptTextLoader("http://"+host+"/api/script-command/"+item.ShortCode+"/exchange-script", "X-Script-Token", exchanged.ActivationToken); loader == "" || !strings.Contains(loader, "http://"+host+"/") {
		t.Fatalf("managed loader rejected local HTTP exchange URL: %q", loader)
	}
	identity := strings.Repeat("a", 64)
	clientIP := "192.168.1.20"
	session, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, exchanged.ActivationToken, identity, clientIP, 0)
	if err != nil || session.Token == "" {
		t.Fatalf("activate local lease: %v (%+v)", err, session)
	}
	if _, err := HeartbeatScriptRunSessionWithDB(db, item.ShortCode, "Bearer "+session.Token, identity, clientIP); err != nil {
		t.Fatalf("heartbeat local lease: %v", err)
	}
	if err := EndScriptRunSessionWithDB(db, item.ShortCode, "Bearer "+session.Token, identity, clientIP, host, "http"); err != nil {
		t.Fatalf("end local HTTP lease: %v", err)
	}
	view, err := ConfigureScriptLauncherAuthorizationWithDB(db, owner, item.ID, ConfigureScriptShortAuthorizationInput{Enabled: true, DurationMinutes: 15, MaxUses: 2})
	if err != nil {
		t.Fatalf("reconfigure local HTTP launcher: %v", err)
	}
	if view.Status != "active" || !strings.HasPrefix(view.Address, "http://"+host+"/") || view.Commands == nil || !strings.Contains(view.Command, "--entry 'http://"+host+"/") {
		t.Fatalf("reconfigured local launcher lost HTTP scheme: %+v", view)
	}
}

func TestPublicHTTPLauncherRemainsRejected(t *testing.T) {
	for _, host := range []string{"console.test:8680", "8.8.8.8:8680", "localhost.example.com:8680"} {
		t.Run(host, func(t *testing.T) {
			db, owner, _, version := newManagedScriptFixture(t, 200)
			_, err := createSignedScriptFixture(t, db, owner, CreateUserScriptInput{
				Name: "public http", VersionID: version.ID, BillingMode: entity.ScriptBillingModeEscrow,
				LauncherOrigin: &ScriptLauncherOrigin{Host: host, HTTPS: false},
			})
			if !errors.Is(err, ErrScriptLauncherHTTPSRequired) {
				t.Errorf("public HTTP host %q: got %v, want ErrScriptLauncherHTTPSRequired", host, err)
			}
		})
	}
}
