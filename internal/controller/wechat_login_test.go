package controller

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
)

func TestCreateWechatLoginQRCodeControllerReturnsQRCodePayload(t *testing.T) {
	gin.SetMode(gin.TestMode)
	originalSettings := loadWechatLoginSettings
	originalCreate := createWechatLoginQRCodeWithDB
	defer func() {
		loadWechatLoginSettings = originalSettings
		createWechatLoginQRCodeWithDB = originalCreate
	}()
	loadWechatLoginSettings = func() (service.SystemSettingDetail, error) {
		return service.SystemSettingDetail{
			WechatLoginEnabled:     true,
			WechatScanLoginEnabled: true,
			WechatAPIBaseURL:       "https://wechat.example.com",
			WechatAPIBearerToken:   "token",
		}, nil
	}
	createWechatLoginQRCodeWithDB = func(client service.WechatLoginClient) (service.WechatQRCodeResult, error) {
		if client.BaseURL != "https://wechat.example.com" || client.Token != "token" {
			t.Fatalf("unexpected client: %+v", client)
		}
		return service.WechatQRCodeResult{
			SceneID:         "scene-1",
			LoginToken:      "login-token-1",
			QRCodeImageData: "data:image/png;base64,QUJD",
			ExpireSeconds:   180,
		}, nil
	}

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/public/wechat-login/qrcode", nil)

	CreateWechatLoginQRCode(ctx)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d with body %s", recorder.Code, recorder.Body.String())
	}
	if body := recorder.Body.String(); !strings.Contains(body, "login-token-1") || !strings.Contains(body, "qrcodeImageData") {
		t.Fatalf("unexpected body %s", body)
	}
}

func TestCheckWechatLoginStatusControllerReturnsNeedBind(t *testing.T) {
	gin.SetMode(gin.TestMode)
	originalSettings := loadWechatLoginSettings
	originalCheck := checkWechatLoginStatusWithDB
	defer func() {
		loadWechatLoginSettings = originalSettings
		checkWechatLoginStatusWithDB = originalCheck
	}()
	loadWechatLoginSettings = func() (service.SystemSettingDetail, error) {
		return service.SystemSettingDetail{
			WechatLoginEnabled:     true,
			WechatScanLoginEnabled: true,
			WechatAPIBaseURL:       "https://wechat.example.com",
			WechatAPIBearerToken:   "token",
		}, nil
	}
	checkWechatLoginStatusWithDB = func(input service.WechatLoginStatusInput) (service.WechatLoginStatusResult, error) {
		if input.LoginToken != "login-token-1" {
			t.Fatalf("unexpected login token %s", input.LoginToken)
		}
		return service.WechatLoginStatusResult{Status: service.WechatLoginStatusNeedBind, BindToken: "bind-token-1"}, nil
	}

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/public/wechat-login/status?loginToken=login-token-1", nil)

	CheckWechatLoginStatus(ctx)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d with body %s", recorder.Code, recorder.Body.String())
	}
	if body := recorder.Body.String(); !strings.Contains(body, "need_bind") || !strings.Contains(body, "bind-token-1") {
		t.Fatalf("unexpected body %s", body)
	}
}

func TestCheckWechatLoginStatusControllerBindPurposeDoesNotSetAuthCookie(t *testing.T) {
	gin.SetMode(gin.TestMode)
	originalSettings := loadWechatLoginSettings
	originalCheck := checkWechatLoginStatusWithDB
	defer func() {
		loadWechatLoginSettings = originalSettings
		checkWechatLoginStatusWithDB = originalCheck
	}()
	loadWechatLoginSettings = func() (service.SystemSettingDetail, error) {
		return service.SystemSettingDetail{
			WechatLoginEnabled:     true,
			WechatScanLoginEnabled: true,
			WechatAPIBaseURL:       "https://wechat.example.com",
			WechatAPIBearerToken:   "token",
		}, nil
	}
	checkWechatLoginStatusWithDB = func(input service.WechatLoginStatusInput) (service.WechatLoginStatusResult, error) {
		if !input.BindOnly {
			t.Fatal("binding status must use the non-login service path")
		}
		return service.WechatLoginStatusResult{Status: service.WechatLoginStatusSuccess, JWT: "jwt-other-user"}, nil
	}

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/public/wechat-login/status?loginToken=login-token-1&purpose=bind", nil)

	CheckWechatLoginStatus(ctx)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d with body %s", recorder.Code, recorder.Body.String())
	}
	if cookie := recorder.Header().Get("Set-Cookie"); strings.Contains(cookie, authCookieName) {
		t.Fatalf("binding status must not set auth cookie, got %q", cookie)
	}
	if strings.Contains(recorder.Body.String(), "jwt-other-user") {
		t.Fatalf("binding status must not return login credentials: %s", recorder.Body.String())
	}
}

