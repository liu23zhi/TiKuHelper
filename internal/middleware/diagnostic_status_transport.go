package middleware

import (
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/gin-gonic/gin"
)

const (
	diagnosticStatusPath      = "/api/extension-logs/status"
	diagnosticAdmissionPath   = "/api/extension-logs/status/admission"
	diagnosticExtensionScheme = "chrome-extension://"
)

func DiagnosticStatusTransportPath(path string) bool {
	return path == diagnosticStatusPath || path == diagnosticAdmissionPath
}

// DiagnosticStatusTransportQuery is shared by the transport and POST handlers.
// Status retains its legacy query device ID; admission takes its ID in JSON.
func DiagnosticStatusTransportQuery(r *http.Request) (mode, deviceID string, ok bool) {
	if !DiagnosticStatusTransportPath(r.URL.Path) || r.URL.RawPath != "" {
		return "", "", false
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	modes := values["mode"]
	if err != nil || len(modes) != 1 || (modes[0] != "extension" && modes[0] != "native_browser") {
		return "", "", false
	}
	if len(values) == 1 {
		return modes[0], "", true
	}
	if r.URL.Path == diagnosticStatusPath && len(values) == 2 && len(values["device_id"]) == 1 {
		return modes[0], values["device_id"][0], true
	}
	return "", "", false
}

func approvedDiagnosticExtension(origin string) bool {
	id, ok := strings.CutPrefix(origin, diagnosticExtensionScheme)
	if !ok || len(id) != 32 {
		return false
	}
	for i := range len(id) {
		if id[i] < 'a' || id[i] > 'p' {
			return false
		}
	}
	// Download/update defaults and cached store settings do not authorize an origin.
	return id == strings.TrimSpace(os.Getenv("EXTENSION_EDGE_ID")) ||
		id == strings.TrimSpace(os.Getenv("EXTENSION_CHROME_ID"))
}

func validDiagnosticStatusPreflight(r *http.Request) bool {
	method := r.Header.Values("Access-Control-Request-Method")
	if len(method) != 1 || method[0] != http.MethodPost {
		return false
	}
	headers := r.Header.Values("Access-Control-Request-Headers")
	if len(headers) == 0 {
		return true
	}
	if len(headers) != 1 {
		return false
	}
	for _, header := range strings.Split(headers[0], ",") {
		switch strings.ToLower(strings.TrimSpace(header)) {
		case "authorization", "content-type", "x-agreement-device":
		default:
			return false
		}
	}
	return true
}

func diagnosticStatusCORS(c *gin.Context) {
	r := c.Request
	h := c.Writer.Header()
	h.Add("Vary", "Origin")
	c.Header("Cache-Control", "no-store")
	if r.Method != http.MethodPost && r.Method != http.MethodOptions {
		c.Header("Allow", "POST, OPTIONS")
		c.AbortWithStatus(http.StatusMethodNotAllowed)
		return
	}
	if r.Method == http.MethodOptions {
		h.Add("Vary", "Access-Control-Request-Method")
		h.Add("Vary", "Access-Control-Request-Headers")
	}
	mode, _, ok := DiagnosticStatusTransportQuery(r)
	if !ok {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	if len(r.Header.Values("Cookie")) != 0 {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	origin := r.Header.Values("Origin")
	if mode == "native_browser" {
		if len(origin) != 0 || r.Method != http.MethodPost {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		c.Next()
		return
	}
	if len(origin) != 1 || !approvedDiagnosticExtension(origin[0]) {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	if r.Method == http.MethodOptions {
		if !validDiagnosticStatusPreflight(r) {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		c.Header("Access-Control-Allow-Origin", origin[0])
		c.Header("Access-Control-Allow-Headers", "Authorization, Content-Type, X-Agreement-Device")
		c.Header("Access-Control-Allow-Methods", http.MethodPost)
		c.AbortWithStatus(http.StatusNoContent)
		return
	}
	c.Header("Access-Control-Allow-Origin", origin[0])
	c.Next()
}
