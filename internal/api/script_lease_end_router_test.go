package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/controller"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry/manager"
	"github.com/itihey/tikuAdapter/internal/service"
)

// Exercise the assembled routes against one disposable database. The run is
// synthetic: no executable, outbound search, or third-party client is used.
func TestScriptLeaseRoutesIsolateSameTextOrdinaryBinding(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	mgr, err := manager.CreateManager()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := mgr.CloseManager(); err != nil {
			t.Error(err)
		}
	})
	db := mgr.GetDB()
	const host, key, ownerID = "t07-lease-boundary.invalid", "synthetic-ordinary-route-key", int32(938)
	if err := service.ConfigureSiteHosts([]string{host}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.ConfigureSiteHosts(nil) })
	gin.SetMode(gin.TestMode)
	router := gin.New()
	if err := router.SetTrustedProxies(nil); err != nil {
		t.Fatal(err)
	}
	router.Use(controller.ScriptHostBoundary(db), controller.AgreementSourcePolicy(nil, false))
	SetAPIRouter(router)

	owner, admin := entity.User{ID: ownerID}, entity.User{ID: 1, Role: "admin"}
	seedHostAccount(t, db, ownerID, key, 3)
	if err := db.Model(&owner).Update("balance", 100).Error; err != nil {
		t.Fatal(err)
	}
	version, err := service.UploadScriptVersionWithDB(db, admin, "synthetic-t07-lease-boundary", "fixture.exe", []byte("MZfixture"), true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.SetScriptActivationCodePriceWithDB(db, admin.ID, "1"); err != nil {
		t.Fatal(err)
	}
	call := func(t *testing.T, method, origin, path, body string, headers map[string]string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, origin+path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:4141"
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		for name, value := range headers {
			req.Header.Set(name, value)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s: HTTP %d, want %d", method, path, w.Code, want)
		}
		return w
	}
	decode := func(t *testing.T, w *httptest.ResponseRecorder, value any) {
		t.Helper()
		if err := json.Unmarshal(w.Body.Bytes(), value); err != nil {
			t.Fatalf("unexpected response JSON: %v", err)
		}
	}
	const origin = "https://" + host
	const admissionPath, sessionPath = "/api/user/device-admission", "/api/user/device-sessions"
	const policyPath = "/api/extension-logs/receipt-policy?mode=native_exam"
	identity, secondIdentity := strings.Repeat("3a", 32), strings.Repeat("4b", 32)
	admission := fmt.Sprintf(`{"deviceId":%q,"clientInstance":"synthetic-route-instance"}`, identity)
	full := fmt.Sprintf(`{"deviceId":%q,"count":3}`, identity)
	ordinary := map[string]string{"Authorization": "Bearer " + key}
	call(t, http.MethodPost, origin, admissionPath, admission, ordinary, http.StatusOK)
	call(t, http.MethodPost, origin, sessionPath, full, ordinary, http.StatusNoContent)
	bindings := func(t *testing.T) []entity.AccountDeviceBinding {
		t.Helper()
		var rows []entity.AccountDeviceBinding
		if err := db.Order("id").Find(&rows).Error; err != nil || len(rows) != 1 || rows[0].DeviceID != identity {
			t.Fatalf("expected exactly one matching ordinary binding; rows=%d err=%v", len(rows), err)
		}
		if used, err := service.CountDevices(db, ownerID); err != nil || used != 3 {
			t.Fatalf("ordinary pool usage=%d, want 3; err=%v", used, err)
		}
		return rows
	}
	initial := bindings(t)
	var proof struct{ DeviceCredential string }
	decode(t, call(t, http.MethodPost, origin, "/api/agreements/devices", "", nil, http.StatusCreated), &proof)
	if proof.DeviceCredential == "" {
		t.Fatal("fixture did not receive a diagnostic installation proof")
	}

	for _, stop := range []string{"client_end", "hard_expiry", "heartbeat_timeout"} {
		t.Run(stop, func(t *testing.T) {
			purchase, err := service.PurchaseScriptActivationCodeWithDB(db, ownerID, "synthetic-"+stop, []byte(strings.Repeat("f", 32)))
			if err != nil {
				t.Fatal(err)
			}
			entitlement, err := service.RedeemScriptActivationCodeWithDB(db, ownerID, purchase.Code)
			if err != nil {
				t.Fatal(err)
			}
			item, err := service.CreateUserScriptWithDB(db, owner, service.CreateUserScriptInput{
				Name: "synthetic " + stop, VersionID: version.ID, BaseDomain: host, SkipOwnerBindingCheck: true,
				BillingMode: entity.ScriptBillingModeActivation, EntitlementID: entitlement.ID,
			})
			if err != nil {
				t.Fatal(err)
			}
			path := "/api/script-command/" + item.ShortCode
			callOrigin := service.ScriptCommandOrigin(item.UserScript)
			prepare := func() string {
				t.Helper()
				ticket, err := service.IssueScriptExchangeTokenWithDB(db, owner, item.ID, 0)
				if err != nil {
					t.Fatal(err)
				}
				var x service.ScriptExchangeResult
				decode(t, call(t, http.MethodPost, callOrigin, path+"/exchange", "",
					map[string]string{"X-Script-Token": ticket.Token}, http.StatusOK), &x)
				if x.ScriptID != item.ID || x.ActivationToken == "" {
					t.Fatal("exchange did not prepare a synthetic activation")
				}
				return x.ActivationToken
			}
			first, second := prepare(), prepare()
			activate := func(ticket, id string, status int) *httptest.ResponseRecorder {
				t.Helper()
				return call(t, http.MethodPost, callOrigin, path+"/activate", "", map[string]string{
					"X-Script-Activation": ticket, "X-Script-Identity": id,
				}, status)
			}
			expectCode := func(w *httptest.ResponseRecorder, want string) {
				t.Helper()
				var got struct{ Code string }
				decode(t, w, &got)
				if got.Code != want {
					t.Fatalf("HTTP %d did not carry %s", w.Code, want)
				}
			}
			var grant, retry service.ScriptRunSessionGrant
			decode(t, activate(first, identity, http.StatusOK), &grant)
			decode(t, activate(first, identity, http.StatusOK), &retry)
			if grant.Token == "" || grant.ScriptID != item.ID || grant.HeartbeatURL != path+"/heartbeat" ||
				grant.Token != retry.Token || !grant.ExpiresAt.Equal(retry.ExpiresAt) {
				t.Fatal("activation retry did not return the same lease")
			}
			expectCode(activate(second, secondIdentity, http.StatusConflict), "SCRIPT_DEVICE_BUSY")
			leased := map[string]string{"Authorization": "Bearer " + grant.Token, "X-Script-Identity": identity}
			var heartbeat struct{ ExpiresAt time.Time }
			decode(t, call(t, http.MethodPost, callOrigin, grant.HeartbeatURL, "", leased, http.StatusOK), &heartbeat)
			if !heartbeat.ExpiresAt.Equal(grant.ExpiresAt) {
				t.Fatal("heartbeat extended the hard expiry")
			}
			call(t, http.MethodPost, origin, admissionPath, admission, leased, http.StatusForbidden)
			call(t, http.MethodPost, origin, sessionPath, full, leased, http.StatusForbidden)
			diagnostic := map[string]string{
				"Authorization": leased["Authorization"], "X-Script-Identity": identity, "X-Agreement-Device": proof.DeviceCredential,
			}
			var policy struct{ Enabled bool }
			policy.Enabled = true
			decode(t, call(t, http.MethodGet, origin, policyPath, "", diagnostic, http.StatusOK), &policy)
			if policy.Enabled {
				t.Fatal("live lease enabled diagnostics without separate consent")
			}
			diagnostic["Authorization"] = ordinary["Authorization"]
			expectCode(call(t, http.MethodGet, origin, policyPath, "", diagnostic, http.StatusUnauthorized), "proof_required")
			diagnostic["Authorization"] = leased["Authorization"]
			if got := bindings(t); !reflect.DeepEqual(initial, got) {
				t.Fatal("activation, heartbeat or diagnostic checks changed ordinary bindings")
			}

			var session entity.ScriptRunSession
			if err := db.Where("lease_slot = ?", item.ID).Take(&session).Error; err != nil {
				t.Fatal(err)
			}
			var consumed entity.ScriptActivationEntitlement
			if err := db.First(&consumed, entitlement.ID).Error; err != nil || consumed.RunConsumedAt == nil ||
				consumed.RunSessionID == nil || *consumed.RunSessionID != session.ID {
				t.Fatalf("activation did not consume exactly this run's entitlement: %v", err)
			}
			switch stop {
			case "client_end":
				for range 2 {
					if w := call(t, http.MethodPost, callOrigin, path+"/end", "", leased, http.StatusNoContent); w.Body.Len() != 0 || w.Header().Get("Cache-Control") != "no-store" {
						t.Fatal("client end acknowledgment is not empty and no-store")
					}
				}
			case "hard_expiry":
				// Keep a recent heartbeat so this can't be the stale-heartbeat path.
				now := time.Now()
				if err := db.Model(&session).Updates(map[string]any{"activated_at": now.Add(-2 * time.Minute),
					"last_heartbeat_at": now.Add(-time.Minute), "expires_at": now.Add(-30 * time.Second)}).Error; err != nil {
					t.Fatal(err)
				}
			case "heartbeat_timeout":
				// Preserve the hard deadline; only the synthetic heartbeat is stale.
				stale := time.Now().Add(-service.ScriptHeartbeatTimeout - time.Minute)
				if err := db.Model(&session).Updates(map[string]any{"activated_at": stale.Add(-time.Minute),
					"last_heartbeat_at": stale}).Error; err != nil {
					t.Fatal(err)
				}
			}
			call(t, http.MethodPost, callOrigin, grant.HeartbeatURL, "", leased, http.StatusUnauthorized)
			expectCode(call(t, http.MethodGet, origin, policyPath, "", diagnostic, http.StatusUnauthorized), "proof_required")
			expectCode(activate(second, secondIdentity, http.StatusConflict), "SCRIPT_ACTIVATION_UNAVAILABLE")
			if _, err := service.IssueScriptExchangeTokenWithDB(db, owner, item.ID, 0); !errors.Is(err, service.ErrScriptActivationRunConsumed) {
				t.Fatalf("spent entitlement allowed fresh issuance: %v", err)
			}
			var sessions []entity.ScriptRunSession
			if err := db.Where("script_id = ?", item.ID).Find(&sessions).Error; err != nil || len(sessions) != 1 ||
				sessions[0].ID != session.ID || service.ScriptRunSessionUsableAt(sessions[0], time.Now()) {
				t.Fatalf("termination/rejection did not leave exactly one unusable lease: rows=%d err=%v", len(sessions), err)
			}
			if stop == "client_end" && (sessions[0].LeaseSlot != nil || sessions[0].RevokedReason != entity.ScriptRevokeReasonClientEnded) {
				t.Fatal("explicit end did not release the active slot immediately")
			}
			var after entity.ScriptActivationEntitlement
			if err := db.First(&after, entitlement.ID).Error; err != nil || !reflect.DeepEqual(consumed, after) {
				t.Fatalf("lease retirement or rejection altered the consumed entitlement: %v", err)
			}
			if got := bindings(t); !reflect.DeepEqual(initial, got) {
				t.Fatal("termination or rejection touched ordinary bindings")
			}
			t.Logf("%s: activation/retry/heartbeat HTTP 200; live contention 409 SCRIPT_DEVICE_BUSY; retired heartbeat/diagnostic 401 and second activation 409 SCRIPT_ACTIVATION_UNAVAILABLE; ordinary slots=3 unchanged", stop)
		})
	}
}

