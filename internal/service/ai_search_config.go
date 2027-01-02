package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	internalsearch "github.com/itihey/tikuAdapter/internal/search"
	"github.com/itihey/tikuAdapter/internal/uapi"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"github.com/itihey/tikuAdapter/pkg/util"
	"gorm.io/gorm"
)

const aiSearchUAPIToolTimeout = 30 * time.Second
const aiImageOCRUAPITimeout = 60 * time.Second

// BuildUAPISearchToolWithDB constructs the optional web-search/web-read tool for AI.
// The UAPI key stays server-side; invalid or missing keys disable the tool
// rather than turning a normal AI answer into an avoidable configuration error.
func BuildUAPISearchToolWithDB(db *gorm.DB) internalsearch.AISearchTool {
	key := strings.TrimSpace(GetUAPIAPIKeyWithDB(db))
	if !strings.HasPrefix(key, "uapi-") || len(key) <= len("uapi-") {
		return nil
	}
	return uapi.NewClient(key).
		SetTimeout(aiSearchUAPIToolTimeout).
		SetMaxRetries(0)
}

// Legacy read-only field on AI settings. The script base price still uses
// GetTikuSearchPricePerCallWithDB, which intentionally reads the direct price.
func getAILocalLookupPrice(db *gorm.DB) float64 {
	var local entity.SearchAccountConfig
	if db == nil || db.Where("provider = ?", "local").Limit(1).Find(&local).Error != nil {
		return 0
	}
	if local.AICallEnabled == nil {
		return NormalizeSearchAccountFlatPrice(local.FlatPrice)
	}
	return NormalizeSearchAccountFlatPrice(local.AIFlatPrice)
}

func BuildAITikuSearchToolWithDB(db *gorm.DB) internalsearch.AITikuSearchTool {
	if db == nil {
		return nil
	}
	rows, err := ListSearchAccountConfigsWithDB(db)
	if err != nil {
		return nil
	}
	return BuildAITikuChannels(db, rows)
}

func BuildAITikuChannels(db *gorm.DB, rows []SearchAccountConfigView) internalsearch.AITikuSearchTool {
	var channels []internalsearch.AITikuChannel
	for _, v := range rows {
		if !v.AICallEnabled || v.Provider == aiSearchAccountProvider || (v.TokenKey != "" && strings.TrimSpace(v.TokenValue) == "") {
			continue
		}
		spec := internalsearch.AITikuChannel{Provider: v.Provider, Label: v.ProviderLabel, Price: v.AIFlatPrice, Limit: v.AIMaxCallsPerQuestion}
		if v.Provider == "local" {
			if db == nil || !db.Migrator().HasTable(&entity.Tiku{}) {
				continue
			}
			spec.Tool = internalsearch.NewDBTikuSearchTool(db)
		} else {
			lookup := internalsearch.RemoteChannel(v.Provider, v.TokenValue, v.Template, v.ConfirmedOrigin)
			if lookup == nil {
				continue
			}
			if v.Template != nil {
				spec.Validate = v.Template.ValidateRequest
			}
			spec.Tool = internalsearch.NewRemoteTikuTool(lookup, v.ProviderLabel)
		}
		channels = append(channels, spec)
	}
	return internalsearch.NewAITikuChannels(channels)
}

// BuildUAPIImageOCRProviderWithDB creates an OCR provider for explicit OCR
// tools and opt-in AI answers. The configured unit price only
// controls the billing amount; a zero price still produces a visible 0-yuan
// OCR billing detail for auditability.
func BuildUAPIImageOCRProviderWithDB(db *gorm.DB) internalsearch.AIImageOCRProvider {
	key := strings.TrimSpace(GetUAPIAPIKeyWithDB(db))
	if !strings.HasPrefix(key, "uapi-") || len(key) <= len("uapi-") {
		return nil
	}
	client := uapi.NewClient(key).SetTimeout(aiImageOCRUAPITimeout).SetMaxRetries(0)
	return func(ctx context.Context, _, imageName, contentType string, image []byte) (string, error) {
		if strings.TrimSpace(imageName) == "" {
			imageName = imageNameForContentType(contentType)
		}
		result, err := client.ImageOCR(ctx, uapi.ImageOCRRequest{
			Image:        image,
			ImageName:    imageName,
			NeedLocation: false,
			// OCR is only used to supplement the model prompt; avoid paying for
			// coordinate and Markdown payloads that are not consumed here.
			ReturnMarkdown: false,
			EnableCLS:      false,
		})
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(result.PlainText), nil
	}
}

