// Package proxysource defines the proxy policy shared by Go and Nginx.
package proxysource

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

const SettingKey = "trusted_proxies"

// ErrInvalidPolicy distinguishes malformed or disallowed stored proxy rules
// from database connectivity errors so callers can degrade read-only views
// without weakening fail-closed ingress enforcement.
var ErrInvalidPolicy = errors.New("可信代理配置无效")

// Normalize returns explicit entries only. Do not add compatibility networks
// here: they never authorize HTTPS forwarding or agreement audit sources.
func Normalize(values []string) ([]string, error) {
	raw := strings.TrimSpace(strings.Join(values, "\n"))
	if raw == "" || strings.EqualFold(raw, "none") {
		return []string{}, nil
	}
	for _, token := range strings.Split(raw, ",") {
		if strings.TrimSpace(token) == "" {
			return nil, fmt.Errorf("%w: 可信代理包含空条目", ErrInvalidPolicy)
		}
	}
	entries, invalid := parseTrustedProxyEntries(raw)
	if len(invalid) > 0 || len(entries) == 0 {
		return nil, fmt.Errorf("%w: 请输入有效的可信代理 IP、CIDR 或地址范围", ErrInvalidPolicy)
	}
	explicit, err := validatePrefixes(strings.Join(entries, ","))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidPolicy, err)
	}
	return unique(explicit), nil
}

func unique(entries []string) []string {
	seen := make(map[string]bool, len(entries))
	result := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !seen[entry] {
			seen[entry] = true
			result = append(result, entry)
		}
	}
	return result
}

// ClientRanges preserves legacy XFF handling only after a successful read.
func ClientRanges(explicit []string) []string {
	if len(explicit) == 0 {
		return []string{trustAllProxiesIPv4, trustAllProxiesIPv6}
	}
	return unique(append(append([]string{}, explicit...), defaultTrustedProxies...))
}

func Load(db *gorm.DB) ([]string, error) {
	if db == nil {
		return nil, errors.New("可信代理数据库不可用")
	}
	ctx, cancel := context.WithTimeout(db.Statement.Context, 2*time.Second)
	defer cancel()
	var row entity.SystemSetting
	err := db.WithContext(ctx).Session(&gorm.Session{NewDB: true}).Select("value").Where(&entity.SystemSetting{Key: SettingKey}).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return []string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取可信代理失败: %w", err)
	}
	var values []string
	if json.Unmarshal([]byte(row.Value), &values) != nil || values == nil || (len(values) > 0 && strings.TrimSpace(strings.Join(values, "")) == "") {
		return nil, fmt.Errorf("%w: 可信代理配置无法解析", ErrInvalidPolicy)
	}
	return Normalize(values)
}

// Only the digest of the successfully applied policy is shared with the web
// process. An earlier worker generation must never acknowledge a newer save.
const GatewayStatusFile = "/run/tiku-gateway/proxy.status"

type state struct {
	digest  string
	gateway bool
}

var directState atomic.Pointer[state]

func digest(values []string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(values, "\n"))))
}

func ReportDirect(values []string, failed, bundled bool) {
	s := &state{digest: digest(values), gateway: bundled}
	if failed {
		s.digest = "failed"
	}
	directState.Store(s)
}

func ReportGateway(path string, values []string, failed bool) error {
	value := digest(values)
	if failed {
		value = "failed"
	}
	if existing, err := os.ReadFile(path); err == nil && string(existing) == value {
		return nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".proxy-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(value)
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), path)
}

func Status(values []string) string {
	s := directState.Load()
	if s == nil {
		return "saved"
	}
	return s.status(values, GatewayStatusFile)
}

func (s state) status(values []string, path string) string {
	if s.digest == "failed" {
		return "failed"
	}
	want := digest(values)
	if s.gateway {
		data, err := os.ReadFile(path)
		if err != nil || string(data) == "failed" {
			return "failed"
		}
		if string(data) != want {
			return "saved"
		}
	}
	if s.digest != want {
		return "saved"
	}
	return "active"
}
