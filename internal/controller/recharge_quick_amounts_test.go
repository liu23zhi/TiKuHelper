package controller

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
)

func TestRechargeQuickAmountsControllerAndUserInfoLinkage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newRegisterLevelTestDB(t)
	if err := db.AutoMigrate(&entity.SystemSetting{}, &entity.RechargePromotionTierRule{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	admin := &entity.User{ID: 1, Username: "admin-quick", Role: "admin", Status: "enabled"}
	ordinary := &entity.User{ID: 2, Username: "user-quick", Role: "user", Status: "enabled"}

	// 1. 普通用户访问管理端快捷金额接口应被拒绝（403）。
	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/admin/recharge-quick-amounts", nil)
	ctx.Set("user", ordinary)
	RechargeQuickAmountsGet(ctx)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin GET, got %d", rec.Code)
	}

	// 2. 管理员保存赠送档位（满 20 送 50%，满 100 送 20%）。
	enabled := true
	if _, err := service.ReplaceRechargePromotionTierRulesWithDB(db, []service.RechargePromotionTierInput{
		{Threshold: 20, Rate: 0.5, Enabled: &enabled},
		{Threshold: 100, Rate: 0.2, Enabled: &enabled},
	}); err != nil {
		t.Fatalf("replace tiers: %v", err)
	}

	// 3. 管理员通过 PUT 接口保存快捷金额配置（包含按比例、按金额、自定义文本与不显示四种形态）。
	body := `{"showBonusBadge":true,"badgeDisplayMode":"percent","items":[{"amount":10,"showBonusBadge":true,"badgeDisplayMode":"custom","customBadgeText":"首充推荐"},{"amount":20,"showBonusBadge":true,"badgeDisplayMode":"amount"},{"amount":50,"showBonusBadge":false,"badgeDisplayMode":"percent"},{"amount":100,"showBonusBadge":true,"badgeDisplayMode":"percent"}]}`
	rec = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(rec)
	ctx.Request = httptest.NewRequest(http.MethodPut, "/api/admin/recharge-quick-amounts", bytes.NewBufferString(body))
	ctx.Request.Header.Set("Content-Type", "application/json")
	ctx.Set("user", admin)
	RechargeQuickAmountsSave(ctx)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on save, got %d: %s", rec.Code, rec.Body.String())
	}

	var saveResp struct {
		Config  service.RechargeQuickAmountsConfig  `json:"config"`
		Options []service.RechargeQuickAmountOption `json:"options"`
		Tiers   []service.RechargePromotionTier     `json:"tiers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &saveResp); err != nil {
		t.Fatalf("decode save resp: %v", err)
	}
	if len(saveResp.Options) != 4 || !saveResp.Options[0].ShowBonusBadge || saveResp.Options[0].BadgeText != "首充推荐" {
		t.Fatalf("unexpected custom option: %+v", saveResp.Options)
	}
	if saveResp.Options[1].BadgeText != "赠送 10元" || saveResp.Options[2].ShowBonusBadge || saveResp.Options[3].BadgeText != "赠送 20%" {
		t.Fatalf("unexpected linked badges: %+v", saveResp.Options)
	}

	// 4. 非法重复金额或空自定义文案返回 400。
	dupBody := `{"showBonusBadge":true,"badgeDisplayMode":"percent","items":[{"amount":20,"showBonusBadge":true,"badgeDisplayMode":"inherit"},{"amount":20,"showBonusBadge":false,"badgeDisplayMode":"inherit"}]}`
	rec = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(rec)
	ctx.Request = httptest.NewRequest(http.MethodPut, "/api/admin/recharge-quick-amounts", bytes.NewBufferString(dupBody))
	ctx.Request.Header.Set("Content-Type", "application/json")
	ctx.Set("user", admin)
	RechargeQuickAmountsSave(ctx)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on duplicate quick amount, got %d: %s", rec.Code, rec.Body.String())
	}

	emptyCustomBody := `{"showBonusBadge":true,"badgeDisplayMode":"percent","items":[{"amount":20,"showBonusBadge":true,"badgeDisplayMode":"custom","customBadgeText":"  "}]}`
	rec = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(rec)
	ctx.Request = httptest.NewRequest(http.MethodPut, "/api/admin/recharge-quick-amounts", bytes.NewBufferString(emptyCustomBody))
	ctx.Request.Header.Set("Content-Type", "application/json")
	ctx.Set("user", admin)
	RechargeQuickAmountsSave(ctx)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on blank custom badge text, got %d: %s", rec.Code, rec.Body.String())
	}

	// 5. 普通用户拉取 /api/user/info 时可直接获得联动后的快捷金额、自定义/赠送爆炸标签与有效档位。
	rec = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(rec)
	ctx.Request = httptest.NewRequest(http.MethodGet, "/api/user/info", nil)
	ctx.Set("user", ordinary)
	UserInfo(ctx)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 from UserInfo, got %d: %s", rec.Code, rec.Body.String())
	}
	var userResp struct {
		RechargeQuickAmounts   []service.RechargeQuickAmountOption `json:"rechargeQuickAmounts"`
		RechargePromotionTiers []service.RechargePromotionTier     `json:"rechargePromotionTiers"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &userResp); err != nil {
		t.Fatalf("decode UserInfo: %v", err)
	}
	if len(userResp.RechargeQuickAmounts) != 4 || len(userResp.RechargePromotionTiers) != 2 {
		t.Fatalf("unexpected UserInfo payload: %+v", userResp)
	}
	if !userResp.RechargeQuickAmounts[0].ShowBonusBadge || userResp.RechargeQuickAmounts[0].BadgeText != "首充推荐" {
		t.Fatalf("expected 10 yuan option to carry custom badge '首充推荐', got %+v", userResp.RechargeQuickAmounts[0])
	}
	if !userResp.RechargeQuickAmounts[1].ShowBonusBadge || userResp.RechargeQuickAmounts[1].BadgeText != "赠送 10元" {
		t.Fatalf("expected 20 yuan option to carry '赠送 10元', got %+v", userResp.RechargeQuickAmounts[1])
	}
	if userResp.RechargeQuickAmounts[2].ShowBonusBadge {
		t.Fatalf("expected 50 yuan option badge to stay hidden, got %+v", userResp.RechargeQuickAmounts[2])
	}
	if !userResp.RechargeQuickAmounts[3].ShowBonusBadge || userResp.RechargeQuickAmounts[3].BadgeText != "赠送 20%" {
		t.Fatalf("expected 100 yuan option to carry '赠送 20%%', got %+v", userResp.RechargeQuickAmounts[3])
	}
}
