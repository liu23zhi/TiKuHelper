package service

import (
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

func shortUseUpdate(view ScriptShortAuthorizationView, remaining int64) ConfigureScriptShortAuthorizationInput {
	return ConfigureScriptShortAuthorizationInput{
		Enabled: true, Address: view.Address, Revision: view.LinkRevision, ExpectedUsedCount: &view.UsedCount,
		RemainingUses: &remaining, PreserveSchedule: true,
	}
}

func TestScriptShortRemainingBudgetRoundTrip(t *testing.T) {
	for _, test := range []struct {
		name    string
		initial int64
		legacy  bool
	}{
		{"partly used", 3, false}, {"exhausted", 1, false}, {"old exhausted without lookup key", 1, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			db, owner, _, item := shortAuthorizationFixture(t)
			save := func(input ConfigureScriptShortAuthorizationInput) (ScriptShortAuthorizationView, error) {
				return ConfigureScriptShortAuthorizationWithDB(db, owner, item.ID, input)
			}
			original, err := save(ConfigureScriptShortAuthorizationInput{Enabled: true, Address: "muioi.com/spent", DurationMinutes: 5, MaxUses: test.initial})
			if err != nil {
				t.Fatal(err)
			}
			activate := func() {
				t.Helper()
				_, grant, err := IssueScriptShortExchangeTokenWithDB(db, "muioi.com", "/spent")
				if err != nil {
					t.Fatal(err)
				}
				activation, err := ExchangeScriptTokenWithDB(db, grant.ShortCode, grant.Token)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := ActivateScriptRunSessionWithDB(db, grant.ShortCode, activation.ActivationToken, "budget-client"); err != nil {
					t.Fatal(err)
				}
			}
			activate()
			if test.legacy {
				if err := db.Model(&entity.UserScript{}).Where("id = ?", item.ID).UpdateColumn("short_entry_address_key", nil).Error; err != nil {
					t.Fatal(err)
				}
			}
			if _, err = save(shortUseUpdate(original, 3)); !errors.Is(err, ErrScriptAuthorizationConflict) {
				t.Fatalf("stale pre-activation count accepted: %v", err)
			}
			var before entity.UserScript
			if err := db.First(&before, item.ID).Error; err != nil {
				t.Fatal(err)
			}
			if before.ShortEntryUsedAt == nil || before.ShortEntryUsedCount != 1 || !test.legacy && before.ShortEntryAddressKey == nil {
				t.Fatal("last successful activation must retain the current address and count")
			}
			original.UsedCount = 1
			input := shortUseUpdate(original, 3)
			input.Address = " HTTPS://MUIOI.COM.:443/spent "
			next, err := save(input)
			if err != nil {
				t.Fatal(err)
			}
			if next.LinkRevision == original.LinkRevision || next.Status != "active" || next.MaxUses != 4 || next.UsedCount != 1 || next.Address != original.Address ||
				next.Command != original.Command || next.HTACommand != original.HTACommand || !next.ExpiresAt.Equal(*original.ExpiresAt) || !next.UsedAt.Equal(*before.ShortEntryUsedAt) {
				t.Fatal("remaining uses changed the entry, schedule or history")
			}
			if _, err = save(input); !errors.Is(err, ErrScriptAuthorizationConflict) {
				t.Fatalf("stale link revision accepted: %v", err)
			}
			if _, err = save(ConfigureScriptShortAuthorizationInput{Revision: original.LinkRevision, ExpectedUsedCount: &original.UsedCount}); !errors.Is(err, ErrScriptAuthorizationConflict) {
				t.Fatalf("a stale revocation cleared the updated grant: %v", err)
			}
			for range 3 {
				activate()
			}
			if _, _, err := IssueScriptShortExchangeTokenWithDB(db, "muioi.com", "/spent"); !errors.Is(err, ErrScriptShortAuthorizationInactive) {
				t.Fatalf("entry allowed more than three additional uses: %v", err)
			}
			legacy, err := save(ConfigureScriptShortAuthorizationInput{Enabled: true, Address: original.Address, DurationMinutes: 15, MaxUses: 6})
			if err != nil || legacy.UsedCount != 4 || legacy.MaxUses != 6 || legacy.UsedAt == nil {
				t.Fatalf("legacy total reset history: %v", err)
			}
			legacy, err = save(ConfigureScriptShortAuthorizationInput{Enabled: true, Address: original.Address, DurationMinutes: 15})
			if err != nil || legacy.UsedCount != 4 || legacy.MaxUses != 0 || legacy.Status != "active" {
				t.Fatalf("legacy unlimited changed: %v", err)
			}
		})
	}
}

