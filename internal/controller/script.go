package controller

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry/dbqueue"
	"github.com/itihey/tikuAdapter/internal/registry/manager"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"gorm.io/gorm"
)

var scriptDB = func() *gorm.DB {
	currentManager := manager.GetManager()
	if currentManager == nil {
		return nil
	}
	return currentManager.GetDB()
}

const scriptProxyHTTPSKey = "script_proxy_https"

// ScriptProxyHTTPS recognizes the scheme only from explicitly trusted peers.
func ScriptProxyHTTPS(proxies []string) gin.HandlerFunc {
	var trusted []netip.Prefix
	for _, proxy := range proxies {
		if ip, err := netip.ParseAddr(proxy); err == nil {
			ip = ip.Unmap()
			trusted = append(trusted, netip.PrefixFrom(ip, ip.BitLen()))
		} else if network, err := netip.ParsePrefix(proxy); err == nil && network.Bits() > 0 {
			trusted = append(trusted, network)
		}
	}
	return func(c *gin.Context) {
		if len(c.Request.Header.Values("X-Forwarded-Proto")) == 1 && strings.EqualFold(strings.TrimSpace(c.GetHeader("X-Forwarded-Proto")), "https") {
			peer := agreementPeer(c.Request.RemoteAddr)
			for _, network := range trusted {
				if network.Contains(peer) {
					c.Set(scriptProxyHTTPSKey, true)
					break
				}
			}
		}
		c.Next()
	}
}

func ScriptVersionList(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	var items any
	var err error
	if isAdminUser(&operator) {
		items, err = service.ListScriptVersionUploadsWithDB(scriptDB())
	} else {
		items, err = service.ListScriptVersionsWithDB(scriptDB())
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"message": "获取脚本版本失败"})
		return
	}
	c.JSON(http.StatusOK, items)
}

func HideScriptVersionUploads(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}
	operator, _ := currentOperator(c)
	var releaseID *int32
	if value := c.Param("id"); value != "" {
		id, err := strconv.ParseInt(value, 10, 32)
		if err != nil || id <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"message": "上传记录参数错误"})
			return
		}
		parsed := int32(id)
		releaseID = &parsed
	}
	if err := service.HideScriptVersionUploadsWithDB(scriptDB(), operator, releaseID); err != nil {
		writeScriptError(c, err, "删除上传记录失败")
		return
	}
	c.Status(http.StatusNoContent)
}

func ScriptDomainSettings(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}
	settings, err := service.GetScriptDomainSettingsWithDB(scriptDB())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"message": "获取脚本域名设置失败"})
		return
	}
	settings.ReservedSiteHosts, err = service.SiteHostsWithDB(scriptDB())
	if err != nil {
		c.JSON(500, gin.H{"message": "保留站点读取失败"})
		return
	}
	c.JSON(http.StatusOK, settings)
}

func UpdateScriptDomainSettings(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}
	var input service.ScriptDomainSettings
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "参数错误"})
		return
	}
	settings, err := service.UpdateScriptDomainSettingsWithDB(scriptDB(), input)
	if err != nil {
		if errors.Is(err, service.ErrScriptDomainSettingsConflict) {
			c.JSON(http.StatusConflict, gin.H{"message": err.Error()})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"message": err.Error()})
		return
	}
	settings.ReservedSiteHosts, err = service.SiteHostsWithDB(scriptDB())
	if err != nil {
		c.JSON(500, gin.H{"message": "保留站点读取失败"})
		return
	}
	c.JSON(http.StatusOK, settings)
}

// ScriptDomainFormats 返回用户侧可选的域名格式模板（诉求 ⑤）。
//
// 为什么必须有这个端点：用户「只能选择」管理员配置的格式，所以用户必须先能读到
// 这份列表；但它**不能**复用 /script-domain-settings，那个端点带 RequireAdmin。
//
// 响应形状按 UI 拼装需要设计：
//
//	{ "formats": [ { "raw": "*.a.com", "host": "a.com", "kind": "wildcard", "slot": "prefix" } ] }
//
// slot=prefix ⇒ 界面渲染 `[输入框].a.com`；slot=suffix ⇒ 渲染 `a.com/[输入框]`。
// 把 slot 显式给出来而不是让前端按 kind 自己推，是因为「输入框在哪一侧」是
// 语义的一部分（见 BuildScriptDomainFromFormat 的注释）；两处各推一次必然漂移。
func ScriptDomainFormats(c *gin.Context) {
	if _, ok := currentOperator(c); !ok {
		return
	}
	settings, err := service.GetScriptDomainSettingsWithDB(scriptDB())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"message": "获取脚本域名格式失败"})
		return
	}
	fallback := settings.ShortFallbackAllowed(c.Request.Host)
	settings.Domains = settings.AllowedShortDomains()
	formats := settings.Formats()
	type formatView struct {
		Raw  string `json:"raw"`
		Host string `json:"host"`
		Kind string `json:"kind"`
		Slot string `json:"slot"`
		// Pattern 是给用户看的直观示例（`*.a.com` / `a.com/*`），
		// 与 raw 相同，但保留独立字段便于将来加说明文案而不动 raw。
		Pattern string `json:"pattern"`
	}
	views := make([]formatView, 0, len(formats))
	for _, format := range formats {
		slot := "suffix"
		if format.SlotIsPrefix() {
			slot = "prefix"
		}
		views = append(views, formatView{Raw: format.Raw, Host: format.Host, Kind: format.Kind, Slot: slot, Pattern: format.Raw})
	}
	c.JSON(http.StatusOK, gin.H{
		"formats": views, "allowCurrentHostFallback": fallback,
		"reservedPrefixes":      service.ScriptReservedPrefixes(),
		"allowFullNeverExpire":  settings.AllowFullNeverExpire,
		"allowShortNeverExpire": settings.AllowShortNeverExpire,
		"allowHtaHttp":          settings.AllowHTAHTTP,
	})
}

func UploadScriptVersion(c *gin.Context) {
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	version, hasVersion := c.GetPostForm("version")
	if !hasVersion {
		version = c.PostForm("versionName")
	}
	file, err := c.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "请上传 EXE 文件"})
		return
	}
	if file.Size <= 1 || file.Size > service.ScriptVersionMaxBytes {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"message": "EXE 文件大小超出限制"})
		return
	}
	if !strings.EqualFold(filepathExtForScript(file.Filename), ".exe") {
		c.JSON(http.StatusBadRequest, gin.H{"message": "只允许上传 EXE 文件"})
		return
	}
	opened, err := file.Open()
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "读取 EXE 文件失败"})
		return
	}
	defer opened.Close()
	data, err := io.ReadAll(io.LimitReader(opened, service.ScriptVersionMaxBytes+1))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "读取 EXE 文件失败"})
		return
	}
	created, err := service.UploadScriptVersionWithDB(scriptDB(), operator, version, file.Filename, data,
		c.PostForm("nativeLeaseProtocol") == "true")
	if err != nil {
		writeScriptError(c, err, "上传脚本版本失败")
		return
	}
	c.JSON(http.StatusOK, created)
}

