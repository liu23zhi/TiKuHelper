package controller

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

const maxScriptDestructScopeBytes = 128

func hasScriptDestructQuery(req *http.Request) bool {
	return req.URL.RawQuery != "" || req.URL.ForceQuery
}

func hasScriptDestructBody(req *http.Request) bool {
	if req.ContentLength != 0 || len(req.TransferEncoding) != 0 {
		return true
	}
	if req.Body == nil || req.Body == http.NoBody {
		return false
	}
	// Some transports retain an empty Body reader. Check at most one byte
	// rather than treating the presence of the reader as a payload.
	raw, err := io.ReadAll(io.LimitReader(req.Body, 1))
	return err != nil || len(raw) != 0
}

func readScriptDestructScope(req *http.Request) (string, bool) {
	if hasScriptDestructQuery(req) || req.Body == nil || req.ContentLength > maxScriptDestructScopeBytes {
		return "", false
	}
	raw, err := io.ReadAll(io.LimitReader(req.Body, maxScriptDestructScopeBytes+1))
	if err != nil || len(raw) > maxScriptDestructScopeBytes {
		return "", false
	}
	// Decode exactly one member, not a struct: generic struct decoding
	// accepts unknown, duplicate, and case-insensitively matched fields.
	reader := json.NewDecoder(bytes.NewReader(raw))
	if token, err := reader.Token(); err != nil || token != json.Delim('{') {
		return "", false
	}
	if token, err := reader.Token(); err != nil || token != "scope" {
		return "", false
	}
	token, err := reader.Token()
	scope, ok := token.(string)
	if err != nil || !ok {
		return "", false
	}
	if token, err := reader.Token(); err != nil || token != json.Delim('}') {
		return "", false
	}
	if _, err := reader.Token(); err != io.EOF {
		return "", false
	}
	return strings.TrimSpace(scope), true
}
