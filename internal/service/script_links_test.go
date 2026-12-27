package service

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
)

func TestScriptReissueActiveLegacyLauncherKeepsAuthorization(t *testing.T) {
	db, owner, _, seed := shortAuthorizationFixture(t)
	before, err := ConfigureScriptLauncherAuthorizationWithDB(db, owner, seed.ID, ConfigureScriptShortAuthorizationInput{
		Enabled: true, DurationMinutes: 30, MaxUses: 4,
	})
	if err != nil || before.Status != "active" || !strings.HasPrefix(before.Command, "powershell -EncodedCommand ") || before.HTACommand != "" {
		t.Fatal("expected an active legacy launcher with header authentication", err)
	}
	if err := db.Model(&entity.UserScript{}).Where("id = ?", seed.ID).UpdateColumn("launcher_used_count", 2).Error; err != nil {
		t.Fatal(err)
	}
	after, err := ReplaceScriptLinkWithDB(db, owner, seed.ID, ReplaceScriptLinkInput{Kind: "launcher", Revision: before.LinkRevision})
	if err != nil {
		t.Fatal(err)
	}
	grant := after.LauncherAuthorization
	if grant == nil || grant.Status != "active" || grant.UsedCount != 2 || grant.MaxUses != 4 ||
		grant.ExpiresAt == nil || before.ExpiresAt == nil || !grant.ExpiresAt.Equal(*before.ExpiresAt) {
		t.Fatal("launcher replacement changed the original usage budget or expiry")
	}
	if after.LongAddressID != seed.LongAddressID || grant.Address == before.Address || grant.Address != after.DownloadURL ||
		!strings.HasPrefix(after.Command, "powershell -c ") || !strings.Contains(after.Command, grant.Address) ||
		after.HTACommand != "mshta "+grant.Address+ScriptHTAPayloadSuffix ||
		grant.Command != after.Command || grant.HTACommand != after.HTACommand {
		t.Fatal("replacement must deliver both variants for the new launcher and preserve the read-only status link")
	}
}