func TestScriptLeaseEndSelfRevokesExactRun(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	m, err := manager.CreateManager()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.CloseManager(); err != nil {
			t.Error(err)
		}
	})
	db := m.GetDB()
	policy := service.ScriptDomainSettings{Domains: []string{"*.lease-end.test"}}
	if _, err := service.UpdateScriptDomainSettingsWithDB(db, policy); err != nil {
		t.Fatal(err)
	}
	const ownerID int32 = 937
	const ownerKey = "tk_fixture_owner_lease_end"
	seedHostAccount(t, db, ownerID, ownerKey, 4)
	owner := entity.User{ID: ownerID}
	if err := db.Model(&owner).Update("balance", 100).Error; err != nil {
		t.Fatal(err)
	}
	version, err := service.UploadScriptVersionWithDB(db, entity.User{ID: 1, Role: "admin"}, "synthetic-end", "fixture.exe", []byte("MZfixture"), true)
	if err != nil {
		t.Fatal(err)
	}
	item, err := service.CreateUserScriptWithDB(db, owner, service.CreateUserScriptInput{Name: "synthetic", VersionID: version.ID, DomainFormat: "*.lease-end.test", LauncherOrigin: &service.ScriptLauncherOrigin{Host: "platform.lease-end.test", HTTPS: true}, SkipOwnerBindingCheck: true})
	if err != nil {
		t.Fatal(err)
	}
	const ip = "127.0.0.1"
	identity := strings.Repeat("ab", 32)
	newLease := func() (service.ScriptExchangeResult, service.ScriptRunSessionGrant) {
		t.Helper()
		ticket, err := service.IssueScriptExchangeTokenWithDB(db, owner, item.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		x, err := service.ExchangeScriptTokenWithDB(db, item.ShortCode, ticket.Token)
		if err != nil {
			t.Fatal(err)
		}
		g, err := service.ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, x.ActivationToken, identity, ip, 0)
		if err != nil {
			t.Fatal(err)
		}
		return x, g
	}
	x, one := newLease()
	endpoint := strings.TrimSuffix(one.HeartbeatURL, "/heartbeat") + "/end"
	router := gin.New()
	if err := router.SetTrustedProxies(nil); err != nil {
		t.Fatal(err)
	}
	router.Use(controller.ScriptHostBoundary(db))
	SetAPIRouter(router)
	call := func(origin, path, token, id, peer, body string) int {
		req := httptest.NewRequest(http.MethodPost, origin+path, strings.NewReader(body))
		req.RemoteAddr = peer + ":4141"
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Script-Identity", id)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code == http.StatusNoContent && (w.Body.Len() != 0 || w.Header().Get("Cache-Control") != "no-store") {
			t.Error("end receipt not empty/no-store")
		}
		return w.Code
	}
	canonical := service.ScriptCommandOrigin(item.UserScript)
	if canonical == x.LaunchOrigin {
		t.Fatal("fixture needs distinct credential and owner API hosts")
	}
	for _, tc := range []struct{ label, origin, path, token, id, peer, body string }{
		{"account key", x.LaunchOrigin, endpoint, ownerKey, identity, ip, ""},
		{"different source", x.LaunchOrigin, endpoint, one.Token, identity, "127.0.0.2", ""},
		{"different identity", x.LaunchOrigin, endpoint, one.Token, strings.Repeat("cd", 32), ip, ""},
		{"different code", x.LaunchOrigin, "/api/script-command/not-this-code/end", one.Token, identity, ip, ""},
		{"plaintext", strings.Replace(x.LaunchOrigin, "https:", "http:", 1), endpoint, one.Token, identity, ip, ""},
		{"different alias of the same script", canonical, endpoint, one.Token, identity, ip, ""},
		{"unowned host", "https://other.lease-end.test", endpoint, one.Token, identity, ip, ""},
		{"query", x.LaunchOrigin, endpoint + "?unexpected=1", one.Token, identity, ip, ""},
		{"body", x.LaunchOrigin, endpoint, one.Token, identity, ip, "{}"},
	} {
		if got := call(tc.origin, tc.path, tc.token, tc.id, tc.peer, tc.body); got < 400 || got >= 500 {
			t.Fatalf("%s returned %d", tc.label, got)
		}
	}
	if _, err := service.HeartbeatScriptRunSessionWithDB(db, item.ShortCode, one.Token, identity, ip); err != nil {
		t.Fatalf("rejected calls modified lease: %v", err)
	}
	snapshot := func() []int64 {
		t.Helper()
		var counts []int64
		for _, table := range []any{&entity.BillingRecord{}, &entity.AccountDeviceBinding{}, &entity.ScriptExchangeToken{}, &entity.ScriptRunSession{}} {
			var n int64
			if err := db.Model(table).Count(&n).Error; err != nil {
				t.Fatal(err)
			}
			counts = append(counts, n)
		}
		return counts
	}
	before := snapshot()
	var original, ended entity.ScriptRunSession
	if err := db.Where("lease_slot = ?", item.ID).Take(&original).Error; err != nil {
		t.Fatal(err)
	}
	const copies = 4
	start := make(chan struct{})
	replies := make(chan int, copies)
	for range copies {
		go func() { <-start; replies <- call(x.LaunchOrigin, endpoint, one.Token, identity, ip, "") }()
	}
	close(start)
	for range copies {
		if got := <-replies; got != 204 {
			t.Fatalf("concurrent authenticated end = %d, want 204", got)
		}
	}
	if got := call(x.LaunchOrigin, endpoint, one.Token, identity, ip, ""); got != 204 {
		t.Fatalf("lost receipt retry = %d", got)
	}
	if err := db.First(&ended, original.ID).Error; err != nil {
		t.Fatal(err)
	}
	if ended.RevokedAt == nil || ended.RevokedReason != "client_ended" || ended.LeaseSlot != nil {
		t.Fatal("run did not retire immediately")
	}
	original.RevokedAt, original.RevokedReason, original.LeaseSlot = ended.RevokedAt, "client_ended", nil
	if !reflect.DeepEqual(original, ended) {
		t.Fatal("end changed unrelated lease metadata")
	}
	if after := snapshot(); !reflect.DeepEqual(before, after) {
		t.Fatalf("end changed billing/device/ticket/history counts: %v -> %v", before, after)
	}
	if _, err := service.HeartbeatScriptRunSessionWithDB(db, item.ShortCode, one.Token, identity, ip); err == nil {
		t.Fatal("ended lease could heartbeat")
	}
	if _, err := service.ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, x.ActivationToken, identity, ip, 0); err == nil {
		t.Fatal("end restored spent ticket")
	}
	_, two := newLease()
	if got := call(x.LaunchOrigin, endpoint, one.Token, identity, ip, ""); got != 204 {
		t.Fatalf("delayed old end = %d", got)
	}
	if _, err := service.HeartbeatScriptRunSessionWithDB(db, item.ShortCode, two.Token, identity, ip); err != nil {
		t.Fatal("old end changed new lease")
	}

	if got := call(x.LaunchOrigin, endpoint, two.Token, identity, ip, ""); got != 204 {
		t.Fatalf("end replacement = %d", got)
	}
	short, err := service.ConfigureScriptShortAuthorizationWithDB(db, owner, item.ID, service.ConfigureScriptShortAuthorizationInput{Enabled: true, Address: "short.lease-end.test", DurationMinutes: 5, MaxUses: 1})
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(short.Address)
	if err != nil {
		t.Fatal(err)
	}
	_, issued, err := service.ConsumeScriptShortAuthorizationWithDB(db, u.Host, u.Path)
	if err != nil {
		t.Fatal(err)
	}
	s, err := service.ExchangeScriptTokenWithDB(db, item.ShortCode, issued.Token)
	if err != nil {
		t.Fatal(err)
	}
	shortRun, err := service.ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, s.ActivationToken, identity, ip, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := call(x.LaunchOrigin, endpoint, shortRun.Token, identity, ip, ""); got != 401 {
		t.Fatalf("other assigned alias for short lease = %d", got)
	}
	if got := call(s.LaunchOrigin, endpoint, shortRun.Token, identity, ip, ""); got != 204 {
		t.Fatalf("end short lease on its issued origin = %d", got)
	}
}
