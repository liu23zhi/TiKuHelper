package middleware

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/registry/manager"
)

func CORS(c *gin.Context) {
	// Cross-origin callers use explicit tokens, never credentialed CORS response sharing.
	c.Writer.Header().Del("Access-Control-Allow-Credentials")
	if DiagnosticStatusTransportPath(c.Request.URL.Path) {
		diagnosticStatusCORS(c)
		return
	}
	if c.Request.URL.Path == "/api/extension-logs/script-ready" {
		// The native launcher never needs cross-origin browser access.
		if c.Request.Method == http.MethodOptions || len(c.Request.Header.Values("Origin")) != 0 {
			c.Header("Cache-Control", "no-store")
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		c.Next()
		return
	}
	origin := strings.TrimSpace(c.GetHeader("Origin"))
	if origin != "" {
		c.Header("Access-Control-Allow-Origin", "*")
	}

	// Browser clients send the same device/session identity headers as native clients.
	// If these are missing from the preflight allow-list, the browser reports only
	// "Failed to fetch" and never reaches authentication or the API handler.
	allowedHeaders := "Authorization, Content-Type, Idempotency-Key, X-Device-Id, X-Device-Instance, X-Script-Identity, X-Client-Mode"
	// Only agreement operations or diagnostics that validate the same installation proof.
	switch c.Request.URL.Path {
	case "/api/agreements/current", "/api/agreements/status", "/api/agreements/consents", "/api/agreements/decisions",
		"/api/extension-logs/receipt-policy", "/api/extension-logs/batches", "/api/user/device-admission":
		allowedHeaders += ", X-Agreement-Device"
	case "/api/extension-logs/switch-state":
		allowedHeaders = "Authorization, Content-Type, X-Agreement-Device, X-Client-Mode"
	}
	c.Header("Access-Control-Allow-Headers", allowedHeaders)
	c.Header("Access-Control-Expose-Headers", "X-Request-ID, Retry-After")
	c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")

	if c.Request.Method == http.MethodOptions {
		c.AbortWithStatus(http.StatusNoContent)
		return
	}

	c.Next()
}

// BodyLimit limits request bodies to protect public endpoints from memory and disk exhaustion.
func BodyLimit(maxBytes int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request != nil && c.Request.Body != nil {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes)
		}
		c.Next()
	}
}

// SecurityHeaders applies conservative browser security headers.
func SecurityHeaders(c *gin.Context) {
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("X-Frame-Options", "DENY")
	c.Header("Referrer-Policy", "no-referrer")
	c.Header("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
	c.Next()
}

// GlobalAPIRateLimit 全局API限流
func GlobalAPIRateLimit(c *gin.Context) {
	limiter := manager.GetManager().GetIPLimiter()
	congig := manager.GetManager().GetConfig()
	if congig.Limit.Enable && !limiter.GetLimiter(c.ClientIP()).Allow() {
		c.AbortWithStatus(http.StatusTooManyRequests)
	}
}
