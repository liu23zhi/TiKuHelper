package gateway

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type tlsChainFixture struct {
	now                      time.Time
	root, intermediate, leaf []byte
	key                      []byte
}

func makeTLSChainFixture(t *testing.T) tlsChainFixture {
	t.Helper()
	now := time.Date(2026, time.December, 4, 15, 31, 58, 0, time.UTC)
	issue := func(serial int64, name string, hours int, ca bool, issuer *x509.Certificate, issuerKey *ecdsa.PrivateKey) (*x509.Certificate, *ecdsa.PrivateKey, []byte) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		cert := &x509.Certificate{SerialNumber: big.NewInt(serial), Subject: pkix.Name{CommonName: name},
			NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Duration(hours) * time.Hour),
			BasicConstraintsValid: true, IsCA: ca, KeyUsage: x509.KeyUsageDigitalSignature}
		if ca {
			cert.KeyUsage = x509.KeyUsageCertSign
		} else {
			cert.DNSNames = []string{name}
			cert.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		}
		if issuer == nil {
			issuer, issuerKey = cert, key
		}
		der, err := x509.CreateCertificate(rand.Reader, cert, issuer, key.Public(), issuerKey)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatal(err)
		}
		return parsed, key, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	}
	root, rootKey, rootPEM := issue(1, "Fixture Root", 4, true, nil, nil)
	ca, caKey, caPEM := issue(2, "Fixture Intermediate", 1, true, root, rootKey)
	_, leafKey, leafPEM := issue(3, "gateway.example", 2, false, ca, caKey)
	keyDER, err := x509.MarshalPKCS8PrivateKey(leafKey)
	if err != nil {
		t.Fatal(err)
	}
	return tlsChainFixture{now, rootPEM, caPEM, leafPEM, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})}
}

func TestScanCAFirstFullchainServesVerifiedHTTPS(t *testing.T) {
	f := makeTLSChainFixture(t)
	dir := t.TempDir()
	// Issuer certificates arrive before the server certificate and in reverse chain order.
	writeFixture(t, dir, "fullchain.pem", bytes.Join([][]byte{f.root, f.intermediate, f.leaf}, nil))
	writeFixture(t, dir, "privkey.key", f.key)
	var messages []string
	pairs, err := ScanCertificates(dir, f.now, func(s string) { messages = append(messages, s) })
	if err != nil || len(pairs) != 1 {
		t.Fatalf("want one TLS pair, got %d (error %v); diagnostics: %v", len(pairs), err, messages)
	}

	canonical := bytes.Join([][]byte{f.leaf, f.intermediate, f.root}, nil)
	if !bytes.Equal(pairs[0].CertificatePEM, canonical) || !pairs[0].ValidUntil.Equal(f.now.Add(time.Hour)) {
		t.Fatal("scanner did not preserve the complete chain or its validity in leaf-first order")
	}
	writeFixture(t, dir, "fullchain.pem", canonical)
	leafFirst, err := ScanCertificates(dir, f.now, nil)
	if err != nil || len(leafFirst) != 1 || leafFirst[0].ID != pairs[0].ID {
		t.Fatal("normalized bundle and its leaf-first snapshot must have the same identity")
	}

	keyPair, err := tls.X509KeyPair(pairs[0].CertificatePEM, pairs[0].KeyPEM)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprint(w, "gateway HTTPS ready")
	}))
	server.TLS = &tls.Config{Certificates: []tls.Certificate{keyPair}}
	server.StartTLS()
	defer server.Close()

	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(f.root) {
		t.Fatal("fixture root was not parsed")
	}
	transport := &http.Transport{TLSClientConfig: &tls.Config{
		RootCAs: roots, ServerName: "gateway.example", Time: func() time.Time { return f.now },
	}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
	response, err := client.Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != http.StatusOK || string(body) != "gateway HTTPS ready" {
		t.Fatalf("verified HTTPS response: status=%d body=%q error=%v", response.StatusCode, body, err)
	}
	t.Logf("verified HTTPS response: status=%d body=%q", response.StatusCode, body)
}

func TestScanCAFirstFullchainRejectsInvalidBundles(t *testing.T) {
	f := makeTLSChainFixture(t)
	other := makeTLSChainFixture(t)
	full := bytes.Join([][]byte{f.root, f.intermediate, f.leaf}, nil)
	for _, tc := range []struct {
		name, diagnostic string
		bundle, key      []byte
		now              time.Time
	}{
		{"CA only", "no server leaf", f.root, f.key, f.now},
		{"unrelated issuer", "cannot order", bytes.Join([][]byte{other.root, f.intermediate, f.leaf}, nil), f.key, f.now},
		{"expired leaf", "leaf certificate expired", full, f.key, f.now.Add(2 * time.Hour)},
		{"future leaf", "leaf certificate not yet valid", full, f.key, f.now.Add(-2 * time.Hour)},
		{"expired intermediate", "invalid or expired chain certificate", full, f.key, f.now.Add(time.Hour)},
		{"wrong private key", "no matching private key", full, other.key, f.now},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFixture(t, dir, "fullchain.pem", tc.bundle)
			writeFixture(t, dir, "privkey.key", tc.key)
			var messages []string
			pairs, err := ScanCertificates(dir, tc.now, func(s string) { messages = append(messages, s) })
			if err != nil || len(pairs) != 0 || !strings.Contains(strings.Join(messages, "\n"), tc.diagnostic) {
				t.Fatalf("want rejection with %q, got %d pairs (%v): %v", tc.diagnostic, len(pairs), err, messages)
			}
		})
	}
}
