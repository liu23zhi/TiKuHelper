package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestCaptchaLocalChallengeCapsFailedAttempts(t *testing.T) {
	db := newCaptchaTestDB(t)
	prevGen := captchaCodeGenerator
	captchaCodeGenerator = func() string { return "AB12CD" }
	t.Cleanup(func() { captchaCodeGenerator = prevGen })

	challenge, err := CreateCaptchaChallengeWithDB(db, CaptchaSceneLoginPassword, "10.0.0.1")
	if err != nil {
		t.Fatalf("create challenge: %v", err)
	}
	for i := 0; i < captchaMaxVerifyFailures; i++ {
		if _, err := VerifyCaptchaChallengeWithDB(db, challenge.ChallengeID, CaptchaSceneLoginPassword, "WRONG1", "10.0.0.1"); err == nil {
			t.Fatalf("attempt %d should fail", i+1)
		}
	}
	// Even the right answer must now be rejected because the challenge expired after max failures.
	if _, err := VerifyCaptchaChallengeWithDB(db, challenge.ChallengeID, CaptchaSceneLoginPassword, "AB12CD", "10.0.0.1"); err == nil {
		t.Fatal("expected exhausted challenge to reject correct code")
	}
	var stored entity.CaptchaChallenge
	if err := db.Where("challenge_id = ?", challenge.ChallengeID).First(&stored).Error; err != nil {
		t.Fatal(err)
	}
	if stored.Status != CaptchaChallengeStatusExpired || stored.FailCount != captchaMaxVerifyFailures {
		t.Fatalf("expected expired challenge with fail_count=%d, got status=%q fail_count=%d", captchaMaxVerifyFailures, stored.Status, stored.FailCount)
	}
}

func TestCaptchaRemoteDeduplicatesReplayAndChecksProviderAndIP(t *testing.T) {
	db := newCaptchaTestDB(t)
	if err := db.AutoMigrate(&entity.SystemSetting{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&entity.SystemSetting{Key: CaptchaProviderSettingKey, Value: CaptchaProviderRemote}).Error; err != nil {
		t.Fatal(err)
	}

	// Under explicit remote provider, local challenge creation must be rejected.
	if _, err := CreateCaptchaChallengeWithDB(db, CaptchaSceneLoginPassword, "203.0.113.10"); err == nil {
		t.Fatal("expected local captcha challenge creation to fail when provider=remote")
	}

	upstreamCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls++
		_, _ = w.Write([]byte(`{"code":200,"success":true}`))
	}))
	defer server.Close()

	token, err := VerifyRemoteCaptchaWithDB(db, RemoteCaptchaVerifyInput{
		Scene:      CaptchaSceneLoginPassword,
		CaptchaID:  "remote-once-id",
		RequestIP:  "203.0.113.10",
		APIBaseURL: server.URL,
		Client:     server.Client(),
	})
	if err != nil {
		t.Fatalf("first remote verify failed: %v", err)
	}
	// Replay of the same remote captchaId must fail without calling upstream again.
	if _, err := VerifyRemoteCaptchaWithDB(db, RemoteCaptchaVerifyInput{
		Scene:      CaptchaSceneLoginPassword,
		CaptchaID:  "remote-once-id",
		RequestIP:  "203.0.113.10",
		APIBaseURL: server.URL,
		Client:     server.Client(),
	}); err == nil {
		t.Fatal("expected duplicate remote captchaId replay to fail")
	}
	if upstreamCalls != 1 {
		t.Fatalf("expected upstream called once, got %d", upstreamCalls)
	}

	// Consuming from a different IP must be rejected and leave the token active.
	if err := ConsumeCaptchaTokenWithDB(db, token.Token, CaptchaSceneLoginPassword, "203.0.113.99"); err == nil {
		t.Fatal("expected mismatched IP to be rejected")
	}
	// Switching provider to local must reject the remote token.
	if err := db.Model(&entity.SystemSetting{}).Where("`key` = ?", CaptchaProviderSettingKey).Update("value", CaptchaProviderLocal).Error; err != nil {
		t.Fatal(err)
	}
	if err := ConsumeCaptchaTokenWithDB(db, token.Token, CaptchaSceneLoginPassword, "203.0.113.10"); err == nil {
		t.Fatal("expected remote token to be rejected after switching provider to local")
	}
	// Switch back to remote: normalized IPv4-mapped IPv6 matching original IP succeeds.
	if err := db.Model(&entity.SystemSetting{}).Where("`key` = ?", CaptchaProviderSettingKey).Update("value", CaptchaProviderRemote).Error; err != nil {
		t.Fatal(err)
	}
	if err := ConsumeCaptchaTokenWithDB(db, token.Token, CaptchaSceneLoginPassword, "::ffff:203.0.113.10"); err != nil {
		t.Fatalf("expected matching IP consume to succeed, got %v", err)
	}
}

