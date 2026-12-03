package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func privateTestParent(t *testing.T) string {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("the fixture bundle is stored on a private WSL/POSIX filesystem")
	}
	parent := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	return parent
}

func TestLoopbackBundleWorksOnlyWithItsExplicitTestRoot(t *testing.T) {
	parent := privateTestParent(t)
	now := time.Now().UTC().Truncate(time.Second)
	bundle, err := generateBundle(parent, now)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(bundle.dir) != parent || bundle.notAfter != now.Add(2*time.Hour) {
		t.Fatal("expected a short-lived bundle in a new private directory")
	}
	dirInfo, err := os.Lstat(bundle.dir)
	if err != nil || !dirInfo.IsDir() || dirInfo.Mode().Perm() != 0700 {
		t.Fatal("expected an owner-only test bundle directory")
	}
	entries, err := os.ReadDir(bundle.dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || info.Size() == 0 {
			t.Fatalf("fixture artifact %s must be a private nonempty regular file", entry.Name())
		}
	}
	sort.Strings(names)
	if strings.Join(names, ",") != "ca.pem,server-key.pem,server.pem" {
		t.Fatalf("expected only public CA, public leaf and endpoint key, not a signing key: %v", names)
	}

	caPEM, err := os.ReadFile(filepath.Join(bundle.dir, "ca.pem"))
	if err != nil {
		t.Fatal(err)
	}
	block, rest := pem.Decode(caPEM)
	if block == nil || block.Type != "CERTIFICATE" || len(bytes.TrimSpace(rest)) != 0 {
		t.Fatal("expected one public test root")
	}
	root, err := x509.ParseCertificate(block.Bytes)
	if err != nil || !root.IsCA || !root.MaxPathLenZero || root.KeyUsage != x509.KeyUsageCertSign || !root.NotAfter.Equal(bundle.notAfter) {
		t.Fatal("expected a short-lived leaf-signing-only test root")
	}
	if got := rootFingerprint(root.Raw); got != bundle.caSHA256 || len(got) != 64 || got != strings.ToLower(got) {
		t.Fatal("the displayed SHA-256 must identify the generated public root")
	}
	if _, err := hex.DecodeString(bundle.caSHA256); err != nil {
		t.Fatal("invalid root fingerprint")
	}
	pair, err := tls.LoadX509KeyPair(filepath.Join(bundle.dir, "server.pem"), filepath.Join(bundle.dir, "server-key.pem"))
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil || leaf.IsCA || len(leaf.DNSNames) != 0 || len(leaf.IPAddresses) != 1 ||
		!leaf.IPAddresses[0].Equal(net.IPv4(127, 0, 0, 1)) || !leaf.NotAfter.Equal(bundle.notAfter) ||
		len(leaf.ExtKeyUsage) != 1 || leaf.ExtKeyUsage[0] != x509.ExtKeyUsageServerAuth {
		t.Fatal("expected a server-only certificate with exactly the IPv4 loopback SAN")
	}
	if leaf.VerifyHostname("127.0.0.2") == nil || leaf.VerifyHostname("localhost") == nil {
		t.Fatal("nonfixture addresses must not match")
	}

	var requests atomic.Int64
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	s.TLS = &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}
	s.StartTLS()
	t.Cleanup(s.Close)
	client := func(roots *x509.CertPool) *http.Client {
		transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}
		t.Cleanup(transport.CloseIdleConnections)
		return &http.Client{Transport: transport, Timeout: 3 * time.Second}
	}
	resp, err := client(x509.NewCertPool()).Get(s.URL)
	if resp != nil {
		resp.Body.Close()
	}
	var unknown x509.UnknownAuthorityError
	if !errors.As(err, &unknown) || requests.Load() != 0 {
		t.Fatal("an unrelated client must fail TLS before any request reaches the fixture")
	}
	roots := x509.NewCertPool()
	roots.AddCert(root)
	resp, err = client(roots).Get(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent || resp.TLS == nil || len(resp.TLS.VerifiedChains) != 1 || requests.Load() != 1 {
		t.Fatal("expected a strictly verified Go loopback TLS request using only the explicit test root")
	}
	t.Log("private three-file bundle verified: explicit root → 204, unrelated root pool → unknown authority and zero HTTP requests")
}

func TestTLSBundleRejectsNonprivateParent(t *testing.T) {
	dir := filepath.Join(privateTestParent(t), "unapproved-but-owned")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if exit := run([]string{"-parent", dir}, time.Now(), &stdout, &stderr); exit == 0 || stdout.Len() != 0 {
		t.Fatal("nonprivate parent must fail without displaying a bundle")
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatal("nonprivate parent was changed")
	}
}
