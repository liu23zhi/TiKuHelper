package main

import (
	"errors"
	"github.com/itihey/tikuAdapter/internal/gateway"
	"path/filepath"
	"strings"
	"testing"
)

func TestGatewayReloadsAcceptedProxiesOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "proxy.status")
	manager := &gateway.Manager{Root: t.TempDir(), CertificateDir: t.TempDir(), ConfigDir: t.TempDir(), ProxyConfig: gateway.StrictProxyConfig(), Check: func(string) error { return nil }}
	var policy []string
	readErr := errors.New("not initialized")
	load := func() ([]string, error) { return policy, readErr }
	refresh := func() {
		t.Helper()
		if err := refreshGateway(manager, load, path); err != nil {
			t.Fatal(err)
		}
	}
	refresh()
	if strings.Contains(manager.ProxyConfig, "set_real_ip_from") {
		t.Fatal("cold start grants XFF trust")
	}
	readErr = nil
	refresh()
	if !strings.Contains(manager.ProxyConfig, "set_real_ip_from 0.0.0.0/0;") {
		t.Fatal("empty list not applied")
	}
	policy = []string{"192.0.2.4"}
	refresh()
	applied := manager.ProxyConfig
	if !strings.Contains(applied, "192.0.2.4/32 1;") || strings.Contains(applied, "0.0.0.0/0") {
		t.Fatal(applied)
	}
	readErr = errors.New("failed")
	refresh()
	if manager.ProxyConfig != applied {
		t.Fatal("database failure discarded working policy")
	}
	readErr = nil
	policy = []string{"198.51.100.3"}
	manager.Reload = func() error { return errors.New("worker refused candidate") }
	if err := refreshGateway(manager, load, path); err == nil || manager.ProxyConfig != applied {
		t.Fatal("worker failure became active")
	}
}
