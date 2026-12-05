package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
)

func TestReviewRebateManualReviewUsesTicketOutbox(t *testing.T) {
	db := newReviewRebateTestDB(t)
	setReviewRebateSwitch(t, db, true)
	user := seedReviewRebateUser(t, db, 31, "private-fixture-name", "user")
	program := seedReviewRebateProgram(t, db, true, 3, 5.04, 0.6)
	// A configured general channel and stale enabled legacy setting must not opt in this category.
	for key, value := range map[string]string{
		TicketWecomEnabledSettingKey:        "true",
		TicketWecomWebhookURLSettingKey:     "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=synthetic-fixture",
		ReviewRebateNotifyEnabledSettingKey: "true",
	} {
		if err := saveSystemSettingValue(db, key, value, "fixture only; no network"); err != nil {
			t.Fatal(err)
		}
	}
	scorer := ReviewRebateScorerFunc(func(entity.ReviewRebateClaim) (ReviewRebateScore, error) {
		return ReviewRebateScore{Stars: 4, ContentScore: 5, Confidence: 0.2, Rationale: "private-derived-score-text"}, nil
	})
	createClaim := func(digest string) entity.ReviewRebateClaim {
		t.Helper()
		c, err := CreateReviewRebateClaimWithDB(db, ReviewRebateClaimCreateInput{ProgramID: program.ID,
			UserID: user.ID, ScreenshotSHA256: reviewRebateFixtureDigest(digest)})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	scoreClaim := func(c entity.ReviewRebateClaim) {
		t.Helper()
		got, err := ScoreReviewRebateClaimWithDB(db, c.ID, scorer)
		if err != nil || got.Status != entity.ReviewRebateStatusPendingReview {
			t.Fatalf("claim status=%q err=%v; want pending_review", got.Status, err)
		}
	}
	first := createClaim("ticket-first")
	scoreClaim(first)
	var tickets []entity.Ticket
	if err := db.Find(&tickets).Error; err != nil {
		t.Fatal(err)
	}
	if len(tickets) != 1 || tickets[0].Category != entity.TicketCategoryReviewRebate || tickets[0].Origin != entity.TicketOriginSystem || tickets[0].UserID != user.ID {
		t.Fatalf("want one system review ticket scoped to its claimant; got %+v", tickets)
	}
	if err := db.Model(&tickets[0]).Update("status", entity.TicketStatusClosed).Error; err != nil {
		t.Fatal(err)
	}
	scoreClaim(first)
	existing, err := RemindReviewRebateClaimWithDB(db, user.ID, first.ID)
	if err != nil || !existing.Sent || existing.TicketID != tickets[0].ID {
		t.Fatalf("reminder must reuse the manually created ticket; got %+v, err=%v", existing, err)
	}
	var reopened entity.Ticket
	if err := db.Take(&reopened, existing.TicketID).Error; err != nil || reopened.Status != entity.TicketStatusOpen || reopened.ClosedAt != nil {
		t.Fatalf("reminder must bring the pending claim's ticket back into the queue; got %+v, err=%v", reopened, err)
	}
	// 2026-12-06 用户定：同一商店仍有一条待审核提交时不许再提交。
	// 本用例要造「第二条提交」，所以先把第一条明确拒绝（这是唯一的放行状态）。
	admin := seedReviewRebateUser(t, db, 33, "private-fixture-admin", "admin")
	if _, err := DecideReviewRebateClaimWithDB(db, admin, first.ID, false, "fixture rejection"); err != nil {
		t.Fatalf("reject first claim: %v", err)
	}
	second := createClaim("ticket-second")
	early, err := RemindReviewRebateClaimWithDB(db, user.ID, second.ID)
	if err != nil || !early.Sent || early.TicketID <= 0 || early.TicketID == existing.TicketID {
		t.Fatalf("a new submission must use its own ticket; got %+v, err=%v", early, err)
	}
	var premature int64
	if err := db.Model(&entity.TicketNotification{}).Where("ticket_id = ?", early.TicketID).Count(&premature).Error; err != nil || premature != 0 {
		t.Fatalf("the reminder must not enqueue external delivery; got %d, err=%v", premature, err)
	}
	scoreClaim(second)
	scoreClaim(second)
	var outbox []entity.TicketNotification
	if err := db.Order("id").Find(&outbox).Error; err != nil {
		t.Fatal(err)
	}
	if len(outbox) != 2 || outbox[0].TicketID != existing.TicketID || outbox[1].TicketID != early.TicketID {
		t.Fatalf("want one outbox entry per claim even after closure and retry; got %+v", outbox)
	}
	for _, row := range outbox {
		if row.Status != ticketNotificationSkipped || row.NextAttemptAt != nil ||
			!strings.Contains(row.Payload, "低置信度") ||
			strings.Contains(row.Payload, "private-") {
			t.Fatalf("want skipped metadata-only review event; got %+v", row)
		}
	}
	var old, awards int64
	if err := db.Model(&entity.ReviewRebateNotification{}).Where("kind = ?", entity.ReviewRebateNotifyKindManualReview).Count(&old).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&entity.ReviewRebateAward{}).Count(&awards).Error; err != nil {
		t.Fatal(err)
	}
	if old != 0 || awards != 0 {
		t.Fatalf("unexpected legacy events=%d awards=%d", old, awards)
	}
}

