package gateway

import (
	"net/netip"
	"strings"
	"testing"
)

func TestLocalAgreementAttestationOnManagedIngressOnly(t *testing.T) {
	proof := strings.Repeat("af012345", 8)
	config, err := embeddedTemplate("tiku-adapter.conf")
	if err != nil {
		t.Fatal(err)
	}
	inc, err := embeddedTemplate("tiku-proxy.inc")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`map "$tiku_local_agreement_peer:$scheme:$tiku_forwarded_proto:$server_port:$http_host:$http_forwarded:$http_x_forwarded_for:$http_x_forwarded_host:$http_x_forwarded_proto:$http_x_forwarded_port:$http_x_real_ip" $tiku_local_agreement_ingress`,
		`"1:http:http:8060:127.0.0.1:8060::::::" 1;`,
		`~^1:(POST|OPTIONS):/api/agreements/(devices|consents)$ 1;`,
		`~^1:(GET|OPTIONS):/api/agreements/(current|status)$ 1;`,
		`~^1:(GET|POST|OPTIONS):/api/agreements/decisions$ 1;`,
	} {
		if !strings.Contains(string(config), want) {
			t.Errorf("narrow local agreement ingress contract missing %s", want)
		}
	}
	if !strings.Contains(strings.Join(strings.Fields(string(inc)), " "), "proxy_set_header X-Tiku-Local-Agreement $tiku_local_agreement_attestation;") {
		t.Error("incoming marker is not overwritten or stripped by the managed proxy")
	}
	withBridge, err := localAgreementProxyConfig(proof, netip.MustParseAddr("172.19.0.1"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"geo $realip_remote_addr $tiku_local_agreement_peer",
		"127.0.0.0/8 1;",
		"172.19.0.1/32 1;",
		"map $tiku_local_agreement_request $tiku_local_agreement_attestation",
		"1 \"" + proof + "\";",
	} {
		if !strings.Contains(withBridge, want) {
			t.Errorf("attestation config missing a required directive")
		}
	}
	noBridge, err := localAgreementProxyConfig("", netip.MustParseAddr("172.19.0.1"))
	if err != nil || strings.Contains(noBridge, "172.19.0.1") || strings.Contains(noBridge, `1 "";`) {
		t.Fatal("absence of proof must emit no positive attestation")
	}
	for _, value := range []string{strings.ToUpper(proof), proof[:63], strings.Repeat("?", 64)} {
		if _, err = localAgreementProxyConfig(value, netip.Addr{}); err == nil {
			t.Error("non-canonical proof accepted")
		}
	}
	for _, cfg := range []string{
		`proxy_set_header X-Tiku-Local-Agreement $other;`,
		`add_header Any $tiku_local_agreement_attestation;`,
		`alias /run/tiku-gateway/;`,
	} {
		if reservedExternalConfig([]byte(cfg)) == "" {
			t.Errorf("operator configuration could expose or alter the private proof: %s", cfg)
		}
	}
}

