package api

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/controller"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/internal/registry/manager"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/util"
)

// The actual router, disposable SQLite state, and a real loopback TLS
// socket. The synthetic lease does not launch any process or external service.
func TestExamDiagnosticConsentLifecycleOverPinnedLoopbackTLS(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	const (
		host         = "t07-consent.example.com" // Covered by the httptest certificate.
		origin       = "https://" + host
		decisionPath = "/api/agreements/decisions"
		policyPath   = "/api/extension-logs/receipt-policy?mode=native_exam"
		batchPath    = "/api/extension-logs/batches"
		ownerID      = int32(939)
	)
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
	if err := service.ConfigureSiteHosts([]string{host}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.ConfigureSiteHosts(nil) })
	seedHostAccount(t, db, ownerID, "synthetic-t07-consent-tls-only", 4)
	owner := entity.User{ID: ownerID}
	if err := db.Model(&owner).Update("balance", 100).Error; err != nil {
		t.Fatal(err)
	}
	version, err := service.UploadScriptVersionWithDB(db, entity.User{ID: 1, Role: "admin"},
		"synthetic-t07-consent-tls", "fixture.exe", []byte("MZfixture"), true)
	if err != nil {
		t.Fatal(err)
	}
	script, err := service.CreateUserScriptWithDB(db, owner, service.CreateUserScriptInput{
		Name: "synthetic consent", BaseDomain: host, VersionID: version.ID, SkipOwnerBindingCheck: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	exchange, err := service.IssueScriptExchangeTokenWithDB(db, owner, script.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	activation, err := service.ExchangeScriptTokenWithDB(db, exchange.ShortCode, exchange.Token)
	if err != nil {
		t.Fatal(err)
	}
	identity := strings.Repeat("71", 32)
	lease, err := service.ActivateLeasedScriptRunSessionWithDB(db, script.ShortCode,
		activation.ActivationToken, identity, "127.0.0.1", 5)
	if err != nil {
		t.Fatal(err)
	}
	agreement := service.AgreementStore{DB: db}
	current := service.ApprovedDiagnosticAgreementTemplate()
	draft, err := agreement.SaveDraft(0, 0, current)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := agreement.Publish(draft.ID, draft.Revision); err != nil {
		t.Fatal(err)
	}

	type businessState struct {
		Bindings []entity.AccountDeviceBinding
		Ledger   []entity.BillingRecord
		Tickets  []entity.ScriptExchangeToken
		Runs     []entity.ScriptRunSession
		Balance  float64
	}
	snapshot := func() businessState {
		t.Helper()
		var state businessState
		for _, rows := range []any{&state.Bindings, &state.Ledger, &state.Tickets, &state.Runs} {
			if err := db.Order("id").Find(rows).Error; err != nil {
				t.Fatal(err)
			}
		}
		var row entity.User
		if err := db.First(&row, ownerID).Error; err != nil {
			t.Fatal(err)
		}
		state.Balance = row.Balance
		return state
	}
	before := snapshot()

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(controller.ScriptHostBoundary(db), controller.AgreementSourcePolicy(nil, false))
	SetAPIRouter(router)
	var reached atomic.Int64
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Add(1)
		router.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	clientFor := func(roots *x509.CertPool) *http.Client {
		transport := &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				if address != net.JoinHostPort(host, "443") {
					return nil, errors.New("test transport refuses non-fixture destinations")
				}
				return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
			},
		}
		t.Cleanup(transport.CloseIdleConnections)
		return &http.Client{
			Transport: transport,
			Timeout:   5 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	// TLS must fail before an untrusted request can enroll an installation.
	untrusted := clientFor(x509.NewCertPool())
	initial, err := untrusted.Post(origin+"/api/agreements/devices", "application/json", nil)
	if initial != nil {
		initial.Body.Close()
	}
	var unknown x509.UnknownAuthorityError
	if !errors.As(err, &unknown) || reached.Load() != 0 {
		t.Fatal("untrusted loopback certificate did not fail before enrollment")
	}
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	client := clientFor(roots)

	var proof string
	call := func(method, path string, body []byte, want int) []byte {
		t.Helper()
		req, err := http.NewRequest(method, origin+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if len(body) != 0 {
			req.Header.Set("Content-Type", "application/json")
		}
		if proof != "" {
			req.Header.Set("X-Agreement-Device", proof)
			req.Header.Set("X-Script-Identity", identity)
			req.Header.Set("Authorization", "Bearer "+lease.Token)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s %s TLS request failed: %v", method, path, err)
		}
		defer res.Body.Close()
		if res.StatusCode != want || res.Header.Get("Cache-Control") != "no-store" ||
			res.TLS == nil || len(res.TLS.VerifiedChains) == 0 {
			t.Fatalf("%s %s got %d want %d (verified TLS and no-store required)", method, path, res.StatusCode, want)
		}
		b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	decode := func(data []byte, value any) {
		t.Helper()
		if err := json.Unmarshal(data, value); err != nil {
			t.Fatalf("unexpected response JSON: %v", err)
		}
	}
	encode := func(value any) []byte {
		t.Helper()
		out, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	var enrollment struct {
		DeviceID   string `json:"deviceId"`
		Credential string `json:"deviceCredential"`
	}
	decode(call(http.MethodPost, "/api/agreements/devices", nil, http.StatusCreated), &enrollment)
	proof = enrollment.Credential
	if enrollment.DeviceID == "" || len(proof) != 47 || !strings.HasPrefix(proof, "agd_") {
		t.Fatal("missing installation-scoped proof")
	}
	status := func(accepted bool, epoch int64) service.AgreementDecisionState {
		t.Helper()
		var got service.AgreementDecisionState
		decode(call(http.MethodGet, decisionPath, nil, http.StatusOK), &got)
		if got.DeviceID != enrollment.DeviceID || got.Accepted != accepted || got.Epoch != epoch ||
			got.Version != current.Version || got.ContentHash != service.AgreementContentHash(current.Body) {
			t.Fatal("installation has an unexpected decision scope or epoch")
		}
		return got
	}
	policy := func(enabled bool) {
		t.Helper()
		var got struct {
			Enabled   *bool  `json:"enabled"`
			Transport string `json:"transport"`
		}
		decode(call(http.MethodGet, policyPath, nil, http.StatusOK), &got)
		if got.Enabled == nil || *got.Enabled != enabled || got.Transport != "receipt-v1" {
			t.Fatal("unexpected native exam receipt policy")
		}
	}
	pending := status(false, 0)
	var review struct {
		Type            string     `json:"type"`
		Version         string     `json:"version"`
		Body            string     `json:"body"`
		ContentHash     string     `json:"content_hash"`
		PublishedAt     *time.Time `json:"publishedAt"`
		NeedsAcceptance *bool      `json:"needsAcceptance"`
	}
	decode(call(http.MethodGet, "/api/agreements/current?version="+url.QueryEscape(pending.Version), nil, http.StatusOK), &review)
	if review.Type != "user_agreement" || review.Version != pending.Version || review.Body != current.Body ||
		review.ContentHash != pending.ContentHash || service.AgreementContentHash(review.Body) != review.ContentHash ||
		review.NeedsAcceptance == nil || !*review.NeedsAcceptance || review.PublishedAt == nil {
		t.Fatal("review did not return the pinned current body and digest")
	}
	scope := extensionlogs.Session{Mode: extensionlogs.ModeExam, Version: "1.2.3",
		DeviceID: "owned-diagnostic-fixture", LaunchID: "11111111-1111-4111-8111-111111111111"}
	const batchID = "22222222-2222-4222-8222-222222222222"
	const eventID = "33333333-3333-4333-8333-333333333333"
	body := encode(struct {
		extensionlogs.Session
		extensionlogs.ReceiptBatch
	}{scope, extensionlogs.ReceiptBatch{BatchID: batchID, Entries: []extensionlogs.ReceiptEvent{{
		EventID: eventID, EventSeq: 1, Time: time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		Event: "runtime.error", Level: "error",
	}}}})
	policy(false)
	call(http.MethodPost, batchPath, body, http.StatusForbidden)
	if _, err := os.Stat("logs/client"); !os.IsNotExist(err) {
		t.Fatalf("read-only review or denied batch created diagnostic storage: %v", err)
	}
	decide := func(action, requestID string, at service.AgreementDecisionState, want int) service.AgreementDecisionState {
		t.Helper()
		payload := service.AgreementDecisionInput{
			Version: at.Version, ContentHash: at.ContentHash, Epoch: &at.Epoch, RequestID: requestID, Action: action,
		}
		var got service.AgreementDecisionState
		reply := call(http.MethodPost, decisionPath, encode(payload), want)
		if want == http.StatusOK {
			decode(reply, &got)
			if got.DeviceID != at.DeviceID || got.Version != at.Version || got.ContentHash != at.ContentHash ||
				got.RequestID != requestID || got.Epoch != at.Epoch+1 || got.Accepted != (action == "accept") || got.DecidedAt == nil {
				t.Fatal("decision receipt does not match the user's exact action")
			}
		}
		return got
	}
	badReview := pending
	badReview.ContentHash = strings.Repeat("0", 64)
	decide("accept", "44444444-4444-4444-8444-444444444444", badReview, http.StatusConflict)
	status(false, 0)
	accepted := decide("accept", "55555555-5555-4555-8555-555555555555", pending, http.StatusOK)
	status(true, 1)
	policy(true)
	first := call(http.MethodPost, batchPath, body, http.StatusOK)
	replayed := call(http.MethodPost, batchPath, body, http.StatusOK)
	var receipt struct {
		Scope    extensionlogs.Session `json:"scope"`
		BatchID  string                `json:"batch_id"`
		EventIDs []string              `json:"accepted_event_ids"`
	}
	decode(first, &receipt)
	if !bytes.Equal(first, replayed) || receipt.Scope != scope || receipt.BatchID != batchID ||
		!reflect.DeepEqual(receipt.EventIDs, []string{eventID}) {
		t.Fatal("a retry did not return the exact expected durable receipt")
	}
	decide("withdraw", "66666666-6666-4666-8666-666666666666", accepted, http.StatusOK)
	status(false, 2)
	policy(false)
	call(http.MethodPost, batchPath, body, http.StatusForbidden)
	fresh := []byte(strings.NewReplacer(batchID, "77777777-7777-4777-8777-777777777777",
		eventID, "88888888-8888-4888-8888-888888888888").Replace(string(body)))
	call(http.MethodPost, batchPath, fresh, http.StatusForbidden)
	decide("accept", "99999999-9999-4999-8999-999999999999", accepted, http.StatusConflict)

	// A later explicit decision may opt in again, but the account owner
	// can withdraw it from the web without using the installation secret
	// or runtime token. The same still-live native lease must then be denied.
	reaccepted := decide("accept", "adaf7715-6ea4-41a3-ae27-14e01330158d", status(false, 2), http.StatusOK)
	policy(true)
	var account entity.User
	if err := db.First(&account, ownerID).Error; err != nil {
		t.Fatal(err)
	}
	session := util.GenerateJwtForUserSession(account.ID, account.Password, account.LoginSessionID)
	webCall := func(method, path string, payload []byte, want int) []byte {
		t.Helper()
		req, err := http.NewRequest(method, origin+path, bytes.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(&http.Cookie{Name: "tiku_token", Value: session})
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		result, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		if err != nil || res.StatusCode != want || res.TLS == nil || len(res.TLS.VerifiedChains) == 0 {
			t.Fatalf("account action %s returned %d, want %d", method, res.StatusCode, want)
		}
		return result
	}
	ownerPath := "/api/user/diagnostic-agreements"
	var consents service.OwnerExamConsentList
	decode(webCall(http.MethodGet, ownerPath, nil, http.StatusOK), &consents)
	if consents.More || len(consents.Items) != 1 || consents.Items[0].Epoch != reaccepted.Epoch {
		t.Fatal("existing exam decision not listed for its owner")
	}
	if result := webCall(http.MethodPost, ownerPath+"/withdraw",
		encode(map[string]any{"consentRef": consents.Items[0].ConsentRef, "epoch": reaccepted.Epoch}), http.StatusNoContent); len(result) != 0 {
		t.Fatal("account withdrawal must return an empty confirmation")
	}
	status(false, 4)
	policy(false)
	call(http.MethodPost, batchPath, body, http.StatusForbidden)
	call(http.MethodPost, batchPath, fresh, http.StatusForbidden)
	if !reflect.DeepEqual(snapshot(), before) {
		t.Fatal("diagnostic consent changed a device binding, lease, ticket, ledger or balance")
	}
	cold := extensionlogs.New("logs")
	rows, _, err := cold.ReadReceipts(context.Background(),
		extensionlogs.Filter{UserID: ownerID, Mode: scope.Mode, DeviceID: scope.DeviceID, LaunchID: scope.LaunchID}, 5, "")
	if err != nil || len(rows) != 1 {
		t.Fatalf("cold reopen after withdrawal got %d rows, want only the pre-withdrawal receipt: %v", len(rows), err)
	}
}
