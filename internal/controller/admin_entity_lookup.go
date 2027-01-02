package controller

import (
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/dao"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry/dbqueue"
	"github.com/itihey/tikuAdapter/internal/registry/manager"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/util"
	"gorm.io/gorm"
)

type adminUserSummaryResponse struct {
	ID                  int32      `json:"id"`
	Username            string     `json:"username"`
	Nickname            string     `json:"nickname"`
	Role                string     `json:"role"`
	RawStatus           string     `json:"rawStatus,omitempty"`
	Status              string     `json:"status"`
	Banned              bool       `json:"banned"`
	BanSource           string     `json:"banSource,omitempty"`
	BanHistoryCount     int64      `json:"banHistoryCount"`
	BanReason           string     `json:"banReason,omitempty"`
	BanExpiresAt        *time.Time `json:"banExpiresAt,omitempty"`
	Archived            bool       `json:"archived"`
	ArchivedAt          *time.Time `json:"archivedAt,omitempty"`
	ArchivedReason      string     `json:"archivedReason,omitempty"`
	Balance             float64    `json:"balance"`
	GiftBalance         float64    `json:"giftBalance"`
	TotalBalance        float64    `json:"totalBalance"`
	ScriptEscrowBalance string     `json:"scriptEscrowBalance,omitempty"`
	LevelName           string     `json:"levelName,omitempty"`
	LevelRank           int32      `json:"levelRank"`
	DeviceLimit         int32      `json:"deviceLimit"`
	DeviceLimitSource   string     `json:"deviceLimitSource,omitempty"`
	ActiveDeviceCount   int64      `json:"activeDeviceCount"`
	TotalDeviceCount    int64      `json:"totalDeviceCount"`
	OpenTicketCount     int64      `json:"openTicketCount"`
	BillingCount        int64      `json:"billingCount"`
	Phone               *string    `json:"phone"`
	PhoneBoundAt        *time.Time `json:"phoneBoundAt,omitempty"`
	WechatID            *string    `json:"wechatId"`
	WechatBoundAt       *time.Time `json:"wechatBoundAt,omitempty"`
	RegisterSource      string     `json:"registerSource"`
	RegisterIP          string     `json:"registerIp"`
	LastLoginIP         string     `json:"lastLoginIp"`
	LastLoginAt         *time.Time `json:"lastLoginAt,omitempty"`
	CreatedAt           time.Time  `json:"createdAt"`
	InvitedByUserID     int32      `json:"invitedByUserId"`
	InvitedByUsername   string     `json:"invitedByUsername,omitempty"`
}

func parsePositivePathInt32(raw string) (int32, bool) {
	v, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || v <= 0 || v > math.MaxInt32 {
		return 0, false
	}
	return int32(v), true
}

func adminReadDB(c *gin.Context) *gorm.DB {
	if dao.User != nil && dao.User.UnderlyingDB() != nil {
		return withDatabasePriority(dao.User.UnderlyingDB().Session(&gorm.Session{NewDB: true}), databaseRequestContext(c), dbqueue.PriorityLow)
	}
	if mgr := manager.GetManager(); mgr != nil && mgr.GetDB() != nil {
		return withDatabasePriority(mgr.GetDB().Session(&gorm.Session{NewDB: true}), databaseRequestContext(c), dbqueue.PriorityLow)
	}
	return nil
}