// BuildCachedUAPIImageOCRProviderWithDB adds persistent URL/image fingerprint
// caching around the regular UAPI OCR provider.
func BuildCachedUAPIImageOCRProviderWithDB(db *gorm.DB) internalsearch.AIImageOCRCacheProvider {
	return cacheAIImageOCRProviderWithDB(db, BuildUAPIImageOCRProviderWithDB(db))
}

// BuildAnswerOCRProvider keeps the answer setting independent of manual OCR
// tools. A nil provider skips both cache reads and billable OCR requests.
func (cfg AISearchRequestConfig) BuildAnswerOCRProvider(db *gorm.DB) internalsearch.AIImageOCRCacheProvider {
	if !cfg.ImageOCREnabled {
		return nil
	}
	return BuildCachedUAPIImageOCRProviderWithDB(db)
}

func imageNameForContentType(contentType string) string {
	switch strings.ToLower(strings.TrimSpace(contentType)) {
	case "image/jpeg":
		return "image.jpg"
	case "image/gif":
		return "image.gif"
	case "image/webp":
		return "image.webp"
	case "image/bmp":
		return "image.bmp"
	default:
		return "image.png"
	}
}

type AISearchConfigView struct {
	Enabled                          bool                           `json:"enabled"`
	ProviderCallEnabled              bool                           `json:"providerCallEnabled"`
	BaseURL                          string                         `json:"baseUrl"`
	APIKey                           string                         `json:"apiKey"`
	Model                            string                         `json:"model"`
	BackupModel                      string                         `json:"backupModel"`
	ManualModels                     []string                       `json:"manualModels"`
	Prompt                           string                         `json:"prompt"`
	Remark                           string                         `json:"remark"`
	Temperature                      float64                        `json:"temperature"`
	TopP                             float64                        `json:"topP"`
	MaxAISearchModelCalls            int                            `json:"maxAISearchModelCalls"`
	MaxAISearches                    int                            `json:"maxAISearches"`
	MaxAISearchRetries               int                            `json:"maxAISearchRetries"`
	SearchPricePerCall               float64                        `json:"searchPricePerCall"`
	MaxAIWebReads                    int                            `json:"maxAIWebReads"`
	WebReadPricePerCall              float64                        `json:"webReadPricePerCall"`
	ImageOCREnabled                  bool                           `json:"imageOCREnabled"`
	ImageOCRPricePerCall             float64                        `json:"imageOCRPricePerCall"`
	TikuSearchPricePerCall           float64                        `json:"tiku_search_price_per_call"`
	AIBillingStrategy                string                         `json:"aiBillingStrategy"`
	EnableAIStagedTokenBilling       bool                           `json:"enableAIStagedTokenBilling"`
	SmoothAIStagedTokenMultiplier    bool                           `json:"smoothAIStagedTokenMultiplier"`
	StagedTokenMultiplierPoints      []AIStagedTokenMultiplierPoint `json:"stagedTokenMultiplierPoints"`
	ProgressiveBillingConfig         AIProgressiveBillingConfig     `json:"progressiveBillingConfig"`
	ContextCompressionEnabled        bool                           `json:"contextCompressionEnabled"`
	UseRemoteContextCompression      bool                           `json:"useRemoteContextCompression"`
	ContextCompressionTriggerPercent int                            `json:"contextCompressionTriggerPercent"`
	ContextCompressionTargetPercent  int                            `json:"contextCompressionTargetPercent"`
	ContextCompressionMaxAttempts    int                            `json:"contextCompressionMaxAttempts"`
	ContextCompressionOrder          []string                       `json:"contextCompressionOrder"`
}

