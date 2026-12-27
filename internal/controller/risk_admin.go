package controller

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry/dbqueue"
	"github.com/itihey/tikuAdapter/internal/registry/manager"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

// 风控管理页的 HTTP 控制器（96-风控管理仅告警与用户画像-设计.md §4.2）。
//
// 四条路由（全部 Auth + middleware.RequireAdmin，且**每个 handler 内部再校验一次**，
// 与 98-数据源修正与画像权限约束.md 的五层落地要求一致）：
//
//	GET  /adapter-service/risk/alerts              告警列表（只读）
//	GET  /adapter-service/risk/alerts/:id          告警详情（只读）
//	GET  /adapter-service/risk/webhook             风控 webhook 配置（URL 恒为空 + 脱敏预览）
//	PUT  /adapter-service/risk/webhook             风控 webhook 配置（空白/掩码 = 保持原值）
//
// ## 两条不可协商的性质
//
//  1. **只读告警**：告警列表/详情没有任何写路径。96 C1「风控只告警，不拦截」在
//     控制器层体现为「管理台**不能**从告警记录触发任何处置动作」—— 处置必须走
//     封禁/黑名单各自的接口，人工再确认一次。
//
//  2. **风控 webhook 与工单 webhook 完全独立**（96 C2/C3）。本文件只碰
//     `wecom_risk_*` 三个键，**从不读也不写** `wecom_ticket_*`。
//     两个 URL 填成同一个值也是两条独立记录，清掉其中一个不影响另一个。
//
// ⚠️ 响应里 `webhookUrl` **恒为空串**：它是 credential-bearing 凭据，
// 只回 `preview`（脱敏后的 `?key=已配置`）。这与 ticket_settings.go 一致。

// riskAdminDB 返回当前数据库句柄；未初始化时返回 nil（调用方降级）。
//
// 与 ticketControllerDB / blacklistAdminDB 同构：单测里没有 manager 时不能 panic。
var riskAdminDB = func() *gorm.DB {
	if mg := manager.GetManager(); mg != nil {
		return mg.GetDB()
	}
	return nil
}

// riskAdminWebhookSend 是「发送测试消息」的可替换钩子。
//
// 抽成变量而不是直接调 service：
//   - 单测要能断言「点测试按钮确实用**风控**配置里的 URL 发」；
//   - 没有它就只能靠真实打企业微信，测试会联网且不可控。
var riskAdminWebhookSend = func(ctx context.Context, config service.RiskWecomConfig, content string, mentioned []string) error {
	return service.SendRiskTestWebhook(ctx, config, content, mentioned)
}

var errRiskDBUnavailable = errors.New("数据库未初始化")

// requireRiskAdminDB 取一个带优先级的会话，并把「没有数据库」统一成一个错误。
//
// PriorityLow：风控管理页是纯运营操作，不该抢答题链路的数据库连接。
func requireRiskAdminDB(c *gin.Context) (*gorm.DB, error) {
	db := riskAdminDB()
	if db == nil {
		return nil, errRiskDBUnavailable
	}
	return withDatabasePriority(db, databaseRequestContext(c), dbqueue.PriorityLow), nil
}

