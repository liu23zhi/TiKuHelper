package registry

import (
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
)

// 即使查询配置时忽略了 SQL 错误，PostgreSQL 也会拒绝本事务后续的令牌更新。
func TestPostgresCaptchaTokenConsumption(t *testing.T) {
	db := newPostgresMigrationTestDB(t, &entity.SystemSetting{}, &entity.CaptchaToken{})
	setting := entity.SystemSetting{Key: service.CaptchaProviderSettingKey, Value: service.CaptchaProviderRemote}
	if err := db.Create(&setting).Error; err != nil {
		t.Fatal(err)
	}

	for _, scene := range []string{
		service.CaptchaSceneLoginPassword, service.CaptchaSceneSMSSendLogin,
		service.CaptchaSceneLoginSMS, service.CaptchaSceneSMSSendRegister,
		service.CaptchaSceneRegisterSubmit, service.CaptchaSceneSMSSendChangePhone,
	} {
		t.Run(scene, func(t *testing.T) {
			token := entity.CaptchaToken{
				Token: "fixture-" + scene, Scene: scene, ChallengeID: "remote:" + scene,
				Provider: service.CaptchaProviderRemote, RequestIP: "127.0.0.1",
				Status: service.CaptchaTokenStatusActive, ExpiresAt: time.Now().Add(time.Minute),
			}
			if err := db.Create(&token).Error; err != nil {
				t.Fatal(err)
			}
			consume := func() error {
				return service.ConsumeCaptchaTokenWithDB(db, token.Token, scene, token.RequestIP)
			}
			if err := consume(); err != nil {
				t.Fatalf("首次核销失败: %v", err)
			}
			var saved entity.CaptchaToken
			if err := db.First(&saved, token.ID).Error; err != nil {
				t.Fatal(err)
			}
			if saved.Status != service.CaptchaTokenStatusConsumed || saved.ConsumedAt == nil {
				t.Fatal("事务提交后未保存核销状态")
			}
			if err := consume(); err == nil {
				t.Fatal("重复核销应被拒绝")
			}
		})
	}
}

func TestPostgresCaptchaProviderReadFailure(t *testing.T) {
	db := newPostgresMigrationTestDB(t, &entity.SystemSetting{}, &entity.CaptchaToken{})
	token := entity.CaptchaToken{
		Token: "test-storage", Scene: service.CaptchaSceneLoginPassword, ChallengeID: "remote:storage",
		Provider: service.CaptchaProviderRemote, RequestIP: "127.0.0.1",
		Status: service.CaptchaTokenStatusActive, ExpiresAt: time.Now().Add(time.Minute),
	}
	if err := db.Create(&token).Error; err != nil {
		t.Fatal(err)
	}
	consume := func() error { return service.ConsumeCaptchaTokenWithDB(db, token.Token, token.Scene, token.RequestIP) }
	if err := db.Exec("ALTER TABLE system_settings RENAME COLUMN key TO missing_key").Error; err != nil {
		t.Fatal(err)
	}
	if err := consume(); err != service.ErrCaptchaStorageUnavailable {
		t.Fatalf("expected a safe storage error, got %v", err)
	}
	if err := db.Exec("ALTER TABLE system_settings RENAME COLUMN missing_key TO key").Error; err != nil {
		t.Fatal(err)
	}
	if err := consume(); err != nil {
		t.Fatalf("rollback must leave the token available: %v", err)
	}
}
