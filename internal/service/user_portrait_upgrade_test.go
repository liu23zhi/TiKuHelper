package service

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
)

func TestPortraitDualSourceBanAndArchivedConsistency(t *testing.T) {
	db := newPortraitTestDB(t)
	if err := db.AutoMigrate(&entity.UserBan{}); err != nil {
		t.Fatalf("migrate user_bans: %v", err)
	}
	for _, ddl := range []string{
		"ALTER TABLE users ADD COLUMN archived_reason varchar(32) NOT NULL DEFAULT ''",
		"ALTER TABLE users ADD COLUMN archived_at datetime",
		"ALTER TABLE users ADD COLUMN archived_by_user_id integer NOT NULL DEFAULT 0",
	} {
		_ = db.Exec(ddl).Error
	}

	now := time.Now().UTC()
	future := now.Add(24 * time.Hour)
	past := now.Add(-24 * time.Hour)

	admin := portraitSeedUser(t, db, 9001, "ban-admin")
	_ = db.Model(&entity.User{}).Where("id = ?", admin.ID).Update("role", "admin").Error

	// 1) enabled + no ban -> enabled
	uNormal := portraitSeedUser(t, db, 9010, "u-normal")
	// 2) enabled + active user_ban -> effective banned
	uEnabledBanned := portraitSeedUser(t, db, 9011, "u-enabled-banned")
	if err := db.Create(&entity.UserBan{UserID: uEnabledBanned.ID, Reason: "异常脚本", BannedAt: now.Add(-time.Hour), ExpiresAt: &future, BannedBy: admin.ID}).Error; err != nil {
		t.Fatal(err)
	}
	// 3) disabled + no ban -> disabled, banned=false
	uDisabled := portraitSeedUser(t, db, 9012, "u-disabled")
	_ = db.Model(&entity.User{}).Where("id = ?", uDisabled.ID).Update("status", "disabled").Error
	// 4) disabled + active migrated ban -> effectiveStatus=disabled, banned=true
	uDisabledBanned := portraitSeedUser(t, db, 9013, "u-disabled-banned")
	_ = db.Model(&entity.User{}).Where("id = ?", uDisabledBanned.ID).Update("status", "disabled").Error
	if err := db.Create(&entity.UserBan{UserID: uDisabledBanned.ID, Reason: LegacyDisabledBanMigrationReason, BannedAt: now.Add(-2 * time.Hour), ExpiresAt: nil, BannedBy: 0}).Error; err != nil {
		t.Fatal(err)
	}
	// 5) banned + ONLY expired user_ban -> effectiveStatus=enabled, banned=false
	uExpiredBan := portraitSeedUser(t, db, 9014, "u-expired-ban")
	_ = db.Model(&entity.User{}).Where("id = ?", uExpiredBan.ID).Update("status", "banned").Error
	if err := db.Create(&entity.UserBan{UserID: uExpiredBan.ID, Reason: "临时封禁已到期", BannedAt: now.Add(-48 * time.Hour), ExpiresAt: &past, BannedBy: admin.ID}).Error; err != nil {
		t.Fatal(err)
	}
	// 6) legacy banned (no user_bans row) -> effectiveStatus=banned, banned=true, banSource=legacy_status
	uLegacyBanned := portraitSeedUser(t, db, 9015, "u-legacy-banned")
	_ = db.Model(&entity.User{}).Where("id = ?", uLegacyBanned.ID).Update("status", "banned").Error
	// 7) closure_pending -> effectiveStatus=closure_pending, banned=false
	uClosure := portraitSeedUser(t, db, 9016, "u-closure")
	_ = db.Model(&entity.User{}).Where("id = ?", uClosure.ID).Update("status", "closure_pending").Error
	// 8) archived legacy banned user -> excluded from overall, preserved on single user
	uArchived := portraitSeedUser(t, db, 9017, "u-archived")
	_ = db.Model(&entity.User{}).Where("id = ?", uArchived.ID).Updates(map[string]any{
		"status":              "banned",
		"deleted_at":          now,
		"archived_at":         now,
		"archived_reason":     entity.UserArchivedReasonAdminDelete,
		"archived_by_user_id": admin.ID,
	}).Error

	// Verify single-user assertions across all states.
	check := func(id int32, wantEff string, wantBanned bool, wantSource string) UserPortrait {
		t.Helper()
		p, err := BuildUserPortraitWithDB(db, PortraitScope{UserID: id})
		if err != nil {
			t.Fatalf("user %d portrait error: %v", id, err)
		}
		if p.Base == nil {
			t.Fatalf("user %d missing base", id)
		}
		if p.Base.EffectiveStatus != wantEff || p.Base.Banned != wantBanned || p.Base.BanSource != wantSource {
			t.Fatalf("user %d got eff=%q banned=%v source=%q, want eff=%q banned=%v source=%q",
				id, p.Base.EffectiveStatus, p.Base.Banned, p.Base.BanSource, wantEff, wantBanned, wantSource)
		}
		return p
	}

	check(uNormal.ID, "enabled", false, UserBanSourceNone)
	pEB := check(uEnabledBanned.ID, "banned", true, UserBanSourceActiveRecord)
	if pEB.Base.ActiveBan == nil || pEB.Base.ActiveBan.Reason != "异常脚本" || pEB.Base.ActiveBan.BannedByUsername != "ban-admin" {
		t.Fatalf("active ban metadata wrong: %+v", pEB.Base.ActiveBan)
	}
	check(uDisabled.ID, "disabled", false, UserBanSourceNone)
	pDB := check(uDisabledBanned.ID, "disabled", true, UserBanSourceActiveRecord)
	if pDB.Base.ActiveBan == nil || pDB.Base.ActiveBan.ExpiresAt != nil {
		t.Fatalf("disabled+banned must preserve permanent active ban: %+v", pDB.Base.ActiveBan)
	}
	pExp := check(uExpiredBan.ID, "enabled", false, UserBanSourceNone)
	if pExp.Base.BanHistoryCount != 1 || len(pExp.Base.RecentBans) != 1 || pExp.Base.RecentBans[0].Active {
		t.Fatalf("expired ban history mismatch: count=%d recent=%+v", pExp.Base.BanHistoryCount, pExp.Base.RecentBans)
	}
	pLegacy := check(uLegacyBanned.ID, "banned", true, UserBanSourceLegacyStatus)
	if pLegacy.Base.ActiveBan != nil {
		t.Fatalf("legacy ban should not fabricate activeBan: %+v", pLegacy.Base.ActiveBan)
	}
	check(uClosure.ID, "closure_pending", false, UserBanSourceNone)

	pArch := check(uArchived.ID, "banned", true, UserBanSourceLegacyStatus)
	if !pArch.Base.Archived || pArch.Base.ArchivedReason != entity.UserArchivedReasonAdminDelete || pArch.Base.ArchivedByUsername != "ban-admin" {
		t.Fatalf("archived metadata mismatch: %+v", pArch.Base)
	}
	if len(pArch.UserStatuses) != 1 || pArch.UserStatuses[0].Source != "banned" || pArch.UserStatuses[0].Label != "已封禁" {
		t.Fatalf("archived single-user UserStatuses must not be empty: %+v", pArch.UserStatuses)
	}
	if len(pArch.UserRoles) != 1 {
		t.Fatalf("archived single-user UserRoles must not be empty: %+v", pArch.UserRoles)
	}

	// Verify overall UserStatuses uses effective status + Chinese labels + excludes archived user.
	overall, err := BuildUserPortraitWithDB(db, PortraitScope{})
	if err != nil {
		t.Fatalf("overall portrait error: %v", err)
	}
	byStatus := map[string]PortraitSourceSlice{}
	var statusSum int64
	for _, s := range overall.UserStatuses {
		byStatus[s.Source] = s
		statusSum += s.Count
	}
	// Live users (8 total): admin(enabled), uNormal(enabled), uExpiredBan(enabled) = 3;
	// uDisabled(disabled), uDisabledBanned(disabled) = 2;
	// uEnabledBanned(banned), uLegacyBanned(banned) = 2;
	// uClosure(closure_pending) = 1. (uArchived excluded!)
	if statusSum != 8 {
		t.Fatalf("overall UserStatuses must exclude archived user: sum=%d slices=%+v", statusSum, overall.UserStatuses)
	}
	wantMap := map[string]struct {
		label string
		count int64
	}{
		"enabled":         {"正常", 3},
		"disabled":        {"已禁用", 2},
		"banned":          {"已封禁", 2},
		"closure_pending": {"注销冷静期", 1},
	}
	for k, w := range wantMap {
		got, ok := byStatus[k]
		if !ok || got.Label != w.label || got.Count != w.count {
			t.Fatalf("status %q got %+v, want label=%q count=%d", k, got, w.label, w.count)
		}
	}
}

