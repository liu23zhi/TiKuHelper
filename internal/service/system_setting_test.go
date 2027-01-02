package service

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

func newSystemSettingTestDB(t *testing.T) *gorm.DB {
	t.Helper()

	dsn := fmt.Sprintf("file:system-setting-%s?mode=memory&cache=shared", t.Name())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}

	if err := db.AutoMigrate(&entity.SystemSetting{}, &entity.SearchAccountConfig{}); err != nil {
		t.Fatalf("migrate test db: %v", err)
	}

	return db
}

func TestGetRegisterEnabledWithDBDefaultsToFalse(t *testing.T) {
	db := newSystemSettingTestDB(t)

	enabled, err := GetRegisterEnabledWithDB(db)
	if err != nil {
		t.Fatalf("get register enabled: %v", err)
	}

	if enabled {
		t.Fatal("expected register enabled default to false")
	}
}

func TestSetRegisterEnabledWithDBPersistsValue(t *testing.T) {
	db := newSystemSettingTestDB(t)

	enabled, err := SetRegisterEnabledWithDB(db, true)
	if err != nil {
		t.Fatalf("set register enabled: %v", err)
	}
	if !enabled {
		t.Fatal("expected updated register enabled to be true")
	}

	stored, err := GetRegisterEnabledWithDB(db)
	if err != nil {
		t.Fatalf("reload register enabled: %v", err)
	}
	if !stored {
		t.Fatal("expected stored register enabled to be true")
	}

	var setting entity.SystemSetting
	if err := db.Where("key = ?", RegisterEnabledSettingKey).First(&setting).Error; err != nil {
		t.Fatalf("load setting row: %v", err)
	}
	if setting.Value != "true" {
		t.Fatalf("expected stored value true, got %s", setting.Value)
	}
}

func TestGetSystemSettingDetailWithDBDefaults(t *testing.T) {
	db := newSystemSettingTestDB(t)

	detail, err := GetSystemSettingDetailWithDB(db)
	if err != nil {
		t.Fatalf("get system setting detail: %v", err)
	}

	if detail.RegisterEnabled {
		t.Fatal("expected register enabled default to false")
	}
	if detail.EPayVersion != DefaultEPayVersion {
		t.Fatalf("expected default epay version %s, got %s", DefaultEPayVersion, detail.EPayVersion)
	}
	if detail.SiteName != DefaultSiteName {
		t.Fatalf("expected default site name %s, got %s", DefaultSiteName, detail.SiteName)
	}
	if detail.MaxLogSizeBytes != DefaultMaxLogSizeBytes {
		t.Fatalf("expected default log size %d, got %d", DefaultMaxLogSizeBytes, detail.MaxLogSizeBytes)
	}
	if detail.MaxAISearchModelCalls != DefaultMaxAISearchModelCalls || detail.MaxAISearches != DefaultMaxAISearches || detail.MaxAISearchRetries != DefaultMaxAISearchRetries {
		t.Fatalf("expected default AI budgets %d/%d/%d, got %d/%d/%d", DefaultMaxAISearchModelCalls, DefaultMaxAISearches, DefaultMaxAISearchRetries, detail.MaxAISearchModelCalls, detail.MaxAISearches, detail.MaxAISearchRetries)
	}
	if detail.MinRechargeAmount != DefaultMinRechargeAmount {
		t.Fatalf("expected default minimum recharge amount %.2f, got %.2f", DefaultMinRechargeAmount, detail.MinRechargeAmount)
	}
}

func TestDeviceIdleSettingsRejectInvalidBeforeWritingAndPreserveOmittedValues(t *testing.T) {
	db := newSystemSettingTestDB(t)
	invalid := -1
	if _, err := UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{SiteName: "不得写入", DeviceIdleRevokeAfterDays: &invalid}); !errors.Is(err, ErrInvalidDeviceIdleRevokeDays) {
		t.Fatalf("negative days should reject: %v", err)
	}
	var count int64
	if err := db.Model(&entity.SystemSetting{}).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("无效闲置配置不得先写入其它设置，实际 %d 行", count)
	}
	days, allow := 7, true
	got, err := UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{DeviceIdleRevokeAfterDays: &days, DeviceIdleRevokeAllowUserDisable: &allow})
	if err != nil || got.DeviceIdleRevokeAfterDays != 7 || !got.DeviceIdleRevokeAllowUserDisable {
		t.Fatalf("settings not persisted: %+v %v", got, err)
	}
	got, err = UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{SiteName: "保留闲置配置"})
	if err != nil || got.DeviceIdleRevokeAfterDays != 7 || !got.DeviceIdleRevokeAllowUserDisable {
		t.Fatalf("omitted settings not preserved: %+v %v", got, err)
	}
}

