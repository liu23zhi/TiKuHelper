package service

import (
	"errors"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

func openRechargeQuickAmountsTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&entity.SystemSetting{}, &entity.RechargePromotionTierRule{}); err != nil {
		t.Fatalf("migrate tables: %v", err)
	}
	return db
}

func TestRechargeQuickAmountsDefaultsAndLinkageWithPromotionTiers(t *testing.T) {
	db := openRechargeQuickAmountsTestDB(t)

	// 1. 未配置快捷金额且无赠送档位：返回默认六档且不显示任何赠送标签。
	cfg := GetRechargeQuickAmountsConfigWithDB(db)
	if !cfg.ShowBonusBadge || cfg.BadgeDisplayMode != RechargeQuickBadgeModePercent {
		t.Fatalf("unexpected default badge config: %+v", cfg)
	}
	if len(cfg.Items) != 6 || cfg.Items[0].Amount != 10 || cfg.Items[5].Amount != 500 {
		t.Fatalf("unexpected default items: %+v", cfg.Items)
	}
	options, tiers := GetRechargeQuickAmountOptionsWithDB(db)
	if len(tiers) != 0 || len(options) != 6 {
		t.Fatalf("expected 0 tiers and 6 options, got %d tiers / %d options", len(tiers), len(options))
	}
	for _, opt := range options {
		if opt.MatchedTier || opt.ShowBonusBadge || opt.BadgeText != "" {
			t.Fatalf("expected no bonus badge when no tiers active: %+v", opt)
		}
	}

	// 2. 配置赠送档位后自动联动（满 20 送 50%，满 100 送 25%）。
	enabled := true
	disabled := false
	if _, err := ReplaceRechargePromotionTierRulesWithDB(db, []RechargePromotionTierInput{
		{Threshold: 20, Rate: 0.5, Enabled: &enabled},
		{Threshold: 100, Rate: 0.25, Enabled: &enabled},
		{Threshold: 500, Rate: 0.8, Enabled: &disabled},
	}); err != nil {
		t.Fatalf("replace tiers: %v", err)
	}

	options, tiers = GetRechargeQuickAmountOptionsWithDB(db)
	if len(tiers) != 2 {
		t.Fatalf("expected 2 enabled tiers, got %d", len(tiers))
	}
	// 10 未命中档位
	if options[0].MatchedTier || options[0].ShowBonusBadge {
		t.Fatalf("10 should not match any tier: %+v", options[0])
	}
	// 20 命中 20 档（50%，送 10 元）
	if !options[1].MatchedTier || !options[1].ShowBonusBadge || options[1].BadgeText != "赠送 50%" || options[1].GiftAmount != 10 {
		t.Fatalf("unexpected option for 20: %+v", options[1])
	}
	// 500 不应命中被停用的 500 档，而是命中 100 档（25%，送 125 元）
	if !options[5].MatchedTier || options[5].TierThreshold != 100 || options[5].BadgeText != "赠送 25%" || options[5].GiftAmount != 125 {
		t.Fatalf("unexpected option for 500: %+v", options[5])
	}

	// 3. 保存自定义快捷金额、全局/单项开关与按比例/按金额/自定义文本展示模式。
	saved, err := SaveRechargeQuickAmountsConfigWithDB(db, RechargeQuickAmountsConfig{
		ShowBonusBadge:   true,
		BadgeDisplayMode: RechargeQuickBadgeModeAmount,
		Items: []RechargeQuickAmountItem{
			{Amount: 10, ShowBonusBadge: true, BadgeDisplayMode: RechargeQuickBadgeModeCustom, CustomBadgeText: "新手专享"},
			{Amount: 19.99, ShowBonusBadge: true, BadgeDisplayMode: RechargeQuickBadgeModeInherit},
			{Amount: 20, ShowBonusBadge: true, BadgeDisplayMode: RechargeQuickBadgeModeInherit},
			{Amount: 50, ShowBonusBadge: false, BadgeDisplayMode: RechargeQuickBadgeModePercent},
			{Amount: 100, ShowBonusBadge: true, BadgeDisplayMode: RechargeQuickBadgeModePercent},
		},
	})
	if err != nil {
		t.Fatalf("save quick amounts: %v", err)
	}
	if saved.BadgeDisplayMode != RechargeQuickBadgeModeAmount || len(saved.Items) != 5 {
		t.Fatalf("unexpected saved config: %+v", saved)
	}

	options, _ = GetRechargeQuickAmountOptionsWithDB(db)
	if len(options) != 5 {
		t.Fatalf("expected 5 options, got %d", len(options))
	}
	if options[0].MatchedTier || !options[0].ShowBonusBadge || options[0].BadgeDisplayMode != RechargeQuickBadgeModeCustom || options[0].BadgeText != "新手专享" {
		t.Fatalf("10 with custom badge should show '新手专享' even without matching tier: %+v", options[0])
	}
	if options[1].ShowBonusBadge || options[1].MatchedTier {
		t.Fatalf("19.99 should not match tier 20: %+v", options[1])
	}
	if !options[2].ShowBonusBadge || options[2].BadgeText != "赠送 10元" {
		t.Fatalf("20 should show amount badge '赠送 10元', got %+v", options[2])
	}
	if !options[3].MatchedTier || options[3].ShowBonusBadge || options[3].BadgeText != "" {
		t.Fatalf("50 has item badge disabled, should still record matchedTier but hide badge: %+v", options[3])
	}
	if !options[4].ShowBonusBadge || options[4].BadgeText != "赠送 25%" {
		t.Fatalf("100 overrides mode to percent, got %+v", options[4])
	}

	// 4. ListRechargePromotionTierRulesWithDB 同时返回当前快捷金额配置。
	listed, err := ListRechargePromotionTierRulesWithDB(db)
	if err != nil {
		t.Fatalf("list tiers: %v", err)
	}
	if len(listed.QuickAmounts.Items) != 5 || listed.QuickAmounts.Items[0].CustomBadgeText != "新手专享" {
		t.Fatalf("expected tier list to embed saved quickAmounts with custom text, got %+v", listed.QuickAmounts)
	}

	// 5. 关闭全局标签开关：全部快捷项（含自定义文本项）均不显示右上角标签，但保留 matchedTier / giftAmount。
	if _, err := SaveRechargeQuickAmountsConfigWithDB(db, RechargeQuickAmountsConfig{
		ShowBonusBadge:   false,
		BadgeDisplayMode: RechargeQuickBadgeModePercent,
		Items:            saved.Items,
	}); err != nil {
		t.Fatalf("disable global badge: %v", err)
	}
	options, _ = GetRechargeQuickAmountOptionsWithDB(db)
	for _, opt := range options {
		if opt.ShowBonusBadge || opt.BadgeText != "" {
			t.Fatalf("global badge disabled should hide all badges: %+v", opt)
		}
	}
	if !options[2].MatchedTier || options[2].GiftAmount != 10 {
		t.Fatalf("matchedTier and giftAmount should remain available: %+v", options[2])
	}

	// 6. 显式保存空数组应保留为空，而不是回退到默认六档。
	if _, err := SaveRechargeQuickAmountsConfigWithDB(db, RechargeQuickAmountsConfig{
		ShowBonusBadge:   true,
		BadgeDisplayMode: RechargeQuickBadgeModePercent,
		Items:            []RechargeQuickAmountItem{},
	}); err != nil {
		t.Fatalf("save empty quick amounts: %v", err)
	}
	reloaded := GetRechargeQuickAmountsConfigWithDB(db)
	if len(reloaded.Items) != 0 {
		t.Fatalf("explicit empty quick amounts should stay empty, got %+v", reloaded.Items)
	}
}