type UpdateAISearchConfigInput struct {
	Enabled                          bool                            `json:"enabled"`
	BaseURL                          string                          `json:"baseUrl"`
	APIKey                           string                          `json:"apiKey"`
	Model                            string                          `json:"model"`
	BackupModel                      *string                         `json:"backupModel,omitempty"`
	ManualModels                     []string                        `json:"manualModels"`
	Prompt                           string                          `json:"prompt"`
	Remark                           string                          `json:"remark"`
	Temperature                      float64                         `json:"temperature"`
	TopP                             float64                         `json:"topP"`
	MaxAISearchModelCalls            int                             `json:"maxAISearchModelCalls"`
	MaxAISearches                    int                             `json:"maxAISearches"`
	MaxAISearchRetries               int                             `json:"maxAISearchRetries"`
	SearchPricePerCall               *float64                        `json:"searchPricePerCall,omitempty"`
	MaxAIWebReads                    int                             `json:"maxAIWebReads"`
	WebReadPricePerCall              *float64                        `json:"webReadPricePerCall,omitempty"`
	ImageOCREnabled                  *bool                           `json:"imageOCREnabled,omitempty"`
	ImageOCRPricePerCall             *float64                        `json:"imageOCRPricePerCall,omitempty"`
	TikuSearchPricePerCall           *float64                        `json:"tiku_search_price_per_call,omitempty"`
	AIBillingStrategy                *string                         `json:"aiBillingStrategy,omitempty"`
	EnableAIStagedTokenBilling       *bool                           `json:"enableAIStagedTokenBilling,omitempty"`
	SmoothAIStagedTokenMultiplier    *bool                           `json:"smoothAIStagedTokenMultiplier,omitempty"`
	StagedTokenMultiplierPoints      *[]AIStagedTokenMultiplierPoint `json:"stagedTokenMultiplierPoints,omitempty"`
	ProgressiveBillingConfig         *AIProgressiveBillingConfig     `json:"progressiveBillingConfig,omitempty"`
	ContextCompressionEnabled        *bool                           `json:"contextCompressionEnabled,omitempty"`
	UseRemoteContextCompression      *bool                           `json:"useRemoteContextCompression,omitempty"`
	ContextCompressionTriggerPercent *int                            `json:"contextCompressionTriggerPercent,omitempty"`
	ContextCompressionTargetPercent  *int                            `json:"contextCompressionTargetPercent,omitempty"`
	ContextCompressionMaxAttempts    *int                            `json:"contextCompressionMaxAttempts,omitempty"`
	ContextCompressionOrder          *[]string                       `json:"contextCompressionOrder,omitempty"`
}

type AISearchRequestConfig struct {
	BaseURL                          string
	APIKey                           string
	Model                            string
	BackupModel                      string
	Prompt                           string
	Temperature                      float64
	TopP                             float64
	MaxAISearchModelCalls            int
	MaxAISearches                    int
	MaxAISearchRetries               int
	SearchPricePerCall               float64
	MaxAIWebReads                    int
	WebReadPricePerCall              float64
	ImageOCREnabled                  bool
	ImageOCRPricePerCall             float64
	TikuSearchPricePerCall           float64
	ContextCompressionEnabled        bool
	UseRemoteContextCompression      bool
	ContextCompressionTriggerPercent int
	ContextCompressionTargetPercent  int
	ContextCompressionMaxAttempts    int
	ContextCompressionOrder          []string
}

type ResolvedAISearchConfig struct {
	Config             AISearchRequestConfig `json:"config"`
	UsedDefaultAccount bool                  `json:"usedDefaultAccount"`
}

// AISearchModelPricingStatus 描述当前 AI 配置所用模型的定价情况。
// 未配置价格的模型会按 0 计费，因此需要显式提示管理员去模型价格表补价。
type AISearchModelPricingStatus struct {
	// ConfiguredModel 是当前生效的默认模型名。
	ConfiguredModel string `json:"configuredModel"`
	// ConfiguredModelPriced 表示 ConfiguredModel 是否已在价格表中配置。
	ConfiguredModelPriced bool `json:"configuredModelPriced"`
	// UnpricedModels 是所有已配置但缺少价格的模型。
	UnpricedModels []string `json:"unpricedModels"`
	// HasUnpricedModel 便于前端直接判断是否需要展示提示。
	HasUnpricedModel bool `json:"hasUnpricedModel"`
}

type openAIModelsResponse struct {
	Data []struct {
		ID string `json:"id"`
	} `json:"data"`
}

// defaultAISearchPrompt 统一复用搜索客户端的默认提示词，
// 避免 service 与 search 两份副本内容漂移，导致配置页显示与实际生效的提示词不一致。
func defaultAISearchPrompt() string {
	return internalsearch.DefaultAISearchPrompt()
}

