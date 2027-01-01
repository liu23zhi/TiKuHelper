package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

func TestScriptLaunchersStayPowerShell2Compatible(t *testing.T) {
	bootstrap := buildScriptBootstrap("https://a.a.com", "a", "short-lived")
	for _, fragment := range []string{"New-Object Net.WebClient", "DownloadString", "X-Script-Token"} {
		if !strings.Contains(bootstrap, fragment) {
			t.Fatalf("bootstrap missing %q: %s", fragment, bootstrap)
		}
	}
	for _, incompatible := range []string{"Invoke-RestMethod", "ConvertFrom-Json", "ConvertTo-Json"} {
		if strings.Contains(bootstrap, incompatible) {
			t.Fatalf("PowerShell 2 bootstrap must not use %q: %s", incompatible, bootstrap)
		}
	}

	payload := buildScriptPayload("https://a.a.com", "a", "/api/script-command/a/file", "tk_secret", "eyJzZXR0aW5ncyI6e30=")
	for _, fragment := range []string{"DownloadFile", "CXPLUS_SCRIPT_BOOTSTRAP_B64", "Start-Process", "WaitForExit", "Remove-Item", "X-Script-Activation"} {
		if !strings.Contains(payload, fragment) {
			t.Fatalf("payload missing %q: %s", fragment, payload)
		}
	}
	for _, incompatible := range []string{"Invoke-RestMethod", "ConvertFrom-Json", "ConvertTo-Json"} {
		if strings.Contains(payload, incompatible) {
			t.Fatalf("PowerShell 2 payload must not use %q: %s", incompatible, payload)
		}
	}
}

func TestScriptBootstrapUsesConfiguredHTTPSOriginAndHeaderCapability(t *testing.T) {
	db := newSearchControllerTestDB(t)
	owner := seedControllerUser(t, db, 0, "launcher-http-fixture", "user")
	admin := seedControllerUser(t, db, 0, "launcher-admin-fixture", "admin")
	if err := db.Model(&owner).Updates(map[string]any{"balance": 20, "phone": "13800000000", "wechat_id": "synthetic-launcher-owner"}).Error; err != nil {
		t.Fatal(err)
	}
	version, err := service.UploadScriptVersionWithDB(db, admin, "fixture-v1", "fixture.exe", []byte("MZfixture"))
	if err != nil {
		t.Fatal(err)
	}
	item, err := createSignedScriptFixture(t, db, owner, service.CreateUserScriptInput{Name: "fixture", VersionID: version.ID, BaseDomain: "fixture.test"})
	if err != nil {
		t.Fatal(err)
	}
	if item.CompatibilityCommand != "" || item.Commands == nil || !strings.Contains(item.Command, "TikuBootstrap") {
		t.Fatalf("legacy compatibility command must be empty and v2 command set present: compat=%q cmd=%q", item.CompatibilityCommand, item.Command)
	}
	previousDB := scriptDB
	scriptDB = func() *gorm.DB { return db }
	defer func() { scriptDB = previousDB }()
	router := gin.New()
	router.GET("/api/script-command/:shortCode/bootstrap", ScriptBootstrap)
	route := "/api/script-command/" + item.ShortCode + "/bootstrap"
	req := httptest.NewRequest(http.MethodGet, route, nil)
	req.Host = item.ShortCode + ".fixture.test"
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	if res.Code != http.StatusGone || res.Header().Get("Cache-Control") != "no-store" || !strings.Contains(res.Body.String(), "SCRIPT_LEGACY_PROTOCOL_DISABLED") {
		t.Fatalf("retired /bootstrap must return 410 Gone with no-store, got HTTP %d: %s", res.Code, res.Body.String())
	}
}
