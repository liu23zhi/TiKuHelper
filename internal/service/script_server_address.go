package service

import (
	"errors"
	"net"
	"net/url"
	"strings"
)

var (
	ErrScriptServerAddressRequired = errors.New("请填写长地址的服务器地址")
	ErrScriptServerAddressInvalid  = errors.New("请填写域名或 IP，可带端口，不能包含路径、凭据、通配符或查询参数。默认使用 HTTPS，HTTP 仅限本机或局域网 IP")
)

// normalizeScriptServerAddress accepts a single origin, never a URL
// template. It is used only for display, not for requests by the server.
func normalizeScriptServerAddress(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	scheme := "https"
	if prefix, authority, found := strings.Cut(raw, "://"); found {
		scheme = strings.ToLower(prefix)
		if scheme != "https" && scheme != "http" {
			return "", ErrScriptServerAddressInvalid
		}
		raw = authority
	}
	raw = strings.TrimSuffix(raw, "/")
	if raw == "" || strings.ContainsAny(raw, "/@%?#*\\") || strings.IndexFunc(raw, func(r rune) bool { return r <= ' ' || r >= 127 }) >= 0 {
		return "", ErrScriptServerAddressInvalid
	}
	u, err := url.Parse(scheme + "://" + raw)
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
	var authority string
	if scheme == "http" {
		if !IsPrivateScriptHost(raw) {
			return "", ErrScriptServerAddressInvalid
		}
		authority = NormalizeScriptHTTPRequestHost(raw)
	} else {
		authority = normalizeScriptLauncherHost(raw)
	}
	if authority == "" {
		return "", ErrScriptServerAddressInvalid
	}
	return scheme + "://" + authority, nil
}
