package controller

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

func resolveAppealFixture(t *testing.T) (*gorm.DB, entity.User, entity.User, entity.User) {
	t.Helper()
	db := newUserControllerTestDB(t)
	if err := db.AutoMigrate(&entity.Ticket{}, &entity.TicketMessage{}, &entity.TicketNotification{}, &entity.TicketAttachment{}, &entity.UserBan{}); err != nil {
		t.Fatal(err)
	}
	withTicketControllerDB(t, db)
	admin := entity.User{Username: "fixture-reviewer", Role: "admin", Status: "enabled"}
	owner := entity.User{Username: "fixture-submitter", Role: "user", Status: "banned"}
	target := entity.User{Username: "fixture-verified-account", Role: "user", Status: "enabled"}
	for _, user := range []*entity.User{&admin, &owner, &target} {
		if err := db.Create(user).Error; err != nil {
			t.Fatal(err)
		}
	}
	return db, admin, owner, target
}

func requestResolveAppeal(admin entity.User, ticket entity.Ticket, reason string, untrustedID int32) *httptest.ResponseRecorder {
	out := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(out)
	c.Set("user", &admin)
	c.Set("transport_request_id", "fixture-appeal-request")
	c.Params = gin.Params{{Key: "id", Value: strconv.FormatInt(ticket.ID, 10)}}
	c.Request = httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/tickets/%d/account-action", ticket.ID), bytes.NewBufferString(fmt.Sprintf(`{"action":"resolve_appeal","reason":%q,"userId":%d,"status":"closed"}`, reason, untrustedID)))
	c.Request.Header.Set("Content-Type", "application/json")
	TicketAccountAction(c)
	return out
}

