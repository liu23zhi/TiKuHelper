package api

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Exercise the actual fixture entry point without allowing an executable to
// start. The deliberately missing executable is reachable only for good TLS.
func TestExamDiagnosticConsentWinHTTPTLSPreflight(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("trusted fixture preflight runs on the Linux Go provider")
	}

	now := time.Now().UTC()
	ca, caKey, caDER := winHTTPPreflightCertificate(t, 1, now, true, nil, nil, nil)
	issuer, issuerKey, issuerDER := winHTTPPreflightCertificate(t, 2, now, true, nil, ca, caKey)
	_, _, otherRoot := winHTTPPreflightCertificate(t, 3, now, true, nil, nil, nil)

	for _, tc := range []struct {
		name       string
		ip         string
		certTime   time.Time
		roots      []byte
		usage      x509.ExtKeyUsage
		omitIssuer bool
		valid      bool
	}{
		{name: "valid_chain", ip: "127.0.0.1", certTime: now, roots: caDER, usage: x509.ExtKeyUsageServerAuth, valid: true},
		{name: "wrong_root", ip: "127.0.0.1", certTime: now, roots: otherRoot, usage: x509.ExtKeyUsageServerAuth},
		{name: "wrong_ip", ip: "127.0.0.2", certTime: now, roots: caDER, usage: x509.ExtKeyUsageServerAuth},
		{name: "expired_leaf", ip: "127.0.0.1", certTime: now.Add(-2 * time.Hour), roots: caDER, usage: x509.ExtKeyUsageServerAuth},
		{name: "client_auth_only", ip: "127.0.0.1", certTime: now, roots: caDER, usage: x509.ExtKeyUsageClientAuth},
		{name: "missing_intermediate", ip: "127.0.0.1", certTime: now, roots: caDER, usage: x509.ExtKeyUsageServerAuth, omitIssuer: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			leaf := &x509.Certificate{IPAddresses: []net.IP{net.ParseIP(tc.ip)}, ExtKeyUsage: []x509.ExtKeyUsage{tc.usage}}
			_, key, leafDER := winHTTPPreflightCertificate(t, 4, tc.certTime, false, leaf, issuer, issuerKey)
			tlsDir, workspace := t.TempDir(), t.TempDir()
			writePEM := func(name, kind string, ders ...[]byte) {
				t.Helper()
				var data bytes.Buffer
				for _, der := range ders {
					if err := pem.Encode(&data, &pem.Block{Type: kind, Bytes: der}); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.WriteFile(filepath.Join(tlsDir, name), data.Bytes(), 0600); err != nil {
					t.Fatal(err)
				}
			}
			writePEM("ca.pem", "CERTIFICATE", tc.roots)
			if tc.omitIssuer {
				writePEM("server.pem", "CERTIFICATE", leafDER)
			} else {
				writePEM("server.pem", "CERTIFICATE", leafDER, issuerDER)
			}
			keyDER, err := x509.MarshalPKCS8PrivateKey(key)
			if err != nil {
				t.Fatal(err)
			}
			writePEM("server-key.pem", "PRIVATE KEY", keyDER)
			if err := os.WriteFile(filepath.Join(workspace, "config.yaml"), []byte(winHTTPFixtureConfig), 0600); err != nil {
				t.Fatal(err)
			}
			missing := filepath.Join(tlsDir, "intentionally-missing-fixture.exe")
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			defer cancel()
			cmd := t07FixtureCommand(ctx, "TestExamDiagnosticConsentWinHTTPFixture", workspace, winHTTPFixtureWorkspace)
			cmd.Env = append(cmd.Env, winHTTPFixtureTLS+"="+tlsDir, winHTTPFixtureExe+"="+missing)
			output, err := cmd.CombinedOutput()
			if err == nil || ctx.Err() != nil {
				t.Fatalf("expected the controlled fixture worker to stop without launching an executable: %v", err)
			}
			reachedExec := strings.Contains(string(output), "fork/exec "+missing+":")
			if tc.valid {
				if !reachedExec {
					t.Fatalf("a valid loopback server chain did not reach the executable sentinel:\n%s", output)
				}
				t.Log("valid loopback server chain reached missing executable; no native client started")
				return
			}
			_, logsErr := os.Lstat(filepath.Join(workspace, "logs"))
			_, dbErr := os.Lstat(filepath.Join(workspace, "t07-winhttp-fixture.db"))
			if reachedExec || !errors.Is(logsErr, os.ErrNotExist) || !errors.Is(dbErr, os.ErrNotExist) {
				t.Fatalf("invalid TLS reached provider setup: native-exec=%t logs-created=%t db-created=%t", reachedExec, logsErr == nil, dbErr == nil)
			}
			// The original fixture already rejected the wrong IP SAN; don't
			// confuse its older error wording with a behavior regression.
			chainError := bytes.Contains(output, []byte("trusted fixture could not verify the loopback TLS chain under its isolated test CA"))
			oldIPError := tc.name == "wrong_ip" && bytes.Contains(output, []byte("trusted fixture requires a loopback IP SAN certificate and key"))
			if !chainError && !oldIPError {
				t.Fatalf("invalid TLS did not report certificate preflight failure:\n%s", output)
			}
			t.Log("TLS rejected before provider setup; no logs, database or native process")
		})
	}
}

func winHTTPPreflightCertificate(t *testing.T, serial int64, now time.Time, isCA bool, cert, issuer *x509.Certificate, issuerKey *ecdsa.PrivateKey) (*x509.Certificate, *ecdsa.PrivateKey, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if cert == nil {
		cert = &x509.Certificate{}
	}
	cert.SerialNumber = big.NewInt(serial)
	cert.NotBefore, cert.NotAfter = now.Add(-time.Hour), now.Add(time.Hour)
	cert.BasicConstraintsValid, cert.IsCA = true, isCA
	cert.KeyUsage = x509.KeyUsageDigitalSignature
	if isCA {
		cert.KeyUsage |= x509.KeyUsageCertSign
	}
	if issuer == nil {
		issuer, issuerKey = cert, key
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, issuer, &key.PublicKey, issuerKey)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return parsed, key, der
}
