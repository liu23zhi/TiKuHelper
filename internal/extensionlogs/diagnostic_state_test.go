package extensionlogs

import "testing"

// 四态合并规则（D04 阶段 (b)）。
//
// 阶段 (a) 只输出 `received`，因为服务端无法区分「未产生」与「待上传」。
// 阶段 (b) 引入客户端「只报状态、不报内容」的上报后，服务端才第一次拿到
// 判断 pending 的信息源。但引入它就带来一个**新的误判风险**，这条文件专门钉它：
//
//	旧客户端不上报状态 → 服务端收到的仍是「没有回执」
//
// 如果这时把「没有回执」当成「未产生」，升级过渡期里**所有老用户**都会被
// 显示成从未产生过日志。所以合并规则必须是：
//
//	没有回执 + 客户端报过状态 → 未产生（none）
//	没有回执 + 客户端从未报状态 → 状态未知（unknown）
//	有回执 → 已接收（received），无论客户端报了什么
//
// 为什么「有回执」优先于客户端自报：回执是服务端亲眼看到的持久化事实，
// 客户端说「我还没传」但服务端已经收到了，两者冲突时以服务端为准。
// 反过来才是不可接受的：客户端的乐观自报盖掉服务端的确定性证据。

// 客户端只报了「有 3 批待上传」，服务端没有回执 → pending。
func TestMergeDiagnosticStateReportsPendingWhenClientQueuedButNothingReceived(t *testing.T) {
	got := MergeDiagnosticState(DiagnosticStateEvidence{
		ClientReported:      true,
		ClientQueuedBatches: 3,
		ReceiptCount:        0,
	})
	if got != DiagnosticStatePending {
		t.Fatalf("state = %q, want %q for a client with queued batches", got, DiagnosticStatePending)
	}
}

// 客户端报了状态、队列为空、服务端也没回执 → none（这才是真的「未产生」）。
func TestMergeDiagnosticStateReportsNoneWhenClientAliveWithoutQueue(t *testing.T) {
	got := MergeDiagnosticState(DiagnosticStateEvidence{
		ClientReported:      true,
		ClientQueuedBatches: 0,
		ReceiptCount:        0,
	})
	if got != DiagnosticStateNone {
		t.Fatalf("state = %q, want %q for a live client with an empty queue", got, DiagnosticStateNone)
	}
}

// 客户端从未报过状态（旧版本）→ unknown，**绝不能**退化成 none。
//
// 这是整个阶段 (b) 最关键的一条：把它写成 none，升级过渡期里所有老用户
// 会被显示成「从没产生过日志」，运维会据此判断「客户端没装好」并让用户重装。
func TestMergeDiagnosticStateKeepsUnknownForLegacyClient(t *testing.T) {
	got := MergeDiagnosticState(DiagnosticStateEvidence{
		ClientReported: false,
		ReceiptCount:   0,
	})
	if got != DiagnosticStateUnknown {
		t.Fatalf("state = %q, want %q — 旧客户端不上报状态时不得倒推成「未产生」", got, DiagnosticStateUnknown)
	}
}

// 客户端报「有 3 批待上传」，但服务端已经收到过回执 → received。
//
// 这是冲突场景：服务端亲眼看到的持久化事实优先于客户端自报。
// 反之（客户端说没有、服务端说收到，却信客户端）会让「已接收」凭空消失。
func TestMergeDiagnosticStatePrefersReceivedOverClientQueue(t *testing.T) {
	got := MergeDiagnosticState(DiagnosticStateEvidence{
		ClientReported:      true,
		ClientQueuedBatches: 3,
		ClientLastError:     "network.timeout",
		ReceiptCount:        1,
	})
	if got != DiagnosticStateReceived {
		t.Fatalf("state = %q, want %q — 服务端已有回执时以服务端为准", got, DiagnosticStateReceived)
	}
}

func TestMergeDiagnosticStateRequiresValidFailureAndNonemptyQueue(t *testing.T) {
	for _, tc := range []struct {
		name, code, want string
		queue            int
	}{
		{"approved-error", "network.timeout", "failed", 2},
		{"unknown-error", "unclassified", "pending", 2},
		{"empty-queue", "network.timeout", "none", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := MergeDiagnosticState(DiagnosticStateEvidence{
				ClientReported: true, ClientQueuedBatches: tc.queue, ClientLastError: tc.code,
			})
			if got != tc.want {
				t.Fatalf("state = %q, want %q", got, tc.want)
			}
		})
	}
}

// 负数队列长度视为脏数据，按 0 处理，但**不**因此改判成 none ——
// 脏数据只能说明这一项不可用，不能反推客户端状态。
func TestMergeDiagnosticStateTreatsNegativeQueueAsReportedZero(t *testing.T) {
	got := MergeDiagnosticState(DiagnosticStateEvidence{
		ClientReported:      true,
		ClientQueuedBatches: -5,
		ReceiptCount:        0,
	})
	if got != DiagnosticStateNone {
		t.Fatalf("state = %q, want %q", got, DiagnosticStateNone)
	}
}