func TestTicketResolveAppealAtomicallyUnbansVerifiedOrLegacyTarget(t *testing.T) {
	for _, verified := range []bool{false, true} {
		t.Run(map[bool]string{false: "legacy-owner", true: "verified-target"}[verified], func(t *testing.T) {
			db, admin, owner, target := resolveAppealFixture(t)
			before := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
			ticket := entity.Ticket{UserID: owner.ID, Category: entity.TicketCategoryAccount, Status: entity.TicketStatusOpen, Subject: "历史账号问题", UpdatedAt: before, LastMessageAt: before}
			chosen, untouched := owner.ID, target.ID
			if verified {
				ticket.Category, ticket.Status, ticket.AppealTargetUserID = entity.TicketCategoryBlacklistAppeal, entity.TicketStatusPending, &target.ID
				chosen, untouched = target.ID, owner.ID
			} else {
				// Legacy account tickets remain scoped to the author, even if malformed metadata exists.
				ticket.AppealTargetUserID = &target.ID
			}
			if err := db.Create(&ticket).Error; err != nil {
				t.Fatal(err)
			}
			for _, id := range []int32{owner.ID, target.ID} {
				if err := db.Create(&entity.UserBan{UserID: id, Reason: "fixture permanent account ban", BannedAt: before}).Error; err != nil {
					t.Fatal(err)
				}
			}
			const privateReason = "复核证据（仅后台可见） token=synthetic-private"
			out := requestResolveAppeal(admin, ticket, privateReason, untouched)
			if out.Code != http.StatusOK {
				t.Fatalf("resolve appeal got %d %s, want 200", out.Code, out.Body.String())
			}
			var receipt struct {
				Message      string `json:"message"`
				TicketID     int64  `json:"ticketId"`
				TargetUserID int32  `json:"targetUserId"`
				Status       string `json:"status"`
				Banned       *bool  `json:"banned"`
			}
			if err := json.Unmarshal(out.Body.Bytes(), &receipt); err != nil || receipt.Message == "" || receipt.TicketID != ticket.ID || receipt.TargetUserID != chosen || receipt.Status != entity.TicketStatusResolved || receipt.Banned == nil || *receipt.Banned {
				t.Fatalf("bad receipt %s, error=%v", out.Body.String(), err)
			}
			if banned, err := service.IsBanned(db, chosen); banned || err != nil {
				t.Fatalf("target effective ban=%v, error=%v", banned, err)
			}
			var history entity.UserBan
			if err := db.Where("user_id = ?", chosen).First(&history).Error; err != nil || history.ExpiresAt == nil || history.ExpiresAt.After(time.Now()) || history.Reason != "fixture permanent account ban" {
				t.Fatalf("unban did not preserve and expire the record: %+v, error=%v", history, err)
			}
			if banned, err := service.IsBanned(db, untouched); !banned || err != nil {
				t.Fatalf("unrelated account effective ban=%v, error=%v", banned, err)
			}
			detail, err := service.GetTicketWithDB(db, &owner, ticket.ID)
			if err != nil || detail.Ticket.Status != entity.TicketStatusResolved || detail.Ticket.ClosedAt != nil || !detail.Ticket.UpdatedAt.After(before) || !detail.Ticket.LastMessageAt.Equal(detail.Ticket.UpdatedAt) {
				t.Fatalf("submitter did not see the resolved ticket/timestamps: %+v, error=%v", detail.Ticket, err)
			}
			if len(detail.Messages) != 1 {
				t.Fatalf("want one durable resolution message, got %d", len(detail.Messages))
			}
			msg := detail.Messages[0]
			if msg.AuthorRole != entity.TicketAuthorRoleSystem || !msg.CreatedAt.Equal(detail.Ticket.LastMessageAt) || !strings.Contains(msg.Body, "通过") || strings.Contains(msg.Body, target.Username) || strings.Contains(msg.Body, "仅后台可见") {
				t.Fatalf("unexpected public resolution message: %+v", msg)
			}
			var audit entity.Log
			var auditResult struct {
				TargetUserID int32  `json:"targetUserId"`
				Status       string `json:"status"`
				Remark       string `json:"remark"`
			}
			if err := db.Where("module = ? AND action = ?", "ticket", 20).First(&audit).Error; err != nil {
				t.Fatalf("missing committed resolution audit: %v", err)
			}
			if err := json.Unmarshal([]byte(audit.NewAnswer), &auditResult); err != nil || audit.UserID != admin.ID || audit.CorrelationID != "fixture-appeal-request" || !strings.Contains(audit.Description, fmt.Sprintf("#%d", ticket.ID)) || auditResult.TargetUserID != chosen || auditResult.Status != entity.TicketStatusResolved || !strings.Contains(auditResult.Remark, "仅后台可见") || strings.Contains(auditResult.Remark, "synthetic-private") {
				t.Fatalf("unexpected private resolution audit: %+v, error=%v", audit, err)
			}
			// A replay after an independent, newer moderation decision must not remove it.
			if _, err := service.Ban(db, service.UserBanRequest{UserID: chosen, OperatorUserID: admin.ID, Reason: "fixture new ban"}); err != nil {
				t.Fatal(err)
			}
			if replay := requestResolveAppeal(admin, ticket, "重复提交", untouched); replay.Code != http.StatusConflict {
				t.Fatalf("replay got %d %s, want conflict", replay.Code, replay.Body.String())
			}
			if banned, err := service.IsBanned(db, chosen); !banned || err != nil {
				t.Fatalf("replay changed a newer ban: banned=%v, error=%v", banned, err)
			}
			var count int64
			if err := db.Model(&entity.TicketMessage{}).Where("ticket_id = ?", ticket.ID).Count(&count).Error; err != nil || count != 1 {
				t.Fatalf("replay wrote additional messages: %d, error=%v", count, err)
			}
		})
	}
}

