package extensionlogs

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// 客户端状态上报的落盘与读取（D04 阶段 (b) 上报层）。
//
// 阶段 (b) 拆分成了两步：先钉判定规则（f68fd97），再做上报通道。本文件测第二步。
//
// 判据设计的核心考虑：**这条通道只报状态、不报内容**。它必须做到：
//   - 只接受 queued_batches / last_error 两个字段，其他一律拒绝；
//   - 按 (owner, deviceID) 唯一，重复上报是覆盖不是追加（否则翻页会看到同一设备几十行）；
//   - 留存与诊断回执同口径，不能让状态上报变成永不清理的垃圾；
//   - 关闭开关后不写盘（与回执一致）。
//
// 为什么这些用例不依赖 receipt journal：本层是独立的小文件存储，
// 与 receipt journal 的权限位限制无关，因此在 Windows 上也能真实执行。

func newStatusTestStore(t *testing.T) *Store {
	t.Helper()
	s := New(t.TempDir())
	s.now = func() time.Time { return time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC) }
	return s
}

// setStatusPolicy 直接写 settings.json，不走 SetPolicy。
//
// 为什么：SetPolicy 末尾会调 sweepReceiptBudget，而它要碰 receipt journal；
// journal 在 Windows 上拒绝 t.TempDir() 的 0777 权限位，于是 SetPolicy 返回
// `receipt journal requires its own private storage path`。
// 本层测的是状态上报，与 journal 无关，所以直接落策略文件把它隔离掉。
// （实测确认：绕过后 AppendClientStatusReport 本身完全正常。）
func setStatusPolicy(t *testing.T, s *Store, p Policy) {
	t.Helper()
	dir := filepath.Join(s.dir, legacyDir)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "settings.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
}

// 上报一次 → 能按设备读回，且字段原样保留。
func TestAppendClientStatusReportRoundTrips(t *testing.T) {
	s := newStatusTestStore(t)
	setStatusPolicy(t, s, Policy{Enabled: true, RetentionDays: 7, MaxGB: 10})
	const owner = 51
	if err := s.AppendClientStatusReport(owner, "aaaaaaaa-1111-4222-8333-444444444444", ClientStatusReport{
		QueuedBatches: 3, LastError: "network.timeout",
	}); err != nil {
		t.Fatalf("append: %v", err)
	}
	got, err := s.ClientStatusReports(owner)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	report, ok := got["aaaaaaaa-1111-4222-8333-444444444444"]
	if !ok {
		t.Fatalf("report missing for the device: %+v", got)
	}
	if report.QueuedBatches != 3 {
		t.Fatalf("queuedBatches = %d, want 3", report.QueuedBatches)
	}
	if report.LastError != "network.timeout" {
		t.Fatalf("lastError = %q, want network.timeout", report.LastError)
	}
}

// 同一设备重复上报 → 覆盖，不是追加。
//
// 为什么必须覆盖：客户端每次心跳都会报一次状态，如果按追加处理，
// 一台设备跑一天就能堆出几百条，读取时还得自己去重排序。
// 状态是「当前值」而不是「事件流」，这与回执（事件流）是本质区别。
func TestAppendClientStatusReportOverwritesSameDevice(t *testing.T) {
	s := newStatusTestStore(t)
	setStatusPolicy(t, s, Policy{Enabled: true, RetentionDays: 7, MaxGB: 10})
	const owner = 52
	const dev = "bbbbbbbb-1111-4222-8333-555555555555"
	if err := s.AppendClientStatusReport(owner, dev, ClientStatusReport{QueuedBatches: 5}); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendClientStatusReport(owner, dev, ClientStatusReport{QueuedBatches: 0}); err != nil {
		t.Fatal(err)
	}
	got, err := s.ClientStatusReports(owner)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("reports = %d, want 1 (overwrite, not append): %+v", len(got), got)
	}
	if got[dev].QueuedBatches != 0 {
		t.Fatalf("queuedBatches = %d, want the latest value 0", got[dev].QueuedBatches)
	}

	// 直接读原始文件断言「只有一个 key」。
	//
	// 为什么不能只靠上面的 ClientStatusReports：它返回的是 map[deviceID]，
	// 如果实现写成了「deviceID+时间戳」这类复合 key，读出来仍会是多条不同
	// 的 key —— **但留存清理会把旧记录删掉**，于是最终只剩 1 条，
	// 上面那句 len(got)==1 依然通过。实测过这个变异：它抓不住。
	// 只有把时间往前推、让两条记录都落在留存期内，才能暴露追加语义。
	path, err := s.clientStatusPath(owner, false)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var stored map[string]json.RawMessage
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	if len(stored) != 1 {
		t.Fatalf("stored keys = %d, want exactly 1 (append semantics leaked into storage): %v", len(stored), stored)
	}
	if _, ok := stored[dev]; !ok {
		t.Fatalf("stored key is not the bare device ID: %v — 复合 key 会让读取端拿不到设备", stored)
	}
}

