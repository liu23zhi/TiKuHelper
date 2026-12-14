package service

import (
	"errors"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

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
	item, err := createSignedScriptFixture(t, db, owner, CreateUserScriptInput{Name: "self-end", VersionID: version.ID, BaseDomain: "lease.example", BillingMode: entity.ScriptBillingModeActivation, EntitlementID: entitlement.ID})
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

// The paid run and a full ordinary device pool share only the same synthetic
// owner. A matching ID string must never make one lifecycle change the other.
func TestPaidLeaseExpiryKeepsOrdinaryDevicePoolSeparate(t *testing.T) {
	db, owner, admin, version := newManagedScriptFixture(t, 1)
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := db.AutoMigrate(&entity.AccountDeviceBinding{}, &entity.DeviceLifecycleLock{},
		&entity.UserLevel{}, &entity.UserBan{}, &entity.UserDeviceBlock{}, &entity.BlacklistEntry{}); err != nil {
		t.Fatal(err)
	}
	for _, column := range []struct{ name, definition string }{
		{"level_id", "integer NOT NULL DEFAULT 0"},
		{"device_limit_override", "integer NOT NULL DEFAULT -1"},
	} {
		if !db.Migrator().HasColumn(entity.TableNameUser, column.name) {
			if err := db.Exec("ALTER TABLE " + entity.TableNameUser + " ADD COLUMN " + column.name + " " + column.definition).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	level := seedDevicePoolLevel(t, db, 1, 3)
	if err := db.Table(entity.TableNameUser).Where("id = ?", owner.ID).Update("level_id", level).Error; err != nil {
		t.Fatal(err)
	}

	const ordinaryKey, peer = "synthetic-paid-lease-ordinary-key", "127.0.0.1"
	runID, otherRunID := strings.Repeat("3a", 32), strings.Repeat("4b", 32)
	key := entity.AccessToken{UserID: owner.ID, Name: "synthetic ordinary", TokenHash: hashAccessTokenValue(ordinaryKey), Status: "enabled"}
	if err := db.Create(&key).Error; err != nil {
		t.Fatal(err)
	}
	ordinary, err := ResolveDeviceHostAccessToken(db, "Bearer "+ordinaryKey)
	if err != nil {
		t.Fatal(err)
	}
	device, admission, err := AdmitDeviceHost(db, ordinary, runID, "synthetic-browser-instance", peer)
	if err != nil || !admission.Allowed || device != runID {
		t.Fatalf("ordinary admission did not establish the same-text device: %v", err)
	}
	if err := ReportDeviceSessionCount(db, owner.ID, device, 3, time.Now()); err != nil {
		t.Fatal(err)
	}
	bindingSnapshot := func() []entity.AccountDeviceBinding {
		t.Helper()
		var rows []entity.AccountDeviceBinding
		if err := db.Order("id").Find(&rows).Error; err != nil || len(rows) != 1 {
			t.Fatalf("ordinary binding count=%d: %v", len(rows), err)
		}
		if used, err := CountDevices(db, owner.ID); err != nil || used != 3 {
			t.Fatalf("ordinary fixture must occupy all three slots; used=%d: %v", used, err)
		}
		return rows
	}
	bindings := bindingSnapshot()
	if _, err := SetScriptActivationCodePriceWithDB(db, admin.ID, "1"); err != nil {
		t.Fatal(err)
	}
	purchase, err := PurchaseScriptActivationCodeWithDB(db, owner.ID, "synthetic-paid-expiry", syntheticActivationSigningKey)
	if err != nil {
		t.Fatal(err)
	}
	entitlement, err := RedeemScriptActivationCodeWithDB(db, owner.ID, purchase.Code)
	if err != nil {
		t.Fatal(err)
	}
	item, err := createSignedScriptFixture(t, db, owner, CreateUserScriptInput{Name: "paid expiry fixture",
		VersionID: version.ID, BaseDomain: "lease.example", BillingMode: entity.ScriptBillingModeActivation, EntitlementID: entitlement.ID})
	if err != nil {
		t.Fatal(err)
	}
	prepare := func() string {
		t.Helper()
		ticket, err := IssueScriptExchangeTokenWithDB(db, owner, item.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		exchanged, err := ExchangeScriptTokenWithDB(db, item.ShortCode, ticket.Token)
		if err != nil || exchanged.ActivationToken == "" {
			t.Fatalf("fixture exchange did not prepare an activation ticket: %v", err)
		}
		return exchanged.ActivationToken
	}
	// Prepare both through normal issuance/exchange while the run is unused.
	firstTicket, secondTicket := prepare(), prepare()
	financialSnapshot := func() (entity.User, []entity.BillingRecord) {
		t.Helper()
		var user entity.User
		var records []entity.BillingRecord
		if err := db.First(&user, owner.ID).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Order("id").Find(&records).Error; err != nil {
			t.Fatal(err)
		}
		return user, records
	}
	wallet, bills := financialSnapshot()
	grant, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, firstTicket, runID, peer, 0)
	if err != nil {
		t.Fatal(err)
	}
	auth := "Bearer " + grant.Token
	_, live, err := ResolveScriptRunSessionWithDB(db, auth, runID, peer)
	if err != nil || !ScriptRunSessionUsableAt(live, time.Now()) {
		t.Fatalf("first paid lease must be live: %v", err)
	}
	if id, err := ResolveLeasedDiagnosticOwner(db, auth, runID, peer); err != nil || id != owner.ID {
		t.Fatalf("active lease did not resolve its synthetic diagnostic owner: %v", err)
	}
	var consumed entity.ScriptActivationEntitlement
	if err := db.First(&consumed, entitlement.ID).Error; err != nil || consumed.RunConsumedAt == nil ||
		consumed.RunSessionID == nil || *consumed.RunSessionID != live.ID || consumed.ActivationTicketID == nil {
		t.Fatalf("first lease must consume the paid entitlement exactly once: %v", err)
	}
	if retry, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, firstTicket, runID, peer, 0); err != nil ||
		retry.Token != grant.Token || !retry.ExpiresAt.Equal(grant.ExpiresAt) {
		t.Fatalf("legitimate lost-response retry did not preserve the same lease: %v", err)
	}
	if _, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, secondTicket, otherRunID, peer, 0); !errors.Is(err, ErrScriptDeviceBusy) {
		t.Fatalf("a second prepared activation must not preempt a live lease: %v", err)
	}
	if after := bindingSnapshot(); !reflect.DeepEqual(bindings, after) {
		t.Fatal("activation, receipt retry or busy denial touched the ordinary pool")
	}
	t.Log("same-text ordinary binding stays full and unchanged while the one paid lease is active")

	// Age only the fixture's lease timestamps. Keep the heartbeat recent so
	// this is a hard expiry, not a heartbeat timeout or a client-end action.
	expiresAt := time.Now().Add(-time.Minute).Truncate(time.Second)
	heartbeat := expiresAt.Add(-30 * time.Second)
	if err := db.Model(&live).Updates(map[string]any{"activated_at": heartbeat.Add(-time.Minute),
		"last_heartbeat_at": heartbeat, "expires_at": expiresAt}).Error; err != nil {
		t.Fatal(err)
	}
	var aged entity.ScriptRunSession
	if err := db.First(&aged, live.ID).Error; err != nil || ScriptRunSessionUsableAt(aged, time.Now()) {
		t.Fatalf("fixture did not reach hard expiry: %v", err)
	}
	if _, err := ResolveLeasedDiagnosticOwner(db, auth, runID, peer); !errors.Is(err, ErrInvalidAccessTokenAuthorization) {
		t.Fatalf("expired lease authorized diagnostics: %v", err)
	}
	if _, err := HeartbeatScriptRunSessionWithDB(db, item.ShortCode, auth, runID, peer); !errors.Is(err, ErrInvalidAccessTokenAuthorization) {
		t.Fatalf("expired lease was not rejected by heartbeat: %v", err)
	}
	if _, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, secondTicket, otherRunID, peer, 0); !errors.Is(err, ErrScriptActivationRunConsumed) {
		t.Fatalf("hard expiry did not preserve the consumed entitlement for the prepared ticket: %v", err)
	}
	if _, err := IssueScriptExchangeTokenWithDB(db, owner, item.ID, 0); !errors.Is(err, ErrScriptActivationRunConsumed) {
		t.Fatalf("hard expiry did not preserve the consumed entitlement for fresh issuance: %v", err)
	}
	var second entity.ScriptExchangeToken
	if err := db.Where("token_hash = ? AND purpose = ?", hashScriptSecret(secondTicket), "activation").Take(&second).Error; err != nil || second.UsedAt != nil {
		t.Fatalf("rejected second activation must leave its ticket untouched: %v", err)
	}
	var rows []entity.ScriptRunSession
	if err := db.Where("script_id = ?", item.ID).Find(&rows).Error; err != nil ||
		len(rows) != 1 || !reflect.DeepEqual(aged, rows[0]) {
		t.Fatalf("expired lease was modified or a new lease was inserted: rows=%d: %v", len(rows), err)
	}
	var after entity.ScriptActivationEntitlement
	if err := db.First(&after, entitlement.ID).Error; err != nil || !reflect.DeepEqual(consumed, after) {
		t.Fatalf("expiry or rejection changed the entitlement receipt: %v", err)
	}
	if currentUser, currentBills := financialSnapshot(); !reflect.DeepEqual(wallet, currentUser) || !reflect.DeepEqual(bills, currentBills) {
		t.Fatal("lease lifecycle after purchase changed the wallet or billing records")
	}
	if after := bindingSnapshot(); !reflect.DeepEqual(bindings, after) {
		t.Fatal("expiry or rejection touched the ordinary device pool")
	}
	t.Log("hard expiry blocked heartbeat and diagnostics; rejected second and fresh issuances left one expired row and unchanged entitlement, wallet, billing and ordinary slots")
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
