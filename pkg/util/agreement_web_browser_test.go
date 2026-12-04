package util

import (
	"encoding/base64"
	"testing"
	"time"
)

func TestWebAgreementBrowserCookieScopeAndLifetime(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	value, err := NewWebAgreementBrowserCookie(now)
	if err != nil {
		t.Fatal(err)
	}
	digest, expiry := WebAgreementBrowserProof(value, now.Add(time.Hour))
	if len(digest) != 64 || digest == value || !expiry.Equal(now.Add(WebAgreementBrowserTTL)) {
		t.Fatal("valid proof should produce a stable non-reusable digest and its fixed expiry")
	}
	next, err := NewWebAgreementBrowserCookie(now)
	if err != nil {
		t.Fatal(err)
	}
	if nextDigest, _ := WebAgreementBrowserProof(next, now); nextDigest == "" || nextDigest == digest {
		t.Fatal("two separate browsers must not share receipt identities")
	}
	registration, err := NewRegistrationBrowserCookieValue(now)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)-1] ^= 1
	for _, test := range []struct {
		name  string
		value string
		now   time.Time
	}{
		{"expired", value, expiry},
		{"future", value, now.Add(-time.Second)},
		{"malformed", value + "!", now},
		{"forged", base64.RawURLEncoding.EncodeToString(raw), now},
		{"other cookie purpose", registration, now},
	} {
		t.Run(test.name, func(t *testing.T) {
			if digest, until := WebAgreementBrowserProof(test.value, test.now); digest != "" || !until.IsZero() {
				t.Fatal("invalid cookie must not prove Web agreement acceptance")
			}
		})
	}
}
