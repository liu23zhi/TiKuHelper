package service

import (
	"errors"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

func TestDeleteScriptLetsReplacementReuseLegacyAddressAndShortEntries(t *testing.T) {
	db, owner, _, original := shortAuthorizationFixture(t)
	shorts := []string{"https://muioi.com/previous-short", "https://muioi.com/current-short"}
	for _, address := range shorts {
		if _, err := ConfigureScriptShortAuthorizationWithDB(db, owner, original.ID, ConfigureScriptShortAuthorizationInput{Enabled: true, Address: address, DurationMinutes: 5}); err != nil {
			t.Fatal(err)
		}
	}
	stale, err := IssuePublicScriptExchangeTokenWithDB(db, original.ShortCode, scriptLauncherCapability(original.UserScript), 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := DeleteUserScriptWithDB(db, owner, original.ID); err != nil {
		t.Fatal(err)
	}
	replacement, err := CreateUserScriptWithDB(db, owner, CreateUserScriptInput{Name: "replacement", VersionID: original.VersionID, BaseDomain: original.BaseDomain})
	if err != nil || replacement.ID == original.ID || replacement.DownloadURL != original.DownloadURL {
		t.Fatalf("deleted legacy long address %q not recycled; got %q: %v", original.DownloadURL, replacement.DownloadURL, err)
	}
	for _, address := range shorts {
		input := ConfigureScriptShortAuthorizationInput{Enabled: true, Address: address, DurationMinutes: 5}
		if _, err := ConfigureScriptShortAuthorizationWithDB(db, owner, replacement.ID, input); err != nil {
			t.Fatalf("deleted script's short address %q not reusable: %v", address, err)
		}
	}
	if _, err := ExchangeScriptTokenWithDB(db, replacement.ShortCode, stale.Token); !errors.Is(err, ErrScriptTokenInvalid) {
		t.Fatalf("replacement accepted deleted script's ticket: %v", err)
	}
	if _, err := IssuePublicScriptExchangeTokenWithDB(db, replacement.ShortCode, scriptLauncherCapability(original.UserScript), 0); !errors.Is(err, ErrScriptNotFound) {
		t.Fatalf("replacement accepted deleted script's launcher header: %v", err)
	}
	if _, err := IssuePublicScriptExchangeTokenWithDB(db, replacement.ShortCode, scriptLauncherCapability(replacement.UserScript), 0); err != nil {
		t.Fatalf("replacement's own launcher header failed: %v", err)
	}
	if err := DeleteUserScriptWithDB(db, owner, original.ID); err != nil {
		t.Fatal(err)
	}
	if err := checkScriptAddressAvailable(db, shorts[1], scriptAddressShort, 0); !errors.Is(err, ErrScriptShortAddressInUse) {
		t.Fatalf("deleting old script again freed replacement's active address: %v", err)
	}
}

func TestDeleteScriptReleasesGeneratedLongAddress(t *testing.T) {
	db, owner, _, replacement := shortAuthorizationFixture(t)
	original, err := CreateUserScriptWithDB(db, owner, CreateUserScriptInput{
		Name: "old generated", VersionID: replacement.VersionID,
		DomainFormat: "muioi.com/*", LauncherOrigin: &ScriptLauncherOrigin{Host: "muioi.com", HTTPS: true},
	})
	if err != nil || original.LauncherLocator == nil {
		t.Fatalf("create generated long launcher: %v", err)
	}
	input := ConfigureScriptShortAuthorizationInput{Enabled: true, Address: original.DownloadURL, DurationMinutes: 5}
	if _, err := ConfigureScriptShortAuthorizationWithDB(db, owner, replacement.ID, input); !errors.Is(err, ErrScriptShortAddressInUse) {
		t.Fatalf("active long address was not reserved: %v", err)
	}
	if err := DeleteUserScriptWithDB(db, owner, original.ID); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := db.Model(&entity.UserScript{}).Where("launcher_locator = ?", *original.LauncherLocator).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("original long address locator still occupies unique index: count=%d, err=%v", count, err)
	}
	if _, err := ConfigureScriptShortAuthorizationWithDB(db, owner, replacement.ID, input); err != nil {
		t.Fatalf("deleted generated long address not reusable as a short entry: %v", err)
	}
}

func TestScriptAddressBackfillReleasesPreUpgradeDeletedScripts(t *testing.T) {
	for _, test := range []struct {
		name                 string
		backfilled, released bool
	}{{"initial", false, false}, {"v1-backfilled", true, false}, {"v1-release-already-completed", true, true}} {
		t.Run(test.name, func(t *testing.T) {
			db, owner, _, original := shortAuthorizationFixture(t)
			const short = "https://muioi.com/old-address"
			input := ConfigureScriptShortAuthorizationInput{Enabled: true, Address: short, DurationMinutes: 5}
			if _, err := ConfigureScriptShortAuthorizationWithDB(db, owner, original.ID, input); err != nil {
				t.Fatal(err)
			}
			const ticketAddress = "https://muioi.com/historical-ticket"
			oldToken := entity.ScriptExchangeToken{ScriptID: original.ID, VersionID: original.VersionID, TokenHash: hashScriptSecret(ticketAddress), LaunchAddress: ticketAddress, AuthorizationKind: "short", ExpiresAt: time.Now().Add(time.Minute)}
			if err := db.Create(&oldToken).Error; err != nil {
				t.Fatal(err)
			}
			if test.backfilled {
				if err := db.Create(&entity.SystemSetting{Key: scriptAddressBackfillKey, Value: "1"}).Error; err != nil {
					t.Fatal(err)
				}
				if err := reserveScriptAddress(db, ticketAddress, scriptAddressShort, original.ID); err != nil {
					t.Fatal(err)
				}
			}
			if test.released {
				if err := db.Create(&entity.SystemSetting{Key: scriptAddressReleaseKey, Value: "1"}).Error; err != nil {
					t.Fatal(err)
				}
			}
			// Simulate a deleted row from before this fix, with its address
			// columns and reservations still intact.
			deleted := time.Now().UTC().Truncate(time.Second)
			if err := db.Model(&original.UserScript).UpdateColumn("deleted_at", deleted).Error; err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := BackfillScriptAddressReservationsWithDB(db); err != nil {
					t.Fatal(err)
				}
			}
			var tombstone entity.UserScript
			if err := db.First(&tombstone, original.ID).Error; err != nil || tombstone.DeletedAt == nil || !tombstone.DeletedAt.Equal(deleted) {
				t.Fatalf("migration must preserve tombstone and deletion timestamp: %v", err)
			}
			replacement, err := CreateUserScriptWithDB(db, owner, CreateUserScriptInput{Name: "replacement", VersionID: original.VersionID, BaseDomain: original.BaseDomain})
			if err != nil || replacement.DownloadURL != original.DownloadURL {
				t.Fatalf("migration did not release legacy long address: %q, %v", replacement.DownloadURL, err)
			}
			for _, address := range []string{short, ticketAddress} {
				input.Address = address
				if _, err := ConfigureScriptShortAuthorizationWithDB(db, owner, replacement.ID, input); err != nil {
					t.Fatalf("migration did not release deleted short address %q: %v", address, err)
				}
			}
		})
	}
}

