package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/util"
)

func TestScriptRenewalConcurrentUpdates(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	router, db := newHostAdmissionRouter(t)
	var admin entity.User
	if err := db.First(&admin, 1).Error; err != nil {
		t.Fatal(err)
	}
	phone, wechat := "13800000000", "renew-test"
	owner := entity.User{Status: "enabled", Username: "renew-owner", Password: "fixture-test-hash", Role: "user", Balance: 150, Phone: &phone, WechatID: &wechat}
	if err := db.Create(&owner).Error; err != nil {
		t.Fatal(err)
	}
	token := util.GenerateJwtForUser(owner.ID, owner.Password)
	signWebUIForTest(t, router, owner.ID, token)
	v, err := service.UploadScriptVersionWithDB(db, admin, "fixture", "fixture.exe", []byte("MZfixture"), true)
	if err != nil {
		t.Fatal(err)
	}
	codes, err := service.GenerateAdminScriptActivationCodes(db, admin.ID, 1, "renew", nil)
	if err != nil {
		t.Fatal(err)
	}
	grant, err := service.RedeemScriptActivationCodeWithDB(db, owner.ID, codes[0].Code)
	if err != nil {
		t.Fatal(err)
	}
	const host = "renewal.example.test"
	item, err := createSignedScriptFixture(t, db, owner, service.CreateUserScriptInput{Name: "test", VersionID: v.ID, BillingMode: entity.ScriptBillingModeActivation, EntitlementID: grant.ID, LauncherOrigin: &service.ScriptLauncherOrigin{Host: host, HTTPS: true}})
	if err != nil {
		t.Fatal(err)
	}
	ticket, err := service.IssueScriptExchangeTokenWithDB(db, owner, item.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	exchange, err := service.ExchangeScriptTokenWithDB(db, item.ShortCode, ticket.Token)
	if err != nil {
		t.Fatal(err)
	}
	identity := strings.Repeat("12", 32)
	run, err := service.ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, exchange.ActivationToken, identity, "127.0.0.1", 0)
	if err != nil {
		t.Fatal(err)
	}
	renewal := map[string]any{"billingMode": "escrow", "revision": item.LinkRevision, "targetMicros": 80000000, "minimumMicros": 60000000, "multiplierMicros": 1000000}
	type response struct {
		status                    int
		key, code, mode, revision string
	}
	save := func(key string) response {
		body, _ := json.Marshal(map[string]any{"renewal": renewal})
		req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("https://web-ui.example.test/api/scripts/%d", item.ID), bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https://web-ui.example.test")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Idempotency-Key", key)
		req.AddCookie(&http.Cookie{Name: "tiku_token", Value: token})
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		var result struct{ Code, BillingMode, LinkRevision string }
		_ = json.Unmarshal(w.Body.Bytes(), &result)
		return response{w.Code, key, result.Code, result.BillingMode, result.LinkRevision}
	}
	if r := save("confirm"); r.status != 400 || r.code != "SCRIPT_RENEWAL_CONFIRM_REQUIRED" {
		t.Fatalf("missing confirmation: %+v", r)
	}
	renewal["confirmReuse"] = true
	if r := save("busy"); r.status != 409 || r.code != "SCRIPT_RENEWAL_BUSY" {
		t.Fatalf("active client: %+v", r)
	}
	if err := service.EndScriptRunSessionWithDB(db, item.ShortCode, "Bearer "+run.Token, identity, "127.0.0.1", host); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	responses := make(chan response, 2)
	for _, key := range []string{"first", "second"} {
		go func() { <-start; responses <- save(key) }()
	}
	close(start)
	winner, other := <-responses, <-responses
	if winner.status != 200 {
		winner, other = other, winner
	}
	if winner.status != 200 || winner.mode != "escrow" || winner.revision == "" || winner.revision == item.LinkRevision || other.status != 409 || other.code != "SCRIPT_RENEWAL_STALE" {
		t.Fatalf("expected one successful conversion and one stale revision: %+v %+v", winner, other)
	}
	if retry := save(winner.key); retry != winner {
		t.Fatalf("unexpected receipt replay: %+v", retry)
	}
	var balance entity.User
	if err := db.First(&balance, owner.ID).Error; err != nil || balance.Balance != 70 {
		t.Fatalf("expected one freeze: %v %v", balance.Balance, err)
	}
	history, err := service.ListScriptActivationRecordsWithDB(db, owner.ID, service.ScriptActivationActionUse, 1, 10)
	if err != nil || history.Total != 1 || len(history.Records) != 1 || history.Records[0].EntitlementID != grant.ID {
		t.Fatalf("missing prior code after conversion: %v", err)
	}
}
