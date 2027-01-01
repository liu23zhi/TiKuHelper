package gateway

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNginxLocalAgreementOverwritesForeignAttestation(t *testing.T) {
	nginx := os.Getenv("TIKU_TEST_NGINX")
	if nginx == "" {
		t.Skip("set TIKU_TEST_NGINX to a real Nginx binary with HTTP realip")
	}
	proof := strings.Repeat("af012345", 8) // Synthetic only.
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		marks := r.Header.Values("X-Tiku-Local-Agreement")
		result := "absent"
		if len(marks) != 0 {
			result = "bad"
			if len(marks) == 1 && marks[0] == proof && r.Header.Get("X-Forwarded-Proto") == "http" &&
				r.Header.Get("Forwarded") == "by=_tiku_agreement_gateway" && r.Header.Get("X-Forwarded-For") == "127.0.0.1" {
				result = "trusted"
			}
		}
		if r.URL.Path == "/api/extension-logs/script-ready" {
			result += ":" + r.Header.Get("Forwarded") + ":" + r.Header.Get("X-Forwarded-For")
		}
		_, _ = io.WriteString(w, result)
	}))
	t.Cleanup(backend.Close)
	grabListener := func() net.Listener {
		t.Helper()
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
		return l
	}
	local, public := grabListener(), grabListener()
	localAddr, publicAddr := local.Addr().(*net.TCPAddr), public.Addr().(*net.TCPAddr)
	root := t.TempDir()
	write := func(name string, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	main, err := embeddedTemplate("tiku-adapter.conf")
	if err != nil {
		t.Fatal(err)
	}
	include, err := embeddedTemplate("tiku-proxy.inc")
	if err != nil {
		t.Fatal(err)
	}
	proxy, err := ProxyConfig("127.0.0.1/32,127.0.0.3/32")
	if err != nil {
		t.Fatal(err)
	}
	trust, err := localAgreementProxyConfig(proof)
	if err != nil {
		t.Fatal(err)
	}
	// Use only isolated listeners and an inert local backend. Treat a synthetic
	// loopback alias as a denied raw ingress so the XFF test needs no external NIC.
	mainConfig := strings.Replace(string(main), "server 127.0.0.1:8061;", "server "+strings.TrimPrefix(backend.URL, "http://")+";", 1)
	write("adapter.conf", mainConfig)
	write("proxy.inc", string(include))
	write("nginx.conf", fmt.Sprintf(`pid nginx.pid;
error_log stderr;
events {}
http {
 access_log off;
 client_body_temp_path client_temp;
 proxy_temp_path proxy_temp;
 fastcgi_temp_path fastcgi_temp;
 uwsgi_temp_path uwsgi_temp;
 scgi_temp_path scgi_temp;
 %s
 %s
 include adapter.conf;
 server {
  listen %s;
  listen %s;
  location / { proxy_pass http://tiku_adapter; include proxy.inc; }
 }
}
`, proxy, trust, localAddr, publicAddr))
	check := exec.Command(nginx, "-p", root+"/", "-c", "nginx.conf", "-t")
	if out, err := check.CombinedOutput(); err != nil {
		t.Fatalf("nginx rejected the generated fixture: %v (%s)", err, out)
	}
	_ = local.Close()
	_ = public.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	logFile, err := os.Create(filepath.Join(root, "nginx.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer logFile.Close()
	cmd := exec.CommandContext(ctx, nginx, "-p", root+"/", "-c", "nginx.conf", "-g", "daemon off; master_process off;")
	cmd.Stdout, cmd.Stderr = logFile, logFile
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		_ = cmd.Wait()
	}()
	client := &http.Client{Timeout: time.Second}
	for end := time.Now().Add(5 * time.Second); ; {
		res, err := client.Get("http://" + localAddr.String() + "/ready-fixture")
		if err == nil {
			res.Body.Close()
			break
		}
		if time.Now().After(end) {
			nginxLog, _ := os.ReadFile(logFile.Name())
			t.Fatalf("isolated Nginx did not start: %v (%s)", err, nginxLog)
		}
		time.Sleep(25 * time.Millisecond)
	}
	for _, tc := range []struct {
		name, method, path, host, expect string
		public, badPeer                  bool
		headers                          map[string]string
	}{
		{"private agreement", "POST", "/api/agreements/decisions", "192.168.102.10:8680", "trusted", true, false, nil},
		{"private package latest", "GET", "/api/extension-test/latest", "10.1.2.3:8680", "trusted", true, false, nil},
		{"loopback package download", "GET", "/api/extension-test/download?sha256=" + strings.Repeat("a", 64), "127.0.0.1:8680", "trusted", false, false, nil},
		{"public package strips spoofed marker", "GET", "/api/extension-test/latest", "public.example.test", "absent", true, false, map[string]string{"X-Tiku-Local-Agreement": proof}},
		{"private package cannot use a rewritten address", "GET", "/api/extension-test/latest", "10.0.0.5:8680", "absent", true, true, map[string]string{"X-Forwarded-For": "10.0.0.7"}},
		{"private receipt policy", "GET", "/api/extension-logs/receipt-policy?mode=extension", "192.168.88.1:8680", "trusted", true, false, nil},
		{"loopback receipt", "POST", "/api/extension-logs/batches", "127.0.0.1:8680", "trusted", false, false, nil},
		{"loopback extension run log", "POST", "/api/extension-logs/extension-run-log", "127.0.0.1:8680", "trusted", false, false, nil},
		{"private extension run log preflight", "OPTIONS", "/api/extension-logs/extension-run-log", "192.168.88.1:8680", "trusted", true, false, nil},
		{"private switch", "POST", "/api/extension-logs/switch-state", "172.31.1.2", "trusted", true, false, nil},
		{"private session", "POST", "/api/user/device-sessions", "10.20.30.40:8680", "trusted", true, false, nil},
		{"private quota", "GET", "/api/user/device-quota", "10.20.30.40:8680", "trusted", true, false, nil},
		{"private health", "GET", "/api/search/health", "172.16.0.2:8680", "trusted", true, false, nil},
		{"private search", "POST", "/api/search", "10.1.0.3", "trusted", true, false, nil},
		{"private legacy search", "POST", "/adapter-service/search/tasks", "172.20.3.1:8680", "trusted", true, false, nil},
		{"private AI", "POST", "/api/ai-fallback/tasks", "10.0.0.1", "trusted", true, false, nil},
		{"proxy chain refused", "POST", "/api/user/device-admission", "10.2.3.4:8680", "absent", true, false, map[string]string{"Via": "1.1 gateway"}},
		{"non-private host", "GET", "/api/search/health", "172.32.0.1", "absent", true, false, nil},
		{"foreign peer private host", "GET", "/api/search/health", "172.16.0.1", "absent", true, true, nil},
		{"private D04 remains pinned", "POST", "/api/extension-logs/status/admission", "172.16.0.1", "absent", true, false, nil},
		{"private script launch remains pinned", "POST", "/api/script-launch/inspect", "172.16.0.1", "absent", true, false, nil},
		{"local status", "GET", "/api/agreements/status", "127.0.0.1:8680", "trusted", false, false, nil},
		{"local preflight", "OPTIONS", "/api/agreements/decisions", "127.0.0.1:8680", "trusted", false, false, nil},
		{"local enrollment overwrites inbound", "POST", "/api/agreements/devices", "127.0.0.1:8680", "trusted", false, false,
			map[string]string{"X-Tiku-Local-Agreement": "tampered"}},
		{"IPv6 loopback", "GET", "/api/agreements/status", "[::1]:8680", "trusted", true, false, nil},
		{"IPv6 ULA", "POST", "/api/search", "[fd00::1]:8680", "trusted", true, false, nil},
		{"IPv6 link local", "POST", "/api/search", "[fe80::1]:8680", "trusted", true, false, nil},
		{"IPv6 public", "POST", "/api/search", "[2001:db8::1]:8680", "absent", true, false, nil},
		{"public peer strips correct synthetic inbound", "GET", "/api/agreements/status", "127.0.0.1:8680", "absent", true, true,
			map[string]string{"X-Tiku-Local-Agreement": proof}},
		{"wrong Host", "GET", "/api/agreements/status", "localhost:8060", "absent", false, false, nil},
		{"forwarded HTTPS claim denied", "GET", "/api/agreements/status", "127.0.0.1:8680", "absent", false, false,
			map[string]string{"X-Forwarded-Proto": "https"}},
		{"realip cannot impersonate peer", "GET", "/api/agreements/status", "127.0.0.1:8680", "absent", false, true,
			map[string]string{"X-Forwarded-For": "127.0.0.1", "X-Tiku-Local-Agreement": proof}},
		{"D04 route never attested", "POST", "/api/extension-logs/status", "127.0.0.1:8680", "absent", false, false, nil},
		{"private script readiness attests only transport", "POST", "/api/extension-logs/script-ready", "127.0.0.1:8680", "trusted:by=_tiku_agreement_gateway:127.0.0.1", false, false, nil},
		{"script policy single source", "GET", "/api/extension-logs/script-ready", "fixture.invalid", "absent:by=_tiku_agreement_gateway:192.0.2.4", true, false,
			map[string]string{"X-Forwarded-For": "192.0.2.4", "Forwarded": "for=untrusted"}},
		{"script upload rejects forwarded chains", "POST", "/api/extension-logs/script-ready", "fixture.invalid", "absent:by=_tiku_agreement_gateway:", true, false,
			map[string]string{"X-Forwarded-For": "192.0.2.4, 192.0.2.8"}},
		{"admin route never attested", "GET", "/api/admin/agreements/drafts", "127.0.0.1:8680", "absent", false, false, nil},
		{"method outside ordinary path allowlist", "PUT", "/api/agreements/status", "127.0.0.1:8680", "absent", false, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			addr := localAddr
			if tc.public {
				addr = publicAddr
			}
			r, err := http.NewRequest(tc.method, "http://"+addr.String()+tc.path, nil)
			if err != nil {
				t.Fatal(err)
			}
			r.Host = tc.host
			for name, value := range tc.headers {
				r.Header.Set(name, value)
			}
			transport := &http.Transport{}
			if tc.badPeer {
				dialer := &net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP("127.0.0.3")}}
				transport.DialContext = dialer.DialContext
			}
			defer transport.CloseIdleConnections()
			res, err := (&http.Client{Transport: transport, Timeout: time.Second}).Do(r)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			data, err := io.ReadAll(io.LimitReader(res.Body, 2048))
			if res.StatusCode != http.StatusOK || string(data) != tc.expect || err != nil {
				t.Fatalf("status=%d attestation=%q err=%v; want %q", res.StatusCode, data, err, tc.expect)
			}
			t.Logf("attestation=%s", data)
		})
	}
}
