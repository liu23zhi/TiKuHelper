package controller

import (
	"net/http"
	"net/netip"
	"strings"

	"github.com/gin-gonic/gin"
)

// VerifiedClientHeader is replaced before Gin handles each request. Strip
// it from external reverse proxy calls along with the internal attestation.
const VerifiedClientHeader = "X-Tiku-Verified-Client-IP"

// Only the host boundary may set these flags. Neither changes the scheme
// seen by script launchers, status/D04, admin pages or login cookies.
const (
	privateClientHTTPKey  = "private_client_http"
	testPackageIngressKey = "extension_test_ingress"
)

func privateClientIP(ip netip.Addr) bool {
	if ip.Is4() {
		return ip.IsPrivate() || ip.As4() == [4]byte{127, 0, 0, 1}
	}
	return ip.Is6() && !ip.Is4In6() && (ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast())
}

// Match the raw authority without DNS. Only bracketed IPv6 literals are
// valid in a URL. Zone IDs belong to the client interface, never to Host.
func privateClientHost(host string) bool {
	if strings.Contains(host, "%") {
		return false
	}
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		addr, err := netip.ParseAddr(host[1 : len(host)-1])
		return err == nil && addr.Is6() && privateClientIP(addr)
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Is4() && privateClientIP(addr)
	}
	target, err := netip.ParseAddrPort(host)
	if err != nil || target.Port() == 0 || !privateClientIP(target.Addr()) {
		return false
	}
	return host[strings.LastIndexByte(host, ':')+1] != '0'
}

func privateClientSource(r *http.Request, bundled bool, proof string) bool {
	if r == nil || !privateClientHost(r.Host) || r.URL == nil || r.URL.RawPath != "" {
		return false
	}
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil || peer.Port() == 0 {
		return false
	}
	if !bundled {
		return privateClientIP(peer.Addr()) && directClientHeaders(r.Header)
	}
	// The managed gateway strips caller-supplied markers. It checks the
	// socket peer before realip, then forwards that single address.
	if !peer.Addr().IsLoopback() || !validLocalAgreementGatewayProof(r.Header, proof) ||
		!singleHeader(r.Header, "Forwarded", agreementGatewayMark) ||
		(!singleHeader(r.Header, "X-Forwarded-Proto", "http") && !singleHeader(r.Header, "X-Forwarded-Proto", "https")) {
		return false
	}
	ips := r.Header.Values("X-Forwarded-For")
	if len(ips) != 1 {
		return false
	}
	origin, e := netip.ParseAddr(ips[0])
	if e != nil || origin.Zone() != "" || !privateClientIP(origin) {
		return false
	}
	for name := range r.Header {
		switch k := strings.ToLower(name); k {
		case "x-real-ip":
			if !singleHeader(r.Header, name, ips[0]) {
				return false
			}
		case "x-forwarded-for", "x-forwarded-proto", "x-forwarded-port":
		default:
			if k == "via" || strings.HasPrefix(k, "x-forwarded-") {
				return false
			}
		}
	}
	return true
}

func directClientHeaders(headers http.Header) bool {
	for k := range headers {
		k = strings.ToLower(k)
		if k == "forwarded" || k == "x-real-ip" || k == "via" || k == "x-tiku-local-agreement" || strings.HasPrefix(k, "x-forwarded-") {
			return false
		}
	}
	return true
}

func extensionTestSourceAllowed(c *gin.Context) bool {
	if v, ok := c.Get(testPackageIngressKey); ok {
		return v == true
	}
	// Standalone handler tests and direct listeners never inherit Gin's
	// trusted proxy defaults. A gateway requires the explicit host boundary.
	return privateClientSource(c.Request, false, "")
}

func privateClientMethod(r *http.Request) string {
	origins := r.Header.Values("Origin")
	if len(origins) > 1 || (len(origins) == 1 && !localAgreementOrigin(origins[0], r.Host)) {
		return ""
	}
	if r.Method != http.MethodOptions {
		return r.Method
	}
	requested := r.Header.Values("Access-Control-Request-Method")
	if len(origins) != 1 || len(requested) != 1 {
		return ""
	}
	return requested[0]
}

