package controller

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

func TestLongLocatorStartsWithoutHeaderAndLegacyHeaderRemainsCompatible(t *testing.T) {
	db := newSearchControllerTestDB(t)
	owner := seedControllerUser(t, db, 0, "compact-owner", "user")
	admin := seedControllerUser(t, db, 0, "compact-admin", "admin")
	if err := db.Model(&owner).Updates(map[string]any{"balance": 100, "phone": "13800000000", "wechat_id": "compact-fixture"}).Error; err != nil {
		t.Fatal(err)
	}
	version, err := service.UploadScriptVersionWithDB(db, admin, "compact-v1", "fixture.exe", []byte("MZfixture"))
	if err != nil {
		t.Fatal(err)
	}
	item, err := createSignedScriptFixture(t, db, owner, service.CreateUserScriptInput{Name: "compact", VersionID: version.ID, LauncherOrigin: &service.ScriptLauncherOrigin{Host: "fixture.invalid", HTTPS: true}})
	if err != nil {
		t.Fatal(err)
	}
	match := regexp.MustCompile(`--entry '(https://[^']+)'`).FindStringSubmatch(item.Command)
	if len(match) != 2 || strings.Contains(item.Command, "iex(irm") || strings.Contains(item.Command, "-WindowStyle Hidden") {
		t.Fatalf("expected v2 TikuBootstrap bearer UUID URL, got %s", item.Command)
	}
	address, err := url.Parse(match[1])
	if err != nil || address.RawQuery != "" || strings.Contains(item.Command, "X-Script-Launcher") {
		t.Fatal("new long command leaked its credential outside the random UUID address")
	}
	previous := scriptDB
	scriptDB = func() *gorm.DB { return db }
	t.Cleanup(func() { scriptDB = previous })
	router := gin.New()
	router.NoRoute(func(c *gin.Context) {
		if !servePublicScriptBootstrap(c) {
			c.Status(404)
		}
	})
	callAtHost := func(method, raw, host, header string, v2 bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, raw, nil)
		req.Host = host
		if header != "" {
			req.Header.Set(service.ScriptLauncherHeader, header)
		}
		if v2 {
			req.Header.Set(service.ScriptProtocolHeader, service.ScriptProtocolV2)
		}
		if method == http.MethodPost {
			req.Header.Set(service.ScriptStartHeader, service.ScriptStartHeaderValue)
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		return response
	}
	public := *address
	public.RawQuery = ""
	if wrongHost := callAtHost(http.MethodGet, public.String(), "wrong.fixture.invalid", "", true); wrongHost.Code != http.StatusNotFound {
		t.Fatalf("wrong host started locator: %d", wrongHost.Code)
	}
	if legacyGet := callAtHost(http.MethodGet, public.String(), address.Host, "", false); legacyGet.Code != http.StatusGone {
		t.Fatalf("legacy GET without v2 protocol must return 410 Gone: %d", legacyGet.Code)
	}
	response := callAtHost(http.MethodGet, public.String(), address.Host, "", true)
	if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "no-store" || response.Header().Get("Referrer-Policy") != "no-referrer" || !strings.Contains(response.Body.String(), `"protocol":2`) {
		t.Fatalf("v2 UUID bearer locator GET should return JSON discovery: %d %s", response.Code, response.Body.String())
	}
	if strings.Contains(response.Body.String(), item.AccessKey) {
		t.Fatal("bootstrap response exposed the script access key")
	}
	postResp := callAtHost(http.MethodPost, public.String(), address.Host, "", true)
	if postResp.Code != http.StatusOK || !strings.Contains(postResp.Body.String(), "/exchange-bootstrap-v2") {
		t.Fatalf("v2 UUID bearer locator POST failed: %d %s", postResp.Code, postResp.Body.String())
	}
	if err := db.Model(&entity.ScriptExchangeToken{}).Where("script_id = ?", item.ID).Update("used_at", db.NowFunc()).Error; err != nil {
		t.Fatal(err)
	}
	// Legacy X-Script-Launcher header capability is retired (410 Gone).
	if legacyHeader := callAtHost(http.MethodPost, public.String(), address.Host, "legacy-capability", true); legacyHeader.Code != http.StatusGone {
		t.Fatalf("legacy header authorization must be retired with 410 Gone: %d", legacyHeader.Code)
	}
	if _, err := service.ConfigureScriptLauncherAuthorizationWithDB(db, owner, item.ID, service.ConfigureScriptShortAuthorizationInput{Enabled: false}); err != nil {
		t.Fatal(err)
	}
	if response = callAtHost(http.MethodGet, public.String(), address.Host, "", true); response.Code != http.StatusNotFound {
		t.Fatalf("revoked UUID URL survived: %d", response.Code)
	}
}