func TestPortraitBillingTotalsIncludesReviewRebateClawbackAndMonthlyAllTime(t *testing.T) {
	db := newPortraitTestDB(t)
	u1 := portraitSeedUser(t, db, 9110, "monthly-u1")
	u2 := portraitSeedUser(t, db, 9111, "monthly-u2")

	// Cross-month & >30d records (UTC timestamps normalized to Beijing time).
	// 2026-08-31 17:00 UTC == 2026-09-01 01:00 Beijing -> month 2026-09!
	oldCrossMonth := time.Date(2026, 8, 31, 17, 0, 0, 0, time.UTC)
	recent := time.Now().UTC().Add(-2 * time.Hour)

	portraitSeedBilling(t, db, entity.BillingRecord{UserID: u1.ID, Type: normalSearchBillingRecordType, Amount: 1.5, CreatedAt: oldCrossMonth})
	portraitSeedBilling(t, db, entity.BillingRecord{UserID: u1.ID, Type: ReviewRebateClawbackBillingType, Amount: 0.8, CreatedAt: recent})
	portraitSeedBilling(t, db, entity.BillingRecord{UserID: u2.ID, Type: rechargeBillingRecordType, Amount: 20, CreatedAt: recent})

	overall, err := BuildUserPortraitWithDB(db, PortraitScope{})
	if err != nil {
		t.Fatal(err)
	}
	p1, err := BuildUserPortraitWithDB(db, PortraitScope{UserID: u1.ID})
	if err != nil {
		t.Fatal(err)
	}
	p2, err := BuildUserPortraitWithDB(db, PortraitScope{UserID: u2.ID})
	if err != nil {
		t.Fatal(err)
	}

	// ConsumptionCount MUST include review_rebate_clawback (2 expense records for u1, 0 for u2).
	if p1.Totals.ConsumptionCount == nil || *p1.Totals.ConsumptionCount != 2 {
		t.Fatalf("u1 consumptionCount must include review_rebate_clawback: got %s", portraitInt(p1.Totals.ConsumptionCount))
	}
	if overall.Totals.ConsumptionCount == nil || *overall.Totals.ConsumptionCount != 2 {
		t.Fatalf("overall consumptionCount got %s, want 2", portraitInt(overall.Totals.ConsumptionCount))
	}
	if overall.Totals.IncomeCount == nil || *overall.Totals.IncomeCount != 1 || overall.Totals.IncomeAmount == nil || *overall.Totals.IncomeAmount != 20 {
		t.Fatalf("income totals mismatch: count=%s amount=%s", portraitInt(overall.Totals.IncomeCount), portraitFloat(overall.Totals.IncomeAmount))
	}
	if overall.Totals.ExpenseAmount == nil || *overall.Totals.ExpenseAmount != 2.3 {
		t.Fatalf("expense amount mismatch: got %s, want 2.3", portraitFloat(overall.Totals.ExpenseAmount))
	}

	// Monthly must contain all historical months (including 2026-09 even when >30 days ago) and conserve across users.
	monthCounts := map[string]int64{}
	for _, m := range overall.Monthly {
		monthCounts[m.Date] = m.Count
	}
	if monthCounts["2026-09"] != 1 {
		t.Fatalf("expected 2026-09 monthly bucket (Beijing timezone conversion from 2026-08-31 17:00 UTC), got %+v", overall.Monthly)
	}
	sumMonthly := map[string]int64{}
	for _, p := range []UserPortrait{p1, p2} {
		for _, m := range p.Monthly {
			sumMonthly[m.Date] += m.Count
		}
	}
	if fmt.Sprint(monthCounts) != fmt.Sprint(sumMonthly) {
		t.Fatalf("monthly conservation broken: overall=%v sum=%v", monthCounts, sumMonthly)
	}
}

