package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

// TODO.md §16.5 第二项：转人工通知的发送、重试与「自动结论不通知」。
//
// 四条用例对应四个失败模式：
//  1. 开关关闭时**不发**（否则等于绕过开关）；
//  2. 启用时发一条，内容含提交号/商店/原因/入口（缺了管理员无法定位）；
//  3. 发送失败要累加 attempts，达上限置 failed 且不留 pending 残行；
//  4. 自动批准/驳回**不产生**待人工通知（自动结论不是待办）。

type fakeReviewRebateNotifySender struct {
	mu       sync.Mutex
	sent     []string
	failWith error
	calls    int
}

func (f *fakeReviewRebateNotifySender) Send(_ context.Context, _ string, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.failWith != nil {
		return f.failWith
	}
	f.sent = append(f.sent, text)
	return nil
}

func enableReviewRebateNotify(t *testing.T, db *gorm.DB, enabled bool) {
	t.Helper()
	enabledPtr := enabled
	webhook := "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=11111111-2222-3333-4444-555555555555"
	if !enabled {
		// 关闭态也先把地址存好：这样「关闭」与「未配置」不会混为一谈。
		webhook = ""
	}
	if _, err := UpdateReviewRebateNotifySettingsWithDB(db, UpdateReviewRebateNotifySettingsInput{
		Enabled: &enabledPtr, WebhookURL: webhook,
	}); err != nil {
		t.Fatalf("enable notify: %v", err)
	}
}

func seedPendingReviewRebateNotification(t *testing.T, db *gorm.DB, claimID int32, reason string) {
	t.Helper()
	if err := EnqueueReviewRebateManualNotificationInTx(db, claimID, reason); err != nil {
		t.Fatalf("enqueue notification: %v", err)
	}
}

func TestSendPendingReviewRebateNotificationsSkipsWhenDisabled(t *testing.T) {
	db := newReviewRebateTestDB(t)
	enableReviewRebateNotify(t, db, false)
	seedPendingReviewRebateNotification(t, db, 51, entity.ReviewRebateNotifyReasonLowConfidence)

	sender := &fakeReviewRebateNotifySender{}
	sent, failed, err := SendPendingReviewRebateNotificationsOnce(context.Background(), db, sender, time.Now())
	if err != nil {
		t.Fatalf("send pass: %v", err)
	}
	if sent != 0 || failed != 0 || sender.calls != 0 {
		t.Fatalf("disabled pass sent=%d failed=%d calls=%d, want 0/0/0", sent, failed, sender.calls)
	}
	var row entity.ReviewRebateNotification
	if err := db.First(&row).Error; err != nil {
		t.Fatalf("reload row: %v", err)
	}
	if row.Status != entity.ReviewRebateNotifyStatusPending {
		t.Fatalf("status = %q, want pending while the channel is disabled", row.Status)
	}
}

func TestSendPendingReviewRebateNotificationsSendsOnce(t *testing.T) {
	db := newReviewRebateTestDB(t)
	enableReviewRebateNotify(t, db, true)
	seedPendingReviewRebateNotification(t, db, 52, entity.ReviewRebateNotifyReasonLowConfidence)

	sender := &fakeReviewRebateNotifySender{}
	sent, failed, err := SendPendingReviewRebateNotificationsOnce(context.Background(), db, sender, time.Now())
	if err != nil {
		t.Fatalf("send pass: %v", err)
	}
	if sent != 1 || failed != 0 {
		t.Fatalf("sent=%d failed=%d, want 1/0", sent, failed)
	}
	if len(sender.sent) != 1 {
		t.Fatalf("messages = %d, want 1", len(sender.sent))
	}
	text := sender.sent[0]
	for _, want := range []string{"52", "低置信度", "评价返现"} {
		if !strings.Contains(text, want) {
			t.Fatalf("message %q must mention %q", text, want)
		}
	}
	var row entity.ReviewRebateNotification
	if err := db.First(&row).Error; err != nil {
		t.Fatalf("reload row: %v", err)
	}
	if row.Status != entity.ReviewRebateNotifyStatusSent || row.SentAt == nil {
		t.Fatalf("row = %+v, want sent with a timestamp", row)
	}

	// 第二轮不得重复发送：已 sent 的行不再是候选。
	sender2 := &fakeReviewRebateNotifySender{}
	if _, _, err := SendPendingReviewRebateNotificationsOnce(context.Background(), db, sender2, time.Now()); err != nil {
		t.Fatalf("second pass: %v", err)
	}
	if sender2.calls != 0 {
		t.Fatalf("second pass sent %d messages, want 0", sender2.calls)
	}
}