func TestTikuSearchPriceSettingDefaultsPersistsAndRejectsInvalidValues(t *testing.T) {
	db := newSystemSettingTestDB(t)
	if got := GetTikuSearchPricePerCallWithDB(db); got != 0 {
		t.Fatalf("default local Tiku search price = %v", got)
	}
	if err := SetTikuSearchPricePerCallWithDB(db, 0.137); err != nil {
		t.Fatal(err)
	}
	if got := GetTikuSearchPricePerCallWithDB(db); got != 0.137 {
		t.Fatalf("rounded price = %v", got)
	}
	for _, invalid := range []float64{-0.01, math.NaN(), math.Inf(1)} {
		if err := SetTikuSearchPricePerCallWithDB(db, invalid); err == nil {
			t.Fatalf("expected invalid price %v rejected", invalid)
		}
	}
}

func TestUpdateSystemSettingDetailWithDBPersistsMinRechargeAmount(t *testing.T) {
	db := newSystemSettingTestDB(t)

	updated, err := UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{MinRechargeAmount: 2.345})
	if err != nil {
		t.Fatalf("update minimum recharge amount: %v", err)
	}
	if updated.MinRechargeAmount != 2.35 {
		t.Fatalf("expected rounded minimum recharge amount 2.35, got %.4f", updated.MinRechargeAmount)
	}

	reloaded, err := GetSystemSettingDetailWithDB(db)
	if err != nil {
		t.Fatalf("reload minimum recharge amount: %v", err)
	}
	if reloaded.MinRechargeAmount != 2.35 {
		t.Fatalf("expected reloaded minimum recharge amount 2.35, got %.4f", reloaded.MinRechargeAmount)
	}
	setting, exists, err := getSystemSettingByKey(db, MinRechargeAmountSettingKey)
	if err != nil {
		t.Fatalf("load minimum recharge setting: %v", err)
	}
	if !exists || setting.Value != "2.35" {
		t.Fatalf("expected persisted minimum recharge amount 2.35, exists=%t setting=%+v", exists, setting)
	}
}

func TestUpdateSystemSettingDetailWithDBKeepsMinRechargeAmountWhenLegacyPayloadOmitsIt(t *testing.T) {
	db := newSystemSettingTestDB(t)
	if _, err := UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{MinRechargeAmount: 3}); err != nil {
		t.Fatalf("seed minimum recharge amount: %v", err)
	}

	updated, err := UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{SiteName: "兼容旧前端"})
	if err != nil {
		t.Fatalf("update legacy payload: %v", err)
	}
	if updated.MinRechargeAmount != 3 {
		t.Fatalf("legacy payload must preserve minimum recharge amount 3, got %.4f", updated.MinRechargeAmount)
	}
}

func TestGetMinRechargeAmountWithDBFallsBackForInvalidPersistedValue(t *testing.T) {
	db := newSystemSettingTestDB(t)
	if err := db.Create(&entity.SystemSetting{Key: MinRechargeAmountSettingKey, Value: "-1"}).Error; err != nil {
		t.Fatalf("seed invalid setting: %v", err)
	}
	if got := GetMinRechargeAmountWithDB(db); got != DefaultMinRechargeAmount {
		t.Fatalf("expected invalid setting to fall back to %.2f, got %.4f", DefaultMinRechargeAmount, got)
	}
}

func TestUpdateSystemSettingDetailWithDBPersistsAISearchBudgets(t *testing.T) {
	db := newSystemSettingTestDB(t)

	updated, err := UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{
		MaxAISearchModelCalls: 7,
		MaxAISearches:         6,
		MaxAISearchRetries:    4,
	})
	if err != nil {
		t.Fatalf("update AI search budgets: %v", err)
	}
	if updated.MaxAISearchModelCalls != 7 || updated.MaxAISearches != 6 || updated.MaxAISearchRetries != 4 {
		t.Fatalf("expected AI budgets 7/6/4, got %d/%d/%d", updated.MaxAISearchModelCalls, updated.MaxAISearches, updated.MaxAISearchRetries)
	}

	reloaded, err := GetSystemSettingDetailWithDB(db)
	if err != nil {
		t.Fatalf("reload AI search budgets: %v", err)
	}
	if reloaded.MaxAISearchModelCalls != 7 || reloaded.MaxAISearches != 6 || reloaded.MaxAISearchRetries != 4 {
		t.Fatalf("expected reloaded AI budgets 7/6/4, got %d/%d/%d", reloaded.MaxAISearchModelCalls, reloaded.MaxAISearches, reloaded.MaxAISearchRetries)
	}
	for key, want := range map[string]string{
		MaxAISearchModelCallsSettingKey: "7",
		MaxAISearchesSettingKey:         "6",
		MaxAISearchRetriesSettingKey:    "4",
	} {
		setting, exists, loadErr := getSystemSettingByKey(db, key)
		if loadErr != nil || !exists || setting.Value != want {
			t.Fatalf("expected persisted %s=%s, exists=%t setting=%+v err=%v", key, want, exists, setting, loadErr)
		}
	}
}

