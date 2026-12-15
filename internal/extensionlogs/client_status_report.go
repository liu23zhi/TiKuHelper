package extensionlogs

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// 客户端状态上报的存储（D04 阶段 (b) 上报层）。
//
// # 为什么单独一个小文件而不是塞进 receipt journal
//
// 两者的语义方向相反，混在一起会让两边都变形：
//
//	回执（journal）    —— 服务端**已经收到内容**，是事件流，只追加
//	状态上报（本文件）—— 客户端**还没传成**，是当前值，按设备覆盖
//
// 把「当前值」存进「只追加的事件流」会得到每台设备几百行的历史，
// 读取时还要自己去重排序；反过来把事件流压成当前值会丢回执的审计价值。
//
// 因此本层是独立的小文件（每 owner 一份 JSON），与 journal 的权限位限制无关，
// 也因此能在 Windows 上被真实测试执行。

// ErrClientStatusReport 表示上报内容不合法。
var ErrClientStatusReport = errors.New("client status report is invalid")

// clientStatusFileName 是单个 owner 的状态文件名。
//
// 与回执放在同一个 .diagnostic-receipts 目录下，好处是清理与留存口径
// 天然一致；坏处是名字必须与回执的命名空间不冲突，故用独立前缀。
const clientStatusFileName = "status-reports.json"

// A server-owned marker, never part of the request or consent contract. Old
// status snapshots could represent missing queue evidence as an explicit zero.
const clientStatusEvidenceVersion = 1

// clientStatusRecord 是落盘结构：设备 ID → 上报内容 + 接收时间。
//
// 带 ReceivedAt 是为了让留存清理能按服务端时间删，而不是信客户端时钟。
type clientStatusRecord struct {
	QueuedBatches   int       `json:"queued_batches"`
	LastError       string    `json:"last_error,omitempty"`
	ReceivedAt      time.Time `json:"received_at"`
	EvidenceVersion int       `json:"evidence_version"`
}

// AppendClientStatusReport 记录一台设备的最新状态上报。
//
// 语义是**覆盖**：状态是「当前值」不是「事件流」。客户端每次心跳都会报一次，
// 若按追加处理，一台设备跑一天就能堆出几百条，读取时还得自己去重。
//
// 关闭诊断时不写盘，且**不返回错误** —— 对客户端来说「关闭」是正常结果，
// 报错会让人以为上报失败了、从而无限重试。
func (s *Store) AppendClientStatusReport(owner int32, deviceID string, report ClientStatusReport) error {
	deviceID = strings.TrimSpace(deviceID)
	// 设备 ID 会成为落盘的 key，必须先按既有规则校验：
	// 它是外部输入，直接当文件名用会构成路径穿越。
	if owner <= 0 || !validDevice(deviceID) {
		return ErrClientStatusReport
	}
	// 负数是脏数据：按 0 处理而不是拒绝。拒绝会让客户端因为一个计数错误
	// 而完全失去上报能力，那比接受一个不精确的值更糟。
	if report.QueuedBatches < 0 {
		report.QueuedBatches = 0
	}
	// last_error 只允许固定枚举码，而非仅限制字符形状。
	if !ValidClientStatusError(report.LastError) {
		return ErrClientStatusReport
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.policy()
	if err != nil {
		return err
	}
	if !p.Enabled {
		return nil
	}
	records, err := s.readClientStatusFile(owner)
	if err != nil {
		return err
	}
	records[deviceID] = clientStatusRecord{
		QueuedBatches:   report.QueuedBatches,
		LastError:       report.LastError,
		ReceivedAt:      s.now().UTC(),
		EvidenceVersion: clientStatusEvidenceVersion,
	}
	// 顺带清掉超过留存期的记录：状态文件是「当前值」，
	// 一台几个月没出现的设备不该永久占着一行。
	cut := p.cutoff(s.now().UTC())
	for id, rec := range records {
		if !rec.ReceivedAt.After(cut) {
			delete(records, id)
		}
	}
	return s.writeClientStatusFile(owner, records)
}

// ClientStatusReports 读取某个 owner 下所有设备的当前状态。
//
// 关闭诊断时返回空 map 而不是错误：关闭是正常状态，不是故障。
func (s *Store) ClientStatusReports(owner int32) (map[string]ClientStatusReport, error) {
	out := map[string]ClientStatusReport{}
	if owner <= 0 {
		return out, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.policy()
	if err != nil {
		return out, err
	}
	if !p.Enabled {
		return out, nil
	}
	records, err := s.readClientStatusFile(owner)
	if err != nil {
		return out, err
	}
	// Apply the TTL to reads even if this owner never writes again. Do not
	// rewrite historical files, treat unmarked reports as evidence, or
	// surface unrecognized error strings.
	cut := p.cutoff(s.now().UTC())
	for id, rec := range records {
		if rec.EvidenceVersion != clientStatusEvidenceVersion || !validDevice(id) || !rec.ReceivedAt.After(cut) {
			continue
		}
		if !ValidClientStatusError(rec.LastError) {
			rec.LastError = ""
		}
		out[id] = ClientStatusReport{QueuedBatches: max(rec.QueuedBatches, 0), LastError: rec.LastError}
	}
	return out, nil
}

// clientStatusPath 返回该 owner 的状态文件路径。
//
// 目录权限沿用 journal 的约定（0700）；文件本身 0600。
// 注意 create 只影响目录，不存在时返回「文件不存在」由调用方处理。
func (s *Store) clientStatusPath(owner int32, create bool) (string, error) {
	if s.dir == "" {
		return "", ErrClientStatusReport
	}
	name := filepath.Join("client", "status", ownerFileName(owner, clientStatusFileName))
	if err := validateDiagnosticPath(s.dir, name, true); err != nil {
		return "", err
	}
	dir := filepath.Join(s.dir, "client", "status")
	if create {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return "", err
		}
	}
	return filepath.Join(s.dir, name), nil
}

// ownerFileName 把 owner 编进文件名，避免不同 owner 抢同一个文件。
func ownerFileName(owner int32, name string) string {
	return itoa32(owner) + "-" + name
}

func itoa32(v int32) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [12]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// readClientStatusFile 读该 owner 的状态文件；不存在时返回空 map。
func (s *Store) readClientStatusFile(owner int32) (map[string]clientStatusRecord, error) {
	records := map[string]clientStatusRecord{}
	path, err := s.clientStatusPath(owner, false)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return records, nil
	}
	if err != nil {
		return nil, err
	}
	// 损坏的文件按空处理而不是报错：状态上报是辅助信息，
	// 它坏掉不该让整个设备视图不可用。
	if err := json.Unmarshal(raw, &records); err != nil || records == nil {
		return map[string]clientStatusRecord{}, nil
	}
	return records, nil
}

// writeClientStatusFile 原子写：先写临时文件再 rename。
//
// 必须原子 —— 客户端心跳是并发的，读到半截 JSON 会让整份状态丢失
// （上面把解析失败当空处理，于是「半个文件」等于「全部清空」）。
func (s *Store) writeClientStatusFile(owner int32, records map[string]clientStatusRecord) error {
	path, err := s.clientStatusPath(owner, true)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(records)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ValidClientStatusError allows only the finite status error vocabulary.
// The empty code explicitly represents no failed upload.
func ValidClientStatusError(code string) bool {
	switch code {
	case "", "network.timeout", "network.offline", "runtime.error", "sync.failed":
		return true
	default:
		return false
	}
}