func TestReviewRebateTicketOptInDispatchAndRetry(t *testing.T) {
	db := newReviewRebateTestDB(t)
	setReviewRebateSwitch(t, db, true)
	user := seedReviewRebateUser(t, db, 32, "private-dispatch-name", "user")
	program := seedReviewRebateProgram(t, db, true, 3, 5.04, 0.6)
	on, off := true, false
	webhook := "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=fixture-only"
	if _, err := UpdateTicketWecomSettingsWithDB(db, UpdateTicketWecomSettingsInput{ReviewRebateEnabled: &on}); err == nil {
		t.Fatal("missing general channel must not allow category opt-in")
	}
	if _, err := UpdateTicketWecomSettingsWithDB(db, UpdateTicketWecomSettingsInput{
		Enabled: &on, WebhookURL: webhook, MentionedList: []string{"private-mention"},
	}); err != nil {
		t.Fatal(err)
	}
	settings, err := UpdateTicketWecomSettingsWithDB(db, UpdateTicketWecomSettingsInput{ReviewRebateEnabled: &on})
	if err != nil || !settings.ReviewRebateEnabled || !settings.Enabled || !settings.Configured || settings.WebhookURL != "" {
		t.Fatalf("invalid shared channel settings: %+v %v", settings, err)
	}
	claim, err := CreateReviewRebateClaimWithDB(db, ReviewRebateClaimCreateInput{
		ProgramID: program.ID, UserID: user.ID, ScreenshotSHA256: reviewRebateFixtureDigest("ticket-send"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ScoreReviewRebateClaimWithDB(db, claim.ID, ReviewRebateScorerFunc(func(entity.ReviewRebateClaim) (ReviewRebateScore, error) {
		return ReviewRebateScore{Stars: 4, ContentScore: 5, Confidence: 0.2, Rationale: "private-derived-score-text"}, nil
	})); err != nil {
		t.Fatal(err)
	}
	var row entity.TicketNotification
	if err := db.Where("event_type LIKE ?", ticketEventReviewRebateManual+"%").First(&row).Error; err != nil || row.Status != ticketNotificationPending {
		t.Fatalf("want one pending review notification, got %+v %v", row, err)
	}
	// The shared ticket path also receives typed user-reply events; no free
	// text or second outbox row for this category.
	var ticket entity.Ticket
	if err := db.First(&ticket, row.TicketID).Error; err != nil {
		t.Fatal(err)
	}
	another := seedReviewRebateUser(t, db, 33, "unrelated", "user")
	if _, err := GetTicketWithDB(db, &another, ticket.ID); !errors.Is(err, ErrTicketNotFound) {
		t.Fatalf("another account must not see the ticket: %v", err)
	}
	own, err := GetTicketWithDB(db, &user, ticket.ID)
	if err != nil || own.Notification != nil {
		t.Fatalf("claimant should see the ticket but not notification details: %+v %v", own, err)
	}
	if _, err := AddTicketMessageWithDB(db, &user, ticket.ID, ReplyTicketInput{Body: "private-user-reply"}); err != nil {
		t.Fatal(err)
	}
	var rows int64
	if err := db.Model(&entity.TicketNotification{}).Count(&rows).Error; err != nil || rows != 1 {
		t.Fatalf("reply was queued: count=%d err=%v", rows, err)
	}

	oldClient := ticketWebhookHTTPClient
	t.Cleanup(func() { ticketWebhookHTTPClient = oldClient })
	calls := 0
	ticketWebhookHTTPClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		body, err := io.ReadAll(req.Body)
		if err != nil || !strings.Contains(string(body), "评价返现待人工复核") || strings.Contains(string(body), "private-") {
			t.Fatalf("unexpected outbound data %q, err=%v", body, err)
		}
		code, result := http.StatusServiceUnavailable, `{"errcode":-1}`
		if calls > 1 {
			code, result = http.StatusOK, `{"errcode":0}`
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(result)), Header: http.Header{}}, nil
	})}
	if _, err := ProcessPendingTicketNotifications(context.Background(), db, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := db.First(&row, row.ID).Error; err != nil || row.Status != ticketNotificationPending || row.AttemptCount != 1 || row.NextAttemptAt == nil || calls != 1 {
		t.Fatalf("first failure must back off: row=%+v calls=%d err=%v", row, calls, err)
	}
	if _, err := ProcessPendingTicketNotifications(context.Background(), db, time.Now()); err != nil || calls != 1 {
		t.Fatalf("retry before deadline: calls=%d err=%v", calls, err)
	}
	if err := db.Model(&row).Update("next_attempt_at", time.Now().Add(-time.Second)).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := ProcessPendingTicketNotifications(context.Background(), db, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := db.First(&row, row.ID).Error; err != nil || row.Status != ticketNotificationSent || row.AttemptCount != 2 || calls != 2 {
		t.Fatalf("expect one retry and one send: row=%+v calls=%d err=%v", row, calls, err)
	}
	// A pending event which has never been dispatched must not replay after
	// an opt-out/opt-in transition, and the general ticket queue stays on.
	review := entity.TicketNotification{TicketID: ticket.ID, EventType: row.EventType, Payload: row.Payload, Status: ticketNotificationPending}
	ordinary := entity.TicketNotification{TicketID: ticket.ID, EventType: "fixture-general", Payload: "untouched", Status: ticketNotificationPending}
	if err := db.Create(&review).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&ordinary).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := UpdateTicketWecomSettingsWithDB(db, UpdateTicketWecomSettingsInput{ReviewRebateEnabled: &off}); err != nil {
		t.Fatal(err)
	}
	if _, err := UpdateTicketWecomSettingsWithDB(db, UpdateTicketWecomSettingsInput{ReviewRebateEnabled: &on}); err != nil {
		t.Fatal(err)
	}
	if err := db.First(&review, review.ID).Error; err != nil || review.Status != ticketNotificationSkipped {
		t.Fatalf("disabled event must stay skipped: %+v %v", review, err)
	}
	if err := db.First(&ordinary, ordinary.ID).Error; err != nil || ordinary.Status != ticketNotificationPending {
		t.Fatalf("unrelated event must stay queued: %+v %v", ordinary, err)
	}
	// Even an already claimed event cannot inherit approval for a different
	// destination, including when a later request opts into the new group.
	claimed := entity.TicketNotification{TicketID: ticket.ID, EventType: row.EventType, Payload: row.Payload, Status: ticketNotificationSending}
	if err := db.Create(&claimed).Error; err != nil {
		t.Fatal(err)
	}
	changed, err := UpdateTicketWecomSettingsWithDB(db, UpdateTicketWecomSettingsInput{
		WebhookURL: "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=second-fixture",
	})
	if err != nil || changed.ReviewRebateEnabled {
		t.Fatalf("different destination must require new approval: %+v %v", changed, err)
	}
	if err := db.First(&claimed, claimed.ID).Error; err != nil || claimed.Status != ticketNotificationSkipped {
		t.Fatalf("claimed event on old destination must become terminal: %+v %v", claimed, err)
	}
	if _, err := UpdateTicketWecomSettingsWithDB(db, UpdateTicketWecomSettingsInput{ReviewRebateEnabled: &on}); err != nil {
		t.Fatal(err)
	}
	config, err := GetTicketWecomConfigWithDB(db)
	if err != nil || validateTicketWecomConfigForEvent(config, row.EventType) == nil {
		t.Fatalf("previous opt-in must not authorize legacy event for the new destination: %v", err)
	}
}

