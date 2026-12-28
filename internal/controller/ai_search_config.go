package controller

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/registry/dbqueue"
	"github.com/itihey/tikuAdapter/internal/registry/manager"
	internalsearch "github.com/itihey/tikuAdapter/internal/search"
	"github.com/itihey/tikuAdapter/internal/service"
	pkgerrors "github.com/itihey/tikuAdapter/pkg/errors"
	"github.com/itihey/tikuAdapter/pkg/model"
)

var updateAISearchConfig = func(input service.UpdateAISearchConfigInput) (service.AISearchConfigView, error) {
	return service.UpdateAISearchConfigWithDB(manager.GetManager().GetDB(), input)
}

type aiSearchTestInput struct {
	BaseURL        string `json:"baseUrl"`
	APIKey         string `json:"apiKey"`
	Model          string `json:"model"`
	Prompt         string `json:"prompt"`
	requestContext context.Context
}

var errAITestAccount = errors.New("请为当前 AI 服务地址填写密钥和测试模型")

var runAISearchDebug = func(input aiSearchTestInput) ([][]string, internalsearch.AISearchDebugResult, error) {
	query := url.Values{}
	if strings.TrimSpace(input.BaseURL) != "" {
		query.Set("url", strings.TrimSpace(input.BaseURL))
	}
	if strings.TrimSpace(input.APIKey) != "" {
		query.Set("key", strings.TrimSpace(input.APIKey))
	}
	if strings.TrimSpace(input.Model) != "" {
		query.Set("model", strings.TrimSpace(input.Model))
	}

	resolved, err := service.BuildAIAdminPreviewWithDB(withDatabasePriority(manager.GetManager().GetDB(), input.requestContext, dbqueue.PriorityLow), query)
	if err != nil {
		return nil, internalsearch.AISearchDebugResult{}, err
	}
	// An incomplete client returns an empty result without dispatching.
	// Never report that as a successful connectivity check.
	if !service.IsAISearchConfigUsable(resolved.Config) {
		return nil, internalsearch.AISearchDebugResult{}, errAITestAccount
	}
	client := &internalsearch.ChatGptClient{
		Context:               input.requestContext,
		Enable:                true,
		APIKey:                resolved.Config.APIKey,
		BaseURL:               resolved.Config.BaseURL,
		Model:                 resolved.Config.Model,
		BackupModel:           resolved.Config.BackupModel,
		Prompt:                strings.TrimSpace(input.Prompt),
		Temperature:           0,
		TopP:                  0,
		MaxAISearchModelCalls: resolved.Config.MaxAISearchModelCalls,
		MaxAISearches:         resolved.Config.MaxAISearches,
		MaxAISearchRetries:    resolved.Config.MaxAISearchRetries,
		MaxAIWebReads:         resolved.Config.MaxAIWebReads,
		SearchTool:            service.BuildUAPISearchToolWithDB(withDatabasePriority(manager.GetManager().GetDB(), input.requestContext, dbqueue.PriorityLow)),
		TikuSearchTool:        service.BuildAITikuSearchToolWithDB(withDatabasePriority(manager.GetManager().GetDB(), input.requestContext, dbqueue.PriorityLow)),
		ContextCompression:    service.BuildAIContextCompressionConfigWithDB(withDatabasePriority(manager.GetManager().GetDB(), input.requestContext, dbqueue.PriorityLow), resolved.Config),
	}
	if strings.TrimSpace(client.Prompt) == "" {
		client.Prompt = resolved.Config.Prompt
	}
	return client.SearchAnswerDebug(model.SearchRequest{Question: aiSearchConnectivityQuestion})
}

func AISearchConfigDetail(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}
	config, err := service.GetAISearchConfigWithDB(withDatabasePriority(manager.GetManager().GetDB(), databaseRequestContext(c), dbqueue.PriorityLow))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"message": "获取 AI 搜索配置失败",
		})
		return
	}

	c.JSON(http.StatusOK, config)
}

func AISearchModels(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}
	models, err := service.ListAISearchModelsWithDB(withDatabasePriority(manager.GetManager().GetDB(), databaseRequestContext(c), dbqueue.PriorityLow), c.Request.URL.Query())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"message": "获取 AI 模型列表失败",
		})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"models": models,
	})
}