func clientBusinessMethod(path string) string {
	switch path {
	case "/api/search/health", "/api/search/status", "/adapter-service/search/health", "/adapter-service/search/status",
		"/api/ai-fallback/status", "/api/service-status/summary", "/api/service-status/series",
		"/api/user/device-quota", "/api/extension-logs/policy":
		return http.MethodGet
	case "/api/search", "/api/search/tasks", "/adapter-service/search", "/adapter-service/search/tasks",
		"/api/tiku/evidence", "/api/ai-fallback", "/api/ai-fallback/tasks",
		"/api/user/device-admission", "/api/user/device-sessions", "/api/extension-logs", "/api/extension-logs/start":
		return http.MethodPost
	}
	return ""
}

func privateDiagnosticRequest(r *http.Request) bool {
	method := privateClientMethod(r)
	switch r.URL.Path {
	case "/api/extension-logs/receipt-policy":
		return method == http.MethodGet
	case "/api/extension-logs/batches", "/api/extension-logs/switch-state", scriptRunLogPath, nativeBrowserRunLogPath:
		return method == http.MethodPost
	case scriptReadyPath:
		return method == http.MethodGet || method == http.MethodPost
	}
	return false
}

func privateAgreementRequest(r *http.Request) bool {
	if ordinaryAgreementRequest(r) {
		return true
	}
	// The native exam client may query or submit its own lease-bound
	// decision. Ordinary enrollment never accepts a script credential.
	if len(r.Header.Values("Origin")) != 0 || len(r.Header.Values("X-Script-Token")) != 0 ||
		len(r.Header.Values("X-Script-Identity")) != 1 || len(r.Header.Get("X-Script-Identity")) != 64 ||
		len(r.Header.Values("Authorization")) != 1 || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer sr_") {
		return false
	}
	return (r.Method == http.MethodGet && r.URL.Path == "/api/agreements/current") ||
		((r.Method == http.MethodGet || r.Method == http.MethodPost) && r.URL.Path == "/api/agreements/decisions")
}

// Apply before CORS and before credentials are resolved. The request still
// has to pass host ownership, device, token and receipt checks downstream.
func clientTransportAllowed(c *gin.Context, bundled bool, proof string) bool {
	r := c.Request
	path := r.URL.Path
	if path == "/api/extension-test/latest" || path == "/api/extension-test/download" {
		allowed := r.Method == http.MethodGet && len(r.Header.Values("Origin")) == 0 && privateClientSource(r, bundled, proof)
		c.Set(testPackageIngressKey, allowed)
		if !allowed && r.Method == http.MethodGet {
			testExtensionPrivateOnly(c)
		} else if !allowed {
			c.Header("Cache-Control", "no-store")
			c.AbortWithStatus(http.StatusNotFound)
		}
		return allowed
	}
	if r.TLS != nil || (c.GetBool(scriptProxyHTTPSKey) && len(r.Header.Values("X-Forwarded-Proto")) == 1) {
		return true
	}
	business := clientBusinessMethod(path)
	agreement := strings.HasPrefix(path, "/api/agreements/") && privateAgreementRequest(r)
	if business == "" && !agreement && !privateDiagnosticRequest(r) {
		return true
	}
	// Unlike the worker's agreement and diagnostic requests, a content
	// script's ordinary token calls carry the learning page's Origin. Use
	// the actual network peer for this boundary and retain token-only CORS.
	if privateClientSource(r, bundled, proof) && (!bundled || singleHeader(r.Header, "X-Forwarded-Proto", "http")) &&
		(business == "" || r.Method == business ||
			r.Method == http.MethodOptions && singleHeader(r.Header, "Access-Control-Request-Method", business)) {
		c.Set(privateClientHTTPKey, true)
		return true
	}
	if business != "" {
		c.Header("Cache-Control", "no-store")
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": "https_required"})
		return false
	}
	return true
}