func TestEscrowShortAddressReleasedOnlyAfterSettlement(t *testing.T) {
	db, owner, item, run, _ := activateEscrowCloseFixture(t)
	const short = "https://lease.example/closing-short"
	input := ConfigureScriptShortAuthorizationInput{Enabled: true, Address: short, DurationMinutes: 5, RequestHost: "lease.example"}
	if _, err := ConfigureScriptShortAuthorizationWithDB(db, owner, item.ID, input); err != nil {
		t.Fatal(err)
	}
	const requestID = "release-address-after-work"
	if err := BeginScriptEscrowWorkWithDB(db, item.ID, requestID, run.ID); err != nil {
		t.Fatal(err)
	}
	result, err := CloseUserScriptWithDB(db, owner, item.ID, run.ID)
	if err != nil || result.Status != ScriptCloseStatusSettling {
		t.Fatalf("expected settling close: %+v, %v", result, err)
	}
	if err := FinalizeClosingScriptEscrowsWithDB(db, 1); err != nil {
		t.Fatal(err)
	}
	if err := checkScriptAddressAvailable(db, short, scriptAddressShort, 0); !errors.Is(err, ErrScriptShortAddressInUse) {
		t.Fatalf("pending work must reserve closing script's address: %v", err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error { return CompleteScriptEscrowWorkInTx(tx, item.ID, requestID) }); err != nil {
		t.Fatal(err)
	}
	if err := FinalizeClosingScriptEscrowsWithDB(db, 1); err != nil {
		t.Fatal(err)
	}
	if err := checkScriptAddressAvailable(db, short, scriptAddressShort, 0); err != nil {
		t.Fatalf("settled escrow deletion did not release short address: %v", err)
	}
	if err := checkScriptAddressAvailable(db, item.DownloadURL, scriptAddressFull, 0); err != nil {
		t.Fatalf("settled escrow deletion did not release long address: %v", err)
	}
}

// A repeated DELETE on a previously retired older row may repair residual
// routing state, but must not refund again or invalidate a live replacement.
func TestDeleteScriptRepairsAnAlreadyDeletedLegacyRow(t *testing.T) {
	db, owner, _, original := shortAuthorizationFixture(t)
	const short = "https://muioi.com/late-old-delete"
	input := ConfigureScriptShortAuthorizationInput{Enabled: true, Address: short, DurationMinutes: 5}
	if _, err := ConfigureScriptShortAuthorizationWithDB(db, owner, original.ID, input); err != nil {
		t.Fatal(err)
	}
	deleted := time.Now().UTC().Truncate(time.Second)
	if err := db.Model(&original.UserScript).UpdateColumn("deleted_at", deleted).Error; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := DeleteUserScriptWithDB(db, owner, original.ID); err != nil {
			t.Fatal(err)
		}
	}
	var tombstone entity.UserScript
	if err := db.First(&tombstone, original.ID).Error; err != nil || tombstone.DeletedAt == nil || !tombstone.DeletedAt.Equal(deleted) {
		t.Fatalf("previous deletion time was not preserved: %+v %v", tombstone.DeletedAt, err)
	}
	var refunds int64
	if err := db.Model(&entity.BillingRecord{}).Where("type = ? AND user_id = ?", "script_refund", owner.ID).Count(&refunds).Error; err != nil || refunds != 0 {
		t.Fatalf("repeat DELETE posted a refund: %d %v", refunds, err)
	}
	replacement, err := CreateUserScriptWithDB(db, owner, CreateUserScriptInput{Name: "new", VersionID: original.VersionID, BaseDomain: original.BaseDomain})
	if err != nil || replacement.DownloadURL != original.DownloadURL {
		t.Fatalf("repeat DELETE did not release the original long address: %q %v", replacement.DownloadURL, err)
	}
	if _, err := ConfigureScriptShortAuthorizationWithDB(db, owner, replacement.ID, input); err != nil {
		t.Fatalf("repeat DELETE did not release %s: %v", short, err)
	}
	t.Log("repeat DELETE removed the stale long/short reservations without a duplicate refund")
}
