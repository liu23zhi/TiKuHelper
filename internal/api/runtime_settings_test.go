package api

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/proxysource"
	"github.com/itihey/tikuAdapter/internal/registry"
	"github.com/itihey/tikuAdapter/internal/registry/manager"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/util"
)

func TestRuntimeSettingsAndRotation(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	mg, e := manager.CreateManager()
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = mg.CloseManager() })
	d := mg.GetDB()
	var admin entity.User
	if e = d.First(&admin, 1).Error; e != nil {
		t.Fatal(e)
	}
	token := util.GenerateJwtForUser(1, admin.Password)
	router := gin.New()
	SetAPIRouter(router)
	signWebUIForTest(t, router, 1, token)
	call := func(method, url string, body any, code int) string {
		return webAccountRequest(t, router, token, method, url, body, code).Body.String()
	}
	if !strings.Contains(call("GET", "/api/admin/security-status?prompt=1", nil, 200), `"defaultAdminCredential":true`) {
		t.Fatal("missing reminder")
	}
	call("POST", "/api/admin/initial-password", map[string]any{"skip": true}, 200)
	if !strings.Contains(call("GET", "/api/admin/security-status?prompt=1", nil, 200), `"defaultAdminCredential":false`) {
		t.Fatal("prompt repeated after skip")
	}
	call("PUT", "/api/system-settings", map[string]any{"recordEmptyAnswer": true, "siteHosts": []string{"TIKU.example.test.", "[fd00::1]"}, "trustedProxies": []string{"203.0.113.7", "2001:db8::1"}}, 200)
	if !service.IsConfiguredSiteAuthority("tiku.example.test:1234") || !service.IsConfiguredSiteAuthority("[fd00::1]:8060") || !service.GetRecordEmptyAnswerWithDB(d) {
		t.Fatal("settings not active")
	}
	call("PUT", "/api/system-settings", map[string]any{"siteHosts": []string{"*.example.test"}, "recordEmptyAnswer": false}, 400)
	call("PUT", "/api/system-settings", map[string]any{"trustedProxies": []string{"bogus"}}, 400)
	call("PUT", "/api/system-settings", map[string]any{"siteName": "other setting"}, 200)
	var settings service.SystemSettingDetail
	if e := json.Unmarshal([]byte(call("GET", "/api/system-settings", nil, 200)), &settings); e != nil || len(settings.SiteHosts) != 2 || len(settings.TrustedProxies) != 2 || !settings.RecordEmptyAnswer {
		t.Fatal("lost runtime settings")
	}
	const proxyURL = "/api/system-settings?view=trusted-proxies-status"
	checkProxy := func(want string) {
		t.Helper()
		var result map[string]json.RawMessage
		if err := json.Unmarshal([]byte(call("GET", proxyURL, nil, 200)), &result); err != nil || len(result) != 2 ||
			string(result["trustedProxies"]) != `["203.0.113.7","2001:db8::1"]` || string(result["trustedProxiesStatus"]) != `"`+want+`"` {
			t.Fatalf("expected only the current proxy list and status %s", want)
		}
	}
	proxysource.ReportDirect(nil, false, false)
	checkProxy("saved")
	proxysource.ReportDirect(nil, true, false)
	checkProxy("failed")
	proxysource.ReportDirect(settings.TrustedProxies, false, false)
	checkProxy("active")
	if err := d.Model(&entity.SystemSetting{}).Where(map[string]any{"key": proxysource.SettingKey}).Update("value", "invalid").Error; err != nil {
		t.Fatal(err)
	}
	call("GET", proxyURL, nil, 503)
	var degraded service.SystemSettingDetail
	if err := json.Unmarshal([]byte(call("GET", "/api/system-settings", nil, 200)), &degraded); err != nil || len(degraded.TrustedProxies) != 0 || degraded.TrustedProxiesStatus != "failed" {
		t.Fatalf("GET /api/system-settings should stay accessible on corrupt trusted_proxies: %+v err=%v", degraded, err)
	}
	if err := d.Model(&entity.SystemSetting{}).Where(map[string]any{"key": proxysource.SettingKey}).Update("value", "[]").Error; err != nil {
		t.Fatal(err)
	}
	const savedOrigin = `"serverAddress":"https://tiku.example.test:9443"`
	resp := call("PUT", "/api/script-domain-settings", map[string]any{
		"serverAddress":     "TIKU.Example.Test:9443/",
		"deniedDomains":     []string{"denied.example.test"},
		"reservedSiteHosts": []string{"forged.test"},
		"domains":           []string{"*.example.test", "tiku.example.test/*"},
	}, 200)
	if strings.Contains(resp, "forged.test") || !strings.Contains(resp, "reservedSiteHosts") || !strings.Contains(resp, `"tiku.example.test"`) {
		t.Fatal("bad read-only overlay")
	}
	if !strings.Contains(resp, savedOrigin) {
		t.Fatal("script server address missing or not normalized")
	}
	call("PUT", "/api/script-domain-settings", map[string]any{"serverAddress": "http://example.test"}, 400)
	call("PUT", "/api/script-domain-settings", map[string]any{"allowFullNeverExpire": false}, 200)
	if !strings.Contains(call("GET", "/api/script-domain-settings", nil, 200), savedOrigin) {
		t.Fatal("script server address lost after a rejected or partial update")
	}
	options := call("GET", "/api/script-domain-formats", nil, 200)
	if strings.Contains(options, "tiku.example.test/*") || !strings.Contains(options, "*.example.test") || strings.Contains(options, "serverAddress") {
		t.Fatal("wildcard or server incorrectly filtered")
	}
	var previous entity.SystemSetting
	d.Where(map[string]any{"key": registry.JWTSecretSettingKey}).First(&previous)
	rotate := call("POST", "/api/admin/system-settings/rotate-jwt-secret", nil, 200)
	call("GET", "/api/system-settings", nil, 401)
	call("GET", proxyURL, nil, 401)
	token = util.GenerateJwtForUser(1, admin.Password)
	read := call("GET", "/api/system-settings", nil, 200)
	var current entity.SystemSetting
	d.Where(map[string]any{"key": registry.JWTSecretSettingKey}).First(&current)
	if previous.Value == current.Value || strings.Contains(rotate+read, current.Value) || strings.Contains(rotate+read, previous.Value) {
		t.Fatal("rotation failed or leaked credentials")
	}
	for _, invalid := range []string{"   ", " 123456 ", " " + strings.Repeat("字", 24)} {
		call("POST", "/api/admin/initial-password", map[string]any{"password": invalid}, 400)
	}
	// Login uses the original submitted bytes, including password-manager whitespace.
	const chosen = " New-Synthetic-Password1!　"
	call("POST", "/api/admin/initial-password", map[string]any{"password": chosen}, 200)
	call("GET", "/api/user/info", nil, 401)
	d.First(&admin, 1)
	if match, _ := util.VerifyPassword(admin.Password, chosen); !match {
		t.Fatal("new password not persisted verbatim")
	}
	if match, _ := util.VerifyPassword(admin.Password, strings.TrimSpace(chosen)); match {
		t.Fatal("trimmed password accepted")
	}
}
