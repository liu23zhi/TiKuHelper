package service

import (
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"

	"gorm.io/gorm"
)

type TicketWecomSettings struct {
	ReviewRebateEnabled bool     `json:"reviewRebateEnabled"`
	Enabled             bool     `json:"enabled"`
	Configured          bool     `json:"configured"`
	WebhookURL          string   `json:"webhookUrl"`
	Preview             string   `json:"preview"`
	MentionedList       []string `json:"mentionedList"`
}

type UpdateTicketWecomSettingsInput struct {
	ReviewRebateEnabled *bool    `json:"reviewRebateEnabled"`
	Enabled             *bool    `json:"enabled"`
	WebhookURL          string   `json:"webhookUrl"`
	ClearWebhook        bool     `json:"clearWebhook"`
	MentionedList       []string `json:"mentionedList"`
}

var ErrInvalidTicketWecomWebhook = errors.New("企业微信工单 Webhook 必须是 HTTPS 群机器人地址")

func GetTicketWecomSettingsWithDB(db *gorm.DB) (TicketWecomSettings, error) {
	config, err := GetTicketWecomConfigWithDB(db)
	if err != nil {
		return TicketWecomSettings{}, err
	}
	return TicketWecomSettings{
		Enabled: config.Enabled, ReviewRebateEnabled: config.ReviewRebateEnabled, Configured: strings.TrimSpace(config.WebhookURL) != "",
		// Never return the credential-bearing URL; blank updates retain it.
		WebhookURL: "",
		Preview:    maskTicketWebhookURL(config.WebhookURL), MentionedList: config.MentionedList,
	}, nil
}

func UpdateTicketWecomSettingsWithDB(db *gorm.DB, input UpdateTicketWecomSettingsInput) (TicketWecomSettings, error) {
	if db == nil {
		return TicketWecomSettings{}, errors.New("数据库未初始化")
	}
	config, err := GetTicketWecomConfigWithDB(db)
	if err != nil {
		return TicketWecomSettings{}, err
	}
	webhook := config.WebhookURL
	switch {
	case input.ClearWebhook:
		webhook = ""
	case strings.TrimSpace(input.WebhookURL) != "" && input.WebhookURL != SecretMask:
		webhook = strings.TrimSpace(input.WebhookURL)
	}
	enabled := config.Enabled
	if input.Enabled != nil {
		enabled = *input.Enabled
	}
	if input.ReviewRebateEnabled != nil && *input.ReviewRebateEnabled {
		if err := validateTicketWecomConfig(TicketWecomConfig{Enabled: enabled, WebhookURL: webhook}); err != nil {
			return TicketWecomSettings{}, ErrInvalidTicketWecomWebhook
		}
	}
	if enabled {
		if err := validateTicketWecomWebhookURL(webhook); err != nil {
			return TicketWecomSettings{}, err
		}
	}
	mentioned := config.MentionedList
	if input.MentionedList != nil {
		mentioned = normalizeTicketMentionedList(input.MentionedList)
	}
	encoded, err := json.Marshal(mentioned)
	if err != nil {
		return TicketWecomSettings{}, err
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		type setting struct{ key, value, remark string }
		var settings []setting
		if input.Enabled != nil {
			settings = append(settings, setting{TicketWecomEnabledSettingKey, map[bool]string{true: "true", false: "false"}[enabled], "是否启用企业微信工单通知"})
		}
		if input.ClearWebhook || (strings.TrimSpace(input.WebhookURL) != "" && input.WebhookURL != SecretMask) {
			settings = append(settings, setting{TicketWecomWebhookURLSettingKey, webhook, "企业微信工单群机器人 Webhook"})
		}
		if input.MentionedList != nil {
			settings = append(settings, setting{TicketWecomMentionedListSettingKey, string(encoded), "企业微信工单通知 @成员 ID"})
		}
		for _, item := range settings {
			if err := saveSystemSettingValue(tx, item.key, item.value, item.remark); err != nil {
				return err
			}
		}
		destinationChanged := webhook != config.WebhookURL
		groupDisabled := input.Enabled != nil && !enabled
		if input.ReviewRebateEnabled != nil || destinationChanged || groupDisabled {
			approval := config.reviewRebateApproval
			if destinationChanged || groupDisabled || (input.ReviewRebateEnabled != nil && !*input.ReviewRebateEnabled) {
				approval = ""
			}
			if input.ReviewRebateEnabled != nil && *input.ReviewRebateEnabled && (destinationChanged || !config.ReviewRebateEnabled) {
				approval = newReviewRebateTicketApproval(webhook)
			}
			if approval != config.reviewRebateApproval {
				if err := saveSystemSettingValue(tx, TicketWecomReviewRebateEnabledSettingKey, approval, "评价返现工单提醒的接收方授权"); err != nil {
					return err
				}
			}
			if approval != config.reviewRebateApproval || destinationChanged || groupDisabled {
				if err := tx.Model(&entity.TicketNotification{}).
					Where("event_type LIKE ? ESCAPE '!' AND status IN ?", strings.ReplaceAll(ticketEventReviewRebateManual, "_", "!_")+"%", []string{ticketNotificationPending, ticketNotificationSending, ticketNotificationFailed}).
					Updates(map[string]interface{}{"status": ticketNotificationSkipped, "last_error": errReviewRebateTicketWebhookDisabled.Error(), "next_attempt_at": nil}).Error; err != nil {
					return err
				}
			}
		}
		// Disabling or clearing the integration must make existing pending
		// outbox rows terminal in the same transaction as the configuration
		// change. They must never be replayed automatically after re-enabling.
		if configErr := validateTicketWecomConfig(TicketWecomConfig{Enabled: enabled, WebhookURL: webhook}); configErr != nil {
			_, err := skipPendingTicketNotificationsInTx(tx, configErr.Error(), time.Now())
			return err
		}
		return nil
	})
	if err != nil {
		return TicketWecomSettings{}, err
	}
	return GetTicketWecomSettingsWithDB(db)
}

func validateTicketWecomWebhookURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed == nil {
		return ErrInvalidTicketWecomWebhook
	}
	host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if !strings.EqualFold(parsed.Scheme, "https") || host != "qyapi.weixin.qq.com" || parsed.User != nil || (parsed.Port() != "" && parsed.Port() != "443") || parsed.Path != "/cgi-bin/webhook/send" || strings.TrimSpace(parsed.Query().Get("key")) == "" || strings.Contains(raw, "#") {
		return ErrInvalidTicketWecomWebhook
	}
	return nil
}

func maskTicketWebhookURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Host == "" {
		return ""
	}
	preview := url.URL{Scheme: parsed.Scheme, Host: parsed.Host, Path: parsed.Path, RawQuery: "key=已配置"}
	return preview.String()
}

func normalizeTicketMentionedList(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || len([]rune(value)) > 64 {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

func TicketWebhookErrorMessage(err error, webhookURL string) string {
	if err == nil {
		return ""
	}
	return redactTicketWebhookError(err.Error(), webhookURL)
}
