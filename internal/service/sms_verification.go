package service

import (
	cryptorand "crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const SMSSceneRegister = "register"
const SMSSceneLogin = "login"
const SMSSceneChangePhone = "change_phone"
const SMSSceneRefund = "refund"
const SMSCodeStatusPending = "pending"
const SMSCodeStatusUsed = "used"
const SMSCodeStatusExpired = "expired"
const SMSCodeStatusCanceled = "canceled"

const smsCodeTTL = 5 * time.Minute
const smsSendCooldown = 60 * time.Second
const smsCodeMaxVerifyFailures = 5

var smsSender = newSMSProviderFromSettings
var smsCodeNow = time.Now
var generateSMSCode = func() string {
	n, err := cryptorand.Int(cryptorand.Reader, big.NewInt(1000000))
	if err != nil {
		panic("crypto/rand failed generating SMS code: " + err.Error())
	}
	return fmt.Sprintf("%06d", n.Int64())
}

type smsVerifyFailureKey struct {
	dbPtr     uintptr
	recordID  int32
	phone     string
	scene     string
	codeHash  string
	expiresAt int64
}

type smsVerifyFailureEntry struct {
	count     int
	expiresAt time.Time
}

type smsVerifyFailureTracker struct {
	mu      sync.Mutex
	entries map[smsVerifyFailureKey]smsVerifyFailureEntry
}

var defaultSMSVerifyFailureTracker = &smsVerifyFailureTracker{
	entries: map[smsVerifyFailureKey]smsVerifyFailureEntry{},
}

func makeSMSVerifyFailureKey(db *gorm.DB, record entity.SMSVerificationCode) smsVerifyFailureKey {
	var ptr uintptr
	if db != nil {
		if sqlDB, err := db.DB(); err == nil && sqlDB != nil {
			ptr = reflectSQLDBPtr(sqlDB)
		}
	}
	return smsVerifyFailureKey{
		dbPtr:     ptr,
		recordID:  record.ID,
		phone:     record.Phone,
		scene:     record.Scene,
		codeHash:  record.CodeHash,
		expiresAt: record.ExpiresAt.UnixNano(),
	}
}

func reflectSQLDBPtr(v any) uintptr {
	// fmt pointer string avoids unsafe while keeping a unique per-*sql.DB identity.
	var addr uintptr
	_, _ = fmt.Sscanf(fmt.Sprintf("%p", v), "0x%x", &addr)
	return addr
}

func (t *smsVerifyFailureTracker) evictLocked(now time.Time) {
	for k, entry := range t.entries {
		if now.After(entry.expiresAt) {
			delete(t.entries, k)
		}
	}
}

func (t *smsVerifyFailureTracker) count(key smsVerifyFailureKey, now time.Time) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.evictLocked(now)
	return t.entries[key].count
}

func (t *smsVerifyFailureTracker) set(key smsVerifyFailureKey, count int, expiresAt time.Time, now time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.evictLocked(now)
	t.entries[key] = smsVerifyFailureEntry{count: count, expiresAt: expiresAt}
}

func (t *smsVerifyFailureTracker) clear(key smsVerifyFailureKey) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.entries, key)
}

type SendSMSCodeInput struct {
	Phone                string `json:"phone"`
	Scene                string `json:"scene"`
	RequestIP            string `json:"requestIp"`
	TargetUserID         int32  `json:"targetUserId"`
	CaptchaCorrelationID string `json:"-"`
}

type SMSVerificationEvidence struct {
	SMSRecordID          int32
	CaptchaCorrelationID string
}

func hashSMSCode(code string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(code)))
	return hex.EncodeToString(sum[:])
}

func buildSMSCodeContent(settings SystemSettingDetail, code string) string {
	template := strings.TrimSpace(settings.SMSCodeTemplate)
	if template == "" {
		template = DefaultSMSCodeTemplate
	}
	content := strings.ReplaceAll(template, "{sign}", strings.TrimSpace(settings.SMSCodeSignName))
	content = strings.ReplaceAll(content, "{code}", code)
	return content
}

