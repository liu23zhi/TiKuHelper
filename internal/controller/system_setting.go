package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/proxysource"
	"github.com/itihey/tikuAdapter/internal/registry"
	"github.com/itihey/tikuAdapter/internal/registry/dbqueue"
	"github.com/itihey/tikuAdapter/internal/registry/manager"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/logger"
)

var loadSystemSettingDetail = func() (service.SystemSettingDetail, error) {
	return service.GetSystemSettingDetailWithDB(withDatabasePriority(manager.GetManager().GetDB(), context.Background(), dbqueue.PriorityLow))
}

var loadPublicAuthSettings = func() (service.PublicAuthSettings, error) {
	return service.GetPublicAuthSettingsWithDB(withDatabasePriority(manager.GetManager().GetDB(), context.Background(), dbqueue.PriorityLow))
}

var updateSystemSettingDetail = func(input service.UpdateSystemSettingInput) (service.SystemSettingDetail, error) {
	return service.UpdateSystemSettingDetailWithDB(manager.GetManager().GetDB(), input)
}

func SystemSettingDetail(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}
	// Proxy propagation is asynchronous. Polling must not read or return the
	// full settings form (including unrelated payment and service secrets).
	if c.Query("view") == "trusted-proxies-status" {
		c.Header("Cache-Control", "no-store")
		mg := manager.GetManager()
		if mg == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"message": "暂时无法核对代理状态"})
			return
		}
		db := withDatabasePriority(mg.GetDB(), databaseRequestContext(c), dbqueue.PriorityLow)
		proxies, err := proxysource.Load(db)
		if err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"message": "暂时无法核对代理状态"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"trustedProxies": proxies, "trustedProxiesStatus": proxysource.Status(proxies)})
		return
	}
	detail, err := loadSystemSettingDetail()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"message": "获取系统设置失败",
		})
		return
	}

	c.JSON(http.StatusOK, service.RedactSystemSettingDetail(detail))
}

func PublicRegisterStatus(c *gin.Context) {
	publicRegisterStatus(c, false)
}

// PublicRegistrationBrowserStatus is only fetched by the registration form.
// Ordinary page/login status reads do not receive an identifier.
func PublicRegistrationBrowserStatus(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	publicRegisterStatus(c, true)
}

func publicRegisterStatus(c *gin.Context, registrationForm bool) {
	settings, err := loadPublicAuthSettings()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"message": "获取注册状态失败",
		})
		return
	}

	if registrationForm && settings.RegisterEnabled {
		ensureRegistrationBrowser(c, time.Now())
	}
	c.JSON(http.StatusOK, settings)
}

// decodeSystemSettingUpdate 先按实际表单类型验证，再记录本次提交的原始字段。
// 不能从解码后的零值推测字段是否缺省，完整表单也可以显式提交 false、0 和空串。
func decodeSystemSettingUpdate(body io.Reader) (service.UpdateSystemSettingInput, bool) {
	var input service.UpdateSystemSettingInput
	var raw bytes.Buffer
	decoder := json.NewDecoder(io.TeeReader(body, &raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(&struct{}{}) != io.EOF {
		return input, false
	}

	// encoding/json 接受不区分大小写的字段名，重复的键还会覆盖前值。
	// 逐个检查顶层键以拒绝歧义，避免把畸形请求当成整份表单保存。
	fields := json.NewDecoder(&raw)
	if token, err := fields.Token(); err != nil || token != json.Delim('{') {
		return input, false
	}
	for fields.More() {
		token, err := fields.Token()
		key, ok := token.(string)
		if err != nil || !ok {
			return input, false
		}
		for _, seen := range input.SubmittedFields {
			if strings.EqualFold(seen, key) {
				return input, false
			}
		}
		var value json.RawMessage
		if fields.Decode(&value) != nil || bytes.Equal(value, []byte("null")) {
			return input, false
		}
		// JSON null inside []string decodes to "", which could silently clear
		// reserved hosts or trusted proxies. Explicit [] still clears a list.
		if value[0] == '[' {
			var entries []*string
			if json.Unmarshal(value, &entries) != nil || slices.Contains(entries, nil) {
				return input, false
			}
		}
		input.SubmittedFields = append(input.SubmittedFields, key)
	}
	input.BlacklistOnly = len(input.SubmittedFields) == 1 && input.BlacklistEnabled != nil
	return input, len(input.SubmittedFields) != 0
}

func UpdateSystemSetting(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}
	input, ok := decodeSystemSettingUpdate(c.Request.Body)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"message": "参数错误"})
		return
	}

	detail, err := updateSystemSettingDetail(input)
	if err != nil {
		status := http.StatusInternalServerError
		message := "更新系统设置失败"
		if errors.Is(err, service.ErrRuntimeSettings) || errors.Is(err, service.ErrInvalidMinRechargeAmount) || errors.Is(err, service.ErrInvalidAISearchCount) || errors.Is(err, service.ErrInvalidDeviceIdleRevokeDays) {
			status = http.StatusBadRequest
			message = err.Error()
		}
		c.JSON(status, gin.H{"message": message})
		return
	}
	if input.MaxLogSizeBytes > 0 {
		if err := logger.SetMaxTotalLogBytes(detail.MaxLogSizeBytes); err != nil {
			logger.SysWarn("应用新的日志大小设置失败：" + err.Error())
		}
	}
	if !input.BlacklistOnly {
		// UAPI 密钥控制 AI 联网搜索能力；设置变化后不能继续复用旧的无搜索答案。
		invalidateSearchResultCaches("update_system_settings")
	}
	// 黑名单开关/规则改动必须立即生效（46-*.md §4「管理员增删改 → 立即失效并重载」）。
	// 刷新失败不影响保存结果：旧快照仍然生效，不会出现「规则整批失效」的窗口。
	if mgr := manager.GetManager(); input.BlacklistEnabled != nil && mgr != nil {
		if err := service.ReloadDefaultBlacklistCache(mgr.GetDB()); err != nil {
			logger.SysWarn("重载黑名单缓存失败（沿用旧快照，规则未失效）：" + err.Error())
		}
	}

	c.JSON(http.StatusOK, service.RedactSystemSettingDetail(detail))
}

func SiteHostConflicts(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}
	var req struct {
		SiteHosts []string `json:"siteHosts"`
	}
	if c.ShouldBindJSON(&req) != nil {
		c.JSON(400, gin.H{"message": "参数错误"})
		return
	}
	n, err := service.CountSiteConflicts(manager.GetManager().GetDB(), req.SiteHosts)
	if err != nil {
		c.JSON(400, gin.H{"message": "无法检查保留站点，请确认填写的是精确主机名或 IP"})
		return
	}
	c.JSON(200, gin.H{"count": n})
}

func RotateJWTSecret(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireAdmin(c) {
		return
	}
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	if err := registry.RotateJWT(manager.GetManager().GetDB()); err != nil {
		logger.SysWarn("管理员更换 JWT 密钥失败")
		c.JSON(500, gin.H{"message": "更换失败，原登录密钥仍然有效"})
		return
	}
	clearAuthCookie(c)
	recordAccountAudit(c, &operator, "system", 0, "管理员更换 JWT 签名密钥", map[string]any{"status": "success"})
	c.JSON(200, gin.H{"message": "密钥已更换，请重新登录"})
}