func TestAgreementForwardedWireUsesOriginalPeer(t *testing.T) {
	config, e := embeddedTemplate("tiku-adapter.conf")
	if e != nil {
		t.Fatal(e)
	}
	inc, e := embeddedTemplate("tiku-proxy.inc")
	if e != nil {
		t.Fatal(e)
	}
	normalized := strings.Join(strings.Fields(string(config)), " ")
	for _, want := range []string{
		`map "$tiku_trusted_proto:$request_method:$uri" $tiku_route_xff`,
		`~^0:[^:]+:/api/(admin/)?agreements/ $realip_remote_addr;`,
		`~^1:[^:]+:/api/(admin/)?agreements/ $tiku_agreement_edge_ip;`,
		`~^[^:]+:/api/(admin/)?agreements/ "by=_tiku_agreement_gateway";`,
		`~^[^:]+:/api/extension-logs/(receipt-policy|batches)$ "by=_tiku_agreement_gateway";`,
		`~^0:(GET|POST):/api/extension-logs/script-ready$ $realip_remote_addr;`,
		`~^1:(GET|POST):/api/extension-logs/script-ready$ $tiku_status_edge_ip;`,
		`~^(GET|POST):/api/extension-logs/script-ready$ "by=_tiku_agreement_gateway";`,
		`~^0:GET:/api/user/diagnostic-agreements$ $realip_remote_addr;`,
		`~^1:GET:/api/user/diagnostic-agreements$ $tiku_agreement_edge_ip;`,
		`~^0:POST:/api/user/diagnostic-agreements/withdraw$ $realip_remote_addr;`,
		`~^1:POST:/api/user/diagnostic-agreements/withdraw$ $tiku_agreement_edge_ip;`,
		`~^GET:/api/user/diagnostic-agreements$ "by=_tiku_agreement_gateway";`,
		`~^POST:/api/user/diagnostic-agreements/withdraw$ "by=_tiku_agreement_gateway";`,
	} {
		if !strings.Contains(normalized, want) {
			t.Errorf("agreement-specific gateway configuration missing %s", want)
		}
	}
	if !strings.Contains(string(inc), "$tiku_agreement_forwarded;") || !strings.Contains(string(inc), "$tiku_local_agreement_xff;") ||
		!strings.Contains(normalized, `map $tiku_local_agreement_request $tiku_local_agreement_xff { default $tiku_route_xff; 1 $realip_remote_addr; }`) {
		t.Error("route-specific source and provenance do not reach backend")
	}
}

func TestRetentionPolicyWriteHasScopedAuditForwarding(t *testing.T) {
	config, err := embeddedTemplate("tiku-adapter.conf")
	if err != nil {
		t.Fatal(err)
	}
	normalized := strings.Join(strings.Fields(string(config)), " ")
	for _, want := range []string{
		`map "$tiku_trusted_proto:$request_method:$uri" $tiku_route_xff`,
		`~^0:PUT:/api/admin/extension-logs/settings$ $realip_remote_addr;`,
		`~^1:PUT:/api/admin/extension-logs/settings$ $tiku_agreement_edge_ip;`,
		`map "$request_method:$uri" $tiku_agreement_forwarded`,
		`~^PUT:/api/admin/extension-logs/settings$ "by=_tiku_agreement_gateway";`,
	} {
		if !strings.Contains(normalized, want) {
			t.Errorf("gateway policy-write audit contract missing %s", want)
		}
	}
}

func TestWebAccountConsentUsesScopedGatewaySource(t *testing.T) {
	config, err := embeddedTemplate("tiku-adapter.conf")
	if err != nil {
		t.Fatal(err)
	}
	normalized := strings.Join(strings.Fields(string(config)), " ")
	for _, want := range []string{
		`~^0:POST:/api/user/agreement$ $realip_remote_addr;`,
		`~^1:POST:/api/user/agreement$ $tiku_status_edge_ip;`,
		`~^POST:/api/user/agreement$ "by=_tiku_agreement_gateway";`,
	} {
		if !strings.Contains(normalized, want) {
			t.Errorf("gateway account consent source missing %s", want)
		}
	}
}

func TestDiagnosticStatusGatewaySourceNeverFallsBackToEdgeAddress(t *testing.T) {
	config, err := embeddedTemplate("tiku-adapter.conf")
	if err != nil {
		t.Fatal(err)
	}
	normalized := strings.Join(strings.Fields(string(config)), " ")
	for _, want := range []string{
		`map $http_x_forwarded_for $tiku_status_edge_ip { default ""; ~^[0-9A-Fa-f:.]+$ $http_x_forwarded_for; }`,
		`~^0:(POST|OPTIONS):/api/extension-logs/status(/admission)?$ $realip_remote_addr;`,
		`~^1:(POST|OPTIONS):/api/extension-logs/status(/admission)?$ $tiku_status_edge_ip;`,
		`~^(POST|OPTIONS):/api/extension-logs/status(/admission)?$ "by=_tiku_agreement_gateway";`,
	} {
		if !strings.Contains(normalized, want) {
			t.Errorf("gateway status source contract missing %s", want)
		}
	}
}
