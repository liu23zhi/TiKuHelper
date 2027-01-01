package service

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

// 远程自毁（2026-12-06）钉子：指令的写入语义、带内通道与权限口径。
//
// 这三件事分别对应三个「实现坏了会静默」的接缝：
//  1. 撤销写四列 —— 漏任何一列都会让「销毁」退化成「普通失效」；
//  2. 撤销后的心跳应答必须带回 destroy=true —— 这是指令唯一的送达通道；
//  3. admin_revoked 不允许触发自删 —— 撤销原因就是数据分界。
func TestScriptRemoteDestructRevokesAndDirectsClient(t *testing.T) {
	db, item, owner, _ := newScriptLeaseFixtureForDestruct(t)
	insertLeaseTicket(t, db, item, "destruct-ticket")
	grant, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, "destruct-ticket",
		fmt.Sprintf("%064x", 1), "127.0.0.1", 0)
	if err != nil {
		t.Fatal(err)
	}

	// 正常心跳先证明通道无指令：destroy=false 且无错误。
	if state, err := HeartbeatScriptRunSessionWithDB(db, item.ShortCode, "Bearer "+grant.Token, grantIdentity(1), "127.0.0.1"); err != nil || state.DestroyRequested {
		t.Fatalf("live lease heartbeat must not carry a destroy directive: %v %+v", err, state)
	}

	result, err := RequestScriptClientDestructionWithDB(db, owner, item.ID, entity.ScriptDestructScopeScript)
	if err != nil {
		t.Fatal(err)
	}
	if result.Scope != entity.ScriptDestructScopeScript || result.Destroyed != 1 || result.Pending != 1 {
		t.Fatalf("expected one directed client, got %+v", result)
	}

	var session entity.ScriptRunSession
	if err := db.Where("script_id = ?", item.ID).Order("id DESC").First(&session).Error; err != nil {
		t.Fatal(err)
	}
	if session.RevokedAt == nil || session.RevokedReason != entity.ScriptRevokeReasonRemoteDestruct {
		t.Fatalf("session must be revoked as remote_destruct, got reason=%q revoked=%v", session.RevokedReason, session.RevokedAt)
	}
	if session.LeaseSlot != nil {
		t.Fatal("destroy must release the exclusive lease slot so the next client can start")
	}
	if session.DestroyRequestedAt == nil {
		t.Fatal("destroy_requested_at must be written together with the revoke (same UPDATE)")
	}

	// 撤销后的心跳必须带回销毁指令：这是指令唯一的带内通道。
	state, err := HeartbeatScriptRunSessionWithDB(db, item.ShortCode, "Bearer "+grant.Token, grantIdentity(1), "127.0.0.1")
	if err != nil {
		t.Fatalf("post-revoke heartbeat should carry the destroy directive instead of failing: %v", err)
	}
	if !state.DestroyRequested {
		t.Fatal("destroy directive missing from heartbeat ack")
	}

	// 拿对了令牌但身份码不对：指令不外泄（不能凭令牌猜出身份码就能自删别人）。
	if _, err := HeartbeatScriptRunSessionWithDB(db, item.ShortCode, "Bearer "+grant.Token, grantIdentity(2), "127.0.0.1"); !errors.Is(err, ErrScriptTokenInvalid) && !errors.Is(err, ErrInvalidAccessTokenAuthorization) {
		t.Fatalf("wrong identity must not receive the directive, got %v", err)
	}

	// 重复下达不能假装又发给了一个客户端；应报告已有待处理请求。
	again, err := RequestScriptClientDestructionWithDB(db, owner, item.ID, entity.ScriptDestructScopeScript)
	if err != nil || again.Destroyed != 0 || again.Pending != 1 {
		t.Fatalf("second destruction must report the existing pending request, got %+v err=%v", again, err)
	}
}

