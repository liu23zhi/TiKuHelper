package service

import (
	"encoding/hex"
	"errors"
	"net"
	"net/url"
	"strconv"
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

const LongAddressPrefix = "/api/script-long-addresses/"

func validLongAddressID(value string) bool {
	if len(value) != 32 || value != strings.ToLower(value) {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func ScriptLongAddressPath(id int32, linkID string) string {
	if id <= 0 || !validLongAddressID(linkID) {
		return ""
	}
	return LongAddressPrefix + strconv.FormatInt(int64(id), 10) + "/" + linkID
}

func ParseScriptLongAddressPath(path string) (int32, string, bool) {
	raw, ok := strings.CutPrefix(path, LongAddressPrefix)
	if !ok {
		return 0, "", false
	}
	id, link, ok := strings.Cut(raw, "/")
	n, e := strconv.ParseInt(id, 10, 32)
	if !ok || e != nil || n <= 0 || path != ScriptLongAddressPath(int32(n), link) {
		return 0, "", false
	}
	return int32(n), link, true
}

func (settings ScriptDomainSettings) LongAddress(id int32, linkID string) string {
	path := ScriptLongAddressPath(id, linkID)
	if path == "" || settings.ServerAddress == nil || *settings.ServerAddress == "" {
		return ""
	}
	return *settings.ServerAddress + path
}
