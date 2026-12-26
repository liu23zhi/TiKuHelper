package controller

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestSystemSettingsPartialPUT(t *testing.T) {
	db := newBlacklistAdminTestDB(t)
	old := updateSystemSettingDetail
	t.Cleanup(func() { updateSystemSettingDetail = old })
	updateSystemSettingDetail = func(in service.UpdateSystemSettingInput) (service.SystemSettingDetail, error) {
		return service.UpdateSystemSettingDetailWithDB(db, in)
	}
	enabled, attempts := true, 17
	if _, err := updateSystemSettingDetail(service.UpdateSystemSettingInput{
		RegisterEnabled: true, SiteName: "原站名", NewUserBonusAmount: 3.5, SMSLoginEnabled: true,
		WechatLoginEnabled: true, WechatScanLoginEnabled: true, WechatCodeLoginEnabled: true, WechatDefaultLoginMode: "code",
		WechatAPIBearerToken: "local-token", EPayGatewayURL: "https://pay.example.invalid", EPayPartnerID: "local-partner",
		EPayMerchantPrivateKey: "local-merchant", SMSBaoSecret: "local-sms", CaptchaAPIKey: "local-captcha",
		UAPIAPIKey: "local-uapi", MaxAISearchModelCalls: 4, MaxLogSizeBytes: 1 << 29, MinRechargeAmount: 3.25,
		LoginMaxAttempts: &attempts, SensitiveWordCheckEnabled: &enabled, RecordEmptyAnswer: &enabled,
	}); err != nil {
		t.Fatal(err)
	}
	// Compare the entire persistent row, including timestamps, to distinguish
	// untouched fields from a stale read followed by writing the old value back.
	rows := func() map[string]entity.SystemSetting {
		t.Helper()
		var list []entity.SystemSetting
		if err := db.Find(&list).Error; err != nil {
			t.Fatal(err)
		}
		out := make(map[string]entity.SystemSetting, len(list))
		for _, row := range list {
			out[row.Key] = row
		}
		return out
	}
	put := func(body string, want int, allowed ...string) service.SystemSettingDetail {
		t.Helper()
		before := rows()
		w := httptest.NewRecorder()
		ctx, _ := gin.CreateTestContext(w)
		ctx.Set("user", &entity.User{ID: 1, Role: "admin", Status: "enabled"})
		ctx.Request = httptest.NewRequest(http.MethodPut, "/api/system-settings", strings.NewReader(body))
		ctx.Request.Header.Set("Content-Type", "application/json")
		UpdateSystemSetting(ctx)
		if w.Code != want {
			t.Fatalf("PUT %s returned %d, want %d", body, w.Code, want)
		}
		after := rows()
		for _, key := range allowed {
			delete(before, key)
			delete(after, key)
		}
		for key, row := range before {
			if after[key] != row {
				t.Errorf("PUT %s touched omitted key %s", body, key)
			}
		}
		for key := range after {
			if _, ok := before[key]; !ok {
				t.Errorf("PUT %s inserted omitted key %s", body, key)
			}
		}
		var got service.SystemSettingDetail
		if want == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
		}
		return got
	}
	got := put(`{"blacklistEnabled":true,"siteName":"原站名"}`, 200, service.BlacklistEnabledSettingKey, service.SiteNameSettingKey)
	if !got.BlacklistEnabled || !got.RegisterEnabled || got.NewUserBonusAmount != 3.5 || !got.SMSLoginEnabled || !got.WechatLoginEnabled ||
		got.EPayPartnerID != "local-partner" || got.UAPIAPIKey != "local-uapi" || got.LoginMaxAttempts != 17 {
		t.Fatal("mixed update reset unrelated settings")
	}
	got = put(`{"wechatCodeLoginEnabled":false}`, 200, service.WechatCodeLoginEnabledSettingKey)
	if !got.WechatLoginEnabled || !got.WechatScanLoginEnabled || got.WechatCodeLoginEnabled || got.WechatDefaultLoginMode != "scan" {
		t.Fatal("disabled mode left an unavailable default")
	}
	got = put(`{"wechatCodeLoginEnabled":true,"wechatDefaultLoginMode":"code"}`, 200, service.WechatCodeLoginEnabledSettingKey, service.WechatDefaultLoginModeSettingKey)
	if !got.WechatLoginEnabled || !got.WechatScanLoginEnabled || !got.WechatCodeLoginEnabled || got.WechatDefaultLoginMode != "code" {
		t.Fatal("partial WeChat options did not use stored master and scan flags")
	}
	got = put(`{"wechatLoginEnabled":false}`, 200, service.WechatLoginEnabledSettingKey)
	if got.WechatLoginEnabled || got.WechatScanLoginEnabled || got.WechatCodeLoginEnabled {
		t.Fatal("master switch did not disable login")
	}
	got = put(`{"wechatLoginEnabled":true}`, 200, service.WechatLoginEnabledSettingKey)
	if !got.WechatLoginEnabled || !got.WechatScanLoginEnabled || !got.WechatCodeLoginEnabled || got.WechatDefaultLoginMode != "code" {
		t.Fatal("lost stored modes while disabled")
	}

	got = put(`{"EPAYPARTNERID":" new-partner ","smsbaoSecret":"","epayMerchantPrivateKey":"********","captchaApiKey":"__CLEAR__","uapiApiKey":""}`, 200,
		service.EPayPartnerIDSettingKey, service.CaptchaAPIKeySettingKey, service.UAPIAPIKeySettingKey)
	if got.EPayPartnerID != "new-partner" || got.EPayGatewayURL != "https://pay.example.invalid" || got.SMSBaoSecret != "local-sms" ||
		got.EPayMerchantPrivateKey != "local-merchant" || got.WechatAPIBearerToken != "local-token" || got.CaptchaAPIKey != "" || got.UAPIAPIKey != "" {
		t.Fatal("partial secrets update or explicit clear failed")
	}
	got = put(`{"registerEnabled":false,"newUserBonusAmount":0,"siteName":"","reviewRebateMaxClaimsPerUser":0,"deviceIdleRevokeAfterDays":0,"recordEmptyAnswer":false}`, 200,
		service.RegisterEnabledSettingKey, service.NewUserBonusAmountSettingKey, service.SiteNameSettingKey, service.ReviewRebateMaxClaimsPerUserSettingKey,
		service.DeviceIdleRevokeAfterDaysSettingKey, "record_empty_answer")
	if got.RegisterEnabled || got.NewUserBonusAmount != 0 || got.SiteName != service.DefaultSiteName || got.ReviewRebateMaxClaimsPerUser != 0 || got.DeviceIdleRevokeAfterDays != 0 ||
		got.RecordEmptyAnswer || got.MaxAISearchModelCalls != 4 || got.MinRechargeAmount != 3.25 {
		t.Fatal("explicit zero values were ignored or limits changed")
	}

	for _, body := range []string{
		`{"siteName":"a","registerEnabled":null}`,
		`{"siteName":"a","epayPartnerId":null}`,
		`{"siteName":"a","loginMaxAttempts":null}`,
		`{"siteName":"a","siteHosts":[null]}`,
		`{"siteName":"a","trustedProxies":["127.0.0.1",null]}`,
		`{"siteName":"a","sITENaMe":"b"}`,
		`{"siteName":"a","ſiteName":"b"}`,
		`{"siteName":"a","notASetting":false}`,
		`{"siteName":"a","SubmittedFields":["registerEnabled"]}`,
		`{"siteName":"a","maxAIWebReads":-1}`,
	} {
		put(body, 400)
	}
}