func ScriptList(c *gin.Context) {
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	all := strings.EqualFold(strings.TrimSpace(c.Query("scope")), "all")
	page, pageSize, paginated, err := parseConsoleListPage(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": service.ErrConsoleListPage.Error()})
		return
	}
	c.Header("Cache-Control", "no-store")
	db := withDatabasePriority(scriptDB(), databaseRequestContext(c), dbqueue.PriorityLow)
	if paginated {
		result, err := service.ListUserScriptPageWithDB(db, operator, all, page, pageSize)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"message": "获取脚本失败"})
			return
		}
		c.JSON(http.StatusOK, result)
		return
	}
	items, err := service.ListUserScriptsWithDB(db, operator, all)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"message": "获取脚本失败"})
		return
	}
	if items == nil {
		items = []service.ScriptListItem{}
	}
	c.JSON(http.StatusOK, items)
}

func ScriptSummary(c *gin.Context) {
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	all := strings.EqualFold(strings.TrimSpace(c.Query("scope")), "all")
	db := withDatabasePriority(scriptDB(), databaseRequestContext(c), dbqueue.PriorityLow)
	summary, err := service.GetUserScriptListSummaryWithDB(db, operator, all)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"message": "获取脚本统计失败"})
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, summary)
}

func CreateScript(c *gin.Context) {
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	var input service.CreateUserScriptInput
	if err := c.ShouldBindJSON(&input); err != nil {
		writeScriptSaveError(c, errScriptSaveInputInvalid)
		return
	}
	input.IdempotencyKey = c.GetHeader("Idempotency-Key")
	input.UseCurrentRelease = true
	input.LauncherOrigin = &service.ScriptLauncherOrigin{Host: c.Request.Host, HTTPS: c.Request.TLS != nil || c.GetBool(scriptProxyHTTPSKey)}
	if input.BillingMode == "" {
		input.BillingMode = entity.ScriptBillingModeEscrow
	}
	// 诉求 ②：「脚本管理」是管理员视图，不校验被管理账号的手机/微信绑定。
	//
	// ⚠️ 判据必须是**调用者角色 + 入口**，不能是请求体里的任何字段：
	// SkipOwnerBindingCheck 带 json:"-" 所以客户端塞不进来，这里只按服务端
	// 已认证的身份置真。走「我的脚本」（scope=self 或非管理员）时保持原门槛。
	if isAdminUser(&operator) && strings.EqualFold(strings.TrimSpace(c.Query("scope")), "all") {
		input.SkipOwnerBindingCheck = true
	}
	// 管理员手动跳过绑定门槛（2026-11-17 用户需求）。
	//
	// 用户原话：「请添加一个按钮，在我的脚本里面，该按钮为仅管理员可见，
	// 用于跳过这一限制」。上面那条 scope=all 只覆盖「管理别人脚本」的场景，
	// 管理员在「我的脚本」里建自己的脚本仍会被拦 —— 这条补上手动开关。
	//
	// ⚠️ 两条硬约束，缺一条就是安全缺陷：
	//  1. **必须再过一次 isAdminUser**。请求体字段是客户端可控的，
	//     不校验角色等于「任何人都能传 true 自己解禁」。
	//  2. **只在上面那条未置真时才需要**，写成独立 if 更清晰：
	//     即便 scope=all 分支将来被改动，这里仍然按角色把关。
	// 前端把按钮渲染成「仅管理员可见」只是可用性；真正拦人的是这里。
	if !input.SkipOwnerBindingCheck && isAdminUser(&operator) && input.RequestSkipBindingCheck {
		input.SkipOwnerBindingCheck = true
	}
	item, err := service.CreateUserScriptWithDB(scriptDB(), operator, input)
	if err != nil {
		writeScriptSaveError(c, err)
		return
	}
	c.JSON(http.StatusOK, item)
}

func DeleteScript(c *gin.Context) {
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 32)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"message": "脚本参数错误"})
		return
	}
	var confirmedSessionID int64
	if value, supplied := c.GetQuery("confirmActiveSessionId"); supplied {
		confirmedSessionID, err = strconv.ParseInt(value, 10, 64)
		if err != nil || confirmedSessionID <= 0 || strconv.FormatInt(confirmedSessionID, 10) != value {
			c.JSON(http.StatusBadRequest, gin.H{"message": "客户端确认参数错误"})
			return
		}
	}
	result, err := service.CloseUserScriptWithDB(scriptDB(), operator, int32(id), confirmedSessionID)
	if errors.Is(err, service.ErrScriptActiveCloseConfirmationRequired) {
		c.JSON(http.StatusConflict, gin.H{
			"code":               "SCRIPT_ACTIVE_LEASE_CONFIRM_REQUIRED",
			"message":            "原生客户端正在使用此脚本，需要再次确认关闭",
			"activeRunSessionId": strconv.FormatInt(result.ActiveRunSessionID, 10),
		})
		return
	}
	if err != nil {
		writeScriptError(c, err, "删除脚本失败")
		return
	}
	if result.Status == service.ScriptCloseStatusSettling {
		message := "Key 已吊销，正在等待在途请求结清"
		if result.NeedsReconciliation {
			message = "Key 已吊销，冻结金暂未释放，需人工核对结算记录"
		} else if result.EscrowSettlementState == entity.EscrowWorkRetry {
			message = "Key 已吊销，系统将自动重试结算"
		}
		c.JSON(http.StatusAccepted, gin.H{"state": "settling", "message": message,
			"needsReconciliation": result.NeedsReconciliation, "escrowSettlementState": result.EscrowSettlementState})
		return
	}
	c.JSON(http.StatusOK, gin.H{"state": "closed", "message": "脚本已关闭", "refundedMicros": result.RefundedMicros})
}

// DestroyScriptClients 下发「销毁使用该脚本 URL 激活的所有客户端」指令
// （2026-12-06 用户需求）。行内权限口径与删除脚本一致：所有者本人或管理员。
func DestroyScriptClients(c *gin.Context) {
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	if hasScriptDestructQuery(c.Request) || hasScriptDestructBody(c.Request) {
		c.JSON(http.StatusBadRequest, gin.H{"message": "单脚本请求不接受查询参数或请求体"})
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 32)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"message": "脚本参数错误"})
		return
	}
	result, err := service.RequestScriptClientDestructionWithDB(scriptDB(), operator, int32(id), entity.ScriptDestructScopeScript)
	if err != nil {
		writeScriptError(c, err, "下发客户端销毁指令失败")
		return
	}
	c.JSON(http.StatusOK, scriptDestructResponse(result))
}

// DestroyAllScriptClients 一键销毁：scope=account 销毁当前账号脚本的客户端
// （「我的脚本」页），scope=all 销毁全站脚本的客户端（「脚本管理」页，仅管理员）。
//
// ⚠️ 范围必须显式给出：这是删别人机器上痕迹的操作，空请求体默认成
// 「全站」是不可接受的意外爆炸半径。
func DestroyAllScriptClients(c *gin.Context) {
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	scope, ok := readScriptDestructScope(c.Request)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"message": "销毁范围参数错误"})
		return
	}
	if scope != entity.ScriptDestructScopeAccount && scope != entity.ScriptDestructScopeAll {
		c.JSON(http.StatusBadRequest, gin.H{"message": "销毁范围必须是 account 或 all"})
		return
	}
	result, err := service.RequestScriptClientDestructionWithDB(scriptDB(), operator, 0, scope)
	if err != nil {
		writeScriptError(c, err, "下发客户端销毁指令失败")
		return
	}
	c.JSON(http.StatusOK, scriptDestructResponse(result))
}

