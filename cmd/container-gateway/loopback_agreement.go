package main

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
)

func newLocalAgreementProof() (string, error) {
	var proof [32]byte
	if _, err := rand.Read(proof[:]); err != nil {
		return "", fmt.Errorf("generate local agreement attestation: %w", err)
	}
	return hex.EncodeToString(proof[:]), nil
}
