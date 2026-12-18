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