// scriptDestructResponse 统一销毁回执文案：
// 服务端只下发指令，删除发生在客户端下一次心跳 —— 文案不得承诺「已删除」。
func scriptDestructResponse(result service.ScriptDestructResult) gin.H {
	payload := gin.H{
		"scope":         result.Scope,
		"destroyed":     result.Destroyed,
		"pending":       result.Pending,
		"clearedTokens": result.ClearedTokens,
	}
	switch {
	case result.Destroyed > 0 && result.ClearedTokens > 0:
		payload["message"] = fmt.Sprintf("已向 %d 个在线客户端发出自毁指令，并清理 %d 个未使用的启动令牌，等待客户端处理；执行结果以客户端实际状态为准。", result.Destroyed, result.ClearedTokens)
	case result.Destroyed > 0:
		payload["message"] = fmt.Sprintf("已向 %d 个在线客户端发出自毁指令，等待客户端处理；执行结果以客户端实际状态为准。", result.Destroyed)
	case result.ClearedTokens > 0 && result.Pending > 0:
		payload["message"] = fmt.Sprintf("已清理 %d 个未使用的启动令牌；另有 %d 个客户端待处理本次自毁指令，不重复下达。", result.ClearedTokens, result.Pending)
	case result.ClearedTokens > 0:
		payload["message"] = fmt.Sprintf("当前没有在线客户端，已清理 %d 个未使用的启动令牌，现在可以重新启动。", result.ClearedTokens)
	case result.Pending > 0:
		payload["message"] = fmt.Sprintf("已有 %d 个客户端待处理本次自毁指令，不重复下达。", result.Pending)
	default:
		payload["message"] = "当前没有需要销毁的在线客户端。"
	}
	return payload
}

func UpdateScript(c *gin.Context) {
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 32)
	if err != nil || id <= 0 {
		writeScriptSaveError(c, errScriptSaveInputInvalid)
		return
	}
	var input service.UpdateUserScriptInput
	if err := c.ShouldBindJSON(&input); err != nil {
		writeScriptSaveError(c, errScriptSaveInputInvalid)
		return
	}
	if input.Renewal != nil {
		input.IdempotencyKey = c.GetHeader("Idempotency-Key")
		input.SkipOwnerBindingCheck = isAdminUser(&operator) && (input.RequestSkipBindingCheck || strings.EqualFold(strings.TrimSpace(c.Query("scope")), "all"))
	}
	item, err := service.UpdateUserScriptWithDB(scriptDB(), operator, int32(id), input)
	if err != nil {
		writeScriptSaveError(c, err)
		return
	}
	c.JSON(http.StatusOK, item)
}

func IssueScriptExchangeToken(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 32)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"message": "脚本参数错误"})
		return
	}
	ttl := service.ScriptExchangeTokenTTL
	if raw := strings.TrimSpace(c.Query("ttl")); raw != "" {
		if seconds, parseErr := strconv.Atoi(raw); parseErr == nil {
			ttl = time.Duration(seconds) * time.Second
		}
	}
	grant, err := service.IssueScriptExchangeTokenWithDB(scriptDB(), operator, int32(id), ttl)
	if err != nil {
		writeScriptError(c, err, "生成脚本兑换令牌失败")
		return
	}
	c.JSON(http.StatusOK, grant)
}

func ConfigureScriptShortAuthorization(c *gin.Context) {
	configureScriptAuthorization(c, false)
}

func ConfigureScriptLauncherAuthorization(c *gin.Context) {
	configureScriptAuthorization(c, true)
}

func configureScriptAuthorization(c *gin.Context, full bool) {
	c.Header("Cache-Control", "no-store")
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 32)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"message": "脚本参数错误"})
		return
	}
	var input service.ConfigureScriptShortAuthorizationInput
	if c.ShouldBindJSON(&input) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "参数错误"})
		return
	}
	var result service.ScriptShortAuthorizationView
	if full {
		if input.RemainingUses != nil || input.Unlimited != nil || input.PreserveSchedule || input.ExpectedUsedCount != nil {
			c.JSON(http.StatusBadRequest, gin.H{"message": "剩余次数仅用于短命令授权"})
			return
		}
		result, err = service.ConfigureScriptLauncherAuthorizationWithDB(scriptDB(), operator, int32(id), input)
	} else {
		input.RequestHost = c.Request.Host
		input.RequestHTTPS = c.Request.TLS != nil || c.GetBool(scriptProxyHTTPSKey)
		result, err = service.ConfigureScriptShortAuthorizationWithDB(scriptDB(), operator, int32(id), input)
	}
	if err != nil {
		writeScriptError(c, err, "命令授权未完成")
		return
	}
	c.JSON(http.StatusOK, result)
}

func ExchangeScriptToken(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	token := strings.TrimSpace(c.GetHeader("X-Script-Token"))
	if token == "" {
		token = strings.TrimSpace(c.GetHeader("Authorization"))
		token = strings.TrimSpace(strings.TrimPrefix(token, "Bearer "))
	}
	if token == "" {
		var body struct {
			Token string `json:"token"`
		}
		if c.ShouldBindJSON(&body) == nil {
			token = strings.TrimSpace(body.Token)
		}
	}
	result, err := service.ExchangeScriptTokenWithDB(scriptDB(), c.Param("shortCode"), token)
	if err != nil {
		writeScriptError(c, err, "脚本兑换令牌无效")
		return
	}
	c.JSON(http.StatusOK, result)
}

// ActivateScriptRunSession exchanges the short-lived launcher ticket for a
// 150-minute session bound to the executable's generated identity code.
func ActivateScriptRunSession(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	activationToken := strings.TrimSpace(c.GetHeader("X-Script-Activation"))
	if activationToken == "" {
		activationToken = strings.TrimSpace(c.GetHeader("X-Script-Token"))
	}
	identity := strings.TrimSpace(c.GetHeader("X-Script-Identity"))
	durationMinutes := 0
	if activationToken == "" || identity == "" || c.Request.ContentLength > 0 {
		var body struct {
			ActivationToken string `json:"activationToken"`
			Identity        string `json:"identity"`
			DurationMinutes int    `json:"durationMinutes"`
		}
		if c.ShouldBindJSON(&body) == nil {
			durationMinutes = body.DurationMinutes
			if activationToken == "" {
				activationToken = strings.TrimSpace(body.ActivationToken)
			}
			if identity == "" {
				identity = strings.TrimSpace(body.Identity)
			}
		}
	}
	preflight := c.Query("preflight") == "1"
	if preflight {
		err := service.PreflightLeasedScriptRunSessionWithDB(scriptDB(), c.Param("shortCode"), activationToken, identity, c.ClientIP(), durationMinutes)
		if err != nil {
			writeScriptError(c, err, "脚本预检失败")
			return
		}
		c.Status(http.StatusNoContent)
		return
	}
	grant, err := service.ActivateLeasedScriptRunSessionWithDB(scriptDB(), c.Param("shortCode"), activationToken, identity, c.ClientIP(), durationMinutes)
	if err != nil {
		writeScriptError(c, err, "脚本运行会话激活失败")
		return
	}
	c.JSON(http.StatusOK, grant)
}