// InspectAISearchModelPricingWithDB 检查「默认模型 + 模型列表」里哪些模型没有配置价格。
// 结果用于管理页提示，以及调用方在账单里看到 0 元时的排查依据。
func InspectAISearchModelPricingWithDB(db *gorm.DB) (AISearchModelPricingStatus, error) {
	status := AISearchModelPricingStatus{UnpricedModels: []string{}}

	config, exists, err := getAISearchConfigRecord(db)
	if err != nil {
		return status, err
	}
	if !exists {
		return status, nil
	}

	configuredModel := strings.TrimSpace(config.Model)
	status.ConfiguredModel = configuredModel

	candidates := make([]string, 0, 8)
	if configuredModel != "" {
		candidates = append(candidates, configuredModel)
	}
	if backupModel := strings.TrimSpace(config.BackupModel); backupModel != "" {
		candidates = append(candidates, backupModel)
	}
	manualModels, err := unmarshalAISearchManualModels(config.ManualModels)
	if err != nil {
		return status, err
	}
	candidates = append(candidates, manualModels...)
	candidates = normalizeAISearchManualModels(candidates)

	seen := make(map[string]struct{}, len(candidates))
	for _, modelName := range candidates {
		_, found, resolveErr := ResolveAIModelTokenPriceWithDB(db, modelName)
		if resolveErr != nil {
			return status, resolveErr
		}
		if found {
			if modelName == configuredModel {
				status.ConfiguredModelPriced = true
			}
			continue
		}
		key := strings.ToLower(modelName)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		status.UnpricedModels = append(status.UnpricedModels, modelName)
	}

	status.HasUnpricedModel = len(status.UnpricedModels) > 0
	return status, nil
}

func GetAISearchConfigWithDB(db *gorm.DB) (AISearchConfigView, error) {
	config, exists, err := getAISearchConfigRecord(db)
	if err != nil {
		return AISearchConfigView{}, err
	}
	if !exists {
		maxModelCalls, maxSearches := GetAISearchBudgetsWithDB(db)
		stagedBilling := GetAIStagedTokenBillingSettingsWithDB(db)
		compression := GetAIContextCompressionSettingsWithDB(db)
		return AISearchConfigView{
			ProviderCallEnabled:              IsSearchProviderCallEnabledWithDB(db, aiSearchAccountProvider),
			Prompt:                           defaultAISearchPrompt(),
			Temperature:                      0,
			TopP:                             0,
			MaxAISearchModelCalls:            maxModelCalls,
			MaxAISearches:                    maxSearches,
			MaxAISearchRetries:               GetAISearchRetriesWithDB(db),
			SearchPricePerCall:               GetAISearchPricePerCallWithDB(db),
			MaxAIWebReads:                    getPositiveIntSystemSetting(db, MaxAIWebReadsSettingKey, DefaultMaxAIWebReads),
			WebReadPricePerCall:              GetWebReadPricePerCallWithDB(db),
			ImageOCREnabled:                  getBoolSystemSetting(db, ImageOCREnabledSettingKey),
			ImageOCRPricePerCall:             GetImageOCRPricePerCallWithDB(db),
			TikuSearchPricePerCall:           getAILocalLookupPrice(db),
			AIBillingStrategy:                stagedBilling.EffectiveStrategy(),
			EnableAIStagedTokenBilling:       stagedBilling.Enabled,
			SmoothAIStagedTokenMultiplier:    stagedBilling.SmoothFactor,
			StagedTokenMultiplierPoints:      cloneAIStagedTokenMultiplierPoints(stagedBilling.MultiplierPoints),
			ProgressiveBillingConfig:         CloneAIProgressiveBillingConfig(stagedBilling.Progressive),
			ContextCompressionEnabled:        compression.Enabled,
			UseRemoteContextCompression:      compression.UseRemote,
			ContextCompressionTriggerPercent: compression.TriggerPercent,
			ContextCompressionTargetPercent:  compression.TargetPercent,
			ContextCompressionMaxAttempts:    compression.MaxAttempts,
			ContextCompressionOrder:          append([]string(nil), compression.Order...),
		}, nil
	}
	return buildAISearchConfigView(db, config)
}

var ErrAISearchEndpointKey = errors.New("更换 AI 服务地址时，请为新地址填写密钥或明确清空旧密钥")

