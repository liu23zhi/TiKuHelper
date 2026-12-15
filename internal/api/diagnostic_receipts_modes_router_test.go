package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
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

const (
	modeFixtureEvents       = 3
	modeFixtureScopes       = 5
	modeRestartRowCount     = modeFixtureEvents*modeFixtureScopes + 1
	modeFixtureTieTime      = "2026-01-01T11:00:00.125Z"
	modeFixtureRollbackTime = "2026-01-01T10:00:00.250Z"
)

var modeFixtureEvent = [...]string{"", "sync.success", "runtime.error", "network.offline", "sync.failed"}

// Run the production router in a disposable process and database. The native
// lease is first-party synthetic test state; no EXE or external service runs.
func TestDiagnosticReceiptRoutesKeepThreeModeLaunchScopes(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	writeDiagnosticModeFixtures(t, false)
}

func writeDiagnosticModeFixtures(t *testing.T, forRestart bool) diagnosticModeRestartProof {
	t.Helper()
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
	if err := service.ConfigureSiteHosts([]string{"fixture.invalid"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.ConfigureSiteHosts(nil) })
	gin.SetMode(gin.TestMode)
	router := gin.New()
	// Mirror the host and source gates installed outside SetAPIRouter by
	// adapter-service; registering only the API handlers misses wrong-host checks.
	router.Use(controller.ScriptHostBoundary(db), controller.AgreementSourcePolicy(nil, false))
	SetAPIRouter(router)
	const ownerID int32 = 931
	const ordinary = "synthetic-t07-ordinary-key"
	const origin = "https://fixture.invalid"
	const address = "127.0.0.1"
	seedHostAccount(t, db, ownerID, ordinary, 4)
	if err := db.Model(&entity.User{}).Where("id = ?", ownerID).Update("balance", 100).Error; err != nil {
		t.Fatal(err)
	}
	owner := entity.User{ID: ownerID}
	version, err := service.UploadScriptVersionWithDB(db, entity.User{ID: 1, Role: "admin"}, "synthetic-t07", "fixture.exe", []byte("MZfixture"))
	if err != nil {
		t.Fatal(err)
	}
	script, template := createLegacyExamScriptFixture(t, db, owner, service.CreateUserScriptInput{
		Name: "t07 fixture", VersionID: version.ID, SkipOwnerBindingCheck: true,
		LauncherOrigin: &service.ScriptLauncherOrigin{Host: "fixture.invalid", HTTPS: true},
	})
	exchange, err := service.IssueScriptExchangeTokenWithDB(db, owner, script.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	activation, err := service.ExchangeScriptTokenWithDB(db, exchange.ShortCode, exchange.Token)
	if err != nil {
		t.Fatal(err)
	}
	identity := strings.Repeat("71", 32)
	lease, err := service.ActivateLeasedScriptRunSessionWithDB(db, script.ShortCode, activation.ActivationToken, identity, address, 5)
	if err != nil {
		t.Fatal(err)
	}
	callFrom := func(peer, host, method, path, token, secret, identity, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		q := httptest.NewRequest(method, host+path, strings.NewReader(body))
		q.RemoteAddr = peer + ":4491"
		q.Header.Set("Content-Type", "application/json")
		if token != "" {
			q.Header.Set("Authorization", "Bearer "+token)
		}
		if secret != "" {
			q.Header.Set("X-Agreement-Device", secret)
		}
		if identity != "" {
			q.Header.Set("X-Script-Identity", identity)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, q)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s %s got %d, want %d, cache=%q", host, method, path, w.Code, want, w.Header().Get("Cache-Control"))
		}
		return w
	}
	callAt := func(host, method, path, token, secret, identity, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		return callFrom(address, host, method, path, token, secret, identity, body, want)
	}
	call := func(method, path, token, secret, identity, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		return callAt(origin, method, path, token, secret, identity, body, want)
	}
	enrollFrom := func(peer string) (string, string) {
		t.Helper()
		reply := callFrom(peer, origin, http.MethodPost, "/api/agreements/devices", "", "", "", "", http.StatusCreated)
		var enrolled struct {
			DeviceID   string `json:"deviceId"`
			Credential string `json:"deviceCredential"`
		}
		if err := json.Unmarshal(reply.Body.Bytes(), &enrolled); err != nil || enrolled.DeviceID == "" || len(enrolled.Credential) != 47 ||
			!strings.HasPrefix(enrolled.Credential, "agd_") {
			t.Fatalf("enrollment did not return an installation proof: %v", err)
		}
		return enrolled.DeviceID, enrolled.Credential
	}
	// Even an active, properly scoped lease signed under optional terms
	// cannot be converted to a grant for the automatic signal.
	if body := call(http.MethodGet, readyPath, lease.Token, "", identity, "", http.StatusOK).Body.String(); body != `{"enabled":false}` {
		t.Fatal("legacy signer was upgraded to automatic reporting")
	}
	call(http.MethodPost, readyPath, lease.Token, "", identity, readyBody, http.StatusForbidden)
	_, ordinaryProof := enrollFrom(address)
	call(http.MethodPost, "/api/agreements/consents", ordinary, ordinaryProof, "", fmt.Sprintf(`{"version":%q}`, template.Version), http.StatusOK)
	examDevice, examProof := enrollFrom(address)
	otherExamDevice, otherExamProof := enrollFrom(address)
	const receiptBase = "/api/extension-logs"
	const launch = "11111111-1111-4111-8111-11111111111a"
	const otherLaunch = "22222222-2222-4222-8222-222222222222"
	const device = "fixture-t07-diagnostic-device"
	const browserA, browserB = "fixture-t07-browser-a", "fixture-t07-browser-b"
	type fixture struct {
		mode, device, browser, launch, token, proof, identity string
	}
	fixtures := []fixture{
		{extensionlogs.ModeExtension, device, "", launch, ordinary, ordinaryProof, ""},
		{extensionlogs.ModeBrowser, device, browserA, launch, ordinary, ordinaryProof, ""},
		{extensionlogs.ModeBrowser, device, browserB, launch, ordinary, ordinaryProof, ""},
		{extensionlogs.ModeBrowser, device, browserB, otherLaunch, ordinary, ordinaryProof, ""},
		{extensionlogs.ModeExam, examDevice, "", launch, lease.Token, examProof, identity},
	}
	exam := fixtures[4]
	batch := func(fx fixture, seq int) (scope extensionlogs.Session, batchID, eventID, body string) {
		t.Helper()
		scope = extensionlogs.Session{Mode: fx.mode, BrowserID: fx.browser, Version: "1.2.3", DeviceID: fx.device, LaunchID: fx.launch}
		batchID = fmt.Sprintf("33333333-3333-4333-8333-%012d", seq)
		eventID = fmt.Sprintf("44444444-4444-4444-8444-%012d", seq)
		when := modeFixtureTieTime
		if seq == 3 {
			when = modeFixtureRollbackTime
		}
		raw, err := json.Marshal(struct {
			extensionlogs.Session
			extensionlogs.ReceiptBatch
		}{scope, extensionlogs.ReceiptBatch{BatchID: batchID, Entries: []extensionlogs.ReceiptEvent{
			{EventID: eventID, EventSeq: int64(seq), Time: when, Event: modeFixtureEvent[seq], Level: "error"},
		}}})
		if err != nil {
			t.Fatal(err)
		}
		return scope, batchID, eventID, string(raw)
	}
	const disabled = `{"enabled":false,"transport":"receipt-v1"}`
	const denied = `{"enabled":false,"code":"diagnostic_disabled"}`
	const unauthorized = `{"code":"proof_required"}`
	examPolicy := receiptBase + "/receipt-policy?mode=" + exam.mode
	_, _, _, firstExam := batch(exam, 1)
	_, _, _, nextExam := batch(exam, 4)
	assertBody := func(reply *httptest.ResponseRecorder, want string) {
		t.Helper()
		var gotFields, wantFields map[string]json.RawMessage
		if json.Unmarshal(reply.Body.Bytes(), &gotFields) != nil || json.Unmarshal([]byte(want), &wantFields) != nil ||
			!reflect.DeepEqual(gotFields, wantFields) {
			t.Fatalf("unexpected diagnostic response fields (status %d)", reply.Code)
		}
	}
	for _, proof := range []string{examProof, ordinaryProof} {
		assertBody(call(http.MethodGet, examPolicy, exam.token, proof, exam.identity, "", http.StatusOK), disabled)
		assertBody(call(http.MethodPost, receiptBase+"/batches", exam.token, proof, exam.identity, firstExam, http.StatusForbidden), denied)
	}
	assertBody(call(http.MethodPost, receiptBase+"/batches", exam.token, "", exam.identity, firstExam, http.StatusUnauthorized), unauthorized)
	callAt("https://unconfigured.fixture.invalid", http.MethodPost, receiptBase+"/batches", exam.token, exam.proof, exam.identity, firstExam, http.StatusNotFound)
	if _, err := os.Stat("logs/client"); !os.IsNotExist(err) {
		t.Fatalf("unconsented or wrong-scope requests created diagnostic storage: %v", err)
	}
	decisionPath := "/api/agreements/decisions"
	decision := func(fx fixture, action, requestID string, epoch int64) {
		t.Helper()
		digest := service.AgreementContentHash(template.Body)
		body := fmt.Sprintf(`{"version":%q,"content_hash":%q,"epoch":%d,"request_id":%q,"action":%q}`, template.Version, digest, epoch, requestID, action)
		w := call(http.MethodPost, decisionPath, fx.token, fx.proof, fx.identity, body, http.StatusOK)
		var got service.AgreementDecisionState
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.Version != template.Version || got.ContentHash != digest ||
			got.DeviceID != fx.device || got.Epoch != epoch+1 || got.RequestID != requestID || got.Accepted != (action == "accept") {
			t.Fatalf("unexpected explicit decision receipt: %v", err)
		}
	}
	decision(exam, "accept", "64ef81d0-bda3-4208-bd95-295886c0f819", 0)
	otherExam := exam
	otherExam.device, otherExam.proof = otherExamDevice, otherExamProof
	decision(otherExam, "accept", "e052ec65-bcfc-43fb-9726-549af9d5d1f6", 0)
	for _, fx := range []fixture{fixtures[0], fixtures[1], exam, otherExam} {
		out := call(http.MethodGet, receiptBase+"/receipt-policy?mode="+fx.mode, fx.token, fx.proof, fx.identity, "", http.StatusOK)
		if out.Body.String() != `{"enabled":true,"transport":"receipt-v1"}` {
			t.Fatalf("mode %s did not receive the receipt policy", fx.mode)
		}
	}
	if _, err := os.Stat("logs/client"); !os.IsNotExist(err) {
		t.Fatalf("policy reads created diagnostic storage: %v", err)
	}
	var beforeLease, afterLease entity.ScriptRunSession
	if err := db.Where("script_id = ?", script.ID).First(&beforeLease).Error; err != nil {
		t.Fatal(err)
	}
	businessSnapshot := func() (bindingCount, billingCount, ticketCount int64, balance float64) {
		t.Helper()
		if err := db.Model(&entity.AccountDeviceBinding{}).Count(&bindingCount).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Model(&entity.BillingRecord{}).Count(&billingCount).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Model(&entity.ScriptExchangeToken{}).Where("script_id = ?", script.ID).Count(&ticketCount).Error; err != nil {
			t.Fatal(err)
		}
		var row entity.User
		if err := db.First(&row, ownerID).Error; err != nil {
			t.Fatal(err)
		}
		return bindingCount, billingCount, ticketCount, row.Balance
	}
	bindingsBefore, billsBefore, ticketsBefore, balanceBefore := businessSnapshot()
	if bindingsBefore != 0 {
		t.Fatal("synthetic lease created a normal device binding")
	}
	// The same account and live lease do not let another accepted installation
	// write inside this installation's scope, even before the first append.
	assertBody(call(http.MethodPost, receiptBase+"/batches", otherExam.token, otherExam.proof, otherExam.identity, firstExam, http.StatusForbidden), denied)
	if _, err := os.Stat("logs/client"); !os.IsNotExist(err) {
		t.Fatalf("mismatched installation created diagnostic storage: %v", err)
	}
	// Invalid/missing UTC precision and an impossible date must not create
	// durable storage, even with valid credentials and explicit consent.
	for _, fx := range fixtures {
		_, _, _, body := batch(fx, 1)
		for _, bad := range []string{"", "2026-01-01T11:00:00Z", "2026-02-30T11:00:00.125Z", "2026-01-01T19:00:00.125+08:00"} {
			invalid := strings.Replace(body, modeFixtureTieTime, bad, 1)
			assertBody(call(http.MethodPost, receiptBase+"/batches", fx.token, fx.proof, fx.identity, invalid, http.StatusBadRequest),
				`{"code":"invalid_batch"}`)
		}
	}
	if _, err := os.Stat("logs/client"); !os.IsNotExist(err) {
		t.Fatalf("invalid timestamps created diagnostic storage: %v", err)
	}
	// Each scope independently receives seq 2, 3, 1. Seq 3 is a clock
	// regression. Seq 1 arrives last, long after its event time, but is
	// not a regression; it must sort before seq 2 at the same millisecond.
	readScope := func(fx fixture) []extensionlogs.DiagnosticReceiptRow {
		t.Helper()
		rows, next, err := extensionlogs.New("logs").ReadReceipts(context.Background(), extensionlogs.Filter{
			UserID: ownerID, Mode: fx.mode, DeviceID: fx.device, BrowserID: fx.browser, LaunchID: fx.launch,
		}, 10, "")
		if err != nil || next != "" {
			t.Fatalf("could not reopen durable clock evidence for %s: %v", fx.mode, err)
		}
		return rows
	}
	acceptedAt := make([][modeFixtureEvents + 1]string, len(fixtures))
	for i, fx := range fixtures {
		for _, seq := range []int{2, 3, 1} {
			// Reused identifiers across scopes must not coalesce clock state.
			scope, batchID, eventID, body := batch(fx, seq)
			begin := time.Now().UTC().Truncate(time.Millisecond)
			first := call(http.MethodPost, receiptBase+"/batches", fx.token, fx.proof, fx.identity, body, http.StatusOK)
			end := time.Now().UTC().Truncate(time.Millisecond)
			for _, row := range readScope(fx) {
				if row.Event == modeFixtureEvent[seq] {
					stamp, err := time.Parse(time.RFC3339Nano, row.ReceivedAt)
					if err != nil || stamp.Before(begin) || stamp.After(end) {
						t.Fatalf("receive time not recorded within the original POST for %s seq=%d", fx.mode, seq)
					}
					acceptedAt[i][seq] = row.ReceivedAt
				}
			}
			if acceptedAt[i][seq] == "" {
				t.Fatalf("original POST for %s seq=%d was not durable", fx.mode, seq)
			}
			replay := call(http.MethodPost, receiptBase+"/batches", fx.token, fx.proof, fx.identity, body, http.StatusOK)
			var receipt struct {
				Scope  extensionlogs.Session `json:"scope"`
				Batch  string                `json:"batch_id"`
				Events []string              `json:"accepted_event_ids"`
			}
			if first.Body.String() != replay.Body.String() || json.Unmarshal(first.Body.Bytes(), &receipt) != nil ||
				receipt.Scope != scope || receipt.Batch != batchID || !reflect.DeepEqual(receipt.Events, []string{eventID}) {
				t.Fatalf("unstable or unmatched receipt for %s", fx.mode)
			}
			wantReceipt, err := json.Marshal(receipt)
			if err != nil {
				t.Fatal(err)
			}
			assertBody(first, string(wantReceipt))
		}
	}
	// Private HTTP changes only the transport. Exercise the real consent,
	// credential and receipt store for all three client types. The duplicate
	// writes below must produce the very same receipt without adding rows.
	if !forRestart {
		for _, fx := range []fixture{fixtures[0], fixtures[1], exam} {
			_, _, _, payload := batch(fx, 1)
			reference := call(http.MethodPost, receiptBase+"/batches", fx.token, fx.proof, fx.identity, payload, http.StatusOK)
			for _, host := range []string{"http://127.0.0.1:8060", "http://192.168.100.20:8680"} {
				policy := callAt(host, http.MethodGet, receiptBase+"/receipt-policy?mode="+fx.mode, fx.token, fx.proof, fx.identity, "", http.StatusOK)
				assertBody(policy, `{"enabled":true,"transport":"receipt-v1"}`)
				replay := callAt(host, http.MethodPost, receiptBase+"/batches", fx.token, fx.proof, fx.identity, payload, http.StatusOK)
				if replay.Body.String() != reference.Body.String() {
					t.Fatalf("private transport changed %s receipt", fx.mode)
				}
				callFrom("203.0.113.9", host, http.MethodPost, receiptBase+"/batches", fx.token, fx.proof, fx.identity, payload, http.StatusNotFound)
			}
		}
		callAt("http://192.168.100.20:8680", http.MethodGet, decisionPath, exam.token, exam.proof, exam.identity, "", http.StatusOK)
		assertBody(callAt("http://192.168.100.20:8680", http.MethodPost, receiptBase+"/batches", exam.token, exam.proof, strings.Repeat("72", 32), nextExam, http.StatusUnauthorized), unauthorized)
	}
	wrongIdentity := strings.Repeat("72", 32)
	assertBody(call(http.MethodGet, examPolicy, exam.token, exam.proof, wrongIdentity, "", http.StatusUnauthorized), unauthorized)
	assertBody(call(http.MethodPost, receiptBase+"/batches", exam.token, exam.proof, wrongIdentity, nextExam, http.StatusUnauthorized), unauthorized)
	decision(exam, "withdraw", "afbb52f2-448d-4da5-b754-71b9d287c17a", 1)
	assertBody(call(http.MethodGet, examPolicy, exam.token, exam.proof, exam.identity, "", http.StatusOK), disabled)
	assertBody(call(http.MethodPost, receiptBase+"/batches", exam.token, exam.proof, exam.identity, firstExam, http.StatusForbidden), denied)
	assertBody(call(http.MethodPost, receiptBase+"/batches", exam.token, exam.proof, exam.identity, nextExam, http.StatusForbidden), denied)
	if !forRestart {
		assertBody(callAt("http://127.0.0.1:8060", http.MethodPost, receiptBase+"/batches", exam.token, exam.proof, exam.identity, nextExam, http.StatusForbidden), denied)
	}
	if err := db.Where("script_id = ?", script.ID).First(&afterLease).Error; err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(beforeLease, afterLease) {
		t.Fatal("diagnostic upload, denial or withdrawal changed the active lease")
	}
	// A still-consented installation alone is insufficient after lease expiry.
	decision(exam, "accept", "5916333d-9e83-4a1b-825c-54e950179b85", 2)
	if err := db.Model(&afterLease).Update("expires_at", time.Now().Add(-time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	var expiredLease entity.ScriptRunSession
	if err := db.Where("script_id = ?", script.ID).First(&expiredLease).Error; err != nil {
		t.Fatal(err)
	}
	assertBody(call(http.MethodGet, examPolicy, exam.token, exam.proof, exam.identity, "", http.StatusUnauthorized), unauthorized)
	assertBody(call(http.MethodPost, receiptBase+"/batches", exam.token, exam.proof, exam.identity, firstExam, http.StatusUnauthorized), unauthorized)
	assertBody(call(http.MethodPost, receiptBase+"/batches", exam.token, exam.proof, exam.identity, nextExam, http.StatusUnauthorized), unauthorized)
	assertBody(call(http.MethodGet, receiptBase+"/receipt-policy?mode="+fixtures[0].mode, ordinary, ordinaryProof, "", "", http.StatusOK),
		`{"enabled":true,"transport":"receipt-v1"}`)
	// Cold reopen the same on-disk store, not the router's in-memory instance.
	cold := extensionlogs.New("logs")
	proof := diagnosticModeRestartProof{WriterPID: os.Getpid(), Primary: ownerID}
	for i, fx := range fixtures {
		rows := readScope(fx)
		if len(rows) != modeFixtureEvents {
			t.Fatalf("cold scope %s/%s/%s: %d rows; replay or invalid input changed the event count", fx.mode, fx.browser, fx.launch, len(rows))
		}
		for j, seq := range []int{3, 1, 2} {
			row := rows[j]
			wantTime := modeFixtureTieTime
			if seq == 3 {
				wantTime = modeFixtureRollbackTime
			}
			if row.Time != wantTime || row.ReceivedAt != acceptedAt[i][seq] || row.ClockRegressed != (seq == 3) ||
				row.Event != modeFixtureEvent[seq] || !strings.HasPrefix(row.DeviceID, "h:") ||
				(fx.browser != "" && !strings.HasPrefix(row.BrowserID, "h:")) {
				t.Fatalf("cold scope %s/%s/%s did not preserve time, tie order, replay or clock flag for seq=%d", fx.mode, fx.browser, fx.launch, seq)
			}
		}
		if rows[1].Seq <= rows[2].Seq {
			t.Fatalf("same-millisecond tie in %s did not distinguish fixture arrival from event sequence", fx.mode)
		}
		raw, _, _, _ := batch(fx, 1)
		proof.Scopes = append(proof.Scopes, diagnosticModeRestartScope{Owner: ownerID, Raw: raw, Rows: rows})
	}
	if err := db.Where("script_id = ?", script.ID).First(&afterLease).Error; err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(expiredLease, afterLease) {
		t.Fatal("diagnostic requests renewed or otherwise changed the expired lease")
	}
	bindingsAfter, billsAfter, ticketsAfter, balanceAfter := businessSnapshot()
	if bindingsBefore != bindingsAfter || billsBefore != billsAfter || ticketsBefore != ticketsAfter || balanceBefore != balanceAfter {
		t.Fatal("diagnostic upload changed bindings, billing, tickets or balance")
	}
	t.Log("T07_MODE_RESTART clock ingress=2,3,1 view=3,1,2; original receive times preserved; invalid timestamps refused; only seq 3 marked regressed per scope")
	if !forRestart {
		return proof
	}
	// Reuse the same ordinary scope and wire batch/event identifiers for a
	// different account, with its own proof. A second synthetic peer keeps both
	// cases inside the real per-peer enrollment limit without relaxing it.
	const otherOwner, otherPeer, otherToken = int32(932), "127.0.0.2", "synthetic-t07-ordinary-another-owner"
	seedHostAccount(t, db, otherOwner, otherToken, 4)
	_, otherProof := enrollFrom(otherPeer)
	callFrom(otherPeer, origin, http.MethodPost, "/api/agreements/consents", otherToken, otherProof, "", fmt.Sprintf(`{"version":%q}`, template.Version), http.StatusOK)
	raw, _, _, payload := batch(fixtures[0], 1)
	callFrom(otherPeer, origin, http.MethodPost, receiptBase+"/batches", otherToken, otherProof, "", payload, http.StatusOK)
	rows, _, err := cold.ReadReceipts(context.Background(), extensionlogs.Filter{UserID: otherOwner, Mode: raw.Mode, DeviceID: raw.DeviceID, LaunchID: raw.LaunchID}, 10, "")
	if err != nil || len(rows) != 1 || rows[0].Time != modeFixtureTieTime || rows[0].ClockRegressed {
		t.Fatal("other ordinary account did not retain its own receipt in the same raw scope")
	}
	proof.Other = otherOwner
	proof.Scopes = append(proof.Scopes, diagnosticModeRestartScope{Owner: otherOwner, Raw: raw, Rows: rows})
	var admin entity.User
	if err := db.First(&admin, 1).Error; err != nil || admin.Role != "admin" {
		t.Fatal("writer did not have its isolated admin account")
	}
	adminToken := util.GenerateJwtForUserSession(admin.ID, admin.Password, admin.LoginSessionID)
	firstPage := call(http.MethodGet, "/api/admin/extension-logs/receipts?limit=1", adminToken, "", "", "", http.StatusOK)
	var first extensionlogs.UnifiedDiagnosticPage
	if err := json.Unmarshal(firstPage.Body.Bytes(), &first); err != nil || len(first.Entries) != 1 || first.Next == "" || first.Snapshot == "" {
		t.Fatal("writer did not publish an authentic cursor and snapshot")
	}
	fullPage := call(http.MethodGet, "/api/admin/extension-logs/receipts?limit=20", adminToken, "", "", "", http.StatusOK)
	var ordered extensionlogs.UnifiedDiagnosticPage
	if err := json.Unmarshal(fullPage.Body.Bytes(), &ordered); err != nil || len(ordered.Entries) != modeRestartRowCount || ordered.Next != "" ||
		!reflect.DeepEqual(ordered.Entries[0], first.Entries[0]) {
		t.Fatal("writer's administrator view did not include all ordered records")
	}
	proof.OldCursor, proof.OldSnapshot, proof.Ordered = first.Next, first.Snapshot, ordered.Entries
	return proof
}
