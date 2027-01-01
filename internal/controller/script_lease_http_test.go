package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

func TestManagedScriptTLSActivationAndHeartbeatWire(t *testing.T) {
	db := newSearchControllerTestDB(t)
	owner := seedControllerUser(t, db, 0, "native-tls-owner", "user")
	admin := seedControllerUser(t, db, 0, "native-tls-admin", "admin")
	phone, wechat := "13800000000", "synthetic-tls-account"
	if err := db.Model(&owner).Updates(map[string]any{"balance": 100, "phone": phone, "wechat_id": wechat}).Error; err != nil {
		t.Fatal(err)
	}
	version, err := service.UploadScriptVersionWithDB(db, admin, "tls-fixture", "fixture.exe", []byte("MZsynthetic"))
	if err != nil {
		t.Fatal(err)
	}
	item, err := createSignedScriptFixture(t, db, owner, service.CreateUserScriptInput{
		Name: "tls fixture", BaseDomain: "fixture.invalid", VersionID: version.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	exchange, err := service.IssueScriptExchangeTokenWithDB(db, owner, item.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	ticket, err := service.ExchangeScriptTokenWithDB(db, item.ShortCode, exchange.Token)
	if err != nil {
		t.Fatal(err)
	}
	previous := scriptDB
	scriptDB = func() *gorm.DB { return db }
	t.Cleanup(func() { scriptDB = previous })
	r := gin.New()
	if err := r.SetTrustedProxies(nil); err != nil {
		t.Fatal(err)
	}
	r.POST("/api/script-command/:shortCode/activate", ActivateScriptRunSession)
	r.POST("/api/script-command/:shortCode/heartbeat", HeartbeatScriptRunSession)
	server := httptest.NewTLSServer(r)
	defer server.Close()

	identity := strings.Repeat("ab", 32)
	body, _ := json.Marshal(map[string]any{"activationToken": ticket.ActivationToken, "identity": identity, "durationMinutes": 1})
	response, err := server.Client().Post(server.URL+"/api/script-command/"+item.ShortCode+"/activate",
		"application/json", strings.NewReader(string(body)))
	if err != nil {
		t.Fatal(err)
	}
	var grant service.ScriptRunSessionGrant
	err = json.NewDecoder(response.Body).Decode(&grant)
	response.Body.Close()
	if err != nil || response.StatusCode != 200 || response.TLS == nil || grant.Token == "" ||
		!strings.HasSuffix(grant.HeartbeatURL, "/heartbeat") || time.Until(grant.ExpiresAt) > time.Minute {
		t.Fatalf("invalid native TLS activation status=%d err=%v", response.StatusCode, err)
	}
	sendHeartbeat := func(proof string) (*http.Response, error) {
		req, err := http.NewRequest(http.MethodPost, server.URL+grant.HeartbeatURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+grant.Token)
		req.Header.Set("X-Script-Identity", proof)
		req.Header.Set("X-Forwarded-For", "10.255.255.8") // ignored by the untrusted-peer policy
		return server.Client().Do(req)
	}
	response, err = sendHeartbeat(identity)
	if err != nil {
		t.Fatal(err)
	}
	var heartbeat struct {
		ExpiresAt time.Time `json:"expiresAt"`
	}
	err = json.NewDecoder(response.Body).Decode(&heartbeat)
	response.Body.Close()
	if err != nil || response.StatusCode != 200 || !heartbeat.ExpiresAt.Equal(grant.ExpiresAt) {
		t.Fatalf("invalid native TLS heartbeat status=%d err=%v", response.StatusCode, err)
	}
	response, err = sendHeartbeat(strings.Repeat("bc", 32))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 401 {
		t.Fatalf("wrong run identity returned %d", response.StatusCode)
	}
}

func TestManagedScriptActivationPreflightDoesNotConsumeAndReportsBusy(t *testing.T) {
	db, owner, _, version := localHTTPControllerFixture(t)
	item, err := createSignedScriptFixture(t, db, owner, service.CreateUserScriptInput{
		Name: "activation preflight", VersionID: version.ID, BillingMode: entity.ScriptBillingModeEscrow,
		LauncherOrigin: &service.ScriptLauncherOrigin{Host: "preflight.example", HTTPS: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	address, err := url.Parse(item.DownloadURL)
	if err != nil {
		t.Fatal(err)
	}
	activationTicket := func() string {
		t.Helper()
		grant, err := service.IssuePublicScriptExchangeTokenByLocatorWithDB(db, address.Host, address.Path, 0)
		if err != nil {
			t.Fatal(err)
		}
		exchanged, err := service.ExchangeScriptTokenWithDB(db, grant.ShortCode, grant.Token)
		if err != nil {
			t.Fatal(err)
		}
		return exchanged.ActivationToken
	}
	router := gin.New()
	if err := router.SetTrustedProxies(nil); err != nil {
		t.Fatal(err)
	}
	router.POST("/api/script-command/:shortCode/activate", ActivateScriptRunSession)
	router.GET("/api/script-command/:shortCode/exchange-script", ScriptExchangeScript)
	router.POST("/api/script-command/:shortCode/exchange-bootstrap-v2", ScriptExchangeBootstrapV2)
	post := func(token, identity, suffix string) *httptest.ResponseRecorder {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"activationToken": token, "identity": identity, "durationMinutes": 1})
		req := httptest.NewRequest(http.MethodPost, "http://preflight.example/api/script-command/"+item.ShortCode+"/activate"+suffix, strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "127.0.0.1:1234"
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	first := activationTicket()
	firstIdentity := strings.Repeat("ef", 32)
	preflight := post(first, firstIdentity, "?preflight=1")
	if preflight.Code != http.StatusNoContent || preflight.Body.Len() != 0 {
		t.Fatalf("available preflight returned %d with body %q", preflight.Code, preflight.Body.String())
	}
	var tickets int64
	if err := db.Model(&entity.ScriptExchangeToken{}).Where("script_id = ? AND purpose = ? AND used_at IS NOT NULL", item.ID, "activation").Count(&tickets).Error; err != nil || tickets != 0 {
		t.Fatalf("preflight consumed a ticket: count=%d err=%v", tickets, err)
	}
	var sessions int64
	if err := db.Model(&entity.ScriptRunSession{}).Where("script_id = ?", item.ID).Count(&sessions).Error; err != nil || sessions != 0 {
		t.Fatalf("preflight created a session: count=%d err=%v", sessions, err)
	}
	actual := post(first, firstIdentity, "")
	var grant service.ScriptRunSessionGrant
	if actual.Code != http.StatusOK || json.Unmarshal(actual.Body.Bytes(), &grant) != nil || grant.Token == "" {
		t.Fatalf("authoritative activation after preflight returned %d: %s", actual.Code, actual.Body.String())
	}
	blockedExchange, err := service.IssuePublicScriptExchangeTokenByLocatorWithDB(db, address.Host, address.Path, 0)
	if err != nil {
		t.Fatal(err)
	}
	legacyExReq := httptest.NewRequest(http.MethodGet, "https://preflight.example/api/script-command/"+item.ShortCode+"/exchange-script", nil)
	legacyExReq.Header.Set("X-Script-Token", blockedExchange.Token)
	legacyExRec := httptest.NewRecorder()
	router.ServeHTTP(legacyExRec, legacyExReq)
	if legacyExRec.Code != http.StatusGone {
		t.Fatalf("retired /exchange-script returned %d, want 410", legacyExRec.Code)
	}
	exchangeReq := httptest.NewRequest(http.MethodPost, "https://preflight.example/api/script-command/"+item.ShortCode+"/exchange-bootstrap-v2", strings.NewReader(`{}`))
	exchangeReq.Header.Set("Content-Type", "application/json")
	exchangeReq.Header.Set("X-Script-Token", blockedExchange.Token)
	exchangeReq.Header.Set(service.ScriptProtocolHeader, service.ScriptProtocolV2)
	exchangeRec := httptest.NewRecorder()
	router.ServeHTTP(exchangeRec, exchangeReq)
	if exchangeRec.Code != http.StatusConflict || !strings.Contains(exchangeRec.Body.String(), `"code":"SCRIPT_DEVICE_BUSY"`) ||
		!strings.Contains(exchangeRec.Body.String(), "该脚本已有设备在线") {
		t.Fatalf("busy v2 exchange returned %d: %s", exchangeRec.Code, exchangeRec.Body.String())
	}
	if _, err := service.ExchangeScriptTokenWithDB(db, item.ShortCode, blockedExchange.Token); err != nil {
		t.Fatalf("busy final payload consumed the exchange token: %v", err)
	}
	second := activationTicket()
	var unusedBefore int64
	if err := db.Model(&entity.ScriptExchangeToken{}).Where("script_id = ? AND used_at IS NULL AND purpose = ?", item.ID, "activation").Count(&unusedBefore).Error; err != nil {
		t.Fatal(err)
	}
	busy := post(second, strings.Repeat("fa", 32), "?preflight=1")
	if busy.Code != http.StatusConflict || !strings.Contains(busy.Body.String(), `"code":"SCRIPT_DEVICE_BUSY"`) ||
		!strings.Contains(busy.Body.String(), "该脚本已有设备在线") {
		t.Fatalf("busy preflight returned %d: %s", busy.Code, busy.Body.String())
	}
	var unused int64
	if err := db.Model(&entity.ScriptExchangeToken{}).Where("script_id = ? AND used_at IS NULL AND purpose = ?", item.ID, "activation").Count(&unused).Error; err != nil || unused != unusedBefore {
		t.Fatalf("busy preflight changed ticket state: unused=%d before=%d err=%v", unused, unusedBefore, err)
	}
	if err := db.Model(&entity.ScriptRunSession{}).Where("script_id = ?", item.ID).Count(&sessions).Error; err != nil || sessions != 1 {
		t.Fatalf("busy preflight changed sessions: count=%d err=%v", sessions, err)
	}
}

func TestLeaseSurvivesDifferentReservedLauncherAndRotatedShortHost(t *testing.T) {
	db := newSearchControllerTestDB(t)
	t.Cleanup(func() { _ = service.ConfigureSiteHosts(nil) })
	owner := seedControllerUser(t, db, 0, "lease-root-owner", "user")
	admin := seedControllerUser(t, db, 0, "lease-root-admin", "admin")
	if err := db.Model(&owner).Updates(map[string]any{"balance": 100, "phone": "13800000000", "wechat_id": "lease-root-owned-fixture"}).Error; err != nil {
		t.Fatal(err)
	}
	version, err := service.UploadScriptVersionWithDB(db, admin, "test", "fixture.exe", []byte("MZsynthetic"), true)
	if err != nil {
		t.Fatal(err)
	}
	policy := service.ScriptDomainSettings{Domains: []string{"*.lease.example"}}
	if _, err = service.UpdateScriptDomainSettingsWithDB(db, policy); err != nil {
		t.Fatal(err)
	}
	item, err := createSignedScriptFixture(t, db, owner, service.CreateUserScriptInput{Name: "lease root", VersionID: version.ID, DomainFormat: "*.lease.example", LauncherOrigin: &service.ScriptLauncherOrigin{Host: "console.example", HTTPS: true}})
	if err != nil {
		t.Fatal(err)
	}
	full, _ := url.Parse(item.DownloadURL)
	const host = "entry.lease.example"
	view, err := service.ConfigureScriptShortAuthorizationWithDB(db, owner, item.ID, service.ConfigureScriptShortAuthorizationInput{Enabled: true, Address: host, DurationMinutes: 15, MaxUses: 4})
	if err != nil {
		t.Fatal(err)
	}
	_, grant, err := service.IssueScriptShortExchangeTokenWithDB(db, host, "/")
	if err != nil {
		t.Fatal(err)
	}
	exchange, err := service.ExchangeScriptTokenWithDB(db, grant.ShortCode, grant.Token)
	if err != nil {
		t.Fatal(err)
	}
	identity := strings.Repeat("3", 64)
	lease, err := service.ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, exchange.ActivationToken, identity, "127.0.0.1", 10)
	if err != nil {
		t.Fatal(err)
	}
	previous := scriptDB
	scriptDB = func() *gorm.DB { return db }
	t.Cleanup(func() { scriptDB = previous })
	r := gin.New()
	r.Use(ScriptHostBoundary(db))
	r.POST("/api/script-command/:shortCode/heartbeat", HeartbeatScriptRunSession)
	r.POST("/api/script-command/:shortCode/end", EndScriptRunSession)
	post := func(code, action, id string, want int) {
		t.Helper()
		q := httptest.NewRequest("POST", "https://"+host+"/api/script-command/"+code+"/"+action, nil)
		q.RemoteAddr = "127.0.0.1:1024"
		q.Header.Set("Authorization", "Bearer "+lease.Token)
		q.Header.Set("X-Script-Identity", id)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, q)
		if rec.Code != want {
			t.Fatalf("%s received %d, want %d", action, rec.Code, want)
		}
	}
	post(item.ShortCode, "heartbeat", identity, 200)
	hosts := []string{full.Host}
	if _, err = service.UpdateSystemSettingDetailWithDB(db, service.UpdateSystemSettingInput{SiteHosts: &hosts}); err != nil {
		t.Fatal(err)
	}
	post(item.ShortCode, "heartbeat", identity, 200)
	if _, err := service.IssuePublicScriptExchangeTokenByLocatorWithDB(db, full.Host, "/", 0); err == nil {
		t.Fatal("reserved root started a new client")
	}
	rows, err := service.ListUserScriptsWithDB(db, owner, false)
	if err != nil || len(rows) != 1 || rows[0].LauncherAuthorization.Status != "replacement_required" || rows[0].ShortAuthorization.Status != "active" {
		t.Fatal("wrong link paused", err)
	}
	if view.LinkRevision == "" || view.LinkRevision != rows[0].LinkRevision {
		t.Fatal("stale revision after configuration")
	}
	fresh, err := service.ReplaceScriptLinkWithDB(db, owner, item.ID, service.ReplaceScriptLinkInput{Kind: "launcher", Revision: view.LinkRevision})
	if err != nil || fresh.DownloadURL == item.DownloadURL || fresh.DownloadURL == "" || fresh.ShortEntryUsedCount != 1 {
		t.Fatal("launcher replacement failed", err)
	}
	if _, err = service.ReplaceScriptLinkWithDB(db, owner, item.ID, service.ReplaceScriptLinkInput{Kind: "short", Revision: fresh.LinkRevision, Address: "new.lease.example"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err = service.IssueScriptShortExchangeTokenWithDB(db, host, "/"); err == nil {
		t.Fatal("old short host can start a new client")
	}
	preflight := func(want int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodOptions, "https://"+host+"/api/search/health", nil)
		req.Header.Set("Origin", "https://console.example")
		req.Header.Set("Access-Control-Request-Method", http.MethodGet)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("lease preflight got %d, want %d", rec.Code, want)
		}
	}
	preflight(204)
	post(item.ShortCode, "heartbeat", identity, 200)
	post("other", "heartbeat", identity, 404)
	post(item.ShortCode, "heartbeat", strings.Repeat("4", 64), 404)
	post(item.ShortCode, "end", strings.Repeat("4", 64), 404)
	policy.DeniedDomains = []string{host}
	if _, err = service.UpdateScriptDomainSettingsWithDB(db, policy); err != nil {
		t.Fatal(err)
	}
	post(item.ShortCode, "heartbeat", identity, 404)
	policy.DeniedDomains = []string{}
	if _, err = service.UpdateScriptDomainSettingsWithDB(db, policy); err != nil {
		t.Fatal(err)
	}
	post(item.ShortCode, "end", identity, 204)
	post(item.ShortCode, "end", identity, 204)
	post(item.ShortCode, "heartbeat", identity, 404)
	preflight(404)
}
