package service

import (
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"
)

var (
	ErrScriptServerAddressRequired = errors.New("请填写长地址的服务器地址")
	ErrScriptServerAddressInvalid  = errors.New("服务器地址仅支持 HTTPS 域名或 IP，可带端口，不能包含路径、账号、通配符或查询参数")
)

// normalizeScriptServerAddress accepts a single origin, never a URL
// template. It is used only for display, not for requests by the server.
func normalizeScriptServerAddress(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if len(raw) >= len("https://") && strings.EqualFold(raw[:len("https://")], "https://") {
		raw = raw[len("https://"):]
	}
	raw = strings.TrimSuffix(raw, "/")
	if raw == "" || strings.ContainsAny(raw, "/@%?#*\\") || strings.IndexFunc(raw, func(r rune) bool { return r <= ' ' || r >= 127 }) >= 0 {
		return "", ErrScriptServerAddressInvalid
	}
	u, err := url.Parse("https://" + raw)
	if err != nil || u.Host != raw || u.User != nil {
		return "", ErrScriptServerAddressInvalid
	}
	host := strings.TrimSuffix(u.Hostname(), ".")
	ip := net.ParseIP(host)
	if strings.HasPrefix(raw, "[") {
		if ip == nil || !strings.Contains(host, ":") {
			return "", ErrScriptServerAddressInvalid
		}
	} else if strings.Count(raw, ":") > 1 {
		return "", ErrScriptServerAddressInvalid
	}
	if ip != nil {
		if ip.IsUnspecified() {
			return "", ErrScriptServerAddressInvalid
		}
	} else {
		// Browsers may interpret abbreviated or non-decimal numbers as IPv4.
		// Only dotted decimal addresses should reach the display URL.
		last := strings.ToLower(host[strings.LastIndexByte(host, '.')+1:])
		if strings.Trim(last, "0123456789") == "" ||
			(strings.HasPrefix(last, "0x") && strings.Trim(last[2:], "0123456789abcdef") == "") {
			return "", ErrScriptServerAddressInvalid
		}
	}
	authority := normalizeScriptLauncherHost(raw)
	if authority == "" {
		return "", ErrScriptServerAddressInvalid
	}
	return "https://" + authority, nil
}

// ScriptLongAddressPath names the API independently of its presentation origin.
func ScriptLongAddressPath(id int32) string {
	if id <= 0 {
		return ""
	}
	return "/api/scripts/" + strconv.FormatInt(int64(id), 10) + "/long-address"
}

// ParseScriptLongAddressPath accepts only the canonical decimal API path.
// The same parser serves an authenticated request or a pasted address.
func ParseScriptLongAddressPath(path string) (int32, bool) {
	raw, ok := strings.CutPrefix(path, "/api/scripts/")
	if !ok {
		return 0, false
	}
	raw, ok = strings.CutSuffix(raw, "/long-address")
	if !ok {
		return 0, false
	}
	n, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || n <= 0 || path != ScriptLongAddressPath(int32(n)) {
		return 0, false
	}
	return int32(n), true
}

// LongAddress is an authenticated API location. It deliberately carries
// neither the launcher's locator nor a signed command, even on a site alias.
func (settings ScriptDomainSettings) LongAddress(id int32) string {
	if id < 1 || settings.ServerAddress == nil || *settings.ServerAddress == "" {
		return ""
	}
	return *settings.ServerAddress + ScriptLongAddressPath(id)
}