func TestReviewRebateTicketFailureDoesNotRollbackScore(t *testing.T) {
	db := newReviewRebateTestDB(t)
	setReviewRebateSwitch(t, db, true)
	user := seedReviewRebateUser(t, db, 34, "fixture-ticket-failure", "user")
	program := seedReviewRebateProgram(t, db, true, 3, 5.04, 0.6)
	claim, err := CreateReviewRebateClaimWithDB(db, ReviewRebateClaimCreateInput{
		ProgramID: program.ID, UserID: user.ID, ScreenshotSHA256: reviewRebateFixtureDigest("ticket-failure"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Migrator().DropTable(&entity.TicketNotification{}); err != nil {
		t.Fatal(err)
	}
	got, err := ScoreReviewRebateClaimWithDB(db, claim.ID, ReviewRebateScorerFunc(func(entity.ReviewRebateClaim) (ReviewRebateScore, error) {
		return ReviewRebateScore{Stars: 4, ContentScore: 5, Confidence: 0.2}, nil
	}))
	if err != nil || got.Status != entity.ReviewRebateStatusPendingReview {
		t.Fatalf("outbox failure affected score: %+v %v", got, err)
	}
	var tickets, messages int64
	if err := db.Model(&entity.Ticket{}).Count(&tickets).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&entity.TicketMessage{}).Count(&messages).Error; err != nil {
		t.Fatal(err)
	}
	if tickets != 0 || messages != 0 {
		t.Fatalf("partial request: tickets=%d messages=%d", tickets, messages)
	}
	if err := db.AutoMigrate(&entity.TicketNotification{}); err != nil {
		t.Fatal(err)
	}
	if err := retryReviewRebateManualTicketsWithDB(db); err != nil {
		t.Fatal(err)
	}
	if err := retryReviewRebateManualTicketsWithDB(db); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&entity.Ticket{}).Count(&tickets).Error; err != nil || tickets != 1 {
		t.Fatalf("durable intent must recover once without a new score: tickets=%d err=%v", tickets, err)
	}
	if err := db.Model(&entity.TicketNotification{}).Count(&messages).Error; err != nil || messages != 1 {
		t.Fatalf("want one recovered outbox row: rows=%d err=%v", messages, err)
	}
}
