package controller

import (
	"bytes"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/util"
	"gorm.io/gorm"
)

func TestUpdateCurrentUserPhoneRateLimitsFailedAttempts(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newUserControllerTestDB(t)
	if err := db.AutoMigrate(&entity.LoginAttempt{}); err != nil {
		t.Fatal(err)
	}
	originalUpdate := updateUserPhoneWithVerificationWithDB
	originalAdminDB := adminLoginDBOverride
	adminLoginDBOverride = db
	defaultPhoneChangeRateLimiter.reset()
	t.Cleanup(func() {
		updateUserPhoneWithVerificationWithDB = originalUpdate
		adminLoginDBOverride = originalAdminDB
		defaultPhoneChangeRateLimiter.reset()
	})
	updateUserPhoneWithVerificationWithDB = func(int32, string, string) (entity.User, error) {
		return entity.User{}, errors.New("验证码错误或已过期")
	}

	user := &entity.User{ID: 777, Username: "rate-phone", Status: "enabled"}
	for i := 0; i < 5; i++ {
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ctx.Set("user", user)
		ctx.Request = httptest.NewRequest(http.MethodPut, "/api/user/phone", strings.NewReader(`{"phone":"13900001234","smsCode":"000000"}`))
		ctx.Request.Header.Set("Content-Type", "application/json")
		UpdateCurrentUserPhone(ctx)
		if i < 4 && rec.Code != http.StatusBadRequest {
			t.Fatalf("attempt %d status=%d want 400 body=%s", i, rec.Code, rec.Body.String())
		}
		if i == 4 && rec.Code != http.StatusTooManyRequests {
			t.Fatalf("attempt 5 should trigger 429 lockout, got %d body=%s", rec.Code, rec.Body.String())
		}
	}

	// Subsequent attempt while locked must return 429 before invoking service.
	calls := 0
	updateUserPhoneWithVerificationWithDB = func(int32, string, string) (entity.User, error) {
		calls++
		return entity.User{ID: user.ID}, nil
	}
	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	ctx.Set("user", user)
	ctx.Request = httptest.NewRequest(http.MethodPut, "/api/user/phone", strings.NewReader(`{"phone":"13900001234","smsCode":"123456"}`))
	ctx.Request.Header.Set("Content-Type", "application/json")
	UpdateCurrentUserPhone(ctx)
	if rec.Code != http.StatusTooManyRequests || calls != 0 {
		t.Fatalf("expected locked 429 with 0 service calls, code=%d calls=%d body=%s", rec.Code, calls, rec.Body.String())
	}
}

