package api

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/controller"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry/manager"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/util"
)

func TestAdminOnlyCh552WebHidConsoleGate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	SetAPIRouter(r)
	SetWebRouter(embed.FS{}, []byte("<html>spa</html>"), r)

	// Unauthenticated request to maintenance console or full BIN -> 401 (never 200 SPA or static file)
	for _, path := range []string{"/firmware/ch552-webhid/flash.html", "/firmware/ch552-webhid/Ch552WebHid.bin"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated GET %s = %d, want 401", path, rec.Code)
		}
	}
}

func TestLegacyHTAAndPS1EndpointsReturn410Gone(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	SetAPIRouter(r)
	SetWebRouter(embed.FS{}, []byte("<html>spa</html>"), r)

	cases := []struct {
		method string
		path   string
		header map[string]string
	}{
		{http.MethodGet, "/api/script-command/abc1234567890123/bootstrap", nil},
		{http.MethodGet, "/api/scripts/abc1234567890123/bootstrap", nil},
		{http.MethodGet, "/api/script-command/abc1234567890123/exchange-script", nil},
		{http.MethodPost, "/api/script-command/abc1234567890123/exchange-script", nil},
		{http.MethodGet, "/payload.hta", nil},
		{http.MethodGet, "/some-script/payload.hta", nil},
		{http.MethodGet, "/api/script-command/abc1234567890123/file", map[string]string{service.ScriptFormatHeader: service.ScriptFormatHTA}},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(tc.method, tc.path, nil)
		for k, v := range tc.header {
			req.Header.Set(k, v)
		}
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusGone {
			t.Fatalf("%s %s = %d body=%s, want 410 Gone", tc.method, tc.path, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "SCRIPT_LEGACY_PROTOCOL_DISABLED") {
			t.Fatalf("%s %s missing SCRIPT_LEGACY_PROTOCOL_DISABLED: %s", tc.method, tc.path, rec.Body.String())
		}
	}
}

func TestPublicTikuBootstrapDownloadOverPlainHTTPNoRedirect(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TIKU_BOOTSTRAP_DOWNLOAD_DIR", dir)
	artDir := filepath.Join(dir, "x64", "1.0.0")
	if err := os.MkdirAll(artDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sample := append([]byte("MZ"), bytes.Repeat([]byte{0x90}, 128)...)
	if err := os.WriteFile(filepath.Join(artDir, "TikuBootstrap-x64.exe"), sample, 0o644); err != nil {
		t.Fatal(err)
	}

	gin.SetMode(gin.TestMode)
	r := gin.New()
	SetAPIRouter(r)
	SetWebRouter(embed.FS{}, []byte("<html>spa</html>"), r)

	// Plain HTTP download must return 200 directly with NO 301/302 redirect (Win7 RTM Stage 0)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://tiku.example.test/downloads/tiku-bootstrap/windows/x64/1.0.0/TikuBootstrap-x64.exe", nil)
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET TikuBootstrap-x64.exe over HTTP = %d, want 200", rec.Code)
	}
	if !bytes.Equal(rec.Body.Bytes(), sample) {
		t.Fatalf("downloaded bytes mismatch")
	}
	if !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("expected immutable Cache-Control, got %q", rec.Header().Get("Cache-Control"))
	}
}

