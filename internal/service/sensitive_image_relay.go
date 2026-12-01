package service

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"
)

// 敏感图片送检的「临时中转」存储。
//
// # 为什么需要它
//
// 上游 UAPI 图片检测的 `url` 模式由上游自己去抓图，因此不受网关 10 MiB
// 请求体限制（实测 200 MB 仍可用）。但工单图片是**加密私有存储**，上游抓不到。
// 于是 url 模式必须配一个「这道工序期间才存在」的公网地址：先把字节挂到中转，
// 生成一个不可猜的 token，把地址交给上游，抓完即失效。
//
// # 为什么不用签名 URL 直接读 ticket_attachments
//
// 上传路径的审核发生在**落库之前**（StoreTicketAttachmentWithDB 先审核再 INSERT），
// 那一刻还没有附件行可签。所以必须有一份独立的、短命的字节暂存。
//
// # 安全边界（三条，缺一不可）
//
//  1. **token 不可猜**：32 字节 crypto/rand 十六进制，不是自增 ID、不是哈希前缀。
//  2. **短命**：TTL 到期即删；读取次数也有上限，防止 token 被反复利用。
//  3. **只出字节**：路由只回 Content-Type 与字节正文，不回任何元数据（附件 ID、
//     工单 ID、SHA256 都不出），泄漏面仅限「这次审核的这张图」。
//
// # 已知限制
//
// 内存实现 ⇒ **多实例部署时**，上游抓图可能落到没有该 token 的实例上而 404。
// 该通道默认关闭（需管理员显式配置公网域名），且失败会落
// SENSITIVE_IMAGE_RELAY_UNAVAILABLE 诊断码而不是静默成败，可据此发现部署问题。
const (
	sensitiveImageRelayTTL       = 3 * time.Minute
	sensitiveImageRelayMaxBytes  = 64 * 1024 * 1024
	sensitiveImageRelayTokenSize = 32
	// sensitiveImageRelayMaxReads 允许上游重复抓取几次（重试、预检 HEAD 等），
	// 超限即失效。取 5 是因为「抓一次 + 少量重试」足够，再多只会放大暴露窗口。
	sensitiveImageRelayMaxReads = 5
	// sensitiveImageRelaySweepEvery 是清扫节流：每次发布顺带清一次过期项，
	// 但最多每 30 秒清一次，避免高频上传时反复遍历整个 map。
	sensitiveImageRelaySweepEvery = 30 * time.Second
)

var (
	// ErrSensitiveImageRelayUnavailable 表示中转暂存不可用（不存在/过期/超次数/体积超限）。
	ErrSensitiveImageRelayUnavailable = errors.New("敏感图片中转地址不可用")
)

type sensitiveImageRelayEntry struct {
	data        []byte
	contentType string
	expiresAt   time.Time
	reads       int
}

type sensitiveImageRelayStore struct {
	mu        sync.Mutex
	entries   map[string]*sensitiveImageRelayEntry
	lastSweep time.Time
}

var sensitiveImageRelay = &sensitiveImageRelayStore{entries: make(map[string]*sensitiveImageRelayEntry)}

// PublishSensitiveImageRelay 暂存一份图片字节，返回不可猜的 token。
//
// 调用方拿到 token 后自行拼成公网地址交给上游。token 本身不含任何业务信息，
// 也不要写进日志 —— 它在 TTL 内等同于一次性读权限。
func PublishSensitiveImageRelay(data []byte, contentType string) (string, error) {
	if len(data) == 0 {
		return "", ErrSensitiveImageRelayUnavailable
	}
	if len(data) > sensitiveImageRelayMaxBytes {
		return "", ErrSensitiveImageRelayUnavailable
	}
	raw := make([]byte, sensitiveImageRelayTokenSize)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := hex.EncodeToString(raw)
	now := time.Now()
	entry := &sensitiveImageRelayEntry{
		// 拷贝一份：调用方持有的切片可能被复用（例如上传路径的 safe 缓冲区）。
		data:        append([]byte(nil), data...),
		contentType: strings.TrimSpace(contentType),
		expiresAt:   now.Add(sensitiveImageRelayTTL),
	}

	sensitiveImageRelay.mu.Lock()
	defer sensitiveImageRelay.mu.Unlock()
	sensitiveImageRelay.sweepLocked(now)
	sensitiveImageRelay.entries[token] = entry
	return token, nil
}

// TakeSensitiveImageRelay 取出并计数一次读取。
//
// 不在第一次读取时就删除：上游可能先 HEAD 探测再 GET 正文，
// 也可能因网络抖动重试一次。用「次数上限 + TTL」比「一次性」更贴合真实调用。
func TakeSensitiveImageRelay(token string) ([]byte, string, error) {
	trimmed := strings.TrimSpace(token)
	if trimmed == "" {
		return nil, "", ErrSensitiveImageRelayUnavailable
	}
	now := time.Now()
	sensitiveImageRelay.mu.Lock()
	defer sensitiveImageRelay.mu.Unlock()
	entry, ok := sensitiveImageRelay.entries[trimmed]
	if !ok {
		return nil, "", ErrSensitiveImageRelayUnavailable
	}
	if now.After(entry.expiresAt) || entry.reads >= sensitiveImageRelayMaxReads {
		delete(sensitiveImageRelay.entries, trimmed)
		return nil, "", ErrSensitiveImageRelayUnavailable
	}
	entry.reads++
	return entry.data, entry.contentType, nil
}

// ReleaseSensitiveImageRelay 立即作废一个 token（送检结束后调用，不必等 TTL）。
func ReleaseSensitiveImageRelay(token string) {
	trimmed := strings.TrimSpace(token)
	if trimmed == "" {
		return
	}
	sensitiveImageRelay.mu.Lock()
	defer sensitiveImageRelay.mu.Unlock()
	delete(sensitiveImageRelay.entries, trimmed)
}

// ResetSensitiveImageRelayForTest 清空中转存储（仅测试用）。
func ResetSensitiveImageRelayForTest() {
	sensitiveImageRelay.mu.Lock()
	defer sensitiveImageRelay.mu.Unlock()
	sensitiveImageRelay.entries = make(map[string]*sensitiveImageRelayEntry)
	sensitiveImageRelay.lastSweep = time.Time{}
}

// sweepLocked 清掉过期项。调用方必须已持锁。
func (s *sensitiveImageRelayStore) sweepLocked(now time.Time) {
	if now.Sub(s.lastSweep) < sensitiveImageRelaySweepEvery {
		return
	}
	s.lastSweep = now
	for token, entry := range s.entries {
		if now.After(entry.expiresAt) || entry.reads >= sensitiveImageRelayMaxReads {
			delete(s.entries, token)
		}
	}
}

// SensitiveImageRelayAddress 拼出上游可抓的公网地址。
//
// 路径固定为 /api/public/sensitive-image-relay/<token>，与 router 注册的公开路由一致。
// baseURL 已由 GetSensitiveImageRequestBaseURLWithDB 规范化（无末尾斜杠、无路径）。
func SensitiveImageRelayAddress(baseURL string, token string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" || token == "" {
		return ""
	}
	return base + "/api/public/sensitive-image-relay/" + token
}