// aiSearchConnectivityQuestion 是「hello 连通性测试」实际发给模型的问题。
//
// 为什么不是字面上的 "hello"（2026-12-05 修正）：
// 这个测试走的是**完整搜题链路**（SearchAnswerDebug，同样的系统提示词、
// 同样的 {"answers":[...]} 契约、同样的答案归一化）。提示词里明确写着
// 「缺少关键证据、无法完整且唯一确认时，只返回 {"answers":[]}，不猜测」，
// 而 "hello" 根本不是一道题 —— 模型忠实地返回空数组，链路随即报
// ErrTargetNoAnswer（"对方没有答案"），接口 500「AI 搜索测试失败」。
// 于是**模型完全正常时，连通性测试也必然失败**，运营无从判断配置对错。
//
// 换成一道答案唯一、不依赖任何外部知识的题：模型能答出来才说明
// 「地址 + 密钥 + 模型名 + 流式解析 + 答案解析」整条链路是通的。
const aiSearchConnectivityQuestion = "连通性自检：1 加 1 等于多少？请直接给出结果。"

// TestAISearchConfig 只验证「配置可用」，所以对空答案单独放宽。
//
// 语义边界（重要）：
//   - 上游错误（鉴权失败/模型不存在/超时/流式解析失败）→ 仍然 500，运营必须看到；
//   - 模型可达且返回了合法空数组 → 200 + note，明确说明「链路通，但模型未作答」。
//
// 为什么不能把空答案也算 500：ErrTargetNoAnswer 在搜题主链路里的含义是
// 「这次没搜到」，那是**正常结果**（用户界面会提示换个问法），不是服务故障；
// 把它当 500 会让管理端的连通性测试永远红着，反而掩盖真正的配置错误。
func TestAISearchConfig(c *gin.Context) {
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	if !isAdminUser(&operator) {
		c.JSON(http.StatusForbidden, gin.H{"message": "无权限测试 AI 搜索配置"})
		return
	}

	var input aiSearchTestInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"message": "参数错误"})
		return
	}

	clearAIResponseWriteDeadline(c)
	input.requestContext = c.Request.Context()
	answers, debug, err := runAISearchDebug(input)
	if errors.Is(err, errAITestAccount) {
		c.JSON(http.StatusBadRequest, gin.H{"message": err.Error()})
		return
	}
	note := ""
	if err != nil {
		if !errors.Is(err, pkgerrors.ErrTargetNoAnswer) {
			c.JSON(http.StatusInternalServerError, gin.H{"message": "AI 搜索测试失败"})
			return
		}
		// 链路通了、模型也回了，只是没给出答案（它认为这不是一道题）。
		note = "模型可正常调用，但对内置连通性问题未给出答案；可查看下方原始响应确认实际输出。"
	}

	flattened := make([]string, 0)
	for _, group := range answers {
		flattened = append(flattened, group...)
	}

	c.JSON(http.StatusOK, gin.H{
		"answers":     flattened,
		"endpoint":    debug.Endpoint,
		"requestBody": debug.RequestBody,
		"rawResponse": debug.RawResponse,
		"usage":       debug.Usage,
		"note":        note,
	})
}

// AISearchConfigPricingStatus 返回当前 AI 配置里哪些模型还没有价格，
// 供管理页提示管理员去「模型价格表」补价。
func AISearchConfigPricingStatus(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}

	status, err := service.InspectAISearchModelPricingWithDB(withDatabasePriority(manager.GetManager().GetDB(), databaseRequestContext(c), dbqueue.PriorityLow))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"message": "获取模型定价状态失败",
		})
		return
	}

	c.JSON(http.StatusOK, status)
}

func UpdateAISearchConfig(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}
	var input service.UpdateAISearchConfigInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"message": "参数错误",
		})
		return
	}

	config, err := updateAISearchConfig(input)
	if err != nil {
		if errors.Is(err, service.ErrAIContextCompressionSettingsInvalid) || errors.Is(err, service.ErrInvalidAISearchCount) || errors.Is(err, service.ErrAISearchEndpointKey) || errors.Is(err, service.ErrAIBillingSettingsInvalid) {
			c.JSON(http.StatusBadRequest, gin.H{"message": err.Error()})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{
			"message": "更新 AI 搜索配置失败",
		})
		return
	}

	// 模型 / Prompt / 地址变了，之前缓存的答案可能由旧配置产生，必须作废。
	invalidateSearchResultCaches("update_ai_search_config")

	c.JSON(http.StatusOK, config)
}
