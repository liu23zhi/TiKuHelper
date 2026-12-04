package controller

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const resolveTicketAppealAction = "resolve_appeal"

var (
	errTicketAppealFinished    = errors.New("工单已结束或状态已变更，请刷新后核对")
	errTicketAppealStillBanned = errors.New("账号封禁仍然生效，工单未结案")
)

// Account actions use the target established when the ticket was created.
func TicketAccountAction(c *gin.Context) {
	if !requireAdmin(c) {
		return
	}
	admin, ok := currentOperator(c)
	if !ok {
		return
	}
	id, ok := parseTicketID(c)
	if !ok {
		return
	}
	var input struct {
		Action         string `json:"action"`
		Value          string `json:"value"`
		Reason         string `json:"reason"`
		DurationAmount int    `json:"durationAmount"`
		DurationUnit   string `json:"durationUnit"`
	}
	if c.ShouldBindJSON(&input) != nil || strings.TrimSpace(input.Reason) == "" {
		c.JSON(400, gin.H{"message": "请填写处理原因"})
		return
	}
	db := ticketControllerDB()
	if input.Action == resolveTicketAppealAction {
		if utf8.RuneCountInString(strings.TrimSpace(input.Reason)) > 255 {
			c.JSON(http.StatusBadRequest, gin.H{"message": "处理原因不能超过 255 个字符"})
			return
		}
		if db == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"message": "工单数据库不可用"})
			return
		}
		db = db.WithContext(c.Request.Context())
	}
	var targetUserID int32
	err := db.Transaction(func(tx *gorm.DB) error {
		var ticket entity.Ticket
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&ticket, id).Error; err != nil {
			return err
		}
		switch ticket.Category {
		case entity.TicketCategoryAccount, entity.TicketCategoryAccountRebind:
			targetUserID = ticket.UserID
		case entity.TicketCategoryBlacklistAppeal:
			targetUserID = ticket.UserID
			if ticket.AppealTargetUserID != nil {
				targetUserID = *ticket.AppealTargetUserID
			}
		default:
			return service.ErrTicketForbidden
		}
		switch input.Action {
		case resolveTicketAppealAction:
			return resolveTicketAppealInTx(c, tx, admin, ticket, targetUserID, strings.TrimSpace(input.Reason))
		case "unban":
			return service.Unban(tx, service.UserUnbanRequest{UserID: targetUserID, OperatorUserID: admin.ID, Reason: input.Reason})
		case "ban":
			expires, err := service.ResolveUserBanExpiresAt(input.DurationAmount, input.DurationUnit, time.Now())
			if input.DurationAmount == 0 {
				expires = nil
				err = nil
			}
			if err != nil {
				return err
			}
			_, err = service.Ban(tx, service.UserBanRequest{UserID: targetUserID, OperatorUserID: admin.ID, Reason: input.Reason, ExpiresAt: expires})
			return err
		case "phone", "wechat":
			if input.Action == "phone" {
				_, err := service.UpdateUserPhoneWithDB(tx, targetUserID, strings.TrimSpace(input.Value), false)
				return err
			}
			_, err := service.UpdateUserWechatBindingWithDB(tx, targetUserID, strings.TrimSpace(input.Value), false)
			return err
		default:
			return errors.New("不支持的账号处理动作")
		}
	})
	if err != nil {
		if input.Action == resolveTicketAppealAction {
			writeTicketAppealResolutionError(c, id, err)
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"message": err.Error()})
		return
	}
	if input.Action == resolveTicketAppealAction {
		c.JSON(http.StatusOK, gin.H{
			"message": "申诉已通过并结案", "ticketId": id, "targetUserId": targetUserID,
			"status": entity.TicketStatusResolved, "banned": false,
		})
		return
	}
	recordAccountAudit(c, &admin, "ticket", 20, "管理员通过工单处理账号", map[string]any{"ticketId": id, "targetUserId": targetUserID, "action": input.Action, "reason": input.Reason})
	c.JSON(200, gin.H{"message": "账号处理完成"})
}

func resolveTicketAppealInTx(c *gin.Context, tx *gorm.DB, admin entity.User, ticket entity.Ticket, targetUserID int32, reason string) error {
	// Legacy account tickets are eligible only through this explicit admin decision.
	// The locked ticket determines the target, not its title or the request body.
	if ticket.Category != entity.TicketCategoryBlacklistAppeal && ticket.Category != entity.TicketCategoryAccount {
		return service.ErrTicketForbidden
	}
	if ticket.Status != entity.TicketStatusOpen && ticket.Status != entity.TicketStatusPending {
		return errTicketAppealFinished
	}
	now := time.Now().UTC()
	// Use the normal account unban path and verify with the same predicate as authentication.
	if err := service.UnbanInTransaction(tx, service.UserUnbanRequest{
		UserID: targetUserID, OperatorUserID: admin.ID, Now: now,
	}); err != nil {
		return err
	}
	banned, err := service.IsBannedAt(tx, targetUserID, time.Now())
	if err != nil {
		return err
	}
	if banned {
		return errTicketAppealStillBanned
	}
	// A verified cross-account appeal may be submitted by a different user.
	// The conversation must not reveal internal review notes or target identity.
	message := entity.TicketMessage{
		TicketID: ticket.ID, AuthorName: "系统", AuthorRole: entity.TicketAuthorRoleSystem,
		Body: "封禁申诉已通过，申诉账号当前没有生效的账号封禁。", CreatedAt: now,
	}
	if err := tx.Create(&message).Error; err != nil {
		return fmt.Errorf("写入申诉处理结果: %w", err)
	}
	updated := tx.Model(&entity.Ticket{}).
		Where("id = ? AND status IN ?", ticket.ID, []string{entity.TicketStatusOpen, entity.TicketStatusPending}).
		Updates(map[string]any{"status": entity.TicketStatusResolved, "last_message_at": now, "updated_at": now, "closed_at": nil})
	if updated.Error != nil {
		return fmt.Errorf("更新申诉工单状态: %w", updated.Error)
	}
	if updated.RowsAffected != 1 {
		return errTicketAppealFinished
	}
	return service.WriteAccountAuditWithDB(tx, service.AccountAuditEvent{
		Module: "ticket", Action: 20, UserID: admin.ID, Username: admin.Username, ClientIP: c.ClientIP(),
		CorrelationID: c.GetString("transport_request_id"),
		Description:   fmt.Sprintf("管理员通过工单 #%d 同意封禁申诉并结案", ticket.ID),
		Result:        map[string]any{"targetUserId": targetUserID, "status": entity.TicketStatusResolved, "remark": logger.RedactSecrets(reason)},
	})
}

func writeTicketAppealResolutionError(c *gin.Context, ticketID int64, err error) {
	status, message := http.StatusInternalServerError, "申诉处理未完成，请核对后重试"
	switch {
	case errors.Is(err, service.ErrTicketForbidden):
		status, message = http.StatusForbidden, "此类工单不能通过封禁申诉结案"
	case errors.Is(err, gorm.ErrRecordNotFound), errors.Is(err, service.ErrUserBanUserNotFound):
		status, message = http.StatusNotFound, "工单或申诉账号不存在"
	case errors.Is(err, errTicketAppealFinished), errors.Is(err, errTicketAppealStillBanned):
		status, message = http.StatusConflict, err.Error()
	default:
		logger.SysError(fmt.Sprintf("工单 %d 封禁申诉处理失败: %s", ticketID, logger.RedactSecrets(err.Error())))
	}
	c.JSON(status, gin.H{"message": message})
}