func TestUpdateSystemSettingDetailWithDBCapsLargeAISearchBudgets(t *testing.T) {
	db := newSystemSettingTestDB(t)

	updated, err := UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{
		MaxAISearchModelCalls: 1000,
		MaxAISearches:         700,
		MaxAISearchRetries:    80,
		MaxAIWebReads:         600,
	})
	if err != nil {
		t.Fatalf("update oversized AI budgets: %v", err)
	}
	if updated.MaxAISearchModelCalls != 20 || updated.MaxAISearches != 20 || updated.MaxAISearchRetries != 10 || updated.MaxAIWebReads != 20 {
		t.Fatalf("large budgets were changed: %+v", updated)
	}
	reloaded, err := GetSystemSettingDetailWithDB(db)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.MaxAISearchModelCalls != 20 || reloaded.MaxAISearches != 20 || reloaded.MaxAISearchRetries != 10 || reloaded.MaxAIWebReads != 20 {
		t.Fatalf("large saved budgets were changed on read: %+v", reloaded)
	}
}

func TestAISearchCountValidationRejectsInvalidValuesBeforeChangingSettings(t *testing.T) {
	invalid := []int{-1}
	if strconv.IntSize == 64 {
		unsafe := MaxAISearchCountSafeInteger + 1
		invalid = append(invalid, int(unsafe))
	}
	for index, name := range []string{"model-calls", "searches", "retries", "web-reads"} {
		for _, value := range invalid {
			t.Run(fmt.Sprintf("%s/%d", name, value), func(t *testing.T) {
				values := [4]int{}
				values[index] = value
				systemDB := newSystemSettingTestDB(t)
				_, err := UpdateSystemSettingDetailWithDB(systemDB, UpdateSystemSettingInput{
					RegisterEnabled: true, MaxAISearchModelCalls: values[0], MaxAISearches: values[1], MaxAISearchRetries: values[2], MaxAIWebReads: values[3],
				})
				if !errors.Is(err, ErrInvalidAISearchCount) {
					t.Fatalf("invalid system count must fail clearly: %v", err)
				}
				var count int64
				systemDB.Model(&entity.SystemSetting{}).Count(&count)
				if count != 0 {
					t.Fatalf("invalid count changed system settings: %d", count)
				}
				aiDB := newSearchAccountConfigTestDB(t)
				_, err = UpdateAISearchConfigWithDB(aiDB, UpdateAISearchConfigInput{
					Model: "must-not-save", MaxAISearchModelCalls: values[0], MaxAISearches: values[1], MaxAISearchRetries: values[2], MaxAIWebReads: values[3],
				})
				if !errors.Is(err, ErrInvalidAISearchCount) {
					t.Fatalf("invalid AI count must fail clearly: %v", err)
				}
				aiDB.Model(&entity.AISearchConfig{}).Count(&count)
				if count != 0 {
					t.Fatalf("invalid count changed AI config: %d", count)
				}
			})
		}
	}
}

func TestAISearchSafeIntegerCountsRetainApprovedExecutionCaps(t *testing.T) {
	if strconv.IntSize != 64 {
		t.Skip("Go int representation is smaller than browser safe integers")
	}
	db := newSearchAccountConfigTestDB(t)
	limit := MaxAISearchCountSafeInteger
	max := int(limit)
	view, err := UpdateAISearchConfigWithDB(db, UpdateAISearchConfigInput{
		MaxAISearchModelCalls: max, MaxAISearches: max, MaxAISearchRetries: max, MaxAIWebReads: max,
		ContextCompressionMaxAttempts: &max,
	})
	if err != nil {
		t.Fatal(err)
	}
	if view.MaxAISearchModelCalls != 20 || view.MaxAISearches != 20 || view.MaxAISearchRetries != 10 || view.MaxAIWebReads != 20 || view.ContextCompressionMaxAttempts != max {
		t.Fatalf("precisely representable counts did not round-trip: %+v", view)
	}
}

func TestUpdateSystemSettingDetailWithDBKeepsAISearchBudgetsWhenLegacyPayloadOmitsThem(t *testing.T) {
	db := newSystemSettingTestDB(t)
	if _, err := UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{MaxAISearchModelCalls: 8, MaxAISearches: 9}); err != nil {
		t.Fatalf("seed AI budgets: %v", err)
	}

	updated, err := UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{SiteName: "兼容旧前端"})
	if err != nil {
		t.Fatalf("update legacy payload: %v", err)
	}
	if updated.MaxAISearchModelCalls != 8 || updated.MaxAISearches != 9 {
		t.Fatalf("legacy payload must preserve AI budgets 8/9, got %d/%d", updated.MaxAISearchModelCalls, updated.MaxAISearches)
	}
}