func TestSMSCodeGenerationAndFailureCapIncludingRolledBackTx(t *testing.T) {
	// Crypto/rand code format check.
	seen := map[string]struct{}{}
	for i := 0; i < 20; i++ {
		code := generateSMSCode()
		if len(code) != 6 {
			t.Fatalf("expected 6-digit code, got %q", code)
		}
		for _, ch := range code {
			if ch < '0' || ch > '9' {
				t.Fatalf("expected digits only, got %q", code)
			}
		}
		seen[code] = struct{}{}
	}
	if len(seen) < 2 {
		t.Fatalf("expected non-constant SMS codes, got %v", seen)
	}

	// VerifySMSCodeDetailedWithDB persists fail_count and cancels after 5 wrong guesses.
	db := newSMSVerificationTestDB(t)
	record := entity.SMSVerificationCode{
		Phone: "13800001111", Scene: SMSSceneLogin, CodeHash: hashSMSCode("654321"),
		Status: SMSCodeStatusPending, ExpiresAt: time.Now().Add(5 * time.Minute),
	}
	if err := db.Create(&record).Error; err != nil {
		t.Fatal(err)
	}
	for i := 0; i < smsCodeMaxVerifyFailures; i++ {
		if _, err := VerifySMSCodeDetailedWithDB(db, "13800001111", SMSSceneLogin, "000000"); err == nil {
			t.Fatalf("wrong attempt %d should fail", i+1)
		}
	}
	var stored entity.SMSVerificationCode
	if err := db.First(&stored, record.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stored.Status != SMSCodeStatusCanceled || stored.FailCount != smsCodeMaxVerifyFailures {
		t.Fatalf("expected canceled SMS record with fail_count=%d, got status=%q fail_count=%d", smsCodeMaxVerifyFailures, stored.Status, stored.FailCount)
	}
	if _, err := VerifySMSCodeDetailedWithDB(db, "13800001111", SMSSceneLogin, "654321"); err == nil {
		t.Fatal("canceled SMS record must reject correct code")
	}

	// VerifySMSCodeDetailedInTx called inside an outer tx that rolls back on error still enforces 5-failure cap.
	txRecord := entity.SMSVerificationCode{
		Phone: "13800002222", Scene: SMSSceneChangePhone, CodeHash: hashSMSCode("777777"),
		Status: SMSCodeStatusPending, ExpiresAt: time.Now().Add(5 * time.Minute),
	}
	if err := db.Create(&txRecord).Error; err != nil {
		t.Fatal(err)
	}
	for i := 0; i < smsCodeMaxVerifyFailures; i++ {
		err := db.Transaction(func(tx *gorm.DB) error {
			_, err := VerifySMSCodeDetailedInTx(tx, "13800002222", SMSSceneChangePhone, "111111")
			return err
		})
		if err == nil {
			t.Fatalf("tx attempt %d should fail", i+1)
		}
	}
	// Attempt 6 with the RIGHT code must still fail even though earlier txs rolled back!
	err := db.Transaction(func(tx *gorm.DB) error {
		_, err := VerifySMSCodeDetailedInTx(tx, "13800002222", SMSSceneChangePhone, "777777")
		return err
	})
	if err == nil {
		t.Fatal("expected SMS code to be blocked after 5 failed attempts across rolled-back transactions")
	}
	SyncSMSVerificationFailureWithDB(db, "13800002222", SMSSceneChangePhone)
	var synced entity.SMSVerificationCode
	if err := db.First(&synced, txRecord.ID).Error; err != nil {
		t.Fatal(err)
	}
	if synced.Status != SMSCodeStatusCanceled || synced.FailCount != smsCodeMaxVerifyFailures {
		t.Fatalf("expected synced SMS record canceled, got status=%q fail_count=%d", synced.Status, synced.FailCount)
	}
}

func TestSendSMSCodeBlocksBlacklistedPhoneAndAlignsLoginSceneStatuses(t *testing.T) {
	db := newSMSVerificationTestDB(t)
	if err := db.AutoMigrate(&entity.BlacklistEntry{}, &entity.BlacklistHit{}, &entity.UserBan{}); err != nil {
		t.Fatal(err)
	}
	seedSMSSettings(t, db)
	if err := SetBlacklistEnabledWithDB(db, true); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateBlacklistEntryWithDB(db, CreateBlacklistEntryInput{
		Kind: BlacklistKindPhone, Pattern: "13899990000", MatchType: BlacklistMatchExact,
		Reason: "黑名单手机号", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := ReloadDefaultBlacklistCache(db); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = SetBlacklistEnabledWithDB(db, false)
		_ = ReloadDefaultBlacklistCache(db)
	})

	calls := 0
	prevSender := smsSender
	smsSender = func(SystemSettingDetail) SMSProvider {
		return stubSMSProvider(func(string, string) error { calls++; return nil })
	}
	t.Cleanup(func() { smsSender = prevSender })

	err := SendSMSCodeWithDB(db, SendSMSCodeInput{Phone: "13899990000", Scene: SMSSceneRegister, RequestIP: "127.0.0.1"})
	if _, blocked := ResolveBlacklistBlocked(err); !blocked || calls != 0 {
		t.Fatalf("expected BlacklistBlockedError with 0 SMS sends, err=%v calls=%d", err, calls)
	}

	// SMSSceneLogin allows closure_pending, banned (appeal), and expired temp-banned, but rejects disabled.
	expired := time.Now().UTC().Add(-time.Hour)
	for idx, tc := range []struct {
		phone   string
		status  string
		addBan  bool
		wantErr bool
	}{
		{"13800003001", "closure_pending", false, false},
		{"13800003002", "banned", false, false},
		{"13800003003", "banned", true, false},
		{"13800003004", "disabled", false, true},
	} {
		phone := tc.phone
		user := entity.User{ID: int32(9100 + idx), Username: fmt.Sprintf("sms-status-%d", idx), Password: "x", Status: tc.status, Phone: &phone}
		if err := db.Create(&user).Error; err != nil {
			t.Fatal(err)
		}
		if tc.addBan {
			if err := db.Create(&entity.UserBan{UserID: user.ID, Reason: "temp", BannedAt: expired.Add(-time.Hour), ExpiresAt: &expired}).Error; err != nil {
				t.Fatal(err)
			}
		}
		err := SendSMSCodeWithDB(db, SendSMSCodeInput{Phone: tc.phone, Scene: SMSSceneLogin, RequestIP: "127.0.0.1"})
		if tc.wantErr && err == nil {
			t.Fatalf("status=%s expected error", tc.status)
		}
		if !tc.wantErr && err != nil {
			t.Fatalf("status=%s unexpected error: %v", tc.status, err)
		}
	}
}

func TestRecordLoginFailureWithDBIsAtomicUnderConcurrentBurst(t *testing.T) {
	dsn := fmt.Sprintf("file:login-burst-%s?mode=memory&cache=shared", t.Name())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&entity.LoginAttempt{}); err != nil {
		t.Fatal(err)
	}
	policy := LoginRateLimitPolicy{
		Scope:          entity.LoginAttemptScopeIP,
		Enabled:        true,
		MaxAttempts:    5,
		WindowMinutes:  15,
		LockoutMinutes: 30,
	}
	now := time.Now()
	const workers = 20
	var lockedCount atomic.Int32
	var errCount atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			lockout, err := RecordLoginFailureWithDB(db, policy, "203.0.113.77", now)
			if err != nil {
				errCount.Add(1)
				return
			}
			if lockout.Locked {
				lockedCount.Add(1)
			}
		}()
	}
	wg.Wait()
	if errCount.Load() != 0 {
		t.Fatalf("expected 0 errors during concurrent burst, got %d", errCount.Load())
	}
	// 20 failures with threshold 5 resets FailCount on every 5th failure -> exactly 4 lock triggers!
	if got := lockedCount.Load(); got != 4 {
		t.Fatalf("expected exactly 4 lockout triggers for 20 failures at threshold 5, got %d", got)
	}
	var row entity.LoginAttempt
	if err := db.Where("scope = ? AND subject_key = ?", entity.LoginAttemptScopeIP, "203.0.113.77").First(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.FailCount != 0 || row.LockedUntil == nil {
		t.Fatalf("expected locked row with reset fail_count=0, got %+v", row)
	}
}

