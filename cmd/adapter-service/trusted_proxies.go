package main

import (
	"context"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/controller"
	"github.com/itihey/tikuAdapter/internal/proxysource"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"gorm.io/gorm"
)

// One immutable policy per request, selected by the actual listener. Never
// mutate an engine's TrustedProxies while ClientIP is being used by workers.
type ingressPolicy struct {
	explicit               []string
	clients                []netip.Prefix
	https, boundary, audit gin.HandlerFunc
}
type ingressKey struct{}

// This internal header is always overwritten before the request reaches Gin.
// Keep RemoteAddr and forwarding headers intact for independent source checks.
const resolvedClientHeader = controller.VerifiedClientHeader

func newIngressPolicy(db *gorm.DB, gateway bool, proof string, explicit, clients []string) *ingressPolicy {
	p := &ingressPolicy{
		explicit: explicit,
		https:    controller.ScriptProxyHTTPS(explicit),
		boundary: controller.ScriptHostBoundaryWithGateway(db, gateway, proof),
		audit:    controller.AgreementSourcePolicy(explicit, gateway),
	}
	for _, s := range clients {
		if ip, err := netip.ParseAddr(s); err == nil {
			p.clients = append(p.clients, netip.PrefixFrom(ip, ip.BitLen()))
		} else {
			p.clients = append(p.clients, netip.MustParsePrefix(s))
		}
	}
	return p
}
func (p *ingressPolicy) trusts(ip netip.Addr) bool {
	for _, block := range p.clients {
		if block.Contains(ip) {
			return true
		}
	}
	return false
}

// Match Gin's right-to-left XFF traversal, including its X-Real-IP fallback.
// No part of this compatibility policy determines local or HTTPS eligibility.
func (p *ingressPolicy) clientIP(r *http.Request) string {
	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return ""
	}
	ip := peer.Addr().Unmap().WithZone("")
	if p.trusts(ip) {
		for _, name := range []string{"X-Forwarded-For", "X-Real-IP"} {
			values := strings.Split(strings.Join(r.Header.Values(name), ","), ",")
			for i := len(values) - 1; i >= 0; i-- {
				hop, e := netip.ParseAddr(strings.TrimSpace(values[i]))
				if e != nil || hop.Zone() != "" {
					break
				}
				hop = hop.Unmap()
				if i == 0 || !p.trusts(hop) {
					return hop.String()
				}
			}
		}
	}
	return ip.String()
}

func withIngress(next http.Handler, policy func() *ingressPolicy) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := policy()
		r.Header.Set(resolvedClientHeader, p.clientIP(r))
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ingressKey{}, p)))
	})
}

func installIngress(router *gin.Engine) {
	router.TrustedPlatform = resolvedClientHeader
	_ = router.SetTrustedProxies(nil)
	router.Use(logger.AccessLogger(), logger.HTTPRecovery())
	router.Use(func(c *gin.Context) { c.Request.Context().Value(ingressKey{}).(*ingressPolicy).https(c) },
		func(c *gin.Context) { c.Request.Context().Value(ingressKey{}).(*ingressPolicy).boundary(c) },
		func(c *gin.Context) { c.Request.Context().Value(ingressKey{}).(*ingressPolicy).audit(c) })
}

type directPolicies struct {
	current atomic.Pointer[ingressPolicy]
	bundled bool
}

func (p *directPolicies) refresh(db *gorm.DB) error {
	explicit, err := proxysource.Load(db)
	old := p.current.Load()
	if err != nil {
		if old == nil {
			p.current.Store(newIngressPolicy(db, false, "", nil, nil))
		}
		proxysource.ReportDirect(nil, true, p.bundled)
		return err
	}
	if old == nil || old.clients == nil || !slices.Equal(old.explicit, explicit) {
		p.current.Store(newIngressPolicy(db, false, "", explicit, proxysource.ClientRanges(explicit)))
		if len(explicit) == 0 {
			logger.SysWarn("可信代理列表留空，普通客户端 IP 将信任任意来源的 X-Forwarded-For，地址可能被伪造")
		}
	}
	proxysource.ReportDirect(explicit, false, p.bundled)
	return nil
}

func (p *directPolicies) start(ctx context.Context, db *gorm.DB) <-chan struct{} {
	done := make(chan struct{})
	failed := false
	reload := func() {
		err := p.refresh(db.WithContext(ctx))
		if err != nil && !failed && ctx.Err() == nil {
			logger.SysWarn("可信代理读取失败，沿用上一次生效值；首次加载前不信任外部转发头")
		}
		failed = err != nil
	}
	reload()
	go func() {
		defer close(done)
		tick := time.NewTicker(3 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				reload()
			}
		}
	}()
	return done
}
