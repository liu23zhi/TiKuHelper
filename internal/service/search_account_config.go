package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/search"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrUnsupportedSearchAccountProvider = errors.New("不支持的题库 provider")
var ErrInvalidAccessTokenAuthorization = errors.New("无效的访问令牌")
var ErrInsufficientSearchBalance = errors.New("当前余额不足，系统题库已禁用，请充值后再使用")
var ErrInvalidSearchAccountFlatPrice = errors.New("题库固定价格必须为非负且不超过数据库可存储范围")

const aiSearchAccountProvider = "ai"

const searchAccountFlatPriceMaxExclusive = 1e10

type SearchAccountProviderMeta struct {
	Provider      string
	ProviderLabel string
	TokenKey      string
}

type SearchAccountConfigView struct {
	Provider              string      `json:"provider"`
	ProviderLabel         string      `json:"providerLabel"`
	TokenKey              string      `json:"tokenKey"`
	TokenValue            string      `json:"tokenValue"`
	Enabled               bool        `json:"-"`
	AIConfigEnabled       *bool       `json:"aiConfigEnabled,omitempty"`
	CallEnabled           bool        `json:"callEnabled"`
	Remark                string      `json:"remark"`
	FlatPrice             float64     `json:"flatPrice"`
	AICallEnabled         bool        `json:"aiCallEnabled"`
	AIFlatPrice           float64     `json:"aiFlatPrice"`
	AIMaxCallsPerQuestion int         `json:"aiMaxCallsPerQuestion"`
	Template              *search.API `json:"template,omitempty"`
	ConfirmedOrigin       string      `json:"confirmedOrigin,omitempty"`
}

type UpdateSearchAccountConfigInput struct {
	TokenValue            string      `json:"tokenValue"`
	Enabled               bool        `json:"enabled"`
	CallEnabled           *bool       `json:"callEnabled,omitempty"`
	Remark                string      `json:"remark"`
	FlatPrice             float64     `json:"flatPrice"`
	AICallEnabled         *bool       `json:"aiCallEnabled,omitempty"`
	AIFlatPrice           *float64    `json:"aiFlatPrice,omitempty"`
	AIMaxCallsPerQuestion *int        `json:"aiMaxCallsPerQuestion,omitempty"`
	ProviderLabel         string      `json:"providerLabel,omitempty"`
	Template              *search.API `json:"template,omitempty"`
	ConfirmedOrigin       string      `json:"confirmedOrigin,omitempty"`
}

type ResolvedSearchTokens struct {
	Channels             []SearchAccountConfigView `json:"-"`
	Tokens               map[string]string         `json:"tokens"`
	UsedDefaultAccount   bool                      `json:"usedDefaultAccount"`
	UsedDefaultProviders []string                  `json:"usedDefaultProviders"`
	EnabledProviders     []string                  `json:"enabledProviders"`
	DisabledProviders    []string                  `json:"disabledProviders"`
}

type AccessTokenAuthContext struct {
	User        entity.User        `json:"user"`
	AccessToken entity.AccessToken `json:"accessToken"`
}

var supportedSearchAccountProviders = []SearchAccountProviderMeta{
	{Provider: "icodef", ProviderLabel: "Icodef 题库", TokenKey: "icodefToken"},
	{Provider: "wanneng", ProviderLabel: "万能题库", TokenKey: "wannengToken"},
	{Provider: "tikuhai", ProviderLabel: "题库海", TokenKey: "tikuhaiToken"},
	{Provider: "enncy", ProviderLabel: "Enncy 言溪题库", TokenKey: "enncyToken"},
	{Provider: "aidian", ProviderLabel: "爱点题库", TokenKey: "aidianYToken"},
	{Provider: "lemon", ProviderLabel: "柠檬题库", TokenKey: "lemonToken"},
	{Provider: "local", ProviderLabel: "本地题库", TokenKey: ""},
	{Provider: aiSearchAccountProvider, ProviderLabel: "AI 搜索", TokenKey: ""},
	{Provider: "buguake", ProviderLabel: "不挂科题库", TokenKey: ""},
}

var (
	ErrSearchChannelInput = errors.New("渠道配置无效")
	customChannelID       = regexp.MustCompile(`^custom_[a-z0-9_]{1,57}$`)
)