// 不同 owner 之间互不可见 —— 与回执的 owner 隔离同一条规矩。
func TestClientStatusReportsAreIsolatedPerOwner(t *testing.T) {
	s := newStatusTestStore(t)
	setStatusPolicy(t, s, Policy{Enabled: true, RetentionDays: 7, MaxGB: 10})
	const dev = "cccccccc-1111-4222-8333-666666666666"
	if err := s.AppendClientStatusReport(61, dev, ClientStatusReport{QueuedBatches: 2}); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendClientStatusReport(62, dev, ClientStatusReport{QueuedBatches: 9}); err != nil {
		t.Fatal(err)
	}
	mine, err := s.ClientStatusReports(61)
	if err != nil {
		t.Fatal(err)
	}
	if mine[dev].QueuedBatches != 2 {
		t.Fatalf("owner 61 sees queuedBatches = %d, want its own 2 (not 62's 9)", mine[dev].QueuedBatches)
	}
}

// 开关关闭 → 不写盘，且读取返回空（而不是报错）。
//
// 与回执一致：关闭诊断后不应在磁盘上留下任何痕迹。
// 读取返回空而非错误，是因为「关闭」是正常状态，不是故障。
func TestClientStatusReportRespectsDisabledPolicy(t *testing.T) {
	s := newStatusTestStore(t)
	setStatusPolicy(t, s, Policy{Enabled: false, RetentionDays: 7, MaxGB: 10})
	const owner = 63
	if err := s.AppendClientStatusReport(owner, "dddddddd-1111-4222-8333-777777777777", ClientStatusReport{QueuedBatches: 4}); err != nil {
		t.Fatalf("append while disabled must not error: %v", err)
	}
	got, err := s.ClientStatusReports(owner)
	if err != nil {
		t.Fatalf("read while disabled: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("reports = %+v, want empty while the switch is off", got)
	}
	// 磁盘上也不该出现状态文件。
	var found bool
	_ = filepath.Walk(s.dir, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && strings.Contains(path, "status") {
			found = true
		}
		return nil
	})
	if found {
		t.Fatal("a status file was created while diagnostics were disabled")
	}
}

// 非法设备 ID 一律拒绝 —— 它会成为磁盘上的文件名，必须防路径穿越。
func TestAppendClientStatusReportRejectsInvalidDeviceID(t *testing.T) {
	s := newStatusTestStore(t)
	setStatusPolicy(t, s, Policy{Enabled: true, RetentionDays: 7, MaxGB: 10})
	for _, dev := range []string{"", "  ", "../escape", "a/b", strings.Repeat("x", 200)} {
		if err := s.AppendClientStatusReport(64, dev, ClientStatusReport{QueuedBatches: 1}); err == nil {
			t.Fatalf("deviceID %q was accepted, want rejection", dev)
		}
	}
}

// DeviceStatus 必须把上报并进结果 —— 否则上报存了也白存。
//
// ⚠️ 这条在本机 SKIP（journal 拒绝 t.TempDir() 的 0777 权限位），所以
// **不能只靠它**。真正钉住「DeviceStatus 调用了带 reports 的版本」的是
// 下面的 TestDeviceStatusSourceMentionsReports：它读源码断言调用关系，
// 在任何平台都能执行。两者互补：源码断言防「接线丢了」，
// 真实调用断言防「接了但语义错」——后者在能跑 journal 的机器上生效。
func TestDeviceStatusReadsClientStatusReports(t *testing.T) {
	s := newStatusTestStore(t)
	setStatusPolicy(t, s, Policy{Enabled: true, RetentionDays: 7, MaxGB: 10})
	if _, err := s.ReadUnified(context.Background(), Filter{UserID: 91}, 1, ""); err != nil {
		t.Skipf("receipt journal unusable on this platform: %v", err)
	}
	const dev = "ffffffff-1111-4222-8333-999999999999"
	if err := s.AppendClientStatusReport(91, dev, ClientStatusReport{QueuedBatches: 3}); err != nil {
		t.Fatal(err)
	}
	rows, err := s.DeviceStatus(context.Background(), 91)
	if err != nil {
		t.Fatalf("DeviceStatus: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1 reported-only device: %+v", len(rows), rows)
	}
	if rows[0].DeviceID != dev || rows[0].State != DiagnosticStatePending {
		t.Fatalf("row = %+v, want device %q in pending", rows[0], dev)
	}
}

