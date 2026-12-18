package service

import (
	"github.com/itihey/tikuAdapter/internal/entity"
	"strings"
	"testing"
	"time"
)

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
