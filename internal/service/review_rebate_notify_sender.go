package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"gorm.io/gorm"
)

// 待人工通知的发送侧（TODO.md §16.5 第二项）。
//
// 设计取舍：
//   - **单轮批量 + 幂等行**：每轮取一批 pending 行逐条发，成功置 sent，
//     失败累加 attempts 并把错误留在 last_error，达到上限置 failed。
//     不做「失败重排队」——那会让一条坏地址把整条通道堵死。
//   - **不阻塞审核**：发送失败绝不回滚 claim，也不影响人工列表的可达性。
//   - **不重试已 sent**：状态机只有 pending → sent / failed 两个出口。

const (
	reviewRebateNotifyMaxAttempts = 3
	reviewRebateNotifyBatchSize   = 20
	reviewRebateNotifyTimeout     = 10 * time.Second
)

// ReviewRebateNotifySender 是发送器接口（测试注入假实现）。
type ReviewRebateNotifySender interface {
	Send(ctx context.Context, webhookURL string, text string) error
}

// wecomReviewRebateNotifySender 用企业微信群机器人发纯文本。
type wecomReviewRebateNotifySender struct {
	client *http.Client
}

// NewWecomReviewRebateNotifySender 构造生产发送器。
func NewWecomReviewRebateNotifySender() ReviewRebateNotifySender {
	return wecomReviewRebateNotifySender{client: &http.Client{Timeout: reviewRebateNotifyTimeout}}
}

func (s wecomReviewRebateNotifySender) Send(ctx context.Context, webhookURL string, text string) error {
	if strings.TrimSpace(webhookURL) == "" {
		return fmt.Errorf("评价返现通知未配置 webhook")
	}
	payload, err := json.Marshal(map[string]any{
		"msgtype": "text",
		"text":    map[string]string{"content": text},
	})
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, webhookURL, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := s.client.Do(request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("webhook HTTP %d: %s", response.StatusCode, strings.TrimSpace(string(body)))
	}
	// 企业微信在 HTTP 200 里用 errcode 表达失败（地址失效、频率限制等）。
	var envelope struct {
		ErrCode int    `json:"errcode"`
		ErrMsg  string `json:"errmsg"`
	}
	if err := json.Unmarshal(body, &envelope); err == nil && envelope.ErrCode != 0 {
		return fmt.Errorf("webhook errcode %d: %s", envelope.ErrCode, envelope.ErrMsg)
	}
	return nil
}

// ReviewRebateManualReviewMessage 生成通知正文。
//
// 必须包含：提交号（定位）、商店（判断该去哪儿核）、原因（判断该谁处理）、
// 处理入口（告诉管理员去哪点）。**不含**截图、联系方式或凭据 ——
// 群机器人是扩散面，任何个人信息都不该出现在这里。
func ReviewRebateManualReviewMessage(claimID int32, source, reason string, at time.Time) string {
	store := map[string]string{
		entity.ReviewRebateSourceEdge:   "Microsoft Edge 扩展商店",
		entity.ReviewRebateSourceChrome: "Chrome 网上应用店",
	}[strings.ToLower(strings.TrimSpace(source))]
	if store == "" {
		store = "—"
	}
	reasonLabel := map[string]string{
		entity.ReviewRebateNotifyReasonLowConfidence:  "低置信度（低于活动门槛）",
		entity.ReviewRebateNotifyReasonNoRule:         "无可用规则",
		entity.ReviewRebateNotifyReasonManualRule:     "规则要求人工复核",
		entity.ReviewRebateNotifyReasonScoreFailed:    "评分失败",
		entity.ReviewRebateNotifyReasonAutoUnfinished: "自动处置未完成",
	}[strings.TrimSpace(reason)]
	if reasonLabel == "" {
		reasonLabel = strings.TrimSpace(reason)
	}
	if at.IsZero() {
		at = time.Now()
	}
	return fmt.Sprintf("【评价返现待人工复核】\n提交号：%d\n商店：%s\n原因：%s\n时间：%s\n处理入口：管理后台 → 评价返现管理 → 提交列表（仅管理员可访问）",
		claimID, store, reasonLabel, at.In(logger.ShanghaiLocation()).Format("2006-01-02 15:04:05"))
}

