package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/itihey/tikuAdapter/pkg/util"
	"gorm.io/gorm"
)

const (
	// RechargeQuickAmountsConfigSettingKey 保存「账户余额与充值」快捷金额与爆炸 HOT 赠送标签配置。
	RechargeQuickAmountsConfigSettingKey = "recharge_quick_amounts_config"

	RechargeQuickBadgeModePercent = "percent"
	RechargeQuickBadgeModeAmount  = "amount"
	RechargeQuickBadgeModeCustom  = "custom"
	RechargeQuickBadgeModeInherit = "inherit"

	MaxRechargeQuickAmounts        = 20
	MaxRechargeQuickAmountValue    = 1000000.0
	MaxRechargeQuickBadgeTextRunes = 24
)

var (
	// DefaultRechargeQuickAmounts 是未配置时的默认六档快捷金额。
	DefaultRechargeQuickAmounts = []float64{10, 20, 50, 100, 200, 500}

	// ErrInvalidRechargeQuickAmountsConfig 表示管理员提交的快捷金额配置不合法。
	ErrInvalidRechargeQuickAmountsConfig = errors.New("充值快捷金额配置无效")
)

// RechargeQuickAmountItem 是单个充值快捷金额的配置项。
type RechargeQuickAmountItem struct {
	Amount           float64 `json:"amount"`
	ShowBonusBadge   bool    `json:"showBonusBadge"`
	BadgeDisplayMode string  `json:"badgeDisplayMode"`
	CustomBadgeText  string  `json:"customBadgeText,omitempty"`
}

// RechargeQuickAmountsConfig 是持久化在 system_settings 中的快捷金额整体配置。
type RechargeQuickAmountsConfig struct {
	ShowBonusBadge   bool                      `json:"showBonusBadge"`
	BadgeDisplayMode string                    `json:"badgeDisplayMode"`
	Items            []RechargeQuickAmountItem `json:"items"`
}

// RechargeQuickAmountOption 是结合当前生效「充值阶梯赠送档位」计算后的用户端展示项。
type RechargeQuickAmountOption struct {
	Amount           float64 `json:"amount"`
	ShowBonusBadge   bool    `json:"showBonusBadge"`
	BadgeDisplayMode string  `json:"badgeDisplayMode"`
	BadgeText        string  `json:"badgeText,omitempty"`
	MatchedTier      bool    `json:"matchedTier"`
	TierThreshold    float64 `json:"tierThreshold,omitempty"`
	TierRate         float64 `json:"tierRate,omitempty"`
	GiftAmount       float64 `json:"giftAmount,omitempty"`
}

// DefaultRechargeQuickAmountsConfig 返回未配置或历史库缺键时的默认快捷金额配置。
func DefaultRechargeQuickAmountsConfig() RechargeQuickAmountsConfig {
	items := make([]RechargeQuickAmountItem, 0, len(DefaultRechargeQuickAmounts))
	for _, amount := range DefaultRechargeQuickAmounts {
		items = append(items, RechargeQuickAmountItem{
			Amount:           amount,
			ShowBonusBadge:   true,
			BadgeDisplayMode: RechargeQuickBadgeModeInherit,
		})
	}
	return RechargeQuickAmountsConfig{
		ShowBonusBadge:   true,
		BadgeDisplayMode: RechargeQuickBadgeModePercent,
		Items:            items,
	}
}

// CloneRechargeQuickAmountsConfig 深拷贝快捷金额配置，避免切片别名污染。
func CloneRechargeQuickAmountsConfig(cfg RechargeQuickAmountsConfig) RechargeQuickAmountsConfig {
	items := make([]RechargeQuickAmountItem, len(cfg.Items))
	copy(items, cfg.Items)
	return RechargeQuickAmountsConfig{
		ShowBonusBadge:   cfg.ShowBonusBadge,
		BadgeDisplayMode: cfg.BadgeDisplayMode,
		Items:            items,
	}
}