func TestTicketResolveAppealRollsBackEveryPartialWrite(t *testing.T) {
	for _, fixture := range []struct {
		name, trigger string
		want          int
	}{
		{"still-banned", `BEFORE UPDATE OF expires_at ON user_bans BEGIN SELECT RAISE(IGNORE); END`, http.StatusConflict},
		{"message-write", `BEFORE INSERT ON ticket_messages BEGIN SELECT RAISE(ABORT, 'fixture failure'); END`, http.StatusInternalServerError},
		{"status-write", `BEFORE UPDATE OF status ON tickets WHEN NEW.status = 'resolved' BEGIN SELECT RAISE(ABORT, 'fixture failure'); END`, http.StatusInternalServerError},
		{"audit-write", `BEFORE INSERT ON logs WHEN NEW.module = 'ticket' BEGIN SELECT RAISE(ABORT, 'fixture failure'); END`, http.StatusInternalServerError},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			db, admin, owner, _ := resolveAppealFixture(t)
			ticket := entity.Ticket{UserID: owner.ID, Category: entity.TicketCategoryBlacklistAppeal, Status: entity.TicketStatusOpen, Subject: "合成申诉"}
			if err := db.Create(&ticket).Error; err != nil {
				t.Fatal(err)
			}
			ban := entity.UserBan{UserID: owner.ID, Reason: "fixture ban", BannedAt: time.Now().UTC().Add(-time.Hour)}
			if err := db.Create(&ban).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Exec("CREATE TRIGGER fixture_reject_resolution " + fixture.trigger).Error; err != nil {
				t.Fatal(err)
			}
			out := requestResolveAppeal(admin, ticket, "复核通过", owner.ID)
			if out.Code != fixture.want || strings.Contains(out.Body.String(), "fixture failure") {
				t.Fatalf("failure got %d %s, want %d without raw DB error", out.Code, out.Body.String(), fixture.want)
			}
			var storedTicket entity.Ticket
			var storedUser entity.User
			var messages, audits int64
			for _, err := range []error{
				db.First(&storedTicket, ticket.ID).Error, db.First(&storedUser, owner.ID).Error, db.First(&ban, ban.ID).Error,
				db.Model(&entity.TicketMessage{}).Where("ticket_id = ?", ticket.ID).Count(&messages).Error,
				db.Model(&entity.Log{}).Where("module = ?", "ticket").Count(&audits).Error,
			} {
				if err != nil {
					t.Fatal(err)
				}
			}
			if storedTicket.Status != entity.TicketStatusOpen || !storedTicket.UpdatedAt.Equal(ticket.UpdatedAt) || storedUser.Status != "banned" || ban.ExpiresAt != nil || messages != 0 || audits != 0 {
				t.Fatalf("transaction left partial writes: ticket=%+v user status=%s expiry=%v messages=%d audits=%d", storedTicket, storedUser.Status, ban.ExpiresAt, messages, audits)
			}
		})
	}
}

func TestTicketResolveAppealRejectsUnrelatedCategoryAndFinishedTicket(t *testing.T) {
	db, admin, owner, _ := resolveAppealFixture(t)
	for _, fixture := range []struct {
		category, status string
		want             int
	}{
		{entity.TicketCategoryAccountRebind, entity.TicketStatusOpen, http.StatusForbidden},
		{entity.TicketCategoryBlacklistAppeal, entity.TicketStatusClosed, http.StatusConflict},
	} {
		ticket := entity.Ticket{UserID: owner.ID, Category: fixture.category, Status: fixture.status, Subject: "【封禁申诉】合成测试"}
		if err := db.Create(&ticket).Error; err != nil {
			t.Fatal(err)
		}
		if out := requestResolveAppeal(admin, ticket, "复核通过", owner.ID); out.Code != fixture.want {
			t.Fatalf("category=%s status=%s got %d %s, want %d", fixture.category, fixture.status, out.Code, out.Body.String(), fixture.want)
		}
		if out := requestResolveAppeal(owner, ticket, "复核通过", owner.ID); out.Code != http.StatusForbidden {
			t.Fatalf("ordinary actor got %d %s, want forbidden", out.Code, out.Body.String())
		}
	}
	if banned, err := service.IsBanned(db, owner.ID); !banned || err != nil {
		t.Fatalf("rejected request changed effective ban=%v, error=%v", banned, err)
	}
}
