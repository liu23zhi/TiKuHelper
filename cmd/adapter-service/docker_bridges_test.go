package main

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

func TestLocalAgreementSingleIPv6Bridge(t *testing.T) {
	const one = "00000000000000000000000000000000 00 00000000000000000000000000000000 00 fd000000000000000000000000000001 00000400 00000000 00000000 00000003 eth0\n"
	if ip := localAgreementIPv6BridgePeer(strings.NewReader(one)); ip.String() != "fd00::1" {
		t.Fatal(ip)
	}
	if ip := localAgreementIPv6BridgePeer(strings.NewReader(one + one)); ip.IsValid() {
		t.Fatal(ip)
	}
}

func TestDirectPublicationOnlyAdmitsBridgeAndLoopback(t *testing.T) {
	handler := hostLoopbackPublication(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }), []netip.Addr{netip.MustParseAddr("172.19.0.1"), netip.MustParseAddr("fd00::1")})
	for peer, want := range map[string]int{"127.0.0.1:2023": 204, "[::1]:2023": 204, "172.19.0.1:3024": 204, "172.19.0.2:3024": 404, "[fd00::1]:1234": 204, "[fd00::2]:2345": 404, "198.51.100.2:80": 404} {
		r := httptest.NewRequest("GET", "http://127.0.0.1:8060/", nil)
		r.RemoteAddr = peer
		r.Header.Set("X-Forwarded-For", "127.0.0.1")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Errorf("peer %s got %d", peer, w.Code)
		}
	}
}

func TestLocalAgreementBridgePeerUsesOnePrivateKernelGateway(t *testing.T) {
	const heading = "Iface Destination Gateway Flags RefCnt Use Metric Mask MTU Window IRTT\n"
	const dockerDefault = "eth0 00000000 010013AC 0003 0 0 0 00000000 0 0 0\n"
	const dockerLink = "eth0 000013AC 00000000 0001 0 0 0 0000FFFF 0 0 0\n"
	const secondDefault = "eth1 00000000 010014AC 0003 0 0 10 00000000 0 0 0\n"
	for _, tc := range []struct{ name, routes, want string }{
		{"stock bridge", dockerDefault + dockerLink, "172.19.0.1"},
		{"not on local link", dockerDefault, "invalid IP"},
		{"wrong network interface", dockerDefault + strings.Replace(dockerLink, "eth0", "eth1", 1), "invalid IP"},
		{"multiple default routes", dockerDefault + dockerLink + secondDefault, "invalid IP"},
		{"invalid route", strings.Replace(dockerDefault, "010013AC", "bad", 1) + dockerLink, "invalid IP"},
		{"public default gateway", strings.Replace(dockerDefault, "010013AC", "01890ACB", 1) + dockerLink, "invalid IP"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := localAgreementBridgePeer(strings.NewReader(heading + tc.routes))
			if got.String() != tc.want {
				t.Errorf("gateway %s, want %s", got, tc.want)
			}
		})
	}
}