// AdminUserSummary 返回单用户聚合速览，供管理端表格点击用户名弹出用户速览抽屉使用。
// 支持查询已软删除（归档）的账号并显式标记 archived=true，绝不返回密码哈希。
func AdminUserSummary(c *gin.Context) {
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	if !isAdminUser(&operator) {
		c.JSON(http.StatusForbidden, gin.H{"message": "无权限查看用户信息"})
		return
	}
	userID, valid := parsePositivePathInt32(c.Param("id"))
	if !valid {
		c.JSON(http.StatusBadRequest, gin.H{"message": "用户 ID 无效"})
		return
	}
	db := adminReadDB(c)
	if db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"message": "数据库暂不可用"})
		return
	}

	var row archivedUserRow
	err := db.Session(&gorm.Session{NewDB: true}).Unscoped().
		Table(entity.TableNameUser).
		Where("id = ?", userID).
		First(&row).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			c.JSON(http.StatusNotFound, gin.H{"message": "用户不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"message": "获取用户信息失败"})
		return
	}

	now := time.Now()
	archived := row.DeletedAt.Valid
	var archivedAt *time.Time
	if row.ArchivedAt != nil {
		archivedAt = row.ArchivedAt
	} else if row.DeletedAt.Valid {
		t := row.DeletedAt.Time
		archivedAt = &t
	}

	resp := adminUserSummaryResponse{
		ID:              row.ID,
		Username:        row.Username,
		Nickname:        row.Nickname,
		Role:            row.Role,
		Status:          row.Status,
		Archived:        archived,
		ArchivedAt:      archivedAt,
		ArchivedReason:  row.ArchivedReason,
		Balance:         row.Balance,
		GiftBalance:     row.GiftBalance,
		TotalBalance:    util.RoundMoney(row.Balance + row.GiftBalance),
		Phone:           row.Phone,
		PhoneBoundAt:    row.PhoneBoundAt,
		WechatID:        row.WechatID,
		WechatBoundAt:   row.WechatBoundAt,
		RegisterSource:  row.RegisterSource,
		RegisterIP:      row.RegisterIP,
		LastLoginIP:     row.LastLoginIP,
		LastLoginAt:     row.LastLoginAt,
		CreatedAt:       row.CreatedAt,
		InvitedByUserID: row.InvitedByUserID,
	}

	if inspection, banErr := service.InspectUserBanStateWithDB(db.Session(&gorm.Session{NewDB: true}), userID, row.Status, now, 0); banErr == nil {
		resp.RawStatus = inspection.RawStatus
		resp.Status = inspection.EffectiveStatus
		resp.Banned = inspection.Banned
		resp.BanSource = inspection.BanSource
		resp.BanHistoryCount = inspection.BanHistoryCount
		if inspection.ActiveBan != nil {
			resp.BanReason = inspection.ActiveBan.Reason
			resp.BanExpiresAt = inspection.ActiveBan.ExpiresAt
		}
	} else {
		resp.Status = service.EffectiveUserStatus(resp.Status, false)
	}

	if balances, escrowErr := service.GetUserScriptEscrowBalancesWithDB(db.Session(&gorm.Session{NewDB: true}), []int32{userID}); escrowErr == nil {
		resp.ScriptEscrowBalance = balances[userID]
	}

	if levelID, lvlErr := service.CurrentUserLevelIDWithDB(db.Session(&gorm.Session{NewDB: true}), userID); lvlErr == nil && levelID > 0 {
		var level entity.UserLevel
		if qErr := db.Session(&gorm.Session{NewDB: true}).Where("id = ?", levelID).First(&level).Error; qErr == nil {
			resp.LevelName = level.Name
			resp.LevelRank = level.Rank
		}
	}

	if limit, source, limitErr := service.EffectiveDeviceLimit(db.Session(&gorm.Session{NewDB: true}), userID); limitErr == nil {
		resp.DeviceLimit = limit
		resp.DeviceLimitSource = source
	}

	_ = db.Session(&gorm.Session{NewDB: true}).
		Table(entity.TableNameAccountDeviceBinding).
		Where("user_id = ? AND revoked_at IS NULL", userID).
		Count(&resp.ActiveDeviceCount).Error
	_ = db.Session(&gorm.Session{NewDB: true}).
		Table(entity.TableNameAccountDeviceBinding).
		Where("user_id = ?", userID).
		Count(&resp.TotalDeviceCount).Error
	_ = db.Session(&gorm.Session{NewDB: true}).
		Table(entity.TableNameTicket).
		Where("user_id = ? AND status NOT IN ?", userID, []string{entity.TicketStatusResolved, entity.TicketStatusClosed}).
		Count(&resp.OpenTicketCount).Error
	_ = db.Session(&gorm.Session{NewDB: true}).
		Table(entity.TableNameBillingRecord).
		Where("user_id = ?", userID).
		Count(&resp.BillingCount).Error

	if row.InvitedByUserID > 0 {
		if names, lookupErr := service.LookupUsernamesWithDB(db.Session(&gorm.Session{NewDB: true}), []int32{row.InvitedByUserID}); lookupErr == nil {
			resp.InvitedByUsername = names[row.InvitedByUserID]
		}
	}

	c.JSON(http.StatusOK, resp)
}

