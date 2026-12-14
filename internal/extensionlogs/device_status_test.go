package extensionlogs

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 设备级诊断状态（D04 阶段 (a)）的判据。
//
// 用户要求管理端区分「未产生 / 待上传 / 上传失败 / 已接收」四态，本轮只交付
// (a)：**纯服务端能证明的状态**。「待上传」只有客户端知道（数据还在本地队列里，
// 服务端零信息源），必须等 (b) 那个「只报状态不报内容」的上报通道。
//
// 所以这一层只输出三个值：received / none / unknown。最后那个是本轮最容易做错的
// 地方：把「没记录」直接显示成「未产生」，会让升级过渡期里的老用户被误判。
const (
	devA = "aaaaaaaa-1111-4222-8333-444444444444"
	devB = "bbbbbbbb-1111-4222-8333-555555555555"
)

// 一台有回执的设备 → received，并带上最近一次接收时间。
func TestSummarizeDeviceStatusReportsReceived(t *testing.T) {
	rows := SummarizeDeviceStatus([]DiagnosticReceiptRow{
		{Session: Session{DeviceID: devA, Mode: ModeExtension}, ReceivedAt: "2026-11-30 09:00:00"},
	})
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1: %+v", len(rows), rows)
	}
	if rows[0].DeviceID != devA {
		t.Fatalf("deviceID = %q, want %q", rows[0].DeviceID, devA)
	}
	if rows[0].State != DiagnosticStateReceived {
		t.Fatalf("state = %q, want %q", rows[0].State, DiagnosticStateReceived)
	}
	if rows[0].LastReceivedAt != "2026-11-30 09:00:00" {
		t.Fatalf("lastReceivedAt = %q, want the persisted receive time", rows[0].LastReceivedAt)
	}
	if rows[0].ReceiptCount != 1 {
		t.Fatalf("receiptCount = %d, want 1", rows[0].ReceiptCount)
	}
}

// 空输入 → 空切片。不能凭空造设备行：管理端不该列出根本不存在的硬件。
func TestSummarizeDeviceStatusReturnsNothingForNoEntries(t *testing.T) {
	rows := SummarizeDeviceStatus(nil)
	if len(rows) != 0 {
		t.Fatalf("rows = %d, want 0: %+v", len(rows), rows)
	}
}

// 同一设备两个模式 → 合成一行，receiptCount 相加，mode 清空。
//
// 为什么 mode 要清空：合并行同时代表 extension 与 native_exam，自称属于其中
// 一个就是错的 —— 保留原值会让管理端显示「这台机器是 extension 模式」，
// 而它其实两种模式都跑过。
func TestSummarizeDeviceStatusAggregatesModesPerDevice(t *testing.T) {
	rows := SummarizeDeviceStatus([]DiagnosticReceiptRow{
		{Session: Session{DeviceID: devA, Mode: ModeExtension}, ReceivedAt: "2026-11-30 09:00:00"},
		{Session: Session{DeviceID: devA, Mode: ModeExam}, ReceivedAt: "2026-11-30 09:30:00"},
	})
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1 merged device row: %+v", len(rows), rows)
	}
	if rows[0].ReceiptCount != 2 {
		t.Fatalf("receiptCount = %d, want 2 across modes", rows[0].ReceiptCount)
	}
	if rows[0].Mode != "" {
		t.Fatalf("mode = %q, want empty for a cross-mode merged row", rows[0].Mode)
	}
	// 最近接收时间必须取两个中的后者 —— 只断言非空会让「取第一个」也绿。
	if rows[0].LastReceivedAt != "2026-11-30 09:30:00" {
		t.Fatalf("lastReceivedAt = %q, want the later of the two", rows[0].LastReceivedAt)
	}
}

