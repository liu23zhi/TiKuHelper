package api

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/controller"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/internal/registry/manager"
	"github.com/itihey/tikuAdapter/internal/service"
)

const (
	ordinaryBrowserDriver  = "T07_ORDINARY_BROWSER_DRIVER"
	ordinaryDoubleConflict = "T07_ORDINARY_BROWSER_DOUBLE_CONFLICT"
	ordinaryWithdrawal     = "T07_ORDINARY_BROWSER_WITHDRAWAL"
	ordinaryFreshInstall   = "T07_ORDINARY_BROWSER_FRESH_INSTALL"
	ordinaryCrossTab       = "T07_ORDINARY_BROWSER_CROSS_TAB_ADMISSION"
	ordinaryBrowserRetry   = "T08_ORDINARY_BROWSER_RETRY"
	ordinaryBrowserDenial  = "T08_ORDINARY_BROWSER_DENIAL"
	ordinaryBrowserDir     = "T07_ORDINARY_BROWSER_WORKSPACE"
	ordinaryBrowserDSN     = "sqlite:t07-ordinary-browser.db"
)

var ordinaryBrowserOrigin = regexp.MustCompile(`^chrome-extension://[a-p]{32}$`)
var ordinaryBrowserUUID = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$`)

type browserAdmission struct {
	Device   string `json:"deviceId"`
	Instance string `json:"clientInstance"`
	Status   int    `json:"-"`
	Conflict bool   `json:"-"`
}

type ordinaryBrowserScenario uint8

const (
	ordinaryBrowserLifecycle ordinaryBrowserScenario = iota
	ordinaryBrowserDoubleConflict
	ordinaryBrowserWithdrawal
	ordinaryBrowserFreshInstall
	ordinaryBrowserCrossTab
)

// This observation belongs to the loopback wrapper, not the real Gin receipt
// observer. Only the first two attempts are faulted, before any journal write.
type ordinaryBrowserRetryObservation struct {
	armed       bool
	attempts    int
	firstBody   []byte
	lastArrival time.Time
	delays      [2]time.Duration
	failure     string
}

func (o *ordinaryBrowserRetryObservation) initialFault(input []byte, at time.Time) int {
	if !o.armed || o.attempts >= 3 {
		return 0
	}
	if _, err := os.Lstat("logs/client"); !os.IsNotExist(err) {
		o.failure = "diagnostic storage appeared before the first actual Gin commit"
	}
	if o.attempts == 0 {
		o.firstBody = bytes.Clone(input)
	} else {
		if !bytes.Equal(o.firstBody, input) {
			o.failure = "the retry after an HTTP failure changed its batch bytes"
		}
		o.delays[o.attempts-1] = at.Sub(o.lastArrival)
	}
	o.lastArrival = at
	o.attempts++
	switch o.attempts {
	case 1:
		return http.StatusTooManyRequests
	case 2:
		return http.StatusServiceUnavailable
	default:
		return 0
	}
}

// Check the literal wire properties: a decoded empty string alone cannot
// distinguish omitted browser_id from a field explicitly set to "" or null.
func ordinaryDiagnosticWireOmitsBrowserID(batch, receipt []byte) bool {
	objectWithoutBrowserID := func(data []byte) (map[string]json.RawMessage, bool) {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
			return nil, false
		}
		_, present := fields["browser_id"]
		return fields, !present
	}
	if _, ok := objectWithoutBrowserID(batch); !ok {
		return false
	}
	fields, ok := objectWithoutBrowserID(receipt)
	if !ok {
		return false
	}
	_, ok = objectWithoutBrowserID(fields["scope"])
	return ok
}

func TestOrdinaryDiagnosticWireOmitsBrowserID(t *testing.T) {
	const batch = `{"mode":"extension"}`
	const receipt = `{"scope":{"mode":"extension"}}`
	cases := []struct {
		name, batch, receipt string
		ok                   bool
	}{
		{"omitted", batch, receipt, true},
		{"batch empty", `{"mode":"extension","browser_id":""}`, receipt, false},
		{"batch null", `{"mode":"extension","browser_id":null}`, receipt, false},
		{"receipt scope empty", batch, `{"scope":{"mode":"extension","browser_id":""}}`, false},
		{"receipt scope null", batch, `{"scope":{"mode":"extension","browser_id":null}}`, false},
		{"receipt top-level field", batch, `{"scope":{"mode":"extension"},"browser_id":""}`, false},
		{"missing scope", batch, `{}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ordinaryDiagnosticWireOmitsBrowserID([]byte(tc.batch), []byte(tc.receipt)); got != tc.ok {
				t.Fatalf("wire omits browser_id = %t; want %t", got, tc.ok)
			}
		})
	}
}

// TestOrdinaryBrowserGinLoopbackFixture is an opt-in cross-repo test, not a
// launcher or a remote test client. Start it from a Linux private workspace;
// the real unsigned Chrome driver imports only the temporary public CA into
// its own fresh NSS profile and opens only an inert, locally supplied page.
func TestOrdinaryBrowserGinLoopbackFixture(t *testing.T) {
	runOrdinaryBrowserGinFixture(t, ordinaryBrowserLifecycle)
}

// TestOrdinaryBrowserGinDoubleConflictFixture uses two preexisting competing
// admissions, not response substitution. Diagnostics and business routes are
// unavailable in this mode.
func TestOrdinaryBrowserGinDoubleConflictFixture(t *testing.T) {
	if os.Getenv(ordinaryDoubleConflict) != "1" {
		t.Skip("ordinary Chrome/Gin double conflict fixture not selected")
	}
	runOrdinaryBrowserGinFixture(t, ordinaryBrowserDoubleConflict)
}

// TestOrdinaryBrowserGinWithdrawalFixture proves a real consent withdrawal
// independently of business-device admission and keeps the original receipt.
func TestOrdinaryBrowserGinWithdrawalFixture(t *testing.T) {
	if os.Getenv(ordinaryWithdrawal) != "1" {
		t.Skip("ordinary Chrome/Gin withdrawal fixture not selected")
	}
	runOrdinaryBrowserGinFixture(t, ordinaryBrowserWithdrawal)
}

