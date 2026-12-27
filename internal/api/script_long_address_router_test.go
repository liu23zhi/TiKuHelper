package api

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	f01static "github.com/itihey/tikuAdapter/internal/api/testdata/f01static"
	"github.com/itihey/tikuAdapter/internal/controller"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry/manager"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/util"
)

func TestScriptLongAddressOrdinaryAPIRoute(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	mgr, err := manager.CreateManager()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mgr.CloseManager() })
	db := mgr.GetDB()
	const site = "web-ui.example.test"
	const dedicated = "dedicated.fixture.test"
	const linkID = "0123456789abcdef0123456789abcdef"
	const path = "/api/script-long-addresses/9123/" + linkID
	if err := service.ConfigureSiteHosts([]string{site}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.ConfigureSiteHosts(nil) })
	if err := db.Create(&entity.ScriptAddressReservation{
		AddressKey: fmt.Sprintf("%x", sha256.Sum256([]byte(dedicated+"\x00"))),
		Kind:       "short", ScriptID: 9090,
	}).Error; err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(controller.ScriptHostBoundary(db), controller.AgreementSourcePolicy(nil, false))
	SetAPIRouter(router)
	index, err := f01static.Files.ReadFile("dist/index.html")
	if err != nil {
		t.Fatal(err)
	}
	SetWebRouter(f01static.Files, index, router)

	account := func(id int32, role string) string {
		t.Helper()
		u := entity.User{ID: id, Username: fmt.Sprintf("long-address-test-%d", id), Role: role, Status: "enabled", Password: "fixture-only"}
		if err := db.Create(&u).Error; err != nil {
			t.Fatal(err)
		}
		return util.GenerateJwtForUser(u.ID, u.Password)
	}
	owner, other, admin := account(771, "user"), account(772, "user"), account(773, "admin")
	callOrigin := func(method, origin, route, token string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest("GET", origin+route, nil)
		req.Method = method
		if token != "" {
			req.Header.Set("Sec-Fetch-Site", "same-origin")
			req.AddCookie(&http.Cookie{Name: "tiku_token", Value: token})
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != want || w.Header().Get("Location") != "" {
			t.Fatalf("%s %s%s returned %d, want %d without redirect", method, origin, route, w.Code, want)
		}
		return w
	}
	call := func(method, host, route, token string, want int) *httptest.ResponseRecorder {
		t.Helper()
		return callOrigin(method, "https://"+host, route, token, want)
	}
	preflight := call("OPTIONS", site, path, "", 204)
	if !strings.Contains(preflight.Header().Get("Access-Control-Allow-Methods"), "PATCH") {
		t.Fatal("preflight omitted a supported method")
	}
	call("PROPFIND", site, path, "", 401)
	call("GET", site, path, "", 401)
	call("PROPFIND", site, path, owner, 403)
	call("GET", site, path, owner, 403)
	signWebUIForTest(t, router, 771, owner)
	signWebUIForTest(t, router, 772, other)
	signWebUIForTest(t, router, 773, admin)

	now := time.Now().UTC().Truncate(time.Second)
	firstEnd, lastEnd := now.Add(time.Hour), now.Add(4*time.Hour)
	windows, err := json.Marshal([]service.ScriptAuthorizationWindow{
		{StartsAt: now.Add(-time.Hour), ExpiresAt: firstEnd},
		{StartsAt: now.Add(3 * time.Hour), ExpiresAt: lastEnd},
	})
	if err != nil {
		t.Fatal(err)
	}
	script := entity.UserScript{
		ID: 9123, LongAddressID: linkID, UserID: 771, Name: "private-name", Description: "private-description",
		Parameters: "private-settings", AccessKey: "private-value", Instruction: "private-instruction",
		BaseDomain: "unrelated.fixture.test", ShortCode: "synthetic9123", Enabled: true,
		LauncherWindows: string(windows), LauncherExpiresAt: &lastEnd, LauncherMaxUses: 3, LauncherUsedCount: 1,
	}
	if err := db.Create(&script).Error; err != nil {
		t.Fatal(err)
	}
	if service.ScriptLongAddressPath(script.ID, linkID) != path || !service.IsReservedScriptEntryPath(path) {
		t.Fatal("the long-address route must stay under the reserved API prefix")
	}
	snapshot := func() entity.UserScript {
		t.Helper()
		var stored entity.UserScript
		if err := db.First(&stored, script.ID).Error; err != nil {
			t.Fatal(err)
		}
		for _, model := range []any{&entity.ScriptExchangeToken{}, &entity.ScriptRunSession{}} {
			var n int64
			if err := db.Model(model).Where("script_id = ?", script.ID).Count(&n).Error; err != nil || n != 0 {
				t.Fatalf("unexpected side effects on %T", model)
			}
		}
		return stored
	}
	before := snapshot()
	// The display origin is optional and the short-address templates do not
	// grant or limit access to an account's ordinary API resource.
	unconfigured := call("GET", site, path, owner, 200).Body.String()
	displayOrigin := "https://display.fixture.test:8443"
	setOrigins := func(token, body string, status int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPut, "https://"+site+"/api/script-domain-settings", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https://"+site)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.AddCookie(&http.Cookie{Name: "tiku_token", Value: token})
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		if response.Code != status {
			t.Fatalf("save settings: got %d, want %d", response.Code, status)
		}
	}
	checkDisplay := func(origin string) {
		t.Helper()
		var formats struct {
			ServerAddress string
			Formats       []struct{ Raw string }
		}
		if err := json.Unmarshal(call("GET", site, "/api/script-domain-formats", owner, 200).Body.Bytes(), &formats); err != nil ||
			formats.ServerAddress != origin || len(formats.Formats) != 1 || formats.Formats[0].Raw != "short.fixture.test/*" {
			t.Fatalf("user-facing formats: %+v, %v", formats, err)
		}
		var listed []struct {
			ID          int32
			LongAddress string
		}
		for _, viewer := range []struct{ url, auth string }{{"/api/scripts", owner}, {"/api/scripts?scope=all", admin}} {
			if err := json.Unmarshal(call("GET", site, viewer.url, viewer.auth, 200).Body.Bytes(), &listed); err != nil ||
				len(listed) != 1 || listed[0].ID != script.ID || listed[0].LongAddress != origin+path {
				t.Fatalf("displayed API address for %s: %+v, %v", viewer.url, listed, err)
			}
		}
	}
	setOrigins(owner, `{"serverAddress":"ignored.fixture.test"}`, 403)
	setOrigins(admin, `{"serverAddress":"DISPLAY.fixture.test:8443/","domains":["short.fixture.test/*"]}`, 200)
	checkDisplay(displayOrigin)
	setOrigins(admin, `{"serverAddress":"https://example.test/invalid","domains":[]}`, 400)
	checkDisplay(displayOrigin)
	setOrigins(admin, `{"serverAddress":"https://[2001:db8::7]:9443"}`, 200)
	checkDisplay("https://[2001:db8::7]:9443")
	setOrigins(admin, `{"serverAddress":"192.0.2.7:10443"}`, 200)
	checkDisplay("https://192.0.2.7:10443")
	for _, origin := range []string{"http://127.0.0.1:8060", "http://192.168.1.8:8680", "http://[fd00::8]:8060"} {
		setOrigins(admin, `{"serverAddress":"`+origin+`/"}`, 200)
		checkDisplay(origin)
		callOrigin("GET", origin, path, "", 401)
		callOrigin("GET", origin, path, other, 404)
		if got := callOrigin("GET", origin, path, owner, 200).Body.String(); got != unconfigured {
			t.Fatalf("HTTP changed the status view on %s", origin)
		}
	}
	setOrigins(admin, `{"serverAddress":"http://public.example.test","domains":[]}`, 400)
	checkDisplay("http://[fd00::8]:8060")
	for _, host := range []string{site, "other.fixture.invalid", "display.fixture.test:8443", "short.fixture.test", "192.0.2.7",
		"10.3.2.1:8060", "127.0.0.1:8060", "[2001:db8::7]", "[::1]:9443"} {
		for _, method := range []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "TRACE", "CONNECT", "PROPFIND"} {
			w := call(method, host, path, owner, 200)
			if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Referrer-Policy") != "no-referrer" ||
				!strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") {
				t.Fatalf("unexpected preview headers for %s %s", method, host)
			}
			if method == "HEAD" {
				if w.Body.Len() != 0 {
					t.Fatal("HEAD must have no body")
				}
				continue
			}
			if w.Body.String() != unconfigured {
				t.Fatalf("display configuration changed the status view on %s", host)
			}
			var view map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil || !reflect.DeepEqual(view, map[string]any{
				"maskedIdentity": "****123", "enabled": true, "authorizationStatus": "active", "expiresAt": firstEnd.Format(time.RFC3339),
			}) {
				t.Fatalf("unexpected status representation for %s", host)
			}
		}
	}
	if adminView := call("GET", site, path, admin, 200); adminView.Body.String() != call("GET", site, path, owner, 200).Body.String() {
		t.Fatal("administrator and owner should see the same limited fields")
	}
	for _, method := range []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "TRACE", "CONNECT", "PROPFIND"} {
		call(method, dedicated, path, admin, 404)
		call(method, site, path, other, 404)
		call(method, site, "/api/scripts/10001/long-address", owner, 404)
		for _, id := range []string{"0", "-1", "+9123", "09123", "9123.0", "2147483648", "%39123"} {
			call(method, site, "/api/script-long-addresses/"+id+"/"+linkID, owner, 404)
		}
		for _, decorated := range []string{path + "/", path + "?", path + "?scope=all", path + "/more", strings.Replace(path, "long", "%6cong", 1)} {
			call(method, site, decorated, owner, 404)
		}
	}
	call("GET", site, "/api/scripts/9123/long-address", owner, 404)
	call("POST", site, "/api/script-long-addresses/9123/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", owner, 404)
	// A different site may host the same route, but a browser is not
	// permitted to send an authenticated cross-origin cookie request.
	cross := httptest.NewRequest("GET", "https://"+site+path, nil)
	cross.Header.Set("Origin", displayOrigin)
	cross.AddCookie(&http.Cookie{Name: "tiku_token", Value: owner})
	rejected := httptest.NewRecorder()
	router.ServeHTTP(rejected, cross)
	if rejected.Code != http.StatusForbidden {
		t.Fatalf("cross-origin request returned %d", rejected.Code)
	}
	if !reflect.DeepEqual(snapshot(), before) {
		t.Fatal("address inspection mutated the script")
	}
	if err := db.Model(&script).Updates(map[string]any{"enabled": false, "launcher_windows": "", "launcher_expires_at": nil}).Error; err != nil {
		t.Fatal(err)
	}
	w := call("GET", site, path, owner, 200)
	if !strings.Contains(w.Body.String(), `"authorizationStatus":"disabled"`) || !strings.Contains(w.Body.String(), `"expiresAt":null`) {
		t.Fatal("disabled script or null expiry was not represented")
	}
	if err := db.Model(&script).Update("deleted_at", now).Error; err != nil {
		t.Fatal(err)
	}
	call("GET", site, path, owner, 404)
	call("HEAD", site, path, admin, 404)
}