func TestLoginWechatByCodeControllerReturnsNeedBind(t *testing.T) {
	gin.SetMode(gin.TestMode)
	originalSettings := loadWechatLoginSettings
	originalLoginByCode := loginWechatByCodeWithDB
	defer func() {
		loadWechatLoginSettings = originalSettings
		loginWechatByCodeWithDB = originalLoginByCode
	}()
	loadWechatLoginSettings = func() (service.SystemSettingDetail, error) {
		return service.SystemSettingDetail{
			WechatLoginEnabled:     true,
			WechatCodeLoginEnabled: true,
			WechatAPIBaseURL:       "https://wechat.example.com",
			WechatAPIBearerToken:   "token",
		}, nil
	}
	loginWechatByCodeWithDB = func(input service.WechatCodeLoginInput) (service.WechatLoginStatusResult, error) {
		if input.Code != "104014" {
			t.Fatalf("unexpected wechat code %s", input.Code)
		}
		if input.Client.BaseURL != "https://wechat.example.com" || input.Client.Token != "token" {
			t.Fatalf("unexpected client: %+v", input.Client)
		}
		return service.WechatLoginStatusResult{Status: service.WechatLoginStatusNeedBind, BindToken: "bind-token-code"}, nil
	}

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/public/wechat-login/code", bytes.NewBufferString(`{"code":"104014"}`))
	ctx.Request.Header.Set("Content-Type", "application/json")

	LoginWechatByCode(ctx)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d with body %s", recorder.Code, recorder.Body.String())
	}
	if body := recorder.Body.String(); !strings.Contains(body, "need_bind") || !strings.Contains(body, "bind-token-code") {
		t.Fatalf("unexpected body %s", body)
	}
}

func TestResolveAdminWechatIDByScanReturnsWechatID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	originalSettings := loadWechatLoginSettings
	originalResolve := resolveAdminWechatScanID
	defer func() {
		loadWechatLoginSettings = originalSettings
		resolveAdminWechatScanID = originalResolve
	}()
	loadWechatLoginSettings = func() (service.SystemSettingDetail, error) {
		return service.SystemSettingDetail{
			WechatLoginEnabled:     true,
			WechatScanLoginEnabled: true,
			WechatAPIBaseURL:       "https://wechat.example.com",
			WechatAPIBearerToken:   "token",
		}, nil
	}
	resolveAdminWechatScanID = func(client service.WechatLoginClient, loginToken string) (service.WechatScanIDResult, error) {
		if client.BaseURL != "https://wechat.example.com" || client.Token != "token" || loginToken != "login-token-1" {
			t.Fatalf("unexpected scan input client=%+v loginToken=%s", client, loginToken)
		}
		return service.WechatScanIDResult{Status: service.WechatLoginStatusSuccess, WechatID: "openid-scan"}, nil
	}

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Set("user", &entity.User{ID: 1, Role: "admin", Status: "enabled"})
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/user/wechat/scan-id?loginToken=login-token-1", nil)

	ResolveAdminWechatIDByScan(ctx)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d with body %s", recorder.Code, recorder.Body.String())
	}
	if body := recorder.Body.String(); !strings.Contains(body, "openid-scan") || strings.Contains(body, "jwt") {
		t.Fatalf("unexpected body %s", body)
	}
}