func smsVerificationDB(db *gorm.DB) *gorm.DB {
	if db == nil {
		return nil
	}
	return db.Session(&gorm.Session{NewDB: true}).Model(&entity.SMSVerificationCode{})
}

func SendSMSCodeWithDB(db *gorm.DB, input SendSMSCodeInput) error {
	_, err := SendSMSCodeDetailedWithDB(db, input)
	return err
}

func SendSMSCodeDetailedWithDB(db *gorm.DB, input SendSMSCodeInput) (SMSVerificationEvidence, error) {
	input.Scene = strings.TrimSpace(input.Scene)
	phone, _, err := NormalizePhone(input.Phone)
	if err != nil {
		return SMSVerificationEvidence{}, err
	}
	if match, hit := BlacklistPhoneGate(db, phone, BlacklistGateMeta{
		ClientIP: strings.TrimSpace(input.RequestIP),
		Path:     smsBlacklistGatePath(input.Scene),
	}); hit {
		return SMSVerificationEvidence{}, NewBlacklistBlockedError(match)
	}
	settings, err := GetSystemSettingDetailWithDB(db)
	if err != nil {
		return SMSVerificationEvidence{}, err
	}
	if strings.TrimSpace(settings.SMSBaoUsername) == "" || strings.TrimSpace(settings.SMSBaoSecret) == "" {
		return SMSVerificationEvidence{}, fmt.Errorf("短信配置未完成")
	}
	if strings.TrimSpace(input.Scene) == SMSSceneLogin && !settings.SMSLoginEnabled {
		return SMSVerificationEvidence{}, fmt.Errorf("短信验证码登录未开启")
	}
	if strings.TrimSpace(input.Scene) == SMSSceneChangePhone && !settings.SMSLoginEnabled {
		return SMSVerificationEvidence{}, fmt.Errorf("手机号功能未启用")
	}
	if strings.TrimSpace(input.Scene) == SMSSceneRegister && !settings.RegisterEnabled {
		return SMSVerificationEvidence{}, fmt.Errorf("未开放注册")
	}

	if err := ensureSMSSceneAllowed(db, phone, input.Scene, input.TargetUserID); err != nil {
		return SMSVerificationEvidence{}, err
	}
	if err := ensureSMSCooldown(db, phone, input.Scene); err != nil {
		return SMSVerificationEvidence{}, err
	}

	code := generateSMSCode()
	provider := smsSender(settings)
	startedAt := smsCodeNow()
	if err := provider.SendSMS(phone, buildSMSCodeContent(settings, code)); err != nil {
		status, message := smsSendAuditFailure(err)
		writeSMSSendAudit(db, input, phone, settings.SMSProvider, SMSVerificationEvidence{}, status, message, smsCodeNow().Sub(startedAt))
		return SMSVerificationEvidence{}, fmt.Errorf("%s", message)
	}

	now := smsCodeNow()
	record := entity.SMSVerificationCode{
		Phone: phone, Scene: input.Scene, CodeHash: hashSMSCode(code),
		Status: SMSCodeStatusPending, ExpiresAt: now.Add(smsCodeTTL),
		RequestIP: strings.TrimSpace(input.RequestIP), CaptchaChallengeID: strings.TrimSpace(input.CaptchaCorrelationID),
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := smsVerificationDB(tx).Where("phone IN ? AND scene = ? AND status = ?", PhoneLookupCandidates(phone), input.Scene, SMSCodeStatusPending).Update("status", SMSCodeStatusCanceled).Error; err != nil {
			return err
		}
		return smsVerificationDB(tx).Create(&record).Error
	}); err != nil {
		writeSMSSendAudit(db, input, phone, settings.SMSProvider, SMSVerificationEvidence{}, "pending", "短信已发送，但验证码记录保存失败", smsCodeNow().Sub(startedAt))
		return SMSVerificationEvidence{}, err
	}
	evidence := SMSVerificationEvidence{SMSRecordID: record.ID, CaptchaCorrelationID: record.CaptchaChallengeID}
	writeSMSSendAudit(db, input, phone, settings.SMSProvider, evidence, "success", "短信发送成功", smsCodeNow().Sub(startedAt))
	return evidence, nil
}

