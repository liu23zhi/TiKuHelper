package main

import (
	"encoding/hex"
	"strings"
	"testing"
)

func TestLocalAgreementProofUsesFreshPrivateValue(t *testing.T) {
	first, e1 := newLocalAgreementProof()
	second, e2 := newLocalAgreementProof()
	decoded, err := hex.DecodeString(first)
	if e1 != nil || e2 != nil || err != nil || len(decoded) != 32 || first != strings.ToLower(first) || second == first {
		t.Fatal("expected fresh 32-byte lowercase-hex attestations")
	}
}

func TestLocalAgreementPublishedPeerRequiresExactOptIn(t *testing.T) {
	for _, value := range []string{"", "0", "true"} {
		t.Setenv("TIKU_LOCAL_AGREEMENT_PUBLISHED", value)
		if localAgreementPublishedPeer().IsValid() {
			t.Fatal("bridge peer was read without an explicit loopback publication")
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
