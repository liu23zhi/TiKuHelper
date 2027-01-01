package controller

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/internal/middleware"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/internal/testfixture/agreements"
	"gorm.io/gorm"
)

func setupHTAFixture(t *testing.T) (*gorm.DB, entity.User, entity.User, entity.ScriptVersion, []byte) {
	t.Helper()
	db := newSearchControllerTestDB(t)
	if err := db.AutoMigrate(&entity.IdempotencyRecord{}, &entity.ScriptEscrow{}, &entity.ScriptEscrowEntry{}, &entity.ScriptEscrowWork{}); err != nil {
		t.Fatal(err)
	}
	owner := seedControllerUser(t, db, 0, "hta-owner", "user")
	admin := seedControllerUser(t, db, 0, "hta-admin", "admin")
	if err := db.Model(&owner).Updates(map[string]any{"balance": 500, "phone": "13800000000", "wechat_id": "hta-owner-wx"}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := service.UpdateScriptDomainSettingsWithDB(db, service.ScriptDomainSettings{
		Domains: []string{"*.hta.test", "site.hta.test/*", "port.hta.test:9043/*"},
	}); err != nil {
		t.Fatal(err)
	}
	exeBytes := []byte("MZ-win7-hta-fixture-binary-payload-0123456789")
	version, err := service.UploadScriptVersionWithDB(db, admin, "hta-v1", "fixture.exe", exeBytes, true)
	if err != nil {
		t.Fatal(err)
	}
	previous := scriptDB
	scriptDB = func() *gorm.DB { return db }
	t.Cleanup(func() { scriptDB = previous })
	return db, owner, admin, version, exeBytes
}

func newHTARouter(db *gorm.DB) *gin.Engine {
	r := gin.New()
	r.Use(ScriptHostBoundary(db), ScriptPublicHostMiddleware)
	r.GET("/api/script-command/:shortCode/exchange-script", ScriptExchangeScript)
	r.POST("/api/script-command/:shortCode/exchange-script", ScriptExchangeScript)
	r.POST("/api/script-command/:shortCode/exchange-bootstrap-v2", ScriptExchangeBootstrapV2)
	r.GET("/api/script-command/:shortCode/file", ScriptBinaryDownload)
	r.POST("/api/script-command/:shortCode/activate", ActivateScriptRunSession)
	r.POST("/api/script-command/:shortCode/heartbeat", HeartbeatScriptRunSession)
	r.POST("/api/script-command/:shortCode/end", EndScriptRunSession)
	r.NoRoute(func(c *gin.Context) {
		if ScriptPublicPath(c) {
			return
		}
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte("<html>SPA_FALLBACK</html>"))
	})
	return r
}