func smsSendAuditFailure(err error) (string, string) {
	// Unknown transport results must not claim that the provider rejected a send.
	switch err.Error() {
	case "短信宝鉴权失败", "短信宝账号不存在", "短信宝余额不足", "短信宝 IP 受限", "短信内容含敏感词", "手机号格式错误", "当前短信配置仅允许发送国内手机号":
		return "failed", err.Error()
	default:
		return "pending", "短信发送结果待确认，请勿重复发送"
	}
}

func writeSMSSendAudit(db *gorm.DB, input SendSMSCodeInput, phone string, provider string, evidence SMSVerificationEvidence, status string, message string, duration time.Duration) {
	correlationID, username := "", ""
	if evidence.SMSRecordID > 0 {
		correlationID = fmt.Sprintf("sms:%d", evidence.SMSRecordID)
	}
	if input.TargetUserID > 0 {
		var user entity.User
		if err := db.Session(&gorm.Session{NewDB: true}).Select("username").First(&user, input.TargetUserID).Error; err == nil {
			username = user.Username
		}
	}
	_ = WriteAccountAuditWithDB(db, AccountAuditEvent{
		UserID: input.TargetUserID, Username: username, Module: "sms", Action: 30,
		Description: message, ClientIP: strings.TrimSpace(input.RequestIP), CorrelationID: correlationID,
		Request: map[string]any{"scene": input.Scene, "phone": MaskAuditPhone(phone), "provider": provider},
		Result:  map[string]any{"status": status, "message": message, "durationMs": duration.Milliseconds(), "smsRecordId": evidence.SMSRecordID},
	})
}

func VerifySMSCodeWithDB(db *gorm.DB, rawPhone string, scene string, smsCode string) error {
	_, err := VerifySMSCodeDetailedWithDB(db, rawPhone, scene, smsCode)
	return err
}

func VerifySMSCodeInTx(db *gorm.DB, rawPhone string, scene string, smsCode string) error {
	_, err := VerifySMSCodeDetailedInTx(db, rawPhone, scene, smsCode)
	return err
}

func VerifySMSCodeDetailedWithDB(db *gorm.DB, rawPhone string, scene string, smsCode string) (SMSVerificationEvidence, error) {
	var evidence SMSVerificationEvidence
	var verifyErr error
	txErr := db.Transaction(func(tx *gorm.DB) error {
		var dbErr error
		var commitFailure bool
		evidence, verifyErr, dbErr, commitFailure = verifySMSCodeDetailedCore(tx, rawPhone, scene, smsCode)
		if dbErr != nil {
			return dbErr
		}
		if verifyErr != nil && !commitFailure {
			return verifyErr
		}
		return nil
	})
	if txErr != nil {
		return SMSVerificationEvidence{}, txErr
	}
	if verifyErr != nil {
		return SMSVerificationEvidence{}, verifyErr
	}
	return evidence, nil
}

// VerifySMSCodeDetailedInTx returns the exact consumed SMS row, so a later
// successful authentication never infers ownership from phone, IP or time.
func VerifySMSCodeDetailedInTx(db *gorm.DB, rawPhone string, scene string, smsCode string) (SMSVerificationEvidence, error) {
	evidence, verifyErr, dbErr, _ := verifySMSCodeDetailedCore(db, rawPhone, scene, smsCode)
	if dbErr != nil {
		return SMSVerificationEvidence{}, dbErr
	}
	if verifyErr != nil {
		return SMSVerificationEvidence{}, verifyErr
	}
	return evidence, nil
}