func TestWechatBindTokenStoreAtomicConsumeCapAndEviction(t *testing.T) {
	store := NewWechatBindTokenStore()
	now := time.Now()
	expired := store.Create("openid-expired", now.Add(-time.Second))
	active := store.Create("openid-active", now.Add(time.Minute))

	// Atomic concurrent Consume: only 1 of 20 goroutines may succeed.
	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if id, err := store.Consume(active, now); err == nil && id == "openid-active" {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("expected exactly 1 atomic consume win, got %d", wins.Load())
	}
	// Both expired and consumed entries should be evicted.
	if _, err := store.Resolve(expired, now); err == nil {
		t.Fatal("expected expired token to fail")
	}
	if store.Len() != 0 {
		t.Fatalf("expected empty store after eviction, got %d", store.Len())
	}

	// Per-token failure cap.
	capped := store.Create("openid-cap", now.Add(time.Minute))
	for i := 0; i < wechatBindTokenMaxFailures; i++ {
		store.RecordFailure(capped, now)
	}
	if _, err := store.Resolve(capped, now); err == nil {
		t.Fatal("expected token to be invalidated after reaching failure cap")
	}
	if store.Len() != 0 {
		t.Fatalf("expected evicted capped token, got %d", store.Len())
	}

	// WechatLoginSessionStore evicts expired entries.
	sessions := NewWechatLoginSessionStore()
	sessions.Create("old-session", now.Add(-2*time.Minute), now.Add(-time.Minute))
	sessions.Create("fresh-session", now, now.Add(time.Minute))
	if sessions.Len() != 1 {
		t.Fatalf("expected expired session evicted on Create, got %d", sessions.Len())
	}
	if _, err := sessions.Resolve("fresh-session", now.Add(2*time.Minute)); err == nil {
		t.Fatal("expected expired fresh-session to fail")
	}
	if sessions.Len() != 0 {
		t.Fatalf("expected 0 sessions after expiry eviction, got %d", sessions.Len())
	}
}