func HeartbeatScriptRunSession(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	state, err := service.HeartbeatScriptRunSessionWithDB(scriptDB(), c.Param("shortCode"),
		c.GetHeader("Authorization"), c.GetHeader("X-Script-Identity"), c.ClientIP())
	if err != nil {
		writeScriptError(c, err, "脚本会话心跳失败")
		return
	}
	// destroy=true 只出现在「会话被远程自毁指令撤销后的一次应答」里：
	// 这是销毁指令的唯一带内通道；其余心跳仍是纯粹的租约续期。
	if state.DestroyRequested {
		c.JSON(http.StatusOK, newScriptHeartbeatControlEnvelope(state.ExpiresAt))
		return
	}
	c.JSON(http.StatusOK, state)
}

// ScriptBootstrap returns a PowerShell 2 compatible launcher with a newly
// issued one-time exchange token in its response body.
func ScriptBootstrap(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	db := scriptDB()
	shortCode := strings.TrimSpace(c.Param("shortCode"))
	// The short code is intentionally compact, so the explicit compatibility
	// route must still require the published wildcard host. Otherwise anyone
	// could guess /script-command/a/bootstrap and mint a ticket for another
	// user's script. Non-wildcard deployments use the root NoRoute path and do
	// not pass through this compatibility route.
	script, err := service.ResolvePublicScriptWithDB(db, c.Request.Host, "/")
	if err != nil || strings.TrimSpace(script.ShortCode) != shortCode {
		writeScriptError(c, service.ErrScriptNotFound, "脚本不存在")
		return
	}
	grant, err := service.IssuePublicScriptExchangeTokenWithDB(db, shortCode, c.GetHeader(service.ScriptLauncherHeader), service.ScriptPublicExchangeTokenTTL)
	if err != nil {
		writeScriptError(c, err, "生成脚本兑换令牌失败")
		return
	}
	c.Data(http.StatusOK, "text/plain; charset=utf-8", []byte(buildScriptBootstrap(service.ScriptCommandOrigin(script), shortCode, grant.Token, script.BillingMode != "")))
}

// ScriptExchangeScript consumes a one-time exchange token and emits the final
// PowerShell 2 launcher (or JSON manifest when X-Script-Format: hta is sent).
// It only carries the one-time activation ticket; the long-lived dedicated
// access key is never returned to the client.
func ScriptExchangeScript(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	db := scriptDB()
	isHTA := isScriptHTAFormat(c)
	plainPublicHTTP := !scriptRequestIsSecure(c) && !service.IsPrivateScriptHost(c.Request.Host)
	if plainPublicHTTP && (!isHTA || !service.AllowHTAHTTPWithDB(db)) {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	token := scriptTokenFromRequest(c)
	if token == "" {
		c.JSON(http.StatusUnauthorized, gin.H{"message": service.ErrScriptTokenRequired.Error()})
		return
	}
	shortCode := c.Param("shortCode")
	result, err := service.ExchangeScriptTokenWithLeaseCheckDB(db, shortCode, token, plainPublicHTTP, isHTA)
	if err != nil {
		writeScriptError(c, err, "脚本兑换令牌无效")
		return
	}
	settings := make(map[string]any, len(result.Parameters)+1)
	for key, value := range result.Parameters {
		settings[key] = value
	}
	settings["common.settings.tiku-adapter.baseurl"] = result.LaunchOrigin
	settings["common.settings.tiku-adapter.script-activation-token"] = result.ActivationToken
	settings["common.settings.tiku-adapter.script-session-url"] = result.LaunchOrigin + "/api/script-command/" + shortCode + "/activate"
	// 脚本搜题默认自动开启深度思考：脚本 EXE 跑在临时目录，没有本地 config.json，
	// 只能靠下发设置打开；参数里显式写过 false 才保持关闭。
	applyScriptDeepThinkingDefault(settings)
	configValues := map[string]any{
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
	debugMode := false
	if result.BillingMode != "" {
		// Managed launches use only the one-time activation ticket, never a
		// normal Key or process/disk cleanup switches inherited from legacy.
		delete(settings, "common.settings.tiku-adapter.key")
		settings["common.settings.tiku-adapter.script-notify-on-denied"] = result.NotifyOnDenied
		debugMode = settings["script.ui.debugMode"] == true
		configValues = buildManagedScriptConfig(settings)
	} else {
		settings["common.settings.tiku-adapter.key"] = result.ActivationToken
	}
	config, err := json.Marshal(configValues)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"message": "脚本配置生成失败"})
		return
	}
	encodedConfig := base64.StdEncoding.EncodeToString(config)
	if isHTA {
		digest, err := hex.DecodeString(result.ExecutableSHA256)
		downloadOrigin := result.LaunchOrigin
		allowHTTP := plainPublicHTTP && result.HTAHTTP && service.AllowHTAHTTPWithDB(db)
		if allowHTTP {
			downloadOrigin = service.ScriptHTADowngradeAddress(result.LaunchOrigin, true)
		}
		if err != nil || len(digest) != 32 || !service.ScriptHTAAddressAllowed(downloadOrigin, allowHTTP) || !strings.HasPrefix(result.DownloadURL, "/api/script-command/") {
			c.JSON(http.StatusServiceUnavailable, gin.H{"message": "脚本客户端版本校验信息不可用"})
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"downloadUrl":     strings.TrimRight(downloadOrigin, "/") + result.DownloadURL,
			"activationToken": result.ActivationToken,
			"sha256":          strings.ToLower(result.ExecutableSHA256),
			"bootstrapB64":    encodedConfig,
			"debugMode":       debugMode,
			"managed":         result.BillingMode != "",
		})
		return
	}
	content := buildScriptPayload(result.LaunchOrigin, shortCode, result.DownloadURL, result.ActivationToken, encodedConfig)
	if result.BillingMode != "" {
		content, err = buildManagedScriptPayload(result.LaunchOrigin, result.DownloadURL, result.ExecutableSHA256, result.ActivationToken, encodedConfig, debugMode)
		if err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"message": "脚本客户端版本校验信息不可用"})
			return
		}
	}
	c.Data(http.StatusOK, "text/plain; charset=utf-8", []byte(content))
}

const scriptDeepThinkingKey = "cx.new.study.deepThinking"

func scriptDeepThinkingDisabled(settings map[string]any) bool {
	isDisabled := func(value any) bool { return value == false || value == "false" }
	// The canonical setting wins. Without it, preserve an explicit opt-out
	// under any spelling the Web editor already recognizes.
	if value, present := settings[scriptDeepThinkingKey]; present {
		return isDisabled(value)
	}
	for key, value := range settings {
		alias := strings.TrimPrefix(strings.ToLower(key), "common.settings.windows-")
		alias = strings.ReplaceAll(strings.ReplaceAll(alias, "-", ""), "_", "")
		if alias == "deepthinking" && isDisabled(value) {
			return true
		}
	}
	return false
}

// 补齐客户端使用的布尔开关；旧脚本缺键仍默认开启。
func applyScriptDeepThinkingDefault(settings map[string]any) {
	if settings != nil {
		settings[scriptDeepThinkingKey] = !scriptDeepThinkingDisabled(settings)
	}
}

// Stored scripts may predate the dangerous-shortcut validation. Never emit a
// shortcut that the original exam client consumes or treats as its own exit.
// Removing only that key makes an unsafe answer/panel binding inactive; the
// client then uses its safe answer default or keeps the held panel hidden.
func stripManagedScriptReservedShortcuts(settings map[string]any) {
	if settings == nil {
		return
	}
	for _, key := range []string{
		"common.settings.windows-answer-key",
		"script.ui.panelShortcut",
		"script.ui.exitShortcut",
	} {
		raw, ok := settings[key].(string)
		if !ok || strings.TrimSpace(raw) == "" {
			continue
		}
		if service.NormalizeScriptInteractionShortcut(raw) == "" {
			delete(settings, key)
			logger.SysWarn("托管脚本交互配置包含客户端保留或无效快捷键，已忽略该绑定: " + key)
		}
	}
}

