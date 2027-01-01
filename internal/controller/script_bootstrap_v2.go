package controller

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/logger"
)

const legacyProtocolDisabledMessage = "旧版 HTA / PowerShell 启动方式已停用，请前往控制台「我的脚本」重新生成新版启动命令。"

func writeLegacyProtocolDisabled(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.JSON(http.StatusGone, gin.H{
		"code":    "SCRIPT_LEGACY_PROTOCOL_DISABLED",
		"message": legacyProtocolDisabledMessage,
	})
}

func isScriptProtocolV2(c *gin.Context) bool {
	values := c.Request.Header.Values(service.ScriptProtocolHeader)
	return len(values) == 1 && strings.TrimSpace(values[0]) == service.ScriptProtocolV2
}

// ScriptExchangeBootstrapV2 implements POST /api/script-command/:shortCode/exchange-bootstrap-v2
// for the native TikuBootstrap.exe launcher (Windows 7 RTM–Windows 11).
// Strictly HTTPS-only on public hosts, requires X-Tiku-Script-Protocol: 2,
// consumes a one-time v2 exchange token, optionally records detected CH552 chip
// SN into both the activation ticket and bootstrapB64 (for cross-UAC durability),
// and returns the JSON launch manifest.
func ScriptExchangeBootstrapV2(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
	c.Header("X-Content-Type-Options", "nosniff")
	if !isScriptProtocolV2(c) {
		writeLegacyProtocolDisabled(c)
		return
	}
	if !scriptRequestIsSecure(c) && !service.IsPrivateScriptHost(c.Request.Host) {
		c.JSON(http.StatusForbidden, gin.H{"code": "SCRIPT_LAUNCHER_HTTPS_REQUIRED", "message": "新版启动协议必须通过 HTTPS 通信"})
		return
	}
	token := scriptTokenFromRequest(c)
	if token == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"message": service.ErrScriptTokenRequired.Error()})
		return
	}
	var body struct {
		AuxDeviceSN string `json:"auxDeviceSn"`
	}
	if c.Request.ContentLength > 0 {
		_ = c.ShouldBindJSON(&body)
	}
	auxSN := strings.TrimSpace(body.AuxDeviceSN)
	if auxSN == "" {
		auxSN = strings.TrimSpace(c.GetHeader("X-Aux-Device-SN"))
	}
	if norm, ok := service.NormalizeAuxDeviceSN(auxSN); ok {
		auxSN = norm
	} else {
		auxSN = ""
	}

	db := scriptDB()
	shortCode := strings.TrimSpace(c.Param("shortCode"))
	result, err := service.ExchangeScriptTokenV2WithDB(db, shortCode, token, auxSN)
	if err != nil {
		writeScriptError(c, err, "脚本兑换令牌无效")
		return
	}
	digest, err := hex.DecodeString(result.ExecutableSHA256)
	if err != nil || len(digest) != 32 || !service.ScriptLauncherAddressAllowed(result.LaunchOrigin) || !strings.HasPrefix(result.DownloadURL, "/api/script-command/") {
		c.JSON(http.StatusServiceUnavailable, gin.H{"message": "脚本客户端版本校验信息不可用"})
		return
	}

	settings := make(map[string]any, len(result.Parameters)+4)
	for key, value := range result.Parameters {
		settings[key] = value
	}
	settings["common.settings.tiku-adapter.baseurl"] = result.LaunchOrigin
	settings["common.settings.tiku-adapter.script-activation-token"] = result.ActivationToken
	settings["common.settings.tiku-adapter.script-session-url"] = result.LaunchOrigin + "/api/script-command/" + shortCode + "/activate"
	if auxSN != "" {
		settings["common.settings.tiku-adapter.aux-device-sn"] = auxSN
	}
	applyScriptDeepThinkingDefault(settings)

	var configValues map[string]any
	debugMode := false
	if result.BillingMode != "" {
		delete(settings, "common.settings.tiku-adapter.key")
		settings["common.settings.tiku-adapter.script-notify-on-denied"] = result.NotifyOnDenied
		debugMode = settings["script.ui.debugMode"] == true
		plan, planErr := service.PlanManagedScriptConfig(settings, result.OptionsSchema, result.Capabilities, debugMode)
		if planErr != nil {
			writeScriptError(c, planErr, "脚本配置与客户端版本不兼容")
			return
		}
		for _, warning := range plan.Warnings {
			logger.SysWarn(warning)
		}
		configValues = plan.Config
	} else {
		settings["common.settings.tiku-adapter.key"] = result.ActivationToken
		configValues = map[string]any{
			"settings":                     settings,
			"noDiskWrite":                  true,
			"executionMode":                "delete-suspend",
			"retainData":                   false,
			"logFileEnabled":               false,
			"quiet":                        true,
			"noDiagnose":                   true,
			"noScanCache":                  true,
			"wipeOwnedFilesOnStart":        true,
			"selfDestructOnFullscreenExit": true,
			"selfDestructConfirm":          false,
		}
	}
	configBytes, err := json.Marshal(configValues)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"message": "脚本配置生成失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"protocol":        2,
		"downloadUrl":     strings.TrimRight(result.LaunchOrigin, "/") + result.DownloadURL,
		"activationToken": result.ActivationToken,
		"sha256":          strings.ToLower(result.ExecutableSHA256),
		"bootstrapB64":    base64.StdEncoding.EncodeToString(configBytes),
		"debugMode":       debugMode,
		"managed":         result.BillingMode != "",
		"auxDeviceSn":     auxSN,
	})
}