func UpdateAISearchConfigWithDB(db *gorm.DB, input UpdateAISearchConfigInput) (AISearchConfigView, error) {
	if err := validateAISearchCountInputs(input.MaxAISearchModelCalls, input.MaxAISearches, input.MaxAISearchRetries, input.MaxAIWebReads); err != nil {
		return AISearchConfigView{}, err
	}
	if _, err := mergeAIContextCompressionSettings(db, input); err != nil {
		return AISearchConfigView{}, err
	}
	if input.SearchPricePerCall != nil {
		price := *input.SearchPricePerCall
		if price < 0 || math.IsNaN(price) || math.IsInf(price, 0) {
			return AISearchConfigView{}, errors.New("联网搜索单价必须是大于或等于 0 的有效金额")
		}
	}
	config, _, err := getAISearchConfigRecord(db)
	if err != nil {
		return AISearchConfigView{}, err
	}
	if config.Provider == "" {
		config.Provider = aiSearchAccountProvider
	}
	// Validate before changing any prices. Blank and masked inputs preserve
	// credentials only when editing the same normalized service endpoint.
	endpoint := normalizeAISearchBaseURL(input.BaseURL)
	key := mergeSecretInput(input.APIKey, config.APIKey)
	preserveKey := key != "" && strings.TrimSpace(key) == strings.TrimSpace(config.APIKey)
	if preserveKey && endpoint != normalizeAISearchBaseURL(config.BaseURL) && !sameAISearchEndpoint(endpoint, config.BaseURL, true) {
		return AISearchConfigView{}, ErrAISearchEndpointKey
	}
	if input.AIBillingStrategy != nil {
		if _, err := NormalizeAIBillingStrategy(*input.AIBillingStrategy); err != nil {
			return AISearchConfigView{}, err
		}
	}
	if input.StagedTokenMultiplierPoints != nil {
		if _, err := NormalizeAIStagedTokenMultiplierPoints(*input.StagedTokenMultiplierPoints); err != nil {
			return AISearchConfigView{}, err
		}
	}
	if input.ProgressiveBillingConfig != nil {
		if _, err := NormalizeAIProgressiveBillingConfig(*input.ProgressiveBillingConfig); err != nil {
			return AISearchConfigView{}, err
		}
	}
	if input.WebReadPricePerCall != nil {
		if err := SetWebReadPricePerCallWithDB(db, *input.WebReadPricePerCall); err != nil {
			return AISearchConfigView{}, err
		}
	}
	if input.ImageOCRPricePerCall != nil {
		if err := SetImageOCRPricePerCallWithDB(db, *input.ImageOCRPricePerCall); err != nil {
			return AISearchConfigView{}, err
		}
	}
	// Legacy AI payloads may still contain tiku_search_price_per_call. The
	// authoritative local tariff is now maintained in default account config.
	if err := SetAIBillingSettingsWithDB(
		db,
		input.AIBillingStrategy,
		input.EnableAIStagedTokenBilling,
		input.SmoothAIStagedTokenMultiplier,
		input.StagedTokenMultiplierPoints,
		input.ProgressiveBillingConfig,
	); err != nil {
		return AISearchConfigView{}, err
	}

	manualModels := normalizeAISearchManualModels(input.ManualModels)
	manualModelsJSON, err := marshalAISearchManualModels(manualModels)
	if err != nil {
		return AISearchConfigView{}, err
	}

	config.Enabled = input.Enabled
	config.BaseURL = endpoint
	config.APIKey = key
	config.Model = strings.TrimSpace(input.Model)
	if input.BackupModel != nil {
		config.BackupModel = strings.TrimSpace(*input.BackupModel)
		if config.BackupModel == config.Model {
			config.BackupModel = ""
		}
	}
	config.ManualModels = manualModelsJSON
	config.Prompt = strings.TrimSpace(input.Prompt)
	if internalsearch.EffectiveAISearchPrompt(config.Prompt) == defaultAISearchPrompt() {
		// The settings form submits the displayed built-in text when other fields change.
		config.Prompt = ""
	}
	config.Remark = strings.TrimSpace(input.Remark)
	config.Temperature = 0
	config.TopP = 0

	if err := db.Save(&config).Error; err != nil {
		return AISearchConfigView{}, err
	}
	if input.SearchPricePerCall != nil {
		if err := SetAISearchPricePerCallWithDB(db, *input.SearchPricePerCall); err != nil {
			return AISearchConfigView{}, err
		}
	}
	if input.MaxAISearchModelCalls > 0 || input.MaxAISearches > 0 {
		if err := SetAISearchBudgetsWithDB(db, input.MaxAISearchModelCalls, input.MaxAISearches); err != nil {
			return AISearchConfigView{}, err
		}
	}
	if input.MaxAISearchRetries > 0 {
		if err := SetAISearchRetriesWithDB(db, input.MaxAISearchRetries); err != nil {
			return AISearchConfigView{}, err
		}
	}
	if input.MaxAIWebReads > 0 {
		if err := saveSystemSettingValue(db, MaxAIWebReadsSettingKey, strconv.Itoa(normalizeAISearchBudgetForKey(input.MaxAIWebReads, MaxAIWebReadsSettingKey)), "AI 搜索网页读取最大次数"); err != nil {
			return AISearchConfigView{}, err
		}
	}

	if err := saveAIContextCompressionSettingsWithDB(db, input); err != nil {
		return AISearchConfigView{}, err
	}
	if input.ImageOCREnabled != nil {
		if err := saveSystemSettingValue(db, ImageOCREnabledSettingKey, strconv.FormatBool(*input.ImageOCREnabled), "AI 答题时使用图片 OCR 辅助识别"); err != nil {
			return AISearchConfigView{}, err
		}
	}
	return buildAISearchConfigView(db, config)
}

