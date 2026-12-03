// t07-winhttp-tls creates one disposable test CA and a 127.0.0.1 HTTPS
// server credential for the opt-in Windows/WSL WinHTTP fixture. It never
// accesses a trust store, a network service, or production key material.
package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

const bundleLifetime = 2 * time.Hour

type loopbackBundle struct {
	dir      string
	caSHA256 string
	notAfter time.Time
}

func rootFingerprint(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func privateBundleParent(path string) (string, error) {
	if runtime.GOOS != "linux" {
		return "", errors.New("generate the fixture material within WSL/Linux on a private POSIX filesystem")
	}
	parent, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	canonical, err := filepath.EvalSymlinks(parent)
	if err != nil || canonical != parent {
		return "", errors.New("use an existing private directory without symlinks in its path")
	}
	info, err := os.Lstat(parent)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return "", errors.New("bundle parent must have mode 0700")
	}
	return parent, nil
}

func fixtureSerial() (*big.Int, error) {
	n, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, err
	}
	return n.Add(n, big.NewInt(1)), nil
}

func generateBundle(parentPath string, now time.Time) (loopbackBundle, error) {
	parent, err := privateBundleParent(parentPath)
	if err != nil {
		return loopbackBundle{}, err
	}
	now = now.UTC().Truncate(time.Second)
	expires := now.Add(bundleLifetime)
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return loopbackBundle{}, err
	}
	endpointKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return loopbackBundle{}, err
	}
	rootSerial, err := fixtureSerial()
	if err != nil {
		return loopbackBundle{}, err
	}
	leafSerial, err := fixtureSerial()
	if err != nil {
		return loopbackBundle{}, err
	}
	root := &x509.Certificate{
		SerialNumber: rootSerial,
		Subject:      pkix.Name{CommonName: "TiKuHelper T07 disposable test root"},
		NotBefore:    now.Add(-time.Minute), NotAfter: expires,
		BasicConstraintsValid: true, IsCA: true, MaxPathLenZero: true,
		KeyUsage: x509.KeyUsageCertSign,
	}
	leaf := &x509.Certificate{
		SerialNumber: leafSerial,
		Subject:      pkix.Name{CommonName: "TiKuHelper T07 IPv4 loopback fixture"},
		NotBefore:    root.NotBefore, NotAfter: expires,
		BasicConstraintsValid: true,
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1)},
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	rootDER, err := x509.CreateCertificate(rand.Reader, root, root, &caKey.PublicKey, caKey)
	if err != nil {
		return loopbackBundle{}, err
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, root, &endpointKey.PublicKey, caKey)
	if err != nil {
		return loopbackBundle{}, err
	}
	// The CA signing key is never marshalled or written to disk.
	keyDER, err := x509.MarshalPKCS8PrivateKey(endpointKey)
	if err != nil {
		return loopbackBundle{}, err
	}
	defer clear(keyDER)
	dir, err := os.MkdirTemp(parent, "t07-winhttp-tls-")
	if err != nil {
		return loopbackBundle{}, err
	}
	files := []struct {
		name, typ string
		data      []byte
	}{
		{"ca.pem", "CERTIFICATE", rootDER},
		{"server.pem", "CERTIFICATE", leafDER},
		{"server-key.pem", "PRIVATE KEY", keyDER},
	}
	done := false
	defer func() {
		if !done {
			for _, file := range files {
				_ = os.Remove(filepath.Join(dir, file.name))
			}
			_ = os.Remove(dir)
		}
	}()
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return loopbackBundle{}, errors.New("output filesystem must support an owner-only POSIX directory")
	}
	for _, item := range files {
		f, err := os.OpenFile(filepath.Join(dir, item.name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return loopbackBundle{}, err
		}
		err = f.Chmod(0600)
		if err == nil {
			err = pem.Encode(f, &pem.Block{Type: item.typ, Bytes: item.data})
		}
		if err = errors.Join(err, f.Close()); err != nil {
			return loopbackBundle{}, err
		}
	}
	done = true
	return loopbackBundle{dir: dir, caSHA256: rootFingerprint(rootDER), notAfter: expires}, nil
}

func run(args []string, now time.Time, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("t07-winhttp-tls", flag.ContinueOnError)
	flags.SetOutput(stderr)
	parent := flags.String("parent", "", "existing 0700 WSL/Linux directory for a fresh two-hour bundle")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *parent == "" || flags.NArg() != 0 {
		fmt.Fprintln(stderr, "specify -parent and no extra arguments")
		return 2
	}
	bundle, err := generateBundle(*parent, now)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	fmt.Fprintf(stdout, "T07_TLS_DIR=%s\nT07_CA_SHA256=%s\nT07_EXPIRES_UTC=%s\n",
		bundle.dir, bundle.caSHA256, bundle.notAfter.Format(time.RFC3339))
	return 0
}

func main() {
	os.Exit(run(os.Args[1:], time.Now(), os.Stdout, os.Stderr))
}