// 单模式设备保留 mode；两台设备按 DeviceID 稳定排序。
//
// 排序断言用「给乱序输入、断言确定输出」的写法：只断言「有几行」的话，
// 把 sort 整段删掉也能过。
func TestSummarizeDeviceStatusKeepsSingleModeAndSortsStably(t *testing.T) {
	rows := SummarizeDeviceStatus([]DiagnosticReceiptRow{
		{Session: Session{DeviceID: devB, Mode: ModeExam}, ReceivedAt: "2026-11-30 09:00:00"},
		{Session: Session{DeviceID: devA, Mode: ModeExtension}, ReceivedAt: "2026-11-30 08:00:00"},
	})
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2: %+v", len(rows), rows)
	}
	if rows[0].DeviceID != devA || rows[1].DeviceID != devB {
		t.Fatalf("order = [%q, %q], want [%q, %q]", rows[0].DeviceID, rows[1].DeviceID, devA, devB)
	}
	if rows[0].Mode != ModeExtension {
		t.Fatalf("mode = %q, want %q for a single-mode device", rows[0].Mode, ModeExtension)
	}
}

// 空 DeviceID 的行必须被丢弃，不能聚成一个 "" 设备。
func TestSummarizeDeviceStatusSkipsEmptyDeviceID(t *testing.T) {
	rows := SummarizeDeviceStatus([]DiagnosticReceiptRow{
		{Session: Session{DeviceID: "", Mode: ModeExtension}, ReceivedAt: "2026-11-30 09:00:00"},
		{Session: Session{DeviceID: devA, Mode: ModeExtension}, ReceivedAt: "2026-11-30 09:00:00"},
	})
	if len(rows) != 1 || rows[0].DeviceID != devA {
		t.Fatalf("rows = %+v, want only %q", rows, devA)
	}
}

// 只有客户端上报、零回执的设备也必须出现在结果里。
//
// 这是阶段 (b) 的核心场景：「这台机器有 3 批待上传」如果因为它没有回执
// 就不出现在列表里，那阶段 (b) 等于白做 —— 管理员看到的仍是「什么都没有」。
func TestSummarizeDeviceStatusWithReportsIncludesReportedOnlyDevice(t *testing.T) {
	rows := SummarizeDeviceStatusWithReports(nil, map[string]ClientStatusReport{
		devA: {QueuedBatches: 3, LastError: "network.timeout"},
	})
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1 reported-only device: %+v", len(rows), rows)
	}
	if rows[0].DeviceID != devA {
		t.Fatalf("deviceID = %q, want %q", rows[0].DeviceID, devA)
	}
	if rows[0].State != "failed" {
		t.Fatalf("state = %q, want %q", rows[0].State, "failed")
	}
	if rows[0].ReceiptCount != 0 {
		t.Fatalf("receiptCount = %d, want 0", rows[0].ReceiptCount)
	}
}

// 有回执 + 有上报 → 该设备只出现一行，且状态以服务端回执为准。
//
// 这条防的是「两条来源各插一行」的实现：那会让同一台机器在列表里出现两次，
// 管理员会以为有两台设备。
func TestSummarizeDeviceStatusWithReportsDoesNotDuplicateReportedDevice(t *testing.T) {
	rows := SummarizeDeviceStatusWithReports(
		[]DiagnosticReceiptRow{
			{Session: Session{DeviceID: devA, Mode: ModeExtension}, ReceivedAt: "2026-11-30 09:00:00"},
		},
		map[string]ClientStatusReport{devA: {QueuedBatches: 2}},
	)
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want exactly 1 merged row: %+v", len(rows), rows)
	}
	if rows[0].State != DiagnosticStateReceived {
		t.Fatalf("state = %q, want %q — 服务端已有回执时以服务端为准", rows[0].State, DiagnosticStateReceived)
	}
	if rows[0].ReceiptCount != 1 {
		t.Fatalf("receiptCount = %d, want 1", rows[0].ReceiptCount)
	}
}

// 上报里出现空 deviceID 时丢弃，不能聚成一台 "" 设备。
func TestSummarizeDeviceStatusWithReportsSkipsEmptyReportedDevice(t *testing.T) {
	rows := SummarizeDeviceStatusWithReports(nil, map[string]ClientStatusReport{
		"   ": {QueuedBatches: 5},
		devB:  {QueuedBatches: 1},
	})
	if len(rows) != 1 || rows[0].DeviceID != devB {
		t.Fatalf("rows = %+v, want only %q", rows, devB)
	}
}

