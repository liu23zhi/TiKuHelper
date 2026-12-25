package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
)

func TestScriptReadyOnIssuedScriptHost(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	f := scriptReadyRouter(t, false)
	db := f.db
	const host = "course.script-ready.test"
	const short = "start.script-ready.test"
	owner := entity.User{ID: readyOwner}
	if err := db.Model(&owner).Updates(map[string]any{"phone": "13800000951", "wechat_id": "diagnostic-lease-host"}).Error; err != nil {
		t.Fatal(err)
	}
	policy := service.ScriptDomainSettings{Domains: []string{"*.script-ready.test", "fixture.invalid/*", "course.script-ready.test/*"}}
	if _, err := service.UpdateScriptDomainSettingsWithDB(db, policy); err != nil {
		t.Fatal(err)
	}
	var prior entity.UserScript
	if err := db.First(&prior, f.session.ScriptID).Error; err != nil {
		t.Fatal(err)
	}
	for _, site := range []string{short, host} {
		path := "/"
		if site == host {
			path = "/ready-command"
		}
		item, err := createSignedScriptFixture(t, db, owner, service.CreateUserScriptInput{
			Name: "private readiness " + site, VersionID: prior.VersionID, DomainFormat: "*.script-ready.test",
			LauncherOrigin: &service.ScriptLauncherOrigin{Host: "fixture.invalid", HTTPS: true},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := service.ConfigureScriptShortAuthorizationWithDB(db, owner, item.ID, service.ConfigureScriptShortAuthorizationInput{
			Enabled: true, Address: site + strings.TrimSuffix(path, "/"), DurationMinutes: 10,
		}); err != nil {
			t.Fatal(err)
		}
		_, issued, err := service.IssueScriptShortExchangeTokenWithDB(db, site, path)
		if err != nil || issued.LaunchOrigin != "https://"+site {
			t.Fatal("unexpected short-address origin", err)
		}
		activation, err := service.ExchangeScriptTokenWithDB(db, issued.ShortCode, issued.Token)
		if err != nil {
			t.Fatal(err)
		}
		f.identity = strings.Repeat("82", 32)
		f.lease, err = service.ActivateLeasedScriptRunSessionWithDB(db, issued.ShortCode, activation.ActivationToken, f.identity, "127.0.0.1", 5)
		if err != nil {
			t.Fatal(err)
		}
		build := func(method, body string) *http.Request {
			req := f.request(method, body)
			req.Host, req.URL.Host = site, site
			return req
		}
		// This exception covers neither generic log upload nor device
		// enrollment, and never trusts a different script or a forwarded host.
		for _, p := range []string{"/api/extension-logs/batches", "/api/agreements/devices"} {
			req := build("POST", "{}")
			req.URL.Path = p
			f.call(t, req, 404)
		}
		bad := build("GET", "")
		bad.Header.Set("X-Script-Identity", strings.Repeat("ff", 32))
		f.call(t, bad, 404)
		other := build("POST", readyBody)
		other.Host, other.URL.Host = "unrelated.invalid", "unrelated.invalid"
		other.Header.Set("X-Forwarded-Host", site)
		f.call(t, other, 404)
		if data := f.call(t, build("GET", ""), 200); !strings.Contains(data, readyHash) {
			t.Fatal("missing readiness grant on signed script domain")
		}
		f.call(t, build("POST", readyBody), 204)
		fullLog := build("POST", "{}")
		fullLog.URL.Path = "/api/extension-logs/script-run-log"
		f.call(t, fullLog, http.StatusBadRequest)
		// Another configured platform must not accept the dedicated lease.
		w := httptest.NewRecorder()
		f.router.ServeHTTP(w, f.request("POST", readyBody))
		if w.Code != 401 && w.Code != 403 && w.Code != 404 {
			t.Fatalf("cross-origin script receipt returned %d", w.Code)
		}
	}
}