func TestWechatSelfServiceBindUnbindTracksBindingRecordsRejectsOverwriteAndClawsBack(t *testing.T) {
	dsn := fmt.Sprintf("file:wechat-binding-records-%s?mode=memory&cache=shared", t.Name())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []any{
		&entity.User{}, &entity.SystemSetting{}, &entity.UserBindingRecord{},
		&entity.BillingRecord{}, &entity.IdempotencyRecord{}, &entity.Log{},
	} {
		if err := db.AutoMigrate(m); err != nil {
			t.Fatal(err)
		}
	}
	// Enable wechat login + registration bonus clawback.
	if err := db.Create([]entity.SystemSetting{
		{Key: WechatLoginEnabledSettingKey, Value: "true"},
		{Key: RegistrationBonusClawbackEnabledSettingKey, Value: "true"},
	}).Error; err != nil {
		t.Fatal(err)
	}

	// User A binds openid-shared via BindWechatToUserWithDB, then unbinds -> released binding record created!
	userA := entity.User{ID: 101, Username: "userA", Password: "Password1!", Status: "enabled", Role: "user"}
	if err := db.Create(&userA).Error; err != nil {
		t.Fatal(err)
	}
	store := NewWechatBindTokenStore()
	tokA := store.Create("openid-shared", time.Now().Add(time.Minute))
	if _, err := BindWechatToUserWithDB(db, store, tokA, userA.ID); err != nil {
		t.Fatalf("bind userA: %v", err)
	}
	var activeRec entity.UserBindingRecord
	if err := db.Where("user_id = ? AND kind = ? AND state = ?", userA.ID, entity.BindingKindWechat, entity.BindingStateActive).First(&activeRec).Error; err != nil {
		t.Fatalf("expected active binding record for userA: %v", err)
	}
	// Reject overwriting already-bound WeChat via BindWechatLoginWithDB!
	tokOverwrite := store.Create("openid-other", time.Now().Add(time.Minute))
	if _, err := BindWechatLoginWithDB(db, WechatBindInput{
		Store: store, BindToken: tokOverwrite, Username: "userA", Password: "Password1!",
	}); err == nil || !strings.Contains(err.Error(), "已绑定微信") {
		t.Fatalf("expected reject overwrite of existing wechat binding, got %v", err)
	}

	// Self-service unbind releases user_binding_records.
	if _, err := UnbindWechatFromUserWithDB(db, userA.ID); err != nil {
		t.Fatalf("unbind userA: %v", err)
	}
	var releasedRec entity.UserBindingRecord
	if err := db.Where("user_id = ? AND kind = ? AND state = ?", userA.ID, entity.BindingKindWechat, entity.BindingStateReleased).First(&releasedRec).Error; err != nil {
		t.Fatalf("expected released binding record after unbind: %v", err)
	}

	// User B received registration bonus of 5.0 and binds the released openid-shared via BindWechatLoginWithDB -> triggers clawback!
	userB := entity.User{ID: 102, Username: "userB", Password: "Password2!", Status: "enabled", Role: "user", GiftBalance: 5.0}
	if err := db.Create(&userB).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&entity.BillingRecord{
		UserID: userB.ID, Type: registrationBonusBillingRecordType, RequestID: "reg-bonus-102",
		Amount: 5.0, BalanceBefore: 0, BalanceAfter: 0,
	}).Error; err != nil {
		t.Fatal(err)
	}
	tokB := store.Create("openid-shared", time.Now().Add(time.Minute))
	if _, err := BindWechatLoginWithDB(db, WechatBindInput{
		Store: store, BindToken: tokB, Username: "userB", Password: "Password2!", RequestIP: "127.0.0.1",
	}); err != nil {
		t.Fatalf("bind userB: %v", err)
	}
	var updatedB entity.User
	if err := db.First(&updatedB, userB.ID).Error; err != nil {
		t.Fatal(err)
	}
	if updatedB.GiftBalance != 0 {
		t.Fatalf("expected registration bonus clawed back to 0, got gift=%v", updatedB.GiftBalance)
	}
	var activeB entity.UserBindingRecord
	if err := db.Where("user_id = ? AND kind = ? AND state = ?", userB.ID, entity.BindingKindWechat, entity.BindingStateActive).First(&activeB).Error; err != nil {
		t.Fatalf("expected active binding record for userB: %v", err)
	}
}