// newPrivateStoreDir 建一个权限位满足 journal 要求的目录。
//
// 为什么不能直接 New(t.TempDir())：journal 的 path() 会拒绝权限位带组/其他
// 用户写权限的目录（防备共享目录里被替换日志）。Windows 上 t.TempDir() 返回
// 0777，于是新建的 Store 一读就报 `receipt journal requires its own private
// storage path`。
//
// 这不是本任务的缺陷 —— 同一台机器上既有的 TestProductReceiptsExpireByServerTime
// 与整套 TestReceiptJournal* 也红，属于平台差异。这里显式建 0700 子目录，
// 平台不实现 POSIX 权限位时**明确 SKIP 并说明原因**，而不是静默 pass。
func newPrivateStoreDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatalf("mkdir private store dir: %v", err)
	}
	if fi, err := os.Lstat(dir); err == nil && fi.Mode().Perm()&0077 != 0 {
		t.Skipf("platform does not enforce POSIX permission bits (dir perm=%o); "+
			"receipt journal path validation cannot be satisfied here", fi.Mode().Perm())
	}
	return dir
}

// 其他用户的回执不得泄漏到本用户的设备视图里。
//
// ⚠️ 这条走真实 Store，因此在 Windows 上会被 newPrivateStoreDir 跳过。
// 保留它的理由：owner 过滤发生在 ReadUnified 里，是聚合层之外的一环，
// 必须在真实存储上才测得到，不能靠纯函数用例代替。
func TestDeviceDiagnosticStatusIsolatesOwners(t *testing.T) {
	ctx := context.Background()
	s := New(newPrivateStoreDir(t))
	s.now = func() time.Time { return time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC) }

	mine := receiptFixtureMeta()
	mine.DeviceID = devA
	theirs := receiptFixtureMeta()
	theirs.DeviceID = devB

	if _, err := s.AppendReceipt(ctx, 41, mine, receiptFixtureBatch(701, receiptFixtureEvent(1, "2026-11-30T09:00:00.000Z"))); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AppendReceipt(ctx, 42, theirs, receiptFixtureBatch(702, receiptFixtureEvent(2, "2026-11-30T09:00:00.000Z"))); err != nil {
		t.Fatal(err)
	}

	// The receipt journal exposes pseudonyms, not raw device IDs. Keep exact,
	// independently computed expectations for both owners to detect leaks.
	for _, tc := range []struct {
		owner  int32
		device string
	}{
		{41, "h:46ac73f6294006998319d6fcb520bb0570fdc3f93f5d82e2d27498d049fc6a92"},
		{42, "h:125cf4ff4bab36ca6869740524f3fbc3d8c91d8fe74b6608e1fbc6f8bdac2df1"},
	} {
		got, err := s.DeviceStatus(ctx, tc.owner)
		if err != nil {
			t.Fatalf("DeviceStatus(owner %d): %v", tc.owner, err)
		}
		if len(got) != 1 {
			t.Fatalf("owner %d: rows = %d, want 1: %+v", tc.owner, len(got), got)
		}
		if got[0].DeviceID != tc.device {
			t.Fatalf("owner %d: deviceID = %q, want exact owner pseudonym %q", tc.owner, got[0].DeviceID, tc.device)
		}
	}
}

