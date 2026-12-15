package gateway

import (
	"encoding/hex"
	"fmt"
	"net/netip"
	"strings"
)

func localAgreementProxyConfig(proof string, bridge netip.Addr) (string, error) {
	if proof != "" {
		value, err := hex.DecodeString(proof)
		if err != nil || len(value) != 32 || strings.ToLower(proof) != proof {
			return "", fmt.Errorf("invalid local agreement attestation")
		}
	}
	var b strings.Builder
	b.WriteString("geo $realip_remote_addr $tiku_local_agreement_peer {\n default 0;\n")
	if proof != "" {
		b.WriteString(" 127.0.0.0/8 1;\n ::1/128 1;\n")
		if bridge.Is4() && bridge.IsPrivate() {
			fmt.Fprintf(&b, " %s/32 1;\n", bridge)
		}
	}
	b.WriteString("}\ngeo $realip_remote_addr $tiku_local_agreement_client_peer {\n default 0;\n")
	if proof != "" {
		b.WriteString(" 127.0.0.1/32 1;\n 10.0.0.0/8 1;\n 172.16.0.0/12 1;\n 192.168.0.0/16 1;\n")
		// A host-loopback publication may identify itself by the exact
		// bridge peer. That special case only attests the bound 8060 route.
		if bridge.Is4() && bridge.IsPrivate() {
			fmt.Fprintf(&b, " %s/32 0;\n", bridge)
		}
	}
	b.WriteString("}\nmap $tiku_local_agreement_request $tiku_local_agreement_attestation {\n default \"\";\n")
	if proof != "" {
		fmt.Fprintf(&b, " 1 %q;\n", proof)
	}
	b.WriteString("}\n")
	return b.String(), nil
}
