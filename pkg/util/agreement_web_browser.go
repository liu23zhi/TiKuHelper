package util

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"time"
)

const WebAgreementBrowserTTL = 30 * 24 * time.Hour

const webAgreementBrowserPayloadSize = 8 + 16 // issuance second + random nonce

func webAgreementBrowserMAC(payload, key []byte) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("tiku:web-agreement-browser:v1\x00"))
	mac.Write(payload)
	return mac.Sum(nil)
}

func NewWebAgreementBrowserCookie(now time.Time) (string, error) {
	var payload [webAgreementBrowserPayloadSize]byte
	binary.BigEndian.PutUint64(payload[:8], uint64(now.Unix()))
	if _, err := rand.Read(payload[8:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(append(payload[:], webAgreementBrowserMAC(payload[:], browserSigning.Load().web)...)), nil
}

// WebAgreementBrowserProof recognizes only signed, unexpired browser identities.
// The receipt stores the digest, not the reusable cookie or browser metadata.
func WebAgreementBrowserProof(cookie string, now time.Time) (digest string, expires time.Time) {
	if len(cookie) != base64.RawURLEncoding.EncodedLen(webAgreementBrowserPayloadSize+sha256.Size) {
		return "", time.Time{}
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(cookie)
	if err != nil {
		return "", time.Time{}
	}
	payload := raw[:webAgreementBrowserPayloadSize]
	keys := browserSigning.Load()
	tag := raw[len(payload):]
	if !hmac.Equal(tag, webAgreementBrowserMAC(payload, keys.web)) && !(len(keys.legacy) >= 32 && now.Before(keys.migrated.Add(WebAgreementBrowserTTL)) && hmac.Equal(tag, webAgreementBrowserMAC(payload, keys.legacy))) {
		return "", time.Time{}
	}
	issued := time.Unix(int64(binary.BigEndian.Uint64(payload[:8])), 0).UTC()
	expires = issued.Add(WebAgreementBrowserTTL)
	if now.Before(issued) || !now.Before(expires) {
		return "", time.Time{}
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:]), expires
}