func PublicDownloadTikuBootstrapManifest(c *gin.Context) {
	cat, err := service.GetBootstrapReleaseCatalogWithDB(scriptDB())
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"message": "启动器发布目录不可用"})
		return
	}
	c.Header("Cache-Control", "public, max-age=300")
	c.Header("X-Content-Type-Options", "nosniff")
	if strings.TrimSpace(cat.ManifestJSON) != "" {
		c.Data(http.StatusOK, "application/json; charset=utf-8", []byte(cat.ManifestJSON))
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"version":     cat.Version,
		"channel":     cat.Channel,
		"minVersion":  cat.MinVersion,
		"publishedAt": cat.PublishedAt,
		"x64":         cat.X64,
		"x86":         cat.X86,
	})
}

func PublicDownloadTikuBootstrapManifestSig(c *gin.Context) {
	cat, err := service.GetBootstrapReleaseCatalogWithDB(scriptDB())
	if err != nil || strings.TrimSpace(cat.ManifestSig) == "" {
		c.Status(http.StatusNotFound)
		return
	}
	c.Header("Cache-Control", "public, max-age=300")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, "text/plain; charset=utf-8", []byte(cat.ManifestSig))
}

func PublicDownloadTikuBootstrapArtifact(c *gin.Context) {
	filePath, err := service.ResolveBootstrapArtifactPath(c.Param("arch"), c.Param("version"), c.Param("filename"))
	if err != nil {
		c.Status(http.StatusNotFound)
		return
	}
	c.Header("Cache-Control", "public, max-age=31536000, immutable")
	c.Header("X-Content-Type-Options", "nosniff")
	c.File(filePath)
}

func AdminGetScriptBootstrapReleases(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}
	cat, err := service.GetBootstrapReleaseCatalogWithDB(scriptDB())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"message": "读取启动器发布目录失败"})
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, cat)
}

func AdminUpdateScriptBootstrapReleases(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}
	var input service.BootstrapReleaseCatalog
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "参数错误"})
		return
	}
	updated, err := service.UpdateBootstrapReleaseCatalogWithDB(scriptDB(), input)
	if err != nil {
		if errors.Is(err, service.ErrBootstrapReleaseInvalid) {
			c.JSON(http.StatusBadRequest, gin.H{"message": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"message": "保存启动器发布目录失败"})
		return
	}
	c.JSON(http.StatusOK, updated)
}

func AdminUploadScriptBootstrapArtifact(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}
	arch := c.PostForm("arch")
	version := c.PostForm("version")
	file, err := c.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "请上传 TikuBootstrap-x64.exe 或 TikuBootstrap-x86.exe"})
		return
	}
	if file.Size <= 0 || file.Size > service.MaxBootstrapArtifactBytes {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"message": "启动器文件过大"})
		return
	}
	f, err := file.Open()
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "读取文件失败"})
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, service.MaxBootstrapArtifactBytes+1))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "读取文件失败"})
		return
	}
	updated, err := service.SaveBootstrapArtifactWithDB(scriptDB(), arch, version, file.Filename, data)
	if err != nil {
		if errors.Is(err, service.ErrBootstrapArtifactInvalid) || errors.Is(err, service.ErrBootstrapReleaseInvalid) {
			c.JSON(http.StatusBadRequest, gin.H{"message": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"message": "保存启动器文件失败"})
		return
	}
	c.JSON(http.StatusOK, updated)
}