// writeRiskAdminError 把内部错误翻译成响应。
//
// 与 writeTicketError 同构：配置类错误回 400 且**原文可见**（管理员要知道哪一项不合法），
// 其余回 500 且只回通用文案（不把 SQL 错误暴露给前端，但 SysLog 里保留）。
func writeRiskAdminError(c *gin.Context, err error, fallback string) {
	switch {
	case errors.Is(err, errRiskDBUnavailable):
		c.JSON(http.StatusServiceUnavailable, gin.H{"message": errRiskDBUnavailable.Error()})
	case errors.Is(err, service.ErrInvalidRiskWecomWebhook):
		c.JSON(http.StatusBadRequest, gin.H{"message": err.Error()})
	// 阈值类错误必须回 400 且原文可见：管理员要知道「为什么这个数不合法」
	// （尤其是占比填成 3 这种「看着像数其实越界」的情况）。
	case errors.Is(err, service.ErrRiskThresholdInvalid),
		errors.Is(err, service.ErrRiskThresholdUnknown),
		errors.Is(err, service.ErrRiskRuleUnknown),
		errors.Is(err, service.ErrRiskRuleInvalid),
		errors.Is(err, service.ErrRiskRuleDeleted):
		c.JSON(http.StatusBadRequest, gin.H{"message": err.Error()})
	// 非数值配置（ASN 名单 / 评估间隔）同样回 400 且原文可见：
	// 坏 ASN 与越界间隔都必须让运营看到「哪一项、为什么」，
	// 否则「保存了但规则还是不响」无法自查。
	case errors.Is(err, service.ErrRiskConfigInvalid),
		errors.Is(err, service.ErrRiskConfigUnknown):
		c.JSON(http.StatusBadRequest, gin.H{"message": err.Error()})
	case errors.Is(err, gorm.ErrRecordNotFound):
		c.JSON(http.StatusNotFound, gin.H{"message": "风控告警不存在"})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"message": fallback})
	}
}

// riskPagination 解析分页参数。非法值回落到默认（与管理端其它列表一致）。
func riskPagination(c *gin.Context) (int, int) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("pageSize", "20"))
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}
	return page, pageSize
}

// parseRiskTimeQuery 解析 `YYYY-MM-DD` 或 RFC3339 的时间筛选。
//
// endOfDay 为 true 时把纯日期推到次日零点（不含），这样 `createdTo=2026-11-13`
// 能覆盖 13 日整天，而不是只到 13 日 00:00:00。
func parseRiskTimeQuery(value string, endOfDay bool) (*time.Time, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil, nil
	}
	if parsed, err := time.ParseInLocation("2006-01-02", trimmed, time.Local); err == nil {
		if endOfDay {
			parsed = parsed.AddDate(0, 0, 1).Add(-time.Nanosecond)
		}
		return &parsed, nil
	}
	parsed, err := time.Parse(time.RFC3339, trimmed)
	if err != nil {
		return nil, fmt.Errorf("时间格式无效：%s", trimmed)
	}
	return &parsed, nil
}

// RiskWarningList 返回风控告警列表（管理员，只读）。
//
// 响应形态：{data: [...], total, page, pageSize}（与黑名单/返佣列表一致）。
func RiskWarningList(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireAdmin(c) {
		return
	}
	db, err := requireRiskAdminDB(c)
	if err != nil {
		writeRiskAdminError(c, err, "获取风控告警列表失败")
		return
	}
	notified, notifiedErr := parseOptionalBoolQuery(c.Query("notified"))
	if notifiedErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "筛选参数 notified 只能是 true 或 false"})
		return
	}
	severity := strings.TrimSpace(c.Query("severity"))
	switch severity {
	case "", entity.RiskSeverityLow, entity.RiskSeverityMedium, entity.RiskSeverityHigh:
	default:
		c.JSON(http.StatusBadRequest, gin.H{"message": "筛选参数 severity 只能是 low、medium 或 high"})
		return
	}
	createdFrom, fromErr := parseRiskTimeQuery(c.Query("createdFrom"), false)
	if fromErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "创建时间起（createdFrom）格式无效"})
		return
	}
	createdTo, toErr := parseRiskTimeQuery(c.Query("createdTo"), true)
	if toErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "创建时间止（createdTo）格式无效"})
		return
	}
	if createdFrom != nil && createdTo != nil && createdFrom.After(*createdTo) {
		c.JSON(http.StatusBadRequest, gin.H{"message": "创建时间范围无效：起始晚于结束"})
		return
	}
	page, pageSize := riskPagination(c)
	var userID int32
	if raw := strings.TrimSpace(c.Query("userId")); raw != "" {
		parsed, parseErr := strconv.ParseInt(raw, 10, 32)
		if parseErr != nil || parsed <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"message": "筛选参数 userId 无效"})
			return
		}
		userID = int32(parsed)
	}
	result, err := service.RiskWarningList(db, service.RiskWarningFilter{
		RuleID:      strings.TrimSpace(c.Query("ruleId")),
		Severity:    severity,
		UserID:      userID,
		Notified:    notified,
		CreatedFrom: createdFrom,
		CreatedTo:   createdTo,
		Page:        page,
		PageSize:    pageSize,
	})
	if err != nil {
		writeRiskAdminError(c, err, "获取风控告警列表失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result.Data, "total": result.Total, "page": result.Page, "pageSize": result.PageSize})
}

// RiskWarningDetail 返回单条风控告警（管理员，只读）。
//
// 它是 96 §4.3 消息里那条跳转链接的目标。
func RiskWarningDetail(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireAdmin(c) {
		return
	}
	db, err := requireRiskAdminDB(c)
	if err != nil {
		writeRiskAdminError(c, err, "获取风控告警详情失败")
		return
	}
	id, parseErr := strconv.ParseInt(c.Param("id"), 10, 64)
	if parseErr != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"message": "参数 id 无效"})
		return
	}
	detail, err := service.RiskWarningDetail(db, id)
	if err != nil {
		writeRiskAdminError(c, err, "获取风控告警详情失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": detail})
}