func TestScriptRemoteDestructSparesOtherRevocations(t *testing.T) {
	db, item, _, _ := newScriptLeaseFixtureForDestruct(t)
	insertLeaseTicket(t, db, item, "admin-revoked-ticket")
	grant, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, "admin-revoked-ticket",
		fmt.Sprintf("%064x", 7), "127.0.0.1", 0)
	if err != nil {
		t.Fatal(err)
	}
	// 管理员撤销：revoked_at 非空但没有销毁指令列。
	now := time.Now()
	if err := db.Model(&entity.ScriptRunSession{}).Where("script_id = ?", item.ID).Updates(map[string]any{
		"revoked_at": now, "revoked_reason": entity.ScriptRevokeReasonAdminRevoked, "lease_slot": nil,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := HeartbeatScriptRunSessionWithDB(db, item.ShortCode, "Bearer "+grant.Token, grantIdentity(7), "127.0.0.1"); !errors.Is(err, ErrScriptTokenInvalid) && !errors.Is(err, ErrInvalidAccessTokenAuthorization) {
		t.Fatalf("admin revocation must not trigger self-destruction, got %v", err)
	}
}

func TestScriptRemoteDestructScopesAndPermissions(t *testing.T) {
	db, item, owner, admin := newScriptLeaseFixtureForDestruct(t)

	second, err := createSignedScriptFixture(t, db, owner, CreateUserScriptInput{Name: "second", VersionID: item.VersionID, BaseDomain: "lease.example"})
	if err != nil {
		t.Fatal(err)
	}
	stranger := entity.User{Username: "destruct-stranger", Role: "user", Balance: 200}
	bindSyntheticScriptOwner(&stranger)
	// 每个属主要能各自通过绑定校验，但 phone / wechat_id 都有唯一索引 ——
	// 第二个属主各自换一个值。
	if stranger.Phone != nil && stranger.WechatID != nil {
		bindPhone, bindWechat := "13900000000", "synthetic-stranger-wechat"
		stranger.Phone, stranger.WechatID = &bindPhone, &bindWechat
	}
	if err := db.Create(&stranger).Error; err != nil {
		t.Fatal(err)
	}
	foreign, err := createSignedScriptFixture(t, db, stranger, CreateUserScriptInput{Name: "foreign", VersionID: item.VersionID, BaseDomain: "lease.example"})
	if err != nil {
		t.Fatal(err)
	}

	seed := []struct {
		item   ScriptListItem
		ticket string
		node   byte
	}{
		{item, "scope-ticket-1", 1},
		{second, "scope-ticket-2", 2},
		{foreign, "scope-ticket-3", 3},
	}
	for _, s := range seed {
		insertLeaseTicket(t, db, s.item, s.ticket)
		if _, err := ActivateLeasedScriptRunSessionWithDB(db, s.item.ShortCode, s.ticket, fmt.Sprintf("%064x", s.node), "127.0.0.1", 0); err != nil {
			t.Fatalf("activate %s: %v", s.ticket, err)
		}
	}

	// 账号范围：只销毁操作者名下脚本，别人的不动。
	res, err := RequestScriptClientDestructionWithDB(db, owner, 0, entity.ScriptDestructScopeAccount)
	if err != nil || res.Destroyed != 2 {
		t.Fatalf("account scope must destroy only the owner's clients: %+v err=%v", res, err)
	}
	if destructRemaining(t, db, foreign.ID) == 0 {
		t.Fatal("account scope leaked into a foreign script")
	}

	// 单脚本范围：非所有者既不能销毁别人的脚本（404 语义），管理员可以。
	if _, err := RequestScriptClientDestructionWithDB(db, stranger, foreign.ID+1000, entity.ScriptDestructScopeScript); !errors.Is(err, ErrScriptNotFound) {
		t.Fatalf("non-owner must not destroy a foreign script: %v", err)
	}
	res, err = RequestScriptClientDestructionWithDB(db, admin, foreign.ID, entity.ScriptDestructScopeScript)
	if err != nil || res.Destroyed != 1 {
		t.Fatalf("admin must destroy a specific foreign script: %+v err=%v", res, err)
	}

	// 全站范围：普通用户 403；范围值必须显式合法。
	if _, err := RequestScriptClientDestructionWithDB(db, stranger, 0, entity.ScriptDestructScopeAll); !errors.Is(err, ErrScriptForbidden) {
		t.Fatalf("non-admin must not destroy all clients: %v", err)
	}
	if _, err := RequestScriptClientDestructionWithDB(db, owner, 0, "everyone"); !errors.Is(err, ErrScriptDestructScopeInvalid) {
		t.Fatalf("invalid scope must be rejected: %v", err)
	}

	// 重新点亮一个会话后验证全站销毁确实跨越了属主边界。
	insertLeaseTicket(t, db, foreign, "scope-ticket-4")
	if _, err := ActivateLeasedScriptRunSessionWithDB(db, foreign.ShortCode, "scope-ticket-4", fmt.Sprintf("%064x", 4), "127.0.0.1", 0); err != nil {
		t.Fatal(err)
	}
	res, err = RequestScriptClientDestructionWithDB(db, admin, 0, entity.ScriptDestructScopeAll)
	if err != nil || res.Destroyed != 1 {
		t.Fatalf("site-wide scope must destroy across owners: %+v err=%v", res, err)
	}
}

func TestScriptRemoteDestructPendingWindowStaleLeaseAndTokenCleanup(t *testing.T) {
	db, item, owner, _ := newScriptLeaseFixtureForDestruct(t)

	// 1. 超过待处理窗口（ScriptRemoteDestructPendingWindow）的 3 条历史自毁记录，
	// 即使距 150 分钟硬期限仍很远，也不能继续累计成 pending=3。
	now := time.Now()
	staleRequestedAt := now.Add(-ScriptRemoteDestructPendingWindow - 30*time.Second)
	var latestToken string
	for i := 1; i <= 3; i++ {
		ticket := fmt.Sprintf("hist-destruct-ticket-%d", i)
		insertLeaseTicket(t, db, item, ticket)
		grant, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, ticket, grantIdentity(int64(30+i)), "127.0.0.1", 0)
		if err != nil {
			t.Fatalf("activate history %d: %v", i, err)
		}
		latestToken = grant.Token
		if _, err := RequestScriptClientDestructionWithDB(db, owner, item.ID, entity.ScriptDestructScopeScript); err != nil {
			t.Fatalf("destroy history %d: %v", i, err)
		}
	}
	if err := db.Model(&entity.ScriptRunSession{}).Where("script_id = ?", item.ID).
		Update("destroy_requested_at", staleRequestedAt).Error; err != nil {
		t.Fatal(err)
	}
	afterWindow, err := RequestScriptClientDestructionWithDB(db, owner, item.ID, entity.ScriptDestructScopeScript)
	if err != nil || afterWindow.Destroyed != 0 || afterWindow.Pending != 0 || afterWindow.ClearedTokens != 0 {
		t.Fatalf("historical remote_destruct sessions past pending window must not accumulate as pending, got %+v err=%v", afterWindow, err)
	}
	// 断网后更晚恢复心跳的原客户端依然能拿到 destroy=true 指令。
	if state, err := HeartbeatScriptRunSessionWithDB(db, item.ShortCode, "Bearer "+latestToken, grantIdentity(33), "127.0.0.1"); err != nil || !state.DestroyRequested {
		t.Fatalf("late post-window heartbeat must still receive destroy directive: state=%+v err=%v", state, err)
	}

	// 2. 心跳早已超时的死租约应回收为 heartbeat_timeout，不能误标为远程自毁。
	insertLeaseTicket(t, db, item, "stale-lease-ticket")
	if _, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, "stale-lease-ticket", grantIdentity(40), "127.0.0.1", 0); err != nil {
		t.Fatal(err)
	}
	staleHB := now.Add(-ScriptHeartbeatTimeout - 15*time.Second)
	if err := db.Model(&entity.ScriptRunSession{}).
		Where("script_id = ? AND lease_slot IS NOT NULL", item.ID).
		Update("last_heartbeat_at", staleHB).Error; err != nil {
		t.Fatal(err)
	}
	reclaimed, err := RequestScriptClientDestructionWithDB(db, owner, item.ID, entity.ScriptDestructScopeScript)
	if err != nil || reclaimed.Destroyed != 0 || reclaimed.Pending != 0 {
		t.Fatalf("timed-out session must be reclaimed instead of counted as online remote_destruct: %+v err=%v", reclaimed, err)
	}
	var latestSession entity.ScriptRunSession
	if err := db.Where("script_id = ?", item.ID).Order("id DESC").First(&latestSession).Error; err != nil {
		t.Fatal(err)
	}
	if latestSession.LeaseSlot != nil || latestSession.RevokedReason != entity.ScriptRevokeReasonHeartbeatTimeout || latestSession.DestroyRequestedAt != nil {
		t.Fatalf("timed-out session must be marked heartbeat_timeout without destroy_requested_at: %+v", latestSession)
	}

	// 3. 存在未使用兑换令牌与在途激活令牌时，点击「销毁客户端」应一并作废并立即解除占位。
	if _, err := IssueScriptExchangeTokenWithDB(db, owner, item.ID, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := IssueScriptExchangeTokenWithDB(db, owner, item.ID, 0); !errors.Is(err, ErrScriptExchangeAlreadyIssued) {
		t.Fatalf("expected unused exchange token lock before cleanup, got %v", err)
	}
	insertLeaseTicket(t, db, item, "inflight-activation-ticket")

	cleared, err := RequestScriptClientDestructionWithDB(db, owner, item.ID, entity.ScriptDestructScopeScript)
	if err != nil || cleared.Destroyed != 0 || cleared.Pending != 0 || cleared.ClearedTokens != 2 {
		t.Fatalf("expected cleanup of both exchange and activation tokens, got %+v err=%v", cleared, err)
	}
	if _, err := IssueScriptExchangeTokenWithDB(db, owner, item.ID, 0); err != nil {
		t.Fatalf("expected fresh exchange token right after cleanup, got %v", err)
	}
	if _, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, "inflight-activation-ticket", grantIdentity(41), "127.0.0.1", 0); !errors.Is(err, ErrScriptTokenInvalid) {
		t.Fatalf("invalidated in-flight activation ticket must be rejected, got %v", err)
	}
}

