package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/controller"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry/manager"
	"github.com/itihey/tikuAdapter/internal/service"
)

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
