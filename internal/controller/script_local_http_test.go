package controller

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

func TestCreateScriptAllowsAutomaticLocalHTTPLaunchers(t *testing.T) {
	cases := []struct {
		name string
		host string
	}{
		{name: "loopback", host: "127.0.0.1:8060"},
		{name: "localhost", host: "localhost:8680"},
		{name: "lan-ipv4", host: "192.168.1.8:8680"},
		{name: "lan-ipv6", host: "[fd00::8]:8060"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db, owner, _, version := localHTTPControllerFixture(t)
			agreement := scriptAgreementFixture(t, db)
			body := fmt.Sprintf(`{"name":"local-http","versionId":%d%s}`, version.ID, agreement)
			req := httptest.NewRequest(http.MethodPost, "http://"+tc.host+"/api/scripts", strings.NewReader(body))
			req.Host = tc.host
			req.RemoteAddr = "192.168.1.20:1234"
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			localHTTPControllerRouter(&owner).ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("HTTP create on %s returned %d: %s", tc.host, rec.Code, rec.Body.String())
			}
			var item service.ScriptListItem
			if err := json.Unmarshal(rec.Body.Bytes(), &item); err != nil {
				t.Fatal(err)
			}
			if item.Scheme != "http" || !strings.HasPrefix(item.DownloadURL, "http://"+tc.host+"/") ||
				item.Commands == nil || !strings.Contains(item.Command, "--entry 'http://"+tc.host+"/") {
				t.Fatalf("local HTTP create did not return a v2 HTTP automatic launcher: scheme=%q url=%q command=%q", item.Scheme, item.DownloadURL, item.Command)
			}
		})
	}
}

func TestCreateScriptRejectsHTTPOnPublicHosts(t *testing.T) {
	for _, host := range []string{"console.test:8680", "8.8.8.8:8680", "localhost.example.com:8680"} {
		t.Run(strings.ReplaceAll(host, ":", "_"), func(t *testing.T) {
			db, owner, _, version := localHTTPControllerFixture(t)
			agreement := scriptAgreementFixture(t, db)
			body := fmt.Sprintf(`{"name":"public-http","versionId":%d%s}`, version.ID, agreement)
			req := httptest.NewRequest(http.MethodPost, "http://"+host+"/api/scripts", strings.NewReader(body))
			req.Host = host
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			localHTTPControllerRouter(&owner).ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "SCRIPT_LAUNCHER_HTTPS_REQUIRED") {
				t.Fatalf("public HTTP host %s returned %d: %s", host, rec.Code, rec.Body.String())
			}
			var count int64
			if err := db.Model(&entity.UserScript{}).Count(&count).Error; err != nil || count != 0 {
				t.Fatalf("public HTTP create left a script: count=%d err=%v", count, err)
			}
		})
	}
}

func TestLocalHTTPLauncherPreviewAndStartUseHTTPWithoutCredentials(t *testing.T) {
	const host = "127.0.0.1:8060"
	db, owner, _, version := localHTTPControllerFixture(t)
	agreement := scriptAgreementFixture(t, db)
	body := fmt.Sprintf(`{"name":"local-bridge","versionId":%d%s}`, version.ID, agreement)
	req := httptest.NewRequest(http.MethodPost, "http://"+host+"/api/scripts", strings.NewReader(body))
	req.Host = host
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	localHTTPControllerRouter(&owner).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("create local script returned %d: %s", rec.Code, rec.Body.String())
	}
	var item service.ScriptListItem
	if err := json.Unmarshal(rec.Body.Bytes(), &item); err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	router.NoRoute(func(c *gin.Context) {
		if !ScriptPublicPath(c) {
			c.Status(http.StatusNotFound)
		}
	})
	legacyPreviewReq := httptest.NewRequest(http.MethodGet, item.DownloadURL, nil)
	legacyPreviewReq.Host = host
	legacyPreviewRec := httptest.NewRecorder()
	router.ServeHTTP(legacyPreviewRec, legacyPreviewReq)
	if legacyPreviewRec.Code != http.StatusGone {
		t.Fatalf("legacy local HTTP preview returned %d, want 410", legacyPreviewRec.Code)
	}
	previewReq := httptest.NewRequest(http.MethodGet, item.DownloadURL, nil)
	previewReq.Host = host
	previewReq.Header.Set(service.ScriptProtocolHeader, service.ScriptProtocolV2)
	previewRec := httptest.NewRecorder()
	router.ServeHTTP(previewRec, previewReq)
	if previewRec.Code != http.StatusOK {
		t.Fatalf("HTTP v2 preview returned %d: %s", previewRec.Code, previewRec.Body.String())
	}
	preview := previewRec.Body.String()
	for _, want := range []string{`"protocol":2`, `"entryUrl":"` + item.DownloadURL + `"`, `"startHeader":"` + service.ScriptStartHeader + `"`} {
		if !strings.Contains(preview, want) {
			t.Fatalf("HTTP v2 preview missing %q: %s", want, preview)
		}
	}
	if strings.Contains(preview, "X-Script-Launcher") || strings.Contains(preview, "X-Script-Token") || strings.Contains(preview, "X-Script-Activation") {
		t.Fatal("uncredentialed HTTP preview leaked credentials")
	}
	startReq := httptest.NewRequest(http.MethodPost, item.DownloadURL, strings.NewReader(""))
	startReq.Host = host
	startReq.Header.Set(service.ScriptStartHeader, service.ScriptStartHeaderValue)
	startReq.Header.Set(service.ScriptProtocolHeader, service.ScriptProtocolV2)
	startRec := httptest.NewRecorder()
	router.ServeHTTP(startRec, startReq)
	if startRec.Code != http.StatusOK {
		t.Fatalf("HTTP v2 start returned %d: %s", startRec.Code, startRec.Body.String())
	}
	exchangeURL := "http://" + host + "/api/script-command/" + item.ShortCode + "/exchange-bootstrap-v2"
	start := startRec.Body.String()
	if !strings.Contains(start, exchangeURL) || !strings.Contains(start, `"protocol":2`) {
		t.Fatalf("HTTP v2 start did not return a local HTTP exchange bootstrap: %s", start)
	}
	if strings.Contains(start, "X-Script-Launcher") || strings.Contains(start, "X-Script-Activation") {
		t.Fatal("header-free HTTP bootstrap leaked reusable credentials")
	}
}