// RiskWecomSettings 返回风控 webhook 配置（管理员）。
//
// `webhookUrl` 恒为空、`preview` 是脱敏预览 —— 绝不回显凭据。
func RiskWecomSettings(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireAdmin(c) {
		return
	}
	db, err := requireRiskAdminDB(c)
	if err != nil {
		writeRiskAdminError(c, err, "获取企业微信风控告警配置失败")
		return
	}
	settings, err := service.GetRiskWecomSettings(db)
	if err != nil {
		writeRiskAdminError(c, err, "获取企业微信风控告警配置失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": settings})
}

// UpdateRiskWecomSettings 写入风控 webhook 配置（管理员）。
//
// ⚠️ 只写 `wecom_risk_*` 三键。工单那三键一个字节都不动（96 C3 判据 3）。
func UpdateRiskWecomSettings(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireAdmin(c) {
		return
	}
	var input service.UpdateRiskWecomSettingsInput
	if c.ShouldBindJSON(&input) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "参数错误"})
		return
	}
	db, err := requireRiskAdminDB(c)
	if err != nil {
		writeRiskAdminError(c, err, "保存企业微信风控告警配置失败")
		return
	}
	settings, err := service.UpdateRiskWecomSettings(db, input)
	if err != nil {
		writeRiskAdminError(c, err, "保存企业微信风控告警配置失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": settings})
}

// TestRiskWecomWebhook 用**风控配置**发一条测试消息（管理员）。
//
// 三个前置条件各自 400 且文案指明是哪一项（96 §4.2：两个输入框并排，
// 报错不指明框位会让管理员把风控的错怪到工单配置上）。
//
// ⚠️ 这里**绝不**在风控未配置时改用工单配置发送（96 C2）。
func TestRiskWecomWebhook(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireAdmin(c) {
		return
	}
	db, err := requireRiskAdminDB(c)
	if err != nil {
		writeRiskAdminError(c, err, "企业微信风控测试发送失败")
		return
	}
	config, err := service.RiskAlertConfig(db)
	if err != nil {
		writeRiskAdminError(c, err, "企业微信风控测试发送失败")
		return
	}
	if strings.TrimSpace(config.WebhookURL) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"message": "请先配置企业微信**风控**机器人 Webhook（与工单 Webhook 是两套独立配置）"})
		return
	}
	if !config.Enabled {
		c.JSON(http.StatusBadRequest, gin.H{"message": "请先启用企业微信风控通知"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	if err := riskAdminWebhookSend(ctx, config, "风控系统测试通知：Webhook 配置正常（这是风控告警通道，不是工单通道）。", config.MentionedList); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"message": "企业微信测试发送失败：" + service.TicketWebhookErrorMessage(err, config.WebhookURL)})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "测试通知已发送"})
}

