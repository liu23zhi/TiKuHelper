package extensionlogs

import (
	"context"
	"sort"
	"strings"
	"time"
)

// 设备级诊断状态（D04 阶段 (a)）。
//
// 2026-11-30 用户选 (c)：先交付「服务端能证明的状态」，客户端状态上报另开一单。
// 因此这里**只有三个值**，不是最终的四态：
//
//	DiagnosticStateReceived —— 服务端有已持久化的回执（received_at 存在）
//	DiagnosticStateNone     —— 该设备被观察到，但没有任何回执
//	DiagnosticStateUnknown  —— 服务端没有足够信息（旧客户端不会上报、或从未见过）
//
// ⚠️ 缺的那一态是「待上传」：数据还在客户端本地队列里，服务端**零信息源**。
// 任何人试图在这一层把它推断出来，得到的都只会是把 pending 显示成 none ——
// 那正是 T06 要避免的误判。等 (b) 通道落地后，这里再加 DiagnosticStatePending。
const (
	DiagnosticStateReceived = "received"
	DiagnosticStateNone     = "none"
	DiagnosticStateUnknown  = "unknown"
)

// DeviceDiagnosticStatus 是一台设备的诊断回执汇总。
//
// 按**设备**聚合同样是 D04 口径 ①：管理员排查的第一句话是「这台机器到底有没有
// 在传」，不是「某个 launch_id 传了几条」。启动与批次继续作为下钻维度，
// 走已有的 receipts 列表接口。
type DeviceDiagnosticStatus struct {
	DeviceID string `json:"device_id"`
	// Mode 在跨模式合并后为空；只有该设备仅出现于一个模式时才回填。
	//
	// 为什么不拆成多行：同一台机器可能先以 extension 跑、后来装 EXE 以
	// native_exam 跑，管理员关心的是「这台机器」而不是「这台机器的哪个模式」。
	// 拆行会让「设备数」这个最直观的指标失真。
	Mode string `json:"mode,omitempty"`
	// State 取值见上。它只表达**服务端能证明的**事实。
	State string `json:"state"`
	// ReceiptCount 是该设备已接收的诊断记录条数（跨模式合计）。
	ReceiptCount int `json:"receipt_count"`
	// LastReceivedAt 是最近一次服务端接收时间；State != received 时为空。
	LastReceivedAt string `json:"last_received_at,omitempty"`
}

// DeviceStatus 汇总某个用户名下所有设备的诊断回执状态。
//
// 返回空切片而不是「unknown 行」：本层按用户实际出现过的设备聚合，
// 凭空造设备会让管理端列出根本不存在的硬件。unknown 的语义由调用方在
// 「用户显式查询某台设备却查不到」时给出。
func (s *Store) DeviceStatus(ctx context.Context, owner int32) ([]DeviceDiagnosticStatus, error) {
	if owner <= 0 {
		return nil, nil
	}
	// 复用既有的一页一跳读法，而不是自己去扫目录：owner 隔离、时间排序、
	// 快照语义都在 ReadUnified 里，重新实现一遍就是第二套真相。
	var entries []DiagnosticReceiptRow
	cursor := ""
	for {
		page, err := s.ReadUnified(ctx, Filter{UserID: owner}, 100, cursor)
		if err != nil {
			if err == ErrCursor && cursor == "" {
				// 没有回执：不是错误，返回空。
				return nil, nil
			}
			return nil, err
		}
		entries = append(entries, page.Entries...)
		if page.Next == "" {
			break
		}
		cursor = page.Next
	}
	return SummarizeDeviceStatus(entries), nil
}

// SummarizeDeviceStatus 把回执行聚合成按设备的诊断状态。
//
// 单独抽成导出函数（而不是埋在 DeviceStatus 里）有两个原因：
//   - **可测**：ReadUnified 依赖 receipt journal，而 journal 在 Windows 上
//     拒绝 t.TempDir() 的 0777 权限位，整条读路径在本机跑不起来。聚合逻辑
//     与存储无关，抽出来就能被真实执行、被变异验证覆盖，不必靠 SKIP 蒙混；
//   - **单一职责**：DeviceStatus 只负责「取数据」，聚合规则只在这里。
func SummarizeDeviceStatus(entries []DiagnosticReceiptRow) []DeviceDiagnosticStatus {
	var rows []DeviceDiagnosticStatus
	var latest []time.Time
	index := map[string]int{}
	for _, entry := range entries {
		device := strings.TrimSpace(entry.DeviceID)
		if device == "" {
			continue
		}
		received, err := time.Parse(time.RFC3339Nano, entry.ReceivedAt)
		if err != nil {
			// 兼容无时区的旧聚合输入；time.Parse 按 UTC 解释。
			received, err = time.Parse("2006-01-02 15:04:05", entry.ReceivedAt)
			if err != nil {
				continue
			}
		}
		at, ok := index[device]
		if !ok {
			rows = append(rows, DeviceDiagnosticStatus{
				DeviceID: device,
				Mode:     entry.Mode,
				State:    DiagnosticStateReceived,
			})
			latest = append(latest, time.Time{})
			at = len(rows) - 1
			index[device] = at
		}
		rows[at].ReceiptCount++
		// 模式不同则清空：合并后的行不能自称属于某一个模式。
		if rows[at].Mode != entry.Mode {
			rows[at].Mode = ""
		}
		// 旧日志的小数位可变；按时间点而非原文本比较。
		if !ok || received.After(latest[at]) {
			latest[at] = received
			rows[at].LastReceivedAt = entry.ReceivedAt
		}
	}
	// 稳定排序：先按设备 ID，保证同一份数据两次调用输出一致
	// （可复现的结果才可能被断言，也才不会让管理端翻页时抖动）。
	sort.Slice(rows, func(i, j int) bool { return rows[i].DeviceID < rows[j].DeviceID })
	return rows
}