// Admins can change the compatible API path on their configured service.
// Ordinary requests may only inherit a key for the original API base (with
// the same optional /v1 suffix supported by the inference and model clients).
func sameAISearchEndpoint(target, saved string, adminPreview bool) bool {
	a, err := url.Parse(target)
	if err != nil {
		return false
	}
	b, err := url.Parse(saved)
	if err != nil || !internalsearch.SameModelOrigin(a, b) {
		return false
	}
	base := func(u *url.URL) string { return strings.TrimSuffix(strings.TrimRight(u.EscapedPath(), "/"), "/v1") }
	return adminPreview || (base(a) == base(b) && a.RawQuery == b.RawQuery && a.Fragment == b.Fragment)
}

func BuildAIAdminPreviewWithDB(db *gorm.DB, query url.Values) (ResolvedAISearchConfig, error) {
	return buildAISearchRequestConfig(db, query, true, true, true)
}

func BuildAISearchRequestConfigWithDB(db *gorm.DB, query url.Values, allowDefaultAccount bool, explicitConfigAllowed ...bool) (ResolvedAISearchConfig, error) {
	allowExplicit := allowDefaultAccount
	if len(explicitConfigAllowed) > 0 {
		allowExplicit = explicitConfigAllowed[0]
	}
	return buildAISearchRequestConfig(db, query, allowDefaultAccount, allowExplicit, false)
}

func buildAISearchRequestConfig(db *gorm.DB, query url.Values, allowDefaultAccount, allowExplicitConfig, adminPreview bool) (ResolvedAISearchConfig, error) {
	if !IsSearchProviderCallEnabledWithDB(db, aiSearchAccountProvider) {
		return ResolvedAISearchConfig{}, nil
	}
	maxModelCalls, maxSearches := GetAISearchBudgetsWithDB(db)
	compression := GetAIContextCompressionSettingsWithDB(db)
	resolved := ResolvedAISearchConfig{
		Config: AISearchRequestConfig{
			Prompt:                           defaultAISearchPrompt(),
			Temperature:                      0,
			TopP:                             0,
			MaxAISearchModelCalls:            maxModelCalls,
			MaxAISearches:                    maxSearches,
			MaxAISearchRetries:               GetAISearchRetriesWithDB(db),
			SearchPricePerCall:               GetAISearchPricePerCallWithDB(db),
			MaxAIWebReads:                    getPositiveIntSystemSetting(db, MaxAIWebReadsSettingKey, DefaultMaxAIWebReads),
			WebReadPricePerCall:              GetWebReadPricePerCallWithDB(db),
			ImageOCREnabled:                  getBoolSystemSetting(db, ImageOCREnabledSettingKey),
			ImageOCRPricePerCall:             GetImageOCRPricePerCallWithDB(db),
			TikuSearchPricePerCall:           getAILocalLookupPrice(db),
			ContextCompressionEnabled:        compression.Enabled,
			UseRemoteContextCompression:      compression.UseRemote,
			ContextCompressionTriggerPercent: compression.TriggerPercent,
			ContextCompressionTargetPercent:  compression.TargetPercent,
			ContextCompressionMaxAttempts:    compression.MaxAttempts,
			ContextCompressionOrder:          append([]string(nil), compression.Order...),
		},
	}
	if allowExplicitConfig {
		resolved.Config.BaseURL = normalizeAISearchBaseURL(query.Get("url"))
		resolved.Config.APIKey = normalizeAISearchSecretInput(query.Get("key"))
		resolved.Config.Model = strings.TrimSpace(query.Get("model"))
	}

	defaultConfig, exists, err := getAISearchConfigRecord(db)
	if err != nil {
		return resolved, err
	}
	savedEndpoint := normalizeAISearchBaseURL(defaultConfig.BaseURL)
	matches := resolved.Config.BaseURL == "" || sameAISearchEndpoint(resolved.Config.BaseURL, savedEndpoint, adminPreview)
	// The admin form can submit the key it just loaded while previewing
	// a different endpoint. Do not treat that value as a new credential.
	if !matches && resolved.Config.APIKey == strings.TrimSpace(defaultConfig.APIKey) {
		resolved.Config.APIKey = ""
	}
	if !exists || !defaultConfig.Enabled || !allowDefaultAccount {
		return resolved, nil
	}

	// Only the source of the credential determines who pays the model.
	// Never send a stored credential to a caller-selected service or API path.
	if resolved.Config.BaseURL == "" {
		resolved.Config.BaseURL = savedEndpoint
	}
	if resolved.Config.APIKey == "" && savedEndpoint != "" && matches {
		resolved.Config.APIKey = strings.TrimSpace(defaultConfig.APIKey)
		resolved.UsedDefaultAccount = resolved.Config.APIKey != ""
	}
	if resolved.Config.Model == "" {
		resolved.Config.Model = strings.TrimSpace(defaultConfig.Model)
	}
	if resolved.UsedDefaultAccount && resolved.Config.Model == strings.TrimSpace(defaultConfig.Model) {
		resolved.Config.BackupModel = strings.TrimSpace(defaultConfig.BackupModel)
		if resolved.Config.BackupModel == resolved.Config.Model {
			resolved.Config.BackupModel = ""
		}
	}
	resolved.Config.Prompt = internalsearch.EffectiveAISearchPrompt(defaultConfig.Prompt)
	resolved.Config.Temperature = 0
	resolved.Config.TopP = 0

	return resolved, nil
}