type adminQuestionDetailResponse struct {
	ID         int32      `json:"id"`
	Type       int32      `json:"type"`
	Question   string     `json:"question"`
	Options    string     `json:"options"`
	Answer     string     `json:"answer"`
	CourseName string     `json:"courseName"`
	SourceName string     `json:"sourceName"`
	Extra      string     `json:"extra"`
	Archived   bool       `json:"archived"`
	DeletedAt  *time.Time `json:"deletedAt,omitempty"`
}

// GetQuestionByID 按题目 ID 查询单道题目详情（含已归档标记），供日志明细点击本地题库 ID 速览使用。
func GetQuestionByID(c *gin.Context) {
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	if !isAdminUser(&operator) {
		c.JSON(http.StatusForbidden, gin.H{"message": "无权限查看题目详情"})
		return
	}
	qid, valid := parsePositivePathInt32(c.Param("id"))
	if !valid {
		c.JSON(http.StatusBadRequest, gin.H{"message": "题目 ID 无效"})
		return
	}
	db := adminReadDB(c)
	if dao.Tiku != nil && dao.Tiku.UnderlyingDB() != nil {
		db = withDatabasePriority(dao.Tiku.UnderlyingDB().Session(&gorm.Session{NewDB: true}), databaseRequestContext(c), dbqueue.PriorityLow)
	}
	if db == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"message": "数据库暂不可用"})
		return
	}

	var question entity.Tiku
	if err := db.Unscoped().Where("id = ?", qid).First(&question).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			c.JSON(http.StatusNotFound, gin.H{"message": "题目不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"message": "获取题目详情失败"})
		return
	}
	resp := adminQuestionDetailResponse{
		ID:         question.ID,
		Type:       question.Type,
		Question:   question.Question,
		Options:    question.Options,
		Answer:     question.Answer,
		CourseName: question.CourseName,
		SourceName: question.SourceName,
		Extra:      question.Extra,
		Archived:   question.DeletedAt.Valid,
	}
	if question.DeletedAt.Valid {
		t := question.DeletedAt.Time
		resp.DeletedAt = &t
	}
	c.JSON(http.StatusOK, resp)
}

var getBillingRecordByID = func(user entity.User, id int32) (*service.BillingRecordListItem, error) {
	return service.GetBillingRecordByIDWithDB(manager.GetManager().GetDB(), user, id)
}

// BillingRecordDetail 按账单 ID 获取单条账单聚合详情（仅管理员），供操作日志点击账单 ID 速览使用。
func BillingRecordDetail(c *gin.Context) {
	operator, ok := currentOperator(c)
	if !ok {
		return
	}
	if !isAdminUser(&operator) {
		c.JSON(http.StatusForbidden, gin.H{"message": "无权限查看账单详情"})
		return
	}
	id, valid := parsePositivePathInt32(c.Param("id"))
	if !valid {
		c.JSON(http.StatusBadRequest, gin.H{"message": "账单 ID 无效"})
		return
	}
	record, err := getBillingRecordByID(operator, id)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"message": "获取账单详情失败"})
		return
	}
	if record == nil {
		c.JSON(http.StatusNotFound, gin.H{"message": "账单记录不存在"})
		return
	}
	c.JSON(http.StatusOK, record)
}