func TestNormalizeRechargeQuickAmountsConfigRejectsInvalidInputs(t *testing.T) {
	cases := []struct {
		name    string
		cfg     RechargeQuickAmountsConfig
		wantErr string
	}{
		{
			name:    "invalid global display mode",
			cfg:     RechargeQuickAmountsConfig{BadgeDisplayMode: "bogus"},
			wantErr: "默认赠送标签格式",
		},
		{
			name: "zero amount",
			cfg: RechargeQuickAmountsConfig{
				Items: []RechargeQuickAmountItem{{Amount: 0}},
			},
			wantErr: "大于 0",
		},
		{
			name: "negative amount",
			cfg: RechargeQuickAmountsConfig{
				Items: []RechargeQuickAmountItem{{Amount: -10}},
			},
			wantErr: "大于 0",
		},
		{
			name: "duplicate rounded amount",
			cfg: RechargeQuickAmountsConfig{
				Items: []RechargeQuickAmountItem{{Amount: 10.001}, {Amount: 10.004}},
			},
			wantErr: "重复",
		},
		{
			name: "invalid item display mode",
			cfg: RechargeQuickAmountsConfig{
				Items: []RechargeQuickAmountItem{{Amount: 10, BadgeDisplayMode: "invalid"}},
			},
			wantErr: "标签格式无效",
		},
		{
			name: "empty custom text when custom badge enabled",
			cfg: RechargeQuickAmountsConfig{
				ShowBonusBadge: true,
				Items:          []RechargeQuickAmountItem{{Amount: 10, ShowBonusBadge: true, BadgeDisplayMode: RechargeQuickBadgeModeCustom, CustomBadgeText: "   "}},
			},
			wantErr: "填写自定义文本",
		},
		{
			name: "too long custom text",
			cfg: RechargeQuickAmountsConfig{
				ShowBonusBadge: true,
				Items:          []RechargeQuickAmountItem{{Amount: 10, ShowBonusBadge: true, BadgeDisplayMode: RechargeQuickBadgeModeCustom, CustomBadgeText: strings.Repeat("赞", MaxRechargeQuickBadgeTextRunes+1)}},
			},
			wantErr: "不能超过",
		},
		{
			name: "newline in custom text",
			cfg: RechargeQuickAmountsConfig{
				ShowBonusBadge: true,
				Items:          []RechargeQuickAmountItem{{Amount: 10, ShowBonusBadge: true, BadgeDisplayMode: RechargeQuickBadgeModeCustom, CustomBadgeText: "限时\n立送"}},
			},
			wantErr: "换行",
		},
		{
			name: "too many items",
			cfg: func() RechargeQuickAmountsConfig {
				items := make([]RechargeQuickAmountItem, MaxRechargeQuickAmounts+1)
				for i := range items {
					items[i] = RechargeQuickAmountItem{Amount: float64(i + 1)}
				}
				return RechargeQuickAmountsConfig{Items: items}
			}(),
			wantErr: "最多配置",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NormalizeRechargeQuickAmountsConfig(tc.cfg)
			if !errors.Is(err, ErrInvalidRechargeQuickAmountsConfig) {
				t.Fatalf("expected ErrInvalidRechargeQuickAmountsConfig, got %v", err)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %q", tc.wantErr, err.Error())
			}
		})
	}
}