func TestAuxDevicePolicyFirmwareUploadAndBootstrapV2UsageEndToEnd(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	mgr, err := manager.CreateManager()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := mgr.CloseManager(); err != nil {
			t.Error(err)
		}
	})
	db := mgr.GetDB()
	if err := db.AutoMigrate(&entity.ClientRunLog{}, &entity.IdempotencyRecord{}, &entity.AuxDevice{}, &entity.AuxFirmwareVersion{}, &entity.AuxDeviceUsageLog{}); err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	if err := router.SetTrustedProxies(nil); err != nil {
		t.Fatal(err)
	}
	router.Use(controller.ScriptHostBoundary(db), controller.AgreementSourcePolicy(nil, false))
	SetAPIRouter(router)
	SetWebRouter(embed.FS{}, []byte("<html>spa</html>"), router)

	stamp := fmt.Sprint(time.Now().UnixNano())
	password := "pw-" + t.Name()
	bound := time.Now()
	ownerPhone, ownerWechat := "135"+stamp[len(stamp)-8:], "aux-e2e-owner-wx-"+stamp
	adminPhone, adminWechat := "136"+stamp[len(stamp)-8:], "aux-e2e-admin-wx-"+stamp
	owner := entity.User{Username: "aux-e2e-owner-" + stamp, Password: password, Role: "user", Status: "enabled", RegisterSource: "public", Balance: 300, Phone: &ownerPhone, WechatID: &ownerWechat, PhoneBoundAt: &bound, WechatBoundAt: &bound}
	admin := entity.User{Username: "aux-e2e-admin-" + stamp, Password: password, Role: "admin", Status: "enabled", RegisterSource: "public", Balance: 300, Phone: &adminPhone, WechatID: &adminWechat, PhoneBoundAt: &bound, WechatBoundAt: &bound}
	if err := db.Create(&owner).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&admin).Error; err != nil {
		t.Fatal(err)
	}
	jwtOwner, jwtAdmin := util.GenerateJwtForUser(owner.ID, password), util.GenerateJwtForUser(admin.ID, password)
	signWebUIForTest(t, router, owner.ID, jwtOwner)
	signWebUIForTest(t, router, admin.ID, jwtAdmin)

	// 1. Admin-only /firmware/ch552-webhid/* rejects normal user with 403
	reqUserConsole := httptest.NewRequest(http.MethodGet, "https://console.example/firmware/ch552-webhid/flash.html", nil)
	reqUserConsole.Header.Set("Authorization", "Bearer "+jwtOwner)
	recUserConsole := httptest.NewRecorder()
	router.ServeHTTP(recUserConsole, reqUserConsole)
	if recUserConsole.Code != http.StatusForbidden {
		t.Fatalf("normal user GET /firmware/ch552-webhid/flash.html = %d, want 403", recUserConsole.Code)
	}

	// 2. Upload real compiled Ch552WebHid.zip as admin & verify non-admin cannot fetch Ch552WebHid.bin
	_, thisFile, _, _ := runtime.Caller(0)
	zipPath := filepath.Join(filepath.Dir(thisFile), "..", "..", "web", "public", "firmware", "ch552-webhid", "Ch552WebHid.zip")
	zipBytes, err := os.ReadFile(zipPath)
	if err != nil {
		t.Fatalf("read %s: %v", zipPath, err)
	}
	var mp bytes.Buffer
	mw := multipart.NewWriter(&mp)
	_ = mw.WriteField("publish", "true")
	_ = mw.WriteField("notes", "e2e test build")
	part, err := mw.CreateFormFile("file", "Ch552WebHid.zip")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(zipBytes)
	_ = mw.Close()

	upReq := httptest.NewRequest(http.MethodPost, "https://console.example/api/admin/aux-firmware/upload", &mp)
	upReq.Header.Set("Authorization", "Bearer "+jwtAdmin)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upRec := httptest.NewRecorder()
	router.ServeHTTP(upRec, upReq)
	if upRec.Code != http.StatusOK {
		t.Fatalf("admin upload Ch552WebHid.zip = %d: %s", upRec.Code, upRec.Body.String())
	}

	// 3. Whitelist/Blacklist SN authorization enforcement + firmware download SN gate
	const sn = "1A2B3C4D"
	// Blacklist SN -> authorize returns 403 and firmware download returns 403
	blReq := httptest.NewRequest(http.MethodPost, "https://console.example/api/admin/aux-devices", strings.NewReader(`{"sn":"`+sn+`","status":"blacklist","label":"blocked"}`))
	blReq.Header.Set("Authorization", "Bearer "+jwtAdmin)
	blReq.Header.Set("Content-Type", "application/json")
	blRec := httptest.NewRecorder()
	router.ServeHTTP(blRec, blReq)
	if blRec.Code != http.StatusOK {
		t.Fatalf("create blacklist device = %d: %s", blRec.Code, blRec.Body.String())
	}
	authDeniedReq := httptest.NewRequest(http.MethodPost, "https://console.example/api/aux-devices/authorize", strings.NewReader(`{"sn":"`+sn+`"}`))
	authDeniedReq.Header.Set("Authorization", "Bearer "+jwtOwner)
	authDeniedReq.Header.Set("Content-Type", "application/json")
	authDeniedRec := httptest.NewRecorder()
	router.ServeHTTP(authDeniedRec, authDeniedReq)
	if authDeniedRec.Code != http.StatusForbidden {
		t.Fatalf("blacklisted device authorize = %d, want 403 (%s)", authDeniedRec.Code, authDeniedRec.Body.String())
	}
	blDlReq := httptest.NewRequest(http.MethodGet, "https://console.example/api/aux-firmware/current/file/OnlyA.bin?sn="+sn, nil)
	blDlReq.Header.Set("Authorization", "Bearer "+jwtOwner)
	blDlRec := httptest.NewRecorder()
	router.ServeHTTP(blDlRec, blDlReq)
	if blDlRec.Code != http.StatusForbidden {
		t.Fatalf("blacklisted device download OnlyA.bin = %d, want 403", blDlRec.Code)
	}
	// Switch mode to whitelist_only and whitelist SN -> authorize returns 200
	modeReq := httptest.NewRequest(http.MethodPut, "https://console.example/api/admin/aux-devices/policy", strings.NewReader(`{"authMode":"whitelist_only"}`))
	modeReq.Header.Set("Authorization", "Bearer "+jwtAdmin)
	modeReq.Header.Set("Content-Type", "application/json")
	modeRec := httptest.NewRecorder()
	router.ServeHTTP(modeRec, modeReq)
	if modeRec.Code != http.StatusOK {
		t.Fatalf("switch authMode = %d: %s", modeRec.Code, modeRec.Body.String())
	}
	var dev struct {
		ID int64 `json:"id"`
	}
	_ = json.Unmarshal(blRec.Body.Bytes(), &dev)
	wlReq := httptest.NewRequest(http.MethodPut, fmt.Sprintf("https://console.example/api/admin/aux-devices/%d", dev.ID), strings.NewReader(`{"status":"whitelist","label":"approved"}`))
	wlReq.Header.Set("Authorization", "Bearer "+jwtAdmin)
	wlReq.Header.Set("Content-Type", "application/json")
	wlRec := httptest.NewRecorder()
	router.ServeHTTP(wlRec, wlReq)
	if wlRec.Code != http.StatusOK {
		t.Fatalf("update device to whitelist = %d: %s", wlRec.Code, wlRec.Body.String())
	}
	authOkReq := httptest.NewRequest(http.MethodPost, "https://console.example/api/aux-devices/authorize", strings.NewReader(`{"sn":"`+sn+`","boot0Version":1,"boot0Abi":1,"appVersion":2,"forFlash":true}`))
	authOkReq.Header.Set("Authorization", "Bearer "+jwtOwner)
	authOkReq.Header.Set("Content-Type", "application/json")
	authOkRec := httptest.NewRecorder()
	router.ServeHTTP(authOkRec, authOkReq)
	if authOkRec.Code != http.StatusOK {
		t.Fatalf("whitelisted device authorize = %d: %s", authOkRec.Code, authOkRec.Body.String())
	}
	// Normal user with whitelisted SN can download OnlyA/Boot0/Boot0Copier, but is forbidden from full 14KiB Ch552WebHid.bin
	for _, tc := range []struct {
		file string
		want int
	}{
		{"OnlyA.bin", http.StatusOK},
		{"Boot0.bin", http.StatusOK},
		{"Boot0Copier.bin", http.StatusOK},
		{"Ch552WebHid.bin", http.StatusForbidden},
	} {
		req := httptest.NewRequest(http.MethodGet, "https://console.example/api/aux-firmware/current/file/"+tc.file+"?sn="+sn, nil)
		req.Header.Set("Authorization", "Bearer "+jwtOwner)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("normal user GET aux-firmware %s = %d, want %d (%s)", tc.file, rec.Code, tc.want, rec.Body.String())
		}
	}
	// Admin can download Ch552WebHid.bin (14336 bytes) without SN restriction
	admBinReq := httptest.NewRequest(http.MethodGet, "https://console.example/api/aux-firmware/current/file/Ch552WebHid.bin", nil)
	admBinReq.Header.Set("Authorization", "Bearer "+jwtAdmin)
	admBinRec := httptest.NewRecorder()
	router.ServeHTTP(admBinRec, admBinReq)
	if admBinRec.Code != http.StatusOK || admBinRec.Body.Len() != 14336 {
		t.Fatalf("admin GET Ch552WebHid.bin = %d len=%d, want 200 len=14336", admBinRec.Code, admBinRec.Body.Len())
	}

	// 4. Full v2 bootstrap handshake -> exchange-bootstrap-v2 with auxDeviceSn -> /file -> /activate -> /script-run-log -> usage-logs linkage
	exeBytes := []byte("MZ-aux-e2e-binary-payload-0123456789")
	wantSum := sha256.Sum256(exeBytes)
	wantSHA := hex.EncodeToString(wantSum[:])
	version, err := service.UploadScriptVersionWithDB(db, admin, "aux-e2e-"+stamp, "fixture.exe", exeBytes, true)
	if err != nil {
		t.Fatal(err)
	}
	release, err := (service.AgreementStore{DB: db, Scope: service.ClientKindExamClient}).Current()
	if err != nil {
		t.Fatal(err)
	}
	createReq := httptest.NewRequest(http.MethodPost, "https://console.example/api/scripts", strings.NewReader(fmt.Sprintf(
		`{"name":"aux-e2e","versionId":%d,"agreement":{"accepted":true,"version":%q,"content_hash":%q}}`,
		version.ID, release.Version, service.AgreementContentHash(release.Body))))
	createReq.Header.Set("Authorization", "Bearer "+jwtOwner)
	createReq.Header.Set("Content-Type", "application/json")
	createRec := httptest.NewRecorder()
	router.ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusOK {
		t.Fatalf("create script = %d: %s", createRec.Code, createRec.Body.String())
	}
	var item service.ScriptListItem
	if err := json.Unmarshal(createRec.Body.Bytes(), &item); err != nil {
		t.Fatal(err)
	}

	// POST entry with v2 protocol
	postEntry := httptest.NewRequest(http.MethodPost, item.DownloadURL, nil)
	postEntry.Header.Set(service.ScriptStartHeader, service.ScriptStartHeaderValue)
	postEntry.Header.Set(service.ScriptProtocolHeader, service.ScriptProtocolV2)
	postEntryRec := httptest.NewRecorder()
	router.ServeHTTP(postEntryRec, postEntry)
	if postEntryRec.Code != http.StatusOK {
		t.Fatalf("v2 POST entry = %d: %s", postEntryRec.Code, postEntryRec.Body.String())
	}
	var boot struct {
		ExchangeURL string `json:"exchangeUrl"`
		Token       string `json:"token"`
	}
	_ = json.Unmarshal(postEntryRec.Body.Bytes(), &boot)

	// POST exchange-bootstrap-v2 carrying auxDeviceSn
	exReq := httptest.NewRequest(http.MethodPost, boot.ExchangeURL, strings.NewReader(`{"auxDeviceSn":"`+sn+`"}`))
	exReq.Header.Set("Content-Type", "application/json")
	exReq.Header.Set("X-Script-Token", boot.Token)
	exReq.Header.Set(service.ScriptProtocolHeader, service.ScriptProtocolV2)
	exRec := httptest.NewRecorder()
	router.ServeHTTP(exRec, exReq)
	if exRec.Code != http.StatusOK {
		t.Fatalf("exchange-bootstrap-v2 = %d: %s", exRec.Code, exRec.Body.String())
	}
	var manifest struct {
		DownloadURL     string `json:"downloadUrl"`
		ActivationToken string `json:"activationToken"`
		SHA256          string `json:"sha256"`
		BootstrapB64    string `json:"bootstrapB64"`
		AuxDeviceSN     string `json:"auxDeviceSn"`
	}
	_ = json.Unmarshal(exRec.Body.Bytes(), &manifest)
	if manifest.SHA256 != wantSHA || manifest.AuxDeviceSN != sn {
		t.Fatalf("manifest mismatch: %+v", manifest)
	}
	cfgRaw, _ := base64.StdEncoding.DecodeString(manifest.BootstrapB64)
	if !strings.Contains(string(cfgRaw), `"common.settings.tiku-adapter.aux-device-sn":"`+sn+`"`) {
		t.Fatalf("bootstrapB64 missing aux-device-sn for cross-UAC preservation: %s", string(cfgRaw))
	}

	// Activate session
	identity := strings.Repeat("7a", 32)
	actReq := httptest.NewRequest(http.MethodPost, "https://console.example/api/script-command/"+item.ShortCode+"/activate",
		strings.NewReader(`{"activationToken":"`+manifest.ActivationToken+`","identity":"`+identity+`","auxDeviceSn":"`+sn+`"}`))
	actReq.Header.Set("Content-Type", "application/json")
	actReq.RemoteAddr = "127.0.0.1:4555"
	actRec := httptest.NewRecorder()
	router.ServeHTTP(actRec, actReq)
	if actRec.Code != http.StatusOK {
		t.Fatalf("activate = %d: %s", actRec.Code, actRec.Body.String())
	}
	var grant service.ScriptRunSessionGrant
	_ = json.Unmarshal(actRec.Body.Bytes(), &grant)

	// Upload script-run-log carrying aux_device_sn
	logReq := httptest.NewRequest(http.MethodPost, "https://console.example/api/extension-logs/script-run-log",
		strings.NewReader(`{"version":"6.5.0","text":"startup with ch552","aux_device_sn":"`+sn+`","in_progress":false}`))
	logReq.Header.Set("Authorization", "Bearer "+grant.Token)
	logReq.Header.Set("X-Script-Identity", identity)
	logReq.Header.Set("Content-Type", "application/json")
	logReq.RemoteAddr = "127.0.0.1:4555"
	logRec := httptest.NewRecorder()
	router.ServeHTTP(logRec, logReq)
	if logRec.Code != http.StatusNoContent {
		t.Fatalf("script-run-log = %d: %s", logRec.Code, logRec.Body.String())
	}

	// Verify ClientRunLog and AuxDeviceUsageLog are persisted and linked to owner.ID + client_run_log_id
	var runLog entity.ClientRunLog
	if err := db.Where("user_id = ? AND aux_device_sn = ?", owner.ID, sn).First(&runLog).Error; err != nil {
		t.Fatalf("ClientRunLog missing aux_device_sn: %v", err)
	}
	logsReq := httptest.NewRequest(http.MethodGet, "https://console.example/api/admin/aux-devices/usage-logs?sn="+sn, nil)
	logsReq.Header.Set("Authorization", "Bearer "+jwtAdmin)
	logsRec := httptest.NewRecorder()
	router.ServeHTTP(logsRec, logsReq)
	if logsRec.Code != http.StatusOK {
		t.Fatalf("GET usage-logs = %d: %s", logsRec.Code, logsRec.Body.String())
	}
	var usagePage struct {
		Total int64 `json:"total"`
		Items []struct {
			DeviceSN       string `json:"sn"`
			UserID         int32  `json:"userId"`
			ClientRunLogID *int64 `json:"clientRunLogId"`
		} `json:"items"`
	}
	if err := json.Unmarshal(logsRec.Body.Bytes(), &usagePage); err != nil || usagePage.Total < 1 {
		t.Fatalf("usage-logs unexpected: %s (%v)", logsRec.Body.String(), err)
	}
	foundLinked := false
	for _, u := range usagePage.Items {
		if u.DeviceSN == sn && u.UserID == owner.ID && u.ClientRunLogID != nil && *u.ClientRunLogID == runLog.ID {
			foundLinked = true
		}
	}
	if !foundLinked {
		t.Fatalf("usage log not linked to user_id=%d and client_run_log_id=%d: %s", owner.ID, runLog.ID, logsRec.Body.String())
	}
}
