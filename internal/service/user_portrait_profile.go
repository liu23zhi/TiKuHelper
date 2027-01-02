package service

import (
	"strings"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/pkg/util"
	"gorm.io/gorm"
)

// PortraitBanRecord 是画像中展示的脱敏/结构化封禁记录（活跃或历史）。
type PortraitBanRecord struct {
	ID               int64      `json:"id"`
	Reason           string     `json:"reason"`
	BannedAt         time.Time  `json:"bannedAt"`
	ExpiresAt        *time.Time `json:"expiresAt"`
	BannedBy         int32      `json:"bannedBy"`
	BannedByUsername string     `json:"bannedByUsername"`
	Active           bool       `json:"active"`
}

// PortraitBindingStats 汇总账号在 user_binding_records 中的绑定历史计数。
type PortraitBindingStats struct {
	Active   int64 `json:"active"`
	Released int64 `json:"released"`
	Voided   int64 `json:"voided"`
	Total    int64 `json:"total"`
}

const portraitRecentBanLimit = 5

// enrichPortraitBase 补齐单用户画像基础栏的双源封禁、归档元数据、等级与设备上限、
// 托管冻结余额、脱敏绑定概览及邀请归因。所有扩展查询均按表/列存在性优雅降级，
// 保证精简测试库或老库不会因为可选表缺失而失败。
func enrichPortraitBase(db *gorm.DB, user entity.User, base *PortraitBase, now time.Time) error {
	if db == nil || base == nil {
		return nil
	}
	if now.IsZero() {
		now = time.Now()
	}

	base.TotalBalance = util.RoundMoney(user.Balance + user.GiftBalance)
	base.InvitedByUserID = user.InvitedByUserID
	base.RecentBans = make([]PortraitBanRecord, 0)

	// 1. 归档状态与元数据（users.deleted_at + 可选归档列）
	base.Archived = user.DeletedAt.Valid
	if user.DeletedAt.Valid {
		t := user.DeletedAt.Time
		base.ArchivedAt = &t
	}
	fillPortraitArchiveMeta(db, user.ID, base)

	// 2. 双源有效状态与封禁历史（共享 InspectUserBanStateWithDB，与用户列表/速览同口径）
	banState, err := InspectUserBanStateWithDB(db, user.ID, user.Status, now, portraitRecentBanLimit)
	if err != nil {
		return err
	}
	base.EffectiveStatus = banState.EffectiveStatus
	base.Banned = banState.Banned
	base.BanSource = banState.BanSource
	base.BanHistoryCount = banState.BanHistoryCount

	// 收集需要反查用户名的关联 ID（归档操作者、邀请人、封禁操作者），一次性批量查询。
	lookupIDs := make([]int32, 0, portraitRecentBanLimit+3)
	if base.ArchivedByUserID > 0 {
		lookupIDs = append(lookupIDs, base.ArchivedByUserID)
	}
	if base.InvitedByUserID > 0 {
		lookupIDs = append(lookupIDs, base.InvitedByUserID)
	}
	if banState.ActiveBan != nil && banState.ActiveBan.BannedBy > 0 {
		lookupIDs = append(lookupIDs, banState.ActiveBan.BannedBy)
	}
	for _, row := range banState.RecentBans {
		if row.BannedBy > 0 {
			lookupIDs = append(lookupIDs, row.BannedBy)
		}
	}
	usernames := map[int32]string{}
	if len(lookupIDs) > 0 {
		if resolved, lookupErr := LookupUsernamesWithDB(db, lookupIDs); lookupErr == nil {
			usernames = resolved
		}
	}
	if base.ArchivedByUserID > 0 {
		base.ArchivedByUsername = usernames[base.ArchivedByUserID]
	}
	if base.InvitedByUserID > 0 {
		base.InvitedByUsername = usernames[base.InvitedByUserID]
	}
	if banState.ActiveBan != nil {
		rec := toPortraitBanRecord(*banState.ActiveBan, now, usernames)
		base.ActiveBan = &rec
	}
	for _, row := range banState.RecentBans {
		base.RecentBans = append(base.RecentBans, toPortraitBanRecord(row, now, usernames))
	}

	// 3. 脚本托管冻结余额
	if db.Migrator().HasTable(&entity.ScriptEscrow{}) {
		if balances, escrowErr := GetUserScriptEscrowBalancesWithDB(db, []int32{user.ID}); escrowErr == nil {
			base.ScriptEscrowBalance = balances[user.ID]
		}
	}

	// 4. 等级与设备槽位上限
	if userLevelSchemaAvailable(db) {
		if levelID, lvlErr := CurrentUserLevelIDWithDB(db, user.ID); lvlErr == nil && levelID > 0 {
			var level entity.UserLevel
			if qErr := db.Session(&gorm.Session{NewDB: true}).Where("id = ?", levelID).First(&level).Error; qErr == nil {
				base.LevelName = level.Name
				base.LevelRank = level.Rank
			}
		}
	}
	if limit, source, limitErr := EffectiveDeviceLimit(db, user.ID); limitErr == nil {
		base.DeviceLimit = limit
		base.DeviceLimitSource = source
	}
	if deviceBindingSchemaReady(db) {
		_ = db.Session(&gorm.Session{NewDB: true}).
			Table(entity.TableNameAccountDeviceBinding).
			Where("user_id = ? AND revoked_at IS NULL", user.ID).
			Count(&base.ActiveDeviceCount).Error
	}
	if db.Migrator().HasTable(entity.TableNameUserDeviceBlock) {
		_ = db.Session(&gorm.Session{NewDB: true}).
			Table(entity.TableNameUserDeviceBlock).
			Where("user_id = ?", user.ID).
			Count(&base.UserBlockedDeviceCount).Error
	}

	// 5. 脱敏联系方式与绑定历史统计（不外泄明文手机号与 OpenID）
	if user.Phone != nil && strings.TrimSpace(*user.Phone) != "" {
		base.PhoneMasked = MaskBindingDisplayValue(entity.BindingKindPhone, *user.Phone)
	}
	if user.WechatID != nil && strings.TrimSpace(*user.WechatID) != "" {
		base.WechatBound = true
		base.WechatMasked = MaskBindingDisplayValue(entity.BindingKindWechat, *user.WechatID)
	}
	if db.Migrator().HasTable(entity.TableNameUserBindingRecord) {
		var rows []struct {
			State string
			Count int64
		}
		if qErr := db.Session(&gorm.Session{NewDB: true}).
			Table(entity.TableNameUserBindingRecord).
			Select("LOWER(TRIM(state)) AS state, COUNT(*) AS count").
			Where("user_id = ?", user.ID).
			Group("LOWER(TRIM(state))").
			Scan(&rows).Error; qErr == nil {
			stats := PortraitBindingStats{}
			for _, row := range rows {
				stats.Total += row.Count
				switch row.State {
				case entity.BindingStateActive:
					stats.Active += row.Count
				case entity.BindingStateReleased:
					stats.Released += row.Count
				case entity.BindingStateVoided:
					stats.Voided += row.Count
				}
			}
			base.BindingStats = &stats
		}
	}

	// 6. 邀请码与已邀请人数
	if db.Migrator().HasTable(entity.TableNameReferralInvite) {
		var invite entity.ReferralInvite
		if qErr := db.Session(&gorm.Session{NewDB: true}).
			Select("code").
			Where("user_id = ?", user.ID).
			Limit(1).
			Find(&invite).Error; qErr == nil {
			base.InviteCode = strings.TrimSpace(invite.Code)
		}
	}
	if db.Migrator().HasColumn(entity.TableNameUser, "invited_by_user_id") {
		_ = db.Session(&gorm.Session{NewDB: true}).
			Model(&entity.User{}).
			Where("invited_by_user_id = ?", user.ID).
			Count(&base.InvitedCount).Error
	}

	return nil
}