func TestUpdateSystemSettingDetailWithDBPersistsMaxLogSizeBytes(t *testing.T) {
	db := newSystemSettingTestDB(t)
	want := int64(2 * 1024 * 1024 * 1024)

	updated, err := UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{MaxLogSizeBytes: want})
	if err != nil {
		t.Fatalf("update max log size: %v", err)
	}
	if updated.MaxLogSizeBytes != want {
		t.Fatalf("expected max log size %d, got %d", want, updated.MaxLogSizeBytes)
	}

	reloaded, err := GetSystemSettingDetailWithDB(db)
	if err != nil {
		t.Fatalf("reload max log size: %v", err)
	}
	if reloaded.MaxLogSizeBytes != want {
		t.Fatalf("expected reloaded max log size %d, got %d", want, reloaded.MaxLogSizeBytes)
	}
	setting, exists, err := getSystemSettingByKey(db, MaxLogSizeBytesSettingKey)
	if err != nil {
		t.Fatalf("load max log size setting: %v", err)
	}
	if !exists || setting.Value != "2147483648" {
		t.Fatalf("expected persisted max log size bytes, exists=%t setting=%+v", exists, setting)
	}
}

func TestUpdateSystemSettingDetailWithDBKeepsMaxLogSizeWhenLegacyPayloadOmitsIt(t *testing.T) {
	db := newSystemSettingTestDB(t)
	want := int64(3 * 1024 * 1024 * 1024)
	if _, err := UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{MaxLogSizeBytes: want}); err != nil {
		t.Fatalf("seed max log size: %v", err)
	}

	updated, err := UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{SiteName: "兼容旧前端"})
	if err != nil {
		t.Fatalf("update legacy payload: %v", err)
	}
	if updated.MaxLogSizeBytes != want {
		t.Fatalf("legacy payload must preserve max log size %d, got %d", want, updated.MaxLogSizeBytes)
	}
}

func TestUpdateSystemSettingDetailWithDBPersistsSiteName(t *testing.T) {
	db := newSystemSettingTestDB(t)

	updated, err := UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{
		SiteName: "  我的题库  ",
	})
	if err != nil {
		t.Fatalf("update site name: %v", err)
	}
	if updated.SiteName != "我的题库" {
		t.Fatalf("expected trimmed site name, got %q", updated.SiteName)
	}

	publicSettings, err := GetPublicAuthSettingsWithDB(db)
	if err != nil {
		t.Fatalf("load public settings: %v", err)
	}
	if publicSettings.SiteName != "我的题库" {
		t.Fatalf("expected public site name, got %q", publicSettings.SiteName)
	}
}

func TestUpdateSystemSettingDetailWithDBPersistsNewUserBonusAmount(t *testing.T) {
	db := newSystemSettingTestDB(t)

	updated, err := UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{
		NewUserBonusAmount: 12.345678,
	})
	if err != nil {
		t.Fatalf("update system settings: %v", err)
	}
	if updated.NewUserBonusAmount != 12.345678 {
		t.Fatalf("expected 6-decimal bonus amount 12.345678, got %v", updated.NewUserBonusAmount)
	}

	setting, exists, err := getSystemSettingByKey(db, NewUserBonusAmountSettingKey)
	if err != nil {
		t.Fatalf("load bonus setting: %v", err)
	}
	if !exists || setting.Value != "12.345678" {
		t.Fatalf("expected persisted bonus amount 12.345678, got exists=%t setting=%+v", exists, setting)
	}

	subCent, err := UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{
		NewUserBonusAmount: 0.0001234,
	})
	if err != nil {
		t.Fatalf("update sub-cent bonus amount: %v", err)
	}
	if subCent.NewUserBonusAmount != 0.000123 {
		t.Fatalf("expected 6-decimal rounded bonus amount 0.000123, got %v", subCent.NewUserBonusAmount)
	}
	setting, exists, err = getSystemSettingByKey(db, NewUserBonusAmountSettingKey)
	if err != nil {
		t.Fatalf("load sub-cent bonus setting: %v", err)
	}
	if !exists || setting.Value != "0.000123" {
		t.Fatalf("expected persisted sub-cent bonus amount 0.000123, got exists=%t setting=%+v", exists, setting)
	}
}