func TestManagedScriptPayloadAllowsOnlyPrivateHTTP(t *testing.T) {
	path := "/api/script-command/fixture/file"
	hash := strings.Repeat("a1", 32)
	for _, origin := range []string{"http://127.0.0.1:8060", "http://localhost:8680", "http://192.168.1.8:8680", "http://[fd00::8]:8060"} {
		payload, err := buildManagedScriptPayload(origin, path, hash, "synthetic-ticket", "fixture-config", false)
		if err != nil || !strings.Contains(payload, origin+path) {
			t.Errorf("private HTTP managed payload %q failed: %v", origin, err)
		}
	}
	for _, origin := range []string{"http://console.test:8680", "http://8.8.8.8:8680"} {
		if _, err := buildManagedScriptPayload(origin, path, hash, "synthetic-ticket", "fixture-config", false); err == nil {
			t.Errorf("public HTTP managed payload %q was accepted", origin)
		}
	}
	if bridge := buildPublicScriptStart("http://127.0.0.1:8060/fixture", ""); bridge == "" {
		t.Fatal("local HTTP bridge was rejected")
	}
}

func TestLocalHTTPConsoleCanInspectLeaseAddress(t *testing.T) {
	for _, tc := range []struct {
		host string
		want bool
	}{{"127.0.0.1:8060", true}, {"localhost:8680", true}, {"192.168.1.8:8680", true}, {"console.test:8680", false}} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "http://"+tc.host+"/api/script-launch/inspect", strings.NewReader(`{}`))
		c.Request.Host = tc.host
		if got := scriptLaunchInspectTransportAllowed(c); got != tc.want {
			t.Errorf("inspect transport on %s = %t, want %t", tc.host, got, tc.want)
		}
	}
}

func localHTTPControllerFixture(t *testing.T) (*gorm.DB, entity.User, entity.User, entity.ScriptVersion) {
	t.Helper()
	db := newSearchControllerTestDB(t)
	if err := db.AutoMigrate(&entity.IdempotencyRecord{}, &entity.ScriptEscrow{}, &entity.ScriptEscrowEntry{}, &entity.ScriptEscrowWork{}); err != nil {
		t.Fatal(err)
	}
	owner := seedControllerUser(t, db, 0, "local-http-owner", "user")
	admin := seedControllerUser(t, db, 0, "local-http-uploader", "admin")
	if err := db.Model(&owner).Updates(map[string]any{"balance": 250, "phone": "13800000000", "wechat_id": "local-http-owner"}).Error; err != nil {
		t.Fatal(err)
	}
	version, err := service.UploadScriptVersionWithDB(db, admin, "fixture", "fixture.exe", []byte("MZfixture"), true)
	if err != nil {
		t.Fatal(err)
	}
	previous := scriptDB
	scriptDB = func() *gorm.DB { return db }
	t.Cleanup(func() { scriptDB = previous })
	return db, owner, admin, version
}

func localHTTPControllerRouter(owner *entity.User) *gin.Engine {
	router := gin.New()
	router.POST("/api/scripts", func(c *gin.Context) { c.Set("user", owner) }, CreateScript)
	return router
}
