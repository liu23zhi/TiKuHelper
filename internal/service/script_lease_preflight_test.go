package service

import (
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
)

func TestScriptLeasePreflightNeverConsumesOrReservesASession(t *testing.T) {
	db, owner, _, version := newManagedScriptFixture(t, 500)
	item, err := createSignedScriptFixture(t, db, owner, CreateUserScriptInput{
		Name: "preflight", VersionID: version.ID, BillingMode: entity.ScriptBillingModeEscrow,
		LauncherOrigin: &ScriptLauncherOrigin{Host: "preflight.example", HTTPS: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	address, err := url.Parse(item.DownloadURL)
	if err != nil {
		t.Fatal(err)
	}
	ticket := func() string {
		t.Helper()
		grant, err := IssuePublicScriptExchangeTokenByLocatorWithDB(db, address.Host, address.Path, 0)
		if err != nil {
			t.Fatal(err)
		}
		exchanged, err := ExchangeScriptTokenWithDB(db, grant.ShortCode, grant.Token)
		if err != nil {
			t.Fatal(err)
		}
		return exchanged.ActivationToken
	}
	firstToken := ticket()
	firstIdentity := strings.Repeat("a", 64)
	if err := PreflightLeasedScriptRunSessionWithDB(db, item.ShortCode, firstToken, firstIdentity, "127.0.0.1", 0); err != nil {
		t.Fatalf("available lease preflight: %v", err)
	}
	var firstTicket entity.ScriptExchangeToken
	if err := db.Where("token_hash = ? AND purpose = ?", hashScriptSecret(firstToken), "activation").First(&firstTicket).Error; err != nil {
		t.Fatal(err)
	}
	var sessions int64
	if err := db.Model(&entity.ScriptRunSession{}).Where("script_id = ?", item.ID).Count(&sessions).Error; err != nil {
		t.Fatal(err)
	}
	var afterPreflight entity.UserScript
	if err := db.First(&afterPreflight, item.ID).Error; err != nil {
		t.Fatal(err)
	}
	if firstTicket.UsedAt != nil || sessions != 0 || afterPreflight.LauncherUsedCount != 0 {
		t.Fatalf("available preflight mutated activation state: usedAt=%v sessions=%d used=%d", firstTicket.UsedAt, sessions, afterPreflight.LauncherUsedCount)
	}
	first, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, firstToken, firstIdentity, "127.0.0.1", 0)
	if err != nil {
		t.Fatalf("the same ticket still activates after a successful preflight: %v", err)
	}
	var live entity.UserScript
	if err := db.First(&live, item.ID).Error; err != nil {
		t.Fatal(err)
	}
	usedBefore := live.LauncherUsedCount
	secondExchange, err := IssuePublicScriptExchangeTokenByLocatorWithDB(db, address.Host, address.Path, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := PreflightScriptExchangeTokenWithDB(db, item.ShortCode, secondExchange.Token); !errors.Is(err, ErrScriptDeviceBusy) {
		t.Fatalf("busy launch-payload preflight = %v, want ErrScriptDeviceBusy", err)
	}
	exchangedSecond, err := ExchangeScriptTokenWithDB(db, item.ShortCode, secondExchange.Token)
	if err != nil {
		t.Fatalf("busy payload preflight consumed the exchange token: %v", err)
	}
	secondToken := exchangedSecond.ActivationToken
	secondIdentity := strings.Repeat("b", 64)
	if err := PreflightLeasedScriptRunSessionWithDB(db, item.ShortCode, secondToken, secondIdentity, "127.0.0.1", 0); !errors.Is(err, ErrScriptDeviceBusy) {
		t.Fatalf("busy lease preflight = %v, want ErrScriptDeviceBusy", err)
	}
	var secondTicket entity.ScriptExchangeToken
	if err := db.Where("token_hash = ? AND purpose = ?", hashScriptSecret(secondToken), "activation").First(&secondTicket).Error; err != nil {
		t.Fatal(err)
	}
	var stillLive entity.UserScript
	if err := db.First(&stillLive, item.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&entity.ScriptRunSession{}).Where("script_id = ?", item.ID).Count(&sessions).Error; err != nil {
		t.Fatal(err)
	}
	if secondTicket.UsedAt != nil || stillLive.LauncherUsedCount != usedBefore || sessions != 1 {
		t.Fatalf("busy preflight changed state: secondUsedAt=%v used=%d/%d sessions=%d", secondTicket.UsedAt, stillLive.LauncherUsedCount, usedBefore, sessions)
	}
	// The active first lease remains usable; the preflight must not have replaced it.
	if _, err := HeartbeatScriptRunSessionWithDB(db, item.ShortCode, "Bearer "+first.Token, firstIdentity, "127.0.0.1"); err != nil {
		t.Fatalf("busy preflight disturbed the active lease: %v", err)
	}
	if _, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, secondToken, secondIdentity, "127.0.0.1", 0); !errors.Is(err, ErrScriptDeviceBusy) {
		t.Fatalf("authoritative activation after busy preflight = %v, want ErrScriptDeviceBusy", err)
	}
}
