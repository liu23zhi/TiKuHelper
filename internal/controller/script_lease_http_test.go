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