func buildManagedScriptConfig(settings map[string]any) map[string]any {
	stripManagedScriptReservedShortcuts(settings)
	debugMode := settings["script.ui.debugMode"] == true
	// 面板显示模式为“按住显示”时，客户端仍要先挂上面板（再由按键决定可见性），
	// 否则显示面板按键永远没有可显示的对象。存量脚本里可能还存着旧的
	// windows-panel-enabled=false，这里按面板模式统一覆盖，避免下层设置把顶层 panel 顶掉。
	panelEnabled := false
	if mode, ok := settings["script.ui.panelMode"].(string); ok {
		panelEnabled = mode == "hold" || mode == "always"
		settings["common.settings.windows-panel-enabled"] = panelEnabled
	}
	config := map[string]any{
		"settings":            settings,
		"silentScenario":      true,
		"scanMode":            "fallback-all",
		"clientFirst":         true,
		"executionMode":       "memory",
		"noDiskWrite":         true,
		"retainData":          false,
		"logFileEnabled":      false,
		"quiet":               true,
		"panel":               panelEnabled,
		"selfDestructKeys":    []string{"Ctrl+Alt+Shift+E", "F8"},
		"selfDestructConfirm": false,
		"answerMode":          "manual",
		"answerKey":           "Ctrl+Alt+Shift+S",
		"answerThreads":       1,
		"showAnswerDialog":    false,
		"noDiagnose":          true,
		"noScanCache":         true,
	}
	if debugMode {
		config["debugMode"] = true
		config["quiet"] = false
		config["captureConsole"] = true
	}
	return config
}