func TestPortraitInventoryLabelsAndNewInsights(t *testing.T) {
	db := newPortraitTestDB(t)
	if err := db.AutoMigrate(&entity.RechargeOrder{}, &entity.TicketRefund{}, &entity.AccessToken{}); err != nil {
		t.Fatal(err)
	}
	u := portraitSeedUser(t, db, 9120, "inv-user")
	_ = db.Create(&entity.RechargeOrder{UserID: u.ID, OrderNo: "ord-cb", PaymentProvider: "epay", Amount: 10, Status: "awaiting_callback"}).Error
	_ = db.Create(&entity.TicketRefund{UserID: u.ID, Kind: entity.TicketRefundKindOriginal, Status: entity.TicketRefundStatusUnknown, RequestedCents: 100, RefundNo: "ref-unk"}).Error
	_ = db.Create(&entity.Ticket{UserID: u.ID, UserName: u.Username, Subject: "退款", Status: entity.TicketStatusOpen, Category: entity.TicketCategoryRefund, LastMessageAt: time.Now()}).Error
	_ = db.Create(&entity.AccessToken{UserID: u.ID, ScriptID: 0, Name: "user-tok", TokenHash: strings.Repeat("a", 64), TokenPrefix: "tk_a", Status: "enabled"}).Error
	_ = db.Create(&entity.AccessToken{UserID: u.ID, ScriptID: 77, Name: "script-tok", TokenHash: strings.Repeat("b", 64), TokenPrefix: "tk_b", Status: "enabled"}).Error

	p, err := BuildUserPortraitWithDB(db, PortraitScope{UserID: u.ID})
	if err != nil {
		t.Fatal(err)
	}
	byKey := map[string]PortraitInsight{}
	for _, ins := range p.Insights {
		byKey[ins.Key] = ins
	}
	if got := byKey["recharges"]; len(got.Items) != 1 || got.Items[0].Label != "等待回调" {
		t.Fatalf("recharges awaiting_callback label mismatch: %+v", got)
	}
	if got := byKey["refunds"]; len(got.Items) != 1 || got.Items[0].Label != "待确认" {
		t.Fatalf("refunds unknown label mismatch: %+v", got)
	}
	if got := byKey["ticketCategories"]; len(got.Items) != 1 || got.Items[0].Label != "退款申请" {
		t.Fatalf("ticketCategories mismatch: %+v", got)
	}
	if got := byKey["accessTokenKinds"]; got.Total != 2 || len(got.Items) != 2 {
		t.Fatalf("accessTokenKinds mismatch: %+v", got)
	}
}