func TestSendPendingReviewRebateNotificationsRetriesThenFails(t *testing.T) {
	db := newReviewRebateTestDB(t)
	enableReviewRebateNotify(t, db, true)
	seedPendingReviewRebateNotification(t, db, 53, entity.ReviewRebateNotifyReasonScoreFailed)

	sender := &fakeReviewRebateNotifySender{failWith: errors.New("webhook 502")}
	for i := 0; i < 3; i++ {
		if _, _, err := SendPendingReviewRebateNotificationsOnce(context.Background(), db, sender, time.Now()); err != nil {
			t.Fatalf("pass %d: %v", i+1, err)
		}
	}
	var row entity.ReviewRebateNotification
	if err := db.First(&row).Error; err != nil {
		t.Fatalf("reload row: %v", err)
	}
	if row.Attempts != 3 {
		t.Fatalf("attempts = %d, want 3", row.Attempts)
	}
	if row.Status != entity.ReviewRebateNotifyStatusFailed {
		t.Fatalf("status = %q, want failed after exhausting attempts", row.Status)
	}
	if !strings.Contains(row.LastError, "502") {
		t.Fatalf("lastError = %q, want the sender error", row.LastError)
	}

	// 失败到顶之后不再尝试。
	sender2 := &fakeReviewRebateNotifySender{}
	if _, _, err := SendPendingReviewRebateNotificationsOnce(context.Background(), db, sender2, time.Now()); err != nil {
		t.Fatalf("post-failure pass: %v", err)
	}
	if sender2.calls != 0 {
		t.Fatalf("failed row was retried %d times, want 0", sender2.calls)
	}
}

// 自动结论不是待办：自动批准/驳回不得产生待人工通知。
func TestAutoDecisionDoesNotEnqueueManualNotification(t *testing.T) {
	db := newIsolatedReviewRebateScorerTestDB(t)
	setReviewRebateSwitch(t, db, true)
	enableReviewRebateNotify(t, db, true)
	user := seedReviewRebateUser(t, db, 207, "rr-auto-notify", "user")
	program := seedReviewRebateProgram(t, db, true, 3, 5.04, 0.6)
	seedReviewRebateRule(t, db, entity.ReviewRebateRule{
		ProgramID: program.ID, MinStars: 5, MaxStars: 5, MinContentScore: 8, MaxContentScore: 10,
		Amount: 0.8, Priority: 20, Enabled: true, Action: entity.ReviewRebateRuleActionApprove,
	})
	digest := reviewRebateFixtureDigest("auto-notify")
	claim, err := CreateReviewRebateClaimWithDB(db, ReviewRebateClaimCreateInput{
		ProgramID: program.ID, Source: entity.ReviewRebateSourceEdge, UserID: user.ID,
		ScreenshotPath: writeReviewRebateTestScreenshot(t, user.ID, digest), ScreenshotSHA256: digest,
	})
	if err != nil {
		t.Fatalf("create claim: %v", err)
	}
	if _, err := ScoreReviewRebateClaimWithDB(db, claim.ID, fixedScoreScorer(5, 9, 0.95)); err != nil {
		t.Fatalf("score: %v", err)
	}
	decided, err := GetReviewRebateClaimWithDB(db, claim.ID)
	if err != nil {
		t.Fatalf("reload claim: %v", err)
	}
	if decided.Status != entity.ReviewRebateStatusApproved {
		t.Fatalf("precondition: claim must be auto-approved, got %q", decided.Status)
	}
	var count int64
	if err := db.Model(&entity.TicketNotification{}).Count(&count).Error; err != nil {
		t.Fatalf("count notifications: %v", err)
	}
	if count != 0 {
		t.Fatalf("notifications = %d, want 0 for an auto decision", count)
	}
}

// 低置信度必须真的留下一条待人工事件（否则通知链路永远没有输入）。
func TestLowConfidenceEnqueuesManualNotification(t *testing.T) {
	db := newIsolatedReviewRebateScorerTestDB(t)
	setReviewRebateSwitch(t, db, true)
	enableReviewRebateNotify(t, db, true)
	user := seedReviewRebateUser(t, db, 208, "rr-lowconf-notify", "user")
	program := seedReviewRebateProgram(t, db, true, 3, 5.04, 0.6)
	digest := reviewRebateFixtureDigest("lowconf-notify")
	claim, err := CreateReviewRebateClaimWithDB(db, ReviewRebateClaimCreateInput{
		ProgramID: program.ID, Source: entity.ReviewRebateSourceEdge, UserID: user.ID,
		ScreenshotPath: writeReviewRebateTestScreenshot(t, user.ID, digest), ScreenshotSHA256: digest,
	})
	if err != nil {
		t.Fatalf("create claim: %v", err)
	}
	if _, err := ScoreReviewRebateClaimWithDB(db, claim.ID, fixedScoreScorer(4, 6, 0.1)); err != nil {
		t.Fatalf("score: %v", err)
	}
	var row entity.TicketNotification
	if err := db.Where("event_type LIKE ?", ticketEventReviewRebateManual+"%").First(&row).Error; err != nil {
		t.Fatalf("expected a manual notification for the low-confidence claim: %v", err)
	}
	if !strings.Contains(row.Payload, "低置信度") || row.Status != ticketNotificationSkipped {
		t.Fatalf("want skipped low-confidence ticket event, got %+v", row)
	}
}
