package controller

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/middleware"
	"github.com/itihey/tikuAdapter/internal/registry"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

const testLoopbackGatewayProof = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestOrdinaryLoopbackAgreementLifecycle(t *testing.T) {
	t.Run("standalone", func(t *testing.T) { testOrdinaryLoopbackAgreementLifecycle(t, false) })
	t.Run("managed gateway", func(t *testing.T) { testOrdinaryLoopbackAgreementLifecycle(t, true) })
}

func testOrdinaryLoopbackAgreementLifecycle(t *testing.T, gateway bool) {
	t.Helper()
	db := newSearchControllerTestDB(t)
	if err := registry.EnsureAgreementSchema(db); err != nil {
		t.Fatal(err)
	}
	oldDB, oldBudget := agreementDB, enrollmentBudget
	agreementDB = func() *gorm.DB { return db }
	enrollmentBudget = newAgreementEnrollmentBudget()
	t.Cleanup(func() { agreementDB, enrollmentBudget = oldDB, oldBudget })

	const version, body = "v-local", "Local ordinary browser agreement fixture"
	store := service.AgreementStore{DB: db}
	draft, err := store.SaveDraft(0, 0, entity.AgreementContent{Version: version, Summary: "Local agreement", Body: body})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Publish(draft.ID, draft.Revision); err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	trusted := []string{"127.0.0.1/32", "::1/128"}
	router.Use(ScriptProxyHTTPS(trusted), ScriptHostBoundaryWithGateway(db, gateway, testLoopbackGatewayProof),
		AgreementSourcePolicy(trusted, gateway), middleware.CORS)
	mountLoopbackAgreementTestRoutes(router)
	call := func(method, path, secret, requestBody string, want int) *httptest.ResponseRecorder {
		t.Helper()
		q := httptest.NewRequest(method, "http://127.0.0.1:8060"+path, strings.NewReader(requestBody))
		q.RemoteAddr = "127.0.0.1:61342"
		q.Header.Set("Origin", "chrome-extension://"+strings.Repeat("a", 32))
		if gateway {
			setTestLoopbackGatewayHeaders(q)
		}
		if method == http.MethodOptions {
			q.Header.Set("Access-Control-Request-Method", http.MethodGet)
			q.Header.Set("Access-Control-Request-Headers", "authorization, x-agreement-device")
		}
		if secret != "" {
			q.Header.Set(agreementDeviceHeader, secret)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, q)
		if w.Code != want {
			t.Fatalf("%s %s = %d (%s); want %d", method, path, w.Code, w.Body.String(), want)
		}
		return w
	}
	if got := call("OPTIONS", "/api/agreements/status", "", "", 204); !strings.Contains(got.Header().Get("Access-Control-Allow-Headers"), "X-Agreement-Device") {
		t.Fatal("credentialed browser preflight was not allowed")
	}
	var installation struct {
		DeviceID         string
		DeviceCredential string
	}
	w := call("POST", "/api/agreements/devices", "", "", 201)
	if json.Unmarshal(w.Body.Bytes(), &installation) != nil || installation.DeviceID == "" || !strings.HasPrefix(installation.DeviceCredential, "agd_") {
		t.Fatal("fixture did not receive its logical installation")
	}
	secret := installation.DeviceCredential
	status := func(wantNeedsAcceptance bool) {
		t.Helper()
		var got service.AgreementStatus
		w := call("GET", "/api/agreements/status", secret, "", 200)
		if json.Unmarshal(w.Body.Bytes(), &got) != nil || got.DeviceID != installation.DeviceID ||
			got.NeedsAcceptance != wantNeedsAcceptance || got.ContentHash != service.AgreementContentHash(body) {
			t.Fatalf("incorrect status: %s", w.Body.String())
		}
	}
	status(true)
	w = call("GET", "/api/agreements/current?version="+version, secret, "", 200)
	if !strings.Contains(w.Body.String(), body) || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("expected pinned, uncached document")
	}
	call("GET", "/api/agreements/decisions", secret, "", 200)
	decision := fmt.Sprintf(`{"version":%q,"content_hash":%q,"epoch":0,"request_id":"65259521-b275-416d-9323-c1d2635f2191","action":"accept"}`, version, service.AgreementContentHash(body))
	call("POST", "/api/agreements/decisions", secret, decision, 200)
	status(false)
	call("GET", "/api/agreements/status", "agd_"+strings.Repeat("a", 43), "", 401)
}

