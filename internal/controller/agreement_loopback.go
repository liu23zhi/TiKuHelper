package controller

import (
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

const (
	ordinaryLoopbackAgreementKey = "ordinary_loopback_agreement"
	localAgreementGatewayHeader  = "X-Tiku-Local-Agreement"
)

// ordinaryLoopbackAgreement admits only the ordinary agreement lifecycle. A
// forwarding header cannot create a local request on the standalone listener.
// In bundled mode the authenticated boundary is the private gateway peer and
// its sanitized assertion about the original HTTP listener and source.
func ordinaryLoopbackAgreement(c *gin.Context, bundledGateway bool, gatewayProof string) bool {
	r := c.Request
	if r.TLS != nil || c.GetBool(scriptProxyHTTPSKey) || !agreementPeer(r.RemoteAddr).IsLoopback() ||
		!ordinaryLoopbackAuthority(r.Host) || !ordinaryAgreementRequest(r) {
		return false
	}
	if bundledGateway {
		return r.Host == "127.0.0.1:8060" &&
			validLocalAgreementGatewayProof(r.Header, gatewayProof) &&
			singleHeader(r.Header, "Forwarded", agreementGatewayMark) &&
			singleHeader(r.Header, "X-Forwarded-Proto", "http")
	}
	for header := range r.Header {
		header = strings.ToLower(header)
		if header == "forwarded" || header == "x-real-ip" || header == "via" ||
			header == "x-tiku-local-agreement" || strings.HasPrefix(header, "x-forwarded-") {
			return false
		}
	}
	return true
}

func configLocalAgreementGatewayProof(proof string) string {
	if len(proof) != 64 || proof != strings.ToLower(proof) {
		return ""
	}
	if _, err := hex.DecodeString(proof); err != nil {
		return ""
	}
	return proof
}

func validLocalAgreementGatewayProof(h http.Header, expected string) bool {
	value := h.Values(localAgreementGatewayHeader)
	return expected != "" && len(value) == 1 &&
		subtle.ConstantTimeCompare([]byte(value[0]), []byte(expected)) == 1
}

func singleHeader(h http.Header, name, expected string) bool {
	value := h.Values(name)
	return len(value) == 1 && value[0] == expected
}

func ordinaryLoopbackAuthority(host string) bool {
	if host == "127.0.0.1" {
		return true
	}
	rawPort, ok := strings.CutPrefix(host, "127.0.0.1:")
	port, err := strconv.ParseUint(rawPort, 10, 16)
	return ok && err == nil && port > 0 && rawPort == strconv.FormatUint(port, 10)
}

func ordinaryAgreementRequest(r *http.Request) bool {
	if len(r.Header.Values("X-Script-Identity")) != 0 || len(r.Header.Values("X-Script-Token")) != 0 {
		return false
	}
	for _, value := range r.Header.Values("Authorization") {
		fields := strings.Fields(value)
		if len(fields) == 2 && strings.EqualFold(fields[0], "Bearer") && strings.HasPrefix(fields[1], "sr_") {
			return false
		}
	}
	origins := r.Header.Values("Origin")
	if len(origins) > 1 || (len(origins) == 1 && !localAgreementOrigin(origins[0], r.Host)) {
		return false
	}
	method := r.Method
	if method == http.MethodOptions {
		preflight := r.Header.Values("Access-Control-Request-Method")
		if len(origins) != 1 || len(preflight) != 1 {
			return false
		}
		method = preflight[0]
		for _, value := range r.Header.Values("Access-Control-Request-Headers") {
			for _, field := range strings.Split(value, ",") {
				field = strings.ToLower(strings.TrimSpace(field))
				if field == "x-script-identity" || field == "x-script-token" {
					return false
				}
			}
		}
	}
	switch r.URL.Path {
	case "/api/agreements/devices", "/api/agreements/consents":
		return method == http.MethodPost
	case "/api/agreements/current", "/api/agreements/status":
		return method == http.MethodGet
	case "/api/agreements/decisions":
		return method == http.MethodGet || method == http.MethodPost
	}
	return false
}

func localAgreementOrigin(origin, host string) bool {
	if origin == "http://"+host {
		return true
	}
	id, ok := strings.CutPrefix(origin, "chrome-extension://")
	if !ok || len(id) != 32 {
		return false
	}
	for _, c := range id {
		if c < 'a' || c > 'p' {
			return false
		}
	}
	return true
}

func ordinaryAgreementTransport(c *gin.Context, op string) bool {
	return c.GetBool(ordinaryLoopbackAgreementKey) || agreementTLS(c, op)
}