func TestResolveAdminWechatIDByCodeReturnsWechatID(t *testing.T) {
	gin.SetMode(gin.TestMode)
	originalSettings := loadWechatLoginSettings
	originalFetch := fetchWechatUserIDByCode
	defer func() {
		loadWechatLoginSettings = originalSettings
		fetchWechatUserIDByCode = originalFetch
	}()
	loadWechatLoginSettings = func() (service.SystemSettingDetail, error) {
		return service.SystemSettingDetail{
			WechatLoginEnabled:     true,
			WechatCodeLoginEnabled: true,
			WechatAPIBaseURL:       "https://wechat.example.com",
			WechatAPIBearerToken:   "token",
		}, nil
	}
	fetchWechatUserIDByCode = func(client service.WechatLoginClient, code string) (string, error) {
		if client.BaseURL != "https://wechat.example.com" || client.Token != "token" || code != "104014" {
			t.Fatalf("unexpected code input client=%+v code=%s", client, code)
		}
		return "openid-code", nil
	}

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Set("user", &entity.User{ID: 1, Role: "admin", Status: "enabled"})
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/user/wechat/code-id", bytes.NewBufferString(`{"code":"104014"}`))
	ctx.Request.Header.Set("Content-Type", "application/json")

	ResolveAdminWechatIDByCode(ctx)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d with body %s", recorder.Code, recorder.Body.String())
	}
	if body := recorder.Body.String(); !strings.Contains(body, "openid-code") || strings.Contains(body, "jwt") {
		t.Fatalf("unexpected body %s", body)
	}
}

func TestBindWechatLoginControllerReturnsJWT(t *testing.T) {
	gin.SetMode(gin.TestMode)
	_ = newUserControllerTestDB(t)
	originalSettings := loadWechatLoginSettings
	originalConsume := consumeCaptchaTokenWithDB
	originalBind := bindWechatLoginWithDB
	defer func() {
		loadWechatLoginSettings = originalSettings
		consumeCaptchaTokenWithDB = originalConsume
		bindWechatLoginWithDB = originalBind
	}()
	loadWechatLoginSettings = func() (service.SystemSettingDetail, error) {
		return service.SystemSettingDetail{WechatLoginEnabled: true}, nil
	}
	consumeCalls := 0
	consumeCaptchaTokenWithDB = func(token, scene, _ string) error {
		consumeCalls++
		if token != "captcha-ok" || scene != service.CaptchaSceneLoginPassword {
			t.Fatalf("unexpected captcha token=%q scene=%q", token, scene)
		}
		return nil
	}
	bindWechatLoginWithDB = func(input service.WechatBindInput) (service.WechatBindResult, error) {
		if input.BindToken != "bind-token-1" || input.Username != "existing" || input.Password != "Abc12345!" {
			t.Fatalf("unexpected bind input: %+v", input)
		}
		return service.WechatBindResult{JWT: "jwt-1"}, nil
	}

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/public/wechat-login/bind", bytes.NewBufferString(`{"bindToken":"bind-token-1","username":"existing","password":"Abc12345!","captchaToken":"captcha-ok"}`))
	ctx.Request.Header.Set("Content-Type", "application/json")

	BindWechatLogin(ctx)

	if recorder.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d with body %s", recorder.Code, recorder.Body.String())
	}
	if consumeCalls != 1 {
		t.Fatalf("expected captcha to be consumed once, got %d", consumeCalls)
	}
	if body := recorder.Body.String(); !strings.Contains(body, "jwt-1") {
		t.Fatalf("unexpected body %s", body)
	}
}

