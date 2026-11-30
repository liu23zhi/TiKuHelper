package service

import (
	"errors"
	"strings"
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
)

// TODO.md §16.5 第一、三项：独立的 Webhook 配置 + 稳定事件 ID 的待人工通知。
//
// 三条硬约束：
//  1. 事件 ID 必须**稳定**（同 claim 同原因恒定），否则重试/重跑会重复推送；
//  2. 入队只写 pending 行，不发包（发送在异步 worker 里，失败不影响审核）；
//  3. 配置与工单/风控完全独立，且默认关闭。

func TestReviewRebateNotifyEventIDIsStableAndSpecific(t *testing.T) {
	first := ReviewRebateNotifyEventID(7, entity.ReviewRebateNotifyReasonLowConfidence)
	second := ReviewRebateNotifyEventID(7, entity.ReviewRebateNotifyReasonLowConfidence)
	if first != second {
		t.Fatalf("event id must be stable, got %q and %q", first, second)
	}
	if first != "review-rebate:7:low_confidence" {
		t.Fatalf("event id = %q, want review-rebate:7:low_confidence", first)
	}
	// 不同原因必须是不同事件：低置信度与评分失败要各推一次。
	if other := ReviewRebateNotifyEventID(7, entity.ReviewRebateNotifyReasonScoreFailed); other == first {
		t.Fatalf("different reasons must not share an event id (%q)", other)
	}
	if other := ReviewRebateNotifyEventID(8, entity.ReviewRebateNotifyReasonLowConfidence); other == first {
		t.Fatalf("different claims must not share an event id (%q)", other)
	}
}

func TestEnqueueReviewRebateManualNotificationIsIdempotent(t *testing.T) {
	db := newReviewRebateTestDB(t)
	claimID := int32(41)
	for i := 0; i < 3; i++ {
		if err := EnqueueReviewRebateManualNotificationInTx(db, claimID, entity.ReviewRebateNotifyReasonLowConfidence); err != nil {
			t.Fatalf("enqueue #%d: %v", i+1, err)
		}
	}
	var rows []entity.ReviewRebateNotification
	if err := db.Order("id asc").Find(&rows).Error; err != nil {
		t.Fatalf("list notifications: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d after three enqueues of the same event, want 1", len(rows))
	}
	if rows[0].Status != entity.ReviewRebateNotifyStatusPending {
		t.Fatalf("status = %q, want pending (enqueue must not send)", rows[0].Status)
	}
	if rows[0].ClaimID != claimID || rows[0].Kind != entity.ReviewRebateNotifyKindManualReview {
		t.Fatalf("row = %+v, want claim 41 / manual_review", rows[0])
	}

	// 不同原因各自一行。
	if err := EnqueueReviewRebateManualNotificationInTx(db, claimID, entity.ReviewRebateNotifyReasonScoreFailed); err != nil {
		t.Fatalf("enqueue second reason: %v", err)
	}
	var count int64
	if err := db.Model(&entity.ReviewRebateNotification{}).Count(&count).Error; err != nil {
		t.Fatalf("count: %v", err)
	}
	if count != 2 {
		t.Fatalf("rows = %d, want 2 (one per reason)", count)
	}
}

func TestReviewRebateNotifySettingsDefaultOffAndMaskTheWebhook(t *testing.T) {
	db := newReviewRebateTestDB(t)

	settings, err := GetReviewRebateNotifySettingsWithDB(db)
	if err != nil {
		t.Fatalf("read settings: %v", err)
	}
	if settings.Enabled || settings.Configured {
		t.Fatalf("default settings = %+v, want disabled and unconfigured", settings)
	}

	// 启用但没填地址 → 必须拒绝（否则启用了一个永远发不出去的通道）。
	enabled := true
	if _, err := UpdateReviewRebateNotifySettingsWithDB(db, UpdateReviewRebateNotifySettingsInput{Enabled: &enabled}); !errors.Is(err, ErrInvalidTicketWecomWebhook) {
		t.Fatalf("err = %v, want ErrInvalidTicketWecomWebhook when enabling without a webhook", err)
	}

	// 非法地址 → 拒绝。
	bad := "https://example.com/not-a-wecom-robot"
	if _, err := UpdateReviewRebateNotifySettingsWithDB(db, UpdateReviewRebateNotifySettingsInput{Enabled: &enabled, WebhookURL: bad}); !errors.Is(err, ErrInvalidTicketWecomWebhook) {
		t.Fatalf("err = %v, want ErrInvalidTicketWecomWebhook for a non-wecom URL", err)
	}

	// 合法保存 → 读回时 URL 恒为空、preview 掩码。
	good := "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=11111111-2222-3333-4444-555555555555"
	saved, err := UpdateReviewRebateNotifySettingsWithDB(db, UpdateReviewRebateNotifySettingsInput{Enabled: &enabled, WebhookURL: good})
	if err != nil {
		t.Fatalf("save valid webhook: %v", err)
	}
	if !saved.Enabled || !saved.Configured {
		t.Fatalf("saved settings = %+v, want enabled + configured", saved)
	}
	if saved.WebhookURL != "" {
		t.Fatalf("webhookUrl = %q, want empty (credential must never round-trip)", saved.WebhookURL)
	}
	if saved.Preview == "" || strings.Contains(saved.Preview, "555555555555") {
		t.Fatalf("preview = %q, want a masked form", saved.Preview)
	}

	// 与工单/风控必须互不影响：两套旧配置保持原值。
	for _, key := range []string{"wecom_ticket_webhook_url", "wecom_risk_webhook_url"} {
		var count int64
		if err := db.Model(&entity.SystemSetting{}).Where("`key` = ?", key).Count(&count).Error; err != nil {
			t.Fatalf("count %s: %v", key, err)
		}
		if count != 0 {
			t.Fatalf("%s must not be written by the review-rebate settings update", key)
		}
	}
}
