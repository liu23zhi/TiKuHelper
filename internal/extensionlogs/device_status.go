package extensionlogs

import (
	"context"
	"sort"
	"strings"
	"time"
)

// 设备级诊断状态（D04）。
//
// 四个取值分散在两个文件里，因为它们的**证据来源不同**：
//
//	DiagnosticStateReceived —— 服务端有已持久化的回执（本文件的聚合能给）
//	DiagnosticStateNone     —— 客户端上报过状态且队列为空（需要阶段 (b) 证据）
//	DiagnosticStateUnknown  —— 旧客户端不上报，或从未见过（本文件的兜底）
//	DiagnosticStatePending  —— 客户端自报还有未上传批次（见 diagnostic_state.go）
//	DiagnosticStateFailed   —— 待上传批次且有受认可的上传失败码
//
// 判定规则集中在 MergeDiagnosticState（diagnostic_state.go）：那一层是纯函数，
// 可以在 receipt journal 跑不起来的平台上仍被真实执行与变异验证。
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
	// State 取值见上。它区分服务端回执和客户端自报。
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
				// 没有回执不是错误。但**不能直接返回空** ——
				// 阶段 (b) 之后，「零回执但客户端报了 3 批待上传」正是要
				// 显示出来的场景。只有连上报也没有时才是真的空。
				break
			}
			return nil, err
		}
		entries = append(entries, page.Entries...)
		if page.Next == "" {
			break
		}
		cursor = page.Next
	}
	// 上报读取失败只记降级为「没有上报」，不让整个设备视图坏掉：
	// 状态上报是辅助信息，它读不出来不该让管理员看不到回执。
	rawReports, err := s.ClientStatusReports(owner)
	var reports map[string]ClientStatusReport
	if err == nil {
		reports = make(map[string]ClientStatusReport, len(rawReports))
		for id, report := range rawReports {
			// Both journal and historical receipt views use this pseudonym.
			// Never place an original status-only device ID in the admin view.
			reports[maskedDiagnosticID(receiptKey("device", id))] = report
		}
	}
	return SummarizeDeviceStatusWithReports(entries, reports), nil
}

// SummarizeDeviceStatus 把回执行聚合成按设备的诊断状态。
//
// 单独抽成导出函数（而不是埋在 DeviceStatus 里）有两个原因：
//   - **可测**：ReadUnified 依赖 receipt journal，而 journal 在 Windows 上
//     拒绝 t.TempDir() 的 0777 权限位，整条读路径在本机跑不起来。聚合逻辑
//     与存储无关，抽出来就能被真实执行、被变异验证覆盖，不必靠 SKIP 蒙混；
//   - **单一职责**：DeviceStatus 只负责「取数据」，聚合规则只在这里。
func SummarizeDeviceStatus(entries []DiagnosticReceiptRow) []DeviceDiagnosticStatus {
	return SummarizeDeviceStatusWithReports(entries, nil)
}

// SummarizeDeviceStatusWithReports 在聚合时并入客户端状态上报（D04 阶段 (b)）。
//
// reports 与 entries 采用同一 deviceID 命名空间；缺项不构成「未产生」的证据。
//
// 为什么分成两个函数而不是给旧签名加参数：既有的 5 条用例与 DeviceStatus
// 都按「只有回执」调用，改签名会让它们全部需要改一遍，而那些用例测的是
// 聚合本身、不是状态判定。保持旧签名 = 那 5 条继续守住聚合，新函数只加状态。
func SummarizeDeviceStatusWithReports(entries []DiagnosticReceiptRow, reports map[string]ClientStatusReport) []DeviceDiagnosticStatus {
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
			report, reported := reports[device]
			rows = append(rows, DeviceDiagnosticStatus{
				DeviceID: device,
				Mode:     entry.Mode,
				// 状态由合并规则算，不在这里写死 received：
				// 判定规则只有一处（MergeDiagnosticState），否则两条路径迟早不一致。
				State: MergeDiagnosticState(DiagnosticStateEvidence{
					ClientReported:      reported,
					ClientQueuedBatches: report.QueuedBatches,
					ClientLastError:     report.LastError,
					ReceiptCount:        1,
				}),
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
	// 只有客户端上报、但零回执的设备也必须出现在结果里 ——
	// 否则「这台机器有 3 批待上传」会因为它没有回执而完全看不见，
	// 那正是阶段 (b) 要解决的场景。
	for device, report := range reports {
		device = strings.TrimSpace(device)
		if device == "" {
			continue
		}
		if _, seen := index[device]; seen {
			continue
		}
		rows = append(rows, DeviceDiagnosticStatus{
			DeviceID: device,
			State: MergeDiagnosticState(DiagnosticStateEvidence{
				ClientReported:      true,
				ClientQueuedBatches: report.QueuedBatches,
				ClientLastError:     report.LastError,
				ReceiptCount:        0,
			}),
		})
	}
	// 稳定排序：先按设备 ID，保证同一份数据两次调用输出一致
	// （可复现的结果才可能被断言，也才不会让管理端翻页时抖动）。
	sort.Slice(rows, func(i, j int) bool { return rows[i].DeviceID < rows[j].DeviceID })
	return rows
}
