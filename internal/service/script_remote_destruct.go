package service

import (
	"crypto/subtle"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

var ErrScriptDestructScopeInvalid = errors.New("远程销毁范围无效")

// HashForTest 暴露脚本令牌哈希给跨包测试使用（router 层夹具需要植入
// token_hash 一致的兑换票据）。产品代码不得调用。
func HashForTest(value string) string { return hashScriptSecret(value) }

// ScriptRemoteDestructReasonLiteral 是心跳应答 destroyReason 字段的字面值。
// 与客户端约定「remote_destruct」这一字符串的唯一定义点是 entity 常量，
// controller 经由 service 转出，避免第二处手写字面量造成漂移。
const ScriptRemoteDestructReasonLiteral = entity.ScriptRevokeReasonRemoteDestruct

// ScriptRemoteDestructMessage 是随销毁指令下发给客户端的执行说明。
// 文案由服务端统一给出 —— 客户端是执行者，不由它自拟措辞。
const ScriptRemoteDestructMessage = "服务器已下达远程销毁指令：请删除本程序全部运行痕迹并退出。"

// ScriptRemoteDestructPendingWindow 是自毁指令视为「仍在等待客户端处理」的统计窗口。
// 新版客户端每 15 秒心跳一次且断网 1 分钟自毁，旧版客户端每 60 秒心跳一次；
// 超过该窗口后，在线客户端必然已拉取指令并退出，离线客户端也已超时结束，
// 不应再按 150 分钟会话硬期限把早已结束的历史记录一直累计为「待处理」。
// 注：remoteDestructHeartbeatAck 本身仍按整场会话有效，断网后更晚恢复心跳的客户端仍会收到 destroy=true。
const ScriptRemoteDestructPendingWindow = ScriptHeartbeatTimeout

// ScriptDestructResult 是一次远程自毁指令的执行回执。
//
// Destroyed 是「被下达销毁指令的运行中会话数」，不是「已确认删除的客户端数」：
// 销毁的实际执行在客户端下一次心跳收到指令后发生，服务端无法观察到删除完成。
// 前端文案必须按「已向 N 个在线客户端下达自毁指令」表述，不能承诺立刻删完。
type ScriptDestructResult struct {
	Scope     string `json:"scope"`
	Destroyed int64  `json:"destroyed"`
	// Pending 是当前范围内最近 ScriptRemoteDestructPendingWindow 内已发出自毁指令、
	// 仍在等待客户端处理的会话数；仅用于避免短时间内重复点击被误报为“没有在线客户端”。
	Pending int64 `json:"pending"`
	// ClearedTokens 是本次一并作废的未使用启动令牌数（exchange / activation），
	// 用于立即解除弱网中断留下的兑换令牌占位并阻断在途激活。
	ClearedTokens int64 `json:"clearedTokens"`
}

// ScriptHeartbeatState 是心跳应答的完整状态。DestroyRequested 只在
// 该会话被远程自毁指令撤销（revoked_reason=remote_destruct）时为真。
type ScriptHeartbeatState struct {
	ExpiresAt        time.Time `json:"expiresAt"`
	DestroyRequested bool      `json:"destroy"`
}

// requestScriptClientDestructionWithDB 对一组脚本下发自毁指令。
//
// scriptIDs 为 nil 表示「全部脚本」（全站销毁）；空切片同样视为无对象。
//
// # 指令是「撤销 + 标记」，不是删除
//
// 一条 UPDATE 同时写四列：revoked_at（立即失效）、revoked_reason=
// remote_destruct（通知区显示「远程自毁」而不是猜原因）、lease_slot=NULL
// （释放独占槽，下一个客户端可以启动）、destroy_requested_at（撤销应答
// 路径据此把「销毁自己」带回给原客户端）。
//
// # 只打「正在使用」的会话
//
// WHERE 限定 lease_slot IS NOT NULL（托管在线）且 revoked_at IS NULL（未撤销）
// 且未到硬期限。已撤销的保留原原因（它可能是心跳超时，那是更重要的异常
// 信号）；到寿的正常结束不追溯。三条件与 claimScriptLeaseSlot 抢占判定
// 的口径一致，避免两处口径漂移。
//
// # 返回 0 也是成功
//
// 「没有在线客户端」不是错误 —— 按钮的含义是「让用这个 URL 激活的客户端
// 自毁」，没有客户端就没有要销毁的对象。前端按 Destroyed=0 提示即可。
func requestScriptClientDestructionWithDB(db *gorm.DB, scriptIDs []int32, now time.Time) (int64, int64, int64, error) {
	if db == nil || len(scriptIDs) == 0 {
		return 0, 0, 0, nil
	}
	var destroyed, pending, clearedTokens int64
	heartbeatCutoff := now.Add(-ScriptHeartbeatTimeout)
	pendingCutoff := now.Add(-ScriptRemoteDestructPendingWindow)
	err := db.Session(&gorm.Session{NewDB: true}).Transaction(func(tx *gorm.DB) error {
		// 先回收早已心跳超时或已到寿/已撤销但残留槽位的死租约（与 claimScriptLeaseSlot 同口径），
		// 避免早已闪退/断网的客户端被误记成「远程自毁」并长期污染待处理计数。
		if err := tx.Model(&entity.ScriptRunSession{}).Where(
			"script_id IN ? AND lease_slot IS NOT NULL AND revoked_at IS NULL AND expires_at > ? AND (last_heartbeat_at IS NULL OR last_heartbeat_at <= ?)",
			scriptIDs, now, heartbeatCutoff,
		).Updates(map[string]any{
			"lease_slot":     nil,
			"revoked_at":     now,
			"revoked_reason": entity.ScriptRevokeReasonHeartbeatTimeout,
		}).Error; err != nil {
			return err
		}
		if err := tx.Model(&entity.ScriptRunSession{}).Where(
			"script_id IN ? AND lease_slot IS NOT NULL AND (revoked_at IS NOT NULL OR expires_at <= ?)",
			scriptIDs, now,
		).Updates(map[string]any{"lease_slot": nil}).Error; err != nil {
			return err
		}

		// 只向真正仍在心跳存活窗口内的在线会话下发远程自毁指令。
		result := tx.Model(&entity.ScriptRunSession{}).
			Where("script_id IN ? AND lease_slot IS NOT NULL AND revoked_at IS NULL AND expires_at > ? AND last_heartbeat_at IS NOT NULL AND last_heartbeat_at > ?",
				scriptIDs, now, heartbeatCutoff).
			Updates(map[string]any{
				"revoked_at":           now,
				"revoked_reason":       entity.ScriptRevokeReasonRemoteDestruct,
				"lease_slot":           nil,
				"destroy_requested_at": now,
			})
		if result.Error != nil {
			return result.Error
		}
		destroyed = result.RowsAffected

		// 同步作废未使用的兑换/激活令牌：既阻断尚未完成激活的在途客户端，
		// 也让卡在「已有未使用兑换令牌」的脚本可以通过点击「销毁客户端」立即恢复。
		if tx.Migrator().HasTable(&entity.ScriptExchangeToken{}) {
			tokenRes := tx.Model(&entity.ScriptExchangeToken{}).
				Where("script_id IN ? AND used_at IS NULL AND expires_at > ?", scriptIDs, now).
				Update("expires_at", now.Add(-time.Second))
			if tokenRes.Error != nil {
				return tokenRes.Error
			}
			clearedTokens = tokenRes.RowsAffected
		}

		// 只统计仍在待处理窗口内（ScriptRemoteDestructPendingWindow）的远程自毁请求，
		// 不把 150 分钟会话硬期限内早已结束的历史记录持续累加。
		if err := tx.Model(&entity.ScriptRunSession{}).
			Where("script_id IN ? AND revoked_reason = ? AND destroy_requested_at IS NOT NULL AND destroy_requested_at > ? AND expires_at > ?",
				scriptIDs, entity.ScriptRevokeReasonRemoteDestruct, pendingCutoff, now).
			Count(&pending).Error; err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return 0, 0, 0, err
	}
	return destroyed, pending, clearedTokens, nil
}

// RequestScriptClientDestructionWithDB 按范围销毁脚本客户端。
//
// scope 取 entity.ScriptDestructScope*：
//   - script：只销毁 scriptID 对应脚本的客户端。脚本所有者可对自己的脚本调用，
//     管理员可对任何人的脚本调用（与 CloseUserScript 的权限口径一致）。
//   - account：销毁操作者名下（管理员在「我的脚本」= 自己名下）全部脚本。
//   - all：销毁全站全部脚本的客户端。仅管理员。
func RequestScriptClientDestructionWithDB(db *gorm.DB, operator entity.User, scriptID int32, scope string) (ScriptDestructResult, error) {
	scope = strings.ToLower(strings.TrimSpace(scope))
	if scope == "" {
		scope = entity.ScriptDestructScopeScript
	}
	empty := ScriptDestructResult{Scope: scope}
	if db == nil || operator.ID <= 0 {
		return empty, ErrScriptNotFound
	}
	admin := isAdminUser(operator)
	now := time.Now()
	switch scope {
	case entity.ScriptDestructScopeAll:
		if !admin {
			return empty, ErrScriptForbidden
		}
		// 全站范围先收集脚本 ID 再销毁：与 account 范围共享同一条带 IN 的
		// UPDATE，避免「带子查询的 UPDATE」在 SQLite/MySQL 上行为分叉。
		var ids []int32
		if err := db.Session(&gorm.Session{NewDB: true}).Model(&entity.UserScript{}).Pluck("id", &ids).Error; err != nil {
			return empty, err
		}
		destroyed, pending, clearedTokens, err := requestScriptClientDestructionWithDB(db, ids, now)
		empty.Destroyed = destroyed
		empty.Pending = pending
		empty.ClearedTokens = clearedTokens
		return empty, err
	case entity.ScriptDestructScopeAccount:
		var ids []int32
		if err := db.Session(&gorm.Session{NewDB: true}).Model(&entity.UserScript{}).
			Where("user_id = ? AND deleted_at IS NULL", operator.ID).Pluck("id", &ids).Error; err != nil {
			return empty, err
		}
		destroyed, pending, clearedTokens, err := requestScriptClientDestructionWithDB(db, ids, now)
		empty.Destroyed = destroyed
		empty.Pending = pending
		empty.ClearedTokens = clearedTokens
		return empty, err
	case entity.ScriptDestructScopeScript:
		if scriptID <= 0 {
			return empty, ErrScriptNotFound
		}
		query := db.Session(&gorm.Session{NewDB: true}).Model(&entity.UserScript{}).Where("id = ?", scriptID)
		if !admin {
			query = query.Where("user_id = ?", operator.ID)
		}
		var id int32
		if err := query.Pluck("id", &id).Error; err != nil {
			return empty, err
		}
		if id == 0 {
			// 管理员也要如实报「脚本不存在」，而不是静默 0 —— 全站销毁
			// 不会走到这个分支，这里是单脚本按钮，打错 ID 就是错误。
			return empty, ErrScriptNotFound
		}
		destroyed, pending, clearedTokens, err := requestScriptClientDestructionWithDB(db, []int32{id}, now)
		empty.Destroyed = destroyed
		empty.Pending = pending
		empty.ClearedTokens = clearedTokens
		return empty, err
	default:
		return empty, ErrScriptDestructScopeInvalid
	}
}

// remoteDestructHeartbeatAck 在会话被撤销后仍向**原持令牌客户端**传达
// 「请自毁」的指令。
//
// # 为什么撤销了还要应答
//
// 常规路径（resolveScriptSession）把已撤销会话一律判 401「已过期或撤销」，
// 这对 admin_revoked 是对的（客户端只需停止），但 remote_destruct 的
// 本体就是「让客户端删除自己」—— 必须有一条带内通道把指令送达。
// 心跳是客户端每分钟必经之路，撤销后的一次心跳就是这个通道。
//
// # 鉴别强度与常规路径一致
//
// 必须同时给出正确的 Bearer 令牌（按 token_hash 查行）与匹配的身份码
// （identity_hash 常数时间比较）。只有「持有这对凭据的原客户端」能拿到
// 销毁指令；猜令牌的攻击者拿到的也只是 401。指令不凭空生效 —— 它只在
// 服务端确实下过（destroy_requested_at 非空且 revoked_reason 相符）时
// 返回。
func matchRemoteDestructSession(db *gorm.DB, shortCode, authorization, identity string) (entity.ScriptRunSession, bool) {
	tokenValue, err := parseBasicToken(authorization)
	if err != nil {
		return entity.ScriptRunSession{}, false
	}
	shortCode = strings.TrimSpace(shortCode)
	identity = strings.TrimSpace(identity)
	if shortCode == "" || !isScriptShortCodeSegment(shortCode) || identity == "" || len(identity) > 256 || db == nil {
		return entity.ScriptRunSession{}, false
	}
	fresh := db.Session(&gorm.Session{NewDB: true})
	var session entity.ScriptRunSession
	if err := fresh.Where("token_hash = ?", hashScriptSecret(tokenValue)).First(&session).Error; err != nil {
		return entity.ScriptRunSession{}, false
	}
	if subtle.ConstantTimeCompare([]byte(session.IdentityHash), []byte(hashScriptSecret(identity))) != 1 {
		return entity.ScriptRunSession{}, false
	}
	if session.DestroyRequestedAt == nil || session.RevokedReason != entity.ScriptRevokeReasonRemoteDestruct {
		return entity.ScriptRunSession{}, false
	}
	var script entity.UserScript
	if err := fresh.Select("id", "short_code", "deleted_at").Where("id = ?", session.ScriptID).First(&script).Error; err != nil {
		return entity.ScriptRunSession{}, false
	}
	storedShortCode := strings.TrimSpace(script.ShortCode)
	if script.DeletedAt == nil {
		if storedShortCode != shortCode {
			return entity.ScriptRunSession{}, false
		}
	} else {
		tombstone := "~" + strconv.FormatInt(int64(script.ID), 10)
		if storedShortCode != shortCode && storedShortCode != tombstone {
			return entity.ScriptRunSession{}, false
		}
	}
	return session, true
}

func remoteDestructHeartbeatAck(db *gorm.DB, shortCode, authorization, identity string) (ScriptHeartbeatState, bool) {
	session, ok := matchRemoteDestructSession(db, shortCode, authorization, identity)
	if !ok {
		return ScriptHeartbeatState{}, false
	}
	return ScriptHeartbeatState{ExpiresAt: session.ExpiresAt, DestroyRequested: true}, true
}