func TestScriptShortRemainingZeroAndUnlimited(t *testing.T) {
	for _, test := range []struct {
		request    string
		used, want int64
		invalid    bool
	}{
		{`{"remainingUses":0,"unlimited":false}`, 0, 0, true},
		{`{"remainingUses":0,"unlimited":false}`, 2, 2, false},
		{`{"remainingUses":0,"unlimited":true}`, 2, 0, false},
		{`{"unlimited":true}`, 0, 0, false},
		{`{"unlimited":false}`, 2, 0, true},
		{`{"remainingUses":-1}`, 2, 0, true},
		{`{"remainingUses":1000001}`, 2, 0, true},
		{`{"remainingUses":1,"maxUses":4}`, 2, 0, true},
		{`{"remainingUses":1,"unlimited":true}`, 2, 0, true},
		{`{"remainingUses":1000000}`, 1, 1000001, false},
		{`{"remainingUses":1}`, math.MaxInt64, 0, true},
	} {
		var input ConfigureScriptShortAuthorizationInput
		if err := json.Unmarshal([]byte(test.request), &input); err != nil {
			t.Fatal(err)
		}
		got, err := shortAuthorizationMaximum(input, test.used)
		if test.invalid && !errors.Is(err, ErrScriptRemainingUsesInvalid) || !test.invalid && (err != nil || got != test.want) {
			t.Fatalf("%s with used=%d got %d %v", test.request, test.used, got, err)
		}
	}
}

func TestScriptShortRemainingPreservesWindowsAndInvalidatesOutstandingTickets(t *testing.T) {
	db, owner, _, item := shortAuthorizationFixture(t)
	save := func(input ConfigureScriptShortAuthorizationInput) (ScriptShortAuthorizationView, error) {
		return ConfigureScriptShortAuthorizationWithDB(db, owner, item.ID, input)
	}
	now := time.Now()
	windows := []ScriptAuthorizationWindow{
		{StartsAt: now.Add(-time.Minute), ExpiresAt: now.Add(time.Minute)},
		{StartsAt: now.Add(time.Hour), ExpiresAt: now.Add(2 * time.Hour)},
	}
	first, err := save(ConfigureScriptShortAuthorizationInput{Enabled: true, Address: "budget.muioi.com", Windows: windows, MaxUses: 3})
	if err != nil {
		t.Fatal(err)
	}
	_, issued, err := IssueScriptShortExchangeTokenWithDB(db, "budget.muioi.com", "/")
	if err != nil {
		t.Fatal(err)
	}
	activation, err := ExchangeScriptTokenWithDB(db, issued.ShortCode, issued.Token)
	if err != nil {
		t.Fatal(err)
	}
	_, pending, err := IssueScriptShortExchangeTokenWithDB(db, "budget.muioi.com", "/")
	if err != nil {
		t.Fatal(err)
	}
	updated, err := save(shortUseUpdate(first, 5))
	if err != nil || !reflect.DeepEqual(updated.Windows, first.Windows) || updated.MaxUses != 5 {
		t.Fatalf("windows changed: %v", err)
	}
	if _, err = ExchangeScriptTokenWithDB(db, pending.ShortCode, pending.Token); !errors.Is(err, ErrScriptTokenInvalid) {
		t.Fatalf("stale exchange ticket survived: %v", err)
	}
	if _, err = ActivateScriptRunSessionWithDB(db, issued.ShortCode, activation.ActivationToken, "old"); !errors.Is(err, ErrScriptTokenInvalid) {
		t.Fatalf("stale activation ticket survived: %v", err)
	}
	input := shortUseUpdate(updated, 5)
	input.DurationMinutes = 60
	if _, err = save(input); !errors.Is(err, ErrScriptAuthorizationWindowInvalid) {
		t.Fatalf("ambiguous schedule override: %v", err)
	}
	input = shortUseUpdate(updated, 0)
	if _, err = save(input); !errors.Is(err, ErrScriptRemainingUsesInvalid) {
		t.Fatalf("unused grant made unlimited: %v", err)
	}
	input.Address = "other.muioi.com"
	if _, err = save(input); !errors.Is(err, ErrScriptAuthorizationConflict) {
		t.Fatalf("new URL silently inherited schedule: %v", err)
	}
}