func normalizeAISearchSecretInput(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == SecretMask {
		return ""
	}
	return trimmed
}

func IsAISearchConfigUsable(config AISearchRequestConfig) bool {
	return strings.TrimSpace(config.BaseURL) != "" && strings.TrimSpace(config.APIKey) != "" && strings.TrimSpace(config.Model) != ""
}

func ListAISearchModelsWithDB(db *gorm.DB, query url.Values) ([]string, error) {
	resolved, err := BuildAIAdminPreviewWithDB(db, query)
	if err != nil {
		return nil, err
	}
	config := resolved.Config

	manualModels := []string{}
	storedConfig, exists, err := getAISearchConfigRecord(db)
	if err != nil {
		return nil, err
	}
	if exists {
		manualModels, err = unmarshalAISearchManualModels(storedConfig.ManualModels)
		if err != nil {
			return nil, err
		}
	}

	if config.BaseURL == "" || config.APIKey == "" {
		return manualModels, nil
	}

	remoteModels, err := fetchRemoteAISearchModels(config.BaseURL, config.APIKey)
	if err != nil {
		return manualModels, nil
	}

	return mergeAISearchModelLists(manualModels, remoteModels), nil
}

func buildAISearchConfigView(db *gorm.DB, config entity.AISearchConfig) (AISearchConfigView, error) {
	manualModels, err := unmarshalAISearchManualModels(config.ManualModels)
	if err != nil {
		return AISearchConfigView{}, err
	}
	maxModelCalls, maxSearches := GetAISearchBudgetsWithDB(db)
	stagedBilling := GetAIStagedTokenBillingSettingsWithDB(db)
	compression := GetAIContextCompressionSettingsWithDB(db)

	return AISearchConfigView{
		Enabled:                          config.Enabled,
		ProviderCallEnabled:              IsSearchProviderCallEnabledWithDB(db, aiSearchAccountProvider),
		BaseURL:                          config.BaseURL,
		APIKey:                           config.APIKey,
		Model:                            config.Model,
		BackupModel:                      config.BackupModel,
		ManualModels:                     manualModels,
		Prompt:                           internalsearch.EffectiveAISearchPrompt(config.Prompt),
		Remark:                           config.Remark,
		Temperature:                      0,
		TopP:                             0,
		MaxAISearchModelCalls:            maxModelCalls,
		MaxAISearches:                    maxSearches,
		MaxAISearchRetries:               GetAISearchRetriesWithDB(db),
		SearchPricePerCall:               GetAISearchPricePerCallWithDB(db),
		MaxAIWebReads:                    getPositiveIntSystemSetting(db, MaxAIWebReadsSettingKey, DefaultMaxAIWebReads),
		WebReadPricePerCall:              GetWebReadPricePerCallWithDB(db),
		ImageOCREnabled:                  getBoolSystemSetting(db, ImageOCREnabledSettingKey),
		ImageOCRPricePerCall:             GetImageOCRPricePerCallWithDB(db),
		TikuSearchPricePerCall:           getAILocalLookupPrice(db),
		AIBillingStrategy:                stagedBilling.EffectiveStrategy(),
		EnableAIStagedTokenBilling:       stagedBilling.Enabled,
		SmoothAIStagedTokenMultiplier:    stagedBilling.SmoothFactor,
		StagedTokenMultiplierPoints:      cloneAIStagedTokenMultiplierPoints(stagedBilling.MultiplierPoints),
		ProgressiveBillingConfig:         CloneAIProgressiveBillingConfig(stagedBilling.Progressive),
		ContextCompressionEnabled:        compression.Enabled,
		UseRemoteContextCompression:      compression.UseRemote,
		ContextCompressionTriggerPercent: compression.TriggerPercent,
		ContextCompressionTargetPercent:  compression.TargetPercent,
		ContextCompressionMaxAttempts:    compression.MaxAttempts,
		ContextCompressionOrder:          append([]string(nil), compression.Order...),
	}, nil
}