func fillPortraitArchiveMeta(db *gorm.DB, userID int32, base *PortraitBase) {
	if db == nil || base == nil || !base.Archived {
		return
	}
	cols := make([]string, 0, 3)
	hasReason := db.Migrator().HasColumn(entity.TableNameUser, "archived_reason")
	hasAt := db.Migrator().HasColumn(entity.TableNameUser, "archived_at")
	hasBy := db.Migrator().HasColumn(entity.TableNameUser, "archived_by_user_id")
	if hasReason {
		cols = append(cols, "archived_reason")
	}
	if hasAt {
		cols = append(cols, "archived_at")
	}
	if hasBy {
		cols = append(cols, "archived_by_user_id")
	}
	if len(cols) == 0 {
		return
	}
	var meta struct {
		ArchivedReason   string     `gorm:"column:archived_reason"`
		ArchivedAt       *time.Time `gorm:"column:archived_at"`
		ArchivedByUserID int32      `gorm:"column:archived_by_user_id"`
	}
	if err := db.Session(&gorm.Session{NewDB: true}).
		Unscoped().
		Table(entity.TableNameUser).
		Select(cols).
		Where("id = ?", userID).
		Take(&meta).Error; err != nil {
		return
	}
	if hasReason {
		base.ArchivedReason = strings.TrimSpace(meta.ArchivedReason)
	}
	if hasAt && meta.ArchivedAt != nil {
		base.ArchivedAt = meta.ArchivedAt
	}
	if hasBy {
		base.ArchivedByUserID = meta.ArchivedByUserID
	}
}

func toPortraitBanRecord(row entity.UserBan, now time.Time, usernames map[int32]string) PortraitBanRecord {
	active := row.ExpiresAt == nil || row.ExpiresAt.After(now.UTC())
	return PortraitBanRecord{
		ID:               row.ID,
		Reason:           row.Reason,
		BannedAt:         row.BannedAt,
		ExpiresAt:        row.ExpiresAt,
		BannedBy:         row.BannedBy,
		BannedByUsername: usernames[row.BannedBy],
		Active:           active,
	}
}