func verifySMSCodeDetailedCore(db *gorm.DB, rawPhone string, scene string, smsCode string) (evidence SMSVerificationEvidence, verifyErr error, dbErr error, commitFailure bool) {
	phone, _, err := NormalizePhone(rawPhone)
	if err != nil {
		return SMSVerificationEvidence{}, err, nil, false
	}
	verificationDB := smsVerificationDB(db)
	var record entity.SMSVerificationCode
	if err := verificationDB.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("phone IN ? AND scene = ? AND status = ?", PhoneLookupCandidates(phone), scene, SMSCodeStatusPending).
		Order("id desc").
		First(&record).Error; err != nil {
		return SMSVerificationEvidence{}, fmt.Errorf("验证码错误或已过期"), nil, false
	}
	now := smsCodeNow()
	failureKey := makeSMSVerifyFailureKey(db, record)
	if now.After(record.ExpiresAt) {
		_ = smsVerificationDB(db).Where("id = ? AND status = ?", record.ID, SMSCodeStatusPending).
			Update("status", SMSCodeStatusExpired).Error
		defaultSMSVerifyFailureTracker.clear(failureKey)
		return SMSVerificationEvidence{}, fmt.Errorf("验证码错误或已过期"), nil, true
	}
	effectiveFailCount := record.FailCount
	if tracked := defaultSMSVerifyFailureTracker.count(failureKey, now); tracked > effectiveFailCount {
		effectiveFailCount = tracked
	}
	if effectiveFailCount >= smsCodeMaxVerifyFailures {
		_ = smsVerificationDB(db).Where("id = ? AND status = ?", record.ID, SMSCodeStatusPending).
			Updates(map[string]any{
				"fail_count": effectiveFailCount,
				"status":     SMSCodeStatusCanceled,
			}).Error
		return SMSVerificationEvidence{}, fmt.Errorf("验证码错误次数过多，请重新获取"), nil, true
	}
	if record.CodeHash != hashSMSCode(smsCode) {
		nextFailCount := effectiveFailCount + 1
		updates := map[string]any{
			"fail_count": nextFailCount,
		}
		if nextFailCount >= smsCodeMaxVerifyFailures {
			updates["status"] = SMSCodeStatusCanceled
		}
		if err := smsVerificationDB(db).Where("id = ? AND status = ?", record.ID, SMSCodeStatusPending).
			Updates(updates).Error; err != nil {
			return SMSVerificationEvidence{}, nil, err, false
		}
		defaultSMSVerifyFailureTracker.set(failureKey, nextFailCount, record.ExpiresAt, now)
		if nextFailCount >= smsCodeMaxVerifyFailures {
			return SMSVerificationEvidence{}, fmt.Errorf("验证码错误次数过多，请重新获取"), nil, true
		}
		return SMSVerificationEvidence{}, fmt.Errorf("验证码错误或已过期"), nil, true
	}
	update := smsVerificationDB(db).Where("id = ? AND status = ?", record.ID, SMSCodeStatusPending).Updates(map[string]any{
		"status":      SMSCodeStatusUsed,
		"consumed_at": &now,
	})
	if update.Error != nil {
		return SMSVerificationEvidence{}, nil, update.Error, false
	}
	if update.RowsAffected != 1 {
		return SMSVerificationEvidence{}, fmt.Errorf("验证码错误或已过期"), nil, false
	}
	defaultSMSVerifyFailureTracker.clear(failureKey)
	return SMSVerificationEvidence{SMSRecordID: record.ID, CaptchaCorrelationID: strings.TrimSpace(record.CaptchaChallengeID)}, nil, nil, false
}