func destructRemaining(t *testing.T, db *gorm.DB, scriptID int32) int64 {
	t.Helper()
	var count int64
	if err := db.Model(&entity.ScriptRunSession{}).
		Where("script_id = ? AND lease_slot IS NOT NULL AND revoked_at IS NULL", scriptID).
		Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	return count
}

// grantIdentity 与激活用的 identity 保持同一编码（%064x）。
func grantIdentity(node int64) string { return fmt.Sprintf("%064x", node) }

// newScriptLeaseFixtureForDestruct 复用 lease 夹具并返回 owner/admin 实体，
// 便于以不同身份调用销毁入口（原夹具只回传列表项）。
func newScriptLeaseFixtureForDestruct(t *testing.T) (*gorm.DB, ScriptListItem, entity.User, entity.User) {
	t.Helper()
	db := newScriptTestDB(t)
	owner := entity.User{Username: "destruct-owner", Role: "user", Balance: 200}
	admin := entity.User{Username: "destruct-admin", Role: "admin"}
	bindSyntheticScriptOwner(&owner)
	for _, user := range []*entity.User{&owner, &admin} {
		if err := db.Create(user).Error; err != nil {
			t.Fatal(err)
		}
	}
	version, err := UploadScriptVersionWithDB(db, admin, "native-destruct", "fixture.exe", []byte("MZsynthetic"))
	if err != nil {
		t.Fatal(err)
	}
	item, err := createSignedScriptFixture(t, db, owner, CreateUserScriptInput{Name: "destruct", VersionID: version.ID, BaseDomain: "lease.example"})
	if err != nil {
		t.Fatal(err)
	}
	return db, item, owner, admin
}