const permissionPrefix = "search_provider_call_enabled_"

// isLegacyCallAllowed preserves explicit bans, including for providers without saved credentials.
func isLegacyCallAllowed(db *gorm.DB, provider string, config entity.SearchAccountConfig) (bool, error) {
	var setting entity.SystemSetting
	if err := db.Where(map[string]any{"key": permissionPrefix + provider}).Limit(1).Find(&setting).Error; err != nil {
		return false, err
	}
	if setting.Key == "" && provider == "local" && config.Provider != "" {
		return config.Enabled, nil
	}
	return !strings.EqualFold(strings.TrimSpace(setting.Value), "false"), nil
}

func IsSearchProviderCallEnabledWithDB(db *gorm.DB, provider string) bool {
	if db == nil {
		return false
	}
	var row entity.SearchAccountConfig
	if provider != aiSearchAccountProvider {
		if err := db.Where("provider = ?", provider).Limit(1).Find(&row).Error; err != nil {
			return false
		}
		if row.DirectEnabled != nil {
			return *row.DirectEnabled
		}
		if _, ok := getSearchAccountProviderMeta(provider); !ok {
			return false
		}
	}
	allowed, err := isLegacyCallAllowed(db, provider, row)
	return err == nil && allowed
}

// A nullable direct_enabled is the per-row migration marker. A subsequent restart
// must never copy a later direct price or permission back over a saved AI value.
func MigrateSearchChannelsWithDB(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var rows []entity.SearchAccountConfig
		if err := tx.Where("direct_enabled IS NULL").Find(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			enabled, err := isLegacyCallAllowed(tx, row.Provider, row)
			if err != nil {
				return err
			}
			if _, known := getSearchAccountProviderMeta(row.Provider); !known {
				enabled = false
			}
			changes := map[string]any{"direct_enabled": enabled, "ai_call_enabled": enabled && row.Provider == "local"}
			if row.Provider == "local" {
				changes["ai_flat_price"] = row.FlatPrice
			}
			if err := tx.Model(&entity.SearchAccountConfig{}).Where("id = ? AND direct_enabled IS NULL", row.ID).Updates(changes).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func ListSearchAccountConfigsWithDB(db *gorm.DB) ([]SearchAccountConfigView, error) {
	var rows []entity.SearchAccountConfig
	if err := db.Order("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	meta := append([]SearchAccountProviderMeta(nil), supportedSearchAccountProviders...)
	configs := make(map[string]entity.SearchAccountConfig, len(rows))
	for _, row := range rows {
		configs[row.Provider] = row
		if customChannelID.MatchString(row.Provider) {
			meta = append(meta, SearchAccountProviderMeta{Provider: row.Provider, ProviderLabel: row.ProviderLabel})
		}
	}
	ai, _, err := getAISearchConfigRecord(db)
	if err != nil {
		return nil, err
	}
	// Fetch permissions in a single query, including old installations with no channel rows.
	keys := make([]string, 0, len(meta))
	for _, m := range meta {
		keys = append(keys, permissionPrefix+m.Provider)
	}
	var settings []entity.SystemSetting
	if err := db.Where(map[string]any{"key": keys}).Find(&settings).Error; err != nil {
		return nil, err
	}
	permissions := make(map[string]bool, len(settings))
	for _, setting := range settings {
		permissions[strings.TrimPrefix(setting.Key, permissionPrefix)] = !strings.EqualFold(strings.TrimSpace(setting.Value), "false")
	}
	views := make([]SearchAccountConfigView, 0, len(meta))
	for _, m := range meta {
		row := configs[m.Provider]
		enabled, explicit := permissions[m.Provider]
		if !explicit {
			enabled = m.Provider != "local" || row.Provider == "" || row.Enabled
		}
		if row.DirectEnabled != nil && m.Provider != aiSearchAccountProvider {
			enabled = *row.DirectEnabled
		}
		v := SearchAccountConfigView{
			Provider: m.Provider, ProviderLabel: m.ProviderLabel, TokenKey: m.TokenKey,
			TokenValue: row.TokenValue, Enabled: row.Enabled, CallEnabled: enabled, Remark: row.Remark,
			FlatPrice:             NormalizeSearchAccountFlatPrice(row.FlatPrice),
			AIFlatPrice:           NormalizeSearchAccountFlatPrice(row.AIFlatPrice),
			AIMaxCallsPerQuestion: row.AIMaxCallsPerQuestion,
		}
		if m.Provider == aiSearchAccountProvider {
			aiEnabled := ai.Enabled
			v.Enabled, v.AIConfigEnabled, v.Remark = ai.Enabled, &aiEnabled, ai.Remark
		} else if row.AICallEnabled != nil {
			v.AICallEnabled = *row.AICallEnabled
		} else if m.Provider == "local" {
			v.AICallEnabled, v.AIFlatPrice = enabled, v.FlatPrice
		}
		if customChannelID.MatchString(m.Provider) {
			var tpl search.API
			if err := json.Unmarshal([]byte(row.CustomTemplate), &tpl); err != nil {
				logger.SysWarn(fmt.Sprintf("自定义题库通道 %s 的请求模板解析失败，读取时已禁用该通道：%v", m.Provider, err))
				v.CallEnabled = false
				v.AICallEnabled = false
				v.Template = nil
				v.ConfirmedOrigin = row.ConfirmedOrigin
			} else {
				if row.DirectEnabled == nil {
					v.CallEnabled = false
				}
				v.Template, v.ConfirmedOrigin = &tpl, row.ConfirmedOrigin
			}
		}
		views = append(views, v)
	}
	return views, nil
}

func validateChannelPrices(input UpdateSearchAccountConfigInput) error {
	if err := validateSearchAccountFlatPrice(input.FlatPrice); err != nil {
		return err
	}
	if input.AIFlatPrice != nil {
		if err := validateSearchAccountFlatPrice(*input.AIFlatPrice); err != nil {
			return err
		}
	}
	if input.AIMaxCallsPerQuestion != nil && (*input.AIMaxCallsPerQuestion < 0 || *input.AIMaxCallsPerQuestion > math.MaxInt32) {
		return fmt.Errorf("%w，AI 每题上限应为非负整数", ErrSearchChannelInput)
	}
	return nil
}

func saveCustomTemplate(row *entity.SearchAccountConfig, input UpdateSearchAccountConfigInput) error {
	label := strings.TrimSpace(input.ProviderLabel)
	if input.Template == nil || label == "" || len([]rune(label)) > 128 || strings.ContainsAny(label, "\n\r\x00") {
		return fmt.Errorf("%w，请填写名称和请求模板", ErrSearchChannelInput)
	}
	origin, err := input.Template.Validate()
	if err != nil {
		return fmt.Errorf("%w，%s", ErrSearchChannelInput, err)
	}
	if input.ConfirmedOrigin != "" && input.ConfirmedOrigin != origin {
		return fmt.Errorf("%w，地址变更后请重新确认内网访问", ErrSearchChannelInput)
	}
	row.ProviderLabel = label
	row.ConfirmedOrigin = input.ConfirmedOrigin
	encoded, err := json.Marshal(input.Template)
	if err != nil || len(encoded) > 60000 {
		return fmt.Errorf("%w，请求模板过长", ErrSearchChannelInput)
	}
	row.CustomTemplate = string(encoded)
	return nil
}

func CreateSearchAccountConfigWithDB(db *gorm.DB, input UpdateSearchAccountConfigInput) (SearchAccountConfigView, error) {
	if err := validateChannelPrices(input); err != nil {
		return SearchAccountConfigView{}, err
	}
	off := false
	row := entity.SearchAccountConfig{
		Provider:      "custom_" + strings.ReplaceAll(uuid.NewString(), "-", ""),
		DirectEnabled: &off, AICallEnabled: &off, Remark: input.Remark, FlatPrice: input.FlatPrice,
	}
	if input.AIFlatPrice != nil {
		row.AIFlatPrice = *input.AIFlatPrice
	}
	if input.AIMaxCallsPerQuestion != nil {
		row.AIMaxCallsPerQuestion = *input.AIMaxCallsPerQuestion
	}
	if err := saveCustomTemplate(&row, input); err != nil {
		return SearchAccountConfigView{}, err
	}
	if err := db.Create(&row).Error; err != nil {
		return SearchAccountConfigView{}, err
	}
	return SearchAccountConfigView{
		Provider: row.Provider, ProviderLabel: row.ProviderLabel, Template: input.Template, ConfirmedOrigin: row.ConfirmedOrigin,
		FlatPrice: row.FlatPrice, AIFlatPrice: row.AIFlatPrice, AIMaxCallsPerQuestion: row.AIMaxCallsPerQuestion, Remark: row.Remark,
	}, nil
}

func DeleteSearchAccountConfigWithDB(db *gorm.DB, provider string) error {
	if !customChannelID.MatchString(provider) {
		return ErrUnsupportedSearchAccountProvider
	}
	result := db.Where("provider = ?", provider).Delete(&entity.SearchAccountConfig{})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrUnsupportedSearchAccountProvider
	}
	return nil
}

func UpdateSearchAccountConfigWithDB(db *gorm.DB, provider string, input UpdateSearchAccountConfigInput) (view SearchAccountConfigView, err error) {
	meta, builtin := getSearchAccountProviderMeta(provider)
	if !builtin && !customChannelID.MatchString(provider) {
		return view, ErrUnsupportedSearchAccountProvider
	}
	if provider != aiSearchAccountProvider {
		if err := validateChannelPrices(input); err != nil {
			return view, err
		}
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		if provider == aiSearchAccountProvider {
			if input.CallEnabled != nil {
				if e := saveSystemSettingValue(tx, permissionPrefix+provider, strconv.FormatBool(*input.CallEnabled), "AI 模型是否允许调用"); e != nil {
					return e
				}
			} else if _, e := upsertAISearchAccountConfig(tx, input); e != nil {
				return e
			}
		} else {
			var row entity.SearchAccountConfig
			if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("provider = ?", provider).Limit(1).Find(&row).Error; e != nil {
				return e
			}
			if !builtin {
				if row.Provider == "" {
					return ErrUnsupportedSearchAccountProvider
				}
				if input.Template != nil {
					if e := saveCustomTemplate(&row, input); e != nil {
						return e
					}
				}
			}
			if row.DirectEnabled == nil {
				enabled, e := isLegacyCallAllowed(tx, provider, row)
				if e != nil {
					return e
				}
				if row.Provider == "" && provider == "local" && input.CallEnabled == nil {
					enabled = input.Enabled
				}
				row.DirectEnabled = &enabled
				if provider == "local" {
					row.AICallEnabled = &enabled
					row.AIFlatPrice = row.FlatPrice
					if row.Provider == "" {
						row.AIFlatPrice = input.FlatPrice
					}
				}
			}
			row.Provider, row.TokenKey, row.Enabled, row.Remark, row.FlatPrice = provider, meta.TokenKey, input.Enabled, input.Remark, input.FlatPrice
			if input.CallEnabled != nil {
				row.DirectEnabled = input.CallEnabled
			}
			if input.AICallEnabled != nil {
				row.AICallEnabled = input.AICallEnabled
			}
			if input.AIFlatPrice != nil {
				row.AIFlatPrice = *input.AIFlatPrice
			}
			if input.AIMaxCallsPerQuestion != nil {
				row.AIMaxCallsPerQuestion = *input.AIMaxCallsPerQuestion
			}
			if meta.TokenKey != "" {
				row.TokenValue = mergeSecretInput(input.TokenValue, row.TokenValue)
			}
			if e := tx.Save(&row).Error; e != nil {
				return e
			}
		}
		rows, e := ListSearchAccountConfigsWithDB(tx)
		if e != nil {
			return e
		}
		for _, v := range rows {
			if v.Provider == provider {
				view = v
				return nil
			}
		}
		return ErrUnsupportedSearchAccountProvider
	})
	return view, err
}

func validateSearchAccountFlatPrice(price float64) error {
	if math.IsNaN(price) || math.IsInf(price, 0) || price < 0 || price >= searchAccountFlatPriceMaxExclusive {
		return ErrInvalidSearchAccountFlatPrice
	}
	return nil
}

// NormalizeSearchAccountFlatPrice clamps invalid historical values before they
// can produce a negative charge or an unusable non-finite billing amount.
func NormalizeSearchAccountFlatPrice(price float64) float64 {
	if validateSearchAccountFlatPrice(price) != nil {
		return 0
	}
	return price
}

func BuildRequestSearchTokens(query url.Values) map[string]string {
	tokens := make(map[string]string, len(supportedSearchAccountProviders))
	for _, meta := range supportedSearchAccountProviders {
		tokens[meta.Provider] = query.Get(meta.TokenKey)
	}
	return tokens
}

func BuildSearchTokensWithDB(db *gorm.DB, query url.Values, allowDefaultAccount bool) (ResolvedSearchTokens, error) {
	resolved := ResolvedSearchTokens{Tokens: BuildRequestSearchTokens(query)}
	rows, err := ListSearchAccountConfigsWithDB(db)
	if err != nil {
		return resolved, err
	}
	for i := range rows {
		v := &rows[i]
		if !allowDefaultAccount {
			v.TokenValue = ""
			v.AICallEnabled = false
			if v.Template != nil {
				v.Template = nil
				v.CallEnabled = false
			}
		}
		explicit := strings.TrimSpace(resolved.Tokens[v.Provider])
		if v.TokenKey != "" && explicit != "" {
			v.TokenValue = explicit
		}
		if !v.CallEnabled {
			resolved.DisabledProviders = append(resolved.DisabledProviders, v.Provider)
			delete(resolved.Tokens, v.Provider)
			continue
		}
		if v.Provider == aiSearchAccountProvider {
			continue
		}
		if v.TokenKey != "" {
			if explicit != "" {
				resolved.Tokens[v.Provider] = explicit
			} else if strings.TrimSpace(v.TokenValue) != "" {
				resolved.Tokens[v.Provider] = v.TokenValue
				resolved.UsedDefaultAccount = true
				resolved.UsedDefaultProviders = append(resolved.UsedDefaultProviders, v.Provider)
			} else {
				continue
			}
		}
		if v.Template != nil {
			resolved.UsedDefaultAccount = true
			resolved.UsedDefaultProviders = append(resolved.UsedDefaultProviders, v.Provider)
		}
		if v.Provider != "local" || allowDefaultAccount {
			resolved.EnabledProviders = append(resolved.EnabledProviders, v.Provider)
		}
	}
	resolved.Channels = rows
	return resolved, nil
}

func ResolveAccessTokenFromBasicAuth(db *gorm.DB, authorization string) (AccessTokenAuthContext, error) {
	return resolveOrdinaryAccessToken(db, authorization, false)
}

func ResolveDeviceHostAccessToken(db *gorm.DB, authorization string) (AccessTokenAuthContext, error) {
	return resolveOrdinaryAccessToken(db, authorization, true)
}

func resolveOrdinaryAccessToken(db *gorm.DB, authorization string, deviceHost bool) (AccessTokenAuthContext, error) {
	tokenValue, err := parseBasicToken(authorization)
	if err != nil {
		reason := "访问令牌不能为空"
		trimmedAuthorization := strings.TrimSpace(authorization)
		if trimmedAuthorization != "" {
			reason = "Authorization 必须使用 Basic 或 Bearer 方案，或直接传入访问令牌"
		}
		return AccessTokenAuthContext{}, fmt.Errorf("%w: %s", ErrInvalidAccessTokenAuthorization, reason)
	}

	tokenHash := hashAccessTokenValue(tokenValue)

	freshDB := db
	if freshDB == nil {
		return AccessTokenAuthContext{}, fmt.Errorf("%w: 数据库不可用", ErrInvalidAccessTokenAuthorization)
	}
	freshDB = freshDB.Session(&gorm.Session{NewDB: true})

	var accessToken entity.AccessToken
	if err := freshDB.Where("token_hash = ?", tokenHash).First(&accessToken).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return AccessTokenAuthContext{}, fmt.Errorf("%w: 访问令牌不存在", ErrInvalidAccessTokenAuthorization)
		}
		return AccessTokenAuthContext{}, err
	}
	if !strings.EqualFold(strings.TrimSpace(accessToken.Status), "enabled") {
		return AccessTokenAuthContext{}, fmt.Errorf("%w: 访问令牌已禁用", ErrInvalidAccessTokenAuthorization)
	}
	if !AccessTokenQuotaLimitValid(accessToken.TotalQuotaLimit) {
		return AccessTokenAuthContext{}, fmt.Errorf("%w: 访问令牌限额无效，请先修正", ErrInvalidAccessTokenAuthorization)
	}
	if accessToken.ScriptID > 0 {
		return AccessTokenAuthContext{}, fmt.Errorf("%w: 脚本请求必须使用绑定身份码的运行会话", ErrInvalidAccessTokenAuthorization)
	}
	var user entity.User
	if err := freshDB.Where("id = ?", accessToken.UserID).First(&user).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return AccessTokenAuthContext{}, fmt.Errorf("%w: 访问令牌所属用户不存在", ErrInvalidAccessTokenAuthorization)
		}
		return AccessTokenAuthContext{}, err
	}
	if deviceHost {
		if err := checkDeviceHostAccount(db, user); err != nil {
			return AccessTokenAuthContext{}, err
		}
		if accessToken.ScriptID != 0 {
			return AccessTokenAuthContext{}, ErrInvalidAccessTokenAuthorization
		}
		return AccessTokenAuthContext{User: user, AccessToken: accessToken}, nil
	}

	if !strings.EqualFold(strings.TrimSpace(user.Status), "enabled") {
		return AccessTokenAuthContext{}, fmt.Errorf("%w: 访问令牌所属用户已禁用", ErrInvalidAccessTokenAuthorization)
	}
	if banned, err := IsBanned(freshDB, user.ID); err != nil || banned {
		return AccessTokenAuthContext{}, fmt.Errorf("%w: 访问令牌所属账号已封禁或状态无法确认", ErrInvalidAccessTokenAuthorization)
	}

	return AccessTokenAuthContext{
		User:        user,
		AccessToken: accessToken,
	}, nil
}

