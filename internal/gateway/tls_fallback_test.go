package gateway

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGatewayPrefersValidAndKeepsSingleExpiredPairAsFallback(t *testing.T) {
	now := time.Now()
	root, source := t.TempDir(), t.TempDir()
	m := &Manager{Root: root, CertificateDir: source, Check: func(string) error { return nil }}
	install := func(file, name string, since, until time.Duration) {
		t.Helper()
		_, cert, key := fixtureCertificate(t, []string{name}, now.Add(since), now.Add(until), false)
		writeFixture(t, source, file, append(cert, key...))
	}
	check := func(at time.Time, file string, ready bool) {
		t.Helper()
		if _, err := m.Refresh(at); err != nil {
			t.Fatal(err)
		}
		status, err := CurrentTLSStatus(root, at)
		if err != nil || status.Ready != ready || m.TLSReady() != ready {
			t.Fatalf("TLS ready=%t, want %t (status=%+v, err=%v)", m.TLSReady(), ready, status, err)
		}
		if len(m.active) != 1 || m.active[0].CertPath != file {
			t.Fatalf("expected exactly one served pair from %s; got %d", file, len(m.active))
		}
		config, err := os.ReadFile(filepath.Join(m.activeDir, "servers.conf"))
		_, tlsConfig, ok := strings.Cut(string(config), "listen 9043 ssl default_server;")
		if err != nil || !ok || !strings.Contains(tlsConfig, "proxy_pass http://tiku_adapter;") {
			t.Fatalf("HTTPS fallback does not proxy: %v; %s", err, config)
		}
	}
	install("fullchain.pem", "primary.example", -time.Hour, time.Minute)
	check(now, "fullchain.pem", true)
	check(now.Add(2*time.Minute), "fullchain.pem", false)
	// A cold start with only an expired, otherwise usable pair keeps serving.
	m = &Manager{Root: t.TempDir(), CertificateDir: source, Check: func(string) error { return nil }}
	root = m.Root
	check(now.Add(2*time.Minute), "fullchain.pem", false)
	// Any currently valid certificate takes precedence over the expired one,
	// including for SNI previously covered by the expired certificate.
	install("valid.pem", "other.example", -time.Hour, time.Hour)
	check(now.Add(2*time.Minute), "valid.pem", true)
}

func TestGatewayNearestFallbackPreservesSANPriority(t *testing.T) {
	first := Certificate{ID: "first", DNSNames: []string{"primary.example.org"}}
	wildcard := Certificate{ID: "wildcard", DNSNames: []string{"*.shared.example.com"}}
	second := Certificate{ID: "second", DNSNames: []string{"srv.cluster.example.com", "secondary.example.com"}}
	selected := map[string]Certificate{
		"primary.example.org": first, "*.shared.example.com": wildcard,
		"srv.cluster.example.com": second, "secondary.example.com": second,
	}
	config := renderServers("/gateway", "/gateway/conf", first, selected)
	positions := []int{
		strings.Index(config, "server_name ~^(?i:[^.]+\\.shared\\.example\\.com)$;"),
		strings.Index(config, "server_name ~^(?i:(?:[^.]+\\.)*cluster\\.example\\.com)$;"),
		strings.Index(config, "server_name ~^(?i:(?:[^.]+\\.)*example\\.com)$;"),
	}
	if positions[0] < 0 || positions[0] >= positions[1] || positions[1] >= positions[2] {
		t.Fatalf("missing or misordered SAN/longest-suffix rules: %v; %s", positions, config)
	}
	if !strings.Contains(config[positions[1]:positions[2]], "cert-second.pem") || strings.Contains(config, "server_name ~^(?i:(?:[^.]+\\.)*com)$;") {
		t.Fatal("closest suffix must map to its covering pair, without TLD-only rules")
	}
}