// ════════════════════════════════════════════════════════════════════
// 风控阈值读写（本次新增的第 6/7 条路由）
//
// 背景：在此之前 `risk_rule_<ruleId>_threshold` 这些 system_settings 键
// **没有任何写入路径**（`UpdateSystemSettingInput` 是固定 struct、没有 risk_rules
// 写接口、前端故意不做输入框）。而 `riskRuleThreshold` 的三层兜底第一层读的就是
// 这些键 ⇒ 那一层永远读不到值，实际生效的永远是代码默认值。
// 这是「配置项存在但没有任何 UI/API 能写」的形态：运营以为能调，改了不生效，且不报错。
//
//	GET  /adapter-service/risk/thresholds               全部可调阈值 + 当前生效值
//	PUT  /adapter-service/risk/thresholds/:key          设置某个阈值
//	DELETE /adapter-service/risk/thresholds/:key        重置为代码默认值
//
// `:key` 走**白名单**（service.riskThresholdSpecs），不接受任意字符串 ——
// 否则一个手滑的请求就能往 system_settings 写任意键。
// ════════════════════════════════════════════════════════════════════

// RiskThresholdList 返回全部可调阈值及其当前生效值。
func RiskThresholdList(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireAdmin(c) {
		return
	}
	db, err := requireRiskAdminDB(c)
	if err != nil {
		writeRiskAdminError(c, err, "获取风控阈值失败")
		return
	}
	items, err := service.RiskThresholds(db)
	if err != nil {
		writeRiskAdminError(c, err, "获取风控阈值失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// updateRiskThresholdRequest 是设置阈值的请求体。
//
// 用指针是为了区分「没传」与「传了 0」：传 0 必须回 400（不能当成没传而静默忽略），
// 否则管理员把阈值填成 0 会看到「保存成功但值没变」。
type updateRiskThresholdRequest struct {
	Value *float64 `json:"value"`
}

// UpdateRiskThreshold 设置某个阈值的显式值。
func UpdateRiskThreshold(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireAdmin(c) {
		return
	}
	db, err := requireRiskAdminDB(c)
	if err != nil {
		writeRiskAdminError(c, err, "保存风控阈值失败")
		return
	}
	var input updateRiskThresholdRequest
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "参数错误：value 必须是数字"})
		return
	}
	if input.Value == nil {
		// 「非数字」在这里就会被 ShouldBindJSON 挡下；「缺字段」落到这里。
		c.JSON(http.StatusBadRequest, gin.H{"message": "参数错误：必须提供 value"})
		return
	}
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	result, err := service.UpdateRiskThresholdWithActor(db, c.Param("key"), *input.Value, operator.ID)
	if err != nil {
		writeRiskAdminError(c, err, "保存风控阈值失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"message": "已保存",
		"item":    result.Item,
	})
}

// ResetRiskThreshold 把阈值重置为代码默认值（删除显式配置的行）。
func ResetRiskThreshold(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireAdmin(c) {
		return
	}
	db, err := requireRiskAdminDB(c)
	if err != nil {
		writeRiskAdminError(c, err, "重置风控阈值失败")
		return
	}
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	result, err := service.ResetRiskThresholdWithActor(db, c.Param("key"), operator.ID)
	if err != nil {
		writeRiskAdminError(c, err, "重置风控阈值失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"message": "已重置为默认值",
		"item":    result.Item,
	})
}