// TestOrdinaryBrowserGinFreshInstallFixture starts without any seeded device,
// then proves the only registration and its cold profile reuse.
func TestOrdinaryBrowserGinFreshInstallFixture(t *testing.T) {
	if os.Getenv(ordinaryFreshInstall) != "1" {
		t.Skip("ordinary Chrome/Gin fresh install fixture not selected")
	}
	runOrdinaryBrowserGinFixture(t, ordinaryBrowserFreshInstall)
}

// TestOrdinaryBrowserGinCrossTabAdmissionFixture isolates two already-open
// content-script worlds from the diagnostic receipt/replay lifecycle.
func TestOrdinaryBrowserGinCrossTabAdmissionFixture(t *testing.T) {
	if os.Getenv(ordinaryCrossTab) != "1" {
		t.Skip("ordinary Chrome/Gin cross-tab admission fixture not selected")
	}
	runOrdinaryBrowserGinFixture(t, ordinaryBrowserCrossTab)
}

func runOrdinaryBrowserGinFixture(t *testing.T, scenario ordinaryBrowserScenario) {
	t.Helper()
	doubleConflict := scenario == ordinaryBrowserDoubleConflict
	withdrawal := scenario == ordinaryBrowserWithdrawal
	freshInstall := scenario == ordinaryBrowserFreshInstall
	crossTab := scenario == ordinaryBrowserCrossTab
	retry := scenario == ordinaryBrowserLifecycle && os.Getenv(ordinaryBrowserRetry) == "1"
	var wantDenial int
	if mode := os.Getenv(ordinaryBrowserDenial); mode != "" {
		if scenario != ordinaryBrowserLifecycle || retry {
			t.Fatal("batch denial cannot share another ordinary-browser fixture mode")
		}
		switch mode {
		case "401":
			wantDenial = http.StatusUnauthorized
		case "403":
			wantDenial = http.StatusForbidden
		default:
			t.Fatal("ordinary-browser batch denial must be 401 or 403")
		}
	}
	driver := os.Getenv(ordinaryBrowserDriver)
	if driver == "" {
		t.Skip("ordinary Chrome/Gin fixture not selected")
	}
	if runtime.GOOS != "linux" || !filepath.IsAbs(driver) || filepath.Ext(driver) != ".mjs" {
		t.Fatal("select the local ordinary-browser fixture in Linux/WSL")
	}
	if !t07IsolatedFixtureChild(t, ordinaryBrowserDir, ordinaryBrowserDSN, "T07_ORDINARY_CHROME_STAGE ") {
		return
	}
	const primary, competing = int32(942), int32(943)
	const local, legacyDevice = "127.0.0.1", "42222222-2222-4222-8222-222222222222"
	const admissionPath = "/api/user/device-admission"
	mgr, err := manager.CreateManager()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := mgr.CloseManager(); err != nil {
			t.Error(err)
		}
	})
	db := mgr.GetDB()
	if err := service.ConfigureSiteHosts([]string{local}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.ConfigureSiteHosts(nil) })
	newToken := func(owner int32, fixtureLabel string) string {
		var b [32]byte
		if _, err := rand.Read(b[:]); err != nil {
			t.Fatal(err)
		}
		// Match production's case-normalized hex access token and store only
		// its hash, not the token itself as seedHostAccount's display label.
		token := hex.EncodeToString(b[:])
		id := seedHostAccount(t, db, owner, fixtureLabel, 4)
		digest := sha256.Sum256([]byte(token))
		update := db.Model(&entity.AccessToken{}).Where("id = ?", id).Update("token_hash", hex.EncodeToString(digest[:]))
		if update.Error != nil || update.RowsAffected != 1 {
			t.Fatal("could not bind the random synthetic access token")
		}
		return token
	}
	primaryToken := newToken(primary, "ordinary-primary-fixture")
	var competingToken string
	if !freshInstall {
		competingToken = newToken(competing, "ordinary-other-fixture")
	}
	extensionStore, err := service.ClientAgreementStore(db, service.ClientKindExtension)
	if err != nil {
		t.Fatal(err)
	}
	release, err := extensionStore.Current()
	if err != nil {
		t.Fatal(err)
	}
	if extensionStore.Scope == "" {
		// A preserved pre-split fixture still has only the shared head.
		requireBuiltInAgreementRelease(t, db)
	} else if extensionStore.Scope != service.ClientKindExtension || release.Scope != service.ClientKindExtension ||
		release.Summary != service.AgreementTemplate(service.ClientKindExtension).Summary ||
		release.Version != "v1.0" || service.AgreementContentHash(release.Body) != service.ExtensionAgreementHash {
		t.Fatal("ordinary browser must sign the extension release only")
	}
	if release.Scope == service.ClientKindExtension {
		seen := map[string]bool{}
		for _, kind := range []string{service.AgreementWebUI, service.ClientKindExtension, service.AgreementNativeBrowser, service.ClientKindExamClient} {
			actual, err := (service.AgreementStore{DB: db, Scope: kind}).Current()
			expected := service.AgreementTemplate(kind)
			hash := service.AgreementContentHash(actual.Body)
			if err != nil || actual.Scope != kind || actual.Version != expected.Version || actual.Body != expected.Body || seen[hash] {
				t.Fatalf("expected an independent published release for %s", kind)
			}
			seen[hash] = true
		}
	}
	releaseHash := service.AgreementContentHash(release.Body)
	withSwitch := release.Summary == "用户协议与必要运行日志告知" &&
		((release.Version == "v1.0" && releaseHash == service.ExtensionAgreementHash) ||
			(release.Version == "v1.0" && (releaseHash == "6870b60240f47a3db880ba7cde2cfcfa5ee19cbfccc48a98ddbfea0a2bbce887" ||
				releaseHash == "881bbf7472d15bbb8e1a4e3da809c4efe9bb2c46f9d22b6e5ec91c23874aaf1b" ||
				releaseHash == "0762f23028b441737c54785ed58f3a6cbcca27aa92a2d692a03928f3fb42c016" || releaseHash == "93a4c6d73427092e5b2f0154549bf40b70dfcae81f65a41128e3abdc9739b1c2" ||
				releaseHash == "30c6544c1425ede959e7ce6f5611990a67e7f2c83665e0b6f328d8c567caa305" || releaseHash == "3f4434fa3d06ba0dc285ed3ad9cafa27b4046440c4e11a788f57de9eac643ca0")) ||
			(release.Version == "v1.3-extension" && releaseHash == "2fea41dd85cd09aa84eb89a163a13c48b37eade993ecff7bcedfb11379fcdf94"))
	gin.SetMode(gin.TestMode)
	router := gin.New()
	if err := router.SetTrustedProxies(nil); err != nil {
		t.Fatal(err)
	}
	router.Use(controller.ScriptHostBoundary(db), controller.AgreementSourcePolicy(nil, false))
	SetAPIRouter(router)
	// Seed the collision through the ordinary admission handler itself, with a
	// different synthetic account. Only primaryToken goes to the browser.
	seedCompetingDevice := func(device, instance string) {
		t.Helper()
		body, err := json.Marshal(browserAdmission{Device: device, Instance: instance})
		if err != nil {
			t.Fatal("could not encode the other owner's fixture device")
		}
		req := httptest.NewRequest(http.MethodPost, "https://127.0.0.1"+admissionPath, bytes.NewReader(body))
		req.RemoteAddr = "127.0.0.1:48872"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+competingToken)
		seed := httptest.NewRecorder()
		router.ServeHTTP(seed, req)
		var receipt struct {
			Admitted bool   `json:"admitted"`
			Device   string `json:"deviceId"`
		}
		if seed.Code != http.StatusOK || json.Unmarshal(seed.Body.Bytes(), &receipt) != nil ||
			!receipt.Admitted || receipt.Device != device {
			t.Fatalf("other owner's fixture admission did not return its matching receipt: %d", seed.Code)
		}
	}
	if !freshInstall {
		seedCompetingDevice(legacyDevice, "fixture-other-owner")
	}
	certificate, caFile := ordinaryBrowserTestCertificate(t)
	listener, err := net.Listen("tcp4", local+":0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	const batchPath, policyPath, decisionPath = "/api/extension-logs/batches", "/api/extension-logs/receipt-policy", "/api/agreements/decisions"
	const runLogPath = "/api/extension-logs/extension-run-log"
	const switchPath = "/api/extension-logs/switch-state"
	type switchSnapshot struct {
		Device  string `json:"device_id"`
		Enabled *bool  `json:"enabled"`
		Changed *bool  `json:"changed"`
	}
	switchReports := make(chan switchSnapshot, 4)
	allow := map[string]string{
		"/api/agreements/devices":  "POST",
		"/api/agreements/current":  "GET",
		"/api/agreements/status":   "GET",
		"/api/agreements/contacts": "GET",
		decisionPath:               "GET POST",
		policyPath:                 "GET",
		batchPath:                  "POST", admissionPath: "POST",
	}
	// Segmented run logs have their own consent-protected Gin route and
	// SQLite storage. They are not page-event batches or admission receipts.
	if release.Scope == service.ClientKindExtension && release.Version == "v1.0" && releaseHash == service.ExtensionAgreementHash {
		allow[runLogPath] = "POST"
	}
	if withSwitch {
		allow[switchPath] = "POST"
	}
	if doubleConflict || freshInstall || crossTab {
		// A newly admitted host can report its initial toolbar state. The
		// report must be preceded by an enabled policy and is not a log batch.
		if !withSwitch {
			delete(allow, policyPath)
		}
		delete(allow, batchPath)
	}
	var mu sync.Mutex
	var admissions []browserAdmission
	var admittedProof, switchPolicyProof string
	runLogPolicies := make(map[string]bool)
	var deviceReads, boundReads int
	var logs ordinaryBrowserLogObservation
	var revoked ordinaryBrowserWithdrawalObservation
	var retries ordinaryBrowserRetryObservation
	var denial struct {
		armed, enabledBefore, changed, exactReply bool
		attempts                                  int
		replyAt                                   time.Time
	}
	denialRelease := make(chan struct{})
	releaseDenial := sync.OnceFunc(func() { close(denialRelease) })
	defer releaseDenial()
	var unexpected, requestsAfterWithdrawal int
	authority := listener.Addr().String()
	endpoint := func(w http.ResponseWriter, r *http.Request) {
		if withdrawal {
			mu.Lock()
			if revoked.observeCold {
				// Include preflights, agreement status/notice and every wake-up.
				requestsAfterWithdrawal++
			}
			mu.Unlock()
		}
		methods := allow[r.URL.Path]
		origin := r.Header.Get("Origin")
		if r.TLS == nil || r.Host != authority || methods == "" ||
			(r.Method != http.MethodOptions && (len(r.Header.Values("X-Client-Mode")) != 1 || r.Header.Get("X-Client-Mode") != service.ClientKindExtension)) ||
			(r.Method != http.MethodOptions && !strings.Contains(" "+methods+" ", " "+r.Method+" ")) ||
			(origin != "" && !ordinaryBrowserOrigin.MatchString(origin)) || r.Header.Get("X-Script-Identity") != "" || r.Header.Get("Cookie") != "" {
			mu.Lock()
			unexpected++
			mu.Unlock()
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodGet && (r.URL.Path == "/api/agreements/status" || r.URL.Path == decisionPath) && r.Header.Get("Authorization") == "Bearer "+primaryToken {
			mu.Lock()
			deviceReads++
			device := r.Header.Get("X-Device-Id")
			if !freshInstall && (len(r.Header.Values("X-Device-Id")) != 1 || !ordinaryBrowserUUID.MatchString(device)) {
				unexpected++
			}
			if len(admissions) > 0 && admissions[len(admissions)-1].Status == http.StatusOK && device == admissions[len(admissions)-1].Device && r.Header.Get("X-Agreement-Device") == admittedProof {
				boundReads++
			}
			mu.Unlock()
		}
		runLogPost := r.Method == http.MethodPost && r.URL.Path == runLogPath
		policyRead := r.Method == http.MethodGet && r.URL.Path == policyPath
		switchPost := withSwitch && r.Method == http.MethodPost && r.URL.Path == switchPath
		admissionOrBatch := r.Method == http.MethodPost && (r.URL.Path == admissionPath || r.URL.Path == batchPath)
		withdrawalDecision := withdrawal && r.Method == http.MethodPost && r.URL.Path == decisionPath
		withdrawalPolicy := withdrawal && policyRead
		denialBatch := wantDenial != 0 && r.Method == http.MethodPost && r.URL.Path == batchPath
		denialPolicy := wantDenial != 0 && policyRead
		if retry && r.Method == http.MethodPost && r.URL.Path == decisionPath {
			// The browser still uses the real explicit consent routes. Ensure
			// visiting them never creates diagnostic storage before approval.
			mu.Lock()
			if !retries.armed {
				if _, err := os.Lstat("logs/client"); !os.IsNotExist(err) {
					retries.failure = "diagnostic storage appeared before a real consent decision"
				}
			}
			mu.Unlock()
		}
		if !switchPost && !admissionOrBatch && !withdrawalDecision && !policyRead && !runLogPost {
			router.ServeHTTP(w, r)
			return
		}
		var candidate browserAdmission
		requestBody, err := io.ReadAll(io.LimitReader(r.Body, (64<<10)+1))
		if err != nil || len(requestBody) > 64<<10 ||
			(r.URL.Path == admissionPath && json.Unmarshal(requestBody, &candidate) != nil) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		firstDenialBatch := false
		if denialBatch {
			mu.Lock()
			denial.attempts++
			firstDenialBatch = denial.attempts == 1
			eligible := denial.armed && denial.enabledBefore
			mu.Unlock()
			if firstDenialBatch {
				var packet ordinaryBrowserPacket
				proof := r.Header.Get("X-Agreement-Device")
				if !eligible || r.Header.Get("Authorization") != "Bearer "+primaryToken ||
					len(proof) != 47 || !strings.HasPrefix(proof, "agd_") || json.Unmarshal(requestBody, &packet) != nil ||
					packet.Mode != extensionlogs.ModeExtension || packet.BrowserID != "" || len(packet.Entries) != 1 ||
					packet.Entries[0].Event != "extension.ready" {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				// The browser really staged this POST after an enabled policy.
				// Only the temporary provider state changes. The original browser
				// credentials and body still go through the full Gin route below.
				select {
				case <-denialRelease:
				case <-r.Context().Done():
					return
				}
				var changeErr error
				if wantDenial == http.StatusUnauthorized {
					digest := sha256.Sum256([]byte(primaryToken))
					res := db.WithContext(r.Context()).Model(&entity.AccessToken{}).
						Where("user_id = ? AND token_hash = ? AND status = ?", primary, hex.EncodeToString(digest[:]), "enabled").
						Update("status", "disabled")
					if res.Error != nil || res.RowsAffected != 1 {
						w.WriteHeader(http.StatusInternalServerError)
						return
					}
				} else {
					policy, err := extensionlogs.Default.Policy()
					if err != nil || !policy.Enabled {
						w.WriteHeader(http.StatusInternalServerError)
						return
					}
					policy.Enabled = false
					changeErr = extensionlogs.Default.SetPolicy(policy)
				}
				if changeErr != nil {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				mu.Lock()
				denial.changed = true
				mu.Unlock()
			}
		}
		if retry && r.Method == http.MethodPost && r.URL.Path == batchPath && r.Header.Get("Authorization") == "Bearer "+primaryToken &&
			strings.HasPrefix(r.Header.Get("X-Agreement-Device"), "agd_") {
			mu.Lock()
			status := retries.initialFault(requestBody, time.Now())
			mu.Unlock()
			if status != 0 {
				// Give Chromium a visible HTTP status, not a CORS/network error.
				// The private wrapper is the only source of these responses.
				w.Header().Set("Access-Control-Allow-Origin", "*")
				w.Header().Set("Cache-Control", "no-store")
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
				if status == http.StatusTooManyRequests {
					_, _ = io.WriteString(w, `{"code":"diagnostic_capacity"}`)
				} else {
					_, _ = io.WriteString(w, `{"code":"diagnostic_unavailable"}`)
				}
				return
			}
		}
		r.Body = io.NopCloser(bytes.NewReader(requestBody))
		view := httptest.NewRecorder()
		router.ServeHTTP(view, r)
		mu.Lock()
		discard := false
		if policyRead && r.URL.RawQuery == "mode=extension" && r.Header.Get("Authorization") == "Bearer "+primaryToken {
			runLogPolicies[r.Header.Get("X-Agreement-Device")] = view.Code == http.StatusOK && view.Body.String() == `{"enabled":true,"transport":"receipt-v1"}`
		}
		switch {
		case runLogPost:
			// An agreement event can precede admission. Until a replacement
			// succeeds the extension still has its original local device ID.
			var segment struct {
				Device string `json:"device_id"`
				Launch string `json:"launch_id"`
			}
			proof := r.Header.Get("X-Agreement-Device")
			valid := json.Unmarshal(requestBody, &segment) == nil && ordinaryBrowserUUID.MatchString(segment.Launch) &&
				r.Header.Get("Authorization") == "Bearer "+primaryToken && proof != "" && runLogPolicies[proof] &&
				view.Code == http.StatusNoContent && view.Body.Len() == 0
			if len(admissions) > 0 && admissions[len(admissions)-1].Status == http.StatusOK {
				valid = valid && proof == admittedProof && segment.Device == admissions[len(admissions)-1].Device
			} else {
				valid = valid && !freshInstall && segment.Device == legacyDevice
			}
			if !valid {
				unexpected++
				t.Error("unexpected extension run-log segment, policy, identity or Gin acknowledgement")
			}
		case switchPost:
			var snapshot switchSnapshot
			d := json.NewDecoder(bytes.NewReader(requestBody))
			d.DisallowUnknownFields()
			proof := r.Header.Get("X-Agreement-Device")
			if d.Decode(&snapshot) != nil || d.Decode(new(any)) != io.EOF || snapshot.Enabled == nil || snapshot.Changed == nil ||
				len(admissions) == 0 || admissions[len(admissions)-1].Status != http.StatusOK || admissions[len(admissions)-1].Device != snapshot.Device ||
				r.URL.RawQuery != "" || r.Header.Get("Authorization") != "Bearer "+primaryToken || proof == "" || proof != admittedProof ||
				(withdrawal && switchPolicyProof != proof) ||
				view.Code != http.StatusNoContent || view.Body.Len() != 0 {
				unexpected++
			} else if withdrawal {
				switchPolicyProof = ""
				select {
				case switchReports <- snapshot:
				default:
					unexpected++
				}
			}
		case withdrawalDecision:
			revoked.observeDecision(requestBody, view.Body.Bytes(), view.Code)
			// Watch the entire interval after withdrawal, including worker
			// startup before the first post-restart page becomes ready.
			revoked.observeCold = revoked.withdrawals > 0
		case withdrawalPolicy:
			revoked.observePolicy(view.Body.Bytes(), view.Code)
			if withSwitch && view.Code == http.StatusOK && view.Body.String() == `{"enabled":true,"transport":"receipt-v1"}` &&
				r.URL.RawQuery == "mode=extension" && r.Header.Get("Authorization") == "Bearer "+primaryToken {
				switchPolicyProof = r.Header.Get("X-Agreement-Device")
			}
		case denialPolicy:
			if denial.attempts == 0 && view.Code == http.StatusOK && view.Body.String() == `{"enabled":true,"transport":"receipt-v1"}` {
				denial.enabledBefore = true
			}
		case policyRead:
			// Already recorded above. Keep policy reads out of the batch observer.
		case denialBatch:
			if firstDenialBatch {
				wantBody := `{"code":"proof_required"}`
				if wantDenial == http.StatusForbidden {
					wantBody = `{"code":"diagnostic_disabled","enabled":false}`
				}
				denial.exactReply = view.Code == wantDenial && view.Body.String() == wantBody
				denial.replyAt = time.Now()
			}
		case r.URL.Path == admissionPath:
			proof := r.Header.Get("X-Agreement-Device")
			if len(proof) != 47 || !strings.HasPrefix(proof, "agd_") || len(r.Header.Values("X-Agreement-Device")) != 1 {
				unexpected++
			}
			if view.Code == http.StatusOK {
				admittedProof = proof
			}
			candidate.Status = view.Code
			if candidate.Status == http.StatusConflict {
				var receipt struct {
					Code string `json:"code"`
				}
				candidate.Conflict = json.Unmarshal(view.Body.Bytes(), &receipt) == nil && receipt.Code == "DEVICE_ID_CONFLICT"
			}
			admissions = append(admissions, candidate)
		default:
			if view.Code == http.StatusOK && logs.failure == "" &&
				!ordinaryDiagnosticWireOmitsBrowserID(requestBody, view.Body.Bytes()) {
				logs.failure = "ordinary diagnostic batch and receipt must omit browser_id"
			}
			// This separate lifecycle must deliver the first exact receipt.
			// The existing replay scenario still drops it after commit.
			discard = logs.observe(r.Context(), primary, requestBody, view.Body.Bytes(), view.Code) && !withdrawal
		}
		mu.Unlock()
		if discard {
			// Gin has already committed and prepared its real receipt. Break
			// only this fixture connection before sending any response bytes.
			conn, _, err := http.NewResponseController(w).Hijack()
			if err == nil {
				mu.Lock()
				logs.lost = true
				mu.Unlock()
				_ = conn.Close()
				return
			}
			mu.Lock()
			logs.failure = "HTTP/1.1 fixture could not discard the first committed receipt"
			mu.Unlock()
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		for name, values := range view.Header() {
			w.Header()[name] = values
		}
		w.WriteHeader(view.Code)
		_, _ = view.Body.WriteTo(w)
	}
	server := &httptest.Server{Listener: listener,
		TLS:    &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{certificate}},
		Config: &http.Server{Handler: http.HandlerFunc(endpoint), ReadHeaderTimeout: 5 * time.Second}}
	server.StartTLS()
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	var candidateReader, candidateWriter *os.File
	args := []string{driver}
	if withdrawal {
		args = append(args, "--withdrawal")
	}
	if freshInstall {
		args = append(args, "--fresh-install")
	}
	if crossTab {
		args = append(args, "--cross-tab-admission")
	}
	if doubleConflict {
		args = append(args, "--double-conflict")
		candidateReader, candidateWriter, err = os.Pipe()
		if err != nil {
			t.Fatal("could not open a private candidate channel")
		}
		defer candidateReader.Close()
		defer candidateWriter.Close()
	}
	client := exec.CommandContext(ctx, "node", args...)
	if doubleConflict {
		// Only this child holds fd 3. The UUID never appears on stdout, stderr
		// or the command line; the child closes fd 3 before the fixed marker.
		client.ExtraFiles = []*os.File{candidateWriter}
	}
	input, err := client.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := client.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var diagnostics bytes.Buffer
	client.Stderr = &diagnostics
	if err := client.Start(); err != nil {
		t.Fatal(err)
	}
	if doubleConflict {
		_ = candidateWriter.Close()
	}
	waited := false
	defer func() {
		_ = input.Close()
		if !waited {
			cancel()
			_ = client.Wait()
		}
		// The tracked driver emits only fixed stage/diagnostic labels.
		for _, line := range strings.Split(diagnostics.String(), "\n") {
			if strings.HasPrefix(line, "T07_CHROME_") && len(line) < 150 {
				t.Log(line)
			}
		}
	}()
	if err := json.NewEncoder(input).Encode(map[string]string{"origin": server.URL, "accessToken": primaryToken,
		"legacyDevice": legacyDevice, "caFile": caFile}); err != nil {
		t.Fatal("could not pass fixture bootstrap over the private pipe")
	}
	lines := bufio.NewScanner(output)
	if freshInstall {
		if !lines.Scan() || lines.Text() != "T07_CHROME_FRESH_INSTALL_COMPLETE" {
			t.Fatal("unseeded Chrome profile did not complete first admission and cold reuse")
		}
		_ = input.Close()
		if lines.Scan() || lines.Err() != nil {
			t.Fatal("browser fixture emitted unexpected output")
		}
		err = client.Wait()
		waited = true
		mu.Lock()
		var first browserAdmission
		registrations, batches, unexpectedRequests := len(admissions), logs.attempts, unexpected
		if registrations == 1 {
			first = admissions[0]
		}
		mu.Unlock()
		if err != nil || batches != 0 || unexpectedRequests != 0 || first.Status != http.StatusOK || first.Device == legacyDevice ||
			first.Device == first.Instance || !ordinaryBrowserUUID.MatchString(first.Device) || !ordinaryBrowserUUID.MatchString(first.Instance) {
			t.Fatalf("expected one real successful first admission with distinct UUIDv4 identity and instance, and no cold registration (registrations=%d status=%d diagnostics=%d unexpected=%d)",
				registrations, first.Status, batches, unexpectedRequests)
		}
		var rows []entity.AccountDeviceBinding
		if err := db.Where("user_id = ?", primary).Find(&rows).Error; err != nil || len(rows) != 1 ||
			rows[0].DeviceID != first.Device || rows[0].RevokedAt != nil || rows[0].SessionCount != 0 || rows[0].SessionReportedAt != nil {
			t.Fatal("fresh ordinary profile did not create exactly its one business binding without a native session")
		}
		if used, err := service.CountDevices(db, primary); err != nil || used != 1 {
			t.Fatal("fresh ordinary profile did not consume exactly one slot")
		}
		if _, err := os.Stat("logs/client"); !os.IsNotExist(err) {
			t.Fatal("fresh-install fixture must not create diagnostic files")
		}
		t.Log("T07_ORDINARY_CHROME_STAGE unseeded Chromium: no pre-consent first registration; one actual Gin 200 for UUIDv4; cold storage retained ID with a new instance and no POST; one slot, no native session or page-event batches")
		return
	}
	if doubleConflict {
		if !lines.Scan() || lines.Text() != "T07_CHROME_REPLACEMENT_STAGED" {
			t.Fatal("browser double-conflict fixture did not stage a replacement")
		}
		candidateBytes, err := io.ReadAll(io.LimitReader(candidateReader, 37))
		candidate := string(candidateBytes)
		if err != nil || !ordinaryBrowserUUID.MatchString(candidate) || candidate == legacyDevice {
			t.Fatal("browser did not send a distinct candidate over the private channel")
		}
		mu.Lock()
		firstConflict := len(admissions) == 1 && admissions[0].Device == legacyDevice &&
			admissions[0].Status == http.StatusConflict && admissions[0].Conflict
		firstUnexpected := unexpected
		mu.Unlock()
		if !firstConflict {
			t.Fatal("expected exactly one real legacy conflict before competing admission")
		}
		if firstUnexpected != 0 {
			t.Fatalf("unexpected request in the admission-only fixture before competing admission: %d", firstUnexpected)
		}
		if primaryUsed, err := service.CountDevices(db, primary); err != nil || primaryUsed != 0 {
			t.Fatal("first conflict changed the primary owner's slots")
		}
		seedCompetingDevice(candidate, "fixture-other-candidate")
		bindingFacts := func() []entity.AccountDeviceBinding {
			t.Helper()
			var rows []entity.AccountDeviceBinding
			if err := db.Where("user_id IN ?", []int32{primary, competing}).Order("id").Find(&rows).Error; err != nil {
				t.Fatal("could not read the isolated device binding facts")
			}
			if len(rows) != 2 || rows[0].UserID != competing || rows[1].UserID != competing ||
				rows[0].DeviceID != legacyDevice || rows[1].DeviceID != candidate ||
				rows[0].RevokedAt != nil || rows[1].RevokedAt != nil {
				t.Fatal("only the competing owner must hold exactly both live device bindings")
			}
			for owner, want := range map[int32]int64{primary: 0, competing: 2} {
				if used, err := service.CountDevices(db, owner); err != nil || used != want {
					t.Fatal("fixture device slots did not match the isolated owners")
				}
			}
			return rows
		}
		before := bindingFacts()
		if _, err := io.WriteString(input, "COMPETING_DEVICE_ADMITTED\n"); err != nil {
			t.Fatal("could not release the staged browser candidate")
		}
		if !lines.Scan() || lines.Text() != "T07_CHROME_DOUBLE_CONFLICT_COMPLETE" {
			t.Fatal("browser did not complete the second conflict and cold denial")
		}
		_ = input.Close()
		if lines.Scan() || lines.Err() != nil {
			t.Fatal("browser fixture emitted unexpected output")
		}
		err = client.Wait()
		waited = true
		mu.Lock()
		exact := len(admissions) == 2 && admissions[0].Device == legacyDevice &&
			admissions[1].Device == candidate && admissions[1].Status == http.StatusConflict && admissions[1].Conflict &&
			ordinaryBrowserUUID.MatchString(admissions[0].Instance) && ordinaryBrowserUUID.MatchString(admissions[1].Instance) &&
			admissions[0].Instance != admissions[1].Instance && logs.attempts == 0 && unexpected == 0
		mu.Unlock()
		if err != nil || !exact || !reflect.DeepEqual(before, bindingFacts()) {
			t.Fatal("expected exactly two real conflicts, no cold retry, and unchanged competing bindings")
		}
		if _, err := os.Stat("logs/client"); !os.IsNotExist(err) {
			t.Fatal("double-conflict fixture must not create diagnostic files")
		}
		t.Log("T07_ORDINARY_CHROME_STAGE actual Gin 409 then 409; cold registration attempts=0; bindings/slots unchanged (0+2); no page-event batch or JSONL file")
		return
	}
	marker := "T07_CHROME_BEFORE_TARGET"
	if crossTab {
		marker = "T07_CHROME_CROSS_TAB_ADMISSION_COMPLETE"
	}
	if !lines.Scan() || lines.Text() != marker {
		if crossTab {
			t.Fatal("browser did not confirm the real replacement in both already-open extension worlds")
		}
		t.Fatal("browser did not confirm the replacement before opening the owned page")
	}
	mu.Lock()
	beforeTarget := len(admissions) == 2 && admissions[0].Device == legacyDevice && admissions[0].Status == http.StatusConflict && admissions[0].Conflict &&
		ordinaryBrowserUUID.MatchString(admissions[1].Device) && admissions[1].Device != legacyDevice && admissions[1].Status == http.StatusOK &&
		admissions[0].Instance != admissions[1].Instance && logs.attempts == 0 && denial.attempts == 0 && unexpected == 0
	var replacement string
	if beforeTarget {
		replacement = admissions[1].Device
	}
	mu.Unlock()
	if !beforeTarget {
		t.Fatal("real provider did not observe one conflict, one replacement, and zero pre-target batches")
	}
	requireOneOrdinarySlot := func(stage string) {
		t.Helper()
		for owner, device := range map[int32]string{primary: replacement, competing: legacyDevice} {
			var rows []entity.AccountDeviceBinding
			if err := db.Where("user_id = ? AND revoked_at IS NULL", owner).Find(&rows).Error; err != nil ||
				len(rows) != 1 || rows[0].DeviceID != device {
				t.Fatalf("%s: expected the one correct live binding for synthetic owner %d: rows=%d, err=%v", stage, owner, len(rows), err)
			}
			if rows[0].SessionCount != 0 || rows[0].SessionReportedAt != nil {
				t.Fatalf("%s: ordinary launch recorded a native browser session for synthetic owner %d", stage, owner)
			}
			if used, err := service.CountDevices(db, owner); err != nil || used != 1 {
				t.Fatalf("%s: expected one product quota slot for synthetic owner %d: used=%d, err=%v", stage, owner, used, err)
			}
		}
	}
	requireOneOrdinarySlot("before first target event")
	if _, err := os.Stat("logs/client"); !os.IsNotExist(err) {
		t.Fatalf("diagnostic files appeared before an owned page event: %v", err)
	}
	if crossTab {
		_ = input.Close()
		if lines.Scan() || lines.Err() != nil {
			t.Fatal("browser fixture emitted unexpected output")
		}
		err = client.Wait()
		waited = true
		if err != nil {
			t.Fatal("cross-tab admission fixture did not finish successfully")
		}
		t.Log("T07_ORDINARY_CHROME_STAGE actual Gin 409 and matching 200; two already-open tabs updated only in extension worlds, no native session, page-event batches or JSONL files")
		return
	}
	if retry {
		mu.Lock()
		if retries.failure != "" {
			failure := retries.failure
			mu.Unlock()
			t.Fatal(failure)
		}
		retries.armed = true
		mu.Unlock()
	}
	if wantDenial != 0 {
		mu.Lock()
		denial.armed = true
		mu.Unlock()
	}
	if _, err := io.WriteString(input, "OPEN_TARGET\n"); err != nil {
		t.Fatal("could not release the owned page fixture")
	}
	if wantDenial != 0 {
		if !lines.Scan() || lines.Text() != "T08_CHROME_DENIAL_QUEUED" {
			t.Fatal("browser did not passively observe the staged batch before its denial")
		}
		releaseDenial()
		if !lines.Scan() || lines.Text() != "T08_CHROME_DENIAL_COMPLETE" {
			t.Fatal("browser did not prove the denied batch was purged without a replay")
		}
		observedUntil := time.Now()
		_ = input.Close()
		if lines.Scan() || lines.Err() != nil {
			t.Fatal("browser denial fixture emitted unexpected output")
		}
		err = client.Wait()
		waited = true
		server.Close()
		mu.Lock()
		quietFor := observedUntil.Sub(denial.replyAt)
		complete := denial.enabledBefore && denial.changed && denial.exactReply && denial.attempts == 1 &&
			quietFor >= 4*time.Second && logs.attempts == 0 && len(admissions) == 2 && unexpected == 0
		mu.Unlock()
		if err != nil || !complete {
			t.Fatalf("expected one actual Gin %d after enabled policy and at least 4s without a blind replay", wantDenial)
		}
		if _, err := os.Lstat("logs/client"); !os.IsNotExist(err) {
			t.Fatal("denied browser request created receipt or diagnostic storage")
		}
		requireOneOrdinarySlot("after actual diagnostic batch denial")
		t.Logf("T07_ORDINARY_CHROME_STAGE actual enabled policy then one Gin POST %d; staged outbox purged; no blind retry for %s, no journal/JSONL or slot changes",
			wantDenial, quietFor.Round(time.Millisecond))
		return
	}
	if withdrawal {
		if !lines.Scan() || lines.Text() != "T07_CHROME_BEFORE_WITHDRAW" {
			t.Fatal("browser did not establish the single acknowledged receipt before withdrawal")
		}
		mu.Lock()
		alreadyCommitted := logs.failure == "" && logs.attempts == 1 && len(logs.committed) == 1 && !logs.lost && unexpected == 0
		var packet ordinaryBrowserPacket
		var initial ordinaryLogSnapshot
		if alreadyCommitted {
			packet, initial = logs.committed[0], logs.first
		}
		mu.Unlock()
		if !alreadyCommitted || packet.DeviceID != replacement {
			t.Fatal("expected only one acknowledged ordinary receipt before withdrawal")
		}
		requireOneOrdinarySlot("first target receipt, before withdrawal")
		before, err := snapshotOrdinaryWithdrawal(ctx, primary, packet, initial)
		if err != nil {
			t.Fatal(err)
		}
		if withSwitch {
			for i, next := range []string{"", "DISABLE_LEARNING", "ENABLE_LEARNING"} {
				if next != "" {
					if _, err := io.WriteString(input, next+"\n"); err != nil {
						t.Fatal("could not release toolbar switch")
					}
				}
				select {
				case report := <-switchReports:
					if report.Device != replacement || *report.Enabled != (i != 1) || *report.Changed != (i != 0) {
						t.Fatalf("unexpected switch state at step %d", i)
					}
				case <-time.After(10 * time.Second):
					t.Fatalf("missing accepted switch state at step %d", i)
				}
			}
			t.Log("T07_ORDINARY_CHROME_STAGE same admitted device and proof: initial enabled snapshot, disabled, enabled; each followed an enabled policy and returned 204")
		}
		if _, err := io.WriteString(input, "WITHDRAW_AGREEMENT\n"); err != nil {
			t.Fatal("could not release the browser withdrawal confirmation")
		}
		if !lines.Scan() || lines.Text() != "T07_CHROME_COLD_WITHDRAWAL" {
			t.Fatal("browser did not cold reopen under the real withdrawal")
		}
		mu.Lock()
		withdrawn := revoked.withdrawals == 1 && !revoked.badDecision
		decision := revoked.decision
		mu.Unlock()
		if !withdrawn {
			t.Fatal("browser did not obtain exactly one matching withdrawal receipt")
		}
		var persisted entity.AgreementDecision
		if err := db.Where("device_id = ? AND request_id = ?", decision.DeviceID, decision.RequestID).
			Take(&persisted).Error; err != nil || persisted.Action != "withdraw" || persisted.Epoch != decision.Epoch ||
			persisted.UserID == nil || *persisted.UserID != primary {
			t.Fatal("ordinary withdrawal did not persist for its own agreement installation")
		}
		if _, err := io.WriteString(input, "OPEN_WITHDRAWN_TARGET\n"); err != nil {
			t.Fatal("could not release the cold withdrawn browser's owned target")
		}
		if !lines.Scan() || lines.Text() != "T07_CHROME_WITHDRAWAL_COMPLETE" {
			t.Fatal("cold browser did not prove an owned page reached ready without consent or an outbox")
		}
		_ = input.Close()
		if lines.Scan() || lines.Err() != nil {
			t.Fatal("browser fixture emitted unexpected output")
		}
		err = client.Wait()
		waited = true
		mu.Lock()
		complete := logs.attempts == 1 && len(admissions) == 2 && unexpected == 0 && boundReads > 0 &&
			revoked.withdrawals == 1 && !revoked.badDecision && revoked.coldDisabled == 0 && !revoked.badColdPolicy && requestsAfterWithdrawal == 0 && len(switchReports) == 0
		mu.Unlock()
		if err != nil || !complete {
			t.Fatal("expected zero provider requests after confirmed withdrawal")
		}
		server.Close()
		after, err := snapshotOrdinaryWithdrawal(ctx, primary, packet, before.projection)
		if err != nil {
			t.Fatal(err)
		}
		if !before.sameJournal(after) {
			t.Fatal("withdrawal changed receipt SQLite bytes, inode or mtime")
		}
		requireOneOrdinarySlot("after cold withdrawal")
		t.Logf("T07_ORDINARY_CHROME_STAGE client mode=extension; release scope=%q hash=%s; status/decision reads=%d with confirmed device and proof=%d", release.Scope, releaseHash, deviceReads, boundReads)
		t.Log("T07_ORDINARY_CHROME_STAGE explicit Gin withdrawal persisted; zero provider requests after withdrawal or cold restart; one total batch; SQLite and JSONL rows/bytes/inode/mtime unchanged; wire omitted browser_id; each owner kept one slot and no native session")
		return
	}
	if !lines.Scan() || lines.Text() != "T07_CHROME_AFTER_WORKER_WAKE" {
		t.Fatal("browser did not prove an owned worker stop and wake before refreshing the existing page")
	}
	mu.Lock()
	wakeErr := logs.verifyWorkerWake(ctx, primary)
	mu.Unlock()
	if wakeErr != nil {
		t.Fatal(wakeErr)
	}
	requireOneOrdinarySlot("after same-launch tabs and worker wake")
	if _, err := io.WriteString(input, "REFRESH_TARGET\n"); err != nil {
		t.Fatal("could not release the owned page refresh fixture")
	}
	if !lines.Scan() || lines.Text() != "T07_CHROME_COMPLETE" {
		t.Fatal("browser did not complete both authenticated receipt lifecycles")
	}
	_ = input.Close()
	if lines.Scan() || lines.Err() != nil {
		t.Fatal("browser fixture emitted unexpected output")
	}
	err = client.Wait()
	waited = true
	mu.Lock()
	complete := len(admissions) == 2 && unexpected == 0
	observed, proofErr := logs.coldInput(primary, competing, replacement)
	initialAttempts, delays, retryError := retries.attempts, retries.delays, retries.failure
	mu.Unlock()
	if err != nil || !complete {
		t.Fatalf("browser/provider failed or cold boot attempted another registration: %v", err)
	}
	if proofErr != nil {
		t.Fatal(proofErr)
	}
	if retry {
		if retryError != "" || initialAttempts != 3 || delays[0] < 1800*time.Millisecond || delays[0] > 7*time.Second ||
			delays[1] < 3800*time.Millisecond || delays[1] > 10*time.Second {
			t.Fatalf("private retry fixture wanted 429 then 503 before the identical first Gin submit: attempts=%d, delays=%v, failure=%s",
				initialAttempts, delays, retryError)
		}
		t.Logf("T07_ORDINARY_CHROME_STAGE private 429 then 503; unchanged bytes, no JSONL storage before actual commit; ingress backoff=%s/%s; two wrapper faults separate from five Gin attempts",
			delays[0].Round(time.Millisecond), delays[1].Round(time.Millisecond))
	}
	requireOneOrdinarySlot("after same-launch refresh and cold launch receipt")
	server.Close()
	readOrdinaryBrowserLogsInFreshProcess(t, observed)
	t.Log("T07_ORDINARY_CHROME_STAGE actual Gin 409 then 200; no pre-target file; worker wake left the launch file unchanged; 5 POSTs / 4 events; same-launch refresh and separate cold launch; no repeated registration; wire omitted browser_id; each owner kept one slot and no native session at all three checkpoints")
}

func ordinaryBrowserTestCertificate(t *testing.T) (tls.Certificate, string) {
	t.Helper()
	newKey := func() *ecdsa.PrivateKey {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	now := time.Now()
	caKey := newKey()
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Ephemeral T07 ordinary-browser test CA"},
		NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour), BasicConstraintsValid: true, IsCA: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
	rootDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	leafKey := newKey()
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
		NotBefore: ca.NotBefore, NotAfter: ca.NotAfter, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, ca, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caFile := filepath.Join(t.TempDir(), "owned-loopback-ca.pem")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rootDER}), 0600); err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{leafDER, rootDER}, PrivateKey: leafKey}, caFile
}