// NormalizeRechargeQuickAmountsConfig 校验并归一化管理员提交的快捷金额配置。
// 允许清空 items（表示充值页不展示快捷金额按钮），但拒绝负数、零、超限、重复金额或未知标签格式。
func NormalizeRechargeQuickAmountsConfig(cfg RechargeQuickAmountsConfig) (RechargeQuickAmountsConfig, error) {
	defaultMode := strings.ToLower(strings.TrimSpace(cfg.BadgeDisplayMode))
	if defaultMode == "" {
		defaultMode = RechargeQuickBadgeModePercent
	}
	if defaultMode != RechargeQuickBadgeModePercent && defaultMode != RechargeQuickBadgeModeAmount {
		return RechargeQuickAmountsConfig{}, fmt.Errorf("%w：默认赠送标签格式仅支持按比例（percent）或按金额（amount）", ErrInvalidRechargeQuickAmountsConfig)
	}
	if len(cfg.Items) > MaxRechargeQuickAmounts {
		return RechargeQuickAmountsConfig{}, fmt.Errorf("%w：快捷金额最多配置 %d 项", ErrInvalidRechargeQuickAmountsConfig, MaxRechargeQuickAmounts)
	}

	normalized := RechargeQuickAmountsConfig{
		ShowBonusBadge:   cfg.ShowBonusBadge,
		BadgeDisplayMode: defaultMode,
		Items:            make([]RechargeQuickAmountItem, 0, len(cfg.Items)),
	}
	seen := make(map[string]struct{}, len(cfg.Items))
	for index, item := range cfg.Items {
		if math.IsNaN(item.Amount) || math.IsInf(item.Amount, 0) || item.Amount <= 0 {
			return RechargeQuickAmountsConfig{}, fmt.Errorf("%w：第 %d 项快捷金额必须是大于 0 的有效金额", ErrInvalidRechargeQuickAmountsConfig, index+1)
		}
		if item.Amount > MaxRechargeQuickAmountValue {
			return RechargeQuickAmountsConfig{}, fmt.Errorf("%w：第 %d 项快捷金额不能超过 %.0f 元", ErrInvalidRechargeQuickAmountsConfig, index+1, MaxRechargeQuickAmountValue)
		}
		rounded := util.RoundMoneyToDecimals(item.Amount, util.RechargePrecision)
		if rounded <= 0 {
			return RechargeQuickAmountsConfig{}, fmt.Errorf("%w：第 %d 项快捷金额按两位小数舍入后必须大于 0", ErrInvalidRechargeQuickAmountsConfig, index+1)
		}
		key := formatPromotionMoney(rounded, util.RechargePrecision)
		if _, exists := seen[key]; exists {
			return RechargeQuickAmountsConfig{}, fmt.Errorf("%w：快捷金额 ¥%s 重复", ErrInvalidRechargeQuickAmountsConfig, FormatRechargeQuickCompactNumber(rounded, util.RechargePrecision))
		}
		seen[key] = struct{}{}

		itemMode := strings.ToLower(strings.TrimSpace(item.BadgeDisplayMode))
		if itemMode == "" {
			itemMode = RechargeQuickBadgeModeInherit
		}
		if itemMode != RechargeQuickBadgeModeInherit &&
			itemMode != RechargeQuickBadgeModePercent &&
			itemMode != RechargeQuickBadgeModeAmount &&
			itemMode != RechargeQuickBadgeModeCustom {
			return RechargeQuickAmountsConfig{}, fmt.Errorf("%w：第 %d 项标签格式无效", ErrInvalidRechargeQuickAmountsConfig, index+1)
		}

		customText := strings.TrimSpace(item.CustomBadgeText)
		if strings.ContainsAny(customText, "\r\n\x00") {
			return RechargeQuickAmountsConfig{}, fmt.Errorf("%w：第 %d 项自定义标签不能包含换行或控制字符", ErrInvalidRechargeQuickAmountsConfig, index+1)
		}
		if len([]rune(customText)) > MaxRechargeQuickBadgeTextRunes {
			return RechargeQuickAmountsConfig{}, fmt.Errorf("%w：第 %d 项自定义标签不能超过 %d 个字符", ErrInvalidRechargeQuickAmountsConfig, index+1, MaxRechargeQuickBadgeTextRunes)
		}
		if itemMode == RechargeQuickBadgeModeCustom && item.ShowBonusBadge && customText == "" {
			return RechargeQuickAmountsConfig{}, fmt.Errorf("%w：第 %d 项已开启自定义标签，请填写自定义文本", ErrInvalidRechargeQuickAmountsConfig, index+1)
		}

		normalized.Items = append(normalized.Items, RechargeQuickAmountItem{
			Amount:           rounded,
			ShowBonusBadge:   item.ShowBonusBadge,
			BadgeDisplayMode: itemMode,
			CustomBadgeText:  customText,
		})
	}
	return normalized, nil
}

// FormatRechargeQuickCompactNumber 将金额或百分比格式化为去掉多余尾零的紧凑数字串。
func FormatRechargeQuickCompactNumber(value float64, maxDecimals int) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return "0"
	}
	if maxDecimals < 0 {
		maxDecimals = 0
	}
	rounded := util.RoundMoneyToDecimals(value, maxDecimals)
	if rounded == 0 {
		return "0"
	}
	text := strconv.FormatFloat(rounded, 'f', maxDecimals, 64)
	if strings.Contains(text, ".") {
		text = strings.TrimRight(text, "0")
		text = strings.TrimRight(text, ".")
	}
	if text == "" || text == "-0" {
		return "0"
	}
	return text
}

// FormatRechargeQuickBonusBadgeText 生成右上角爆炸 HOT 赠送标签文案（如「赠送 50%」或「赠送 10元」）。
func FormatRechargeQuickBonusBadgeText(mode string, rate float64, gift float64) string {
	if rate <= 0 || gift <= 0 {
		return ""
	}
	if mode == RechargeQuickBadgeModeAmount {
		// 常规金额保留至多 2 位有效小数；极小赠金回退至 6 位避免误显示「赠送 0元」。
		rounded2 := util.RoundMoneyToDecimals(gift, util.RechargePrecision)
		if rounded2 > 0 {
			return "赠送 " + FormatRechargeQuickCompactNumber(rounded2, util.RechargePrecision) + "元"
		}
		return "赠送 " + FormatRechargeQuickCompactNumber(gift, util.MoneyPrecision) + "元"
	}
	return "赠送 " + FormatRechargeQuickCompactNumber(rate*100, 4) + "%"
}

