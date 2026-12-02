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

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/internal/service"
)

// Run the production router in a disposable process and database. The native
// lease is first-party synthetic test state; no EXE or external service runs.
func TestDiagnosticReceiptRoutesKeepThreeModeLaunchScopes(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	router, db := newHostAdmissionRouter(t)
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
	script, err := service.CreateUserScriptWithDB(db, owner, service.CreateUserScriptInput{
		Name: "t07 fixture", BaseDomain: "fixture.invalid", VersionID: version.ID, SkipOwnerBindingCheck: true,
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
	lease, err := service.ActivateLeasedScriptRunSessionWithDB(db, script.ShortCode, activation.ActivationToken, identity, address, 5)
	if err != nil {
		t.Fatal(err)
	}
	store := service.AgreementStore{DB: db}
	draft, err := store.SaveDraft(0, 0, service.ApprovedDiagnosticAgreementTemplate())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.Publish(draft.ID, draft.Revision); err != nil {
		t.Fatal(err)
	}
	call := func(method, path, token, secret, identity, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		q := httptest.NewRequest(method, origin+path, strings.NewReader(body))
		q.RemoteAddr = address + ":4491"
		q.Header.Set("Content-Type", "application/json")
		q.Header.Set("Authorization", "Bearer "+token)
		q.Header.Set("X-Agreement-Device", secret)
		q.Header.Set("X-Script-Identity", identity)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, q)
		if w.Code != want {
			t.Fatalf("%s %s got %d, want %d", method, path, w.Code, want)
		}
		return w
	}
	enroll := func(token, identity string) string {
		t.Helper()
		_, proof, err := store.Enroll()
		if err != nil {
			t.Fatal(err)
		}
		call(http.MethodPost, "/api/agreements/consents", token, proof, identity, `{"version":"v1.0"}`, http.StatusOK)
		return proof
	}
	ordinaryProof := enroll(ordinary, "")
	examProof := enroll(lease.Token, identity)
	const receiptBase = "/api/extension-logs"
	const launch = "11111111-1111-4111-8111-111111111111"
	const otherLaunch = "22222222-2222-4222-8222-222222222222"
	const device = "fixture-t07-diagnostic-device"
	const browserA, browserB = "fixture-t07-browser-a", "fixture-t07-browser-b"
	type fixture struct {
		mode, browser, launch, token, proof, identity string
	}
	fixtures := []fixture{
		{extensionlogs.ModeExtension, "", launch, ordinary, ordinaryProof, ""},
		{extensionlogs.ModeBrowser, browserA, launch, ordinary, ordinaryProof, ""},
		{extensionlogs.ModeBrowser, browserB, launch, ordinary, ordinaryProof, ""},
		{extensionlogs.ModeBrowser, browserB, otherLaunch, ordinary, ordinaryProof, ""},
		{extensionlogs.ModeExam, "", launch, lease.Token, examProof, identity},
	}
	for _, fx := range []fixture{fixtures[0], fixtures[1], fixtures[4]} {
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
	businessSnapshot := func() (bindingCount, billingCount int64, balance float64) {
		t.Helper()
		if err := db.Model(&entity.AccountDeviceBinding{}).Count(&bindingCount).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Model(&entity.BillingRecord{}).Count(&billingCount).Error; err != nil {
			t.Fatal(err)
		}
		var row entity.User
		if err := db.First(&row, ownerID).Error; err != nil {
			t.Fatal(err)
		}
		return bindingCount, billingCount, row.Balance
	}
	bindingsBefore, billsBefore, balanceBefore := businessSnapshot()
	if bindingsBefore != 0 {
		t.Fatal("synthetic lease created a normal device binding")
	}
	for _, fx := range fixtures {
		for seq := 1; seq <= 2; seq++ {
			// Identical identifiers in every scope must neither deduplicate across
			// modes/launches nor prevent append to this scope. Arrival is out of order.
			batchID := fmt.Sprintf("33333333-3333-4333-8333-%012d", seq)
			eventID := fmt.Sprintf("44444444-4444-4444-8444-%012d", seq)
			body, err := json.Marshal(struct {
				extensionlogs.Session
				extensionlogs.ReceiptBatch
			}{extensionlogs.Session{Mode: fx.mode, BrowserID: fx.browser, Version: "1.2.3", DeviceID: device, LaunchID: fx.launch},
				extensionlogs.ReceiptBatch{BatchID: batchID, Entries: []extensionlogs.ReceiptEvent{{EventID: eventID, EventSeq: int64(seq), Time: fmt.Sprintf("2026-01-01T%02d:00:00.000Z", 12-seq), Event: "runtime.error", Level: "error"}}}})
			if err != nil {
				t.Fatal(err)
			}
			first := call(http.MethodPost, receiptBase+"/batches", fx.token, fx.proof, fx.identity, string(body), http.StatusOK)
			replay := call(http.MethodPost, receiptBase+"/batches", fx.token, fx.proof, fx.identity, string(body), http.StatusOK)
			if first.Body.String() != replay.Body.String() || !strings.Contains(first.Body.String(), eventID) {
				t.Fatalf("unstable receipt for %s", fx.mode)
			}
		}
	}
	// Cold reopen the same on-disk store, not the router's in-memory instance.
	cold := extensionlogs.New("logs")
	for _, fx := range fixtures {
		rows, _, err := cold.ReadReceipts(context.Background(), extensionlogs.Filter{UserID: ownerID, Mode: fx.mode, DeviceID: device, BrowserID: fx.browser, LaunchID: fx.launch}, 10, "")
		if err != nil || len(rows) != 2 {
			t.Fatalf("cold scope %s/%s/%s: %d rows, %v", fx.mode, fx.browser, fx.launch, len(rows), err)
		}
		if rows[0].Time != "2026-01-01T10:00:00.000Z" || rows[1].Time != "2026-01-01T11:00:00.000Z" || rows[0].ReceivedAt == "" || rows[1].ReceivedAt == "" ||
			!strings.HasPrefix(rows[0].DeviceID, "h:") || (fx.browser != "" && !strings.HasPrefix(rows[0].BrowserID, "h:")) {
			t.Fatalf("bad event ordering, timestamps or persisted identity for %s", fx.mode)
		}
	}
	if err := db.Where("script_id = ?", script.ID).First(&afterLease).Error; err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(beforeLease, afterLease) {
		t.Fatal("diagnostic upload changed the active lease")
	}
	bindingsAfter, billsAfter, balanceAfter := businessSnapshot()
	if bindingsBefore != bindingsAfter || billsBefore != billsAfter || balanceBefore != balanceAfter {
		t.Fatal("diagnostic upload changed bindings, billing or balance")
	}
}
