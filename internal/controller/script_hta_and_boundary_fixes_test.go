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
			var htaCommand, baseAddress string
			if strings.HasPrefix(entry, "long-") {
				if item.HTACommand != "mshta "+item.DownloadURL {
					t.Fatalf("unexpected long htaCommand: %q (downloadURL=%q)", item.HTACommand, item.DownloadURL)
				}
				htaCommand = item.HTACommand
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
				if view.HTACommand != "mshta "+view.Address {
					t.Fatalf("unexpected short htaCommand: %q (addr=%q)", view.HTACommand, view.Address)
				}
				htaCommand = view.HTACommand
				baseAddress = view.Address
			}
			htaURL := strings.TrimPrefix(htaCommand, "mshta ")
			router := newHTARouter(db)

			// Step 1a: GET bare URL with PowerShell UA -> 200 text/plain + Vary: User-Agent, 0 tokens
			psReq := httptest.NewRequest(http.MethodGet, baseAddress, nil)
			psReq.RemoteAddr = "127.0.0.1:1234"
			psReq.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT; Windows NT 10.0; zh-CN) WindowsPowerShell/5.1.19041.1")
			psRec := httptest.NewRecorder()
			router.ServeHTTP(psRec, psReq)
			if psRec.Code != http.StatusOK || psRec.Header().Get("Content-Type") != "text/plain; charset=utf-8" || psRec.Header().Get("Vary") != "User-Agent" {
				t.Fatalf("PowerShell GET %s = %d ct=%q vary=%q", baseAddress, psRec.Code, psRec.Header().Get("Content-Type"), psRec.Header().Get("Vary"))
			}

			// Step 1b: GET bare URL with mshta IE/Trident UA (twice) AND legacy /payload.hta fallback -> 200 application/hta, 0 tokens, 0 uses
			for _, probe := range []struct {
				url, ua string
			}{
				{htaURL, "Mozilla/4.0 (compatible; MSIE 7.0; Windows NT 6.1; WOW64; Trident/7.0)"},
				{htaURL, "Mozilla/5.0 (Windows NT 10.0; WOW64; Trident/7.0; rv:11.0) like Gecko"},
				{baseAddress + "/payload.hta", ""},
			} {
				req := httptest.NewRequest(http.MethodGet, probe.url, nil)
				req.RemoteAddr = "127.0.0.1:1234"
				if probe.ua != "" {
					req.Header.Set("User-Agent", probe.ua)
				}
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					t.Fatalf("GET %s (ua=%q) = %d: %s", probe.url, probe.ua, rec.Code, rec.Body.String())
				}
				if ct := rec.Header().Get("Content-Type"); ct != "application/hta; charset=utf-8" {
					t.Fatalf("Content-Type = %q", ct)
				}
				if cc := rec.Header().Get("Cache-Control"); cc != "private, no-cache" {
					t.Fatalf("Cache-Control = %q", cc)
				}
				if vary := rec.Header().Get("Vary"); vary != "User-Agent" {
					t.Fatalf("Vary = %q", vary)
				}
				if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
					t.Fatalf("missing nosniff header")
				}
				body := rec.Body.String()
				for _, want := range []string{
					`var START_URL = "` + baseAddress + `";`,
					"WinHttp.WinHttpRequest.5.1",
					"req.Option(6) = false;",
					"req.Option(9) = 0x0A80;",
					"67108864",
					"SaveToFile(exePath, 1)",
					"certutil.exe",
					"bin.hex",
					"CXPLUS_SCRIPT_BOOTSTRAP_B64",
					"--staged-boot",
					`httpSend("POST", boot.exchangeUrl`,
				} {
					if !strings.Contains(body, want) {
						t.Fatalf("HTA missing %q", want)
					}
				}
				for _, forbidden := range []string{"eval(", item.AccessKey, "Windows XP"} {
					if strings.Contains(body, forbidden) {
						t.Fatalf("HTA contains forbidden fragment %q", forbidden)
					}
				}
			}
			var tokenCount int64
			if err := db.Model(&entity.ScriptExchangeToken{}).Where("script_id = ?", item.ID).Count(&tokenCount).Error; err != nil || tokenCount != 0 {
				t.Fatalf("GET payload.hta created %d tokens (err=%v)", tokenCount, err)
			}

			// Step 2: POST <base> with X-Script-Start: 1 + X-Script-Format: hta -> JSON {exchangeUrl, token}
			startReq := httptest.NewRequest(http.MethodPost, baseAddress, nil)
			startReq.RemoteAddr = "127.0.0.1:1234"
			startReq.Header.Set(service.ScriptStartHeader, service.ScriptStartHeaderValue)
			startReq.Header.Set(service.ScriptFormatHeader, service.ScriptFormatHTA)
			startRec := httptest.NewRecorder()
			router.ServeHTTP(startRec, startReq)
			if startRec.Code != http.StatusOK {
				t.Fatalf("POST %s = %d: %s", baseAddress, startRec.Code, startRec.Body.String())
			}
			var boot struct {
				ExchangeURL string `json:"exchangeUrl"`
				Token       string `json:"token"`
			}
			if err := json.Unmarshal(startRec.Body.Bytes(), &boot); err != nil || boot.Token == "" || !strings.HasPrefix(boot.ExchangeURL, "https://") {
				t.Fatalf("unexpected HTA start response: %s (err=%v)", startRec.Body.String(), err)
			}

			// Step 3: POST /exchange-script with X-Script-Format: hta -> JSON manifest
			exReq := httptest.NewRequest(http.MethodPost, boot.ExchangeURL, nil)
			exReq.RemoteAddr = "127.0.0.1:1234"
			exReq.Header.Set("X-Script-Token", boot.Token)
			exReq.Header.Set(service.ScriptFormatHeader, service.ScriptFormatHTA)
			exRec := httptest.NewRecorder()
			router.ServeHTTP(exRec, exReq)
			if exRec.Code != http.StatusOK {
				t.Fatalf("POST %s = %d: %s", boot.ExchangeURL, exRec.Code, exRec.Body.String())
			}
			var manifest struct {
				DownloadURL     string `json:"downloadUrl"`
				ActivationToken string `json:"activationToken"`
				SHA256          string `json:"sha256"`
				BootstrapB64    string `json:"bootstrapB64"`
				DebugMode       bool   `json:"debugMode"`
				Managed         bool   `json:"managed"`
			}
			if err := json.Unmarshal(exRec.Body.Bytes(), &manifest); err != nil {
				t.Fatalf("unmarshal manifest: %v (%s)", err, exRec.Body.String())
			}
			if manifest.SHA256 != wantSHAHex || !manifest.Managed || manifest.ActivationToken == "" || !strings.HasPrefix(manifest.DownloadURL, "https://") {
				t.Fatalf("unexpected manifest: %+v", manifest)
			}
			decodedCfg, err := base64.StdEncoding.DecodeString(manifest.BootstrapB64)
			if err != nil || !strings.Contains(string(decodedCfg), `"https://`) {
				t.Fatalf("bootstrapB64 did not preserve HTTPS origin: %s (err=%v)", string(decodedCfg), err)
			}

			// Step 4: GET /file with X-Script-Activation + X-Script-Format: hta -> EXE bytes
			dlReq := httptest.NewRequest(http.MethodGet, manifest.DownloadURL, nil)
			dlReq.RemoteAddr = "127.0.0.1:1234"
			dlReq.Header.Set("X-Script-Activation", manifest.ActivationToken)
			dlReq.Header.Set(service.ScriptFormatHeader, service.ScriptFormatHTA)
			dlRec := httptest.NewRecorder()
			router.ServeHTTP(dlRec, dlReq)
			if dlRec.Code != http.StatusOK || dlRec.Body.String() != string(exeBytes) {
				t.Fatalf("GET %s = %d len=%d", manifest.DownloadURL, dlRec.Code, dlRec.Body.Len())
			}
		})
	}
}