// BuildRechargeQuickAmountOptions 将快捷金额配置与当前生效「充值阶梯赠送档位」联动解析为展示项。
//   - 自动比例/金额模式：仅当命中有效档位（赠金 > 0）且全局与单项均开启标签时，输出「赠送 50%」/「赠送 10元」。
//   - 自定义文本模式：只要全局与单项均开启标签且自定义文本非空，即输出管理员配置的自定义文案（不强制依赖命中档位）。
func BuildRechargeQuickAmountOptions(cfg RechargeQuickAmountsConfig, tiers []RechargePromotionTier) []RechargeQuickAmountOption {
	normalized, err := NormalizeRechargeQuickAmountsConfig(cfg)
	if err != nil {
		normalized = DefaultRechargeQuickAmountsConfig()
	}
	options := make([]RechargeQuickAmountOption, 0, len(normalized.Items))
	for _, item := range normalized.Items {
		effectiveMode := item.BadgeDisplayMode
		if effectiveMode == "" || effectiveMode == RechargeQuickBadgeModeInherit {
			effectiveMode = normalized.BadgeDisplayMode
		}
		option := RechargeQuickAmountOption{
			Amount:           item.Amount,
			ShowBonusBadge:   false,
			BadgeDisplayMode: effectiveMode,
		}
		if tier, matched := selectRechargePromotionTierFrom(tiers, item.Amount); matched {
			gift := util.RoundMoney(item.Amount * tier.Rate)
			if gift > 0 {
				option.MatchedTier = true
				option.TierThreshold = tier.Threshold
				option.TierRate = tier.Rate
				option.GiftAmount = gift
			}
		}
		if normalized.ShowBonusBadge && item.ShowBonusBadge {
			if effectiveMode == RechargeQuickBadgeModeCustom {
				if item.CustomBadgeText != "" {
					option.ShowBonusBadge = true
					option.BadgeText = item.CustomBadgeText
				}
			} else if option.MatchedTier {
				option.ShowBonusBadge = true
				option.BadgeText = FormatRechargeQuickBonusBadgeText(effectiveMode, option.TierRate, option.GiftAmount)
			}
		}
		options = append(options, option)
	}
	return options
}

// GetRechargeQuickAmountsConfigWithDB 从 system_settings 读取快捷金额配置。
// 缺键或持久化内容损坏时回退至默认六档配置，保证既有充值页面无感兼容。
func GetRechargeQuickAmountsConfigWithDB(db *gorm.DB) RechargeQuickAmountsConfig {
	if db == nil {
		return DefaultRechargeQuickAmountsConfig()
	}
	raw := strings.TrimSpace(getSystemSettingStringWithDefault(db, RechargeQuickAmountsConfigSettingKey, ""))
	if raw == "" {
		return DefaultRechargeQuickAmountsConfig()
	}
	var stored RechargeQuickAmountsConfig
	if err := json.Unmarshal([]byte(raw), &stored); err != nil {
		return DefaultRechargeQuickAmountsConfig()
	}
	normalized, err := NormalizeRechargeQuickAmountsConfig(stored)
	if err != nil {
		return DefaultRechargeQuickAmountsConfig()
	}
	return CloneRechargeQuickAmountsConfig(normalized)
}

// SaveRechargeQuickAmountsConfigWithDB 校验并持久化快捷金额与赠送标签配置。
func SaveRechargeQuickAmountsConfigWithDB(db *gorm.DB, cfg RechargeQuickAmountsConfig) (RechargeQuickAmountsConfig, error) {
	if db == nil {
		return RechargeQuickAmountsConfig{}, ErrRechargePromotionTierSchemaUnavailable
	}
	normalized, err := NormalizeRechargeQuickAmountsConfig(cfg)
	if err != nil {
		return RechargeQuickAmountsConfig{}, err
	}
	payload, err := json.Marshal(normalized)
	if err != nil {
		return RechargeQuickAmountsConfig{}, fmt.Errorf("编码快捷金额配置失败: %w", err)
	}
	if err := saveSystemSettingValue(db, RechargeQuickAmountsConfigSettingKey, string(payload), "账户充值快捷金额与赠送标签配置"); err != nil {
		return RechargeQuickAmountsConfig{}, err
	}
	return CloneRechargeQuickAmountsConfig(normalized), nil
}

// GetRechargeQuickAmountOptionsWithDB 读取当前生效的快捷金额展示列表与启用的赠送档位。
func GetRechargeQuickAmountOptionsWithDB(db *gorm.DB) ([]RechargeQuickAmountOption, []RechargePromotionTier) {
	cfg := GetRechargeQuickAmountsConfigWithDB(db)
	tiers := RechargePromotionTiersWithDB(db)
	if tiers == nil {
		tiers = []RechargePromotionTier{}
	}
	return BuildRechargeQuickAmountOptions(cfg, tiers), tiers
}
