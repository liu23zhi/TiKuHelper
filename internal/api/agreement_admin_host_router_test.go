package api

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/controller"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry/manager"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/util"
)

func TestAgreementAdminReadsOnOrdinaryWebHosts(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	m, err := manager.CreateManager()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.CloseManager() })
	db := m.GetDB()
	const platform = "platform.fixture.invalid"
	const standalone = "standalone.fixture.invalid"
	const dedicated = "script.fixture.invalid"
	const adminPath = "/api/admin/agreements"
	const releases = adminPath + "/releases"
	const template = adminPath + "/templates/diagnostics-v1"
	if err := service.ConfigureSiteHosts([]string{platform}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.ConfigureSiteHosts(nil) })
	if err := db.Create(&entity.ScriptAddressReservation{
		AddressKey: fmt.Sprintf("%x", sha256.Sum256([]byte(dedicated+"\x00"))),
		Kind:       "short", ScriptID: 900,
	}).Error; err != nil {
		t.Fatal(err)
	}
	token := func(id int32, role string) string {
		t.Helper()
		u := entity.User{ID: id, Username: "agreement-fixture-" + role, Role: role, Status: "enabled",
			Password: "fixture-only-password", LoginSessionID: "fixture-session-" + role}
		if err := db.Create(&u).Error; err != nil {
			t.Fatal(err)
		}
		store := service.AgreementStore{DB: db, Scope: service.AgreementWebUI}
		r, e := store.Current()
		if e != nil {
			t.Fatal(e)
		}
		if _, e = store.AcceptWebAgreement(service.WebAgreementPrincipal{UserID: id}, r.Version, service.AgreementContentHash(r.Body), time.Now().UTC(), "127.0.0.1"); e != nil {
			t.Fatal(e)
		}
		return util.GenerateJwtForUserSession(u.ID, u.Password, u.LoginSessionID)
	}
	admin, member := token(901, "admin"), token(902, "user")
	r := gin.New()
	if err := r.SetTrustedProxies([]string{"127.0.0.1/32"}); err != nil {
		t.Fatal(err)
	}
	r.Use(controller.ScriptHostBoundary(db), controller.AgreementSourcePolicy([]string{"127.0.0.1/32"}, true))
	SetAPIRouter(r)
	req := func(host, path, cookie, site string, source bool) *httptest.ResponseRecorder {
		q := httptest.NewRequest(http.MethodGet, "https://"+host+path, nil)
		q.RemoteAddr = "127.0.0.1:5118"
		if source {
			q.Header.Set("Forwarded", "by=_tiku_agreement_gateway")
			q.Header.Set("X-Forwarded-For", "192.0.2.53")
		}
		if cookie != "" {
			q.AddCookie(&http.Cookie{Name: "tiku_token", Value: cookie})
			q.Header.Set("Sec-Fetch-Site", site)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, q)
		return w
	}
	check := func(host, path, token, site string, source bool, status int) *httptest.ResponseRecorder {
		t.Helper()
		w := req(host, path, token, site, source)
		if w.Code != status {
			t.Errorf("%s %s got HTTP %d, want %d: %s", host, path, w.Code, status, w.Body)
		}
		return w
	}
	check(standalone, "/api/user/info", admin, "same-origin", true, http.StatusOK)
	for _, path := range []string{template, releases} {
		check(standalone, path, "", "", true, http.StatusUnauthorized)
		check(standalone, path, member, "same-origin", true, http.StatusForbidden)
		check(standalone, path, admin, "cross-site", true, http.StatusForbidden)
		check(dedicated, path, admin, "same-origin", true, http.StatusNotFound)
		w := check(standalone, path, admin, "same-origin", false, http.StatusServiceUnavailable)
		if w.Code == http.StatusServiceUnavailable {
			var failure struct{ Code string }
			if err := json.Unmarshal(w.Body.Bytes(), &failure); err != nil || failure.Code != "source_unavailable" {
				t.Errorf("%s must still require verified audit source: %s", path, w.Body)
			}
		}
	}
	builtIn := requireBuiltInAgreementRelease(t, db)
	// Only configured native hosts expose this public native endpoint;
	// the standalone WebUI host instead uses its web-consent endpoint.
	check(standalone, "/api/agreements/current", "", "", true, http.StatusNotFound)

	// Verify both reads on the original configured host, as well as on the
	// normal login host that does not need a native client allow-list entry.
	for _, host := range []string{platform, standalone, "localhost:8060"} {
		t.Run(host, func(t *testing.T) {
			for _, path := range []string{template, releases} {
				w := req(host, path, admin, "same-origin", true)
				if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" {
					t.Errorf("%s got HTTP %d, want uncached HTTP 200: %s", path, w.Code, w.Body)
					continue
				}
				if path == template {
					var content entity.AgreementContent
					if err := json.Unmarshal(w.Body.Bytes(), &content); err != nil ||
						content.Version != builtIn.Version || content.Body != builtIn.Body || content.Summary != builtIn.Summary ||
						service.AgreementContentHash(content.Body) != service.ExtensionAgreementHash {
						t.Error("response did not return the exact approved editable template")
					}
				} else {
					var history []entity.AgreementRelease
					if err := json.Unmarshal(w.Body.Bytes(), &history); err != nil || len(history) != 1 ||
						history[0].ID != builtIn.ID || history[0].Version != builtIn.Version || history[0].Body != "" {
						t.Errorf("initial history must contain the built-in release summary: %s", w.Body)
					}
				}
			}
		})
	}

	store := service.AgreementStore{DB: db, Scope: service.ClientKindExtension}
	d, err := store.SaveDraft(0, 0, entity.AgreementContent{Version: "fixture-release", Summary: "fixture summary", Body: "fixture body"})
	if err != nil {
		t.Fatal(err)
	}
	r1, err := store.Publish(d.ID, d.Revision)
	if err != nil {
		t.Fatal(err)
	}
	w := check(standalone, releases+"?limit=26&offset=0", admin, "same-origin", true, http.StatusOK)
	if w.Code == http.StatusOK {
		var got []entity.AgreementRelease
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got) != 2 ||
			got[0].ID != r1.ID || got[0].Version != "fixture-release" || got[0].Body != "" ||
			got[1].ID != builtIn.ID || got[1].Version != builtIn.Version || got[1].Body != "" {
			t.Errorf("history must include current and built-in releases without full bodies: %s", w.Body)
		}
	}
	var audits int64
	if err := db.Model(&entity.Log{}).Where("module = ? AND action = ? AND user_id = ? AND client_ip = ?", "agreement", 3, 901, "192.0.2.53").Count(&audits).Error; err != nil || audits != 7 {
		t.Errorf("expected all seven successful admin reads to have verified audit source; got %d (%v)", audits, err)
	}
}