func TestAsyncTaskCleanupSkipsTaskTransitionedToRunningBeforeDelete(t *testing.T) {
	db := newAsyncTaskTestDB(t)
	baseDir := t.TempDir()
	mgr := newTestAsyncTaskManager(t, db, baseDir)
	now := time.Now()
	expiredAt := now.Add(-time.Hour)

	sourcePath := filepath.Join(baseDir, "source.csv")
	resultPath := filepath.Join(baseDir, "result.csv")
	if err := os.WriteFile(sourcePath, []byte("src"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(resultPath, []byte("res"), 0o600); err != nil {
		t.Fatal(err)
	}
	task := seedAsyncTask(t, db, entity.AsyncTask{
		TaskID: "imp-race0000000001", Status: entity.AsyncTaskStatusPending,
		SourcePath: sourcePath, FilePath: resultPath, ExpiresAt: &expiredAt,
	})

	// Simulate worker claiming the task right after CleanupExpiredTasks reads candidates.
	claimed := false
	if err := db.Callback().Query().After("gorm:after_query").Register("simulate_worker_claim_before_cleanup_delete", func(tx *gorm.DB) {
		if !claimed && tx.Statement != nil && tx.Statement.Table == entity.TableNameAsyncTask {
			claimed = true
			_ = db.Exec("UPDATE async_tasks SET status = ? WHERE id = ?", entity.AsyncTaskStatusRunning, task.ID).Error
		}
	}); err != nil {
		t.Fatal(err)
	}

	deleted, err := mgr.CleanupExpiredTasks(now)
	if err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if !claimed {
		t.Fatal("expected callback to simulate race")
	}
	if deleted != 0 {
		t.Fatalf("expected 0 deleted for task claimed into running, got %d", deleted)
	}
	var count int64
	if err := db.Model(&entity.AsyncTask{}).Where("id = ?", task.ID).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("running task row must survive cleanup, count=%d err=%v", count, err)
	}
	if _, err := os.Stat(sourcePath); err != nil {
		t.Fatalf("running task source file must not be removed: %v", err)
	}
	if _, err := os.Stat(resultPath); err != nil {
		t.Fatalf("running task result file must not be removed: %v", err)
	}
}

func TestWhitelistAndBlacklistSnapshotsEnforceExpiresAtMatchTime(t *testing.T) {
	past := time.Now().Add(-time.Second)
	future := time.Now().Add(time.Hour)

	ws := newWhitelistSnapshot(time.Now().Add(-time.Minute))
	ws.addRule(&WhitelistRule{EntryID: 1, Kind: WhitelistKindIP, Pattern: "203.0.113.10", MatchType: WhitelistMatchExact, ExpiresAt: &past})
	ws.addRule(&WhitelistRule{EntryID: 2, Kind: WhitelistKindIP, Pattern: "198.51.100.0/24", MatchType: WhitelistMatchCIDR, ExpiresAt: &past})
	ws.addRule(&WhitelistRule{EntryID: 3, Kind: WhitelistKindIP, Pattern: "203.0.113.11", MatchType: WhitelistMatchExact, ExpiresAt: &future})
	if _, hit := ws.MatchIP("203.0.113.10"); hit {
		t.Fatal("expired exact whitelist IP must not match")
	}
	if _, hit := ws.MatchIP("198.51.100.42"); hit {
		t.Fatal("expired CIDR whitelist IP must not match")
	}
	if _, hit := ws.MatchIP("203.0.113.11"); !hit {
		t.Fatal("unexpired whitelist IP must match")
	}

	bs := newBlacklistSnapshot(time.Now().Add(-time.Minute), true)
	bs.addRule(&BlacklistRule{EntryID: 10, Kind: BlacklistKindPhone, Pattern: "13800009999", MatchType: BlacklistMatchExact, ExpiresAt: &past})
	bs.addRule(&BlacklistRule{EntryID: 11, Kind: BlacklistKindWechat, Pattern: "openid-expired", MatchType: BlacklistMatchExact, ExpiresAt: &past})
	bs.addRule(&BlacklistRule{EntryID: 12, Kind: BlacklistKindDevice, Pattern: "device-expired-123", MatchType: BlacklistMatchExact, ExpiresAt: &past})
	bs.addRule(&BlacklistRule{EntryID: 13, Kind: BlacklistKindPhone, Pattern: "13800008888", MatchType: BlacklistMatchExact, ExpiresAt: &future})
	bs.addRule(&BlacklistRule{EntryID: 14, Kind: BlacklistKindWechat, Pattern: "openid-active", MatchType: BlacklistMatchExact, ExpiresAt: &future})
	bs.addRule(&BlacklistRule{EntryID: 15, Kind: BlacklistKindDevice, Pattern: "device-active-123", MatchType: BlacklistMatchExact, ExpiresAt: &future})

	if _, hit := bs.MatchPhone("13800009999"); hit {
		t.Fatal("expired blacklisted phone must not match")
	}
	if _, hit := bs.MatchWechat("openid-expired"); hit {
		t.Fatal("expired blacklisted wechat must not match")
	}
	if _, hit := bs.MatchDevice("device-expired-123"); hit {
		t.Fatal("expired blacklisted device must not match")
	}
	if _, hit := bs.MatchPhone("13800008888"); !hit {
		t.Fatal("unexpired blacklisted phone must match")
	}
	if _, hit := bs.MatchWechat("openid-active"); !hit {
		t.Fatal("unexpired blacklisted wechat must match")
	}
	if _, hit := bs.MatchDevice("device-active-123"); !hit {
		t.Fatal("unexpired blacklisted device must match")
	}
}

func TestWechatCodeBindRecordsActiveBinding(t *testing.T) {
	dsn := fmt.Sprintf("file:wechat-code-bind-record-%s?mode=memory&cache=shared", t.Name())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []any{&entity.User{}, &entity.UserBindingRecord{}, &entity.SystemSetting{}} {
		if err := db.AutoMigrate(m); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&entity.User{ID: 201, Username: "code-bind-user", Password: "x", Status: "enabled"}).Error; err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": "openid-code-rec"})
	}))
	defer server.Close()
	if _, err := BindWechatCodeToUserWithDB(db, WechatLoginClient{BaseURL: server.URL, Client: server.Client()}, "123456", 201); err != nil {
		t.Fatalf("bind by code: %v", err)
	}
	var count int64
	if err := db.Model(&entity.UserBindingRecord{}).Where("user_id = ? AND kind = ? AND state = ?", 201, entity.BindingKindWechat, entity.BindingStateActive).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("expected 1 active wechat binding record, got %d err=%v", count, err)
	}
}

var _ = errors.Is