func TestUpdateSystemSettingDetailWithDBPersistsNormalizedValues(t *testing.T) {
	db := newSystemSettingTestDB(t)

	updated, err := UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{
		RegisterEnabled:        true,
		EPayVersion:            "v1",
		EPayGatewayURL:         " https://pay.example.com/submit.php ",
		EPayPartnerID:          " 10001 ",
		EPayPlatformPublicKey:  " platform-public-key ",
		EPayMerchantPrivateKey: " merchant-private-key ",
		EPayNotifyURL:          " https://example.com/notify ",
		EPayReturnURL:          " https://example.com/return ",
	})
	if err != nil {
		t.Fatalf("update system setting detail: %v", err)
	}

	if !updated.RegisterEnabled {
		t.Fatal("expected register enabled true")
	}
	if updated.EPayVersion != "v2" {
		t.Fatalf("expected forced epay version v2, got %s", updated.EPayVersion)
	}
	if updated.EPayGatewayURL != "https://pay.example.com/submit.php" {
		t.Fatalf("unexpected gateway url %s", updated.EPayGatewayURL)
	}
	if updated.EPayPartnerID != "10001" {
		t.Fatalf("unexpected partner id %s", updated.EPayPartnerID)
	}
	if updated.EPayPlatformPublicKey != "platform-public-key" {
		t.Fatalf("unexpected platform public key %s", updated.EPayPlatformPublicKey)
	}
	if updated.EPayMerchantPrivateKey != "merchant-private-key" {
		t.Fatalf("unexpected merchant private key %s", updated.EPayMerchantPrivateKey)
	}
	if updated.EPayNotifyURL != "https://example.com/notify" {
		t.Fatalf("unexpected notify url %s", updated.EPayNotifyURL)
	}
	if updated.EPayReturnURL != "https://example.com/return" {
		t.Fatalf("unexpected return url %s", updated.EPayReturnURL)
	}

	reloaded, err := GetSystemSettingDetailWithDB(db)
	if err != nil {
		t.Fatalf("reload system setting detail: %v", err)
	}
	if !reloaded.RegisterEnabled || reloaded.EPayVersion != "v2" {
		t.Fatalf("unexpected reloaded detail: %+v", reloaded)
	}
	if reloaded.EPayGatewayURL != "https://pay.example.com/submit.php" || reloaded.EPayPartnerID != "10001" {
		t.Fatalf("unexpected reloaded payment config: %+v", reloaded)
	}
	if reloaded.EPayNotifyURL != "https://example.com/notify" || reloaded.EPayReturnURL != "https://example.com/return" {
		t.Fatalf("unexpected reloaded callback urls: %+v", reloaded)
	}

	checks := map[string]string{
		PaymentProviderSettingKey:        "epay",
		EPayVersionSettingKey:            "v2",
		EPayGatewayURLSettingKey:         "https://pay.example.com/submit.php",
		EPayPartnerIDSettingKey:          "10001",
		EPayPlatformPublicKeySettingKey:  "platform-public-key",
		EPayMerchantPrivateKeySettingKey: "merchant-private-key",
		EPayNotifyURLSettingKey:          "https://example.com/notify",
		EPayReturnURLSettingKey:          "https://example.com/return",
	}
	for key, want := range checks {
		var setting entity.SystemSetting
		if err := db.Where("key = ?", key).First(&setting).Error; err != nil {
			t.Fatalf("load setting %s: %v", key, err)
		}
		if setting.Value != want {
			t.Fatalf("expected %s=%s, got %s", key, want, setting.Value)
		}
	}
}

func TestGetPublicAuthSettingsWithDBDefaults(t *testing.T) {
	db := newSystemSettingTestDB(t)

	settings, err := GetPublicAuthSettingsWithDB(db)
	if err != nil {
		t.Fatalf("get public auth settings: %v", err)
	}
	if settings.RegisterEnabled {
		t.Fatal("expected register enabled default false")
	}
	if settings.SMSLoginEnabled {
		t.Fatal("expected sms login enabled default false")
	}
}

func TestUpdateSystemSettingDetailWithDBPersistsSMSFields(t *testing.T) {
	db := newSystemSettingTestDB(t)

	updated, err := UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{
		RegisterEnabled:        true,
		EPayVersion:            "v2",
		EPayGatewayURL:         "https://pay.example.com/submit.php",
		EPayPartnerID:          "10001",
		EPayPlatformPublicKey:  "platform-public-key",
		EPayMerchantPrivateKey: "merchant-private-key",
		EPayNotifyURL:          "https://example.com/notify",
		EPayReturnURL:          "https://example.com/return",
		SMSProvider:            " smsbao ",
		SMSBaoUsername:         " demo-user ",
		SMSBaoSecret:           " demo-secret ",
		SMSCodeSignName:        " 题库助手 ",
		SMSCodeTemplate:        " 【{sign}】验证码 {code} ",
		SMSLoginEnabled:        true,
	})
	if err != nil {
		t.Fatalf("update system setting detail: %v", err)
	}

	if updated.SMSProvider != "smsbao" {
		t.Fatalf("expected sms provider smsbao, got %s", updated.SMSProvider)
	}
	if updated.SMSBaoUsername != "demo-user" {
		t.Fatalf("expected smsbao username demo-user, got %s", updated.SMSBaoUsername)
	}
	if updated.SMSBaoSecret != "demo-secret" {
		t.Fatalf("expected smsbao secret demo-secret, got %s", updated.SMSBaoSecret)
	}
	if updated.SMSCodeSignName != "题库助手" {
		t.Fatalf("expected sign name 题库助手, got %s", updated.SMSCodeSignName)
	}
	if updated.SMSCodeTemplate != "【{sign}】验证码 {code}" {
		t.Fatalf("expected sms template preserved, got %s", updated.SMSCodeTemplate)
	}
	if !updated.SMSLoginEnabled {
		t.Fatal("expected sms login enabled true")
	}

	publicSettings, err := GetPublicAuthSettingsWithDB(db)
	if err != nil {
		t.Fatalf("reload public auth settings: %v", err)
	}
	if !publicSettings.RegisterEnabled || !publicSettings.SMSLoginEnabled {
		t.Fatalf("unexpected public auth settings: %+v", publicSettings)
	}
}