func TestBindWechatLoginControllerEnforcesSwitchCaptchaAndLockout(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newUserControllerTestDB(t)
	if err := db.AutoMigrate(&entity.LoginAttempt{}, &entity.LoginFailureEvent{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&entity.SystemSetting{Key: service.LoginMaxAttemptsSettingKey, Value: "2"}).Error; err != nil {
		t.Fatal(err)
	}
	originalSettings := loadWechatLoginSettings
	originalConsume := consumeCaptchaTokenWithDB
	originalBind := bindWechatLoginWithDB
	originalAdminDB := adminLoginDBOverride
	adminLoginDBOverride = db
	defer func() {
		loadWechatLoginSettings = originalSettings
		consumeCaptchaTokenWithDB = originalConsume
		bindWechatLoginWithDB = originalBind
		adminLoginDBOverride = originalAdminDB
	}()

	// 1. WechatLoginEnabled=false rejects immediately.
	loadWechatLoginSettings = func() (service.SystemSettingDetail, error) {
		return service.SystemSettingDetail{WechatLoginEnabled: false}, nil
	}
	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/public/wechat-login/bind", bytes.NewBufferString(`{"bindToken":"t","username":"u","password":"p","captchaToken":"c"}`))
	ctx.Request.Header.Set("Content-Type", "application/json")
	BindWechatLogin(ctx)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "未开启") {
		t.Fatalf("disabled wechat login status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 2. Missing captcha is rejected and counted; repeated failures trigger 429 lockout.
	loadWechatLoginSettings = func() (service.SystemSettingDetail, error) {
		return service.SystemSettingDetail{WechatLoginEnabled: true}, nil
	}
	consumeCaptchaTokenWithDB = func(token, _, _ string) error {
		if token == "" {
			return errors.New("请先完成人机验证")
		}
		return nil
	}
	bindWechatLoginWithDB = func(service.WechatBindInput) (service.WechatBindResult, error) {
		return service.WechatBindResult{}, errors.New("用户名或密码错误")
	}

	for attempt, body := range []string{
		`{"bindToken":"t","username":"locked_bind_user","password":"wrong"}`,
		`{"bindToken":"t","username":"locked_bind_user","password":"wrong","captchaToken":"ok"}`,
	} {
		rec = httptest.NewRecorder()
		ctx, _ = gin.CreateTestContext(rec)
		ctx.Request = httptest.NewRequest(http.MethodPost, "/api/public/wechat-login/bind", bytes.NewBufferString(body))
		ctx.Request.Header.Set("Content-Type", "application/json")
		ctx.Request.RemoteAddr = "203.0.113.50:1234"
		BindWechatLogin(ctx)
		if attempt == 0 && rec.Code != http.StatusBadRequest {
			t.Fatalf("attempt 0 status=%d want 400 body=%s", rec.Code, rec.Body.String())
		}
		if attempt == 1 && rec.Code != http.StatusTooManyRequests {
			t.Fatalf("attempt 1 should lock out with 429, got %d body=%s", rec.Code, rec.Body.String())
		}
	}
}

func TestCheckWechatLoginStatusMapsBlacklistBlockedTo403(t *testing.T) {
	gin.SetMode(gin.TestMode)
	originalSettings := loadWechatLoginSettings
	originalCheck := checkWechatLoginStatusWithDB
	defer func() {
		loadWechatLoginSettings = originalSettings
		checkWechatLoginStatusWithDB = originalCheck
	}()
	loadWechatLoginSettings = func() (service.SystemSettingDetail, error) {
		return service.SystemSettingDetail{
			WechatLoginEnabled:     true,
			WechatScanLoginEnabled: true,
			WechatAPIBaseURL:       "https://wechat.example.com",
			WechatAPIBearerToken:   "token",
		}, nil
	}
	checkWechatLoginStatusWithDB = func(service.WechatLoginStatusInput) (service.WechatLoginStatusResult, error) {
		return service.WechatLoginStatusResult{}, service.NewBlacklistBlockedError(service.BlacklistMatch{
			Kind:   service.BlacklistKindWechat,
			Reason: "风险微信禁止登录",
		})
	}

	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/public/wechat-login/status?loginToken=t1", nil)
	CheckWechatLoginStatus(ctx)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for blacklisted wechat scan status, got %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "风险微信禁止登录") {
		t.Fatalf("expected blacklist reason in body, got %s", rec.Body.String())
	}
}

func TestLegacyWechatUserByCodeEnforcesSwitchesAndRateLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	originalSettings := loadWechatLoginSettings
	originalFetch := fetchWechatUserIDByCode
	legacyWechatUserRateLimiter.reset()
	defer func() {
		loadWechatLoginSettings = originalSettings
		fetchWechatUserIDByCode = originalFetch
		legacyWechatUserRateLimiter.reset()
	}()
	fetchWechatUserIDByCode = func(service.WechatLoginClient, string) (string, error) {
		return "openid-legacy", nil
	}

	for _, tc := range []struct {
		name        string
		loginOn     bool
		codeLoginOn bool
	}{
		{"wechat login disabled", false, true},
		{"wechat code login disabled", true, false},
	} {
		loadWechatLoginSettings = func() (service.SystemSettingDetail, error) {
			return service.SystemSettingDetail{
				WechatLoginEnabled:     tc.loginOn,
				WechatCodeLoginEnabled: tc.codeLoginOn,
				WechatAPIBaseURL:       "https://wechat.example.com",
				WechatAPIBearerToken:   "token",
			}, nil
		}
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ctx.Request = httptest.NewRequest(http.MethodGet, "/api/public/wechat/user?code=123456", nil)
		ctx.Request.RemoteAddr = "198.51.100.10:1234"
		LegacyWechatUserByCode(ctx)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: expected 400, got %d body=%s", tc.name, rec.Code, rec.Body.String())
		}
	}

	loadWechatLoginSettings = func() (service.SystemSettingDetail, error) {
		return service.SystemSettingDetail{
			WechatLoginEnabled:     true,
			WechatCodeLoginEnabled: true,
			WechatAPIBaseURL:       "https://wechat.example.com",
			WechatAPIBearerToken:   "token",
		}, nil
	}
	for i := 0; i < 10; i++ {
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ctx.Request = httptest.NewRequest(http.MethodGet, "/api/public/wechat/user?code=123456", nil)
		ctx.Request.RemoteAddr = "198.51.100.20:1234"
		LegacyWechatUserByCode(ctx)
		if rec.Code != http.StatusOK {
			t.Fatalf("call %d expected 200, got %d body=%s", i, rec.Code, rec.Body.String())
		}
	}
	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/public/wechat/user?code=123456", nil)
	ctx.Request.RemoteAddr = "198.51.100.20:1234"
	LegacyWechatUserByCode(ctx)
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("expected 429 with Retry-After after burst, got %d headers=%v body=%s", rec.Code, rec.Header(), rec.Body.String())
	}
}

