package registry

import (
	"fmt"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

// ensureScriptRunSessionDestroyRequestSchema 给 script_run_sessions 补 destroy_requested_at 列。
//
// # 为什么需要这一列
//
// 远程自毁（2026-12-06 用户需求）要求「销毁使用该脚本 URL 激活的客户端」。
// 撤销（revoked_at + revoked_reason=remote_destruct）只让会话失效，
// 还差一个「这是一个销毁指令，撤销应答要带回销毁指示」的标记 ——
// 管理员的手动撤销（admin_revoked）同样有 revoked_at，但绝不能触发客户端自删。
// destroy_requested_at 就是这两种撤销的数据分界。
//
// # 传递机制（为什么只需一列）
//
// 会话被撤销后，原客户端的心跳会走「已被撤销」的应答路径：服务端按
// token_hash 找到会话行、比对 identity_hash，发现本列非空即返回
// destroy=true。指令不落新表、不走新路由 —— 客户端本来就必须每分钟心跳，
// 这是最小改动面，且断网客户端下次心跳仍能收到（撤销不会因为客户端
// 不在线而失效）。
//
// # 迁移形态与 revoked_reason 相同（列检测型）
//
// 只加列、不回填（NULL = 从未下达销毁指令），重复执行是一次 HasColumn
// 元数据查询。同一决策规则的先例见 ensureScriptRunSessionRevokeReasonSchema。
func ensureScriptRunSessionDestroyRequestSchema(db *gorm.DB) error {
	if db == nil || !db.Migrator().HasTable(entity.TableNameScriptRunSession) {
		return nil
	}
	if db.Migrator().HasColumn(&entity.ScriptRunSession{}, "DestroyRequestedAt") {
		return nil
	}
	if err := db.Migrator().AddColumn(&entity.ScriptRunSession{}, "DestroyRequestedAt"); err != nil {
		return fmt.Errorf("add script run session destroy request: %w", err)
	}
	return nil
}
