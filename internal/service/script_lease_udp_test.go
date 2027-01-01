package service

import (
	"context"
	"errors"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
)

func TestScriptLeaseUDPEndReleasesImmediatelyAndPreservesSecurityBoundaries(t *testing.T) {
	db, item := newScriptLeaseFixture(t)
	idA, idB := strings.Repeat("aa", 32), strings.Repeat("bb", 32)
	const ip = "127.0.0.1"
	insertLeaseTicket(t, db, item, "udp-ticket-a")
	insertLeaseTicket(t, db, item, "udp-ticket-b")

	first, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, "udp-ticket-a", idA, ip, 0)
	if err != nil {
		t.Fatalf("activate first: %v", err)
	}
	now := time.Now()
	raw := BuildScriptLeaseEndUDPPacket(item.ShortCode, first.Token, idA, now)
	if strings.Contains(raw, first.Token) || strings.Contains(raw, idA) {
		t.Fatalf("UDP packet leaked raw secret: %s", raw)
	}

	// Reject malformed / stale / future / wrong-code / wrong-proof / wrong-IP packets without touching the live lease.
	badPackets := []struct {
		name string
		raw  string
		ip   string
	}{
		{"wrong magic", "BAD1 " + item.ShortCode + " " + now.UTC().Format(scriptLeaseEndUDPTimeLayout) + " " + hashScriptSecret(first.Token) + " " + strings.Repeat("0", 64), ip},
		{"stale timestamp", BuildScriptLeaseEndUDPPacket(item.ShortCode, first.Token, idA, now.Add(-3*time.Minute)), ip},
		{"future timestamp", BuildScriptLeaseEndUDPPacket(item.ShortCode, first.Token, idA, now.Add(3*time.Minute)), ip},
		{"wrong shortCode", BuildScriptLeaseEndUDPPacket("othercode", first.Token, idA, now), ip},
		{"wrong proof", BuildScriptLeaseEndUDPPacket(item.ShortCode, first.Token, idB, now), ip},
		{"wrong source IP", raw, "127.0.0.2"},
	}
	for _, tc := range badPackets {
		pkt, parseErr := ParseScriptLeaseEndUDPPacket([]byte(tc.raw), now)
		if parseErr == nil {
			if endErr := EndScriptRunSessionByUDPProofWithDB(db, pkt, tc.ip, now); endErr == nil {
				t.Fatalf("%s unexpectedly ended the live lease", tc.name)
			}
		}
	}
	if _, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, "udp-ticket-b", idB, ip, 0); !errors.Is(err, ErrScriptDeviceBusy) {
		t.Fatalf("rejected UDP packets must leave the active lease intact, got %v", err)
	}

	// Valid UDP beacon releases immediately and is idempotent on duplicate packets.
	pkt, err := ParseScriptLeaseEndUDPPacket([]byte(raw), now)
	if err != nil {
		t.Fatalf("parse valid UDP packet: %v", err)
	}
	if err := EndScriptRunSessionByUDPProofWithDB(db, pkt, ip, now); err != nil {
		t.Fatalf("valid UDP end failed: %v", err)
	}
	if err := EndScriptRunSessionByUDPProofWithDB(db, pkt, ip, now); err != nil {
		t.Fatalf("duplicate UDP end must be idempotent: %v", err)
	}

	// Immediately restarting with a new ticket succeeds without waiting for heartbeat timeout.
	second, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, "udp-ticket-b", idB, ip, 0)
	if err != nil || second.Token == first.Token {
		t.Fatalf("reactivation immediately after UDP end failed: grant=%+v err=%v", second, err)
	}

	// A late UDP replay for the first session must never disturb the replacement session.
	if err := EndScriptRunSessionByUDPProofWithDB(db, pkt, ip, now); err != nil {
		t.Fatalf("late replay of already-ended first session should stay benign idempotent, got %v", err)
	}
	if _, err := HeartbeatScriptRunSessionWithDB(db, item.ShortCode, "Bearer "+second.Token, idB, ip); err != nil {
		t.Fatalf("late UDP packet from old session disturbed replacement lease: %v", err)
	}
}

func TestScriptLeaseUDPListenerEndToEndAndIdempotentHTTPSEnd(t *testing.T) {
	db, owner, admin, version := newManagedScriptFixture(t, 1)
	if _, err := SetScriptActivationCodePriceWithDB(db, admin.ID, "1"); err != nil {
		t.Fatal(err)
	}
	purchase, err := PurchaseScriptActivationCodeWithDB(db, owner.ID, "fixture-udp-end", []byte(strings.Repeat("u", 32)))
	if err != nil {
		t.Fatal(err)
	}
	entitlement, err := RedeemScriptActivationCodeWithDB(db, owner.ID, purchase.Code)
	if err != nil {
		t.Fatal(err)
	}
	item, err := createSignedScriptFixture(t, db, owner, CreateUserScriptInput{
		Name: "udp-live", VersionID: version.ID, BaseDomain: "lease.example",
		BillingMode: entity.ScriptBillingModeActivation, EntitlementID: entitlement.ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done, port, err := StartScriptLeaseEndUDPListener(ctx, db, "127.0.0.1:0", -1)
	if err != nil {
		t.Fatalf("start UDP listener: %v", err)
	}
	defer func() {
		cancel()
		<-done
		if got := ScriptLeaseEndUDPPort(); got != 0 {
			t.Fatalf("UDP port after shutdown = %d, want 0", got)
		}
	}()
	if port <= 0 || ScriptLeaseEndUDPPort() != port {
		t.Fatalf("advertised port mismatch: returned=%d global=%d", port, ScriptLeaseEndUDPPort())
	}

	ticket, err := IssueScriptExchangeTokenWithDB(db, owner, item.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	exchanged, err := ExchangeScriptTokenWithDB(db, item.ShortCode, ticket.Token)
	if err != nil {
		t.Fatal(err)
	}
	origin, err := url.Parse(exchanged.LaunchOrigin)
	if err != nil {
		t.Fatal(err)
	}
	identity := strings.Repeat("5e", 32)
	grant, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, exchanged.ActivationToken, identity, "127.0.0.1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if grant.EndUDPPort != port {
		t.Fatalf("grant.EndUDPPort = %d, want %d", grant.EndUDPPort, port)
	}

	// Send real loopback UDP datagram like the native EXE does on exit/crash.
	conn, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: port})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	pkt := BuildScriptLeaseEndUDPPacket(item.ShortCode, grant.Token, identity, time.Now())
	if _, err := conn.Write([]byte(pkt)); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(2 * time.Second)
	released := false
	for time.Now().Before(deadline) {
		busy, busyErr := ScriptHasActiveLeaseWithDB(db, item.ID)
		if busyErr == nil && !busy {
			released = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !released {
		t.Fatal("real UDP packet did not release the lease slot within 2s")
	}

	// Subsequent HTTPS /end after UDP release stays idempotent (204).
	if err := EndScriptRunSessionWithDB(db, item.ShortCode, "Bearer "+grant.Token, identity, "127.0.0.1", origin.Host); err != nil {
		t.Fatalf("HTTPS /end after UDP release must remain idempotent: %v", err)
	}
	// Entitlement remains consumed (ending never restores a used entitlement).
	var after entity.ScriptActivationEntitlement
	if err := db.First(&after, entitlement.ID).Error; err != nil || after.RunConsumedAt == nil {
		t.Fatalf("UDP release altered activation entitlement: %+v err=%v", after, err)
	}
}