func TestWechatLoginWebSocketReaderExitsWithoutLeakOnInboundFlood(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousSettings, previousProbe := loadWechatLoginSettings, probeWechatScanStatusWithDB
	previousStore := service.DefaultWechatLoginSessionStore
	t.Cleanup(func() {
		loadWechatLoginSettings, probeWechatScanStatusWithDB = previousSettings, previousProbe
		service.DefaultWechatLoginSessionStore = previousStore
	})
	loadWechatLoginSettings = func() (service.SystemSettingDetail, error) {
		return service.SystemSettingDetail{
			WechatLoginEnabled:     true,
			WechatScanLoginEnabled: true,
			WechatAPIBaseURL:       "https://wechat.example.com",
			WechatAPIBearerToken:   "token",
		}, nil
	}
	probeStarted := make(chan struct{})
	releaseProbe := make(chan struct{})
	probeWechatScanStatusWithDB = func(service.WechatScanProbeInput) (service.WechatScanProbeResult, error) {
		select {
		case <-probeStarted:
		default:
			close(probeStarted)
		}
		<-releaseProbe
		return service.WechatScanProbeResult{Status: service.WechatLoginStatusExpired}, nil
	}
	service.DefaultWechatLoginSessionStore = service.NewWechatLoginSessionStore()
	service.DefaultWechatLoginSessionStore.Create("leak-check", time.Now(), time.Now().Add(time.Minute))

	engine := gin.New()
	handlerDone := make(chan struct{})
	engine.GET("/ws", func(c *gin.Context) {
		defer close(handlerDone)
		WechatLoginWebSocket(c)
	})
	server := httptest.NewServer(engine)
	defer server.Close()

	before := runtime.NumGoroutine()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/ws?loginToken=leak-check", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	<-probeStarted
	// Flood > inbound buffer capacity (8) while main loop is blocked in initial probe.
	for i := 0; i < 16; i++ {
		if err := conn.WriteJSON(map[string]any{"type": "noop", "timestamp": i}); err != nil {
			t.Fatalf("write flood msg %d: %v", i, err)
		}
	}
	close(releaseProbe)
	select {
	case <-handlerDone:
	case <-time.After(3 * time.Second):
		t.Fatal("websocket handler did not exit")
	}
	_ = conn.Close()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= before+1 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("potential goroutine leak: before=%d after=%d", before, runtime.NumGoroutine())
}

