package service

import "strings"

const (
	ScriptStartHeader      = "X-Script-Start"
	ScriptStartHeaderValue = "1"
	ScriptFormatHeader     = "X-Script-Format"
	ScriptFormatHTA        = "hta"
	ScriptHTAPayloadSuffix = "/payload.hta"
)

// StripScriptHTAPayloadSuffix separates an exact "/payload.hta" suffix from a
// wildcard root ("/payload.hta" -> "/", true) or a path-based launcher
// ("/<slot>/payload.hta" -> "/<slot>", true).
func StripScriptHTAPayloadSuffix(rawPath string) (string, bool) {
	if rawPath == ScriptHTAPayloadSuffix {
		return "/", true
	}
	if !strings.HasSuffix(rawPath, ScriptHTAPayloadSuffix) {
		return rawPath, false
	}
	prefix := strings.TrimSuffix(rawPath, ScriptHTAPayloadSuffix)
	if prefix == "" || strings.HasSuffix(prefix, "/") {
		return rawPath, false
	}
	return prefix, true
}

// IsScriptHTAPayloadCandidatePath reports whether a request path targets a
// payload.hta endpoint (case-insensitively) so webFallback never leaks SPA HTML.
func IsScriptHTAPayloadCandidatePath(rawPath string) bool {
	trimmed := strings.ToLower(strings.TrimRight(rawPath, "/"))
	return trimmed == ScriptHTAPayloadSuffix || strings.HasSuffix(trimmed, ScriptHTAPayloadSuffix)
}

// IsMSHTAUserAgent detects the WinINet/URLMon IE/Trident User-Agent sent by
// Windows mshta.exe (Win7-Win11) while excluding PowerShell and modern
// Chromium/Firefox browsers.
func IsMSHTAUserAgent(ua string) bool {
	if ua == "" {
		return false
	}
	lower := strings.ToLower(ua)
	if strings.Contains(lower, "powershell") {
		return false
	}
	return strings.Contains(lower, "msie ") || strings.Contains(lower, "trident/")
}