// SyncSMSVerificationFailureWithDB persists any tracked failed OTP attempt
// counts that were rolled back when an outer caller transaction failed.
func SyncSMSVerificationFailureWithDB(db *gorm.DB, rawPhone string, scene string) {
	if db == nil {
		return
	}
	phone, _, err := NormalizePhone(rawPhone)
	if err != nil {
		return
	}
	var record entity.SMSVerificationCode
	if err := smsVerificationDB(db).
		Where("phone IN ? AND scene = ? AND status = ?", PhoneLookupCandidates(phone), scene, SMSCodeStatusPending).
		Order("id desc").
		First(&record).Error; err != nil {
		return
	}
	now := smsCodeNow()
	tracked := defaultSMSVerifyFailureTracker.count(makeSMSVerifyFailureKey(db, record), now)
	if tracked <= record.FailCount {
		return
	}
	updates := map[string]any{"fail_count": tracked}
	if tracked >= smsCodeMaxVerifyFailures {
		updates["status"] = SMSCodeStatusCanceled
	}
	_ = smsVerificationDB(db).Where("id = ? AND status = ?", record.ID, SMSCodeStatusPending).Updates(updates).Error
}

func smsBlacklistGatePath(scene string) string {
	switch strings.TrimSpace(scene) {
	case SMSSceneChangePhone:
		return "/api/user/phone/sms-code"
	default:
		return "/api/public/sms-code"
	}
}

func refreshSMSLoginUserBanStatus(db *gorm.DB, user *entity.User) error {
	if user == nil {
		return nil
	}
	status := strings.ToLower(strings.TrimSpace(user.Status))
	if status != "" && status != "enabled" && status != UserBanStatusBanned {
		return nil
	}
	banned, err := IsBanned(db, user.ID)
	if err != nil {
		return err
	}
	if banned {
		user.Status = UserBanStatusBanned
	} else if status == UserBanStatusBanned {
		user.Status = "enabled"
	}
	return nil
}

func isSMSLoginUserAllowed(user *entity.User) bool {
	if user == nil {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(user.Status)) {
	case "", "enabled", "closure_pending", UserBanStatusBanned:
		return true
	default:
		return false
	}
}

func ensureSMSSceneAllowed(db *gorm.DB, phone string, scene string, targetUserID int32) error {
	users, err := FindUsersByPhoneAliases(db, phone)
	if err != nil {
		return err
	}
	if len(users) > 1 {
		return ErrPhoneBindingConflict
	}
	switch strings.TrimSpace(scene) {
	case SMSSceneRefund:
		if targetUserID <= 0 || len(users) != 1 || users[0].ID != targetUserID || users[0].Status != "enabled" {
			return fmt.Errorf("退款手机号必须为当前账户绑定的手机号")
		}
		return nil
	case SMSSceneRegister:
		if len(users) > 0 {
			return ErrPhoneAlreadyBound
		}
		return nil
	case SMSSceneLogin:
		if len(users) == 0 {
			return fmt.Errorf("该手机号未绑定账号，请先注册")
		}
		user := users[0]
		if err := refreshSMSLoginUserBanStatus(db, &user); err != nil {
			return fmt.Errorf("账号状态暂时无法确认，请稍后重试")
		}
		if !isSMSLoginUserAllowed(&user) {
			return fmt.Errorf("用户已被禁用")
		}
		return nil
	case SMSSceneChangePhone:
		if targetUserID <= 0 {
			return fmt.Errorf("换绑手机号用户无效")
		}
		for _, user := range users {
			if user.ID != targetUserID {
				return ErrPhoneAlreadyBound
			}
		}
		return nil
	default:
		return fmt.Errorf("短信场景不正确")
	}
}

func ensureSMSCooldown(db *gorm.DB, phone string, scene string) error {
	verificationDB := smsVerificationDB(db)
	var latest entity.SMSVerificationCode
	err := verificationDB.Where("phone IN ? AND scene = ?", PhoneLookupCandidates(phone), scene).Order("id desc").First(&latest).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil
		}
		return err
	}
	if smsCodeNow().Sub(latest.CreatedAt) < smsSendCooldown {
		return fmt.Errorf("发送过于频繁，请稍后再试")
	}
	return nil
}
