package service

import (
	"errors"
	"fmt"
	"strings"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// 评价返现「待人工复核」通知（TODO.md §16.5）。
//
// # 为什么是第三条独立配置
//
// 工单通知（wecom_ticket_*）与风控告警（wecom_risk_*）各有自己的群机器人。
// 评价返现的待办量级与响应时限都和它们不同，共用一条通道会让三类消息互相淹没，
// 也会让「关掉风控告警」误关掉返现待办。所以配置键完全独立、默认关闭，
// 更新时只写自己的两个键，绝不回退去读别人的值。
//
// # 顺序
//
// 先写 pending 行（在评分事务内），再由后台 worker 发送：发送失败不回滚提交，
// 也不会让用户的一次提交因为群机器人抽风而失败。

const (
	// ReviewRebateNotifyEnabledSettingKey 是独立开关（默认 false）。
	ReviewRebateNotifyEnabledSettingKey = "wecom_review_rebate_notifications_enabled"
	// ReviewRebateNotifyWebhookURLSettingKey 是独立群机器人地址。
	ReviewRebateNotifyWebhookURLSettingKey = "wecom_review_rebate_webhook_url"
)

// ReviewRebateNotifyConfig 是通知的**内部**配置（含明文地址，绝不直接返回给前端）。
type ReviewRebateNotifyConfig struct {
	Enabled    bool
	WebhookURL string
}

// ReviewRebateNotifySettings 是管理端可见的设置视图。
//
// WebhookURL 恒为空字符串：它带凭据（key 就是权限本身），
// 任何「读回来再原样发出去」的接口都会把它泄露到前端日志/浏览器历史里。
type ReviewRebateNotifySettings struct {
	Enabled    bool   `json:"enabled"`
	Configured bool   `json:"configured"`
	WebhookURL string `json:"webhookUrl"`
	Preview    string `json:"preview"`
}

// UpdateReviewRebateNotifySettingsInput 是设置更新入参。
//
// 三个字段的语义（照抄工单/风控，保持一致）：
//   - Enabled=nil：保持现值；
//   - WebhookURL 为空或等于掩码：保持现值（前端回显的是掩码）；
//   - ClearWebhook=true：清空地址。
type UpdateReviewRebateNotifySettingsInput struct {
	Enabled      *bool  `json:"enabled"`
	WebhookURL   string `json:"webhookUrl"`
	ClearWebhook bool   `json:"clearWebhook"`
}

// GetReviewRebateNotifyConfigWithDB 读出内部配置。
func GetReviewRebateNotifyConfigWithDB(db *gorm.DB) (ReviewRebateNotifyConfig, error) {
	if db == nil {
		return ReviewRebateNotifyConfig{}, errors.New("数据库未初始化")
	}
	return ReviewRebateNotifyConfig{
		Enabled:    getBoolSystemSetting(db, ReviewRebateNotifyEnabledSettingKey),
		WebhookURL: strings.TrimSpace(getSystemSettingStringWithDefault(db, ReviewRebateNotifyWebhookURLSettingKey, "")),
	}, nil
}

// GetReviewRebateNotifySettingsWithDB 返回可下发的设置视图。
func GetReviewRebateNotifySettingsWithDB(db *gorm.DB) (ReviewRebateNotifySettings, error) {
	config, err := GetReviewRebateNotifyConfigWithDB(db)
	if err != nil {
		return ReviewRebateNotifySettings{}, err
	}
	return ReviewRebateNotifySettings{
		Enabled:    config.Enabled,
		Configured: config.WebhookURL != "",
		WebhookURL: "",
		Preview:    maskTicketWebhookURL(config.WebhookURL),
	}, nil
}

// UpdateReviewRebateNotifySettingsWithDB 保存通知设置。
//
// 校验方向：**只有启用时**才强制地址合法。允许「先关着、地址留空」，
// 这样运营可以先建通道再填地址；但一旦启用就必须能发出去，
// 否则等于给自己一个「已开启」的假象。
func UpdateReviewRebateNotifySettingsWithDB(db *gorm.DB, input UpdateReviewRebateNotifySettingsInput) (ReviewRebateNotifySettings, error) {
	if db == nil {
		return ReviewRebateNotifySettings{}, errors.New("数据库未初始化")
	}
	current, err := GetReviewRebateNotifyConfigWithDB(db)
	if err != nil {
		return ReviewRebateNotifySettings{}, err
	}
	webhook := current.WebhookURL
	switch {
	case input.ClearWebhook:
		webhook = ""
	case strings.TrimSpace(input.WebhookURL) != "" && input.WebhookURL != SecretMask:
		webhook = strings.TrimSpace(input.WebhookURL)
	}
	enabled := current.Enabled
	if input.Enabled != nil {
		enabled = *input.Enabled
	}
	if enabled {
		// validateTicketWecomWebhookURL 对空串返回 nil（那是「未配置」而不是「非法」），
		// 但**启用了却发不出去**比不启用更糟：运营会以为通道已经生效。
		if strings.TrimSpace(webhook) == "" {
			return ReviewRebateNotifySettings{}, ErrInvalidTicketWecomWebhook
		}
		if err := validateTicketWecomWebhookURL(webhook); err != nil {
			return ReviewRebateNotifySettings{}, err
		}
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		settings := []struct{ key, value, remark string }{
			{ReviewRebateNotifyEnabledSettingKey, map[bool]string{true: "true", false: "false"}[enabled], "是否启用评价返现待人工通知"},
			{ReviewRebateNotifyWebhookURLSettingKey, webhook, "评价返现待人工通知群机器人 Webhook（独立于工单与风控）"},
		}
		for _, item := range settings {
			if err := saveSystemSettingValue(tx, item.key, item.value, item.remark); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return ReviewRebateNotifySettings{}, err
	}
	return GetReviewRebateNotifySettingsWithDB(db)
}

// ReviewRebateNotifyEventID 生成稳定事件 ID。
//
// **不含时间戳**：重试、重复入队、进程重启都必须落到同一行，
// 否则「同一条提交转人工」会被推送多次（运营最讨厌的噪声）。
func ReviewRebateNotifyEventID(claimID int32, reason string) string {
	return fmt.Sprintf("review-rebate:%d:%s", claimID, strings.TrimSpace(reason))
}

// EnqueueReviewRebateManualNotificationInTx 在**调用方事务内**登记一条待发送通知。
//
// 用 OnConflict DoNothing 实现幂等：event_id 唯一索引撞键即忽略，
// 不依赖调用方先查（先查后写有竞态，两次并发仍会写两条）。
func EnqueueReviewRebateManualNotificationInTx(tx *gorm.DB, claimID int32, reason string) error {
	if tx == nil || claimID <= 0 {
		return nil
	}
	reason = strings.TrimSpace(reason)
	row := entity.ReviewRebateNotification{
		EventID: ReviewRebateNotifyEventID(claimID, reason),
		ClaimID: claimID,
		Kind:    entity.ReviewRebateNotifyKindManualReview,
		Reason:  reason,
		Status:  entity.ReviewRebateNotifyStatusPending,
	}
	return reviewRebateSession(tx).Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error
}