func TestUpdateSystemSettingDetailWithDBPersistsWechatCaptchaAndSMSBaoFields(t *testing.T) {
	db := newSystemSettingTestDB(t)

	updated, err := UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{
		RegisterEnabled:           true,
		SMSLoginEnabled:           false,
		WechatLoginEnabled:        true,
		WechatScanLoginEnabled:    true,
		WechatCodeLoginEnabled:    true,
		WechatDefaultLoginMode:    " code ",
		WechatCodeStaticQRCodeURL: " https://wechat.example.com/static-qrcode.png ",
		WechatAPIBaseURL:          " https://wechat.example.com ",
		WechatAPIBearerToken:      " token-1 ",
		CaptchaProvider:           " remote ",
		CaptchaAPIBaseURL:         " https://captcha.api.zelly.cn/ ",
		CaptchaAPIKey:             " captcha-secret ",
		CaptchaType:               " 滑块验证码 ",
		SMSBaoCredentialType:      " password ",
		SMSBaoRegionMode:          " international ",
	})
	if err != nil {
		t.Fatalf("update settings: %v", err)
	}

	if !updated.WechatLoginEnabled {
		t.Fatal("expected wechat login enabled")
	}
	if !updated.WechatScanLoginEnabled || !updated.WechatCodeLoginEnabled {
		t.Fatalf("expected both wechat login modes enabled, got %+v", updated)
	}
	if updated.WechatDefaultLoginMode != "code" {
		t.Fatalf("expected default wechat login mode code, got %s", updated.WechatDefaultLoginMode)
	}
	if updated.WechatCodeStaticQRCodeURL != "https://wechat.example.com/static-qrcode.png" {
		t.Fatalf("unexpected static wechat qrcode url %s", updated.WechatCodeStaticQRCodeURL)
	}
	if updated.WechatAPIBaseURL != "https://wechat.example.com" {
		t.Fatalf("unexpected wechat api base url %s", updated.WechatAPIBaseURL)
	}
	if updated.WechatAPIBearerToken != "token-1" {
		t.Fatalf("unexpected wechat bearer token %s", updated.WechatAPIBearerToken)
	}
	if updated.CaptchaProvider != "remote" {
		t.Fatalf("unexpected captcha provider %s", updated.CaptchaProvider)
	}
	if updated.CaptchaAPIBaseURL != "https://captcha.api.zelly.cn" {
		t.Fatalf("unexpected captcha api base url %s", updated.CaptchaAPIBaseURL)
	}
	if updated.CaptchaAPIKey != "captcha-secret" {
		t.Fatalf("unexpected captcha api key %s", updated.CaptchaAPIKey)
	}
	if updated.CaptchaType != "SLIDER" {
		t.Fatalf("unexpected captcha type %s", updated.CaptchaType)
	}
	if updated.SMSBaoCredentialType != "password" {
		t.Fatalf("unexpected smsbao credential type %s", updated.SMSBaoCredentialType)
	}
	if updated.SMSBaoRegionMode != "international" {
		t.Fatalf("unexpected smsbao region mode %s", updated.SMSBaoRegionMode)
	}
}

func TestUpdateSystemSettingDetailWithDBDisablesWechatLoginWhenAllWechatModesDisabled(t *testing.T) {
	db := newSystemSettingTestDB(t)

	updated, err := UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{
		WechatLoginEnabled:     true,
		WechatAPIBaseURL:       "https://wechat.example.com",
		WechatAPIBearerToken:   "token-1",
		WechatDefaultLoginMode: "scan",
	})
	if err != nil {
		t.Fatalf("update settings: %v", err)
	}

	if updated.WechatLoginEnabled || updated.WechatScanLoginEnabled || updated.WechatCodeLoginEnabled {
		t.Fatalf("expected wechat login disabled when both modes disabled, got %+v", updated)
	}
}

func TestUpdateSystemSettingDetailWithDBFallsBackDefaultWechatModeToEnabledMode(t *testing.T) {
	db := newSystemSettingTestDB(t)

	updated, err := UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{
		WechatLoginEnabled:     true,
		WechatCodeLoginEnabled: true,
		WechatDefaultLoginMode: "scan",
		WechatAPIBaseURL:       "https://wechat.example.com",
		WechatAPIBearerToken:   "token-1",
	})
	if err != nil {
		t.Fatalf("update settings: %v", err)
	}

	if !updated.WechatLoginEnabled || updated.WechatScanLoginEnabled || !updated.WechatCodeLoginEnabled {
		t.Fatalf("unexpected wechat mode flags: %+v", updated)
	}
	if updated.WechatDefaultLoginMode != "code" {
		t.Fatalf("expected default wechat mode fallback to code, got %s", updated.WechatDefaultLoginMode)
	}
}