func TestScriptHTAAllowHTTPZeroDowngradeAndPortGuard(t *testing.T) {
	db, owner, _, version, exeBytes := setupHTAFixture(t)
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

	// With allowHtaHttp=false: plaintext HTTP HTA GET (both /payload.hta and bare mshta UA) & POST rejected with 404 (not SPA)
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
		if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "SPA_FALLBACK") {
			t.Fatalf("allowHtaHttp=false %s %s = %d %q", req.Method, req.URL.String(), rec.Code, rec.Body.String())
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

	// Enable allowHtaHttp=true
	yes := true
	if _, err := service.UpdateScriptDomainSettingsWithDB(db, service.ScriptDomainSettings{AllowHTAHTTP: &yes}); err != nil {
		t.Fatal(err)
	}

	// Non-standard HTTPS port (:9043) must NOT downgrade to http://
	listed, err := service.ListUserScriptsWithDB(db, owner, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range listed {
		if row.ID == item.ID && !strings.HasPrefix(row.HTACommand, "mshta http://") {
			t.Fatalf("portless script did not downgrade HTA command when allowHtaHttp=true: %q", row.HTACommand)
		}
		if row.ID == portItem.ID && !strings.HasPrefix(row.HTACommand, "mshta https://port.hta.test:9043/") {
			t.Fatalf("explicit HTTPS port wrongly downgraded: %q", row.HTACommand)
		}
	}

	// PS1 POST over plaintext HTTP is STILL rejected even when allowHtaHttp=true
	ps1Req := httptest.NewRequest(http.MethodPost, httpBase, nil)
	ps1Req.Header.Set(service.ScriptStartHeader, service.ScriptStartHeaderValue)
	ps1Rec := httptest.NewRecorder()
	router.ServeHTTP(ps1Rec, ps1Req)
	if ps1Rec.Code != http.StatusNotFound {
		t.Fatalf("PS1 plaintext POST allowed under allowHtaHttp=true: %d", ps1Rec.Code)
	}

	// Explicit :80 Host header on plaintext HTTP HTA succeeds for both bare URL (mshta UA) and legacy /payload.hta
	parsedHTTP, _ := url.Parse(httpBase)
	host80 := parsedHTTP.Host + ":80"
	for _, probe := range []struct{ path, ua string }{{"/", mshtaUA}, {"/payload.hta", ""}} {
		get80 := httptest.NewRequest(http.MethodGet, "http://"+host80+probe.path, nil)
		get80.Host = host80
		if probe.ua != "" {
			get80.Header.Set("User-Agent", probe.ua)
		}
		rec80 := httptest.NewRecorder()
		router.ServeHTTP(rec80, get80)
		if rec80.Code != http.StatusOK || rec80.Header().Get("Content-Type") != "application/hta; charset=utf-8" || !strings.Contains(rec80.Body.String(), `var START_URL = "`+httpBase+`";`) {
			t.Fatalf("HTTP :80 GET %s (ua=%q) = %d ct=%q: %s", probe.path, probe.ua, rec80.Code, rec80.Header().Get("Content-Type"), rec80.Body.String())
		}
	}

	start80 := httptest.NewRequest(http.MethodPost, "http://"+host80+"/", nil)
	start80.Host = host80
	start80.Header.Set(service.ScriptStartHeader, service.ScriptStartHeaderValue)
	start80.Header.Set(service.ScriptFormatHeader, service.ScriptFormatHTA)
	startRec := httptest.NewRecorder()
	router.ServeHTTP(startRec, start80)
	if startRec.Code != http.StatusOK {
		t.Fatalf("HTTP :80 HTA POST start = %d: %s", startRec.Code, startRec.Body.String())
	}
	var boot struct {
		ExchangeURL string `json:"exchangeUrl"`
		Token       string `json:"token"`
	}
	if err := json.Unmarshal(startRec.Body.Bytes(), &boot); err != nil || !strings.HasPrefix(boot.ExchangeURL, "http://") {
		t.Fatalf("unexpected HTTP HTA boot: %s", startRec.Body.String())
	}

	// Anti-downgrade: PS1 exchange over HTTP with HTA token must fail
	ps1Ex := httptest.NewRequest(http.MethodGet, boot.ExchangeURL, nil)
	ps1Ex.Header.Set("X-Script-Token", boot.Token)
	ps1ExRec := httptest.NewRecorder()
	router.ServeHTTP(ps1ExRec, ps1Ex)
	if ps1ExRec.Code != http.StatusNotFound {
		t.Fatalf("plain HTTP PS1 exchange succeeded: %d", ps1ExRec.Code)
	}

	// HTA exchange over HTTP succeeds and keeps bootstrapB64 baseurl=https://
	htaEx := httptest.NewRequest(http.MethodGet, boot.ExchangeURL, nil)
	htaEx.Header.Set("X-Script-Token", boot.Token)
	htaEx.Header.Set(service.ScriptFormatHeader, service.ScriptFormatHTA)
	htaExRec := httptest.NewRecorder()
	router.ServeHTTP(htaExRec, htaEx)
	if htaExRec.Code != http.StatusOK {
		t.Fatalf("HTTP HTA exchange = %d: %s", htaExRec.Code, htaExRec.Body.String())
	}
	var manifest struct {
		DownloadURL     string `json:"downloadUrl"`
		ActivationToken string `json:"activationToken"`
		BootstrapB64    string `json:"bootstrapB64"`
	}
	if err := json.Unmarshal(htaExRec.Body.Bytes(), &manifest); err != nil || !strings.HasPrefix(manifest.DownloadURL, "http://") {
		t.Fatalf("unexpected HTTP HTA manifest: %s", htaExRec.Body.String())
	}
	cfgBytes, _ := base64.StdEncoding.DecodeString(manifest.BootstrapB64)
	if !strings.Contains(string(cfgBytes), `"common.settings.tiku-adapter.baseurl":"https://`) {
		t.Fatalf("bootstrapB64 baseurl was wrongly downgraded to HTTP: %s", string(cfgBytes))
	}

	// Download over HTTP with X-Script-Format: hta succeeds
	dlReq := httptest.NewRequest(http.MethodGet, manifest.DownloadURL, nil)
	dlReq.Header.Set("X-Script-Activation", manifest.ActivationToken)
	dlReq.Header.Set(service.ScriptFormatHeader, service.ScriptFormatHTA)
	dlRec := httptest.NewRecorder()
	router.ServeHTTP(dlRec, dlReq)
	if dlRec.Code != http.StatusOK || dlRec.Body.String() != string(exeBytes) {
		t.Fatalf("HTTP HTA file download = %d", dlRec.Code)
	}

	// Toggling allowHtaHttp back off immediately invalidates plaintext HTTP download
	no := false
	if _, err := service.UpdateScriptDomainSettingsWithDB(db, service.ScriptDomainSettings{AllowHTAHTTP: &no}); err != nil {
		t.Fatal(err)
	}
	dlOff := httptest.NewRecorder()
	router.ServeHTTP(dlOff, dlReq)
	if dlOff.Code != http.StatusNotFound {
		t.Fatalf("disabling allowHtaHttp did not block in-flight HTTP download: %d", dlOff.Code)
	}

	// Anti-downgrade: token minted via HTTPS cannot be exchanged over HTTP even when allowHtaHttp=true
	if _, err := service.UpdateScriptDomainSettingsWithDB(db, service.ScriptDomainSettings{AllowHTAHTTP: &yes}); err != nil {
		t.Fatal(err)
	}
	httpsStart := httptest.NewRequest(http.MethodPost, item.DownloadURL, nil)
	httpsStart.Header.Set(service.ScriptStartHeader, service.ScriptStartHeaderValue)
	httpsStart.Header.Set(service.ScriptFormatHeader, service.ScriptFormatHTA)
	httpsStartRec := httptest.NewRecorder()
	router.ServeHTTP(httpsStartRec, httpsStart)
	if httpsStartRec.Code != http.StatusOK {
		t.Fatalf("HTTPS HTA start = %d", httpsStartRec.Code)
	}
	var httpsBoot struct {
		ExchangeURL string `json:"exchangeUrl"`
		Token       string `json:"token"`
	}
	_ = json.Unmarshal(httpsStartRec.Body.Bytes(), &httpsBoot)
	downgradeEx := httptest.NewRequest(http.MethodGet, strings.Replace(httpsBoot.ExchangeURL, "https://", "http://", 1), nil)
	downgradeEx.Header.Set("X-Script-Token", httpsBoot.Token)
	downgradeEx.Header.Set(service.ScriptFormatHeader, service.ScriptFormatHTA)
	downgradeRec := httptest.NewRecorder()
	router.ServeHTTP(downgradeRec, downgradeEx)
	if downgradeRec.Code == http.StatusOK {
		t.Fatal("HTTPS-minted exchange token was downgraded to plaintext HTTP")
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
	// Unknown /payload.hta and HEAD /payload.hta never leak SPA fallback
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
		if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "SPA_FALLBACK") {
			t.Fatalf("%s %s = %d %q", tc.method, tc.url, rec.Code, rec.Body.String())
		}
	}
	// Admin viewing another user's scripts is now allowed to inspect htaCommand.
	adminRows, err := service.ListUserScriptsWithDB(db, admin, true)
	if err != nil || len(adminRows) != 1 || adminRows[0].HTACommand != item.HTACommand {
		t.Fatalf("admin failed to view foreign htaCommand: %+v err=%v", adminRows, err)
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
			"/api/ai-fallback":           http.MethodPost,
			"/api/ai-fallback/tasks":     http.MethodPost,
			"/api/ai-fallback/status":    http.MethodGet,
			"/api/tiku/evidence":         http.MethodPost,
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