// ScriptBinaryDownload serves the executable only after validating the
// one-time activation ticket. It avoids placing any long-lived key in a URL or
// command line. X-Script-Key is retained as a compatibility header name for
// older launchers, but its value is now always the activation ticket.
func ScriptBinaryDownload(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	db := scriptDB()
	isHTA := isScriptHTAFormat(c)
	plainPublicHTTP := !scriptRequestIsSecure(c) && !service.IsPrivateScriptHost(c.Request.Host)
	if plainPublicHTTP && (!isHTA || !service.AllowHTAHTTPWithDB(db)) {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	activationToken := strings.TrimSpace(c.GetHeader("X-Script-Activation"))
	if activationToken == "" {
		activationToken = strings.TrimSpace(c.GetHeader("X-Script-Key"))
	}
	if activationToken == "" {
		activationToken = strings.TrimSpace(strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer "))
	}
	version, err := service.DownloadScriptVersionByActivationTokenWithTransportDB(db, c.Param("shortCode"), activationToken, plainPublicHTTP, isHTA)
	if err != nil {
		writeScriptError(c, err, "脚本下载令牌无效")
		return
	}
	serveScriptEXE(c, version)
}

func isScriptHTAFormat(c *gin.Context) bool {
	values := c.Request.Header.Values(service.ScriptFormatHeader)
	return len(values) == 1 && values[0] == service.ScriptFormatHTA
}

func scriptRequestIsSecure(c *gin.Context) bool {
	return c.Request.TLS != nil || c.GetBool(scriptProxyHTTPSKey)
}

const scriptPublicRootCheckedKey = "script_public_root_checked"

// ScriptPublicHostMiddleware handles the root of a wildcard host before the
// embedded web app's static middleware gets a chance to serve index.html.
func ScriptPublicHostMiddleware(c *gin.Context) {
	if !c.GetBool(platformRootKey) && c.FullPath() == "" {
		if (c.Request.URL.Path == "/" && (c.Request.Method == http.MethodGet || explicitPublicScriptStart(c))) ||
			(c.Request.URL.Path == service.ScriptHTAPayloadSuffix && c.Request.Method == http.MethodGet) {
			if servePublicScriptBootstrap(c) {
				c.Abort()
				return
			}
			if c.Request.URL.Path == "/" && c.Request.Method == http.MethodGet {
				c.Set(scriptPublicRootCheckedKey, true)
			}
		}
	}
	c.Next()
}

// ScriptPublicPath is called from the web router's NoRoute handler for
// public launchers using a path. Registered platform routes take precedence.
func ScriptPublicPath(c *gin.Context) bool {
	basePath, isHTA := service.StripScriptHTAPayloadSuffix(c.Request.URL.Path)
	if isHTA || service.IsScriptHTAPayloadCandidatePath(c.Request.URL.Path) {
		if c.Request.Method == http.MethodGet && isHTA && !service.IsReservedScriptEntryPath(basePath) && servePublicScriptBootstrap(c) {
			return true
		}
		// Never leak SPA index.html for any /payload.hta request.
		c.Header("Cache-Control", "no-store")
		c.Status(http.StatusNotFound)
		return true
	}
	if (c.GetBool(platformRootKey) || c.GetBool(scriptPublicRootCheckedKey)) && c.Request.URL.Path == "/" && c.Request.Method == http.MethodGet {
		return false
	}
	if service.IsReservedScriptEntryPath(c.Request.URL.Path) {
		return false
	}
	if c.Request.Method == http.MethodGet {
		return servePublicScriptBootstrap(c)
	}
	if c.Request.Method != http.MethodPost || c.GetHeader(service.ScriptStartHeader) != service.ScriptStartHeaderValue {
		return false
	}
	if explicitPublicScriptStart(c) && servePublicScriptBootstrap(c) {
		return true
	}
	// A deleted/unknown entry or an unverified transport must not send the
	// SPA HTML fallback to a client expecting executable launcher text.
	c.Header("Cache-Control", "no-store")
	c.Status(http.StatusNotFound)
	return true
}

func explicitPublicScriptStart(c *gin.Context) bool {
	return explicitPublicScriptStartWithDB(scriptDB(), c)
}

func explicitPublicScriptStartWithDB(db *gorm.DB, c *gin.Context) bool {
	if c.Request.Method != http.MethodPost || c.GetHeader(service.ScriptStartHeader) != service.ScriptStartHeaderValue {
		return false
	}
	if scriptRequestIsSecure(c) || service.IsPrivateScriptHost(c.Request.Host) {
		return true
	}
	return isScriptHTAFormat(c) && service.AllowHTAHTTPWithDB(db)
}

func servePublicScriptBootstrap(c *gin.Context) bool {
	rawPath := c.Request.URL.Path
	basePath, isHTAPath := service.StripScriptHTAPayloadSuffix(rawPath)
	secure := scriptRequestIsSecure(c)
	privateHost := service.IsPrivateScriptHost(c.Request.Host)
	plainPublicHTTP := !secure && !privateHost
	lookupHost := c.Request.Host
	if plainPublicHTTP {
		lookupHost = service.NormalizeScriptHTTPRequestHost(lookupHost)
		if lookupHost == "" {
			return false
		}
	}
	if service.IsReservedScriptHostRoot(lookupHost, basePath) {
		return false
	}
	db := scriptDB()
	if db == nil {
		return false
	}
	capability := strings.TrimSpace(c.GetHeader(service.ScriptLauncherHeader))
	if c.Request.Method == http.MethodGet {
		isHTAByUA := !isHTAPath && capability == "" && service.IsMSHTAUserAgent(c.GetHeader("User-Agent"))
		if isHTAPath || isHTAByUA {
			if capability != "" || c.Request.URL.RawPath != "" || c.Request.URL.RawQuery != "" || c.Request.URL.ForceQuery || service.IsReservedScriptEntryPath(basePath) {
				return false
			}
			allowHTAHTTP := service.AllowHTAHTTPWithDB(db)
			if plainPublicHTTP && !allowHTAHTTP {
				if isHTAPath {
					return false
				}
				// Reject matching bare-URL script entries over disallowed plaintext
				// HTTP with 404 (never leak SPA fallback), while letting unrelated
				// SPA routes fall through for ordinary IE browsers.
				if _, err := service.PublicScriptStartAddressWithDB(db, lookupHost, basePath, ""); err != service.ErrScriptNotFound {
					c.Header("Cache-Control", "no-store")
					c.Header("Vary", "User-Agent")
					c.Status(http.StatusNotFound)
					return true
				}
				return false
			}
			address, err := service.PublicScriptStartAddressWithDB(db, lookupHost, basePath, "")
			if err != nil {
				if err == service.ErrScriptNotFound {
					return false
				}
				c.Header("Cache-Control", "no-store")
				c.Header("Vary", "User-Agent")
				writeScriptError(c, err, "脚本入口暂不可用")
				return true
			}
			startAddress := address
			if plainPublicHTTP {
				startAddress = service.ScriptHTADowngradeAddress(address, true)
				if !strings.HasPrefix(startAddress, "http://") {
					return false
				}
			}
			hta := buildPublicScriptHTA(startAddress, plainPublicHTTP && allowHTAHTTP)
			if hta == "" {
				return false
			}
			c.Set(logger.ScriptEntryLogKey, true)
			c.Header("Cache-Control", "private, no-cache")
			c.Header("Vary", "User-Agent")
			c.Header("Referrer-Policy", "no-referrer")
			c.Header("X-Content-Type-Options", "nosniff")
			c.Data(http.StatusOK, "application/hta; charset=utf-8", []byte(hta))
			return true
		}
		address, err := service.PublicScriptStartAddressWithDB(db, c.Request.Host, rawPath, capability)
		if err != nil {
			if err == service.ErrScriptNotFound {
				return false
			}
			c.Header("Cache-Control", "no-store")
			c.Header("Vary", "User-Agent")
			writeScriptError(c, err, "脚本入口暂不可用")
			return true
		}
		c.Set(logger.ScriptEntryLogKey, true)
		c.Header("Cache-Control", "no-store")
		c.Header("Vary", "User-Agent")
		c.Header("Referrer-Policy", "no-referrer")
		c.Header("X-Content-Type-Options", "nosniff")
		c.Data(http.StatusOK, "text/plain; charset=utf-8", []byte(buildPublicScriptStart(address, capability)))
		return true
	}
	if isHTAPath || !explicitPublicScriptStartWithDB(db, c) || c.Request.URL.RawPath != "" || c.Request.URL.RawQuery != "" || c.Request.URL.ForceQuery {
		return false
	}
	isHTAFormat := isScriptHTAFormat(c)
	if isHTAFormat && capability != "" {
		return false
	}
	htaHTTP := isHTAFormat && plainPublicHTTP
	if busy, busyErr := service.PublicScriptActiveManagedBusyWithDB(db, lookupHost, rawPath, capability); busyErr != nil {
		c.Header("Cache-Control", "no-store")
		writeScriptError(c, busyErr, "检查脚本占用状态失败")
		return true
	} else if busy {
		c.Set(logger.ScriptEntryLogKey, true)
		c.Header("Cache-Control", "no-store")
		c.Header("Referrer-Policy", "no-referrer")
		c.Header("X-Content-Type-Options", "nosniff")
		writeScriptError(c, service.ErrScriptDeviceBusy, service.ErrScriptDeviceBusy.Error())
		return true
	}
	// Header-bearing requests retain legacy authentication. Header-free long
	// launchers require the exact high-entropy UUID, never the legacy short code.
	var script entity.UserScript
	var grant service.ScriptExchangeGrant
	var err error
	if capability == "" {
		script, grant, err = service.IssueScriptShortExchangeTokenWithDB(db, lookupHost, rawPath, htaHTTP)
		if err == service.ErrScriptNotFound {
			script, err = service.ResolvePublicScriptWithDB(db, lookupHost, rawPath)
			if err == service.ErrScriptNotFound {
				return false
			}
			if err == nil {
				grant, err = service.IssuePublicScriptExchangeTokenByLocatorWithDB(db, lookupHost, rawPath, service.ScriptPublicExchangeTokenTTL, htaHTTP)
			}
		}
	} else {
		script, err = service.ResolvePublicScriptWithDB(db, lookupHost, rawPath)
		if err == service.ErrScriptNotFound {
			return false
		}
		if err == nil {
			grant, err = service.IssuePublicScriptExchangeTokenWithDB(db, strings.TrimSpace(script.ShortCode), capability, service.ScriptPublicExchangeTokenTTL)
			grant.LaunchOrigin = service.ScriptCommandOrigin(script)
		}
	}
	c.Set(logger.ScriptEntryLogKey, true)
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
	c.Header("X-Content-Type-Options", "nosniff")
	if err != nil {
		writeScriptError(c, err, "生成脚本兑换令牌失败")
		return true
	}
	cleanShortCode := strings.TrimSpace(grant.ShortCode)
	if isHTAFormat {
		exchangeOrigin := grant.LaunchOrigin
		if htaHTTP {
			exchangeOrigin = service.ScriptHTADowngradeAddress(grant.LaunchOrigin, true)
			if !strings.HasPrefix(exchangeOrigin, "http://") {
				writeScriptError(c, service.ErrScriptLauncherHTTPSRequired, service.ErrScriptLauncherHTTPSRequired.Error())
				return true
			}
		}
		c.JSON(http.StatusOK, gin.H{
			"exchangeUrl": strings.TrimRight(exchangeOrigin, "/") + "/api/script-command/" + cleanShortCode + "/exchange-script",
			"token":       grant.Token,
		})
		return true
	}
	c.Data(http.StatusOK, "text/plain; charset=utf-8", []byte(buildScriptBootstrap(grant.LaunchOrigin, cleanShortCode, grant.Token, script.BillingMode != "")))
	return true
}

func scriptRunActorScope(c *gin.Context) string {
	if value, ok := c.Get("script_session"); ok {
		if session, ok := value.(entity.ScriptRunSession); ok && session.ID > 0 && session.IdentityHash != "" {
			return fmt.Sprintf("script:%d:%d:%s", session.ScriptID, session.AccessTokenID, session.IdentityHash)
		}
	}
	return ""
}

func buildScriptBootstrap(baseURL, shortCode, token string, managed ...bool) string {
	exchangeURL := strings.TrimRight(baseURL, "/") + "/api/script-command/" + strings.TrimSpace(shortCode) + "/exchange-script"
	if len(managed) == 1 && managed[0] {
		return service.BuildManagedScriptTextLoader(exchangeURL, "X-Script-Token", token)
	}
	return "$w=New-Object Net.WebClient;$w.Headers.Add('X-Script-Token','" + escapePowerShellSingleQuoted(token) + "');iex ($w.DownloadString('" + escapePowerShellSingleQuoted(exchangeURL) + "'))"
}

func buildScriptPayload(baseURL, shortCode, downloadURL, activationToken, encodedConfig string) string {
	if strings.HasPrefix(downloadURL, "/") {
		downloadURL = strings.TrimRight(baseURL, "/") + downloadURL
	}
	exePath := "$env:TEMP+'\\tikuAdapter-'+ '" + escapePowerShellSingleQuoted(shortCode) + "'+'.exe'"
	// Keep the launcher payload in the child process environment. The EXE
	// consumes it at startup, activates an in-memory 150-minute session, and
	// never receives a persistent config file or a long-lived access key.
	return "$ErrorActionPreference='Stop';$wc=New-Object Net.WebClient;$wc.Headers.Add('X-Script-Activation','" + escapePowerShellSingleQuoted(activationToken) + "');$wc.Headers.Add('X-Script-Key','" + escapePowerShellSingleQuoted(activationToken) + "');$e=" + exePath + ";$wc.DownloadFile('" + escapePowerShellSingleQuoted(downloadURL) + "',$e);$env:CXPLUS_SCRIPT_BOOTSTRAP_B64='" + escapePowerShellSingleQuoted(encodedConfig) + "';$p=Start-Process $e -PassThru;$p.WaitForExit();Remove-Item -LiteralPath $e -Force -ErrorAction SilentlyContinue;Remove-Item Env:CXPLUS_SCRIPT_BOOTSTRAP_B64 -ErrorAction SilentlyContinue"
}

func buildManagedScriptPayload(baseURL, downloadURL, sha256Hex, ticket, encodedConfig string, debugMode bool) (string, error) {
	digest, err := hex.DecodeString(sha256Hex)
	if err != nil || len(digest) != 32 || !service.ScriptLauncherAddressAllowed(baseURL) || !strings.HasPrefix(downloadURL, "/api/script-command/") {
		return "", errors.New("invalid managed script executable reference")
	}
	address := strings.TrimRight(baseURL, "/") + downloadURL
	// Generate and clean only this launcher's own random temporary file.
	// Verify the published artifact before giving it the one-time bootstrap.
	payload := "$ErrorActionPreference='Stop';$p=$null;$e=[IO.Path]::Combine([IO.Path]::GetTempPath(),('tikuhelper-'+[Guid]::NewGuid().ToString('N')+'.exe'));" +
		"try{try{[Net.ServicePointManager]::SecurityProtocol=[Net.ServicePointManager]::SecurityProtocol -bor 3072}catch{};" +
		"$q=[Net.HttpWebRequest]::Create('" + escapePowerShellSingleQuoted(address) +
		"');$q.AllowAutoRedirect=$false;$q.Timeout=15000;$q.ReadWriteTimeout=15000;$q.Headers.Add('X-Script-Activation','" +
		escapePowerShellSingleQuoted(ticket) + "');$r=$null;$errMsg=$null;" +
		"try{$r=$q.GetResponse()}catch{$ex=$_.Exception;while($ex -and !$r){if($ex.Message){$errMsg=$ex.Message};if($ex.Response){$r=$ex.Response};$ex=$ex.InnerException}};" +
		"if(!$r){if($errMsg){throw $errMsg};throw 'EXE response rejected'};" +
		"try{if([int]$r.StatusCode -ne 200){$rs=New-Object IO.StreamReader($r.GetResponseStream());try{$rb=$rs.ReadToEnd()}finally{$rs.Close()};if($rb -match '\"message\":\"([^\"]+)\"'){throw $Matches[1]};throw 'EXE response rejected'};$s=$r.GetResponseStream();$o=[IO.File]::Open($e,[IO.FileMode]::CreateNew);try{$b=New-Object byte[] 65536;$total=0;while(($n=$s.Read($b,0,$b.Length)) -gt 0){$total+=$n;if($total -gt 67108864){throw 'EXE exceeds size limit'};$o.Write($b,0,$n)}}finally{$o.Close();$s.Close()}}finally{$r.Close()};" +
		"$f=[IO.File]::OpenRead($e);try{$h=[Security.Cryptography.SHA256]::Create();try{$actual=[BitConverter]::ToString($h.ComputeHash($f)).Replace('-','').ToLowerInvariant()}finally{$h.Dispose()}}finally{$f.Close()};" +
		"if($actual -ne '" + strings.ToLower(sha256Hex) + "'){throw 'EXE SHA256 mismatch'};" +
		"$env:CXPLUS_SCRIPT_BOOTSTRAP_B64='" + escapePowerShellSingleQuoted(encodedConfig) + "';"
	if debugMode {
		payload += "& $e --staged-boot --console"
	} else {
		payload += "try{$p=Start-Process -FilePath $e -ArgumentList '--staged-boot' -PassThru}catch{}"
	}
	payload += "}finally{Remove-Item Env:CXPLUS_SCRIPT_BOOTSTRAP_B64 -ErrorAction SilentlyContinue;if(!$p){Remove-Item -LiteralPath $e -Force -ErrorAction SilentlyContinue}}"
	if debugMode {
		return withManagedDebugPause(payload), nil
	}
	return payload, nil
}

// Missing redirection properties (older .NET) must not opt a host into a
// blocking read. PowerShell accepts abbreviated -NonInteractive switches.
const managedDebugInteractive = "$Host.Name -eq 'ConsoleHost' -and [Environment]::UserInteractive -and !$env:CI" +
	" -and [Console]::IsInputRedirected -eq $false -and [Console]::IsOutputRedirected -eq $false" +
	" -and [Console]::IsErrorRedirected -eq $false -and !([Environment]::GetCommandLineArgs() -match '^[-/]noni[a-z]*$')"

// Wait only after the existing debug output has finished. A terminating
// error normally becomes visible after finally, so print a fixed notice
// before waiting. Do not echo the command line or replace the original error.
func withManagedDebugPause(output string) string {
	return "$cxDebugFailed=$false;try{" + output + "}catch{$cxDebugFailed=$true;throw}finally{" +
		"try{if(" + managedDebugInteractive + "){" +
		"if($cxDebugFailed){$Host.UI.WriteErrorLine('启动失败，请查看调试输出。')};" +
		"if(Test-Path Function:\\pause){pause}else{$null=Read-Host '按 Enter 键继续'}" +
		"}}catch{}}"
}

func scriptTokenFromRequest(c *gin.Context) string {
	token := strings.TrimSpace(c.GetHeader("X-Script-Token"))
	if token == "" {
		token = strings.TrimSpace(strings.TrimPrefix(c.GetHeader("Authorization"), "Bearer "))
	}
	return token
}

func escapePowerShellSingleQuoted(value string) string {
	return strings.ReplaceAll(value, "'", "''")
}

func DownloadScriptVersion(c *gin.Context) {
	if _, ok := currentOperator(c); !ok {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 32)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"message": "版本参数错误"})
		return
	}
	version, err := service.DownloadScriptVersionWithDB(scriptDB(), int32(id))
	if err != nil {
		writeScriptError(c, err, "下载脚本版本失败")
		return
	}
	c.Header("Cache-Control", "no-store")
	serveScriptEXE(c, version)
}