func TestGetPublicAuthSettingsWithDBIncludesAlternativeLoginAndCaptcha(t *testing.T) {
	db := newSystemSettingTestDB(t)

	_, err := UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{
		RegisterEnabled:           false,
		SMSLoginEnabled:           false,
		WechatLoginEnabled:        true,
		WechatScanLoginEnabled:    true,
		WechatCodeLoginEnabled:    true,
		WechatDefaultLoginMode:    "code",
		WechatCodeStaticQRCodeURL: "https://wechat.example.com/static-qrcode.png",
		WechatAPIBaseURL:          "https://wechat.example.com",
		WechatAPIBearerToken:      "token-1",
		CaptchaProvider:           "local",
		CaptchaAPIBaseURL:         "https://captcha.example.com",
		CaptchaType:               "rotate",
	})
	if err != nil {
		t.Fatalf("seed settings: %v", err)
	}

	settings, err := GetPublicAuthSettingsWithDB(db)
	if err != nil {
		t.Fatalf("get public auth settings: %v", err)
	}
	if settings.RegisterEnabled {
		t.Fatal("expected register disabled")
	}
	if settings.SMSLoginEnabled {
		t.Fatal("expected sms login disabled")
	}
	if !settings.WechatLoginEnabled {
		t.Fatal("expected wechat login enabled")
	}
	if !settings.AlternativeLoginEnabled {
		t.Fatal("expected alternative login enabled when wechat login is enabled")
	}
	if !settings.WechatScanLoginEnabled || !settings.WechatCodeLoginEnabled {
		t.Fatalf("expected both public wechat modes enabled, got %+v", settings)
	}
	if settings.WechatDefaultLoginMode != "code" {
		t.Fatalf("expected public default wechat mode code, got %s", settings.WechatDefaultLoginMode)
	}
	if settings.WechatCodeStaticQRCodeURL != "https://wechat.example.com/static-qrcode.png" {
		t.Fatalf("unexpected public static qrcode url %s", settings.WechatCodeStaticQRCodeURL)
	}
	if settings.CaptchaProvider != "local" {
		t.Fatalf("unexpected captcha provider %s", settings.CaptchaProvider)
	}
	if settings.CaptchaAPIBaseURL != "https://captcha.example.com" {
		t.Fatalf("unexpected captcha api base url %s", settings.CaptchaAPIBaseURL)
	}
	if settings.CaptchaType != "ROTATE" {
		t.Fatalf("unexpected captcha type %s", settings.CaptchaType)
	}
}

// 两个历史商业化开关不再由配置控制，始终按启用处理。
// 充值是否赠送由档位表决定；设备等级的 device_limit=0 表示不限设备。
func TestCommercialSwitchesDefaultToEnabled(t *testing.T) {
	db := newSystemSettingTestDB(t)

	detail, err := GetSystemSettingDetailWithDB(db)
	if err != nil {
		t.Fatalf("get detail: %v", err)
	}
	if !detail.RechargePromotionEnabled {
		t.Fatal("充值阶梯赠送兼容字段必须默认开启")
	}
	if !detail.DeviceLimitEnabled {
		t.Fatal("账户设备池上限兼容字段必须默认开启")
	}
	if !GetRechargePromotionEnabledWithDB(db) || !GetDeviceLimitEnabledWithDB(db) {
		t.Fatal("缺记录时两个历史开关也必须按开启处理")
	}

	for _, invalid := range []string{"", "yes", "1", "TRUE ", "enabled"} {
		if err := db.Where("key = ?", RechargePromotionEnabledSettingKey).Delete(&entity.SystemSetting{}).Error; err != nil {
			t.Fatalf("reset promotion switch: %v", err)
		}
		if err := db.Create(&entity.SystemSetting{Key: RechargePromotionEnabledSettingKey, Value: invalid}).Error; err != nil {
			t.Fatalf("seed promotion switch %q: %v", invalid, err)
		}
		if got := GetRechargePromotionEnabledWithDB(db); !got {
			t.Fatalf("legacy value %q must not disable promotion", invalid)
		}
	}

	// 表不存在时不能 panic，也要按开启处理。
	empty := newSystemSettingTestDB(t)
	if err := empty.Migrator().DropTable(&entity.SystemSetting{}); err != nil {
		t.Fatalf("drop settings table: %v", err)
	}
	if !GetRechargePromotionEnabledWithDB(empty) || !GetDeviceLimitEnabledWithDB(empty) {
		t.Fatal("缺表时两个历史开关也必须按开启处理")
	}
}

