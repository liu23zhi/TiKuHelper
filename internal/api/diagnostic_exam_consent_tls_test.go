package api

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/controller"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/internal/middleware"
	"github.com/itihey/tikuAdapter/internal/registry/manager"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/util"
)

// The actual router, disposable SQLite state, and a real loopback TLS
// socket. The synthetic lease does not launch any process or external service.
func TestExamDiagnosticConsentLifecycleOverPinnedLoopbackTLS(t *testing.T) {
	testExamDiagnosticConsentLifecycleOverPinnedLoopbackTLS(t, false)
}

// D16 A installs the candidate handler only in a separately scoped test
// router. Neither the production router nor the launch path enables it.
func TestOwnedReadinessD16LifecycleOverPinnedLoopbackTLS(t *testing.T) {
	testExamDiagnosticConsentLifecycleOverPinnedLoopbackTLS(t, true)
}

func testExamDiagnosticConsentLifecycleOverPinnedLoopbackTLS(t *testing.T, ownedReadiness bool) {
	t.Helper()
	if ownedReadiness {
		const fixtureConfig = `{"database":{"path":"t07-d16-readiness.db"},"limit":{"enable":true,"duration":60,"requests":120}}`
		if !t07IsolatedFixtureChild(t, "T07_D16_READY_WORKSPACE", fixtureConfig, "T07_D16_TLS") {
			return
		}
	} else if !hostAdmissionChild(t) {
		return
	}
	const (
		host         = "t07-consent.example.com" // Covered by the httptest certificate.
		origin       = "https://" + host
		decisionPath = "/api/agreements/decisions"
		policyPath   = "/api/extension-logs/receipt-policy?mode=native_exam"
		batchPath    = "/api/extension-logs/batches"
		ownerID      = int32(939)
		ordinaryKey  = "synthetic-t07-consent-tls-only"
		ordinaryID   = "synthetic-t07-ordinary-tls-device"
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
	seedHostAccount(t, db, ownerID, ordinaryKey, 4)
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

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(controller.ScriptHostBoundary(db), controller.AgreementSourcePolicy(nil, false))
	SetAPIRouter(router)
	var batchRouter *gin.Engine
	ordinaryBatchPath := batchPath
	if ownedReadiness {
		batchRouter = gin.New()
		batchRouter.Use(controller.ScriptHostBoundary(db), controller.AgreementSourcePolicy(nil, false))
		batchRouter.POST(batchPath, middleware.BodyLimit(64<<10), controller.DiagnosticOwnedReadinessBatchHandler)
		ordinaryBatchPath = "/api/t07-fixture/ordinary-batches"
		router.POST(ordinaryBatchPath, middleware.BodyLimit(64<<10), controller.UploadDiagnosticReceiptBatch)
	}
	var reached atomic.Int64
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Add(1)
		if batchRouter != nil && r.Method == http.MethodPost && r.URL.Path == batchPath {
			batchRouter.ServeHTTP(w, r)
			return
		}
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

	callAs := func(method, path string, body []byte, want int, token, proof, scriptIdentity string) []byte {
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
		}
		if scriptIdentity != "" {
			req.Header.Set("X-Script-Identity", scriptIdentity)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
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
	var proof string
	call := func(method, path string, body []byte, want int) []byte {
		t.Helper()
		if proof == "" {
			return callAs(method, path, body, want, "", "", "")
		}
		return callAs(method, path, body, want, lease.Token, proof, identity)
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
	var admission struct {
		Admitted bool   `json:"admitted"`
		DeviceID string `json:"deviceId"`
	}
	decode(callAs(http.MethodPost, "/api/user/device-admission",
		encode(map[string]string{"deviceId": ordinaryID, "clientInstance": "synthetic-t07-tls-ordinary-instance"}),
		http.StatusOK, ordinaryKey, "", ""), &admission)
	if !admission.Admitted || admission.DeviceID != ordinaryID {
		t.Fatal("ordinary control did not receive matching admission")
	}
	before := snapshot()
	checkOrdinaryPool := func() {
		t.Helper()
		if used, err := service.CountDevices(db, ownerID); err != nil || used != 1 {
			t.Fatalf("ordinary control uses %d slots, want 1: %v", used, err)
		}
	}
	checkOrdinaryPool()

	type installation struct {
		DeviceID   string `json:"deviceId"`
		Credential string `json:"deviceCredential"`
	}
	var enrollment installation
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
		DeviceID: enrollment.DeviceID, LaunchID: "11111111-1111-4111-8111-111111111111"}
	const batchID = "22222222-2222-4222-8222-222222222222"
	const eventID = "33333333-3333-4333-8333-333333333333"
	event := extensionlogs.ReceiptEvent{
		EventID: eventID, EventSeq: 1, Time: time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		Event: "runtime.error", Level: "error",
	}
	if ownedReadiness {
		scope.Version = "6.3.0"
		event.Event, event.Level = "sync.success", "info"
	}
	packet := func(s extensionlogs.Session, events []extensionlogs.ReceiptEvent) ordinaryBrowserPacket {
		return ordinaryBrowserPacket{Session: s, ReceiptBatch: extensionlogs.ReceiptBatch{BatchID: batchID, Entries: events}}
	}
	body := encode(packet(scope, []extensionlogs.ReceiptEvent{event}))
	second := scope
	second.LaunchID = "12121212-1212-4212-8212-121212121212"
	// Reuse the same batch and event IDs to isolate the launch dimension.
	secondBody := encode(packet(second, []extensionlogs.ReceiptEvent{event}))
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
	empty := encode(packet(scope, []extensionlogs.ReceiptEvent{}))
	var invalid struct{ Code string }
	decode(call(http.MethodPost, batchPath, empty, http.StatusBadRequest), &invalid)
	if invalid.Code != "invalid_batch" {
		t.Fatal("the consented empty batch did not fail validation")
	}
	if ownedReadiness {
		extraEvent := event
		extraEvent.Event, extraEvent.Level = "runtime.error", "error"
		secondEvent := event
		secondEvent.EventID, secondEvent.EventSeq = "abababab-abab-4bab-8bab-abababababab", 2
		wrongSeq := event
		wrongSeq.EventSeq = 2
		badTime := event
		badTime.Time = "2026-13-01T01:02:03.000Z"
		badEventID := event
		badEventID.EventID = "not-a-uuid"
		for _, denied := range []struct {
			name string
			body []byte
		}{
			{"generic allowed event is outside D16", encode(packet(scope, []extensionlogs.ReceiptEvent{extraEvent}))},
			{"two otherwise valid events", encode(packet(scope, []extensionlogs.ReceiptEvent{event, secondEvent}))},
			{"not the first event", encode(packet(scope, []extensionlogs.ReceiptEvent{wrongSeq}))},
			{"invalid event time", encode(packet(scope, []extensionlogs.ReceiptEvent{badTime}))},
			{"invalid event ID", encode(packet(scope, []extensionlogs.ReceiptEvent{badEventID}))},
			{"extra envelope field", append([]byte(`{"browser_id":null,`), body[1:]...)},
			{"extra event field even when null", bytes.Replace(body, []byte(`"entries":[{`), []byte(`"entries":[{"count":null,`), 1)},
			{"duplicate envelope field", append([]byte(`{"mode":"native_exam",`), body[1:]...)},
		} {
			t.Logf("reject outside D16: %s", denied.name)
			decode(call(http.MethodPost, batchPath, denied.body, http.StatusBadRequest), &invalid)
			if invalid.Code != "invalid_batch" {
				t.Fatalf("outside-scope batch did not fail validation: %s", denied.name)
			}
		}
	}
	if _, err := os.Stat("logs/client"); !os.IsNotExist(err) {
		t.Fatalf("empty or rejected batches created diagnostic storage: %v", err)
	}

	// Put a real ordinary receipt in the same owner and launch range so that
	// the test detects modifying an existing ordinary projection, not just creating one.
	var ordinaryInstallation installation
	decode(callAs(http.MethodPost, "/api/agreements/devices", nil, http.StatusCreated, "", "", ""), &ordinaryInstallation)
	callAs(http.MethodPost, "/api/agreements/consents", encode(map[string]string{"version": current.Version}),
		http.StatusOK, ordinaryKey, ordinaryInstallation.Credential, "")
	ordinaryScope := scope
	ordinaryScope.Mode, ordinaryScope.DeviceID = extensionlogs.ModeExtension, ordinaryID
	ordinaryEvent := event
	ordinaryEvent.Event, ordinaryEvent.Level = "runtime.error", "error"
	ordinaryPacket := packet(ordinaryScope, []extensionlogs.ReceiptEvent{ordinaryEvent})
	callAs(http.MethodPost, ordinaryBatchPath, encode(ordinaryPacket), http.StatusOK, ordinaryKey, ordinaryInstallation.Credential, "")
	readOrdinary := func() ordinaryLogSnapshot {
		t.Helper()
		const ordinaryPolicy = "/api/extension-logs/receipt-policy?mode=extension"
		p := callAs(http.MethodGet, ordinaryPolicy, nil, http.StatusOK, ordinaryKey, ordinaryInstallation.Credential, "")
		if string(p) != `{"enabled":true,"transport":"receipt-v1"}` {
			t.Fatal("exam consent changed the ordinary receipt policy")
		}
		got, err := browserLogSnapshot(context.Background(), ownerID, ordinaryPacket, 1)
		if err != nil || !reflect.DeepEqual(parseRestartDiagnosticRows(t, got.data), got.rows) {
			t.Fatalf("ordinary projection and cold receipt differ: %v", err)
		}
		files, err := os.ReadDir(ordinaryBrowserViewDir)
		if err != nil || len(files) != 1 || files[0].Name() != ordinaryLogFile(ownerID, got.rows[0]) {
			t.Fatal("ordinary projection must contain only its original file")
		}
		return got
	}
	ordinaryBefore := readOrdinary()

	checkReceipt := func(data []byte, want extensionlogs.Session) {
		t.Helper()
		var receipt struct {
			Scope    extensionlogs.Session `json:"scope"`
			BatchID  string                `json:"batch_id"`
			EventIDs []string              `json:"accepted_event_ids"`
		}
		decode(data, &receipt)
		if receipt.Scope != want || receipt.BatchID != batchID || !reflect.DeepEqual(receipt.EventIDs, []string{eventID}) {
			t.Fatal("batch acknowledgement did not match the exact launch and event")
		}
	}
	const examDir = "logs/client/Exam_Client_Injection"
	readExam := func(s extensionlogs.Session, files int) ordinaryLogSnapshot {
		t.Helper()
		rows, next, err := extensionlogs.New("logs").ReadReceipts(context.Background(),
			extensionlogs.Filter{UserID: ownerID, Mode: s.Mode, DeviceID: s.DeviceID, LaunchID: s.LaunchID}, 5, "")
		if err != nil || next != "" || len(rows) != 1 {
			t.Fatalf("cold launch %s has %d rows, want exactly one: %v", s.LaunchID, len(rows), err)
		}
		row := rows[0]
		if row.Mode != s.Mode || row.LaunchID != s.LaunchID || row.UserID != ownerID || row.BrowserID != "" ||
			row.Time != event.Time || row.Event != event.Event || row.Level != event.Level ||
			!diagnosticRestartMask.MatchString(row.DeviceID) {
			t.Fatal("exam log did not preserve its pseudonym, launch, or event")
		}
		if _, err := time.Parse(time.RFC3339Nano, row.ReceivedAt); err != nil {
			t.Fatal("exam log did not preserve a valid receive time")
		}
		entries, err := os.ReadDir(examDir)
		if err != nil || len(entries) != files {
			t.Fatalf("exam projection has %d files, want %d: %v", len(entries), files, err)
		}
		name := fmt.Sprintf("receipt_u%d_m%s_dh%s_s%s_p00000001.jsonl", ownerID, s.Mode,
			strings.TrimPrefix(row.DeviceID, "h:"), s.LaunchID)
		info, data, err := readPrivateOrdinaryLogFile(filepath.Join(examDir, name))
		if err != nil || !bytes.HasSuffix(data, []byte("\n")) || !reflect.DeepEqual(parseRestartDiagnosticRows(t, data), rows) {
			t.Fatal("private exam JSONL did not match its cold receipt scope")
		}
		return ordinaryLogSnapshot{rows: rows, data: data, info: info}
	}

	first := call(http.MethodPost, batchPath, body, http.StatusOK)
	checkReceipt(first, scope)
	firstBefore := readExam(scope, 1)
	if replayed := call(http.MethodPost, batchPath, body, http.StatusOK); !bytes.Equal(first, replayed) ||
		!firstBefore.unchanged(readExam(scope, 1)) {
		t.Fatal("exact replay did not retain the original receipt and unchanged projection")
	}
	if ownedReadiness {
		changed := []byte(strings.NewReplacer(batchID, "acacacac-acac-4cac-8cac-acacacacacac",
			eventID, "adadadad-adad-4dad-8dad-adadadadadad").Replace(string(body)))
		call(http.MethodPost, batchPath, changed, http.StatusConflict)
		if !firstBefore.unchanged(readExam(scope, 1)) {
			t.Fatal("another logical event changed the first accepted D16 readiness")
		}
	}
	checkReceipt(call(http.MethodPost, batchPath, secondBody, http.StatusOK), second)
	secondBefore := readExam(second, 2)
	if firstBefore.rows[0].DeviceID != secondBefore.rows[0].DeviceID || !firstBefore.unchanged(readExam(scope, 2)) {
		t.Fatal("a new launch for the same installation changed the first projection or its pseudonym")
	}
	decide("withdraw", "66666666-6666-4666-8666-666666666666", accepted, http.StatusOK)
	status(false, 2)
	policy(false)
	call(http.MethodPost, batchPath, body, http.StatusForbidden)
	call(http.MethodPost, batchPath, secondBody, http.StatusForbidden)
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
	call(http.MethodPost, batchPath, secondBody, http.StatusForbidden)
	call(http.MethodPost, batchPath, fresh, http.StatusForbidden)
	checkOrdinaryPool()
	if !firstBefore.unchanged(readExam(scope, 2)) || !secondBefore.unchanged(readExam(second, 2)) ||
		!ordinaryBefore.unchanged(readOrdinary()) {
		t.Fatal("withdrawal changed an exam or ordinary receipt or projection")
	}
	if !reflect.DeepEqual(snapshot(), before) {
		t.Fatal("diagnostic consent changed a device binding, lease, ticket, ledger or balance")
	}
	rows, next, err := extensionlogs.New("logs").ReadReceipts(context.Background(), extensionlogs.Filter{UserID: ownerID}, 5, "")
	if err != nil || next != "" || len(rows) != 3 {
		t.Fatalf("cold reopen after withdrawal got %d rows, want two exam and one ordinary receipt: %v", len(rows), err)
	}
	t.Log("T07_EXAM_TLS empty=400/no storage; one installation, two launch files; replay unchanged; both withdrawn; ordinary file and slot unchanged")
	if ownedReadiness {
		t.Log("T07_D16_TLS strict isolated route; extra data and second logical event refused; exact replay and withdrawals verified; ordinary control unchanged")
	}
}
