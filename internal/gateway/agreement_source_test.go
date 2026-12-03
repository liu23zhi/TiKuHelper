package gateway

import (
	"strings"
	"testing"
)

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
	if !strings.Contains(string(inc), "$tiku_agreement_forwarded;") || !strings.Contains(string(inc), "$tiku_route_xff;") {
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