func TestScriptUpdateAfterAgreementChangeKeepsHistoryOnly(t *testing.T) {
	db, owner, _, version := newManagedScriptFixture(t, 500)
	const host = "console.example.test"
	origin := "https://" + host
	if _, err := UpdateScriptDomainSettingsWithDB(db, ScriptDomainSettings{ServerAddress: &origin, Domains: []string{}}); err != nil {
		t.Fatal(err)
	}
	seed, err := createSignedScriptFixture(t, db, owner, CreateUserScriptInput{
		Name: "signed", VersionID: version.ID, BillingMode: entity.ScriptBillingModeEscrow,
		LauncherOrigin: &ScriptLauncherOrigin{Host: host, HTTPS: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().Add(-time.Minute).Truncate(time.Second)
	input := ConfigureScriptShortAuthorizationInput{Enabled: true, StartsAt: &start, DurationMinutes: 30, MaxUses: 4}
	if _, err := ConfigureScriptLauncherAuthorizationWithDB(db, owner, seed.ID, input); err != nil {
		t.Fatal(err)
	}
	input.Address, input.RequestHost, input.RequestHTTPS = host+"/fast", host, true
	if _, err := ConfigureScriptShortAuthorizationWithDB(db, owner, seed.ID, input); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&entity.UserScript{}).Where("id = ?", seed.ID).Updates(map[string]any{
		"launcher_used_count": 1, "short_entry_used_count": 2,
	}).Error; err != nil {
		t.Fatal(err)
	}
	before, err := UpdateUserScriptWithDB(db, owner, seed.ID, UpdateUserScriptInput{Name: "current"})
	if err != nil || !before.AgreementSigned || before.LongAddress == "" || before.Command == "" || before.HTACommand == "" {
		t.Fatal("expected both commands and the status link before publication", err)
	}
	original := []*ScriptShortAuthorizationView{before.LauncherAuthorization, before.ShortAuthorization}
	for _, grant := range original {
		if grant == nil || grant.Command == "" || grant.HTACommand == "" || grant.Address == "" || grant.ExpiresAt == nil {
			t.Fatal("valid authorization lost an executable variant")
		}
	}
	next := entity.AgreementRelease{Scope: ClientKindExamClient, DraftID: 2, Version: "v-next", Body: "new fixture terms"}
	if err := db.Create(&next).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&entity.AgreementHead{ID: AgreementHeadID(next.Scope), Scope: next.Scope, ReleaseID: next.ID}).Error; err != nil {
		t.Fatal(err)
	}
	updated, err := UpdateUserScriptWithDB(db, owner, seed.ID, UpdateUserScriptInput{Name: "history"})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := ListUserScriptsWithDB(db, owner, false)
	if err != nil || len(rows) != 1 {
		t.Fatal("expected the historical script in the owner list", err)
	}
	for source, item := range map[string]ScriptListItem{"update": updated, "list": rows[0]} {
		if item.Name != "history" || item.LongAddress != before.LongAddress || item.LinkRevision != before.LinkRevision {
			t.Fatalf("%s lost script metadata or changed the status link", source)
		}
		if item.AgreementSigned || item.Command != "" || item.HTACommand != "" || item.CompatibilityCommand != "" ||
			item.Instruction != "" || item.DownloadURL != "" {
			t.Fatalf("%s returned an obsolete launcher", source)
		}
		for i, grant := range []*ScriptShortAuthorizationView{item.LauncherAuthorization, item.ShortAuthorization} {
			if grant == nil || grant.Status != "active" || grant.UsedCount != int64(i+1) || grant.MaxUses != 4 ||
				grant.StartsAt == nil || !grant.StartsAt.Equal(start) || grant.ExpiresAt == nil || !grant.ExpiresAt.Equal(*original[i].ExpiresAt) {
				t.Fatalf("%s lost authorization history for grant %d", source, i)
			}
			if grant.Command != "" || grant.HTACommand != "" || grant.Address != "" {
				t.Fatalf("%s exposed an obsolete nested launcher for grant %d", source, i)
			}
		}
	}
	status, err := ReadScriptLongAddressWithDB(db, owner, seed.ID, seed.LongAddressID)
	if err != nil || !status.Enabled || status.AuthorizationStatus != "active" || status.ExpiresAt == nil {
		t.Fatal("owner could not read the saved schedule through the original status link", err)
	}
}

func TestScriptLinkUpgradeAndSitePrecedence(t *testing.T) {
	db, owner, admin, seed := shortAuthorizationFixture(t)
	t.Cleanup(func() { _ = ConfigureSiteHosts(nil) })
	origin := "https://tiku.muioi.com"
	if _, err := UpdateScriptDomainSettingsWithDB(db, ScriptDomainSettings{ServerAddress: &origin, Domains: []string{"*.muioi.com", "tiku.muioi.com/*", "tiku.muioi.com:10086/*"}}); err != nil {
		t.Fatal(err)
	}
	grant, e := ConfigureScriptShortAuthorizationWithDB(db, owner, seed.ID, ConfigureScriptShortAuthorizationInput{Enabled: true, Address: "tiku.muioi.com", DurationMinutes: 15, MaxUses: 5})
	if e != nil {
		t.Fatal(e)
	}
	if e = db.Model(&entity.UserScript{}).Where("id = ?", seed.ID).Updates(map[string]any{"short_entry_used_count": 2, "launcher_used_count": 1}).Error; e != nil {
		t.Fatal(e)
	}
	_, ticket, e := IssueScriptShortExchangeTokenWithDB(db, "tiku.muioi.com", "/")
	if e != nil {
		t.Fatal(e)
	}
	if e = PauseLegacyScriptLinks(db); e != nil {
		t.Fatal(e)
	}
	if _, e := ExchangeScriptTokenWithDB(db, ticket.ShortCode, ticket.Token); e == nil {
		t.Fatal("old exchange still valid")
	}
	item, e := loadScriptListItemWithDB(db, seed.ID, owner.ID)
	if e != nil || item.LongAddress != "" || item.Command != "" || item.ShortAuthorization.Command != "" || !item.LongAddressPaused {
		t.Fatal("old links active", e)
	}
	changed, e := ReplaceScriptLinkWithDB(db, owner, seed.ID, ReplaceScriptLinkInput{Kind: "long", Revision: item.LinkRevision})
	if e != nil || !strings.HasPrefix(changed.LongAddress, origin+LongAddressPrefix) || changed.LongAddressID == seed.LongAddressID || !changed.LauncherNeedsReplacement {
		t.Fatal("long URL replacement", e)
	}
	if _, e = ReplaceScriptLinkWithDB(db, owner, seed.ID, ReplaceScriptLinkInput{Kind: "long", Revision: item.LinkRevision}); e == nil {
		t.Error("same revision changed twice")
	}
	if _, e = ReplaceScriptLinkWithDB(db, admin, seed.ID, ReplaceScriptLinkInput{Kind: "short", Revision: changed.LinkRevision}); e == nil {
		t.Error("administrator received another owner's launcher")
	}
	full, e := ReplaceScriptLinkWithDB(db, owner, seed.ID, ReplaceScriptLinkInput{Kind: "launcher", Revision: changed.LinkRevision})
	if e != nil || full.Command == "" || full.LauncherUsedCount != 1 || !full.ShortEntryNeedsReplacement {
		t.Fatal("launcher replacement", e)
	}
	replacement, e := ReplaceScriptLinkWithDB(db, owner, seed.ID, ReplaceScriptLinkInput{Kind: "short", Address: "tiku.muioi.com/path", Revision: full.LinkRevision})
	if e != nil || replacement.ShortEntryUsedCount != 2 || replacement.ShortEntryMaxUses != 5 || !replacement.ShortEntryExpiresAt.Equal(*grant.ExpiresAt) {
		t.Fatal("short authorization changed", e)
	}
	if e = PauseLegacyScriptLinks(db); e != nil {
		t.Fatal(e)
	}
	hosts := []string{"tiku.muioi.com"}
	if n, e := CountSiteConflicts(db, hosts); n != 1 || e != nil {
		t.Fatal(n, e)
	}
	if _, e = UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{SiteHosts: &hosts}); e != nil {
		t.Fatal(e)
	}
	saved, e := loadScriptListItemWithDB(db, seed.ID, owner.ID)
	if e != nil || saved.LongAddress != changed.LongAddress || saved.Command != full.Command || !saved.ShortEntryNeedsReplacement {
		t.Fatal("site priority", e)
	}
	for _, raw := range []string{"tiku.muioi.com", "TIKU.muioi.com.:443/path", "tiku.muioi.com:10086/path"} {
		if _, _, e := validateScriptShortAddressWithDB(db, raw, ""); e == nil {
			t.Fatal("accepted reserved host", raw)
		}
	}
	if _, _, e := validateScriptShortAddressWithDB(db, "other.muioi.com", ""); e != nil {
		t.Fatal(e)
	}
	if _, e := ReadScriptLongAddressWithDB(db, owner, seed.ID, saved.LongAddressID); e != nil {
		t.Fatal(e)
	}
	hosts = []string{}
	if _, e := UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{SiteHosts: &hosts}); e != nil {
		t.Fatal(e)
	}
	if _, _, e := IssueScriptShortExchangeTokenWithDB(db, "tiku.muioi.com", "/path"); e == nil {
		t.Fatal("removing host revived old link")
	}
	if _, e := ReplaceScriptLinkWithDB(db, owner, seed.ID, ReplaceScriptLinkInput{Kind: "short", Revision: saved.LinkRevision, Address: "tiku.muioi.com/path"}); e == nil {
		t.Fatal("reused retired address")
	}
	fresh, e := ReplaceScriptLinkWithDB(db, owner, seed.ID, ReplaceScriptLinkInput{Kind: "short", Revision: saved.LinkRevision})
	if e != nil || fresh.ShortEntryAddress == saved.ShortEntryAddress || fresh.ShortEntryUsedCount != 2 || fresh.ShortEntryExpiresAt.Before(time.Now()) {
		t.Fatal("fresh address failed", e)
	}
}