func parseBasicToken(authorization string) (string, error) {
	trimmed := strings.TrimSpace(authorization)
	if trimmed == "" {
		return "", ErrInvalidAccessTokenAuthorization
	}
	parts := strings.Fields(trimmed)
	if len(parts) == 1 {
		if parts[0] == "" {
			return "", ErrInvalidAccessTokenAuthorization
		}
		return parts[0], nil
	}
	if len(parts) != 2 {
		return "", ErrInvalidAccessTokenAuthorization
	}
	if !strings.EqualFold(parts[0], "Basic") && !strings.EqualFold(parts[0], "Bearer") {
		return "", ErrInvalidAccessTokenAuthorization
	}
	tokenValue := strings.TrimSpace(parts[1])
	if tokenValue == "" {
		return "", ErrInvalidAccessTokenAuthorization
	}
	return tokenValue, nil
}

func getSearchAccountProviderMeta(provider string) (SearchAccountProviderMeta, bool) {
	for _, meta := range supportedSearchAccountProviders {
		if meta.Provider == provider {
			return meta, true
		}
	}
	return SearchAccountProviderMeta{}, false
}

func SearchAccountProviderRequiresToken(provider string) bool {
	meta, ok := getSearchAccountProviderMeta(strings.TrimSpace(provider))
	if !ok {
		return false
	}
	return strings.TrimSpace(meta.TokenKey) != ""
}

func ResolveSearchAccountProviderLabel(provider string) string {
	trimmed := strings.TrimSpace(provider)
	if trimmed == "" {
		return ""
	}
	if meta, ok := getSearchAccountProviderMeta(trimmed); ok {
		return meta.ProviderLabel
	}
	return trimmed
}

func getAISearchConfigRecord(db *gorm.DB) (entity.AISearchConfig, bool, error) {
	var config entity.AISearchConfig
	if err := db.Where("provider = ?", aiSearchAccountProvider).First(&config).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return entity.AISearchConfig{}, false, nil
		}
		return entity.AISearchConfig{}, false, err
	}
	return config, true, nil
}

func upsertAISearchAccountConfig(db *gorm.DB, input UpdateSearchAccountConfigInput) (entity.AISearchConfig, error) {
	config, _, err := getAISearchConfigRecord(db)
	if err != nil {
		return entity.AISearchConfig{}, err
	}
	if config.Provider == "" {
		config.Provider = aiSearchAccountProvider
	}
	config.Enabled = input.Enabled
	config.Remark = input.Remark
	if err := db.Save(&config).Error; err != nil {
		return entity.AISearchConfig{}, err
	}
	return config, nil
}