func mountLoopbackAgreementTestRoutes(router *gin.Engine) {
	router.POST("/api/agreements/devices", EnrollAgreementDevice)
	router.GET("/api/agreements/status", AgreementDeviceStatus)
	router.GET("/api/agreements/current", CurrentAgreement)
	router.POST("/api/agreements/consents", SubmitAgreement)
	router.GET("/api/agreements/decisions", AgreementDecisionStatus)
	router.POST("/api/agreements/decisions", SubmitAgreementDecision)
}

func setTestLoopbackGatewayHeaders(q *http.Request) {
	q.Header.Set(localAgreementGatewayHeader, testLoopbackGatewayProof)
	q.Header.Set("Forwarded", agreementGatewayMark)
	q.Header.Set("X-Forwarded-For", "192.168.2.43")
	q.Header.Set("X-Forwarded-Proto", "http")
}

func TestOrdinaryLoopbackAgreementBoundary(t *testing.T) {
	db := newSearchControllerTestDB(t)
	if err := registry.EnsureAgreementSchema(db); err != nil {
		t.Fatal(err)
	}
	oldDB, oldBudget := agreementDB, enrollmentBudget
	agreementDB = func() *gorm.DB { return db }
	enrollmentBudget = newAgreementEnrollmentBudget()
	t.Cleanup(func() { agreementDB, enrollmentBudget = oldDB, oldBudget })
	if err := service.ConfigureSiteHosts([]string{"platform.example.test"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.ConfigureSiteHosts(nil) })

	const status = "/api/agreements/status"
	const addresses = "/api/agreements/devices"
	const d04 = "/api/extension-logs/status"
	trusted := []string{"127.0.0.1/32", "::1/128"}
	makeRouter := func(gateway bool, marker string) *gin.Engine {
		router := gin.New()
		router.Use(ScriptProxyHTTPS(trusted), ScriptHostBoundaryWithGateway(db, gateway, marker),
			AgreementSourcePolicy(trusted, gateway), D04StatusTransportBoundary, middleware.CORS)
		mountLoopbackAgreementTestRoutes(router)
		router.POST(d04, UploadClientStatusReport)
		router.GET("/api/extension-logs/receipt-policy", DiagnosticReceiptPolicy)
		return router
	}
	router := makeRouter(false, "")
	bundled := makeRouter(true, testLoopbackGatewayProof)
	noProof := makeRouter(true, "")
	badConfiguredProof := makeRouter(true, strings.ToUpper(testLoopbackGatewayProof))
	cases := []struct {
		name, method, host, peer, target string
		router                           *gin.Engine
		prepare                          func(*http.Request)
		want                             int
	}{
		{name: "direct operational port", host: "127.0.0.1:9021", router: router, want: 401},
		{name: "remote address and spoofed local Host", peer: "192.0.2.2:50300", router: router, want: 404},
		{name: "nonliteral local alias", host: "localhost:8060", router: router, want: 404},
		{name: "public configured HTTP still requires HTTPS", host: "platform.example.test", router: router, want: 403},
		{name: "unknown forwarding header on direct", router: router, prepare: func(q *http.Request) { q.Header.Set("X-Forwarded-Whatever", "") }, want: 404},
		{name: "gateway header doesn't apply in direct mode", router: router, prepare: setTestLoopbackGatewayHeaders, want: 404},
		{name: "remote page Origin", router: router, prepare: func(q *http.Request) { q.Header.Set("Origin", "https://external.example") }, want: 404},
		{name: "script lease identity", router: router, prepare: func(q *http.Request) { q.Header.Set("X-Script-Identity", "fixture") }, want: 404},
		{name: "script bearer namespace", router: router, prepare: func(q *http.Request) { q.Header.Set("Authorization", "Bearer sr_fixture") }, want: 404},
		{name: "unsupported preflight", method: "OPTIONS", router: router, prepare: func(q *http.Request) {
			q.Header.Set("Origin", "chrome-extension://"+strings.Repeat("a", 32))
			q.Header.Set("Access-Control-Request-Method", "POST")
		}, want: 404},
		{name: "script preflight", method: "OPTIONS", router: router, prepare: func(q *http.Request) {
			q.Header.Set("Origin", "chrome-extension://"+strings.Repeat("a", 32))
			q.Header.Set("Access-Control-Request-Method", "GET")
			q.Header.Set("Access-Control-Request-Headers", "x-agreement-device, x-script-identity")
		}, want: 404},
		{name: "managed gateway enrollment", method: "POST", target: addresses, router: bundled, prepare: setTestLoopbackGatewayHeaders, want: 201},
		{name: "gateway missing source cannot attest a private client", router: bundled, prepare: func(q *http.Request) {
			setTestLoopbackGatewayHeaders(q)
			q.Header.Del("X-Forwarded-For")
		}, want: 404},
		{name: "gateway cannot treat its own peer as direct browser", router: bundled, want: 404},
		{name: "stale or wrong marker", router: bundled, prepare: func(q *http.Request) {
			setTestLoopbackGatewayHeaders(q)
			q.Header.Set(localAgreementGatewayHeader, strings.Repeat("f", 64))
		}, want: 404},
		{name: "duplicate marker", router: bundled, prepare: func(q *http.Request) {
			setTestLoopbackGatewayHeaders(q)
			q.Header.Add(localAgreementGatewayHeader, testLoopbackGatewayProof)
		}, want: 404},
		{name: "missing configured marker", router: noProof, prepare: setTestLoopbackGatewayHeaders, want: 404},
		{name: "malformed configured marker", router: badConfiguredProof, prepare: setTestLoopbackGatewayHeaders, want: 404},
		{name: "nonloopback gateway peer", peer: "192.0.2.2:50300", router: bundled, prepare: setTestLoopbackGatewayHeaders, want: 404},
		{name: "gateway on loopback 8680", host: "127.0.0.1:8680", router: bundled, prepare: setTestLoopbackGatewayHeaders, want: 401},
		{name: "D04 local HTTP not allowed", method: "POST", target: d04, router: router, want: 404},
		{name: "D04 gateway-local HTTP not allowed", method: "POST", target: d04, router: bundled, prepare: setTestLoopbackGatewayHeaders, want: 404},
		{name: "private receipt policy still requires credentials", target: "/api/extension-logs/receipt-policy", router: router, want: 401},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			method, host, peer, target := tc.method, tc.host, tc.peer, tc.target
			if method == "" {
				method = http.MethodGet
			}
			if host == "" {
				host = "127.0.0.1:8060"
			}
			if peer == "" {
				peer = "127.0.0.1:61342"
			}
			if target == "" {
				target = status
			}
			q := httptest.NewRequest(method, "http://"+host+target, nil)
			q.RemoteAddr = peer
			if tc.prepare != nil {
				tc.prepare(q)
			}
			w := httptest.NewRecorder()
			tc.router.ServeHTTP(w, q)
			if w.Code != tc.want {
				t.Fatalf("%s %s: expected %d, got %d (%s)", method, target, tc.want, w.Code, w.Body.String())
			}
			if tc.want == 404 && w.Header().Get("Access-Control-Allow-Headers") != "" {
				t.Fatal("rejected source received agreement CORS")
			}
		})
	}
}