func TestReservedHostPreservesActiveLeaseOnly(t *testing.T) {
	db, owner, _, seed := shortAuthorizationFixture(t)
	t.Cleanup(func() { _ = ConfigureSiteHosts(nil) })
	_, err := ConfigureScriptShortAuthorizationWithDB(db, owner, seed.ID, ConfigureScriptShortAuthorizationInput{Enabled: true, Address: "live.muioi.com", DurationMinutes: 15, MaxUses: 3})
	if err != nil {
		t.Fatal(err)
	}
	_, token, e := IssueScriptShortExchangeTokenWithDB(db, "live.muioi.com", "/")
	if e != nil {
		t.Fatal(e)
	}
	result, e := ExchangeScriptTokenWithDB(db, token.ShortCode, token.Token)
	if e != nil {
		t.Fatal(e)
	}
	identity := strings.Repeat("a", 64)
	lease, e := ActivateLeasedScriptRunSessionWithDB(db, token.ShortCode, result.ActivationToken, identity, "127.0.0.1", 15)
	if e != nil {
		t.Fatal(e)
	}
	hosts := []string{"live.muioi.com"}
	if _, e = UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{SiteHosts: &hosts}); e != nil {
		t.Fatal(e)
	}
	if _, _, e = IssueScriptShortExchangeTokenWithDB(db, "live.muioi.com", "/"); e == nil {
		t.Fatal("old link can start a session")
	}
	if !ScriptSessionOwnsWebHostWithDB(db, "live.muioi.com", "Bearer "+lease.Token, identity, "127.0.0.1") {
		t.Fatal("original lease lost its origin")
	}
	if ScriptSessionOwnsWebHostWithDB(db, "other.muioi.com", "Bearer "+lease.Token, identity, "127.0.0.1") {
		t.Fatal("wrong host accepted")
	}
	if e := EndScriptRunSessionWithDB(db, seed.ShortCode, "Bearer "+lease.Token, identity, "127.0.0.1", "live.muioi.com"); e != nil {
		t.Fatal("lease cannot end", e)
	}
}