// Every public JSON field must reach exactly one stored key. This also
// catches a newly added field that doesn't follow the existing naming rule.
func TestSystemSettingPUTFieldCoverage(t *testing.T) {
	db := newBlacklistAdminTestDB(t).Session(&gorm.Session{Logger: logger.Discard})
	typ := reflect.TypeFor[service.UpdateSystemSettingInput]()
	var prior []entity.SystemSetting
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		name := field.Tag.Get("json")
		if name == "-" {
			continue
		}
		kind := field.Type
		if kind.Kind() == reflect.Pointer {
			kind = kind.Elem()
		}
		var value any
		switch kind.Kind() {
		case reflect.Bool:
			value = true
		case reflect.Int, reflect.Int64:
			value = 2
		case reflect.Float64:
			value = 0.5
		case reflect.Slice:
			value = []string{}
		case reflect.String:
			value = "local-test"
		default:
			t.Fatalf("add sample for %s", name)
		}
		switch name {
		case "blacklistAdminLoginWindowMinutes":
			value = 20
		case "maxLogSizeBytes":
			value = 1 << 28
		case "loginRateLimitExemptIPs":
			value = "192.0.2.1"
		}
		body, err := json.Marshal(map[string]any{name: value})
		if err != nil {
			t.Fatal(err)
		}
		in, ok := decodeSystemSettingUpdate(strings.NewReader(string(body)))
		if !ok {
			t.Fatalf("decoder rejected %s", name)
		}
		if _, err := service.UpdateSystemSettingDetailWithDB(db, in); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var next []entity.SystemSetting
		if err := db.Order("id").Find(&next).Error; err != nil {
			t.Fatal(err)
		}
		if len(next) != len(prior)+1 || !strings.EqualFold(strings.ReplaceAll(next[len(prior)].Key, "_", ""), name) {
			t.Fatalf("%s did not add exactly its own key: %d -> %d rows", name, len(prior), len(next))
		}
		for index, row := range prior {
			if next[index] != row {
				t.Fatalf("%s overwrote %s", name, row.Key)
			}
		}
		prior = next
	}
}

func TestSystemSettingPartialWechatMasterUsesPriorModes(t *testing.T) {
	db := newBlacklistAdminTestDB(t)
	in, ok := decodeSystemSettingUpdate(strings.NewReader(`{"wechatLoginEnabled":true}`))
	if !ok {
		t.Fatal("master switch not decoded")
	}
	detail, err := service.UpdateSystemSettingDetailWithDB(db, in)
	if err != nil || detail.WechatLoginEnabled || detail.WechatScanLoginEnabled || detail.WechatCodeLoginEnabled {
		t.Fatalf("an empty installation cannot enable a missing login mode: %v", err)
	}
	// A legacy enabled master with no scan-mode key means scan login.
	if err := db.Model(&entity.SystemSetting{}).Where(&entity.SystemSetting{Key: service.WechatLoginEnabledSettingKey}).Update("value", "true").Error; err != nil {
		t.Fatal(err)
	}
	detail, err = service.UpdateSystemSettingDetailWithDB(db, in)
	if err != nil || !detail.WechatLoginEnabled || !detail.WechatScanLoginEnabled || detail.WechatCodeLoginEnabled {
		t.Fatalf("prior scanner mode was lost: %v", err)
	}
}
