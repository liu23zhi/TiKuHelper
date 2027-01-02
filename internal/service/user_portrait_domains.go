package service

import (
	"sort"
	"strings"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

// ============================================================================
// Tier B 跨视角同构业务域（全站与单用户共用同一结构体与 scope 过滤，缺表优雅降级）
// ============================================================================

// PortraitAuxDeviceItem 描述一台关联的 CH552 辅助硬件设备。
type PortraitAuxDeviceItem struct {
	SN             string     `json:"sn"`
	Status         string     `json:"status"`
	StatusLabel    string     `json:"statusLabel"`
	Label          string     `json:"label"`
	UsageCount     int64      `json:"usageCount"`
	LastDetectedAt *time.Time `json:"lastDetectedAt"`
	FlashedByUser  bool       `json:"flashedByUser"`
}

// PortraitAuxDevices 汇总 CH552 辅助硬件设备与使用日志。
type PortraitAuxDevices struct {
	DeviceTotal     int64                   `json:"deviceTotal"`
	StatusBreakdown []PortraitSourceSlice   `json:"statusBreakdown"`
	UsageLogCount   int64                   `json:"usageLogCount"`
	DistinctSNCount int64                   `json:"distinctSnCount"`
	FlashedCount    int64                   `json:"flashedCount"`
	RecentDevices   []PortraitAuxDeviceItem `json:"recentDevices"`
}

// PortraitScriptSummary 汇总脚本指令、托管会话、远程自毁与一次性激活码。
type PortraitScriptSummary struct {
	ScriptTotal         int64                 `json:"scriptTotal"`
	EnabledCount        int64                 `json:"enabledCount"`
	DisabledCount       int64                 `json:"disabledCount"`
	DeletedCount        int64                 `json:"deletedCount"`
	ShortEntryEnabled   int64                 `json:"shortEntryEnabled"`
	SessionTotal        int64                 `json:"sessionTotal"`
	ActiveLeaseCount    int64                 `json:"activeLeaseCount"`
	RemoteDestructCount int64                 `json:"remoteDestructCount"`
	LastDestructAt      *time.Time            `json:"lastDestructAt"`
	AuxSessionCount     int64                 `json:"auxSessionCount"`
	RevokeReasons       []PortraitSourceSlice `json:"revokeReasons"`
	EntitlementTotal    int64                 `json:"entitlementTotal"`
	EntitlementBound    int64                 `json:"entitlementBound"`
	EntitlementConsumed int64                 `json:"entitlementConsumed"`
}

// PortraitAgreementScopeSummary 汇总单个协议用途针对当前有效发布版本的只读签收状态。
type PortraitAgreementScopeSummary struct {
	Scope          string     `json:"scope"`
	Label          string     `json:"label"`
	CurrentVersion string     `json:"currentVersion"`
	Status         string     `json:"status"`
	StatusLabel    string     `json:"statusLabel"`
	AcceptedCount  int64      `json:"acceptedCount"`
	WithdrawnCount int64      `json:"withdrawnCount"`
	LatestAt       *time.Time `json:"latestAt"`
}

// PortraitAgreements 汇总四类内置 v1.0 用户协议（网站/扩展/多浏览器/考试模式）的签收概览。
type PortraitAgreements struct {
	Scopes []PortraitAgreementScopeSummary `json:"scopes"`
}

// PortraitClientRunLogs 汇总客户端诊断运行日志（client_run_logs）。
type PortraitClientRunLogs struct {
	TotalCount      int64                 `json:"totalCount"`
	TotalBytes      int64                 `json:"totalBytes"`
	TotalLines      int64                 `json:"totalLines"`
	InProgressCount int64                 `json:"inProgressCount"`
	TruncatedCount  int64                 `json:"truncatedCount"`
	LastReceivedAt  *time.Time            `json:"lastReceivedAt"`
	Modes           []PortraitSourceSlice `json:"modes"`
	Versions        []PortraitSourceSlice `json:"versions"`
	AuxDeviceSNs    []string              `json:"auxDeviceSns"`
}

// PortraitStatusAmountSlice 汇总带笔数与金额的状态分布（返佣/评价返现）。
type PortraitStatusAmountSlice struct {
	Status string  `json:"status"`
	Label  string  `json:"label"`
	Count  int64   `json:"count"`
	Amount float64 `json:"amount"`
}

// PortraitPromotions 汇总邀请返佣与评价返现（含追缴）。
type PortraitPromotions struct {
	ReferralRebateTotal    int64                       `json:"referralRebateTotal"`
	ReferralSettledAmount  float64                     `json:"referralSettledAmount"`
	ReferralReversedAmount float64                     `json:"referralReversedAmount"`
	ReferralStatuses       []PortraitStatusAmountSlice `json:"referralStatuses"`
	ReviewClaimTotal       int64                       `json:"reviewClaimTotal"`
	ReviewApprovedAmount   float64                     `json:"reviewApprovedAmount"`
	ReviewClawbackCount    int64                       `json:"reviewClawbackCount"`
	ReviewClawbackAmount   float64                     `json:"reviewClawbackAmount"`
	ReviewStatuses         []PortraitStatusAmountSlice `json:"reviewStatuses"`
}

// PortraitRiskWarningItem 是一条精简的风控告警摘要。
type PortraitRiskWarningItem struct {
	ID        int64     `json:"id"`
	RuleID    string    `json:"ruleId"`
	Severity  string    `json:"severity"`
	IP        string    `json:"ip"`
	Notified  bool      `json:"notified"`
	CreatedAt time.Time `json:"createdAt"`
}

// PortraitBlacklistMatch 是单用户联系方式/IP 与当前生效黑名单规则的脱敏核对项。
type PortraitBlacklistMatch struct {
	EntryID     int64      `json:"entryId"`
	Kind        string     `json:"kind"`
	KindLabel   string     `json:"kindLabel"`
	MatchType   string     `json:"matchType"`
	ValueMasked string     `json:"valueMasked"`
	Reason      string     `json:"reason"`
	ExpiresAt   *time.Time `json:"expiresAt"`
	SourceField string     `json:"sourceField"`
}

// PortraitSecurity 汇总风控告警、近 30 天登录失败与黑名单命中核对。
type PortraitSecurity struct {
	RiskWarningTotal     int64                     `json:"riskWarningTotal"`
	RiskBySeverity       []PortraitSourceSlice     `json:"riskBySeverity"`
	RiskByRule           []PortraitSourceSlice     `json:"riskByRule"`
	RecentRiskWarnings   []PortraitRiskWarningItem `json:"recentRiskWarnings"`
	LoginFailure30dCount int64                     `json:"loginFailure30dCount"`
	LoginLocked30dCount  int64                     `json:"loginLocked30dCount"`
	LoginFailureReasons  []PortraitSourceSlice     `json:"loginFailureReasons"`
	BlacklistEnabled     bool                      `json:"blacklistEnabled"`
	BlacklistMatches     []PortraitBlacklistMatch  `json:"blacklistMatches"`
}

var portraitAuxStatusLabels = map[string]string{
	entity.AuxDeviceStatusNormal:    "正常",
	entity.AuxDeviceStatusWhitelist: "白名单",
	entity.AuxDeviceStatusBlacklist: "黑名单",
}

var portraitScriptRevokeLabels = map[string]string{
	entity.ScriptRevokeReasonHeartbeatTimeout: "心跳超时",
	entity.ScriptRevokeReasonUserClosed:       "用户关闭",
	entity.ScriptRevokeReasonClientEnded:      "客户端正常结束",
	entity.ScriptRevokeReasonAdminRevoked:     "管理员撤销",
	entity.ScriptRevokeReasonRemoteDestruct:   "远程自毁",
	"":                                        "历史撤销（未记原因）",
}

var portraitRunLogModeLabels = map[string]string{
	ClientKindExamClient:   "Windows 考试模式",
	AgreementNativeBrowser: "Windows 多浏览器",
	ClientKindExtension:    "浏览器扩展",
}

var portraitReferralStatusLabels = map[string]string{
	entity.ReferralRebateStatusPending:  "待结算",
	entity.ReferralRebateStatusSettled:  "已结算",
	entity.ReferralRebateStatusReversed: "已冲回",
}

var portraitReviewClaimStatusLabels = map[string]string{
	entity.ReviewRebateStatusSubmitted:      "已提交",
	entity.ReviewRebateStatusScraping:       "抓取中",
	entity.ReviewRebateStatusScored:         "已打分待复核",
	entity.ReviewRebateStatusPendingReview:  "待人工复核",
	entity.ReviewRebateStatusApproved:       "已发放",
	entity.ReviewRebateStatusRejected:       "已驳回",
	entity.ReviewRebateStatusBelowThreshold: "未达标",
	entity.ReviewRebateStatusClawedBack:     "已追缴",
}

var portraitRiskSeverityLabels = map[string]string{
	entity.RiskSeverityHigh:   "高危",
	entity.RiskSeverityMedium: "中危",
	entity.RiskSeverityLow:    "低危",
}

var portraitLoginFailureReasonLabels = map[string]string{
	entity.LoginFailureReasonUserNotFound:    "账号不存在",
	entity.LoginFailureReasonBadPassword:     "密码错误",
	entity.LoginFailureReasonAccountDisabled: "账号受限",
	entity.LoginFailureReasonPhoneNotBound:   "未绑手机",
	entity.LoginFailureReasonNotAdmin:        "非管理员入口",
	entity.LoginFailureReasonCaptchaFailed:   "验证码错误",
	entity.LoginFailureReasonOther:           "其他原因",
}

var portraitBlacklistKindLabels = map[string]string{
	BlacklistKindIP:     "IP 黑名单",
	BlacklistKindPhone:  "手机号黑名单",
	BlacklistKindWechat: "微信黑名单",
	BlacklistKindRegion: "地区黑名单",
	"device":            "设备黑名单",
}

func fillPortraitDomains(db *gorm.DB, scope PortraitScope, user *entity.User, portrait *UserPortrait) error {
	if err := fillPortraitAuxDevices(db, scope, portrait); err != nil {
		return err
	}
	if err := fillPortraitScripts(db, scope, portrait); err != nil {
		return err
	}
	if err := fillPortraitAgreements(db, scope, portrait); err != nil {
		return err
	}
	if err := fillPortraitClientRunLogs(db, scope, portrait); err != nil {
		return err
	}
	if err := fillPortraitPromotions(db, scope, portrait); err != nil {
		return err
	}
	if err := fillPortraitSecurity(db, scope, user, portrait); err != nil {
		return err
	}
	return nil
}

// ---------------------------------------------------------------------------
// 1. CH552 辅助设备（aux_devices + aux_device_usage_logs）
// ---------------------------------------------------------------------------

func fillPortraitAuxDevices(db *gorm.DB, scope PortraitScope, portrait *UserPortrait) error {
	hasDevices := db.Migrator().HasTable(entity.TableNameAuxDevice)
	hasUsage := db.Migrator().HasTable(entity.TableNameAuxDeviceUsageLog)
	if !hasDevices && !hasUsage {
		return nil
	}
	out := &PortraitAuxDevices{
		StatusBreakdown: make([]PortraitSourceSlice, 0, 3),
		RecentDevices:   make([]PortraitAuxDeviceItem, 0),
	}

	type portraitAuxUsageAgg struct {
		SN             string
		UsageCount     int64
		LastDetectedAt *time.Time
	}
	usageRows := make([]portraitAuxUsageAgg, 0)
	if hasUsage {
		uq := db.Session(&gorm.Session{NewDB: true}).Table(entity.TableNameAuxDeviceUsageLog)
		if scope.UserID > 0 {
			uq = uq.Where("user_id = ?", scope.UserID)
		}
		var totals struct {
			Total         int64 `gorm:"column:total"`
			DistinctCount int64 `gorm:"column:distinct_count"`
		}
		if err := uq.Select("COUNT(*) AS total, COUNT(DISTINCT sn) AS distinct_count").Scan(&totals).Error; err != nil {
			return err
		}
		out.UsageLogCount = totals.Total
		out.DistinctSNCount = totals.DistinctCount

		limit := 20
		if scope.UserID > 0 {
			limit = 50
		}
		// SQLite MAX(detected_at) returns string or time depending on driver; scan as string and parse safely.
		var rawUsage []struct {
			SN           string `gorm:"column:sn"`
			UsageCount   int64  `gorm:"column:usage_count"`
			LastDetected string `gorm:"column:last_detected"`
		}
		uList := db.Session(&gorm.Session{NewDB: true}).Table(entity.TableNameAuxDeviceUsageLog)
		if scope.UserID > 0 {
			uList = uList.Where("user_id = ?", scope.UserID)
		}
		if err := uList.Select("sn, COUNT(*) AS usage_count, MAX(detected_at) AS last_detected").
			Group("sn").Order("last_detected DESC, usage_count DESC, sn ASC").Limit(limit).
			Scan(&rawUsage).Error; err != nil {
			return err
		}
		for _, r := range rawUsage {
			usageRows = append(usageRows, portraitAuxUsageAgg{
				SN:             r.SN,
				UsageCount:     r.UsageCount,
				LastDetectedAt: parsePortraitFlexibleTime(r.LastDetected),
			})
		}
	}

	if scope.UserID == 0 {
		// 全站：从 aux_devices 统计硬件总数、状态分布、已刷写设备数。
		if hasDevices {
			var statusRows []struct {
				Source string
				Count  int64
			}
			if err := db.Session(&gorm.Session{NewDB: true}).Table(entity.TableNameAuxDevice).
				Select("LOWER(TRIM(status)) AS source, COUNT(*) AS count").
				Group("LOWER(TRIM(status))").Order("count DESC, source ASC").
				Scan(&statusRows).Error; err != nil {
				return err
			}
			for _, r := range statusRows {
				label := portraitAuxStatusLabels[r.Source]
				if label == "" {
					label = r.Source
				}
				if label == "" {
					label = "正常"
				}
				out.DeviceTotal += r.Count
				out.StatusBreakdown = append(out.StatusBreakdown, PortraitSourceSlice{
					Source: r.Source, Label: label, Count: r.Count,
				})
			}
			_ = db.Session(&gorm.Session{NewDB: true}).Table(entity.TableNameAuxDevice).
				Where("last_flash_at IS NOT NULL").Count(&out.FlashedCount).Error
		}
		// 补充最近使用 SN 的设备状态与标签
		usageSNs := make([]string, 0, len(usageRows))
		for _, u := range usageRows {
			if u.SN != "" {
				usageSNs = append(usageSNs, u.SN)
			}
		}
		deviceMeta := loadPortraitAuxDeviceMeta(db, hasDevices, usageSNs)
		for _, u := range usageRows {
			meta := deviceMeta[u.SN]
			status := strings.ToLower(strings.TrimSpace(meta.Status))
			if status == "" {
				status = entity.AuxDeviceStatusNormal
			}
			out.RecentDevices = append(out.RecentDevices, PortraitAuxDeviceItem{
				SN:             u.SN,
				Status:         status,
				StatusLabel:    portraitAuxStatusLabel(status),
				Label:          meta.Label,
				UsageCount:     u.UsageCount,
				LastDetectedAt: u.LastDetectedAt,
				FlashedByUser:  meta.LastFlashAt != nil,
			})
		}
		portrait.AuxDevices = out
		return nil
	}

	// 单用户：合并「使用记录涉及的 SN」与「该用户最后刷写过的 SN」。
	flashedDevices := make([]entity.AuxDevice, 0)
	if hasDevices {
		_ = db.Session(&gorm.Session{NewDB: true}).Model(&entity.AuxDevice{}).
			Where("last_flash_user_id = ?", scope.UserID).
			Order("last_flash_at DESC, id DESC").Limit(50).
			Find(&flashedDevices).Error
		out.FlashedCount = int64(len(flashedDevices))
	}
	snSet := make(map[string]struct{}, len(usageRows)+len(flashedDevices))
	allSNs := make([]string, 0, len(usageRows)+len(flashedDevices))
	usageBySN := make(map[string]portraitAuxUsageAgg, len(usageRows))
	for _, u := range usageRows {
		usageBySN[u.SN] = u
		if _, ok := snSet[u.SN]; !ok {
			snSet[u.SN] = struct{}{}
			allSNs = append(allSNs, u.SN)
		}
	}
	flashedBySN := make(map[string]entity.AuxDevice, len(flashedDevices))
	for _, d := range flashedDevices {
		flashedBySN[d.SN] = d
		if _, ok := snSet[d.SN]; !ok {
			snSet[d.SN] = struct{}{}
			allSNs = append(allSNs, d.SN)
		}
	}
	deviceMeta := loadPortraitAuxDeviceMeta(db, hasDevices, allSNs)
	statusCounts := map[string]int64{}
	for _, sn := range allSNs {
		meta, hasMeta := deviceMeta[sn]
		if !hasMeta {
			meta = flashedBySN[sn]
		}
		status := strings.ToLower(strings.TrimSpace(meta.Status))
		if status == "" {
			status = entity.AuxDeviceStatusNormal
		}
		statusCounts[status]++
		u := usageBySN[sn]
		flashedByUser := meta.LastFlashUserID != nil && *meta.LastFlashUserID == scope.UserID
		out.RecentDevices = append(out.RecentDevices, PortraitAuxDeviceItem{
			SN:             sn,
			Status:         status,
			StatusLabel:    portraitAuxStatusLabel(status),
			Label:          meta.Label,
			UsageCount:     u.UsageCount,
			LastDetectedAt: u.LastDetectedAt,
			FlashedByUser:  flashedByUser,
		})
	}
	out.DeviceTotal = int64(len(allSNs))
	for _, status := range []string{entity.AuxDeviceStatusNormal, entity.AuxDeviceStatusWhitelist, entity.AuxDeviceStatusBlacklist} {
		if c := statusCounts[status]; c > 0 {
			out.StatusBreakdown = append(out.StatusBreakdown, PortraitSourceSlice{
				Source: status, Label: portraitAuxStatusLabel(status), Count: c,
			})
			delete(statusCounts, status)
		}
	}
	for status, c := range statusCounts {
		if c > 0 {
			out.StatusBreakdown = append(out.StatusBreakdown, PortraitSourceSlice{
				Source: status, Label: portraitAuxStatusLabel(status), Count: c,
			})
		}
	}
	portrait.AuxDevices = out
	return nil
}

func loadPortraitAuxDeviceMeta(db *gorm.DB, hasDevices bool, sns []string) map[string]entity.AuxDevice {
	result := make(map[string]entity.AuxDevice, len(sns))
	if !hasDevices || len(sns) == 0 {
		return result
	}
	var rows []entity.AuxDevice
	if err := db.Session(&gorm.Session{NewDB: true}).Model(&entity.AuxDevice{}).
		Where("sn IN ?", sns).Find(&rows).Error; err != nil {
		return result
	}
	for _, row := range rows {
		result[row.SN] = row
	}
	return result
}

func portraitAuxStatusLabel(status string) string {
	if label := portraitAuxStatusLabels[status]; label != "" {
		return label
	}
	if status == "" {
		return "正常"
	}
	return status
}

// ---------------------------------------------------------------------------
// 2. 脚本、托管会话、远程自毁与激活码（user_scripts + script_run_sessions + entitlements）
// ---------------------------------------------------------------------------

func fillPortraitScripts(db *gorm.DB, scope PortraitScope, portrait *UserPortrait) error {
	hasScripts := db.Migrator().HasTable(entity.TableNameUserScript)
	hasSessions := db.Migrator().HasTable(entity.TableNameScriptRunSession)
	hasEntitlements := db.Migrator().HasTable(entity.TableNameScriptActivationEntitlement)
	if !hasScripts && !hasSessions && !hasEntitlements {
		return nil
	}
	out := &PortraitScriptSummary{
		RevokeReasons: make([]PortraitSourceSlice, 0, 5),
	}

	if hasScripts {
		sq := db.Session(&gorm.Session{NewDB: true}).Table(entity.TableNameUserScript)
		if scope.UserID > 0 {
			sq = sq.Where("user_id = ?", scope.UserID)
		}
		var agg struct {
			Total        int64 `gorm:"column:total"`
			Enabled      int64 `gorm:"column:enabled_count"`
			Disabled     int64 `gorm:"column:disabled_count"`
			Deleted      int64 `gorm:"column:deleted_count"`
			ShortEnabled int64 `gorm:"column:short_enabled"`
		}
		hasShortCols := db.Migrator().HasColumn(entity.TableNameUserScript, "short_entry_disabled") &&
			db.Migrator().HasColumn(entity.TableNameUserScript, "short_entry_address_key")
		selectExpr := `COUNT(*) AS total,
			SUM(CASE WHEN deleted_at IS NULL AND enabled = 1 THEN 1 ELSE 0 END) AS enabled_count,
			SUM(CASE WHEN deleted_at IS NULL AND enabled = 0 THEN 1 ELSE 0 END) AS disabled_count,
			SUM(CASE WHEN deleted_at IS NOT NULL THEN 1 ELSE 0 END) AS deleted_count`
		if portraitDialect(db) == "postgres" {
			selectExpr = `COUNT(*) AS total,
				SUM(CASE WHEN deleted_at IS NULL AND enabled = TRUE THEN 1 ELSE 0 END) AS enabled_count,
				SUM(CASE WHEN deleted_at IS NULL AND enabled = FALSE THEN 1 ELSE 0 END) AS disabled_count,
				SUM(CASE WHEN deleted_at IS NOT NULL THEN 1 ELSE 0 END) AS deleted_count`
		}
		if hasShortCols {
			if portraitDialect(db) == "postgres" {
				selectExpr += `, SUM(CASE WHEN deleted_at IS NULL AND short_entry_disabled = FALSE AND short_entry_address_key IS NOT NULL THEN 1 ELSE 0 END) AS short_enabled`
			} else {
				selectExpr += `, SUM(CASE WHEN deleted_at IS NULL AND short_entry_disabled = 0 AND short_entry_address_key IS NOT NULL THEN 1 ELSE 0 END) AS short_enabled`
			}
		}
		if err := sq.Select(selectExpr).Scan(&agg).Error; err != nil {
			return err
		}
		out.ScriptTotal = agg.Total
		out.EnabledCount = agg.Enabled
		out.DisabledCount = agg.Disabled
		out.DeletedCount = agg.Deleted
		out.ShortEntryEnabled = agg.ShortEnabled
	}

	if hasSessions {
		nowUTC := portrait.GeneratedAt.UTC()
		sessQ := db.Session(&gorm.Session{NewDB: true}).Table(entity.TableNameScriptRunSession)
		if scope.UserID > 0 {
			sessQ = sessQ.Where("user_id = ?", scope.UserID)
		}
		hasLeaseSlot := db.Migrator().HasColumn(entity.TableNameScriptRunSession, "lease_slot")
		hasDestruct := db.Migrator().HasColumn(entity.TableNameScriptRunSession, "destroy_requested_at")
		hasRevokeReason := db.Migrator().HasColumn(entity.TableNameScriptRunSession, "revoked_reason")
		hasAuxSN := db.Migrator().HasColumn(entity.TableNameScriptRunSession, "aux_device_sn")

		var sAgg struct {
			Total        int64  `gorm:"column:total"`
			ActiveLeases int64  `gorm:"column:active_leases"`
			Destructs    int64  `gorm:"column:destructs"`
			LastDestruct string `gorm:"column:last_destruct"`
			AuxSessions  int64  `gorm:"column:aux_sessions"`
		}
		activeCond := "revoked_at IS NULL AND expires_at > ?"
		if hasLeaseSlot {
			activeCond = "lease_slot IS NOT NULL AND revoked_at IS NULL AND expires_at > ?"
		}
		selectParts := []string{
			"COUNT(*) AS total",
			"SUM(CASE WHEN " + activeCond + " THEN 1 ELSE 0 END) AS active_leases",
		}
		args := []any{nowUTC}
		if hasDestruct && hasRevokeReason {
			selectParts = append(selectParts,
				"SUM(CASE WHEN revoked_reason = ? OR destroy_requested_at IS NOT NULL THEN 1 ELSE 0 END) AS destructs",
				"MAX(CASE WHEN destroy_requested_at IS NOT NULL THEN destroy_requested_at WHEN revoked_reason = ? THEN revoked_at ELSE NULL END) AS last_destruct",
			)
			args = append(args, entity.ScriptRevokeReasonRemoteDestruct, entity.ScriptRevokeReasonRemoteDestruct)
		} else if hasRevokeReason {
			selectParts = append(selectParts,
				"SUM(CASE WHEN revoked_reason = ? THEN 1 ELSE 0 END) AS destructs",
				"MAX(CASE WHEN revoked_reason = ? THEN revoked_at ELSE NULL END) AS last_destruct",
			)
			args = append(args, entity.ScriptRevokeReasonRemoteDestruct, entity.ScriptRevokeReasonRemoteDestruct)
		}
		if hasAuxSN {
			selectParts = append(selectParts, "SUM(CASE WHEN aux_device_sn IS NOT NULL AND aux_device_sn <> '' THEN 1 ELSE 0 END) AS aux_sessions")
		}
		if err := sessQ.Select(strings.Join(selectParts, ", "), args...).Scan(&sAgg).Error; err != nil {
			return err
		}
		out.SessionTotal = sAgg.Total
		out.ActiveLeaseCount = sAgg.ActiveLeases
		out.RemoteDestructCount = sAgg.Destructs
		out.LastDestructAt = parsePortraitFlexibleTime(sAgg.LastDestruct)
		out.AuxSessionCount = sAgg.AuxSessions

		if hasRevokeReason {
			var reasonRows []struct {
				Source string
				Count  int64
			}
			rq := db.Session(&gorm.Session{NewDB: true}).Table(entity.TableNameScriptRunSession).
				Where("revoked_at IS NOT NULL")
			if scope.UserID > 0 {
				rq = rq.Where("user_id = ?", scope.UserID)
			}
			if err := rq.Select("LOWER(TRIM(revoked_reason)) AS source, COUNT(*) AS count").
				Group("LOWER(TRIM(revoked_reason))").Order("count DESC, source ASC").
				Scan(&reasonRows).Error; err != nil {
				return err
			}
			for _, r := range reasonRows {
				label := portraitScriptRevokeLabels[r.Source]
				if label == "" {
					label = r.Source
				}
				out.RevokeReasons = append(out.RevokeReasons, PortraitSourceSlice{
					Source: r.Source, Label: label, Count: r.Count,
				})
			}
		}
	}

	if hasEntitlements {
		eq := db.Session(&gorm.Session{NewDB: true}).Table(entity.TableNameScriptActivationEntitlement)
		if scope.UserID > 0 {
			eq = eq.Where("user_id = ?", scope.UserID)
		}
		var eAgg struct {
			Total    int64 `gorm:"column:total"`
			Bound    int64 `gorm:"column:bound_count"`
			Consumed int64 `gorm:"column:consumed_count"`
		}
		if err := eq.Select(`COUNT(*) AS total,
			SUM(CASE WHEN script_id IS NOT NULL OR archived_script_id IS NOT NULL THEN 1 ELSE 0 END) AS bound_count,
			SUM(CASE WHEN run_consumed_at IS NOT NULL THEN 1 ELSE 0 END) AS consumed_count`).
			Scan(&eAgg).Error; err != nil {
			return err
		}
		out.EntitlementTotal = eAgg.Total
		out.EntitlementBound = eAgg.Bound
		out.EntitlementConsumed = eAgg.Consumed
	}

	portrait.ScriptSummary = out
	return nil
}

// ---------------------------------------------------------------------------
// 3. 四类内置 v1.0 用户协议签收概览（只读核验，不改动任何协议记录或正文）
// ---------------------------------------------------------------------------

func fillPortraitAgreements(db *gorm.DB, scope PortraitScope, portrait *UserPortrait) error {
	if !db.Migrator().HasTable(&entity.AgreementHead{}) || !db.Migrator().HasTable(&entity.AgreementRelease{}) {
		return nil
	}
	scopes := []struct {
		scope string
		label string
	}{
		{AgreementWebUI, "网站用户协议"},
		{ClientKindExtension, "浏览器扩展协议"},
		{AgreementNativeBrowser, "Windows 多浏览器协议"},
		{ClientKindExamClient, "Windows 考试模式协议"},
	}

	out := &PortraitAgreements{
		Scopes: make([]PortraitAgreementScopeSummary, 0, len(scopes)),
	}
	for _, spec := range scopes {
		item := PortraitAgreementScopeSummary{
			Scope: spec.scope,
			Label: spec.label,
		}
		head, headErr := publicationHead(db, spec.scope, "")
		if headErr != nil || head.ReleaseID <= 0 {
			item.Status = "unpublished"
			item.StatusLabel = "未发布"
			out.Scopes = append(out.Scopes, item)
			continue
		}
		var release entity.AgreementRelease
		if err := db.Session(&gorm.Session{NewDB: true}).
			Select("id, version, client_scope").
			Where("id = ?", head.ReleaseID).
			First(&release).Error; err != nil {
			item.Status = "unpublished"
			item.StatusLabel = "未发布"
			out.Scopes = append(out.Scopes, item)
			continue
		}
		item.CurrentVersion = release.Version
		switch spec.scope {
		case AgreementWebUI:
			fillPortraitWebAgreementScope(db, scope, release.ID, &item)
		case ClientKindExtension, AgreementNativeBrowser:
			fillPortraitDeviceAgreementScope(db, scope, spec.scope, release.ID, &item)
		case ClientKindExamClient:
			fillPortraitExamAgreementScope(db, scope, release.ID, &item)
		}
		if scope.UserID > 0 {
			switch {
			case item.AcceptedCount > 0:
				item.Status = "accepted"
				item.StatusLabel = "已签收"
			case item.WithdrawnCount > 0:
				item.Status = "withdrawn"
				item.StatusLabel = "已撤回"
			default:
				item.Status = "unsigned"
				item.StatusLabel = "未签收"
			}
		} else {
			item.Status = "published"
			item.StatusLabel = "已发布"
		}
		out.Scopes = append(out.Scopes, item)
	}
	portrait.Agreements = out
	return nil
}

func fillPortraitWebAgreementScope(db *gorm.DB, scope PortraitScope, releaseID int64, item *PortraitAgreementScopeSummary) {
	if !db.Migrator().HasTable(&entity.AgreementWebConsent{}) {
		return
	}
	q := db.Session(&gorm.Session{NewDB: true}).Model(&entity.AgreementWebConsent{}).
		Where("release_id = ? AND user_id IS NOT NULL", releaseID)
	if scope.UserID > 0 {
		q = q.Where("user_id = ?", scope.UserID)
	}
	var agg struct {
		Count    int64  `gorm:"column:cnt"`
		LatestAt string `gorm:"column:latest_at"`
	}
	if err := q.Select("COUNT(DISTINCT user_id) AS cnt, MAX(accepted_at) AS latest_at").Scan(&agg).Error; err == nil {
		item.AcceptedCount = agg.Count
		item.LatestAt = parsePortraitFlexibleTime(agg.LatestAt)
	}
}

func fillPortraitDeviceAgreementScope(db *gorm.DB, scope PortraitScope, clientScope string, releaseID int64, item *PortraitAgreementScopeSummary) {
	if !db.Migrator().HasTable(&entity.AgreementDevice{}) || !db.Migrator().HasTable(&entity.AgreementConsent{}) {
		return
	}
	hasDecisions := db.Migrator().HasTable(&entity.AgreementDecision{})
	hasUses := db.Migrator().HasTable(&entity.AgreementUse{}) && deviceBindingSchemaReady(db)

	q := db.Session(&gorm.Session{NewDB: true}).Table("agreement_devices AS d").
		Where("d.client_kind = ?", clientScope).
		Joins("LEFT JOIN agreement_consents AS c ON c.device_id = d.id AND c.release_id = ?", releaseID)

	var selectExpr string
	if hasDecisions {
		q = q.Joins(`LEFT JOIN agreement_decisions AS a ON a.device_id = d.id AND a.release_id = ? AND
			a.epoch = (SELECT MAX(x.epoch) FROM agreement_decisions x WHERE x.device_id = d.id AND x.release_id = ?)`, releaseID, releaseID).
			Joins("LEFT JOIN agreement_decisions AS fe ON fe.device_id = d.id AND fe.release_id = ? AND fe.epoch = 1 AND fe.action = 'accept'", releaseID)
		if scope.UserID > 0 {
			principal := "CASE WHEN fe.id IS NULL THEN COALESCE(c.user_id, d.user_id) ELSE fe.user_id END"
			if hasUses {
				q = q.Where("("+principal+" = ? OR EXISTS (SELECT 1 FROM agreement_uses u JOIN account_device_bindings b ON b.id = u.account_binding_id AND b.d04_generation = u.binding_generation WHERE u.device_id = d.id AND u.release_id = ? AND b.user_id = ? AND b.revoked_at IS NULL))", scope.UserID, releaseID, scope.UserID)
			} else {
				q = q.Where(principal+" = ?", scope.UserID)
			}
		}
		selectExpr = `SUM(CASE WHEN c.id IS NOT NULL AND (a.id IS NULL OR a.action = 'accept') THEN 1 ELSE 0 END) AS accepted_count,
			SUM(CASE WHEN a.action = 'withdraw' THEN 1 ELSE 0 END) AS withdrawn_count,
			MAX(COALESCE(a.decided_at, c.accepted_at)) AS latest_at`
	} else {
		if scope.UserID > 0 {
			q = q.Where("COALESCE(c.user_id, d.user_id) = ?", scope.UserID)
		}
		selectExpr = `SUM(CASE WHEN c.id IS NOT NULL THEN 1 ELSE 0 END) AS accepted_count,
			0 AS withdrawn_count,
			MAX(c.accepted_at) AS latest_at`
	}

	var agg struct {
		Accepted  int64  `gorm:"column:accepted_count"`
		Withdrawn int64  `gorm:"column:withdrawn_count"`
		LatestAt  string `gorm:"column:latest_at"`
	}
	if err := q.Select(selectExpr).Scan(&agg).Error; err == nil {
		item.AcceptedCount = agg.Accepted
		item.WithdrawnCount = agg.Withdrawn
		item.LatestAt = parsePortraitFlexibleTime(agg.LatestAt)
	}
}

func fillPortraitExamAgreementScope(db *gorm.DB, scope PortraitScope, releaseID int64, item *PortraitAgreementScopeSummary) {
	if !db.Migrator().HasTable(entity.TableNameUserScript) || !db.Migrator().HasColumn(entity.TableNameUserScript, "agreement_release_id") {
		return
	}
	q := db.Session(&gorm.Session{NewDB: true}).Table(entity.TableNameUserScript).
		Where("agreement_release_id = ?", releaseID)
	if scope.UserID > 0 {
		q = q.Where("user_id = ?", scope.UserID)
	}
	var agg struct {
		Count    int64  `gorm:"column:cnt"`
		LatestAt string `gorm:"column:latest_at"`
	}
	if err := q.Select("COUNT(*) AS cnt, MAX(created_at) AS latest_at").Scan(&agg).Error; err == nil {
		item.AcceptedCount = agg.Count
		item.LatestAt = parsePortraitFlexibleTime(agg.LatestAt)
	}
}

// ---------------------------------------------------------------------------
// 4. 客户端诊断运行日志（client_run_logs）
// ---------------------------------------------------------------------------

func fillPortraitClientRunLogs(db *gorm.DB, scope PortraitScope, portrait *UserPortrait) error {
	if !db.Migrator().HasTable(&entity.ClientRunLog{}) {
		return nil
	}
	out := &PortraitClientRunLogs{
		Modes:        make([]PortraitSourceSlice, 0, 3),
		Versions:     make([]PortraitSourceSlice, 0, 10),
		AuxDeviceSNs: make([]string, 0),
	}
	baseQ := func() *gorm.DB {
		q := db.Session(&gorm.Session{NewDB: true}).Model(&entity.ClientRunLog{})
		if scope.UserID > 0 {
			q = q.Where("user_id = ?", scope.UserID)
		}
		return q
	}
	inProgCond := "in_progress = 1"
	truncCond := "truncated = 1"
	if portraitDialect(db) == "postgres" {
		inProgCond = "in_progress = TRUE"
		truncCond = "truncated = TRUE"
	}
	var agg struct {
		Total        int64  `gorm:"column:total"`
		TotalBytes   int64  `gorm:"column:total_bytes"`
		TotalLines   int64  `gorm:"column:total_lines"`
		InProgress   int64  `gorm:"column:in_progress_count"`
		Truncated    int64  `gorm:"column:truncated_count"`
		LastReceived string `gorm:"column:last_received"`
	}
	if err := baseQ().Select(`COUNT(*) AS total,
		COALESCE(SUM(byte_count), 0) AS total_bytes,
		COALESCE(SUM(line_count), 0) AS total_lines,
		SUM(CASE WHEN ` + inProgCond + ` THEN 1 ELSE 0 END) AS in_progress_count,
		SUM(CASE WHEN ` + truncCond + ` THEN 1 ELSE 0 END) AS truncated_count,
		MAX(received_at) AS last_received`).Scan(&agg).Error; err != nil {
		return err
	}
	out.TotalCount = agg.Total
	out.TotalBytes = agg.TotalBytes
	out.TotalLines = agg.TotalLines
	out.InProgressCount = agg.InProgress
	out.TruncatedCount = agg.Truncated
	out.LastReceivedAt = parsePortraitFlexibleTime(agg.LastReceived)

	if agg.Total > 0 {
		var modeRows []struct {
			Source string
			Count  int64
		}
		if err := baseQ().Select("LOWER(TRIM(mode)) AS source, COUNT(*) AS count").
			Group("LOWER(TRIM(mode))").Order("count DESC, source ASC").Scan(&modeRows).Error; err != nil {
			return err
		}
		for _, r := range modeRows {
			label := portraitRunLogModeLabels[r.Source]
			if label == "" {
				label = r.Source
			}
			if label == "" {
				label = "未记录"
			}
			out.Modes = append(out.Modes, PortraitSourceSlice{Source: r.Source, Label: label, Count: r.Count})
		}

		var verRows []struct {
			Source string
			Count  int64
		}
		if err := baseQ().Select("TRIM(version) AS source, COUNT(*) AS count").
			Group("TRIM(version)").Order("count DESC, source ASC").Limit(10).Scan(&verRows).Error; err != nil {
			return err
		}
		for _, r := range verRows {
			label := r.Source
			if label == "" {
				label = "未记录"
			}
			out.Versions = append(out.Versions, PortraitSourceSlice{Source: r.Source, Label: label, Count: r.Count})
		}

		if db.Migrator().HasColumn("client_run_logs", "aux_device_sn") {
			var sns []string
			if err := baseQ().Distinct("aux_device_sn").
				Where("aux_device_sn IS NOT NULL AND aux_device_sn <> ''").
				Order("aux_device_sn ASC").Limit(20).Pluck("aux_device_sn", &sns).Error; err == nil {
				out.AuxDeviceSNs = sns
			}
		}
	}
	portrait.ClientRunLogs = out
	return nil
}

// ---------------------------------------------------------------------------
// 5. 邀请返佣与评价返现（referral_rebates + review_rebate_claims/awards/clawbacks）
// ---------------------------------------------------------------------------

func fillPortraitPromotions(db *gorm.DB, scope PortraitScope, portrait *UserPortrait) error {
	hasReferral := db.Migrator().HasTable(entity.TableNameReferralRebate)
	hasReviewClaim := db.Migrator().HasTable(entity.TableNameReviewRebateClaim)
	hasReviewAward := db.Migrator().HasTable(entity.TableNameReviewRebateAward)
	hasReviewClawback := db.Migrator().HasTable(entity.TableNameReviewRebateClawback)
	if !hasReferral && !hasReviewClaim && !hasReviewAward && !hasReviewClawback {
		return nil
	}
	out := &PortraitPromotions{
		ReferralStatuses: make([]PortraitStatusAmountSlice, 0, 3),
		ReviewStatuses:   make([]PortraitStatusAmountSlice, 0, 6),
	}

	if hasReferral {
		rq := db.Session(&gorm.Session{NewDB: true}).Table(entity.TableNameReferralRebate)
		if scope.UserID > 0 {
			rq = rq.Where("inviter_user_id = ?", scope.UserID)
		}
		var rows []struct {
			Status   string
			Count    int64
			Amount   float64
			Reversed float64
		}
		if err := rq.Select("LOWER(TRIM(status)) AS status, COUNT(*) AS count, COALESCE(SUM(amount), 0) AS amount, COALESCE(SUM(reversed_amount), 0) AS reversed").
			Group("LOWER(TRIM(status))").Order("count DESC, status ASC").Scan(&rows).Error; err != nil {
			return err
		}
		for _, r := range rows {
			label := portraitReferralStatusLabels[r.Status]
			if label == "" {
				label = r.Status
			}
			if label == "" {
				label = "未记录"
			}
			out.ReferralRebateTotal += r.Count
			if r.Status == entity.ReferralRebateStatusSettled {
				out.ReferralSettledAmount += r.Amount
			}
			out.ReferralReversedAmount += r.Reversed
			out.ReferralStatuses = append(out.ReferralStatuses, PortraitStatusAmountSlice{
				Status: r.Status, Label: label, Count: r.Count, Amount: r.Amount,
			})
		}
	}

	if hasReviewClaim {
		cq := db.Session(&gorm.Session{NewDB: true}).Table(entity.TableNameReviewRebateClaim)
		if scope.UserID > 0 {
			cq = cq.Where("user_id = ?", scope.UserID)
		}
		var rows []struct {
			Status string
			Count  int64
			Amount float64
		}
		if err := cq.Select("LOWER(TRIM(status)) AS status, COUNT(*) AS count, COALESCE(SUM(award_amount), 0) AS amount").
			Group("LOWER(TRIM(status))").Order("count DESC, status ASC").Scan(&rows).Error; err != nil {
			return err
		}
		for _, r := range rows {
			label := portraitReviewClaimStatusLabels[r.Status]
			if label == "" {
				label = r.Status
			}
			if label == "" {
				label = "未记录"
			}
			out.ReviewClaimTotal += r.Count
			out.ReviewStatuses = append(out.ReviewStatuses, PortraitStatusAmountSlice{
				Status: r.Status, Label: label, Count: r.Count, Amount: r.Amount,
			})
		}
	}

	if hasReviewAward {
		aq := db.Session(&gorm.Session{NewDB: true}).Table(entity.TableNameReviewRebateAward)
		if scope.UserID > 0 {
			aq = aq.Where("user_id = ?", scope.UserID)
		}
		var agg struct {
			Amount float64 `gorm:"column:amount"`
		}
		if err := aq.Select("COALESCE(SUM(amount), 0) AS amount").Scan(&agg).Error; err == nil {
			out.ReviewApprovedAmount = agg.Amount
		}
	}

	if hasReviewClawback {
		cbq := db.Session(&gorm.Session{NewDB: true}).Table(entity.TableNameReviewRebateClawback)
		if scope.UserID > 0 {
			cbq = cbq.Where("user_id = ?", scope.UserID)
		}
		var agg struct {
			Count  int64   `gorm:"column:cnt"`
			Amount float64 `gorm:"column:amount"`
		}
		if err := cbq.Select("COUNT(*) AS cnt, COALESCE(SUM(deducted_amount), 0) AS amount").Scan(&agg).Error; err == nil {
			out.ReviewClawbackCount = agg.Count
			out.ReviewClawbackAmount = agg.Amount
		}
	}

	portrait.Promotions = out
	return nil
}

// ---------------------------------------------------------------------------
// 6. 风控告警、近 30 天登录失败与黑名单核对
// ---------------------------------------------------------------------------

func fillPortraitSecurity(db *gorm.DB, scope PortraitScope, user *entity.User, portrait *UserPortrait) error {
	hasRisk := db.Migrator().HasTable(entity.TableNameRiskWarning)
	hasLoginFail := db.Migrator().HasTable(entity.TableNameLoginFailureEvent)
	hasBlacklist := db.Migrator().HasTable(entity.TableNameBlacklistEntry)
	if !hasRisk && !hasLoginFail && !hasBlacklist {
		return nil
	}
	out := &PortraitSecurity{
		RiskBySeverity:      make([]PortraitSourceSlice, 0, 3),
		RiskByRule:          make([]PortraitSourceSlice, 0, 8),
		RecentRiskWarnings:  make([]PortraitRiskWarningItem, 0, 10),
		LoginFailureReasons: make([]PortraitSourceSlice, 0, 6),
		BlacklistMatches:    make([]PortraitBlacklistMatch, 0),
	}

	if hasRisk {
		riskQ := func() *gorm.DB {
			q := db.Session(&gorm.Session{NewDB: true}).Model(&entity.RiskWarning{})
			if scope.UserID > 0 {
				q = q.Where("user_id = ?", scope.UserID)
			}
			return q
		}
		var sevRows []struct {
			Source string
			Count  int64
		}
		if err := riskQ().Select("LOWER(TRIM(severity)) AS source, COUNT(*) AS count").
			Group("LOWER(TRIM(severity))").Scan(&sevRows).Error; err != nil {
			return err
		}
		sevCounts := map[string]int64{}
		for _, r := range sevRows {
			sevCounts[r.Source] += r.Count
			out.RiskWarningTotal += r.Count
		}
		for _, sev := range []string{entity.RiskSeverityHigh, entity.RiskSeverityMedium, entity.RiskSeverityLow} {
			if c := sevCounts[sev]; c > 0 {
				out.RiskBySeverity = append(out.RiskBySeverity, PortraitSourceSlice{
					Source: sev, Label: portraitRiskSeverityLabels[sev], Count: c,
				})
				delete(sevCounts, sev)
			}
		}
		for sev, c := range sevCounts {
			if c > 0 {
				label := sev
				if label == "" {
					label = "未分级"
				}
				out.RiskBySeverity = append(out.RiskBySeverity, PortraitSourceSlice{Source: sev, Label: label, Count: c})
			}
		}

		if out.RiskWarningTotal > 0 {
			ruleNames := buildPortraitRiskRuleNames(db)
			var ruleRows []struct {
				Source string
				Count  int64
			}
			if err := riskQ().Select("rule_id AS source, COUNT(*) AS count").
				Group("rule_id").Order("count DESC, source ASC").Limit(15).Scan(&ruleRows).Error; err != nil {
				return err
			}
			for _, r := range ruleRows {
				label := ruleNames[r.Source]
				if label == "" {
					label = r.Source
				}
				out.RiskByRule = append(out.RiskByRule, PortraitSourceSlice{Source: r.Source, Label: label, Count: r.Count})
			}

			var recent []entity.RiskWarning
			if err := riskQ().Select("id, rule_id, severity, ip, notified, created_at").
				Order("id DESC").Limit(10).Find(&recent).Error; err != nil {
				return err
			}
			for _, w := range recent {
				out.RecentRiskWarnings = append(out.RecentRiskWarnings, PortraitRiskWarningItem{
					ID:        w.ID,
					RuleID:    w.RuleID,
					Severity:  w.Severity,
					IP:        w.IP,
					Notified:  w.Notified,
					CreatedAt: w.CreatedAt,
				})
			}
		}
	}

	if hasLoginFail {
		since := portrait.GeneratedAt.UTC().AddDate(0, 0, -30)
		lfQ := func() *gorm.DB {
			q := db.Session(&gorm.Session{NewDB: true}).Model(&entity.LoginFailureEvent{}).
				Where("created_at >= ?", since)
			if scope.UserID > 0 {
				q = q.Where("user_id = ?", scope.UserID)
			}
			return q
		}
		lockedCond := "locked = 1"
		if portraitDialect(db) == "postgres" {
			lockedCond = "locked = TRUE"
		}
		var lfAgg struct {
			Total  int64 `gorm:"column:total"`
			Locked int64 `gorm:"column:locked_count"`
		}
		if err := lfQ().Select("COUNT(*) AS total, SUM(CASE WHEN " + lockedCond + " THEN 1 ELSE 0 END) AS locked_count").
			Scan(&lfAgg).Error; err != nil {
			return err
		}
		out.LoginFailure30dCount = lfAgg.Total
		out.LoginLocked30dCount = lfAgg.Locked

		if lfAgg.Total > 0 {
			var reasonRows []struct {
				Source string
				Count  int64
			}
			if err := lfQ().Select("LOWER(TRIM(reason)) AS source, COUNT(*) AS count").
				Group("LOWER(TRIM(reason))").Order("count DESC, source ASC").Scan(&reasonRows).Error; err != nil {
				return err
			}
			for _, r := range reasonRows {
				label := portraitLoginFailureReasonLabels[r.Source]
				if label == "" {
					label = r.Source
				}
				if label == "" {
					label = "未记录"
				}
				out.LoginFailureReasons = append(out.LoginFailureReasons, PortraitSourceSlice{
					Source: r.Source, Label: label, Count: r.Count,
				})
			}
		}
	}

	if hasBlacklist {
		out.BlacklistEnabled = GetBlacklistEnabledWithDB(db)
		if scope.UserID > 0 && user != nil {
			out.BlacklistMatches = matchPortraitUserBlacklist(db, *user, portrait.GeneratedAt)
		}
	}

	portrait.Security = out
	return nil
}

func buildPortraitRiskRuleNames(db *gorm.DB) map[string]string {
	names := make(map[string]string, 24)
	for _, def := range entity.DefaultRiskRules() {
		names[def.RuleID] = def.Name
	}
	if db.Migrator().HasTable(entity.TableNameRiskRule) {
		var rows []struct {
			RuleID string
			Name   string
		}
		if err := db.Session(&gorm.Session{NewDB: true}).Table(entity.TableNameRiskRule).
			Select("rule_id, name").Find(&rows).Error; err == nil {
			for _, r := range rows {
				if strings.TrimSpace(r.Name) != "" {
					names[r.RuleID] = strings.TrimSpace(r.Name)
				}
			}
		}
	}
	return names
}

// matchPortraitUserBlacklist 按单用户当前的手机号、微信、登录 IP 与注册 IP 核对
// 当前启用且未过期的黑名单条目（无论黑名单总开关是否开启都展示匹配规则，同时回传
// blacklistEnabled 标志让管理员区分「已生效拦截」与「仅命中规则但总开关关闭」）。
func matchPortraitUserBlacklist(db *gorm.DB, user entity.User, now time.Time) []PortraitBlacklistMatch {
	matches := make([]PortraitBlacklistMatch, 0)
	var rows []entity.BlacklistEntry
	if err := db.Session(&gorm.Session{NewDB: true}).Where("enabled = ?", true).Find(&rows).Error; err != nil || len(rows) == 0 {
		return matches
	}
	snapshot := newBlacklistSnapshot(now, true)
	entryExpiry := make(map[int64]*time.Time, len(rows))
	for i := range rows {
		row := rows[i]
		if row.ExpiresAt != nil && !now.Before(*row.ExpiresAt) {
			continue
		}
		rule := &BlacklistRule{
			EntryID:     row.ID,
			Kind:        strings.ToLower(strings.TrimSpace(row.Kind)),
			Pattern:     row.Pattern,
			MatchType:   strings.ToLower(strings.TrimSpace(row.MatchType)),
			ValueMasked: row.ValueMasked,
			Reason:      row.Reason,
			ExpiresAt:   row.ExpiresAt,
		}
		if rule.ValueMasked == "" {
			rule.ValueMasked = MaskBlacklistValue(rule.Kind, rule.Pattern, rule.MatchType)
		}
		if snapshot.addRule(rule) {
			entryExpiry[row.ID] = row.ExpiresAt
		}
	}

	seen := map[int64]struct{}{}
	appendMatch := func(m BlacklistMatch, ok bool, sourceField string) {
		if !ok {
			return
		}
		if _, dup := seen[m.EntryID]; dup {
			return
		}
		seen[m.EntryID] = struct{}{}
		kindLabel := portraitBlacklistKindLabels[m.Kind]
		if kindLabel == "" {
			kindLabel = m.Kind
		}
		matches = append(matches, PortraitBlacklistMatch{
			EntryID:     m.EntryID,
			Kind:        m.Kind,
			KindLabel:   kindLabel,
			MatchType:   m.MatchType,
			ValueMasked: m.ValueMasked,
			Reason:      m.Reason,
			ExpiresAt:   entryExpiry[m.EntryID],
			SourceField: sourceField,
		})
	}

	if user.Phone != nil && strings.TrimSpace(*user.Phone) != "" {
		m, ok := snapshot.MatchPhone(*user.Phone)
		appendMatch(m, ok, "手机号")
	}
	if user.WechatID != nil && strings.TrimSpace(*user.WechatID) != "" {
		m, ok := snapshot.MatchWechat(*user.WechatID)
		appendMatch(m, ok, "微信标识")
	}
	if ip := strings.TrimSpace(user.LastLoginIP); ip != "" {
		m, ok := snapshot.MatchIP(ip)
		appendMatch(m, ok, "最近登录 IP")
	}
	if ip := strings.TrimSpace(user.RegisterIP); ip != "" && !strings.EqualFold(ip, strings.TrimSpace(user.LastLoginIP)) {
		m, ok := snapshot.MatchIP(ip)
		appendMatch(m, ok, "注册 IP")
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i].EntryID < matches[j].EntryID })
	return matches
}

// parsePortraitFlexibleTime 解析 SQL MAX(timestamp) 在 SQLite/MySQL/Postgres 下的字符串结果。
func parsePortraitFlexibleTime(raw string) *time.Time {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05Z07:00",
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05-07:00",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
	}
	for _, layout := range layouts {
		if parsed, err := time.Parse(layout, trimmed); err == nil {
			if parsed.Year() <= 1970 {
				return nil
			}
			utc := parsed.UTC()
			return &utc
		}
	}
	return nil
}