func TestDeviceStatusUsesOnlyUnexpiredD04SnapshotsAndReceipts(t *testing.T) {
	ctx := context.Background()
	s := New(newPrivateStoreDir(t))
	start := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	now := start
	s.now = func() time.Time { return now }
	setStatusPolicy(t, s, Policy{Enabled: true, RetentionDays: 7, MaxSize: 10})
	const owner = 91
	const maskedA = "h:46ac73f6294006998319d6fcb520bb0570fdc3f93f5d82e2d27498d049fc6a92"
	const maskedB = "h:125cf4ff4bab36ca6869740524f3fbc3d8c91d8fe74b6608e1fbc6f8bdac2df1"

	// Even a recent, explicitly recorded legacy zero cannot prove none.
	if err := s.AppendClientStatusReport(owner, devB, ClientStatusReport{QueuedBatches: 0}); err != nil {
		t.Fatal(err)
	}
	rows, err := s.DeviceStatus(ctx, owner)
	if err != nil || len(rows) != 0 {
		t.Errorf("legacy only: rows = %+v, error = %v, want no evidence", rows, err)
	}

	save := func(device string, report ClientStatusReport) {
		t.Helper()
		if accepted, err := s.SaveD04StatusSnapshot(owner, device, report); !accepted || err != nil {
			t.Fatalf("save snapshot: accepted = %v, error = %v", accepted, err)
		}
	}
	for _, tc := range []struct {
		state  string
		report ClientStatusReport
	}{
		{DiagnosticStateNone, ClientStatusReport{QueuedBatches: 0}},
		{DiagnosticStateFailed, ClientStatusReport{QueuedBatches: 3, LastError: "network.timeout"}},
		{DiagnosticStatePending, ClientStatusReport{QueuedBatches: 3}},
	} {
		save(devB, tc.report)
		rows, err = s.DeviceStatus(ctx, owner)
		want := DeviceDiagnosticStatus{DeviceID: maskedB, State: tc.state}
		if err != nil || len(rows) != 1 || rows[0] != want {
			t.Errorf("status only: rows = %+v, error = %v, want %+v", rows, err, want)
		}
	}

	meta := receiptFixtureMeta()
	meta.DeviceID = devA
	if _, err := s.AppendReceipt(ctx, owner, meta, receiptFixtureBatch(801, receiptFixtureEvent(1, "2026-11-30T09:00:00.000Z"))); err != nil {
		t.Fatal(err)
	}
	save(devA, ClientStatusReport{QueuedBatches: 2, LastError: "network.timeout"})
	rows, err = s.DeviceStatus(ctx, owner)
	if err != nil || len(rows) != 2 || rows[0].DeviceID != maskedB || rows[0].State != DiagnosticStatePending ||
		rows[1].DeviceID != maskedA || rows[1].State != DiagnosticStateReceived || rows[1].ReceiptCount != 1 || rows[1].LastReceivedAt == "" {
		t.Errorf("merged devices = %+v, error = %v, want unique pseudonyms with receipt taking precedence", rows, err)
	}

	// Without any write or sweep, the read must stop using the expired
	// snapshot. A still-fresh legacy row cannot stand in for it.
	now = start.Add(24 * time.Hour)
	rows, err = s.DeviceStatus(ctx, owner)
	if err != nil || len(rows) != 1 || rows[0].DeviceID != maskedA || rows[0].State != DiagnosticStateReceived {
		t.Errorf("after expiry: rows = %+v, error = %v, want only the receipt-backed device", rows, err)
	}
}

// The real-store test requires POSIX permissions. Keep the data-source guard
// runnable even on platforms where that test is skipped.
func TestDeviceStatusSourceUsesApprovedSnapshots(t *testing.T) {
	raw, err := os.ReadFile("device_status.go")
	if err != nil {
		t.Fatal(err)
	}
	_, body, found := strings.Cut(string(raw), "func (s *Store) DeviceStatus(")
	if !found {
		t.Fatal("DeviceStatus not found in device_status.go")
	}
	body, _, _ = strings.Cut(body, "\nfunc ")
	if !strings.Contains(body, "D04StatusSnapshots(") || strings.Contains(body, "ClientStatusReports(") {
		t.Error("DeviceStatus must use D04 snapshots and never legacy client status")
	}
	if !strings.Contains(body, "SummarizeDeviceStatusWithReports(") {
		t.Error("DeviceStatus must merge approved reports with receipt evidence")
	}
}
