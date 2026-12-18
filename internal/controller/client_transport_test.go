package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/middleware"
	"github.com/itihey/tikuAdapter/internal/service"
)

func TestPrivateClientAddresses(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "127.0.0.1:8060", "[::1]", "[::1]:8060", "[fd00::1]:8060", "[fC01::ff:2]", "[fe80::e02]:8680", "[febf::100]:8680", "10.0.0.0:1", "10.255.255.255:65535", "172.16.0.1", "172.31.255.254:8680", "192.168.0.1"} {
		if !privateClientHost(host) {
			t.Errorf("private host rejected: %s", host)
		}
	}
	for _, host := range []string{"localhost", "internal.lan", "private.invalid", "127.0.0.2", "127.1", "::1", "[::ffff:127.0.0.1]:8060", "[fe80::1%25eth0]", "[2001:db8::2]", "[fec0::2]:8060", "[ff00::2]:8680", "[::1]:0080", "[::]:8060", "10.00.0.1", "10.0.0.1:00080", "10.0.0.1:65536", "10.0.0.1:0", "10.0.0.1.", "10.0.0.1:", "10.0.0.1@evil.invalid", "10.0.0.1.evil.invalid", "0.0.0.0", "169.254.23.45", "100.64.0.1", "172.15.255.255", "172.32.0.1", "192.169.0.1", "203.0.113.123"} {
		if privateClientHost(host) {
			t.Errorf("invalid host accepted: %s", host)
		}
	}
}

