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
