package service

import (
	"fmt"
	"strings"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

const (
	// UserStatusDisabled 表示历史/独立禁用状态（users.status = 'disabled'）。
	UserStatusDisabled = "disabled"
	// UserStatusClosurePending 表示账号注销冷静期状态（users.status = 'closure_pending'）。
	UserStatusClosurePending = "closure_pending"

	// LegacyDisabledBanMigrationReason 与 registry/legacy_disabled_ban_migration.go 写入的迁移来源原因保持逐字节一致。
	LegacyDisabledBanMigrationReason = "历史禁用账号迁移"

	// UserBanSourceNone 表示用户当前未处于封禁状态。
	UserBanSourceNone = ""
	// UserBanSourceActiveRecord 表示存在未过期的 user_bans 活跃记录。
	UserBanSourceActiveRecord = "active_record"
	// UserBanSourceLegacyStatus 表示仅命中历史 users.status='banned' 且无 user_bans 记录。
	UserBanSourceLegacyStatus = "legacy_status"
)

// UserBanInspection 汇总账号原始状态、双源有效状态、封禁来源与历史记录。
// 供用户列表/摘要、编辑弹窗、封禁导入、工单申诉、归档详情、导出与用户画像共用同一口径。
type UserBanInspection struct {
	RawStatus       string           `json:"rawStatus"`
	EffectiveStatus string           `json:"effectiveStatus"`
	Banned          bool             `json:"banned"`
	BanSource       string           `json:"banSource"`
	ActiveBan       *entity.UserBan  `json:"activeBan"`
	BanHistoryCount int64            `json:"banHistoryCount"`
	RecentBans      []entity.UserBan `json:"recentBans"`
}

// EffectiveUserStatus 根据 users.status 原始值与双源封禁判定推导有效展示状态。
// 与用户列表 userListEffectiveStatus 保持完全一致：
//   - disabled / closure_pending 独立状态保留原语义；
//   - "" / enabled / banned 在 banned==true 时显示 banned，否则显示 enabled；
//   - 其它未知值原样返回。
func EffectiveUserStatus(raw string, banned bool) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case UserStatusDisabled:
		return UserStatusDisabled
	case UserStatusClosurePending:
		return UserStatusClosurePending
	case "", UserBanStatusEnabled, UserBanStatusBanned:
		if banned {
			return UserBanStatusBanned
		}
		return UserBanStatusEnabled
	default:
		return raw
	}
}

// InspectUserBanStateWithDB 以 IsBannedAt 双源判定为核心，查询用户的有效封禁状态、
// 封禁来源、当前活跃封禁记录及最近封禁历史（user_bans 表不存在时优雅降级）。
func InspectUserBanStateWithDB(db *gorm.DB, userID int32, rawStatus string, now time.Time, recentLimit int) (UserBanInspection, error) {
	if db == nil {
		return UserBanInspection{}, ErrUserBanDBUnavailable
	}
	if now.IsZero() {
		now = time.Now()
	}
	trimmedRaw := strings.TrimSpace(rawStatus)
	result := UserBanInspection{
		RawStatus:  trimmedRaw,
		BanSource:  UserBanSourceNone,
		RecentBans: make([]entity.UserBan, 0),
	}
	if userID <= 0 {
		result.EffectiveStatus = EffectiveUserStatus(trimmedRaw, false)
		return result, nil
	}

	banned, err := IsBannedAt(db, userID, now)
	if err != nil {
		return UserBanInspection{}, err
	}

	tableExists, err := userBanTableExists(db)
	if err != nil {
		return UserBanInspection{}, fmt.Errorf("检查 user_bans 表失败: %w", err)
	}

	if tableExists {
		activeBan, activeErr := ActiveUserBanWithDB(db, userID, now)
		if activeErr != nil {
			return UserBanInspection{}, activeErr
		}
		result.ActiveBan = activeBan
		if activeBan != nil {
			banned = true
		}

		var historyCount int64
		if err := db.Session(&gorm.Session{NewDB: true}).
			Model(&entity.UserBan{}).
			Where("user_id = ?", userID).
			Count(&historyCount).Error; err != nil {
			return UserBanInspection{}, fmt.Errorf("统计用户封禁历史失败: %w", err)
		}
		result.BanHistoryCount = historyCount

		if recentLimit > 0 && historyCount > 0 {
			recent := make([]entity.UserBan, 0, recentLimit)
			if err := db.Session(&gorm.Session{NewDB: true}).
				Model(&entity.UserBan{}).
				Where("user_id = ?", userID).
				Order("id DESC").
				Limit(recentLimit).
				Find(&recent).Error; err != nil {
				return UserBanInspection{}, fmt.Errorf("读取用户最近封禁历史失败: %w", err)
			}
			result.RecentBans = recent
		}
	}

	// 兼容已归档用户（deleted_at IS NOT NULL）：IsBannedAt 的 users.status 查询受软删除作用域限制，
	// 当调用方已读取到归档用户原始 status='banned' 且无任何 user_bans 记录时，保留纯历史封禁语义。
	if !banned && strings.EqualFold(trimmedRaw, UserBanStatusBanned) && (!tableExists || result.BanHistoryCount == 0) {
		banned = true
	}

	result.Banned = banned
	if banned {
		if result.ActiveBan != nil {
			result.BanSource = UserBanSourceActiveRecord
		} else {
			result.BanSource = UserBanSourceLegacyStatus
		}
	} else {
		result.ActiveBan = nil
		result.BanSource = UserBanSourceNone
	}
	result.EffectiveStatus = EffectiveUserStatus(trimmedRaw, banned)
	return result, nil
}
