package service

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	ticketEventReviewRebateManual = "review_rebate:"
	reviewTicketIntentPending     = "ticket_pending"
	reviewTicketIntentDone        = "ticket_done"
	// A new setting rather than the legacy independent webhook's preference:
	// approval for the old destination is not approval for the shared one.
	TicketWecomReviewRebateEnabledSettingKey = "wecom_ticket_review_rebate_notifications_enabled"
)

var errReviewRebateTicketWebhookDisabled = errors.New("评价返现工单提醒未开启")

func validateTicketWecomConfigForEvent(config TicketWecomConfig, eventType string) error {
	if isReviewRebateTicketEvent(eventType) &&
		(!config.ReviewRebateEnabled || eventType != reviewRebateTicketEvent(config)) {
		return errReviewRebateTicketWebhookDisabled
	}
	return validateTicketWecomConfig(config)
}

func isReviewRebateTicketEvent(eventType string) bool {
	return strings.HasPrefix(eventType, ticketEventReviewRebateManual)
}

func reviewRebateWebhookFingerprint(webhook string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(webhook)))
}

func newReviewRebateTicketApproval(webhook string) string {
	var nonce [12]byte
	rand.Read(nonce[:])
	return base64.RawURLEncoding.EncodeToString(nonce[:]) + ":" + reviewRebateWebhookFingerprint(webhook)
}

func reviewRebateTicketEvent(config TicketWecomConfig) string {
	if !config.ReviewRebateEnabled || validateTicketWecomConfig(config) != nil {
		return ticketEventReviewRebateManual
	}
	generation, _, _ := strings.Cut(config.reviewRebateApproval, ":")
	return ticketEventReviewRebateManual + generation
}

// Stage the internal intent with the score where possible. This namespace and
// status are distinct from the old, never-migrated standalone notification rows.
func stageReviewRebateTicket(tx *gorm.DB, claimID int32, reason string) (entity.ReviewRebateNotification, error) {
	eventID := fmt.Sprintf("ticket-review:%d:%s", claimID, reason)
	var intent entity.ReviewRebateNotification
	err := tx.Transaction(func(savepoint *gorm.DB) error {
		config, err := GetTicketWecomConfigWithDB(savepoint)
		if err != nil {
			return err
		}
		intent = entity.ReviewRebateNotification{EventID: eventID, ClaimID: claimID,
			Kind: reviewRebateTicketEvent(config), Reason: reason, Status: reviewTicketIntentPending}
		if err := reviewRebateSession(savepoint).Clauses(clause.OnConflict{DoNothing: true}).Create(&intent).Error; err != nil {
			return err
		}
		return reviewRebateSession(savepoint).Where("event_id = ?", eventID).Take(&intent).Error
	})
	return intent, err
}

func createReviewRebateManualTicketBestEffort(db *gorm.DB, claimID int32, reason string) {
	intent, err := stageReviewRebateTicket(db, claimID, reason)
	if err == nil && intent.Status == reviewTicketIntentPending {
		err = fulfillReviewRebateTicketIntent(db, intent)
	}
	if err != nil {
		logger.SysWarn(fmt.Sprintf("评价返现系统工单登记失败 claimId=%d", claimID))
	}
}

func fulfillReviewRebateTicketIntent(db *gorm.DB, intent entity.ReviewRebateNotification) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var claim entity.ReviewRebateClaim
		err := reviewRebateSession(tx).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", intent.ClaimID).Take(&claim).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil && reviewRebateTicketStateMatches(claim, intent.Reason) {
			result, err := createSystemTicketWithDB(tx, CreateSystemTicketInput{
				UserID: claim.UserID, Category: entity.TicketCategoryReviewRebate,
				Subject: fmt.Sprintf("评价返现待人工复核 #%d", claim.ID),
				Body:    "本次评价返现需人工复核，请在站内查看当前处理状态。",
				Context: map[string]interface{}{"claimId": claim.ID, "store": claim.Source, "reason": intent.Reason},
			}, true)
			if err != nil {
				return err
			}
			if result.Created {
				payload := ReviewRebateManualReviewMessage(claim.ID, claim.Source, intent.Reason, intent.CreatedAt)
				if err := enqueueTicketNotificationPayloadInTx(tx, result.Ticket.Ticket.ID, intent.Kind, payload); err != nil {
					return err
				}
			}
		}
		return reviewRebateSession(tx).Model(&entity.ReviewRebateNotification{}).
			Where("id = ? AND status = ?", intent.ID, reviewTicketIntentPending).UpdateColumn("status", reviewTicketIntentDone).Error
	})
}

// Drain committed internal intents before consulting outbound channel settings.
// Ordinary tickets and manual review still work with external delivery off.
func retryReviewRebateManualTicketsWithDB(db *gorm.DB) error {
	if !db.Migrator().HasTable(&entity.ReviewRebateNotification{}) {
		return nil
	}
	var intents []entity.ReviewRebateNotification
	if err := reviewRebateSession(db).Where("status = ? AND event_id LIKE ?", reviewTicketIntentPending, "ticket-review:%").
		Order("id").Limit(20).Find(&intents).Error; err != nil {
		return err
	}
	var pendingErr error
	for _, intent := range intents {
		if err := fulfillReviewRebateTicketIntent(db, intent); err != nil {
			pendingErr = err
		}
	}
	return pendingErr
}

func reviewRebateTicketStateMatches(claim entity.ReviewRebateClaim, reason string) bool {
	if !reviewRebateCanRunScorer(claim.Status, false) {
		return false
	}
	switch reason {
	case entity.ReviewRebateNotifyReasonLowConfidence:
		return claim.Status == entity.ReviewRebateStatusPendingReview && claim.AgentScoreRun == reviewRebateScoreScored
	case entity.ReviewRebateNotifyReasonNoRule:
		return claim.Status == entity.ReviewRebateStatusBelowThreshold && claim.AgentScoreRun == reviewRebateScoreScored
	case entity.ReviewRebateNotifyReasonManualRule, entity.ReviewRebateNotifyReasonAutoUnfinished:
		return claim.Status == entity.ReviewRebateStatusScored && claim.AgentScoreRun == reviewRebateScoreScored
	case entity.ReviewRebateNotifyReasonScoreFailed:
		return claim.AgentScoreRun == reviewRebateScoreFailed
	default:
		return false
	}
}