func TestWechatLoginWebSocketSendsStatusAndPong(t *testing.T) {
	gin.SetMode(gin.TestMode)
	originalSettings := loadWechatLoginSettings
	originalProbe := probeWechatScanStatusWithDB
	originalStore := service.DefaultWechatLoginSessionStore
	defer func() {
		loadWechatLoginSettings = originalSettings
		probeWechatScanStatusWithDB = originalProbe
		service.DefaultWechatLoginSessionStore = originalStore
	}()
	loadWechatLoginSettings = func() (service.SystemSettingDetail, error) {
		return service.SystemSettingDetail{
			WechatLoginEnabled:     true,
			WechatScanLoginEnabled: true,
			WechatAPIBaseURL:       "https://wechat.example.com",
			WechatAPIBearerToken:   "token",
		}, nil
	}
	probeWechatScanStatusWithDB = func(service.WechatScanProbeInput) (service.WechatScanProbeResult, error) {
		return service.WechatScanProbeResult{Status: service.WechatLoginStatusPending}, nil
	}
	store := service.NewWechatLoginSessionStore()
	store.Create("login-token-ws", time.Now(), time.Now().Add(time.Minute))
	service.DefaultWechatLoginSessionStore = store

	engine := gin.New()
	engine.GET("/ws", WechatLoginWebSocket)
	server := httptest.NewServer(engine)
	defer server.Close()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws?loginToken=login-token-ws"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial websocket: %v", err)
	}
	defer conn.Close()

	var initial map[string]any
	if err := conn.ReadJSON(&initial); err != nil {
		t.Fatalf("read initial status: %v", err)
	}
	if initial["type"] != "status" || initial["status"] != "pending" {
		t.Fatalf("unexpected initial message: %+v", initial)
	}
	if err := conn.WriteJSON(map[string]any{"type": "ping", "timestamp": 1}); err != nil {
		t.Fatalf("write ping: %v", err)
	}
	var pong map[string]any
	if err := conn.ReadJSON(&pong); err != nil {
		t.Fatalf("read pong: %v", err)
	}
	if pong["type"] != "pong" {
		t.Fatalf("unexpected pong: %+v", pong)
	}
}

func TestWechatLoginWebSocketDeliversTerminalStatusBeforeClose(t *testing.T) {
	for _, status := range []string{service.WechatLoginStatusSuccess, service.WechatLoginStatusNeedBind, service.WechatLoginStatusExpired} {
		for _, alreadyScanned := range []bool{true, false} {
			t.Run(status+map[bool]string{true: "/initial", false: "/after-poll"}[alreadyScanned], func(t *testing.T) {
				gin.SetMode(gin.TestMode)
				previousSettings, previousProbe := loadWechatLoginSettings, probeWechatScanStatusWithDB
				previousStore := service.DefaultWechatLoginSessionStore
				t.Cleanup(func() {
					loadWechatLoginSettings, probeWechatScanStatusWithDB = previousSettings, previousProbe
					service.DefaultWechatLoginSessionStore = previousStore
				})
				loadWechatLoginSettings = func() (service.SystemSettingDetail, error) {
					return service.SystemSettingDetail{WechatLoginEnabled: true, WechatScanLoginEnabled: true, WechatAPIBaseURL: "https://wechat.example.com", WechatAPIBearerToken: "token"}, nil
				}
				calls := 0
				probeWechatScanStatusWithDB = func(service.WechatScanProbeInput) (service.WechatScanProbeResult, error) {
					calls++
					if !alreadyScanned && calls == 1 {
						return service.WechatScanProbeResult{Status: service.WechatLoginStatusPending}, nil
					}
					return service.WechatScanProbeResult{Status: status}, nil
				}
				service.DefaultWechatLoginSessionStore = service.NewWechatLoginSessionStore()
				service.DefaultWechatLoginSessionStore.Create("terminal-session", time.Now(), time.Now().Add(time.Minute))
				engine := gin.New()
				engine.GET("/ws", WechatLoginWebSocket)
				server := httptest.NewServer(engine)
				defer server.Close()
				conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/ws?loginToken=terminal-session", nil)
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				_ = conn.SetReadDeadline(time.Now().Add(4 * time.Second))
				for _, want := range []string{service.WechatLoginStatusPending, status} {
					var message map[string]any
					if err := conn.ReadJSON(&message); err != nil {
						t.Fatalf("read %s before close: %v", want, err)
					}
					if message["type"] != "status" || message["status"] != want {
						t.Fatalf("message=%+v want=%s", message, want)
					}
					if message["jwt"] != nil || message["bindToken"] != nil {
						t.Fatal("status transport must not issue authentication credentials")
					}
				}
			})
		}
	}
}
