package controller

import (
	"net"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/middleware"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"gorm.io/gorm"
)

const platformRootKey = "platform_host_root"
const scriptReadyLeaseHostKey = "script_ready_lease_host"

// ScriptHostBoundary is installed before registering any Gin routes. Matched
// platform routes and the SPA fallback must obey the same authority decision.
func ScriptHostBoundary(db *gorm.DB) gin.HandlerFunc {
	return ScriptHostBoundaryWithGateway(db, false, "")
}

// ScriptHostBoundaryWithGateway explicitly enables assertions from the
// container's private managed gateway listener.
func ScriptHostBoundaryWithGateway(db *gorm.DB, bundledGateway bool, gatewayProof string) gin.HandlerFunc {
	return scriptHostBoundaryMode(db, servePublicScriptBootstrap, bundledGateway, gatewayProof)
}

func scriptHostBoundary(db *gorm.DB, entry func(*gin.Context) bool) gin.HandlerFunc {
	return scriptHostBoundaryMode(db, entry, false, "")
}

func scriptHostBoundaryMode(db *gorm.DB, entry func(*gin.Context) bool, bundledGateway bool, gatewayProof string) gin.HandlerFunc {
	gatewayProof = configLocalAgreementGatewayProof(gatewayProof)
	return func(c *gin.Context) {
		// A gateway itself is a loopback peer. Exempt only the existing public
		// liveness/readiness probes, never other site/API routes on that basis.
		if (c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead) && (c.Request.URL.Path == "/readyz" || c.Request.URL.Path == "/healthz") && service.IsLocalSiteAuthority(c.Request.Host) {
			peer, _, err := net.SplitHostPort(c.Request.RemoteAddr)
			if err == nil && net.ParseIP(peer).IsLoopback() {
				c.Next()
				return
			}
		}
		reject := func() { c.Header("Cache-Control", "no-store"); c.AbortWithStatus(http.StatusNotFound) }
		if c.Request.URL.Path == scriptLaunchInspectPath && !scriptLaunchInspectTransportAllowed(c) {
			reject()
			return
		}
		if !clientTransportAllowed(c, bundledGateway, gatewayProof) {
			return
		}
		// Apply before address probes and CORS. An implicit local alias is not
		// a platform origin except for the directly verified ordinary HTTP flow.
		// The admin console uses its normal web session, not device proof.
		adminAgreement := strings.HasPrefix(c.Request.URL.Path, "/api/admin/agreements/")
		agreement := !adminAgreement && agreementRoute(c.Request.URL.Path)
		privateHTTP := c.GetBool(privateClientHTTPKey)
		localAgreement := agreement && privateHTTP && c.Request.URL.Path != scriptReadyPath && c.Request.URL.Path != scriptRunLogPath
		siteHostsEmpty := service.SiteHostsEmpty()
		siteAuthority := localAgreement || service.IsConfiguredSiteAuthority(c.Request.Host)
		// A script can be issued on its own HTTPS origin. Only the two native
		// readiness methods may use that origin, and only for the matching live
		// lease. The handler still checks the issued origin, verified peer,
		// script signature, current release and policy.
		allowLeasedScriptReady := func() bool {
			r := c.Request
			route := c.FullPath()
			if (route != scriptReadyPath && route != scriptRunLogPath) || r.URL.Path != route ||
				(route == scriptReadyPath && r.Method != http.MethodGet && r.Method != http.MethodPost) ||
				(route == scriptRunLogPath && r.Method != http.MethodPost) ||
				(r.TLS == nil && !c.GetBool(scriptProxyHTTPSKey) && !privateHTTP && !service.IsPrivateScriptHost(r.Host)) ||
				len(r.Header.Values("Authorization")) != 1 || len(r.Header.Values("X-Script-Identity")) != 1 ||
				len(r.Header.Values(agreementDeviceHeader)) != 0 ||
				!service.ScriptSessionOwnsWebHostWithDB(db, r.Host, c.GetHeader("Authorization"), c.GetHeader("X-Script-Identity"), c.ClientIP()) {
				return false
			}
			c.Set(scriptReadyLeaseHostKey, true)
			c.Next()
			return true
		}
		if agreement && !siteAuthority && !siteHostsEmpty {
			if allowLeasedScriptReady() {
				return
			}
			reject()
			return
		}
		role, err := service.ScriptWebHostRoleWithDB(db, c.Request.Host)
		if err != nil {
			c.AbortWithStatus(http.StatusServiceUnavailable)
			return
		}
		if agreement && !siteAuthority && siteHostsEmpty && role == service.EntryOnlyWebHost {
			// 留空的 siteHosts 信任所有普通未占用站点；已分配给独立脚本的主机
			// 仍保持隔离，只保留上述已核验租约的 readiness 例外。
			if allowLeasedScriptReady() {
				return
			}
			reject()
			return
		}
		// Preserve registered HEAD routes and require a verified HTTPS scheme. No
		// request to this probe can enter the GET launcher or issue credentials.
		if role != service.RejectScriptWebHost && c.Request.Method == http.MethodHead && c.FullPath() == "" &&
			(c.Request.TLS != nil || c.GetBool(scriptProxyHTTPSKey)) &&
			c.Request.URL.RawPath == "" && c.Request.URL.RawQuery == "" && !c.Request.URL.ForceQuery &&
			service.ScriptAddressAvailableWithDB(db, c.Request.Host, c.Request.URL.Path) {
			c.Set(logger.ScriptEntryLogKey, true)
			c.Header("Cache-Control", "no-store")
			c.Header("Referrer-Policy", "no-referrer")
			c.Header("X-Tiku-Script-Address", "available")
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		// Device credentials and their preflight must not be served on
		// standalone aliases or dedicated script origins.
		if agreement && role != service.PlatformWebHost && !(localAgreement && role == service.StandaloneWebHost) &&
			!(siteHostsEmpty && role == service.StandaloneWebHost) {
			reject()
			return
		}
		// Match normal Web console admission, without exposing management
		// routes on script origins. Auth, admin role and audit checks still run.
		if adminAgreement && role != service.PlatformWebHost && role != service.StandaloneWebHost {
			reject()
			return
		}
		if localAgreement {
			c.Set(ordinaryLoopbackAgreementKey, true)
		}
		switch role {
		case service.PlatformWebHost:
			c.Set(platformRootKey, true)
			c.Next()
			return
		case service.StandaloneWebHost:
			c.Next()
			return
		case service.RejectScriptWebHost:
			reject()
			return
		}
		// This decision only restricts which EXISTING handler may be reached. The
		// subsequent handler still runs its usual credential checks and accounting.
		if c.Request.Method == http.MethodOptions {
			// First-party browser probes may preflight search/diagnostic requests. OPTIONS
			// carries no bearer: give only the ordinary CORS metadata on a recorded host
			// and named method. The actual request must still pass session ownership.
			if c.GetHeader("Origin") != "" && leaseAPIMethod(c.Request.URL.Path) == c.GetHeader("Access-Control-Request-Method") && c.GetHeader("Access-Control-Request-Method") != "" {
				ok, e := service.ScriptWebHostHasAssignmentWithDB(db, c.Request.Host)
				if e != nil {
					c.AbortWithStatus(http.StatusServiceUnavailable)
					return
				}
				if ok {
					middleware.CORS(c)
					return
				}
			}
			reject()
			return
		}
		route := c.FullPath()
		if method := leaseAPIMethod(route); method != "" && c.Request.Method == method {
			if service.ScriptSessionOwnsWebHostWithDB(db, c.Request.Host, c.GetHeader("Authorization"), c.GetHeader("X-Script-Identity"), c.ClientIP()) {
				c.Next()
				return
			}
			reject()
			return
		}
		switch route {
		case scriptLaunchResolvePath:
			if c.Request.Method == http.MethodPost {
				c.Next()
				return
			}
		case service.BootstrapDownloadsPublicRoute + "/manifest.json",
			service.BootstrapDownloadsPublicRoute + "/manifest.json.sig",
			service.BootstrapDownloadsPublicRoute + "/:arch/:version/:filename":
			if c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead {
				c.Next()
				return
			}
		case "/api/script-command/:shortCode/exchange", "/api/script-command/:shortCode/bootstrap", "/api/script-command/:shortCode/exchange-script", "/api/script-command/:shortCode/exchange-bootstrap-v2", "/api/script-command/:shortCode/activate", "/api/script-command/:shortCode/heartbeat", "/api/script-command/:shortCode/end", "/api/script-command/:shortCode/file", "/api/scripts/:shortCode/bootstrap", "/api/scripts/command/:shortCode/exchange":
			codeHost := c.Request.Host
			if !scriptRequestIsSecure(c) && !service.IsPrivateScriptHost(codeHost) {
				codeHost = service.NormalizeScriptHTTPRequestHost(codeHost)
			}
			ok, e := service.ScriptCodeOwnsWebHostWithDB(db, codeHost, c.Param("shortCode"))
			if e != nil {
				c.AbortWithStatus(http.StatusServiceUnavailable)
				return
			}
			ending := route == "/api/script-command/:shortCode/end"
			if !ok && (ending || route == "/api/script-command/:shortCode/heartbeat") &&
				c.Request.Method == http.MethodPost && len(c.Request.Header.Values("Authorization")) == 1 &&
				len(c.Request.Header.Values("X-Script-Identity")) == 1 {
				ok = service.ScriptLeaseOwnsRetiredHostWithDB(db, c.Request.Host, c.Param("shortCode"),
					c.GetHeader("Authorization"), c.GetHeader("X-Script-Identity"), c.ClientIP(), ending)
			}
			if ok {
				c.Next()
				return
			}
		case "", "/":
			if (c.Request.Method == http.MethodGet || explicitPublicScriptStartWithDB(db, c)) && entry(c) {
				c.Abort()
				return
			}
		}
		reject()
	}
}

// The browser-facing, previously shared endpoints supported by a verified
// dedicated session. The normal site's generic API is not available here.
func leaseAPIMethod(path string) string {
	switch path {
	case "/api/search", "/adapter-service/search", "/api/search/tasks", "/adapter-service/search/tasks",
		"/api/ai-fallback", "/api/ai-fallback/tasks", "/api/tiku/evidence",
		"/api/extension-logs", "/api/extension-logs/start":
		return http.MethodPost
	case "/api/search/health", "/adapter-service/search/health", "/api/search/status", "/adapter-service/search/status",
		"/api/ai-fallback/status", "/api/service-status/summary", "/api/service-status/series",
		"/api/extension-logs/policy":
		return http.MethodGet
	}
	return ""
}