func serveScriptEXE(c *gin.Context, version entity.ScriptVersion) {
	c.Header("Content-Disposition", `attachment; filename="`+safeScriptDownloadName(version.Filename)+`"`)
	// Keep the legacy header for simple labels. Full labels are JSON metadata;
	// free text must not inject control bytes or exceed proxy header limits.
	if label := version.Version; len(label) <= 64 && strings.IndexFunc(label, func(r rune) bool { return r < ' ' || r > '~' }) < 0 {
		c.Header("X-Script-Version", label)
	}
	c.Header("ETag", `"`+version.SHA256+`"`)
	c.Data(http.StatusOK, "application/vnd.microsoft.portable-executable", version.Data)
}

func writeScriptError(c *gin.Context, err error, fallback string) {
	status, message := http.StatusInternalServerError, fallback
	switch {
	case errors.Is(err, service.ErrScriptAgreementRequired):
		c.JSON(http.StatusForbidden, gin.H{"code": "SCRIPT_AGREEMENT_REQUIRED", "message": "此脚本没有签收记录，请重新创建并签收用户协议。"})
		return
	case errors.Is(err, service.ErrScriptDomainDenied):
		value, _ := c.Get("user")
		if user, ok := value.(*entity.User); ok && user != nil && user.ID > 0 {
			status, message = http.StatusBadRequest, err.Error()
		} else {
			status, message = http.StatusNotFound, service.ErrScriptNotFound.Error()
		}
	case errors.Is(err, service.ErrScriptAuthorizationConflict):
		c.JSON(http.StatusConflict, gin.H{"code": "SCRIPT_AUTHORIZATION_CONFLICT", "message": service.ErrScriptAuthorizationConflict.Error()})
		return
	case errors.Is(err, service.ErrScriptRemainingUsesInvalid), errors.Is(err, service.ErrScriptAuthorizationExpired):
		status, message = http.StatusBadRequest, err.Error()
	case errors.Is(err, service.ErrLinkReplacementRequired), errors.Is(err, service.ErrScriptShortAddressInUse):
		status, message = http.StatusConflict, err.Error()
	case errors.Is(err, service.ErrScriptShortDurationInvalid), errors.Is(err, service.ErrScriptFullNeverExpireDisabled), errors.Is(err, service.ErrScriptShortAddressInvalid), errors.Is(err, service.ErrScriptReservedPrefix), errors.Is(err, service.ErrScriptAuthorizationLimitInvalid), errors.Is(err, service.ErrScriptAuthorizationWindowInvalid):
		status, message = http.StatusBadRequest, err.Error()
	case errors.Is(err, service.ErrIdempotencyConflict), errors.Is(err, service.ErrIdempotencyPending):
		status, message = http.StatusConflict, err.Error()
	case errors.Is(err, service.ErrIdempotencyKeyInvalid):
		status, message = http.StatusBadRequest, err.Error()
	case errors.Is(err, service.ErrScriptBindingsRequired):
		c.JSON(http.StatusForbidden, gin.H{"code": "SCRIPT_BINDINGS_REQUIRED", "message": service.ErrScriptBindingsRequired.Error()})
		return
	case errors.Is(err, service.ErrScriptDeviceBusy):
		c.JSON(http.StatusConflict, gin.H{"code": "SCRIPT_DEVICE_BUSY", "message": err.Error()})
		return
	case errors.Is(err, service.ErrScriptEscrowClosePending):
		c.JSON(http.StatusConflict, gin.H{"code": "SCRIPT_ESCROW_CLOSE_PENDING", "message": err.Error()})
		return
	case errors.Is(err, service.ErrScriptActivationEntitlementUnavailable), errors.Is(err, service.ErrScriptActivationRunConsumed):
		c.JSON(http.StatusConflict, gin.H{"code": "SCRIPT_ACTIVATION_UNAVAILABLE", "message": err.Error()})
		return
	case errors.Is(err, service.ErrScriptEscrowInsufficient):
		c.JSON(http.StatusPaymentRequired, gin.H{"code": "SCRIPT_ESCROW_INSUFFICIENT", "message": err.Error()})
		return
	case errors.Is(err, service.ErrScriptSourceUnavailable):
		c.JSON(http.StatusServiceUnavailable, gin.H{"code": "SCRIPT_SOURCE_UNAVAILABLE", "message": err.Error()})
		return
	case errors.Is(err, service.ErrScriptDestructScopeInvalid):
		status, message = http.StatusBadRequest, err.Error()
	case errors.Is(err, service.ErrScriptForbidden):
		status, message = http.StatusForbidden, err.Error()
	case errors.Is(err, service.ErrScriptLauncherHTTPSRequired):
		c.JSON(http.StatusBadRequest, gin.H{"code": "SCRIPT_LAUNCHER_HTTPS_REQUIRED", "message": err.Error()})
		return
	case errors.Is(err, service.ErrScriptNotFound), errors.Is(err, service.ErrScriptVersionNotFound):
		status, message = http.StatusNotFound, err.Error()
	case errors.Is(err, service.ErrScriptNameRequired), errors.Is(err, service.ErrScriptDomainRequired), errors.Is(err, service.ErrScriptVersionInvalid), errors.Is(err, service.ErrScriptTokenRequired), errors.Is(err, service.ErrScriptDomainUnavailable), errors.Is(err, service.ErrScriptDomainFormatLegacy), errors.Is(err, service.ErrScriptDomainFormatInvalid), errors.Is(err, service.ErrScriptDomainSlotInvalid):
		status, message = http.StatusBadRequest, err.Error()
	case errors.Is(err, service.ErrScriptBalanceInsufficient), errors.Is(err, service.ErrScriptTokenBalanceInsufficient), errors.Is(err, service.ErrScriptExchangeAlreadyIssued):
		status, message = http.StatusPaymentRequired, err.Error()
	case errors.Is(err, service.ErrScriptDurationInvalid), errors.Is(err, service.ErrScriptRunIdentityRequired), errors.Is(err, service.ErrScriptNativeVersionRequired),
		errors.Is(err, service.ErrScriptBillingModeInvalid), errors.Is(err, service.ErrScriptEscrowInvalid):
		status, message = http.StatusBadRequest, err.Error()
	case errors.Is(err, service.ErrScriptTokenInvalid), errors.Is(err, service.ErrInvalidAccessTokenAuthorization):
		status, message = http.StatusUnauthorized, err.Error()
	}
	c.JSON(status, gin.H{"message": message})
}

func filepathExtForScript(name string) string {
	name = strings.TrimSpace(name)
	if i := strings.LastIndexByte(strings.ReplaceAll(name, "\\", "/"), '.'); i >= 0 {
		return name[i:]
	}
	return ""
}
func safeScriptDownloadName(name string) string {
	name = strings.ReplaceAll(strings.TrimSpace(name), "\\", "/")
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		name = name[i+1:]
	}
	if name == "" {
		return "script.exe"
	}
	return strings.ReplaceAll(name, `"`, "")
}

func ReplaceScriptLink(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	id, e := strconv.ParseInt(c.Param("id"), 10, 32)
	var input service.ReplaceScriptLinkInput
	if e != nil || id <= 0 || c.ShouldBindJSON(&input) != nil {
		c.JSON(400, gin.H{"message": "请求参数无效"})
		return
	}
	input.RequestHost = c.Request.Host
	input.RequestHTTPS = c.Request.TLS != nil || c.GetBool(scriptProxyHTTPSKey)
	result, e := service.ReplaceScriptLinkWithDB(scriptDB(), operator, int32(id), input)
	if e != nil {
		writeScriptError(c, e, "链接更换失败")
		return
	}
	c.JSON(http.StatusOK, result)
}