func TestPrivateClientTransport(t *testing.T) {
	db := newSearchControllerTestDB(t)
	if err := service.ConfigureSiteHosts([]string{"site.example.test"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.ConfigureSiteHosts(nil) })
	const testPkg = "/api/extension-test/download"
	const quota = "/api/user/device-quota"
	const policy = "/api/extension-logs/receipt-policy"
	const decisions = "/api/agreements/decisions"
	const lan = "192.168.2.34:8680"
	const local = "127.0.0.1:8060"
	const peer = "10.20.30.4:1111"
	const gatewayPeer = "127.0.0.1:4552"
	const public = "203.0.113.42:443"
	const site = "site.example.test"
	const proof = testLoopbackGatewayProof
	trusted := []string{"127.0.0.1/32", "203.0.113.10/32"}
	newRouter := func(bundled bool) *gin.Engine {
		router := gin.New()
		router.Use(ScriptProxyHTTPS(trusted), ScriptHostBoundaryWithGateway(db, bundled, proof), AgreementSourcePolicy(trusted, bundled), D04StatusTransportBoundary, middleware.CORS)
		for _, path := range []string{testPkg, "/api/extension-test/latest", quota, policy, decisions, "/api/extension-logs/status", "/api/extension-logs/status/admission", "/api/extension-logs/batches", "/api/extension-logs/switch-state", "/api/search", "/adapter-service/search", "/api/search/status", "/api/search/tasks", "/api/search/health", "/adapter-service/search/status", "/adapter-service/search/tasks", "/adapter-service/search/health", "/api/ai-fallback", "/api/ai-fallback/tasks", "/api/ai-fallback/status", "/api/service-status/series", "/api/service-status/summary", "/api/tiku/evidence", "/api/user/device-admission", "/api/user/device-sessions"} {
			router.Any(path, func(c *gin.Context) {
				if strings.HasPrefix(c.Request.URL.Path, "/api/extension-test/") {
					if !extensionTestSourceAllowed(c) {
						c.AbortWithStatus(404)
						return
					}
				} else if agreementRoute(c.Request.URL.Path) {
					if !ordinaryAgreementTransport(c, "private_fixture") {
						return
					}
					c.Header("Verified-Peer", agreementSource(c))
				}
				c.Status(204)
			})
		}
		return router
	}
	direct, bundled := newRouter(false), newRouter(true)
	gatewayHeaders := func(q *http.Request) {
		setTestLoopbackGatewayHeaders(q)
		q.Header.Set("X-Forwarded-For", "172.18.0.4")
		q.Header.Set("X-Real-IP", "172.18.0.4")
	}
	for _, tc := range []struct {
		name, method, host, source, path string
		router                           *gin.Engine
		prepare                          func(*http.Request)
		want                             int
	}{
		{"unconfigured LAN agreement", "GET", lan, peer, decisions, direct, nil, 204},
		{"loopback upload", "POST", local, gatewayPeer, "/api/extension-logs/batches", direct, nil, 204},
		{"LAN switch", "POST", lan, peer, "/api/extension-logs/switch-state", direct, nil, 204},
		{"spoofed LAN from outside", "GET", lan, public, policy, direct, nil, 404},
		{"LAN to public HTTP site", "GET", site, peer, policy, direct, nil, 403},
		{"web origin", "GET", lan, peer, policy, direct, func(r *http.Request) { r.Header.Set("Origin", "https://site.example.test") }, 404},
		{"extension preflight", "OPTIONS", lan, peer, policy, direct, func(r *http.Request) {
			r.Header.Set("Origin", "chrome-extension://"+strings.Repeat("a", 32))
			r.Header.Set("Access-Control-Request-Method", "GET")
		}, 204},
		{"extension client", "GET", lan, peer, policy, direct, func(r *http.Request) { r.Header.Set("Origin", "chrome-extension://"+strings.Repeat("a", 32)) }, 204},
		{"isolated content carries page Origin", "GET", lan, peer, quota, direct, func(q *http.Request) { q.Header.Set("Origin", "https://owned.chaoxing.com") }, 204},
		{"isolated content preflight", "OPTIONS", lan, peer, quota, direct, func(q *http.Request) {
			q.Header.Set("Origin", "https://owned.chaoxing.com")
			q.Header.Set("Access-Control-Request-Method", "GET")
		}, 204},
		{"direct XFF claim", "GET", lan, peer, quota, direct, func(r *http.Request) { r.Header.Set("X-Forwarded-For", "10.0.0.4") }, 403},
		{"direct fake proof", "GET", lan, gatewayPeer, quota, direct, gatewayHeaders, 403},
		{"ignored untrusted HTTPS claim", "GET", site, public, quota, direct, func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", "https") }, 403},
		{"registered TLS upstream", "GET", site, "203.0.113.10:3333", quota, direct, func(r *http.Request) { r.Header.Set("X-Forwarded-Proto", "https") }, 204},
		{"no gateway proof", "GET", lan, gatewayPeer, quota, bundled, nil, 403},
		{"managed client", "GET", lan, gatewayPeer, quota, bundled, gatewayHeaders, 204},
		{"managed agreement", "POST", lan, gatewayPeer, decisions, bundled, gatewayHeaders, 204},
		{"managed policy", "GET", lan, gatewayPeer, policy, bundled, gatewayHeaders, 204},
		{"loopback managed upload", "POST", local, gatewayPeer, "/api/extension-logs/batches", bundled, gatewayHeaders, 204},
		{"D04 stays pinned", "POST", lan, peer, "/api/extension-logs/status", direct, nil, 404},
		{"D04 admission stays pinned", "POST", local, gatewayPeer, "/api/extension-logs/status/admission", bundled, gatewayHeaders, 404},
		{"package loopback", "GET", local, gatewayPeer, testPkg, direct, nil, 204},
		{"package LAN", "GET", lan, peer, testPkg, direct, nil, 204},
		{"package managed LAN", "GET", lan, gatewayPeer, testPkg, bundled, gatewayHeaders, 204},
		{"package managed loopback publication", "GET", local, gatewayPeer, "/api/extension-test/latest", bundled, gatewayHeaders, 204},
		{"package fake loopback", "GET", local, public, testPkg, direct, nil, 403},
		{"package alias", "GET", site, peer, testPkg, direct, nil, 403},
		{"package remote Origin", "GET", lan, peer, testPkg, direct, func(r *http.Request) { r.Header.Set("Origin", "http://"+lan) }, 403},
		{"package preflight", "OPTIONS", lan, peer, testPkg, direct, nil, 404},
		{"package HEAD", "HEAD", lan, peer, testPkg, direct, nil, 404},
		{"package missing proof", "GET", lan, gatewayPeer, testPkg, bundled, nil, 403},
		{"bad proof", "GET", lan, gatewayPeer, testPkg, bundled, func(r *http.Request) {
			gatewayHeaders(r)
			r.Header.Set(localAgreementGatewayHeader, strings.Repeat("a", 64))
		}, 403},
		{"proof replay on direct", "GET", lan, peer, testPkg, bundled, gatewayHeaders, 403},
		{"client address chain", "GET", lan, gatewayPeer, testPkg, bundled, func(r *http.Request) { gatewayHeaders(r); r.Header.Add("X-Forwarded-For", "10.0.0.1") }, 403},
		{"managed public peer", "GET", lan, gatewayPeer, testPkg, bundled, func(r *http.Request) {
			gatewayHeaders(r)
			r.Header.Set("X-Forwarded-For", "203.0.113.25")
			r.Header.Set("X-Real-IP", "203.0.113.25")
		}, 403},
		{"ambiguous recovered peer", "GET", lan, gatewayPeer, testPkg, bundled, func(r *http.Request) { gatewayHeaders(r); r.Header.Set("X-Real-IP", "10.0.0.1") }, 403},
		{"link-local", "GET", lan, "169.254.1.1:123", testPkg, direct, nil, 403},
		{"IPv6 loopback", "GET", "[::1]:8060", "[::1]:123", testPkg, direct, nil, 204},
		{"IPv6 LAN", "GET", "[fd00::2]:8680", "[fc00::3]:123", quota, direct, nil, 204},
		{"IPv6 link local", "GET", "[fe80::1]:8680", "[fe80::2%eth0]:123", quota, direct, nil, 204},
		{"IPv6 link local agreement", "GET", "[fe80::1]:8680", "[fe80::2%eth0]:123", decisions, direct, nil, 204},
		{"IPv6 public TCP peer", "GET", "[fd00::2]:8680", "[2001:db8::2]:80", quota, direct, nil, 403},
		{"IPv6 gateway proof", "POST", "[fd00::6]:8680", gatewayPeer, "/api/search", bundled, func(r *http.Request) {
			gatewayHeaders(r)
			r.Header.Set("X-Forwarded-For", "fd12::1")
			r.Header.Set("X-Real-IP", "fd12::1")
		}, 204},
		{"IPv6 no D04", "POST", "[::1]:8060", "[::1]:234", "/api/extension-logs/status", direct, nil, 404},
		{"duplicate HTTPS claim", "GET", site, "203.0.113.10:6333", quota, direct, func(r *http.Request) {
			r.Header.Add("X-Forwarded-Proto", "https")
			r.Header.Add("X-Forwarded-Proto", "http")
		}, 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := httptest.NewRequest(tc.method, "http://"+tc.host+tc.path, nil)
			q.RemoteAddr = tc.source
			if tc.prepare != nil {
				tc.prepare(q)
			}
			w := httptest.NewRecorder()
			tc.router.ServeHTTP(w, q)
			if w.Code != tc.want {
				t.Fatalf("got %d want %d", w.Code, tc.want)
			}
			if tc.name == "IPv6 link local agreement" && w.Header().Get("Verified-Peer") != "fe80::2" {
				t.Fatal("missing verified link-local peer")
			}
			if tc.router == bundled && tc.want == 204 && agreementRoute(tc.path) && w.Header().Get("Verified-Peer") != "172.18.0.4" {
				t.Fatal("lost authenticated peer")
			}
		})
	}
	for _, path := range []string{"/api/search", "/adapter-service/search", "/api/search/health", "/api/search/tasks", "/api/search/status", "/adapter-service/search/health", "/adapter-service/search/tasks", "/adapter-service/search/status", "/api/user/device-admission", "/api/user/device-sessions", quota, "/api/tiku/evidence", "/api/ai-fallback", "/api/ai-fallback/tasks", "/api/ai-fallback/status", "/api/service-status/summary", "/api/service-status/series"} {
		if clientBusinessMethod(path) == "" {
			t.Errorf("unclassified business route: %s", path)
			continue
		}
		for _, origin := range []string{"http://" + site, "https://" + site, "http://" + lan} {
			q := httptest.NewRequest(clientBusinessMethod(path), origin+path, nil)
			q.RemoteAddr = peer
			w := httptest.NewRecorder()
			direct.ServeHTTP(w, q)
			want := 204
			if origin == "http://"+site {
				want = 403
			}
			if w.Code != want {
				t.Errorf("%s%s got %d", origin, path, w.Code)
			}
		}
	}
}
