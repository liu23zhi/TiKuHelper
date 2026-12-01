package extensionlogs

// 诊断状态的四态合并（D04 阶段 (b)）。
//
// # 为什么需要一个独立函数
//
// 阶段 (a) 只有 `received` 一种输出，因为服务端没有任何信息源能区分
// 「未产生」与「待上传」。阶段 (b) 加了客户端的「只报状态、不报内容」上报后，
// 服务端才第一次拿到判断 pending 的依据 —— 但也同时引入了新的误判风险：
//
//	旧客户端不上报状态 ⇒ 服务端仍然只看到「没有回执」
//
// 如果这时把「没有回执」直译成「未产生」，升级过渡期里**所有老用户**都会
// 被显示成从未产生过日志，运维会据此判断「客户端没装好」并让用户重装。
// 这就是这一层存在的全部理由：把「不知道」与「确定没有」分开。

const (
	// DiagnosticStatePending 表示客户端自报队列里还有未上传的批次。
	//
	// 它只有客户端能证明。服务端**永远不能**自行推断出这个状态 ——
	// 数据还在用户机器的本地队列里，服务端零信息源。
	DiagnosticStatePending = "pending"

	// DiagnosticStateFailed requires a nonempty queue and a known upload error.
	DiagnosticStateFailed = "failed"
)

// ClientStatusReport 是客户端「只报状态、不报内容」的一次上报。
//
// # 为什么这些字段而不是别的
//
// 它只回答一个问题：「你现在还有多少东西没传出去」。刻意**不含**任何
// 日志正文、事件名、错误堆栈 —— 那会让这条通道变成第二条诊断上传管道，
// 绕过协议同意的字段白名单。LastError 只允许是固定枚举码（如
// `network.timeout`），不是任意文本。
//
// # 与回执的区别
//
// 回执（DiagnosticReceiptRow）是服务端**已经收到内容**的证据；本结构是
// 客户端**还没传成**的自述。两者方向相反，不能互相替代。
type ClientStatusReport struct {
	// QueuedBatches 是本地待上传批次数。0 表示队列已清空。
	QueuedBatches int `json:"queued_batches"`
	// LastError 是最后一次上传失败的固定错误码，空字符串表示没有失败。
	LastError string `json:"last_error,omitempty"`
}

// DiagnosticStateEvidence 是判定一台设备诊断状态所需的全部证据。
//
// 刻意用「证据」而不是「状态」命名：这一层不持有任何状态，只做判定输入。
// 把判定逻辑与数据来源分开，才能在 Windows 上（receipt journal 跑不起来时）
// 仍然用纯函数验证判定规则本身。
type DiagnosticStateEvidence struct {
	// ClientReported 表示该客户端版本**会**上报状态，且确实报过一次。
	//
	// 这是 unknown 与 none 的唯一分界：false = 旧客户端，只能给 unknown。
	ClientReported bool
	// ClientQueuedBatches 是客户端自报的待上传批次数（<0 视为 0）。
	ClientQueuedBatches int
	// ClientLastError 是客户端自报的最后一次上传错误码，仅接受固定枚举。
	ClientLastError string
	// ReceiptCount 是服务端已持久化的回执条数。
	ReceiptCount int
}

// MergeDiagnosticState 按优先级合并四种已知状态；没有证据时返回 unknown。
//
// 优先级（顺序即语义，改顺序前先读注释）：
//
//  1. ReceiptCount > 0 → received
//     服务端亲眼看到的持久化事实，**高于**客户端自报。客户端说「还没传」
//     但服务端已经收到了时以服务端为准；反过来（让客户端自报盖掉服务端的
//     确定性证据）会让「已接收」凭空消失。
//
//  2. ClientQueuedBatches > 0 → pending，或有明确的固定失败码时为 failed
//     这两种状态只来自客户端上报，不能根据服务端缺少回执来推断。
//
//  3. ClientReported → none
//     客户端活着、上报过、队列为空、服务端也没回执 —— 这才是真正的「未产生」。
//
//  4. 其余（旧客户端）→ unknown
//     **绝不能**在这里返回 none：那正是本函数要避免的误判。
func MergeDiagnosticState(e DiagnosticStateEvidence) string {
	if e.ReceiptCount > 0 {
		return DiagnosticStateReceived
	}
	if e.ClientQueuedBatches > 0 {
		if e.ClientReported && e.ClientLastError != "" && ValidClientStatusError(e.ClientLastError) {
			return DiagnosticStateFailed
		}
		return DiagnosticStatePending
	}
	if e.ClientReported {
		return DiagnosticStateNone
	}
	return DiagnosticStateUnknown
}
