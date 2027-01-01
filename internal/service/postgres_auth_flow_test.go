package service_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/api"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/util"
	"gorm.io/gorm"
)

// Exercise the same API routes as the login page. Only the two external
// delivery services are local stand-ins.
func TestPostgresHTTPAuthFlow(t *testing.T) {
	runIsolatedPostgresTest(t, runPostgresHTTPAuthFlow)
}

func runPostgresHTTPAuthFlow(t *testing.T, db *gorm.DB) {
	t.Setenv("TIKU_ALLOW_PRIVATE_OUTBOUND", "true")
	captcha := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/check2" || r.URL.Query().Get("id") == "" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("true"))
	}))
	defer captcha.Close()
	for key, value := range map[string]string{
		service.CaptchaProviderSettingKey:   service.CaptchaProviderRemote,
		service.CaptchaAPIBaseURLSettingKey: captcha.URL,
		service.SMSLoginEnabledSettingKey:   "true",
		service.SMSBaoUsernameSettingKey:    "fixture",
		service.SMSBaoSecretSettingKey:      "fixture",
		service.SMSCodeTemplateSettingKey:   "{code}",
	} {
		if err := db.Where(map[string]any{"key": key}).Assign(entity.SystemSetting{Value: value}).FirstOrCreate(&entity.SystemSetting{Key: key}).Error; err != nil {
			t.Fatal(err)
		}
	}
	if cfg, err := service.GetSystemSettingDetailWithDB(db); err != nil || cfg.CaptchaAPIBaseURL != captcha.URL {
		t.Fatal("expected local CAPTCHA provider")
	}
	phone := "13800000000"
	const password = "PGFixtureOnly-08"
	hash, err := util.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	user := entity.User{Username: "pg-login", Password: hash, Phone: &phone, Status: "enabled", Role: "user"}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	var smsCode string
	sends := 0
	service.UseTestSMSDelivery(t, func(to, content string) error {
		if to != phone || len(content) != 6 {
			t.Fatal("invalid SMS recipient or code")
		}
		sends++
		smsCode = content
		return nil
	})

	gin.SetMode(gin.TestMode)
	router := gin.New()
	api.SetAPIRouter(router)
	post := func(path string, payload gin.H, want int) *httptest.ResponseRecorder {
		t.Helper()
		data, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(data))
		req.Header.Set("Content-Type", "application/json")
		if path == "/api/public/sms-code" {
			req.Header.Set("Idempotency-Key", "pg-test-sms")
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("POST %s returned HTTP %d, want %d", path, w.Code, want)
		}
		return w
	}
	issue := func(scene string) string {
		t.Helper()
		w := post("/api/public/captcha/remote-token", gin.H{"scene": scene, "captchaId": scene}, http.StatusOK)
		var result service.CaptchaTokenResult
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Token == "" || result.Scene != scene {
			t.Fatalf("missing CAPTCHA token for %s", scene)
		}
		return result.Token
	}
	login := func(path string, payload gin.H) {
		t.Helper()
		w := post(path, payload, http.StatusOK)
		req := httptest.NewRequest(http.MethodGet, "/api/user/session", nil)
		for _, cookie := range w.Result().Cookies() {
			req.AddCookie(cookie)
		}
		check := httptest.NewRecorder()
		router.ServeHTTP(check, req)
		if check.Code != http.StatusOK {
			t.Fatalf("session after %s returned HTTP %d", path, check.Code)
		}
	}
	login("/api/user/login", gin.H{
		"username": user.Username, "password": password, "captchaToken": issue(service.CaptchaSceneLoginPassword),
	})
	const smsPath = "/api/public/sms-code"
	sms := gin.H{"phone": phone, "scene": service.SMSSceneLogin}
	post(smsPath, sms, http.StatusBadRequest)
	if sends != 0 {
		t.Fatal("SMS sent before CAPTCHA verification")
	}
	sms["captchaToken"] = issue(service.CaptchaSceneSMSSendLogin)
	post(smsPath, sms, http.StatusOK)
	post(smsPath, sms, http.StatusOK) // An idempotent retry must not send twice.
	if sends != 1 {
		t.Fatalf("expected one SMS delivery, got %d", sends)
	}
	login("/api/user/login/sms", gin.H{
		"phone": phone, "smsCode": smsCode, "captchaToken": issue(service.CaptchaSceneLoginSMS),
	})
	var consumed int64
	if err := db.Model(&entity.CaptchaToken{}).Where("status = ? AND consumed_at IS NOT NULL", service.CaptchaTokenStatusConsumed).Count(&consumed).Error; err != nil || consumed != 3 {
		t.Fatalf("consumed CAPTCHA tokens = %d, want 3, err = %v", consumed, err)
	}
	var code entity.SMSVerificationCode
	if err := db.Where("phone = ?", phone).Take(&code).Error; err != nil || code.Status != service.SMSCodeStatusUsed || code.ConsumedAt == nil || code.CaptchaChallengeID == "" {
		t.Fatalf("expected a consumed SMS linked to its CAPTCHA, err = %v", err)
	}
}
