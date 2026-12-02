package service

import (
	"errors"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
)

func TestEndingPurchasedLeaseDoesNotRestoreEntitlement(t *testing.T) {
	db, owner, admin, version := newManagedScriptFixture(t, 1)
	if _, err := SetScriptActivationCodePriceWithDB(db, admin.ID, "1"); err != nil {
		t.Fatal(err)
	}
	purchase, err := PurchaseScriptActivationCodeWithDB(db, owner.ID, "fixture-end", []byte(strings.Repeat("s", 32)))
	if err != nil {
		t.Fatal(err)
	}
	entitlement, err := RedeemScriptActivationCodeWithDB(db, owner.ID, purchase.Code)
	if err != nil {
		t.Fatal(err)
	}
	item, err := CreateUserScriptWithDB(db, owner, CreateUserScriptInput{Name: "self-end", VersionID: version.ID, BaseDomain: "lease.example", BillingMode: entity.ScriptBillingModeActivation, EntitlementID: entitlement.ID})
	if err != nil {
		t.Fatal(err)
	}
	ticket, err := IssueScriptExchangeTokenWithDB(db, owner, item.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	x, err := ExchangeScriptTokenWithDB(db, item.ShortCode, ticket.Token)
	if err != nil {
		t.Fatal(err)
	}
	origin, err := url.Parse(x.LaunchOrigin)
	if err != nil {
		t.Fatal(err)
	}
	identity := strings.Repeat("ab", 32)
	g, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, x.ActivationToken, identity, "127.0.0.1", 0)
	if err != nil {
		t.Fatal(err)
	}
	var before, after entity.ScriptActivationEntitlement
	if err := db.First(&before, entitlement.ID).Error; err != nil {
		t.Fatal(err)
	}
	var userBefore, userAfter entity.User
	if err := db.First(&userBefore, owner.ID).Error; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := EndScriptRunSessionWithDB(db, item.ShortCode, "Bearer "+g.Token, identity, "127.0.0.1", origin.Host); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := IssueScriptExchangeTokenWithDB(db, owner, item.ID, 0); !errors.Is(err, ErrScriptActivationRunConsumed) {
		t.Fatalf("new ticket after self-end: %v", err)
	}
	insertLeaseTicket(t, db, item, "different-synthetic-activation")
	if _, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, "different-synthetic-activation", strings.Repeat("cd", 32), "127.0.0.1", 0); !errors.Is(err, ErrScriptActivationRunConsumed) {
		t.Fatalf("different prepared ticket after end: %v", err)
	}
	if err := db.First(&after, entitlement.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.First(&userAfter, owner.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) || !reflect.DeepEqual(userBefore, userAfter) {
		t.Fatal("end modified entitlement or wallet")
	}
}

func TestOldLeaseWithoutEndOriginTimesOutNormally(t *testing.T) {
	db, item := newScriptLeaseFixture(t)
	insertLeaseTicket(t, db, item, "historical-end-fixture")
	id := strings.Repeat("ab", 32)
	const ip = "127.0.0.1"
	g, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, "historical-end-fixture", id, ip, 0)
	if err != nil {
		t.Fatal(err)
	}
	// The historical-format input ticket was created without a trusted pin;
	// activation today must not infer one from current script metadata.
	var historical entity.ScriptRunSession
	if err := db.Where("script_id = ?", item.ID).Take(&historical).Error; err != nil {
		t.Fatal(err)
	}
	if historical.EndOriginHash != "" {
		t.Fatal("activation invented provenance for an old ticket")
	}
	u, err := url.Parse(ScriptCommandOrigin(item.UserScript))
	if err != nil {
		t.Fatal(err)
	}
	if err := EndScriptRunSessionWithDB(db, item.ShortCode, "Bearer "+g.Token, id, ip, u.Host); !errors.Is(err, ErrScriptTokenInvalid) {
		t.Fatalf("unscoped historical lease end = %v", err)
	}
	if _, err := HeartbeatScriptRunSessionWithDB(db, item.ShortCode, "Bearer "+g.Token, id, ip); err != nil {
		t.Fatal("end modified unscoped historical lease")
	}
}

func TestLeaseEndOriginRemainsBoundToIssuedTicketAfterDomainChange(t *testing.T) {
	db, item := newScriptLeaseFixture(t)
	var owner entity.User
	if err := db.First(&owner, item.UserID).Error; err != nil {
		t.Fatal(err)
	}
	grant, err := IssueScriptExchangeTokenWithDB(db, owner, item.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	issued, err := ExchangeScriptTokenWithDB(db, item.ShortCode, grant.Token)
	if err != nil {
		t.Fatal(err)
	}
	original, err := url.Parse(issued.LaunchOrigin)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&entity.UserScript{}).Where("id = ?", item.ID).UpdateColumn("base_domain", "rotated.lease.example").Error; err != nil {
		t.Fatal(err)
	}
	item.BaseDomain = "rotated.lease.example"
	rotated, err := url.Parse(ScriptCommandOrigin(item.UserScript))
	if err != nil || rotated.Host == original.Host {
		t.Fatal("fixture did not rotate origin")
	}
	id := strings.Repeat("cd", 32)
	run, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, issued.ActivationToken, id, "127.0.0.1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := EndScriptRunSessionWithDB(db, item.ShortCode, "Bearer "+run.Token, id, "127.0.0.1", rotated.Host); !errors.Is(got, ErrScriptTokenInvalid) {
		t.Fatalf("rotated, never-issued origin could retire a live lease: %v", got)
	}
	if err := EndScriptRunSessionWithDB(db, item.ShortCode, "Bearer "+run.Token, id, "127.0.0.1", original.Host); err != nil {
		t.Fatalf("issued origin failed: %v", err)
	}
}
