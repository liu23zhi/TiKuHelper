package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

func TestPublicScriptEntriesCountOnlySuccessfulActivation(t *testing.T) {
	for _, entry := range []string{"short-root", "short-path", "long"} {
		t.Run(entry, func(t *testing.T) {
			db := newSearchControllerTestDB(t)
			owner := seedControllerUser(t, db, 0, "start-owner", "user")
			admin := seedControllerUser(t, db, 0, "start-admin", "admin")
			if err := db.Model(&owner).Updates(map[string]any{"balance": 100, "phone": "13800000000", "wechat_id": "start-fixture"}).Error; err != nil {
				t.Fatal(err)
			}
			if _, err := service.UpdateScriptDomainSettingsWithDB(db, service.ScriptDomainSettings{Domains: []string{"*.start.test", "site.start.test/*"}}); err != nil {
				t.Fatal(err)
			}
			version, err := service.UploadScriptVersionWithDB(db, admin, "start-v1", "fixture.exe", []byte("MZfixture"))
			if err != nil {
				t.Fatal(err)
			}
			script, err := createSignedScriptFixture(t, db, owner, service.CreateUserScriptInput{Name: "start", VersionID: version.ID, DomainFormat: "*.start.test", LauncherOrigin: &service.ScriptLauncherOrigin{Host: "site.start.test", HTTPS: true}})
			if err != nil {
				t.Fatal(err)
			}
			input := service.ConfigureScriptShortAuthorizationInput{Enabled: true, DurationMinutes: 5, MaxUses: 1}
			var view service.ScriptShortAuthorizationView
			if entry == "long" {
				view, err = service.ConfigureScriptLauncherAuthorizationWithDB(db, owner, script.ID, input)
			} else {
				input.Address = map[string]string{"short-root": "quick.start.test", "short-path": "site.start.test/quick"}[entry]
				view, err = service.ConfigureScriptShortAuthorizationWithDB(db, owner, script.ID, input)
			}
			if err != nil {
				t.Fatal(err)
			}
			address, err := url.Parse(view.Address)
			if err != nil {
				t.Fatal(err)
			}
			previous := scriptDB
			scriptDB = func() *gorm.DB { return db }
			t.Cleanup(func() { scriptDB = previous })
			router := gin.New()
			router.Use(ScriptHostBoundary(db), ScriptPublicHostMiddleware)
			router.POST("/api/script-command/:shortCode/exchange-bootstrap-v2", ScriptExchangeBootstrapV2)
			router.GET("/api/script-command/:shortCode/file", ScriptBinaryDownload)
			router.POST("/api/script-command/:shortCode/activate", ActivateScriptRunSession)
			router.NoRoute(func(c *gin.Context) {
				if !ScriptPublicPath(c) {
					c.Status(http.StatusNotFound)
				}
			})
			call := func(method, target string, headers map[string]string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(method, target, nil)
				req.RemoteAddr = "127.0.0.1:12345"
				for name, value := range headers {
					req.Header.Set(name, value)
				}
				res := httptest.NewRecorder()
				router.ServeHTTP(res, req)
				return res
			}
			checkBudget := func(want int64) {
				t.Helper()
				var current entity.UserScript
				if err := db.First(&current, script.ID).Error; err != nil {
					t.Fatal(err)
				}
				full, short := int64(0), want
				if entry == "long" {
					full, short = want, 0
				}
				if current.LauncherUsedCount != full || current.ShortEntryUsedCount != short {
					t.Fatalf("budget = full:%d short:%d, want full:%d short:%d", current.LauncherUsedCount, current.ShortEntryUsedCount, full, short)
				}
			}
			if legacy := call(http.MethodGet, view.Address, nil); legacy.Code != http.StatusGone {
				t.Fatalf("legacy GET without v2 header = %d, want 410", legacy.Code)
			}
			for range 2 {
				res := call(http.MethodGet, view.Address, map[string]string{service.ScriptProtocolHeader: service.ScriptProtocolV2})
				if res.Code != 200 || !strings.Contains(res.Body.String(), `"protocol":2`) || strings.Contains(res.Body.String(), "X-Script-Token") || res.Header().Get("Cache-Control") != "no-store" {
					t.Fatalf("v2 GET should only return tokenless JSON discovery: %d %s", res.Code, res.Body.String())
				}
				checkBudget(0)
			}
			var count int64
			if err := db.Model(&entity.ScriptExchangeToken{}).Where("script_id = ?", script.ID).Count(&count).Error; err != nil || count != 0 {
				t.Fatalf("GET wrote %d tickets: %v", count, err)
			}
			headers := map[string]string{"X-Script-Start": "1", service.ScriptProtocolHeader: service.ScriptProtocolV2}
			if res := call(http.MethodPost, view.Address, nil); res.Code != 404 {
				t.Fatalf("POST without marker = %d", res.Code)
			}
			if res := call(http.MethodPost, strings.Replace(view.Address, "https://", "http://", 1), headers); res.Code != http.StatusForbidden && res.Code != http.StatusNotFound {
				t.Fatalf("POST over cleartext = %d, want 403 or 404", res.Code)
			}
			api := address.Scheme + "://" + address.Host + "/api/script-command/" + script.ShortCode
			ticket := func() string {
				res := call(http.MethodPost, view.Address, headers)
				var boot struct {
					ExchangeURL string `json:"exchangeUrl"`
					Token       string `json:"token"`
				}
				if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &boot) != nil || boot.Token == "" {
					t.Fatalf("start POST did not return a v2 exchange ticket: %d %s", res.Code, res.Body.String())
				}
				res = call(http.MethodPost, boot.ExchangeURL, map[string]string{"X-Script-Token": boot.Token, service.ScriptProtocolHeader: service.ScriptProtocolV2})
				var manifest struct {
					ActivationToken string `json:"activationToken"`
				}
				if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &manifest) != nil || manifest.ActivationToken == "" {
					t.Fatalf("v2 exchange POST did not return an activation ticket: %d %s", res.Code, res.Body.String())
				}
				return manifest.ActivationToken
			}
			first, second := ticket(), ticket()
			if res := call(http.MethodGet, api+"/file", map[string]string{"X-Script-Activation": first}); res.Code != 200 || res.Body.String() != "MZfixture" {
				t.Fatalf("file GET = %d", res.Code)
			}
			activate := func(ticket, identity string) *httptest.ResponseRecorder {
				return call(http.MethodPost, api+"/activate", map[string]string{"X-Script-Activation": ticket, "X-Script-Identity": identity})
			}
			if res := activate(first, ""); res.Code == 200 {
				t.Fatal("activation without identity succeeded")
			}
			checkBudget(0)
			identity := strings.Repeat("ab", 32)
			active := activate(first, identity)
			if active.Code != 200 {
				t.Fatalf("valid activation = %d: %s", active.Code, active.Body.String())
			}
			checkBudget(1)
			if res := activate(first, identity); res.Code != 200 || res.Body.String() != active.Body.String() {
				t.Fatalf("same-device retry should return the original session: %d", res.Code)
			}
			if res := activate(second, strings.Repeat("cd", 32)); res.Code != 404 {
				t.Fatalf("pending second ticket exceeded one-run limit: %d", res.Code)
			}
			if res := call(http.MethodPost, view.Address, headers); res.Code != 404 {
				t.Fatalf("exhausted start = %d", res.Code)
			}
			checkBudget(1)
			t.Log("v2 GET 200 / 0 tickets / 0 uses; two start POSTs, exchange/download and failed activation / 0 uses; activation 200 and same-device retry 200 / 1 use; second activation and exhausted POST 404 / 1 use")
		})
	}
}