func TestUpdateSystemSettingDetailWithDBPersistsCommercialSwitches(t *testing.T) {
	db := newSystemSettingTestDB(t)

	on := true
	updated, err := UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{
		RechargePromotionEnabled: &on,
		DeviceLimitEnabled:       &on,
	})
	if err != nil {
		t.Fatalf("enable switches: %v", err)
	}
	if !updated.RechargePromotionEnabled || !updated.DeviceLimitEnabled {
		t.Fatalf("switches not enabled: %+v", updated)
	}
	reloaded, err := GetSystemSettingDetailWithDB(db)
	if err != nil {
		t.Fatalf("reload switches: %v", err)
	}
	if !reloaded.RechargePromotionEnabled || !reloaded.DeviceLimitEnabled {
		t.Fatalf("switches did not persist: %+v", reloaded)
	}

	// 省略字段必须保持现值，不能被旧客户端静默关掉。
	kept, err := UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{SiteName: "旧前端"})
	if err != nil {
		t.Fatalf("update legacy payload: %v", err)
	}
	if !kept.RechargePromotionEnabled || !kept.DeviceLimitEnabled {
		t.Fatalf("省略字段不得改动开关: %+v", kept)
	}

	// 显式 false 也不能关闭，旧客户端提交该字段必须被忽略。
	off := false
	closed, err := UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{RechargePromotionEnabled: &off})
	if err != nil {
		t.Fatalf("legacy disable payload: %v", err)
	}
	if !closed.RechargePromotionEnabled {
		t.Fatal("显式 false 不得关闭充值赠送")
	}
	if !closed.DeviceLimitEnabled {
		t.Fatal("只提交一个历史字段时另一个也必须保持开启")
	}
}

func TestSystemSettingSensitiveWordKeyConfiguredIndependentOfToggle(t *testing.T) {
	db := newSystemSettingTestDB(t)

	off := false
	updated, err := UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{
		UAPIAPIKey:                "uapi-test-valid-key",
		SensitiveWordCheckEnabled: &off,
	})
	if err != nil {
		t.Fatalf("seed uapi key with toggle off: %v", err)
	}
	if updated.SensitiveWordCheckEnabled {
		t.Fatal("expected sensitiveWordCheckEnabled false")
	}
	if updated.SensitiveWordCheckConfigured {
		t.Fatal("expected sensitiveWordCheckConfigured false while toggle is off")
	}
	if !updated.SensitiveWordKeyConfigured {
		t.Fatal("expected sensitiveWordKeyConfigured true whenever a usable uapi- key is stored")
	}

	on := true
	enabledDetail, err := UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{
		SensitiveWordCheckEnabled: &on,
		SubmittedFields:           []string{"sensitiveWordCheckEnabled"},
	})
	if err != nil {
		t.Fatalf("enable sensitive word check: %v", err)
	}
	if !enabledDetail.SensitiveWordCheckConfigured || !enabledDetail.SensitiveWordKeyConfigured {
		t.Fatalf("expected both configured flags true when toggle on + valid key: %+v", enabledDetail)
	}

	cleared, err := UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{
		UAPIAPIKey:      "",
		SubmittedFields: []string{"uapiApiKey"},
	})
	if err != nil {
		t.Fatalf("clear uapi key: %v", err)
	}
	if cleared.SensitiveWordKeyConfigured || cleared.SensitiveWordCheckConfigured {
		t.Fatalf("expected key configured false after clearing uapi key: %+v", cleared)
	}
}

func TestUpdateSystemSettingRejectsMaxLogSizeBelowRetentionFloor(t *testing.T) {
	db := newSystemSettingTestDB(t)

	const oneMiB int64 = 1024 * 1024
	if _, err := UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{
		MaxLogSizeBytes: 100 * oneMiB,
		SubmittedFields: []string{"maxLogSizeBytes"},
	}); !errors.Is(err, ErrInvalidMaxLogSizeBytes) || !errors.Is(err, ErrRuntimeSettings) {
		t.Fatalf("expected ErrInvalidMaxLogSizeBytes/ErrRuntimeSettings for 100MiB, got %v", err)
	}

	updated, err := UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{
		MaxLogSizeBytes: 200 * oneMiB,
		SubmittedFields: []string{"maxLogSizeBytes"},
	})
	if err != nil {
		t.Fatalf("200MiB should succeed, got %v", err)
	}
	if updated.MaxLogSizeBytes != 200*oneMiB {
		t.Fatalf("MaxLogSizeBytes = %d, want %d", updated.MaxLogSizeBytes, 200*oneMiB)
	}

	kept, err := UpdateSystemSettingDetailWithDB(db, UpdateSystemSettingInput{
		SiteName: "keep-log-size",
	})
	if err != nil {
		t.Fatalf("partial update omitting MaxLogSizeBytes should succeed, got %v", err)
	}
	if kept.MaxLogSizeBytes != 200*oneMiB {
		t.Fatalf("omitted MaxLogSizeBytes overwrote stored value: got %d", kept.MaxLogSizeBytes)
	}
}