func TestReissueDoesNotRenewExpiredOrRevokedGrants(t *testing.T) {
	db, owner, _, seed := shortAuthorizationFixture(t)
	_, err := ConfigureScriptShortAuthorizationWithDB(db, owner, seed.ID, ConfigureScriptShortAuthorizationInput{Enabled: true, Address: "expired.muioi.com", DurationMinutes: 15, MaxUses: 2})
	if err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(-time.Hour)
	if err := db.Model(&entity.UserScript{}).Where("id = ?", seed.ID).Updates(map[string]any{
		"short_entry_address_key": nil, "launcher_expires_at": until, "launcher_starts_at": until.Add(-time.Hour), "launcher_windows": "",
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := PauseLegacyScriptLinks(db); err != nil {
		t.Fatal(err)
	}
	item, err := loadScriptListItemWithDB(db, seed.ID, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	item, err = ReplaceScriptLinkWithDB(db, owner, seed.ID, ReplaceScriptLinkInput{Kind: "short", Revision: item.LinkRevision, Address: "newaddress.muioi.com"})
	if err != nil || item.ShortEntryAddressKey != nil || item.ShortAuthorization.Status != "disabled" {
		t.Fatal("revoked grant renewed", err)
	}
	item, err = ReplaceScriptLinkWithDB(db, owner, seed.ID, ReplaceScriptLinkInput{Kind: "launcher", Revision: item.LinkRevision})
	if err != nil || item.LauncherAuthorization.Status != "expired" || item.Command != "" {
		t.Fatal("expired command renewed", err)
	}
	if err := releaseScriptAddressesInTx(db, seed.ID); err != nil {
		t.Fatal(err)
	}
	if err := checkScriptAddressAvailable(db, "https://expired.muioi.com", scriptAddressShort, 0); err == nil {
		t.Fatal("retired short URL was recycled")
	}
}

func TestShortReissueOnFallbackConsole(t *testing.T) {
	db, owner, _, version := newManagedScriptFixture(t, 500)
	const host = "console.example:8443"
	origin := "https://" + host
	settings, err := UpdateScriptDomainSettingsWithDB(db, ScriptDomainSettings{ServerAddress: &origin, Domains: []string{}})
	if err != nil || !settings.ShortFallbackAllowed(host) {
		t.Fatal(err)
	}
	script, err := createSignedScriptFixture(t, db, owner, CreateUserScriptInput{Name: "fallback", VersionID: version.ID, BillingMode: entity.ScriptBillingModeEscrow, LauncherOrigin: &ScriptLauncherOrigin{Host: host, HTTPS: true}})
	if err != nil {
		t.Fatal(err)
	}
	old, err := ConfigureScriptShortAuthorizationWithDB(db, owner, script.ID, ConfigureScriptShortAuthorizationInput{Enabled: true, Address: host + "/old", RequestHost: host, RequestHTTPS: true, DurationMinutes: 12})
	if err != nil {
		t.Fatal(err)
	}
	if err = PauseLegacyScriptLinks(db); err != nil {
		t.Fatal(err)
	}
	item, err := loadScriptListItemWithDB(db, script.ID, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	input := ReplaceScriptLinkInput{Kind: "short", Revision: item.LinkRevision, RequestHost: host, RequestHTTPS: true}
	for _, invalid := range []string{"console.example/*", "other.example:8443/*", "*.example", "console.example:8443/nested/*"} {
		input.DomainFormat = invalid
		if _, err := ReplaceScriptLinkWithDB(db, owner, script.ID, input); err == nil {
			t.Fatalf("foreign fallback %q accepted", invalid)
		}
	}
	input.DomainFormat = host + "/*"
	input.RequestHTTPS = false
	if _, err := ReplaceScriptLinkWithDB(db, owner, script.ID, input); err == nil {
		t.Fatal("insecure fallback accepted")
	}
	input.RequestHTTPS = true
	for _, format := range []string{host + "/*", ""} {
		input.DomainFormat = format
		after, err := ReplaceScriptLinkWithDB(db, owner, script.ID, input)
		if err != nil || !strings.HasPrefix(after.ShortEntryAddress, origin+"/s-") || !after.ShortEntryExpiresAt.Equal(*old.ExpiresAt) {
			t.Fatal("failed to replace on own host", err)
		}
		input.Revision = after.LinkRevision
	}
}

func TestReservedLauncherRootPreservesLeaseAndIndependentShortEntry(t *testing.T) {
	db, owner, _, version := newManagedScriptFixture(t, 500)
	t.Cleanup(func() { _ = ConfigureSiteHosts(nil) })
	if _, err := UpdateScriptDomainSettingsWithDB(db, ScriptDomainSettings{Domains: []string{"*.lease.example"}}); err != nil {
		t.Fatal(err)
	}
	item, err := createSignedScriptFixture(t, db, owner, CreateUserScriptInput{Name: "full lease", VersionID: version.ID, BillingMode: entity.ScriptBillingModeEscrow, LauncherOrigin: &ScriptLauncherOrigin{Host: "site.example", HTTPS: true}, DomainFormat: "*.lease.example"})
	if err != nil {
		t.Fatal(err)
	}
	root, err := url.Parse(item.DownloadURL)
	if err != nil || root.Host == "" {
		t.Fatal("missing launcher")
	}
	grant, err := IssuePublicScriptExchangeTokenByLocatorWithDB(db, root.Host, "/", 0)
	if err != nil {
		t.Fatal(err)
	}
	exchange, err := ExchangeScriptTokenWithDB(db, item.ShortCode, grant.Token)
	if err != nil {
		t.Fatal(err)
	}
	const ip = "127.0.0.1"
	id := strings.Repeat("a", 64)
	activate := func() (ScriptRunSessionGrant, error) {
		return ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, exchange.ActivationToken, id, ip, 10)
	}
	lease, err := activate()
	if err != nil {
		t.Fatal(err)
	}
	hosts := []string{root.Host}
	if _, err = UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{SiteHosts: &hosts}); err != nil {
		t.Fatal(err)
	}
	if replay, err := activate(); err != nil || replay.Token != lease.Token {
		t.Fatal("lost activation response cannot be retried", err)
	}
	if _, err = HeartbeatScriptRunSessionWithDB(db, item.ShortCode, "Bearer "+lease.Token, id, ip); err != nil {
		t.Fatal(err)
	}
	if _, err := IssuePublicScriptExchangeTokenByLocatorWithDB(db, root.Host, "/", 0); err == nil {
		t.Fatal("reserved launcher still routable")
	}
	if err = EndScriptRunSessionWithDB(db, item.ShortCode, "Bearer "+lease.Token, id, ip, root.Host); err != nil {
		t.Fatal(err)
	}
	if _, err = ConfigureScriptShortAuthorizationWithDB(db, owner, item.ID, ConfigureScriptShortAuthorizationInput{Enabled: true, Address: "short.lease.example", DurationMinutes: 15}); err != nil {
		t.Fatal(err)
	}
	_, short, err := IssueScriptShortExchangeTokenWithDB(db, "short.lease.example", "/")
	if err != nil {
		t.Fatal("independent short host blocked", err)
	}
	if _, err = ExchangeScriptTokenWithDB(db, short.ShortCode, short.Token); err != nil {
		t.Fatal("independent ticket lost", err)
	}
}