func TestScriptHTALongAndShortHTTPSFlowAndNoCountOnGET(t *testing.T) {
	for _, entry := range []string{"long-wildcard", "long-path", "short-wildcard", "short-path"} {
		t.Run(entry, func(t *testing.T) {
			db, owner, _, version, exeBytes := setupHTAFixture(t)
			wantSHA := sha256.Sum256(exeBytes)
			wantSHAHex := hex.EncodeToString(wantSHA[:])

			format := "*.hta.test"
			if entry == "long-path" {
				format = "site.hta.test/*"
			}
			item, err := createSignedScriptFixture(t, db, owner, service.CreateUserScriptInput{
				Name:           "hta-" + entry,
				VersionID:      version.ID,
				BillingMode:    entity.ScriptBillingModeEscrow,
				DomainFormat:   format,
				LauncherOrigin: &service.ScriptLauncherOrigin{Host: "site.hta.test", HTTPS: true},
			})
			if err != nil {
				t.Fatal(err)
			}
			var baseAddress string
			if strings.HasPrefix(entry, "long-") {
				if item.HTACommand != "" || item.Commands == nil || item.Commands.DefaultFormat != service.ScriptCommandFormatBootstrapHTTP {
					t.Fatalf("unexpected long v2 command set: hta=%q commands=%+v", item.HTACommand, item.Commands)
				}
				baseAddress = item.DownloadURL
			} else {
				addr := "quick.hta.test"
				if entry == "short-path" {
					addr = "site.hta.test/quick"
				}
				view, err := service.ConfigureScriptShortAuthorizationWithDB(db, owner, item.ID, service.ConfigureScriptShortAuthorizationInput{
					Enabled: true, Address: addr, DurationMinutes: 10, MaxUses: 1,
				})
				if err != nil {
					t.Fatal(err)
				}
				if view.HTACommand != "" || view.Commands == nil || view.Commands.DefaultFormat != service.ScriptCommandFormatBootstrapHTTP {
					t.Fatalf("unexpected short v2 command set: hta=%q commands=%+v", view.HTACommand, view.Commands)
				}
				baseAddress = view.Address
			}
			router := newHTARouter(db)

			// Step 1a: Legacy PowerShell, legacy mshta UA, and /payload.hta are permanently disabled (410 Gone, 0 tokens).
			for _, probe := range []struct {
				url, ua string
			}{
				{baseAddress, "Mozilla/5.0 (Windows NT; Windows NT 10.0; zh-CN) WindowsPowerShell/5.1.19041.1"},
				{baseAddress, "Mozilla/4.0 (compatible; MSIE 7.0; Windows NT 6.1; WOW64; Trident/7.0)"},
				{baseAddress + "/payload.hta", ""},
			} {
				req := httptest.NewRequest(http.MethodGet, probe.url, nil)
				req.RemoteAddr = "127.0.0.1:1234"
				if probe.ua != "" {
					req.Header.Set("User-Agent", probe.ua)
				}
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				if rec.Code != http.StatusGone || !strings.Contains(rec.Body.String(), "SCRIPT_LEGACY_PROTOCOL_DISABLED") {
					t.Fatalf("legacy GET %s (ua=%q) = %d: %s", probe.url, probe.ua, rec.Code, rec.Body.String())
				}
			}

			// Step 1b: v2 GET discovery returns JSON without minting exchange tokens.
			for range 2 {
				req := httptest.NewRequest(http.MethodGet, baseAddress, nil)
				req.RemoteAddr = "127.0.0.1:1234"
				req.Header.Set(service.ScriptProtocolHeader, service.ScriptProtocolV2)
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" || !strings.Contains(rec.Body.String(), `"protocol":2`) {
					t.Fatalf("v2 GET %s = %d: %s", baseAddress, rec.Code, rec.Body.String())
				}
				if strings.Contains(rec.Body.String(), item.AccessKey) {
					t.Fatalf("v2 GET leaked access key")
				}
			}
			var tokenCount int64
			if err := db.Model(&entity.ScriptExchangeToken{}).Where("script_id = ?", item.ID).Count(&tokenCount).Error; err != nil || tokenCount != 0 {
				t.Fatalf("GET discovery created %d tokens (err=%v)", tokenCount, err)
			}

			// Step 2: POST <base> with X-Script-Start: 1 + X-Tiku-Script-Protocol: 2 -> JSON {protocol:2, exchangeUrl, token}
			startReq := httptest.NewRequest(http.MethodPost, baseAddress, nil)
			startReq.RemoteAddr = "127.0.0.1:1234"
			startReq.Header.Set(service.ScriptStartHeader, service.ScriptStartHeaderValue)
			startReq.Header.Set(service.ScriptProtocolHeader, service.ScriptProtocolV2)
			startRec := httptest.NewRecorder()
			router.ServeHTTP(startRec, startReq)
			if startRec.Code != http.StatusOK {
				t.Fatalf("POST %s = %d: %s", baseAddress, startRec.Code, startRec.Body.String())
			}
			var boot struct {
				Protocol    int    `json:"protocol"`
				ExchangeURL string `json:"exchangeUrl"`
				Token       string `json:"token"`
			}
			if err := json.Unmarshal(startRec.Body.Bytes(), &boot); err != nil || boot.Protocol != 2 || boot.Token == "" || !strings.HasSuffix(boot.ExchangeURL, "/exchange-bootstrap-v2") {
				t.Fatalf("unexpected v2 start response: %s (err=%v)", startRec.Body.String(), err)
			}

			// Legacy /exchange-script is permanently 410 Gone
			legacyEx := httptest.NewRequest(http.MethodPost, strings.Replace(boot.ExchangeURL, "/exchange-bootstrap-v2", "/exchange-script", 1), nil)
			legacyEx.Header.Set("X-Script-Token", boot.Token)
			legacyExRec := httptest.NewRecorder()
			router.ServeHTTP(legacyExRec, legacyEx)
			if legacyExRec.Code != http.StatusGone {
				t.Fatalf("legacy /exchange-script = %d, want 410", legacyExRec.Code)
			}

			// Step 3: POST /exchange-bootstrap-v2 with X-Tiku-Script-Protocol: 2 -> JSON manifest
			exReq := httptest.NewRequest(http.MethodPost, boot.ExchangeURL, strings.NewReader(`{"auxDeviceSn":"A1B2C3D4"}`))
			exReq.RemoteAddr = "127.0.0.1:1234"
			exReq.Header.Set("Content-Type", "application/json")
			exReq.Header.Set("X-Script-Token", boot.Token)
			exReq.Header.Set(service.ScriptProtocolHeader, service.ScriptProtocolV2)
			exRec := httptest.NewRecorder()
			router.ServeHTTP(exRec, exReq)
			if exRec.Code != http.StatusOK {
				t.Fatalf("POST %s = %d: %s", boot.ExchangeURL, exRec.Code, exRec.Body.String())
			}
			var manifest struct {
				Protocol        int    `json:"protocol"`
				DownloadURL     string `json:"downloadUrl"`
				ActivationToken string `json:"activationToken"`
				SHA256          string `json:"sha256"`
				BootstrapB64    string `json:"bootstrapB64"`
				DebugMode       bool   `json:"debugMode"`
				Managed         bool   `json:"managed"`
				AuxDeviceSN     string `json:"auxDeviceSn"`
			}
			if err := json.Unmarshal(exRec.Body.Bytes(), &manifest); err != nil {
				t.Fatalf("unmarshal manifest: %v (%s)", err, exRec.Body.String())
			}
			if manifest.Protocol != 2 || manifest.SHA256 != wantSHAHex || !manifest.Managed || manifest.ActivationToken == "" || !strings.HasPrefix(manifest.DownloadURL, "https://") || manifest.AuxDeviceSN != "A1B2C3D4" {
				t.Fatalf("unexpected manifest: %+v", manifest)
			}
			decodedCfg, err := base64.StdEncoding.DecodeString(manifest.BootstrapB64)
			if err != nil || !strings.Contains(string(decodedCfg), `"https://`) || !strings.Contains(string(decodedCfg), `"A1B2C3D4"`) {
				t.Fatalf("bootstrapB64 did not preserve HTTPS origin or auxDeviceSn: %s (err=%v)", string(decodedCfg), err)
			}

			// Step 4: GET /file with X-Script-Activation -> EXE bytes; X-Script-Format: hta -> 410 Gone
			htaDl := httptest.NewRequest(http.MethodGet, manifest.DownloadURL, nil)
			htaDl.Header.Set("X-Script-Activation", manifest.ActivationToken)
			htaDl.Header.Set(service.ScriptFormatHeader, service.ScriptFormatHTA)
			htaDlRec := httptest.NewRecorder()
			router.ServeHTTP(htaDlRec, htaDl)
			if htaDlRec.Code != http.StatusGone {
				t.Fatalf("HTA file download = %d, want 410", htaDlRec.Code)
			}

			dlReq := httptest.NewRequest(http.MethodGet, manifest.DownloadURL, nil)
			dlReq.RemoteAddr = "127.0.0.1:1234"
			dlReq.Header.Set("X-Script-Activation", manifest.ActivationToken)
			dlRec := httptest.NewRecorder()
			router.ServeHTTP(dlRec, dlReq)
			if dlRec.Code != http.StatusOK || dlRec.Body.String() != string(exeBytes) {
				t.Fatalf("GET %s = %d len=%d", manifest.DownloadURL, dlRec.Code, dlRec.Body.Len())
			}
		})
	}
}