func TestScriptShortRemainingExpiredRenewalAndRevocation(t *testing.T) {
	db, owner, _, item := shortAuthorizationFixture(t)
	save := func(input ConfigureScriptShortAuthorizationInput) (ScriptShortAuthorizationView, error) {
		return ConfigureScriptShortAuthorizationWithDB(db, owner, item.ID, input)
	}
	view, err := save(ConfigureScriptShortAuthorizationInput{Enabled: true, Address: "muioi.com/renew", DurationMinutes: 10, MaxUses: 1})
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Model(&entity.UserScript{}).Where("id = ?", item.ID).Updates(map[string]any{
		"short_entry_address_key": nil, "short_entry_expires_at": time.Now().Add(-time.Minute), "short_entry_used_count": 1,
	}).Error; err != nil {
		t.Fatal(err)
	}
	view.UsedCount = 1
	input := shortUseUpdate(view, 2)
	if _, err = save(input); !errors.Is(err, ErrScriptAuthorizationExpired) {
		t.Fatalf("implicit renewal of expired grant: %v", err)
	}
	input.PreserveSchedule = false
	input.DurationMinutes = 15
	updated, err := save(input)
	if err != nil || updated.Status != "active" || updated.UsedCount != 1 || updated.MaxUses != 3 || updated.Address != view.Address {
		t.Fatalf("explicit renewal lost count or address: %v", err)
	}
	updated, err = save(shortUseUpdate(updated, 0))
	if err != nil || updated.Status != "exhausted" || updated.Command != "" || updated.MaxUses != 1 {
		t.Fatalf("zero remaining must block starts: %v", err)
	}
	revoked, err := save(ConfigureScriptShortAuthorizationInput{Revision: updated.LinkRevision, ExpectedUsedCount: &updated.UsedCount})
	if err != nil || revoked.Status != "disabled" {
		t.Fatalf("failed to distinguish revocation from exhaustion: %v", err)
	}
	if _, err = save(shortUseUpdate(revoked, 2)); !errors.Is(err, ErrScriptShortAddressInUse) {
		t.Fatalf("revoked URL revived: %v", err)
	}
}

func TestReplenishScriptEntryUsesOnlyRestoresEligibleExhaustedGrants(t *testing.T) {
	db, owner, _, item := shortAuthorizationFixture(t)
	if _, err := ConfigureScriptShortAuthorizationWithDB(db, owner, item.ID, ConfigureScriptShortAuthorizationInput{
		Enabled: true, Address: "quick.muioi.com", DurationMinutes: 30, MaxUses: 1,
	}); err != nil {
		t.Fatal(err)
	}
	var spent entity.UserScript
	if err := db.First(&spent, item.ID).Error; err != nil {
		t.Fatal(err)
	}
	spent.ShortEntryUsedCount, spent.ShortEntryAddressKey = 1, nil
	spent.LauncherUsedCount, spent.LauncherMaxUses = 3, 3
	now := time.Now()
	check := func(script entity.UserScript, full, short bool) {
		t.Helper()
		got, want := map[string]any{}, map[string]any{}
		if full {
			want["launcher_max_uses"] = int64(4)
		}
		if short {
			want["short_entry_max_uses"] = int64(2)
			want["short_entry_address_key"] = shortEntryAddressKey("quick.muioi.com", "")
		}
		err := db.Transaction(func(tx *gorm.DB) error { return replenishScriptEntryUsesInTx(tx, script, got, now) })
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("expected %v, got %v, err=%v", want, got, err)
		}
	}
	check(spent, true, true)
	s := spent
	s.ShortEntryDisabled, s.LauncherDisabled = true, true
	check(s, false, false)
	s = spent
	s.ShortEntryNeedsReplacement, s.LauncherNeedsReplacement = true, true
	check(s, false, false)
	s = spent
	s.ShortEntryExpiresAt, s.LauncherExpiresAt = &now, &now
	check(s, false, false)
	s = spent
	s.ShortEntryMaxUses, s.LauncherMaxUses = 0, 5
	check(s, false, false)
	s = spent
	s.ShortEntryWindows, s.LauncherWindows = "invalid", "invalid"
	check(s, false, false)
	s = spent
	s.ShortEntryWindows, _ = encodeScriptAuthorizationWindows([]ScriptAuthorizationWindow{{StartsAt: now.Add(time.Hour), ExpiresAt: now.Add(2 * time.Hour)}})
	check(s, true, true)
	t.Cleanup(func() { _ = ConfigureSiteHosts(nil) })
	if err := ConfigureSiteHosts([]string{"quick.muioi.com"}); err != nil {
		t.Fatal(err)
	}
	check(spent, true, false)
	if err := ConfigureSiteHosts(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := UpdateScriptDomainSettingsWithDB(db, ScriptDomainSettings{DeniedDomains: []string{"quick.muioi.com"}}); err != nil {
		t.Fatal(err)
	}
	check(spent, true, false)
	if _, err := UpdateScriptDomainSettingsWithDB(db, ScriptDomainSettings{DeniedDomains: []string{"*.muioi.com"}}); err != nil {
		t.Fatal(err)
	}
	check(spent, false, false)
	if _, err := UpdateScriptDomainSettingsWithDB(db, ScriptDomainSettings{DeniedDomains: []string{}}); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&entity.ScriptAddressReservation{}).Where("kind = ?", scriptAddressShort).Update("script_id", blockedScriptAddressOwnerID).Error; err != nil {
		t.Fatal(err)
	}
	check(spent, true, false)
}