// RiskRuleStateList 返回全部规则的启用状态与生效阈值。
//
// 与 RiskThresholdList 的分工：这里回答「这条规则开没开」，
// 那里回答「这条规则的阈值是多少」。两者都改 risk_rules，但可调列不同。
func RiskRuleStateList(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireAdmin(c) {
		return
	}
	db, err := requireRiskAdminDB(c)
	if err != nil {
		writeRiskAdminError(c, err, "获取风控规则状态失败")
		return
	}
	states, err := service.RiskRuleStates(db)
	if err != nil {
		writeRiskAdminError(c, err, "获取风控规则状态失败")
		return
	}
	rules, err := service.ListRiskRules(db)
	if err != nil {
		writeRiskAdminError(c, err, "获取风控规则失败")
		return
	}
	// Keep the historic `items` state response for existing clients while exposing the
	// complete editable records through `data`.
	c.JSON(http.StatusOK, gin.H{"items": states, "data": rules})
}

// RiskRuleTypeList returns the detector allowlist and its configuration schema.
func RiskRuleTypeList(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireAdmin(c) {
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": service.RiskRuleTypes()})
}

func CreateRiskRule(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireAdmin(c) {
		return
	}
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	var input service.RiskRuleInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "参数错误"})
		return
	}
	db, err := requireRiskAdminDB(c)
	if err != nil {
		writeRiskAdminError(c, err, "创建风控规则失败")
		return
	}
	record, err := service.CreateRiskRule(db, input, operator.ID)
	if err != nil {
		writeRiskAdminError(c, err, "创建风控规则失败")
		return
	}
	c.JSON(http.StatusCreated, gin.H{"data": record})
}

func UpdateRiskRule(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireAdmin(c) {
		return
	}
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	var input service.RiskRuleInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "参数错误"})
		return
	}
	db, err := requireRiskAdminDB(c)
	if err != nil {
		writeRiskAdminError(c, err, "保存风控规则失败")
		return
	}
	record, err := service.UpdateRiskRule(db, c.Param("ruleId"), input, operator.ID)
	if err != nil {
		writeRiskAdminError(c, err, "保存风控规则失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": record})
}