func TestPortraitAllDomainsAndOverallEqualsUsers(t *testing.T) {
	db := newPortraitTestDB(t)
	if err := db.AutoMigrate(
		&entity.UserBan{},
		&entity.UserLevel{},
		&entity.AccountDeviceBinding{},
		&entity.UserDeviceBlock{},
		&entity.UserBindingRecord{},
		&entity.AuxDevice{},
		&entity.AuxDeviceUsageLog{},
		&entity.UserScript{},
		&entity.ScriptRunSession{},
		&entity.ScriptEscrow{},
		&entity.ScriptActivationEntitlement{},
		&entity.AgreementHead{},
		&entity.AgreementRelease{},
		&entity.AgreementWebConsent{},
		&entity.AgreementDevice{},
		&entity.AgreementConsent{},
		&entity.AgreementDecision{},
		&entity.AgreementUse{},
		&entity.ClientRunLog{},
		&entity.ReferralInvite{},
		&entity.ReferralRebate{},
		&entity.ReviewRebateClaim{},
		&entity.ReviewRebateAward{},
		&entity.ReviewRebateClawback{},
		&entity.RiskWarning{},
		&entity.LoginFailureEvent{},
		&entity.BlacklistEntry{},
		&entity.SystemSetting{},
	); err != nil {
		t.Fatalf("migrate domain tables: %v", err)
	}
	_ = db.Exec("ALTER TABLE users ADD COLUMN level_id integer NOT NULL DEFAULT 0").Error

	now := time.Now().UTC()
	phoneA := "13800138001"
	wxA := "wx_openid_1234567890"
	uA := entity.User{
		ID: 9201, Username: "domain-a", Password: "x", Role: "user", Status: "enabled",
		Balance: 12.5, GiftBalance: 3.5, Phone: &phoneA, WechatID: &wxA,
		RegisterIP: "203.0.113.10", LastLoginIP: "198.51.100.20", RegisterSource: "public",
	}
	uB := entity.User{
		ID: 9202, Username: "domain-b", Password: "x", Role: "user", Status: "enabled",
		InvitedByUserID: uA.ID, RegisterSource: "public",
	}
	if err := db.Create(&uA).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&uB).Error; err != nil {
		t.Fatal(err)
	}

	// Level, escrow, device block, binding record, invite code
	lvl := entity.UserLevel{Name: "进阶会员", Rank: 2, DeviceLimit: 5, Enabled: true}
	_ = db.Create(&lvl).Error
	_ = db.Model(&entity.User{}).Where("id = ?", uA.ID).Update("level_id", lvl.ID).Error
	_ = db.Create(&entity.ScriptEscrow{ScriptID: 501, UserID: uA.ID, AvailableMicros: 2500000}).Error
	_ = db.Create(&entity.UserDeviceBlock{UserID: uA.ID, DeviceID: "blk-1", Reason: "test"}).Error
	_ = db.Create(&entity.UserBindingRecord{UserID: uA.ID, Kind: entity.BindingKindPhone, Value: phoneA, ValueHash: strings.Repeat("1", 64), State: entity.BindingStateActive}).Error
	_ = db.Create(&entity.ReferralInvite{UserID: uA.ID, Code: "INV9201"}).Error

	// Batch IP segments (narrower overrides broader)
	b1, _ := ipv4ToUint32("203.0.113.0")
	e1, _ := ipv4ToUint32("203.0.113.255")
	b2, _ := ipv4ToUint32("203.0.113.10")
	e2, _ := ipv4ToUint32("203.0.113.10")
	b3, _ := ipv4ToUint32("198.51.100.0")
	e3, _ := ipv4ToUint32("198.51.100.255")
	_ = db.Create(&entity.IPSegment{BeginIP: b1, EndIP: e1, BeginText: "203.0.113.0", EndText: "203.0.113.255", SampleIP: "203.0.113.1", Region: "广域", FetchedAt: now}).Error
	_ = db.Create(&entity.IPSegment{BeginIP: b2, EndIP: e2, BeginText: "203.0.113.10", EndText: "203.0.113.10", SampleIP: "203.0.113.10", Region: "精确上海", FetchedAt: now}).Error
	_ = db.Create(&entity.IPSegment{BeginIP: b3, EndIP: e3, BeginText: "198.51.100.0", EndText: "198.51.100.255", SampleIP: "198.51.100.20", Region: "北京", FetchedAt: now}).Error

	// Aux devices & usage
	flashAt := now.Add(-time.Hour)
	_ = db.Create(&entity.AuxDevice{SN: "AABBCCDD", Status: entity.AuxDeviceStatusWhitelist, Label: "测试棒", LastFlashAt: &flashAt, LastFlashUserID: &uA.ID}).Error
	_ = db.Create(&entity.AuxDevice{SN: "11223344", Status: entity.AuxDeviceStatusBlacklist, Label: "黑名单棒"}).Error
	_ = db.Create(&entity.AuxDeviceUsageLog{SN: "AABBCCDD", UserID: uA.ID, ScriptID: 501, DetectedAt: now.Add(-10 * time.Minute)}).Error
	_ = db.Create(&entity.AuxDeviceUsageLog{SN: "11223344", UserID: uB.ID, ScriptID: 502, DetectedAt: now.Add(-5 * time.Minute)}).Error

	// Agreements (all 4 v1.0 scopes)
	seedAgreementHead := func(scope string, releaseID int64) {
		_ = db.Create(&entity.AgreementRelease{ID: releaseID, Scope: scope, DraftID: releaseID, Revision: 1, Version: "v1.0", Summary: "s", Body: "b-" + scope, PublishedAt: now}).Error
		_ = db.Create(&entity.AgreementHead{ID: AgreementHeadID(scope), Scope: scope, ReleaseID: releaseID}).Error
	}
	seedAgreementHead(AgreementWebUI, 101)
	seedAgreementHead(ClientKindExtension, 102)
	seedAgreementHead(AgreementNativeBrowser, 103)
	seedAgreementHead(ClientKindExamClient, 104)
	_ = db.Create(&entity.AgreementWebConsent{ReleaseID: 101, Subject: "a:9201", UserID: &uA.ID, ContentHash: strings.Repeat("c", 64), AcceptedAt: now}).Error
	_ = db.Create(&entity.AgreementDevice{ID: "dev-ext-1", SecretHash: strings.Repeat("d", 64), UserID: &uA.ID, ClientKind: ClientKindExtension}).Error
	_ = db.Create(&entity.AgreementConsent{ReleaseID: 102, DeviceID: "dev-ext-1", UserID: &uA.ID, Version: "v1.0", ClientKind: ClientKindExtension, AcceptedAt: now, IP: "127.0.0.1"}).Error
	_ = db.Create(&entity.AgreementDevice{ID: "dev-nat-1", SecretHash: strings.Repeat("e", 64), UserID: &uA.ID, ClientKind: AgreementNativeBrowser}).Error
	_ = db.Create(&entity.AgreementConsent{ReleaseID: 103, DeviceID: "dev-nat-1", UserID: &uA.ID, Version: "v1.0", ClientKind: AgreementNativeBrowser, AcceptedAt: now.Add(-time.Hour), IP: "127.0.0.1"}).Error
	_ = db.Create(&entity.AgreementDecision{ReleaseID: 103, DeviceID: "dev-nat-1", Epoch: 1, RequestID: "req-1", Action: "accept", UserID: &uA.ID, ClientKind: AgreementNativeBrowser, DecidedAt: now.Add(-time.Hour)}).Error
	_ = db.Create(&entity.AgreementDecision{ReleaseID: 103, DeviceID: "dev-nat-1", Epoch: 2, RequestID: "req-2", Action: "withdraw", UserID: &uA.ID, ClientKind: AgreementNativeBrowser, DecidedAt: now}).Error

	// Scripts, sessions (active lease + remote destruct), entitlements
	examRelID := int64(104)
	shortKey := strings.Repeat("f", 64)
	_ = db.Create(&entity.UserScript{ID: 501, UserID: uA.ID, VersionID: 1, Name: "s1", Instruction: "i", Parameters: "{}", Enabled: true, BillingMode: entity.ScriptBillingModeEscrow, ShortCode: "SC50100000000001", ShortEntryAddressKey: &shortKey, AgreementReleaseID: &examRelID}).Error
	_ = db.Create(&entity.UserScript{ID: 502, UserID: uB.ID, VersionID: 1, Name: "s2", Instruction: "i", Parameters: "{}", Enabled: false, BillingMode: entity.ScriptBillingModeActivation, ShortCode: "SC50200000000002"}).Error
	leaseSlot := int32(501)
	destructAt := now.Add(-3 * time.Minute)
	_ = db.Create(&entity.ScriptRunSession{ScriptID: 501, UserID: uA.ID, AccessTokenID: 1, TokenHash: strings.Repeat("1", 64), IdentityHash: strings.Repeat("2", 64), LeaseSlot: &leaseSlot, AuxDeviceSN: "AABBCCDD", ActivatedAt: now.Add(-time.Minute), ExpiresAt: now.Add(time.Hour)}).Error
	_ = db.Create(&entity.ScriptRunSession{ScriptID: 501, UserID: uA.ID, AccessTokenID: 1, TokenHash: strings.Repeat("3", 64), IdentityHash: strings.Repeat("4", 64), ActivatedAt: now.Add(-time.Hour), ExpiresAt: now.Add(time.Hour), RevokedAt: &destructAt, RevokedReason: entity.ScriptRevokeReasonRemoteDestruct, DestroyRequestedAt: &destructAt}).Error
	_ = db.Create(&entity.ScriptRunSession{ScriptID: 502, UserID: uB.ID, AccessTokenID: 2, TokenHash: strings.Repeat("5", 64), IdentityHash: strings.Repeat("6", 64), ActivatedAt: now.Add(-time.Hour), ExpiresAt: now.Add(time.Hour), RevokedAt: &destructAt, RevokedReason: entity.ScriptRevokeReasonHeartbeatTimeout}).Error
	scriptID501 := int32(501)
	_ = db.Create(&entity.ScriptActivationEntitlement{UserID: uA.ID, PurchaseKeyHash: strings.Repeat("7", 64), PurchaseNonce: "n1", CodeHash: strings.Repeat("8", 64), PurchasePrice: 10, ScriptID: &scriptID501, RunConsumedAt: &now}).Error

	// ClientRunLogs
	_ = db.Create(&entity.ClientRunLog{UserID: uA.ID, Mode: ClientKindExamClient, LaunchID: "l1", DeviceKey: "dk1", AuxDeviceSN: "AABBCCDD", Version: "2.3.1", Text: "log", ContentHash: strings.Repeat("9", 64), ByteCount: 2048, LineCount: 40, InProgress: true, StartedAt: now, ReceivedAt: now}).Error
	_ = db.Create(&entity.ClientRunLog{UserID: uB.ID, Mode: AgreementNativeBrowser, LaunchID: "l2", DeviceKey: "dk2", Version: "2.3.1", Text: "log2", ContentHash: strings.Repeat("a", 64), ByteCount: 1024, LineCount: 15, Truncated: true, StartedAt: now, ReceivedAt: now}).Error

	// Promotions (referral + review rebate)
	_ = db.Create(&entity.ReferralRebate{Source: entity.ReferralRebateSourceManual, InviterUserID: uA.ID, InvitedUserID: uB.ID, Amount: 5.5, ReversedAmount: 1.0, Status: entity.ReferralRebateStatusSettled}).Error
	_ = db.Create(&entity.ReviewRebateClaim{ProgramID: 1, UserID: uA.ID, Source: entity.ReviewRebateSourceEdge, CanonicalClaimID: "cc-1", Status: entity.ReviewRebateStatusApproved, AwardAmount: 1.68}).Error
	_ = db.Create(&entity.ReviewRebateAward{ClaimID: 1, UserID: uA.ID, Source: entity.ReviewRebateSourceEdge, Amount: 1.68}).Error
	_ = db.Create(&entity.ReviewRebateClawback{ClaimID: 1, AwardID: 1, VerificationID: 1, UserID: uA.ID, AdminID: 1, RequestedAmount: 1.68, DeductedAmount: 0.68}).Error

	// Security (risk_warnings + login_failure_events + blacklist_entries)
	_ = db.Create(&entity.RiskWarning{RuleID: entity.RiskRuleIDDebtUser, SubjectKey: "user:9201", Severity: entity.RiskSeverityHigh, UserID: &uA.ID, IP: "198.51.100.20", CreatedAt: now}).Error
	_ = db.Create(&entity.RiskWarning{RuleID: entity.RiskRuleIDTicketFlood, SubjectKey: "user:9202", Severity: entity.RiskSeverityMedium, UserID: &uB.ID, CreatedAt: now}).Error
	_ = db.Create(&entity.LoginFailureEvent{UserID: uA.ID, ClientIP: "198.51.100.20", Username: uA.Username, Scene: entity.LoginFailureScenePassword, Reason: entity.LoginFailureReasonBadPassword, Locked: true, CreatedAt: now.Add(-time.Hour)}).Error
	_ = db.Create(&entity.LoginFailureEvent{UserID: uA.ID, ClientIP: "198.51.100.20", Username: uA.Username, Scene: entity.LoginFailureScenePassword, Reason: entity.LoginFailureReasonBadPassword, Locked: false, CreatedAt: now.AddDate(0, 0, -45)}).Error // outside 30d window
	normPhone, err := NormalizeBlacklistValue(BlacklistKindPhone, phoneA, "")
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Create(&entity.BlacklistEntry{Kind: normPhone.Kind, Pattern: normPhone.Pattern, ValueHash: normPhone.ValueHash, ValueMasked: normPhone.ValueMasked, MatchType: normPhone.MatchType, Reason: "疑似刷单手机号", Enabled: true}).Error

	pA, err := BuildUserPortraitWithDB(db, PortraitScope{UserID: uA.ID})
	if err != nil {
		t.Fatal(err)
	}
	pB, err := BuildUserPortraitWithDB(db, PortraitScope{UserID: uB.ID})
	if err != nil {
		t.Fatal(err)
	}
	overall, err := BuildUserPortraitWithDB(db, PortraitScope{})
	if err != nil {
		t.Fatal(err)
	}

	// Base enrichment + narrowest IP segment batch lookup + privacy masking
	if pA.Base.LevelName != "进阶会员" || pA.Base.LevelRank != 2 || pA.Base.DeviceLimit != 5 ||
		pA.Base.TotalBalance != 16 || pA.Base.ScriptEscrowBalance != "2.500000" ||
		pA.Base.UserBlockedDeviceCount != 1 || pA.Base.InviteCode != "INV9201" || pA.Base.InvitedCount != 1 ||
		pA.Base.RegisterRegion != "精确上海" || pA.Base.LastLoginRegion != "北京" {
		t.Fatalf("uA enriched base mismatch: %+v", pA.Base)
	}
	encodedA := portraitJSON(t, pA)
	if strings.Contains(encodedA, phoneA) || strings.Contains(encodedA, wxA) {
		t.Fatalf("portrait JSON must mask raw phone/wechat: %s", encodedA)
	}
	if pA.Base.BindingStats == nil || pA.Base.BindingStats.Active != 1 {
		t.Fatalf("bindingStats mismatch: %+v", pA.Base.BindingStats)
	}

	// Aux devices isolation & overall
	if pA.AuxDevices == nil || pA.AuxDevices.UsageLogCount != 1 || len(pA.AuxDevices.RecentDevices) != 1 || pA.AuxDevices.RecentDevices[0].SN != "AABBCCDD" || !pA.AuxDevices.RecentDevices[0].FlashedByUser {
		t.Fatalf("uA auxDevices mismatch: %+v", pA.AuxDevices)
	}
	if overall.AuxDevices == nil || overall.AuxDevices.DeviceTotal != 2 || overall.AuxDevices.UsageLogCount != 2 {
		t.Fatalf("overall auxDevices mismatch: %+v", overall.AuxDevices)
	}

	// Scripts & sessions conservation
	if pA.ScriptSummary == nil || pA.ScriptSummary.ActiveLeaseCount != 1 || pA.ScriptSummary.RemoteDestructCount != 1 || pA.ScriptSummary.ShortEntryEnabled != 1 || pA.ScriptSummary.EntitlementConsumed != 1 {
		t.Fatalf("uA scriptSummary mismatch: %+v", pA.ScriptSummary)
	}
	if overall.ScriptSummary.SessionTotal != pA.ScriptSummary.SessionTotal+pB.ScriptSummary.SessionTotal {
		t.Fatalf("session conservation broken: overall=%d a=%d b=%d", overall.ScriptSummary.SessionTotal, pA.ScriptSummary.SessionTotal, pB.ScriptSummary.SessionTotal)
	}

	// 4 v1.0 Agreements matrix
	if pA.Agreements == nil || len(pA.Agreements.Scopes) != 4 {
		t.Fatalf("expected 4 agreement scopes: %+v", pA.Agreements)
	}
	agrByScope := map[string]PortraitAgreementScopeSummary{}
	for _, s := range pA.Agreements.Scopes {
		agrByScope[s.Scope] = s
	}
	if agrByScope[AgreementWebUI].Status != "accepted" ||
		agrByScope[ClientKindExtension].Status != "accepted" ||
		agrByScope[AgreementNativeBrowser].Status != "withdrawn" ||
		agrByScope[ClientKindExamClient].Status != "accepted" {
		t.Fatalf("uA agreement statuses wrong: %+v", agrByScope)
	}

	// Client run logs conservation
	if pA.ClientRunLogs == nil || pA.ClientRunLogs.TotalCount != 1 || pA.ClientRunLogs.InProgressCount != 1 || len(pA.ClientRunLogs.AuxDeviceSNs) != 1 {
		t.Fatalf("uA clientRunLogs mismatch: %+v", pA.ClientRunLogs)
	}
	if overall.ClientRunLogs.TotalBytes != pA.ClientRunLogs.TotalBytes+pB.ClientRunLogs.TotalBytes {
		t.Fatalf("clientRunLogs byte conservation broken")
	}

	// Promotions
	if pA.Promotions == nil || pA.Promotions.ReferralSettledAmount != 5.5 || pA.Promotions.ReferralReversedAmount != 1.0 || pA.Promotions.ReviewApprovedAmount != 1.68 || pA.Promotions.ReviewClawbackAmount != 0.68 {
		t.Fatalf("uA promotions mismatch: %+v", pA.Promotions)
	}

	// Security: risk + 30d login failure window + blacklist match (even when global switch false)
	if pA.Security == nil || pA.Security.RiskWarningTotal != 1 || pA.Security.LoginFailure30dCount != 1 || pA.Security.LoginLocked30dCount != 1 || pA.Security.BlacklistEnabled {
		t.Fatalf("uA security mismatch: %+v", pA.Security)
	}
	if len(pA.Security.BlacklistMatches) != 1 || pA.Security.BlacklistMatches[0].Kind != BlacklistKindPhone || pA.Security.BlacklistMatches[0].Reason != "疑似刷单手机号" {
		t.Fatalf("uA blacklist matches mismatch: %+v", pA.Security.BlacklistMatches)
	}
	if len(pB.Security.BlacklistMatches) != 0 || len(overall.Security.BlacklistMatches) != 0 {
		t.Fatalf("blacklist match leaked to other user or overall")
	}
	if overall.Security.RiskWarningTotal != pA.Security.RiskWarningTotal+pB.Security.RiskWarningTotal {
		t.Fatalf("risk warning conservation broken")
	}
}