func normalizeAISearchPositiveMultiplier(value float64) float64 {
	if value > 0 {
		return value
	}
	return 1
}

func normalizeAISearchBaseURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	return strings.TrimRight(trimmed, "/")
}

func normalizeAISearchManualModels(models []string) []string {
	seen := make(map[string]struct{}, len(models))
	normalized := make([]string, 0, len(models))
	for _, model := range models {
		trimmed := strings.TrimSpace(model)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		normalized = append(normalized, trimmed)
	}
	return normalized
}

func mergeAISearchModelLists(base []string, extra []string) []string {
	merged := make([]string, 0, len(base)+len(extra))
	merged = append(merged, normalizeAISearchManualModels(base)...)
	seen := make(map[string]struct{}, len(merged))
	for _, model := range merged {
		seen[model] = struct{}{}
	}
	for _, model := range normalizeAISearchManualModels(extra) {
		if _, ok := seen[model]; ok {
			continue
		}
		seen[model] = struct{}{}
		merged = append(merged, model)
	}
	return merged
}

func buildAIModelEndpoints(baseURL string) []string {
	normalized := normalizeAISearchBaseURL(baseURL)
	if normalized == "" {
		return nil
	}

	endpoints := []string{normalized + "/models"}
	if !strings.HasSuffix(normalized, "/v1") {
		endpoints = append(endpoints, normalized+"/v1/models")
	}
	return endpoints
}

func fetchRemoteAISearchModels(baseURL string, apiKey string) ([]string, error) {
	var lastErr error
	for _, endpoint := range buildAIModelEndpoints(baseURL) {
		models, statusCode, err := requestRemoteAISearchModels(endpoint, apiKey)
		if err == nil {
			return models, nil
		}
		if statusCode == http.StatusNotFound {
			lastErr = err
			continue
		}
		return nil, err
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errors.New("remote ai models unavailable")
}

func requestRemoteAISearchModels(endpoint string, apiKey string) ([]string, int, error) {
	httpReq, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, 0, err
	}
	if strings.TrimSpace(apiKey) != "" {
		httpReq.Header.Set("Authorization", "Bearer "+strings.TrimSpace(apiKey))
	}

	httpClient := internalsearch.NewModelHTTPClient(15 * time.Second)
	resp, err := util.DoReadOnlyWithRetry(httpClient, httpReq)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, resp.StatusCode, errors.New("remote ai models endpoint not found")
	}
	if resp.StatusCode/100 != 2 {
		return nil, resp.StatusCode, errors.New("remote ai models request failed")
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if err != nil {
		return nil, resp.StatusCode, err
	}

	var payload openAIModelsResponse
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, resp.StatusCode, err
	}

	models := make([]string, 0, len(payload.Data))
	for _, item := range payload.Data {
		models = append(models, item.ID)
	}
	return normalizeAISearchManualModels(models), resp.StatusCode, nil
}

func marshalAISearchManualModels(models []string) (string, error) {
	if len(models) == 0 {
		return "[]", nil
	}
	buf, err := json.Marshal(models)
	if err != nil {
		return "", err
	}
	return string(buf), nil
}

func unmarshalAISearchManualModels(raw string) ([]string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return []string{}, nil
	}
	var models []string
	if err := json.Unmarshal([]byte(trimmed), &models); err != nil {
		logger.SysWarn("AI 搜索手工模型列表 JSON 损坏，已按空列表处理：" + err.Error())
		return []string{}, nil
	}
	return normalizeAISearchManualModels(models), nil
}