func DeleteRiskRule(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireAdmin(c) {
		return
	}
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	db, err := requireRiskAdminDB(c)
	if err != nil {
		writeRiskAdminError(c, err, "删除风控规则失败")
		return
	}
	if err := service.DeleteRiskRule(db, c.Param("ruleId"), operator.ID); err != nil {
		writeRiskAdminError(c, err, "删除风控规则失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "已删除"})
}

// setRiskRuleEnabledRequest 用指针区分「没传」与「传 false」（停用是最常见操作）。
type setRiskRuleEnabledRequest struct {
	Enabled *bool `json:"enabled"`
}

// SetRiskRuleEnabled 启用/停用某条规则。
func SetRiskRuleEnabled(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireAdmin(c) {
		return
	}
	db, err := requireRiskAdminDB(c)
	if err != nil {
		writeRiskAdminError(c, err, "保存风控规则状态失败")
		return
	}
	var input setRiskRuleEnabledRequest
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "参数错误：enabled 必须是布尔值"})
		return
	}
	if input.Enabled == nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "参数错误：必须提供 enabled"})
		return
	}
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	state, err := service.SetRiskRuleEnabledManaged(db, c.Param("ruleId"), *input.Enabled, operator.ID)
	if err != nil {
		writeRiskAdminError(c, err, "保存风控规则状态失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "已保存", "item": state})
}

// ════════════════════════════════════════════════════════════════════
// 风控的**非数值**配置读写（ASN 名单 / 评估间隔）
//
//	GET    /adapter-service/risk/config           全部非数值配置 + 当前生效值
//	PUT    /adapter-service/risk/config/:key      设置某项
//	DELETE /adapter-service/risk/config/:key      重置为「未配置」（回到代码默认值）
//
// # 为什么必须补这一组（这是本次审计发现的**真实缺口**，不是锦上添花）
//
// 风控有 15 项数值阈值走 `/risk/thresholds`（有完整 UI），但另外**两类可调项
// 在此之前没有任何写入路径**，而它们的缺失会让规则**静默不工作**：
//
//  1. `risk_proxy_asn_list` —— R10「代理IP登录」的 ASN 名单。
//     `collectProxyIPLoginCandidates` 在名单为空时**直接 return，连查询都不做**
//     （刻意的「宁可漏报不要误报」）。而它零写接口 ⇒ 这条规则**永远**不会告警。
//     更明确的证据：`ValidateProxyASNList`（保存时的严格校验）当时**零生产调用方**，
//     只有 _test.go 调它 —— 「保存严格 / 读取宽容」这套设计根本没接线。
//
//  2. `risk_evaluate_interval_minutes` —— 判定任务的评估间隔。
//     只有 `resolveRiskEvaluateInterval` 读它，运营要改只能直接动数据库；
//     而填超过 1440 会让评估**比预期更频繁**（解析失败回落 10 分钟），
//     这个方向与「调低频率」的意图相反，且只打一条 SysWarn。
//
// # 为什么不复用 /risk/thresholds
//
// 那条接口的值类型是 `float64`（`updateRiskThresholdRequest.Value *float64`），
// ASN 名单是字符串列表，塞进去只会得到 JSON 解析 400。
// 所以**数值归阈值、文本归配置**，两条路径各自一套校验，互不污染。
//
// `:key` 与阈值一样走**白名单**（service.riskConfigSpecs），不接受任意字符串。
// ════════════════════════════════════════════════════════════════════

// RiskConfigList 返回全部非数值配置项及其当前生效值。
func RiskConfigList(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireAdmin(c) {
		return
	}
	db, err := requireRiskAdminDB(c)
	if err != nil {
		writeRiskAdminError(c, err, "获取风控配置失败")
		return
	}
	items, err := service.RiskConfigs(db)
	if err != nil {
		writeRiskAdminError(c, err, "获取风控配置失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": items})
}

// updateRiskConfigRequest 是设置非数值配置的请求体。
//
// 用指针是为了区分「没传」与「传了空串」：
// 空串对 ASN 名单是**合法值**（= 关闭规则），对间隔是**重置**语义。
// 若用裸 string，「缺字段」会被静默当成「清空」—— 一次手滑的请求就能关掉 R10。
type updateRiskConfigRequest struct {
	Value *string `json:"value"`
}

// UpdateRiskConfig 设置某项非数值配置。
func UpdateRiskConfig(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireAdmin(c) {
		return
	}
	db, err := requireRiskAdminDB(c)
	if err != nil {
		writeRiskAdminError(c, err, "保存风控配置失败")
		return
	}
	var input updateRiskConfigRequest
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "参数错误：value 必须是字符串"})
		return
	}
	if input.Value == nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "参数错误：必须提供 value（留空请显式传空串或调用重置）"})
		return
	}
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	result, err := service.UpdateRiskConfigWithActor(db, c.Param("key"), *input.Value, operator.ID)
	if err != nil {
		writeRiskAdminError(c, err, "保存风控配置失败")
		return
	}
	message := "已保存"
	if result.Reset {
		message = "已清空并回到默认值"
	}
	c.JSON(http.StatusOK, gin.H{"message": message, "item": result.Item})
}

// ResetRiskConfig 把某项非数值配置重置为「未配置」（删除显式行）。
func ResetRiskConfig(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !requireAdmin(c) {
		return
	}
	db, err := requireRiskAdminDB(c)
	if err != nil {
		writeRiskAdminError(c, err, "重置风控配置失败")
		return
	}
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	result, err := service.ResetRiskConfigWithActor(db, c.Param("key"), operator.ID)
	if err != nil {
		writeRiskAdminError(c, err, "重置风控配置失败")
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "已重置为默认值", "item": result.Item})
}