// SendPendingReviewRebateNotificationsOnce 跑一轮发送。
//
// 返回 sent / failed 便于调用方与测试断言实际发生了多少；错误只在读库失败时返回
// —— 单条发送失败不是「本轮失败」，它已经被记进那一行。
func SendPendingReviewRebateNotificationsOnce(ctx context.Context, db *gorm.DB, sender ReviewRebateNotifySender, now time.Time) (sent int, failed int, err error) {
	if db == nil || sender == nil {
		return 0, 0, nil
	}
	config, err := GetReviewRebateNotifyConfigWithDB(db)
	if err != nil {
		return 0, 0, err
	}
	// 关闭或未配置：一行都不发，也**不改状态** —— 打开开关后这些行仍应被补发。
	if !config.Enabled || strings.TrimSpace(config.WebhookURL) == "" {
		return 0, 0, nil
	}
	var rows []entity.ReviewRebateNotification
	if err := reviewRebateSession(db).
		Where("status = ? AND attempts < ?", entity.ReviewRebateNotifyStatusPending, reviewRebateNotifyMaxAttempts).
		Order("created_at asc, id asc").Limit(reviewRebateNotifyBatchSize).Find(&rows).Error; err != nil {
		return 0, 0, err
	}
	for _, row := range rows {
		source := ""
		if claim, claimErr := GetReviewRebateClaimWithDB(db, row.ClaimID); claimErr == nil {
			source = claim.Source
		}
		text := ReviewRebateManualReviewMessage(row.ClaimID, source, row.Reason, now)
		if sendErr := sender.Send(ctx, config.WebhookURL, text); sendErr != nil {
			attempts := row.Attempts + 1
			status := entity.ReviewRebateNotifyStatusPending
			if attempts >= reviewRebateNotifyMaxAttempts {
				status = entity.ReviewRebateNotifyStatusFailed
				failed++
			}
			updateErr := reviewRebateSession(db).Model(&entity.ReviewRebateNotification{}).Where("id = ?", row.ID).
				Updates(map[string]any{
					"attempts":   attempts,
					"status":     status,
					"last_error": truncateReviewRebateNotifyError(sendErr.Error()),
				}).Error
			if updateErr != nil {
				return sent, failed, updateErr
			}
			logger.SysWarn("评价返现待人工通知发送失败: " + logger.RedactSecrets(sendErr.Error()))
			continue
		}
		sentAt := now
		if updateErr := reviewRebateSession(db).Model(&entity.ReviewRebateNotification{}).Where("id = ?", row.ID).
			Updates(map[string]any{
				"status":     entity.ReviewRebateNotifyStatusSent,
				"attempts":   row.Attempts + 1,
				"sent_at":    &sentAt,
				"last_error": "",
			}).Error; updateErr != nil {
			return sent, failed, updateErr
		}
		sent++
	}
	return sent, failed, nil
}

// RunReviewRebateNotifyWorker 周期性跑发送，直到 ctx 结束。
//
// interval <= 0 时按 30s 处理；每轮都重新读配置（管理员可能刚打开开关）。
func RunReviewRebateNotifyWorker(ctx context.Context, db *gorm.DB, sender ReviewRebateNotifySender, interval time.Duration) {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	timer := time.NewTimer(interval)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			if _, _, err := SendPendingReviewRebateNotificationsOnce(ctx, db, sender, time.Now()); err != nil {
				logger.SysWarn("评价返现待人工通知轮询失败: " + logger.RedactSecrets(err.Error()))
			}
			timer.Reset(interval)
		}
	}
}

func truncateReviewRebateNotifyError(text string) string {
	text = strings.TrimSpace(text)
	if len(text) > 255 {
		return text[:255]
	}
	return text
}

// enqueueReviewRebateManualNotificationBestEffort 在非事务路径上登记通知。
//
// 通知登记失败**不能**影响主流程（评分/处置已经落库），因此只记日志。
func enqueueReviewRebateManualNotificationBestEffort(db *gorm.DB, claimID int32, reason string) {
	if db == nil || claimID <= 0 {
		return
	}
	if err := EnqueueReviewRebateManualNotificationInTx(db, claimID, reason); err != nil {
		logger.SysWarn("评价返现待人工通知登记失败: " + logger.RedactSecrets(err.Error()))
	}
}
