package controller

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

func TestScriptSaveReturnsActionableErrorsWithoutBackendDetails(t *testing.T) {
	db := newSearchControllerTestDB(t)
	if err := db.AutoMigrate(&entity.ScriptEscrow{}, &entity.ScriptEscrowEntry{}, &entity.ScriptActivationEntitlement{}, &entity.ScriptActivationRecord{}); err != nil {
		t.Fatal(err)
	}
	user := seedControllerUser(t, db, 0, "script-save-owner", "user")
	if err := db.Model(&user).Updates(map[string]any{"phone": "13800000000", "wechat_id": "script-save-fixture"}).Error; err != nil {
		t.Fatal(err)
	}
	admin := seedControllerUser(t, db, 0, "script-save-uploader", "admin")
	version, err := service.UploadScriptVersionWithDB(db, admin, "fixture", "fixture.exe", []byte("MZfixture"), true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.UpdateScriptDomainSettingsWithDB(db, service.ScriptDomainSettings{DeniedDomains: []string{"*.internal.example.test"}}); err != nil {
		t.Fatal(err)
	}
	// This row only reaches validation branches; failures below must not mutate it.
	existing := entity.UserScript{UserID: user.ID, VersionID: version.ID, ShortCode: "0011223344556677", Name: "original", BillingMode: entity.ScriptBillingModeEscrow}
	if err := db.Create(&existing).Error; err != nil {
		t.Fatal(err)
	}
	prev := scriptDB
	scriptDB = func() *gorm.DB { return db }
	t.Cleanup(func() { scriptDB = prev })
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("user", &user) })
	router.POST("/api/scripts", CreateScript)
	router.PUT("/api/scripts/:id", UpdateScript)
	agreement := scriptAgreementFixture(t, db)
	post := func(suffix string) string {
		return fmt.Sprintf(`{"name":"fixture","versionId":%d%s}`, version.ID, suffix+agreement)
	}
	editPath := fmt.Sprintf("/api/scripts/%d", existing.ID)
	tooLong := strings.Repeat("题", 129)
	const privateDetail = "SELECT backend_token FROM private_fixture"
	var queryError error
	if err := db.Callback().Query().Before("gorm:query").Register("test:script_save_query", func(tx *gorm.DB) {
		if queryError != nil && tx.Statement.Table == entity.TableNameScriptVersion {
			tx.AddError(queryError)
		}
	}); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, method, url, body string
		fault                   error
		status                  int
		code, message           string
	}{
		{"missing current release", http.MethodPost, "https://console.example.test/api/scripts", `{"name":"fixture"}`,
			gorm.ErrRecordNotFound, http.StatusNotFound, "SCRIPT_VERSION_UNAVAILABLE", "当前 EXE 版本不可用，请联系管理员。"},
		{"denied domain hides rule", http.MethodPost, "https://hidden.internal.example.test/api/scripts", post(""),
			nil, http.StatusBadRequest, "SCRIPT_DOMAIN_UNAVAILABLE", "脚本域名不可用，请刷新后重新选择，或联系管理员。"},
		{"HTTPS required", http.MethodPost, "http://console.example.test/api/scripts", post(""),
			nil, http.StatusBadRequest, "SCRIPT_LAUNCHER_HTTPS_REQUIRED", "当前站点无法生成 HTTPS 脚本地址，请通过 HTTPS 打开控制台后重试"},
		{"wallet", http.MethodPost, "https://console.example.test/api/scripts", post(""),
			nil, http.StatusPaymentRequired, "SCRIPT_ESCROW_INSUFFICIENT", "可用余额不足以创建脚本，请充值后重试。"},
		{"activation", http.MethodPost, "https://console.example.test/api/scripts", post(`,"billingMode":"activation_code","entitlementId":999999`),
			nil, http.StatusConflict, "SCRIPT_ACTIVATION_UNAVAILABLE", "脚本创建资格已使用或不可用，请重新获取。"},
		{"bad JSON", http.MethodPost, "https://console.example.test/api/scripts", `{"versionId":"private-input"}`,
			nil, http.StatusBadRequest, "SCRIPT_INVALID_INPUT", "脚本参数有误，请检查表单。"},
		{"name length create", http.MethodPost, "https://console.example.test/api/scripts", fmt.Sprintf(`{"name":%q,"versionId":%d}`, tooLong, version.ID),
			nil, http.StatusBadRequest, "SCRIPT_NAME_TOO_LONG", "脚本名称最多 128 个字符。"},
		{"name length update", http.MethodPut, editPath, fmt.Sprintf(`{"name":%q}`, tooLong),
			nil, http.StatusBadRequest, "SCRIPT_NAME_TOO_LONG", "脚本名称最多 128 个字符。"},
		{"update bad duration", http.MethodPut, editPath, `{"runDurationMinutes":151}`,
			nil, http.StatusBadRequest, "SCRIPT_DURATION_INVALID", "令牌有效期须为 1 至 150 分钟。"},
		{"update missing", http.MethodPut, "/api/scripts/999999", `{}`,
			nil, http.StatusNotFound, "SCRIPT_NOT_FOUND", "脚本不存在或已不可用，请刷新列表。"},
		{"unrecognized database error", http.MethodPost, "https://console.example.test/api/scripts", post(""),
			errors.New(privateDetail), http.StatusInternalServerError, "SCRIPT_SAVE_FAILED", "暂时无法保存脚本，请刷新列表核对后重试。"},
		{"recognized wrapped error hides detail", http.MethodPost, "https://console.example.test/api/scripts", post(""),
			fmt.Errorf("%s: %w", privateDetail, service.ErrScriptNativeVersionRequired), http.StatusBadRequest, "SCRIPT_NATIVE_VERSION_REQUIRED", "当前 EXE 版本不支持此脚本，请联系管理员更新。"},
		{"unavailable escrow policy hides detail", http.MethodPost, "https://console.example.test/api/scripts", post(""),
			fmt.Errorf("%s: %w", privateDetail, service.ErrScriptEscrowInvalid), http.StatusBadRequest, "SCRIPT_ESCROW_POLICY_UNAVAILABLE", "当前暂不能使用冻结金，请稍后重试或联系管理员。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			queryError = tc.fault
			req := httptest.NewRequest(tc.method, tc.url, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			res := httptest.NewRecorder()
			router.ServeHTTP(res, req)
			var payload map[string]string
			if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
				t.Fatalf("invalid JSON error response: %v", err)
			}
			if res.Code != tc.status || len(payload) != 2 || payload["code"] != tc.code || payload["message"] != tc.message {
				t.Fatalf("got (%d, %s), want (%d, %s, %s)", res.Code, res.Body.String(), tc.status, tc.code, tc.message)
			}
		})
	}
	var found entity.UserScript
	if err := db.First(&found, existing.ID).Error; err != nil || found.Name != existing.Name || found.RunDurationMinutes != 0 {
		t.Fatalf("failing edits mutated the script: %v", err)
	}
	var count int64
	if err := db.Model(&entity.UserScript{}).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("failing creates did not fully roll back: count=%d err=%v", count, err)
	}
}