func TestScriptHTAAllowHTTPZeroDowngradeAndPortGuard(t *testing.T) {
	db, owner, _, version, _ := setupHTAFixture(t)
	item, err := createSignedScriptFixture(t, db, owner, service.CreateUserScriptInput{
		Name: "hta-http-guard", VersionID: version.ID, BillingMode: entity.ScriptBillingModeEscrow,
		DomainFormat: "*.hta.test", LauncherOrigin: &service.ScriptLauncherOrigin{Host: "site.hta.test", HTTPS: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	portItem, err := createSignedScriptFixture(t, db, owner, service.CreateUserScriptInput{
		Name: "hta-port-guard", VersionID: version.ID, BillingMode: entity.ScriptBillingModeEscrow,
		DomainFormat: "port.hta.test:9043/*", LauncherOrigin: &service.ScriptLauncherOrigin{Host: "site.hta.test", HTTPS: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	router := newHTARouter(db)
	httpBase := strings.Replace(item.DownloadURL, "https://", "http://", 1)
	httpHTA := httpBase + "/payload.hta"

	// Legacy HTA over HTTP or HTTPS is permanently disabled (410 Gone, never SPA fallback).
	const mshtaUA = "Mozilla/4.0 (compatible; MSIE 7.0; Windows NT 6.1; Trident/7.0)"
	for _, req := range []*http.Request{
		httptest.NewRequest(http.MethodGet, httpHTA, nil),
		func() *http.Request {
			r := httptest.NewRequest(http.MethodGet, httpBase, nil)
			r.Header.Set("User-Agent", mshtaUA)
			return r
		}(),
		func() *http.Request {
			r := httptest.NewRequest(http.MethodPost, httpBase, nil)
			r.Header.Set(service.ScriptStartHeader, service.ScriptStartHeaderValue)
			r.Header.Set(service.ScriptFormatHeader, service.ScriptFormatHTA)
			return r
		}(),
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if (rec.Code != http.StatusGone && rec.Code != http.StatusNotFound) || strings.Contains(rec.Body.String(), "SPA_FALLBACK") {
			t.Fatalf("legacy HTA %s %s = %d %q, want 410 or 404 without SPA fallback", req.Method, req.URL.String(), rec.Code, rec.Body.String())
		}
	}
	// Ordinary IE browser visiting an unrelated SPA route over HTTP still receives SPA fallback.
	ieSpaReq := httptest.NewRequest(http.MethodGet, "http://site.hta.test/login", nil)
	ieSpaReq.Header.Set("User-Agent", mshtaUA)
	ieSpaRec := httptest.NewRecorder()
	router.ServeHTTP(ieSpaRec, ieSpaReq)
	if ieSpaRec.Code != http.StatusOK || !strings.Contains(ieSpaRec.Body.String(), "SPA_FALLBACK") {
		t.Fatalf("ordinary IE SPA route got %d %q", ieSpaRec.Code, ieSpaRec.Body.String())
	}

	// Attempting to enable allowHtaHttp=true is forced off and never downgrades v2 commands or HTA.
	yes := true
	updatedSettings, err := service.UpdateScriptDomainSettingsWithDB(db, service.ScriptDomainSettings{AllowHTAHTTP: &yes})
	if err != nil || updatedSettings.HTAHTTPAllowed() {
		t.Fatalf("allowHtaHttp must stay disabled: %+v %v", updatedSettings, err)
	}
	listed, err := service.ListUserScriptsWithDB(db, owner, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range listed {
		if row.ID == item.ID && (row.HTACommand != "" || row.Commands == nil || !strings.Contains(row.Commands.BootstrapHTTP, "--entry 'https://")) {
			t.Fatalf("portless script lost HTTPS entry or re-enabled HTA: hta=%q cmd=%q", row.HTACommand, row.Command)
		}
		if row.ID == portItem.ID && (row.HTACommand != "" || row.Commands == nil || !strings.Contains(row.Commands.BootstrapHTTP, "https://port.hta.test:9043/")) {
			t.Fatalf("explicit HTTPS port wrongly downgraded: %+v", row.Commands)
		}
	}

	// Public plaintext HTTP v2 discovery & start are strictly forbidden (HTTPS required for all script exchanges).
	v2HTTPGet := httptest.NewRequest(http.MethodGet, httpBase, nil)
	v2HTTPGet.Header.Set(service.ScriptProtocolHeader, service.ScriptProtocolV2)
	v2HTTPGetRec := httptest.NewRecorder()
	router.ServeHTTP(v2HTTPGetRec, v2HTTPGet)
	if v2HTTPGetRec.Code != http.StatusForbidden {
		t.Fatalf("public plaintext HTTP v2 GET = %d, want 403", v2HTTPGetRec.Code)
	}
	v2HTTPPost := httptest.NewRequest(http.MethodPost, httpBase, nil)
	v2HTTPPost.Header.Set(service.ScriptStartHeader, service.ScriptStartHeaderValue)
	v2HTTPPost.Header.Set(service.ScriptProtocolHeader, service.ScriptProtocolV2)
	v2HTTPPostRec := httptest.NewRecorder()
	router.ServeHTTP(v2HTTPPostRec, v2HTTPPost)
	if v2HTTPPostRec.Code != http.StatusForbidden && v2HTTPPostRec.Code != http.StatusNotFound {
		t.Fatalf("public plaintext HTTP v2 POST = %d, want 403 or 404", v2HTTPPostRec.Code)
	}
}

func TestScriptHTACollisionsSPANonLeakAndSuppression(t *testing.T) {
	db, owner, admin, version, _ := setupHTAFixture(t)
	item, err := createSignedScriptFixture(t, db, owner, service.CreateUserScriptInput{
		Name: "hta-suppress", VersionID: version.ID, BillingMode: entity.ScriptBillingModeEscrow,
		DomainFormat: "site.hta.test/*", LauncherOrigin: &service.ScriptLauncherOrigin{Host: "site.hta.test", HTTPS: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Short address cannot claim payload.hta
	for _, bad := range []string{"site.hta.test/payload.hta", "site.hta.test/sub/payload.hta", "site.hta.test/PAYLOAD.HTA"} {
		if _, err := service.ConfigureScriptShortAuthorizationWithDB(db, owner, item.ID, service.ConfigureScriptShortAuthorizationInput{
			Enabled: true, Address: bad, DurationMinutes: 10,
		}); err == nil {
			t.Fatalf("reserved payload.hta short address accepted: %s", bad)
		}
	}
	// Unknown /payload.hta and HEAD /payload.hta return 410 Gone and never leak SPA fallback
	router := newHTARouter(db)
	for _, tc := range []struct{ method, url string }{
		{http.MethodGet, "https://site.hta.test/does-not-exist/payload.hta"},
		{http.MethodGet, "https://site.hta.test/PAYLOAD.HTA"},
		{http.MethodPost, item.DownloadURL + "/payload.hta"},
		{http.MethodHead, item.DownloadURL + "/payload.hta"},
	} {
		req := httptest.NewRequest(tc.method, tc.url, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusGone || strings.Contains(rec.Body.String(), "SPA_FALLBACK") {
			t.Fatalf("%s %s = %d %q, want 410 without SPA fallback", tc.method, tc.url, rec.Code, rec.Body.String())
		}
	}
	// Admin viewing another user's scripts sees v2 commands and empty legacy htaCommand.
	adminRows, err := service.ListUserScriptsWithDB(db, admin, true)
	if err != nil || len(adminRows) != 1 || adminRows[0].HTACommand != "" || adminRows[0].Command != item.Command {
		t.Fatalf("admin failed to view foreign v2 command: %+v err=%v", adminRows, err)
	}
	otherUser := entity.User{Username: "hta-other-user", Password: "x", Role: "user", Status: "enabled"}
	if err := db.Create(&otherUser).Error; err != nil {
		t.Fatal(err)
	}
	otherRows, err := service.ListUserScriptsWithDB(db, otherUser, true)
	if err != nil || len(otherRows) != 0 {
		t.Fatalf("non-admin saw foreign scripts: %+v err=%v", otherRows, err)
	}
}

func TestP1AndP2BackendAuditRegressions(t *testing.T) {
	t.Run("P1-1 NativeBrowserDiagnosticRunLog rejects public plaintext HTTP", func(t *testing.T) {
		r := gin.New()
		r.POST(nativeBrowserRunLogPath, NativeBrowserDiagnosticRunLog)
		req := httptest.NewRequest(http.MethodPost, "http://public.example"+nativeBrowserRunLogPath, strings.NewReader(`{}`))
		req.RemoteAddr = "203.0.113.10:1234"
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"https_required"`) {
			t.Fatalf("public HTTP native-browser-run-log = %d: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("P1-2 leaseAPIMethod admits AI fallback evidence and service status on dedicated host", func(t *testing.T) {
		for path, want := range map[string]string{
			"/api/ai-fallback":            http.MethodPost,
			"/api/ai-fallback/tasks":      http.MethodPost,
			"/api/ai-fallback/status":     http.MethodGet,
			"/api/tiku/evidence":          http.MethodPost,
			"/api/service-status/summary": http.MethodGet,
			"/api/service-status/series":  http.MethodGet,
		} {
			if got := leaseAPIMethod(path); got != want {
				t.Fatalf("leaseAPIMethod(%q) = %q, want %q", path, got, want)
			}
		}
	})

	t.Run("P1-3 remote destruct heartbeat succeeds on rotated and disabled dedicated host", func(t *testing.T) {
		db, owner, _, version, _ := setupHTAFixture(t)
		item, err := createSignedScriptFixture(t, db, owner, service.CreateUserScriptInput{
			Name: "destruct-host", VersionID: version.ID, BillingMode: entity.ScriptBillingModeEscrow,
			DomainFormat: "*.hta.test", LauncherOrigin: &service.ScriptLauncherOrigin{Host: "site.hta.test", HTTPS: true},
		})
		if err != nil {
			t.Fatal(err)
		}
		addr, _ := url.Parse(item.DownloadURL)
		grant, err := service.IssuePublicScriptExchangeTokenByLocatorWithDB(db, addr.Host, addr.Path, 0)
		if err != nil {
			t.Fatal(err)
		}
		ex, err := service.ExchangeScriptTokenWithDB(db, item.ShortCode, grant.Token)
		if err != nil {
			t.Fatal(err)
		}
		identity := strings.Repeat("c", 64)
		lease, err := service.ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, ex.ActivationToken, identity, "127.0.0.1", 5)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := service.RequestScriptClientDestructionWithDB(db, owner, item.ID, entity.ScriptDestructScopeScript); err != nil {
			t.Fatal(err)
		}
		// Disable the script so ScriptCodeOwnsWebHostWithDB is false on the dedicated host
		if err := db.Model(&entity.UserScript{}).Where("id = ?", item.ID).Update("enabled", false).Error; err != nil {
			t.Fatal(err)
		}
		router := newHTARouter(db)
		hb := httptest.NewRequest(http.MethodPost, "https://"+addr.Host+"/api/script-command/"+item.ShortCode+"/heartbeat", nil)
		hb.RemoteAddr = "127.0.0.1:1234"
		hb.Header.Set("Authorization", "Bearer "+lease.Token)
		hb.Header.Set("X-Script-Identity", identity)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, hb)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"destroy":true`) {
			t.Fatalf("remote destruct heartbeat on disabled dedicated host = %d: %s", rec.Code, rec.Body.String())
		}
		// Wrong shortCode must be rejected
		wrong := httptest.NewRequest(http.MethodPost, "https://"+addr.Host+"/api/script-command/wrong/heartbeat", nil)
		wrong.RemoteAddr = "127.0.0.1:1234"
		wrong.Header.Set("Authorization", "Bearer "+lease.Token)
		wrong.Header.Set("X-Script-Identity", identity)
		wrongRec := httptest.NewRecorder()
		router.ServeHTTP(wrongRec, wrong)
		if wrongRec.Code != http.StatusNotFound {
			t.Fatalf("wrong shortCode remote destruct heartbeat = %d", wrongRec.Code)
		}
	})

	t.Run("P1-4 D04 mode=native_browser admission and status report pass on split DB", func(t *testing.T) {
		db := newSearchControllerTestDB(t)
		if err := db.AutoMigrate(&entity.UserLevel{}, &entity.UserBan{}, &entity.UserDeviceBlock{}, &entity.BlacklistEntry{}, &entity.AccountDeviceBinding{}, &entity.DeviceLifecycleLock{}, &entity.D04DiagnosticDeviceBinding{}, &entity.Log{}); err != nil {
			t.Fatal(err)
		}
		for _, field := range []struct{ name, definition string }{
			{"level_id", "INTEGER NOT NULL DEFAULT 0"},
			{"device_limit_override", "INTEGER NOT NULL DEFAULT -1"},
		} {
			if !db.Migrator().HasColumn(entity.TableNameUser, field.name) {
				if err := db.Exec("ALTER TABLE users ADD COLUMN " + field.name + " " + field.definition).Error; err != nil {
					t.Fatal(err)
				}
			}
		}
		agreements.Publish(t, db)
		owner := seedControllerUser(t, db, 0, "d04-native-owner", "user")
		const token = "tk_d04_native_browser_fixture"
		sum := sha256.Sum256([]byte(token))
		if err := db.Create(&entity.AccessToken{UserID: owner.ID, TokenHash: hex.EncodeToString(sum[:]), Status: "enabled", TotalQuotaLimit: 20}).Error; err != nil {
			t.Fatal(err)
		}
		store := service.AgreementStore{DB: db, Scope: service.AgreementNativeBrowser}
		v11Body, err := os.ReadFile(filepath.Join("..", "service", "testdata", "d04-v1.1-review.txt"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.SetPublicContacts(service.AgreementContacts{Channels: []service.AgreementContact{{Kind: "email", Value: "fixture@example.invalid"}}}); err != nil {
			t.Fatal(err)
		}
		draft, err := store.SaveDraft(0, 0, entity.AgreementContent{Version: "v1.1", Summary: "用户协议与必要运行日志告知", Body: string(v11Body)})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.Publish(draft.ID, draft.Revision); err != nil {
			t.Fatal(err)
		}
		_, proof, err := store.Enroll()
		if err != nil {
			t.Fatal(err)
		}
		cred := service.AgreementCredentials{Secret: proof, Authorization: "Bearer " + token, IP: "127.0.0.1"}
		status, err := store.DecisionStatus(cred)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.ApplyDecision(cred, service.AgreementDecisionInput{
			Version: status.Version, ContentHash: status.ContentHash, Epoch: &status.Epoch,
			Action: "accept", RequestID: "99cc7fae-4cf6-4904-91e8-9aa21522ea54",
		}); err != nil {
			t.Fatal(err)
		}
		admitted, decision, err := service.AdmitD04DeviceHostWithMode(db, cred, "native-host-1", "inst-1", service.AgreementNativeBrowser)
		if err != nil || !decision.Allowed || admitted != "native-host-1" {
			t.Fatalf("AdmitD04DeviceHostWithMode native_browser failed: admitted=%q decision=%+v err=%v", admitted, decision, err)
		}
		logDir := t.TempDir()
		if err := os.Chmod(logDir, 0o755); err != nil {
			t.Fatal(err)
		}
		keepFiles, keepDB := extensionLogFiles, diagnosticDB
		extensionLogFiles = extensionlogs.New(logDir)
		diagnosticDB = func() *gorm.DB { return db }
		t.Cleanup(func() { extensionLogFiles, diagnosticDB = keepFiles, keepDB })
		if err := extensionLogFiles.SetPolicy(extensionlogs.Policy{Enabled: true, RetentionDays: 7, MaxSize: 10}); err != nil {
			t.Fatal(err)
		}
		r := gin.New()
		r.Use(AgreementSourcePolicy(nil, false), D04StatusTransportBoundary, middleware.CORS)
		r.POST("/api/extension-logs/status", UploadClientStatusReport)
		req := httptest.NewRequest(http.MethodPost, "https://site.example/api/extension-logs/status?mode=native_browser&device_id=native-host-1", strings.NewReader(`{"queued_batches":0}`))
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Agreement-Device", proof)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"accepted":true`) {
			t.Fatalf("native_browser D04 status report = %d: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("P1-17 admin web-agreement present in tiku-adapter.conf and nativeBrowserRunLogPath clears proxy fallback", func(t *testing.T) {
		raw, err := os.ReadFile(filepath.Join("..", "gateway", "templates", "tiku-adapter.conf"))
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		for _, want := range []string{
			"~^0:POST:/api/admin/web-agreement$ $realip_remote_addr;",
			"~^1:POST:/api/admin/web-agreement$ $tiku_status_edge_ip;",
			`~^POST:/api/admin/web-agreement$ "by=_tiku_agreement_gateway";`,
		} {
			if !strings.Contains(text, want) {
				t.Fatalf("tiku-adapter.conf missing %q", want)
			}
		}
		r := gin.New()
		r.Use(AgreementSourcePolicy([]string{"127.0.0.1/32"}, true))
		var gotSource string
		r.POST(nativeBrowserRunLogPath, func(c *gin.Context) {
			gotSource = agreementSource(c)
			c.Status(http.StatusNoContent)
		})
		req := httptest.NewRequest(http.MethodPost, "https://site.example"+nativeBrowserRunLogPath, nil)
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("Forwarded", agreementGatewayMark)
		// Malformed XFF chain should yield empty source, never proxy peer 127.0.0.1
		req.Header.Set("X-Forwarded-For", "not-an-ip")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if gotSource != "" {
			t.Fatalf("nativeBrowserRunLogPath leaked proxy peer as source: %q", gotSource)
		}
	})

	t.Run("P2-19 busy POST does not strand exchange token and rotation expires unused tokens", func(t *testing.T) {
		db, owner, _, version, _ := setupHTAFixture(t)
		item, err := createSignedScriptFixture(t, db, owner, service.CreateUserScriptInput{
			Name: "busy-no-strand", VersionID: version.ID, BillingMode: entity.ScriptBillingModeEscrow,
			DomainFormat: "*.hta.test", LauncherOrigin: &service.ScriptLauncherOrigin{Host: "site.hta.test", HTTPS: true},
		})
		if err != nil {
			t.Fatal(err)
		}
		addr, _ := url.Parse(item.DownloadURL)
		grant, err := service.IssuePublicScriptExchangeTokenByLocatorWithDB(db, addr.Host, addr.Path, 0)
		if err != nil {
			t.Fatal(err)
		}
		ex, err := service.ExchangeScriptTokenWithDB(db, item.ShortCode, grant.Token)
		if err != nil {
			t.Fatal(err)
		}
		id1 := strings.Repeat("d", 64)
		lease, err := service.ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, ex.ActivationToken, id1, "127.0.0.1", 5)
		if err != nil {
			t.Fatal(err)
		}
		router := newHTARouter(db)
		busyReq := httptest.NewRequest(http.MethodPost, item.DownloadURL, nil)
		busyReq.Header.Set(service.ScriptStartHeader, service.ScriptStartHeaderValue)
		busyReq.Header.Set(service.ScriptProtocolHeader, service.ScriptProtocolV2)
		busyRec := httptest.NewRecorder()
		router.ServeHTTP(busyRec, busyReq)
		if busyRec.Code != http.StatusConflict || !strings.Contains(busyRec.Body.String(), "SCRIPT_DEVICE_BUSY") {
			t.Fatalf("busy POST = %d: %s", busyRec.Code, busyRec.Body.String())
		}
		var unusedExchange int64
		if err := db.Model(&entity.ScriptExchangeToken{}).
			Where("script_id = ? AND purpose = ? AND used_at IS NULL AND expires_at > ?", item.ID, "exchange", time.Now()).
			Count(&unusedExchange).Error; err != nil || unusedExchange != 0 {
			t.Fatalf("busy POST stranded %d unused exchange tokens", unusedExchange)
		}
		// End device 1 -> device 2 immediately succeeds without 5-min lockout
		if err := service.EndScriptRunSessionWithDB(db, item.ShortCode, "Bearer "+lease.Token, id1, "127.0.0.1", addr.Host, "https"); err != nil {
			t.Fatal(err)
		}
		retryReq := httptest.NewRequest(http.MethodPost, item.DownloadURL, nil)
		retryReq.Header.Set(service.ScriptStartHeader, service.ScriptStartHeaderValue)
		retryReq.Header.Set(service.ScriptProtocolHeader, service.ScriptProtocolV2)
		retryRec := httptest.NewRecorder()
		router.ServeHTTP(retryRec, retryReq)
		if retryRec.Code != http.StatusOK {
			t.Fatalf("retry POST after /end failed with %d: %s", retryRec.Code, retryRec.Body.String())
		}
		// Rotating launcher authorization expires the unused exchange token immediately
		updated, err := service.ConfigureScriptLauncherAuthorizationWithDB(db, owner, item.ID, service.ConfigureScriptShortAuthorizationInput{
			Enabled: true, DurationMinutes: 10,
		})
		if err != nil {
			t.Fatal(err)
		}
		postRot := httptest.NewRequest(http.MethodPost, updated.Address, nil)
		postRot.Header.Set(service.ScriptStartHeader, service.ScriptStartHeaderValue)
		postRot.Header.Set(service.ScriptProtocolHeader, service.ScriptProtocolV2)
		postRotRec := httptest.NewRecorder()
		router.ServeHTTP(postRotRec, postRot)
		if postRotRec.Code != http.StatusOK {
			t.Fatalf("POST immediately after authorization rotation failed: %d: %s", postRotRec.Code, postRotRec.Body.String())
		}
	})

	t.Run("P2-20 ScriptDiagnosticReady allows localhost HTTP and privateDiagnosticRequest includes scriptRunLogPath", func(t *testing.T) {
		r := gin.New()
		r.GET(scriptReadyPath, ScriptDiagnosticReady)
		req := httptest.NewRequest(http.MethodGet, "http://localhost:8680"+scriptReadyPath, nil)
		req.Host = "localhost:8680"
		req.RemoteAddr = "127.0.0.1:4321"
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		// Verified loopback peer passes TLS check and fails downstream on missing auth (401), not 403 https_required
		if rec.Code == http.StatusForbidden {
			t.Fatalf("localhost HTTP script-ready rejected with 403: %s", rec.Body.String())
		}
		spoof := httptest.NewRequest(http.MethodGet, "http://localhost:8680"+scriptReadyPath, nil)
		spoof.Host = "localhost:8680"
		spoof.RemoteAddr = "203.0.113.10:4321"
		spoofRec := httptest.NewRecorder()
		r.ServeHTTP(spoofRec, spoof)
		if spoofRec.Code != http.StatusForbidden {
			t.Fatalf("public peer spoofing localhost HTTP script-ready got %d, want 403", spoofRec.Code)
		}
		runLogReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8060"+scriptRunLogPath, nil)
		runLogReq.Host = "127.0.0.1:8060"
		if !privateDiagnosticRequest(runLogReq) {
			t.Fatal("privateDiagnosticRequest rejected scriptRunLogPath")
		}
	})
}