func TestSMSSendEndpointsBlockBlacklistedPhoneBeforeCaptchaAndProvider(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newUserControllerTestDB(t)
	if err := db.AutoMigrate(&entity.BlacklistEntry{}, &entity.BlacklistHit{}); err != nil {
		t.Fatal(err)
	}
	if err := service.SetBlacklistEnabledWithDB(db, true); err != nil {
		t.Fatal(err)
	}
	if _, err := service.CreateBlacklistEntryWithDB(db, service.CreateBlacklistEntryInput{
		Kind: service.BlacklistKindPhone, Pattern: "13877776666", MatchType: service.BlacklistMatchExact,
		Reason: "恶意手机号", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := service.ReloadDefaultBlacklistCache(db); err != nil {
		t.Fatal(err)
	}
	prevRecorder := blacklistGateRecorder
	blacklistGateRecorder = func() *service.BlacklistHitRecorder { return service.NewBlacklistHitRecorder() }
	prevConsume := consumeCaptchaTokenWithDB
	prevPublicSend := sendPublicSMSCodeWithDB
	prevChangeSend := sendUserPhoneChangeSMSCodeWithDB
	t.Cleanup(func() {
		blacklistGateRecorder = prevRecorder
		consumeCaptchaTokenWithDB = prevConsume
		sendPublicSMSCodeWithDB = prevPublicSend
		sendUserPhoneChangeSMSCodeWithDB = prevChangeSend
		_ = service.SetBlacklistEnabledWithDB(db, false)
		_ = service.ReloadDefaultBlacklistCache(db)
	})

	sideEffects := 0
	consumeCaptchaTokenWithDB = func(string, string, string) error { sideEffects++; return nil }
	sendPublicSMSCodeWithDB = func(service.SendSMSCodeInput) error { sideEffects++; return nil }
	sendUserPhoneChangeSMSCodeWithDB = func(service.SendSMSCodeInput) error { sideEffects++; return nil }

	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/public/sms-code", strings.NewReader(`{"phone":"13877776666","scene":"register","captchaToken":"c1"}`))
	ctx.Request.Header.Set("Content-Type", "application/json")
	SendPublicSMSCode(ctx)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("SendPublicSMSCode blacklisted phone status=%d want 403 body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(rec)
	ctx.Set("user", &entity.User{ID: 88, Username: "changer", Status: "enabled"})
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/user/phone/sms-code", strings.NewReader(`{"phone":"13877776666","captchaToken":"c2"}`))
	ctx.Request.Header.Set("Content-Type", "application/json")
	SendUserPhoneChangeSMSCode(ctx)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("SendUserPhoneChangeSMSCode blacklisted phone status=%d want 403 body=%s", rec.Code, rec.Body.String())
	}
	if sideEffects != 0 {
		t.Fatalf("blacklisted phone must not consume captcha or send SMS, got %d side effects", sideEffects)
	}
}

func TestBannedUserLogoutRevokesServerSideSession(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newUserControllerTestDB(t)
	if err := db.AutoMigrate(&entity.UserBan{}); err != nil {
		t.Fatal(err)
	}
	user := entity.User{Username: "banned-logout", Password: "hashed-password", Status: "banned", LoginSessionID: "sid-active-1"}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&entity.UserBan{UserID: user.ID, Reason: "封禁测试", BannedAt: time.Now()}).Error; err != nil {
		t.Fatal(err)
	}
	token := util.GenerateJwtForUserSession(user.ID, user.Password, user.LoginSessionID)

	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/user/logout", nil)
	ctx.Request.Header.Set("Authorization", "Bearer "+token)
	UserLogout(ctx)
	if rec.Code != http.StatusOK {
		t.Fatalf("banned logout status=%d body=%s", rec.Code, rec.Body.String())
	}
	var stored entity.User
	if err := db.First(&stored, user.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.LoginSessionID == "sid-active-1" {
		t.Fatal("banned user logout must rotate/revoke login_session_id server-side")
	}
	var auditCount int64
	if err := db.Model(&entity.Log{}).Where("module = ? AND action = ? AND user_id = ?", "auth", 13, user.ID).Count(&auditCount).Error; err != nil || auditCount != 1 {
		t.Fatalf("expected 1 logout audit log for banned user, got %d err=%v", auditCount, err)
	}
}

func TestResetUserPasswordUpdatesOnlyPasswordColumn(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newUserControllerTestDB(t)
	admin := entity.User{ID: 1, Username: "admin-reset", Role: "admin", Status: "enabled"}
	target := entity.User{ID: 2, Username: "target-reset", Role: "user", Status: "enabled", Balance: 10.0, GiftBalance: 2.0, Password: "old"}
	if err := db.Create([]entity.User{admin, target}).Error; err != nil {
		t.Fatal(err)
	}

	// Simulate a concurrent balance & status mutation right after ResetUserPassword reads target.
	mutated := false
	if err := db.Callback().Query().After("gorm:after_query").Register("simulate_concurrent_balance_change_on_reset", func(tx *gorm.DB) {
		if !mutated && tx.Statement != nil && tx.Statement.Table == entity.TableNameUser {
			mutated = true
			_ = db.Exec("UPDATE users SET balance = 99.5, gift_balance = 8.25, status = 'disabled' WHERE id = ?", target.ID).Error
		}
	}); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	ctx.Set("user", &admin)
	ctx.Params = gin.Params{{Key: "id", Value: "2"}}
	ctx.Request = httptest.NewRequest(http.MethodPut, "/api/user/2/reset-password", strings.NewReader(`{"password":"NewPassword123!"}`))
	ctx.Request.Header.Set("Content-Type", "application/json")
	ResetUserPassword(ctx)
	if rec.Code != http.StatusOK {
		t.Fatalf("reset password status=%d body=%s", rec.Code, rec.Body.String())
	}
	var stored entity.User
	if err := db.First(&stored, target.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.Balance != 99.5 || stored.GiftBalance != 8.25 || stored.Status != "disabled" {
		t.Fatalf("ResetUserPassword clobbered concurrent columns: balance=%v gift=%v status=%q", stored.Balance, stored.GiftBalance, stored.Status)
	}
	if ok, _ := util.VerifyPassword(stored.Password, "NewPassword123!"); !ok {
		t.Fatal("password was not updated to the new hash")
	}
}

func TestUpdateUserChecksAdminBeforeQueryingTarget(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newUserControllerTestDB(t)
	member := entity.User{ID: 10, Username: "member", Role: "user", Status: "enabled"}
	if err := db.Create(&member).Error; err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{"10", "999999"} {
		rec := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(rec)
		ctx.Set("user", &member)
		ctx.Params = gin.Params{{Key: "id", Value: id}}
		ctx.Request = httptest.NewRequest(http.MethodPut, "/api/user/"+id, strings.NewReader(`{"nickname":"x"}`))
		ctx.Request.Header.Set("Content-Type", "application/json")
		UpdateUser(ctx)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("id=%s expected 403 for non-admin without leaking user existence, got %d body=%s", id, rec.Code, rec.Body.String())
		}
	}
}

func TestTikuHandlersGuardNullJSONAndMissingRecord(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newTikuControllerTestDB(t)
	ensureTikuControllerSourceColumn(t, db)
	admin := seedTikuControllerUser(t, db, 1, "tiku-admin")

	// UpdateQuestions with JSON null body -> 400 without panic.
	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	ctx.Set("user", &admin)
	ctx.Params = gin.Params{{Key: "id", Value: "1"}}
	ctx.Request = httptest.NewRequest(http.MethodPut, "/api/questions/1", strings.NewReader(`null`))
	ctx.Request.Header.Set("Content-Type", "application/json")
	UpdateQuestions(ctx)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("UpdateQuestions(null) status=%d want 400 body=%s", rec.Code, rec.Body.String())
	}

	// UpdateQuestions with non-existent ID -> 404 without panic.
	rec = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(rec)
	ctx.Set("user", &admin)
	ctx.Params = gin.Params{{Key: "id", Value: "99999"}}
	ctx.Request = httptest.NewRequest(http.MethodPut, "/api/questions/99999", strings.NewReader(`{"question":"q","answer":"[]"}`))
	ctx.Request.Header.Set("Content-Type", "application/json")
	UpdateQuestions(ctx)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("UpdateQuestions(missing) status=%d want 404 body=%s", rec.Code, rec.Body.String())
	}

	// CreateQuestion with [null, valid] skips null without panic.
	rec = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(rec)
	ctx.Set("user", &admin)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/questions", strings.NewReader(`[null,{"question":"有效题目","type":0,"options":"[]","answer":"[\"A\"]"}]`))
	ctx.Request.Header.Set("Content-Type", "application/json")
	CreateQuestion(ctx)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "成功创建1条数据") {
		t.Fatalf("CreateQuestion([null, valid]) status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestUploadFileHandlesNilManagerWithoutPanic(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "sample.png")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write([]byte("fake-png-content"))
	_ = writer.Close()

	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	ctx.Set("user", &entity.User{ID: 1, Role: "admin", Status: "enabled"})
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/upload", &body)
	ctx.Request.Header.Set("Content-Type", writer.FormDataContentType())
	// Note: part default Content-Type is application/octet-stream unless explicitly set; test explicit image/png too.
	body.Reset()
	writer = multipart.NewWriter(&body)
	header := make(map[string][]string)
	header["Content-Disposition"] = []string{`form-data; name="file"; filename="sample.png"`}
	header["Content-Type"] = []string{"image/png"}
	p2, err := writer.CreatePart(header)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = p2.Write([]byte("\x89PNG\r\n\x1a\n"))
	_ = writer.Close()

	rec = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(rec)
	ctx.Set("user", &entity.User{ID: 1, Role: "admin", Status: "enabled"})
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/upload", &body)
	ctx.Request.Header.Set("Content-Type", writer.FormDataContentType())
	UploadFile(ctx)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when manager/bucket is nil, got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestClosureRequestRejectsConcurrentDisabledOrBannedStatus(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newArchiveClosureTestDB(t)
	user := seedClosureUser(t, db, 890, "closure-race-user", phonePtr("13900000890"), 0, 0)
	// Simulate admin disabling account concurrently before ClosureRequest commits its status transition.
	if err := db.Model(&entity.User{}).Where("id = ?", user.ID).Update("status", "disabled").Error; err != nil {
		t.Fatal(err)
	}
	// Context still holds stale user.Status == "enabled" from before admin action.
	rec := doArchiveRequest(t, ClosureRequest, http.MethodPost, "/api/user/closure-request",
		[]byte(`{"password":"synthetic-closure-pw","acknowledge":true}`), user, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when account was disabled concurrently, got %d body=%s", rec.Code, rec.Body.String())
	}
	if status := closureUserStatus(t, db, user.ID); status != "disabled" {
		t.Fatalf("concurrent disabled status must not be overwritten, got %q", status)
	}
}

func TestAdminLoginRefreshesSessionBanBeforeStatusCheck(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newUserControllerTestDB(t)
	if err := db.AutoMigrate(&entity.UserBan{}, &entity.LoginAttempt{}, &entity.LoginFailureEvent{}); err != nil {
		t.Fatal(err)
	}
	originalConsume := consumeCaptchaTokenWithDB
	originalAdminDB := adminLoginDBOverride
	adminLoginDBOverride = db
	t.Cleanup(func() {
		consumeCaptchaTokenWithDB = originalConsume
		adminLoginDBOverride = originalAdminDB
	})
	consumeCaptchaTokenWithDB = func(string, string, string) error { return nil }

	hash, err := util.HashPassword("AdminPass123!")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Admin with expired temp ban (status still "banned") must be allowed to log in after refreshSessionBan.
	expiredAdmin := entity.User{ID: 601, Username: "admin-temp-expired", Password: hash, Role: "admin", Status: "banned"}
	if err := db.Create(&expiredAdmin).Error; err != nil {
		t.Fatal(err)
	}
	past := time.Now().UTC().Add(-time.Hour)
	if err := db.Create(&entity.UserBan{UserID: expiredAdmin.ID, Reason: "expired", BannedAt: past.Add(-time.Hour), ExpiresAt: &past}).Error; err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/admin-login", strings.NewReader(`{"username":"admin-temp-expired","password":"AdminPass123!","captchaToken":"ok"}`))
	ctx.Request.Header.Set("Content-Type", "application/json")
	ctx.Request.RemoteAddr = "198.51.100.51:1234"
	AdminLogin(ctx)
	if rec.Code != http.StatusOK {
		t.Fatalf("expired temp-banned admin should log in, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 2. Admin with active user_bans row (even though users.status == "enabled") must be rejected.
	activeBannedAdmin := entity.User{ID: 602, Username: "admin-active-ban", Password: hash, Role: "admin", Status: "enabled"}
	if err := db.Create(&activeBannedAdmin).Error; err != nil {
		t.Fatal(err)
	}
	future := time.Now().UTC().Add(time.Hour)
	if err := db.Create(&entity.UserBan{UserID: activeBannedAdmin.ID, Reason: "active", BannedAt: time.Now().UTC(), ExpiresAt: &future}).Error; err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(rec)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/admin-login", strings.NewReader(`{"username":"admin-active-ban","password":"AdminPass123!","captchaToken":"ok"}`))
	ctx.Request.Header.Set("Content-Type", "application/json")
	ctx.Request.RemoteAddr = "198.51.100.52:1234"
	AdminLogin(ctx)
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "已被禁用") {
		t.Fatalf("actively banned admin must be rejected, got %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestWriteTicketAttachmentErrorMapsQuotaTo413(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	writeTicketAttachmentError(ctx, fmt.Errorf("wrap: %w", service.ErrTicketAttachmentQuota))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for ErrTicketAttachmentQuota, got %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), service.ErrTicketAttachmentQuota.Error()) {
		t.Fatalf("expected quota error message in body, got %s", rec.Body.String())
	}
}