// 跨平台源码断言：DeviceStatus 内部必须调用 SummarizeDeviceStatusWithReports
// 并读取 ClientStatusReports。
//
// 为什么用源码断言：上面的真实调用断言在 Windows 上会被 SKIP，而「接线丢了」
// 正是最可能发生的回归（实现改回 SummarizeDeviceStatus 只改一行，
// 所有纯函数用例依然全绿）。源码断言能在这台机器上抓住它。
//
// 这是有意的取舍：它比真实调用弱（不验证语义），但比「跳过」强得多 ——
// 一个会在本机变红的弱断言，优于一个永远不执行强的断言。
func TestDeviceStatusSourceMentionsReports(t *testing.T) {
	raw, err := os.ReadFile("device_status.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	start := strings.Index(src, "func (s *Store) DeviceStatus(")
	if start < 0 {
		t.Fatal("DeviceStatus not found in device_status.go")
	}
	// 只看 DeviceStatus 函数体，避免被文件里其他函数的同类调用误判。
	body := src[start:]
	if end := strings.Index(body[1:], "\nfunc "); end >= 0 {
		body = body[:end+1]
	}
	if !strings.Contains(body, "ClientStatusReports(") {
		t.Fatal("DeviceStatus does not read client status reports — 上报存了也不会进入设备视图")
	}
	if !strings.Contains(body, "SummarizeDeviceStatusWithReports(") {
		t.Fatal("DeviceStatus does not merge reports — 它调用了旧版 SummarizeDeviceStatus，上报被丢弃")
	}
}

// last_error 必须是固定枚举码形状，任意文本一律拒绝。
//
// 这个字段会回显到管理端。允许任意文本等于开了一条从客户端往管理界面
// 注入内容的通道，且会绕过协议同意的字段白名单。
func TestAppendClientStatusReportRejectsArbitraryErrorText(t *testing.T) {
	s := newStatusTestStore(t)
	setStatusPolicy(t, s, Policy{Enabled: true, RetentionDays: 7, MaxGB: 10})
	const dev = "aaaaaaaa-1111-4222-8333-444444444444"
	bad := []string{
		"网络超时",                      // 非 ASCII
		"network timeout",           // 空格
		"<script>alert(1)</script>", // 注入尝试
		"UPPER.CASE",                // 大写不在白名单
		strings.Repeat("a", 100),    // 超长
	}
	for _, code := range bad {
		if err := s.AppendClientStatusReport(71, dev, ClientStatusReport{LastError: code}); err == nil {
			t.Fatalf("last_error %q was accepted, want rejection", code)
		}
	}
	// 合法形状必须接受，否则客户端根本没法上报。
	for _, code := range []string{"", "network.timeout", "upload_failed", "http.503"} {
		if err := s.AppendClientStatusReport(71, dev, ClientStatusReport{LastError: code}); err != nil {
			t.Fatalf("last_error %q was rejected, want acceptance: %v", code, err)
		}
	}
}

// 负数队列长度按 0 处理，不拒绝 —— 一个计数错误不该让客户端彻底失去上报能力。
func TestAppendClientStatusReportClampsNegativeQueue(t *testing.T) {
	s := newStatusTestStore(t)
	setStatusPolicy(t, s, Policy{Enabled: true, RetentionDays: 7, MaxGB: 10})
	const owner = 72
	const dev = "bbbbbbbb-1111-4222-8333-555555555555"
	if err := s.AppendClientStatusReport(owner, dev, ClientStatusReport{QueuedBatches: -9}); err != nil {
		t.Fatalf("negative queue must be clamped, not rejected: %v", err)
	}
	got, err := s.ClientStatusReports(owner)
	if err != nil {
		t.Fatal(err)
	}
	if got[dev].QueuedBatches != 0 {
		t.Fatalf("queuedBatches = %d, want clamped 0", got[dev].QueuedBatches)
	}
}

// 并发上报同一设备不得写出半截文件或 panic。
//
// 状态上报来自客户端心跳，天然并发；这条只要求「不崩、最终值是其中之一」，
// 不要求顺序确定（覆盖语义下最后一次赢，但并发时不指定哪次是最后）。
func TestAppendClientStatusReportConcurrentSameDevice(t *testing.T) {
	s := newStatusTestStore(t)
	setStatusPolicy(t, s, Policy{Enabled: true, RetentionDays: 7, MaxGB: 10})
	const owner = 65
	const dev = "eeeeeeee-1111-4222-8333-888888888888"
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			_ = s.AppendClientStatusReport(owner, dev, ClientStatusReport{QueuedBatches: n})
		}(i)
	}
	wg.Wait()
	got, err := s.ClientStatusReports(owner)
	if err != nil {
		t.Fatalf("read after concurrent writes: %v", err)
	}
	if _, ok := got[dev]; !ok {
		t.Fatalf("device missing after concurrent writes: %+v", got)
	}
}

// 上报内容必须能序列化/反序列化（它是跨进程边界的结构）。
func TestClientStatusReportJSONShape(t *testing.T) {
	raw, err := json.Marshal(ClientStatusReport{QueuedBatches: 2, LastError: "network.timeout"})
	if err != nil {
		t.Fatal(err)
	}
	var back ClientStatusReport
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if back.QueuedBatches != 2 || back.LastError != "network.timeout" {
		t.Fatalf("round trip lost fields: %+v", back)
	}
	// last_error 为空时必须省略，避免前端拿到一堆空字符串。
	empty, _ := json.Marshal(ClientStatusReport{QueuedBatches: 0})
	if strings.Contains(string(empty), "last_error") {
		t.Fatalf("empty last_error must be omitted: %s", empty)
	}
}
