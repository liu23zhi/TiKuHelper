package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/util"
)

const diagnosticFixtureBody = `{"mode":"extension","version":"1.2.3","device_id":"owned-diagnostic-device","launch_id":"11111111-1111-4111-8111-111111111111","batch_id":"22222222-2222-4222-8222-222222222222","entries":[{"event_id":"33333333-3333-4333-8333-333333333333","event_seq":1,"time":"2026-01-01T00:00:00.000Z","event":"runtime.error","level":"error"}]}`

func diagnosticFixtureRequest(r *gin.Engine, method, path, key, proof, body string) *httptest.ResponseRecorder {
	q := httptest.NewRequest(method, "https://fixture.invalid"+path, strings.NewReader(body))
	q.RemoteAddr = "127.0.0.1:4491"
	q.Header.Set("Content-Type", "application/json")
	q.Header.Set("Authorization", key)
	q.Header.Set("X-Agreement-Device", proof)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, q)
	return w
}

func TestDiagnosticReceiptRoutesDoNotTreatOldOrLookalikeAgreementAsConsent(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	r, db := newHostAdmissionRouter(t)
	const key = "diagnostic-owned-plain-key"
	seedHostAccount(t, db, 927, key, 4)
	const base = "/api/extension-logs"
	authorization := "Bearer " + key
	s := service.AgreementStore{DB: db, Scope: service.ClientKindExtension}
	_, proof, err := s.Enroll()
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, path, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		res := diagnosticFixtureRequest(r, method, path, authorization, proof, body)
		if res.Code != want {
			t.Fatalf("%s %s got %d want %d: %s", method, path, res.Code, want, res.Body)
		}
		return res
	}
	wantDisabled := func() {
		t.Helper()
		policy := call("GET", base+"/receipt-policy?mode=extension", "", 200)
		var response struct {
			Enabled   bool
			Transport string
		}
		if err := json.Unmarshal(policy.Body.Bytes(), &response); err != nil || response.Enabled || response.Transport != "receipt-v1" {
			t.Fatalf("expected verified false policy, got %s", policy.Body)
		}
		call("POST", base+"/batches", diagnosticFixtureBody, 403)
	}
	wantDisabled()
	// Simulate an older archive whose notice text predates the publication
	// check. Only the isolated fixture mutates the immutable snapshot.
	original := requireBuiltInAgreementRelease(t, db)
	if err = db.Model(&original).Updates(map[string]any{"summary": "Archive", "body": "private fixture lookalike"}).Error; err != nil {
		t.Fatal(err)
	}
	original.Body = "private fixture lookalike"
	call("POST", "/api/agreements/decisions", extensionAcceptance(original), 200)
	wantDisabled()
	legacy := diagnosticFixtureRequest(r, "GET", base+"/policy?mode=extension", authorization, "", "")
	if legacy.Code != 200 || !strings.Contains(legacy.Body.String(), `"enabled":false`) {
		t.Fatalf("legacy writer still enabled without current proof: %d %s", legacy.Code, legacy.Body)
	}
	if _, err = os.Stat("logs/client"); !os.IsNotExist(err) {
		t.Fatalf("no journal or log file should be created for a denied upload; stat error=%v", err)
	}
}

func TestDiagnosticReceiptAdminRoutesProtectBothListAndDownload(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	r, _ := newHostAdmissionRouter(t)
	for _, path := range []string{"/api/admin/extension-logs/receipts", "/api/admin/extension-logs/receipts/export", "/api/admin/extension-logs/receipts/device-status?user_id=1"} {
		if w := diagnosticFixtureRequest(r, "GET", path, "", "", ""); w.Code != 401 {
			t.Errorf("anonymous %s got %d", path, w.Code)
		}
	}
}

func TestDiagnosticReceiptRoutesApprovedAgreementAndReplay(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	r, db := newHostAdmissionRouter(t)
	const uploaderKey = "diagnostic-owned-writer-key"
	const otherKey = "diagnostic-other-owned-account"
	const password = "synthetic-owned-admin-password"
	seedHostAccount(t, db, 927, uploaderKey, 4)
	seedHostAccount(t, db, 928, otherKey, 4)
	if e := db.Create(&entity.User{ID: 929, Username: "diagnostic-owned-admin", Role: "admin", Status: "enabled", Password: password}).Error; e != nil {
		t.Fatal(e)
	}
	jwt := util.GenerateJwtForUser(929, password)
	signWebUIForTest(t, r, 929, jwt)
	const base = "/api/extension-logs"
	const admin = "/api/admin/extension-logs"
	s := service.AgreementStore{DB: db, Scope: service.ClientKindExtension}
	if _, err := s.SetPublicContacts(service.AgreementContacts{Channels: []service.AgreementContact{{Kind: "email", Value: "fixture@example.invalid"}}}); err != nil {
		t.Fatal(err)
	}
	current := requireBuiltInAgreementRelease(t, db)
	_, proof, err := s.Enroll()
	if err != nil {
		t.Fatal(err)
	}
	auth := "Bearer " + uploaderKey
	check := func(method, path, key, secret, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		w := diagnosticFixtureRequest(r, method, path, key, secret, body)
		if w.Code != want {
			t.Fatalf("%s %s got %d want %d: %s", method, path, w.Code, want, w.Body)
		}
		return w
	}
	policy := func(want string) {
		t.Helper()
		res := check("GET", base+"/receipt-policy?mode=extension", auth, proof, "", 200)
		if res.Body.String() != want {
			t.Fatalf("policy got %s", res.Body)
		}
	}
	policy(`{"enabled":false,"transport":"receipt-v1"}`)
	check("POST", base+"/batches", auth, proof, diagnosticFixtureBody, 403)
	ambiguousTime := strings.Replace(diagnosticFixtureBody, `"time":`, `"time":"not-a-timestamp","time":`, 1)
	check("POST", base+"/batches", auth, proof, ambiguousTime, 403)
	if _, err = os.Stat("logs/client"); !os.IsNotExist(err) {
		t.Fatalf("unconfirmed upload created logs: %v", err)
	}
	check("POST", "/api/agreements/consents", auth, proof, `{"version":"v1.3-extension"}`, 409)
	// Another audience or an earlier release cannot sign the extension notice.
	for _, previous := range []string{
		service.NativeBrowserAgreementHash, service.WebUIAgreementHash, service.ExamAgreementHash,
		"3f4434fa3d06ba0dc285ed3ad9cafa27b4046440c4e11a788f57de9eac643ca0",
		"30c6544c1425ede959e7ce6f5611990a67e7f2c83665e0b6f328d8c567caa305",
		"bf373d707b4ed613a435174bcb5839029380e932aa19d367835bb66509124eed",
		"93a4c6d73427092e5b2f0154549bf40b70dfcae81f65a41128e3abdc9739b1c2",
	} {
		check("POST", "/api/agreements/decisions", auth, proof, `{"version":"`+current.Version+`","content_hash":"`+previous+`","action":"accept","epoch":0,"request_id":"64ef81d0-bda3-4208-bd95-295886c0f819"}`, 409)
	}
	policy(`{"enabled":false,"transport":"receipt-v1"}`)
	check("POST", "/api/agreements/consents", auth, proof, `{"version":"`+current.Version+`"}`, 409)
	check("POST", "/api/agreements/decisions", auth, proof, extensionAcceptance(current), 200)
	policy(`{"enabled":true,"transport":"receipt-v1"}`)
	check("POST", base+"/batches", auth, "", diagnosticFixtureBody, 401)
	check("POST", base+"/batches", auth, "", ambiguousTime, 401)
	check("POST", base+"/batches", "Bearer "+otherKey, proof, diagnosticFixtureBody, 401)
	check("POST", base+"/batches", auth, proof, strings.Replace(diagnosticFixtureBody, `"entries":[{`, `"entries":[{"raw":"DO_NOT_COLLECT",`, 1), 400)
	for _, tc := range []struct{ name, from, to string }{
		{"duplicate_time", `"time":`, `"time":"not-a-timestamp","time":`},
		{"uppercase_time", `"time":`, `"TIME":`},
		{"duplicate_sequence", `"event_seq":1`, `"event_seq":0,"event_seq":1`},
		{"uppercase_sequence", `"event_seq":`, `"EVENT_SEQ":`},
		{"duplicate_entries", `"entries":`, `"entries":[],"entries":`},
		{"uppercase_entries", `"entries":`, `"ENTRIES":`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := strings.Replace(diagnosticFixtureBody, tc.from, tc.to, 1)
			w := diagnosticFixtureRequest(r, "POST", base+"/batches", auth, proof, body)
			if w.Code != 400 || w.Body.String() != `{"code":"invalid_batch"}` {
				t.Fatalf("ambiguous receipt timing must be rejected before append: status=%d", w.Code)
			}
		})
	}
	if _, err = os.Stat("logs/client"); !os.IsNotExist(err) {
		t.Fatal("ambiguous receipt timing created diagnostic storage")
	}
	check("POST", base, auth, "", diagnosticFixtureBody, 403)
	first := check("POST", base+"/batches", auth, proof, diagnosticFixtureBody, 200).Body.String()
	retry := check("POST", base+"/batches", auth, proof, diagnosticFixtureBody, 200).Body.String()
	if first != retry || !strings.Contains(first, `"accepted_event_ids":["33333333-3333-4333-8333-333333333333"]`) ||
		!strings.Contains(first, `"batch_id":"22222222-2222-4222-8222-222222222222"`) || strings.Contains(first, proof) {
		t.Fatal("server did not return same full scoped proof")
	}
	check("POST", base+"/batches", auth, proof, strings.Replace(diagnosticFixtureBody, "runtime.error", "network.offline", 1), 409)
	laterBatch := strings.NewReplacer(
		"22222222-2222-4222-8222-222222222222", "44444444-4444-4444-8444-444444444444",
		"33333333-3333-4333-8333-333333333333", "55555555-5555-4555-8555-555555555555",
		`"event_seq":1`, `"event_seq":2`,
		"2026-01-01T00:00:00.000Z", "2025-12-31T23:00:00.000Z",
		"runtime.error", "network.offline",
	).Replace(diagnosticFixtureBody)
	check("POST", base+"/batches", auth, proof, laterBatch, 200)
	check("GET", admin+"/receipts", auth, "", "", 401)
	firstPage := check("GET", admin+"/receipts?user_id=927&limit=1", jwt, "", "", 200)
	var page struct {
		Entries []struct{ Event, Time string }
		Next    string `json:"next_cursor"`
	}
	if err = json.Unmarshal(firstPage.Body.Bytes(), &page); err != nil || len(page.Entries) != 1 || page.Entries[0].Event != "network.offline" ||
		page.Entries[0].Time != "2025-12-31T23:00:00.000Z" || page.Next == "" {
		t.Fatalf("query not sorted before pagination: %s", firstPage.Body)
	}
	next := check("GET", admin+"/receipts?user_id=927&limit=1&cursor="+page.Next, jwt, "", "", 200)
	if !strings.Contains(next.Body.String(), "runtime.error") || strings.Contains(next.Body.String(), "network.offline") {
		t.Fatal("unexpected cursor continuation")
	}
	check("GET", admin+"/receipts?user_id=928&limit=1&cursor="+page.Next, jwt, "", "", 410)
	mime := check("GET", admin+"/receipts/export?user_id=927", jwt, "", "", 200)
	rows := strings.Split(strings.TrimSpace(mime.Body.String()), "\n")
	if len(rows) != 2 || !strings.Contains(rows[0], "network.offline") || !strings.Contains(rows[1], "runtime.error") ||
		strings.Contains(mime.Body.String(), "event_id") || strings.Contains(mime.Body.String(), "owned-diagnostic-device") || strings.Contains(mime.Body.String(), proof) ||
		!strings.Contains(mime.Header().Get("Content-Type"), "application/x-ndjson") {
		t.Fatal("export differed from paging, leaked fields, or duplicated rows")
	}
	check("PUT", admin+"/settings", jwt, "", `{"enabled":false,"retention_days":-1,"max_gb":10}`, 400)
	check("PUT", admin+"/settings", jwt, "", `{"enabled":true,"retention_days":0,"max_size":0,"max_unit":"TB"}`, 200)
	check("PUT", admin+"/settings", jwt, "", `{"enabled":true,"retention_days":365,"max_size":64,"max_unit":"MB"}`, 200)
	check("PUT", admin+"/settings", jwt, "", `{"enabled":true,"retention_days":8,"max_gb":20}`, 200)
	check("PUT", admin+"/settings", jwt, "", `{"enabled":false,"retention_days":7,"max_gb":10}`, 200)
	policy(`{"enabled":false,"transport":"receipt-v1"}`)
	check("POST", base+"/batches", auth, proof, diagnosticFixtureBody, 403)
	if w := check("POST", base+"/batches", auth, proof, ambiguousTime, 403); w.Body.String() != `{"code":"diagnostic_disabled","enabled":false}` {
		t.Fatal("the administrator-disabled policy must take priority over ambiguous timing")
	}
	check("PUT", admin+"/settings", jwt, "", `{"enabled":true,"retention_days":7,"max_gb":10}`, 200)
	policy(`{"enabled":true,"transport":"receipt-v1"}`)
	if w := check("POST", base+"/batches", auth, proof, ambiguousTime, 400); w.Body.String() != `{"code":"invalid_batch"}` {
		t.Fatal("the re-enabled policy must reject ambiguous timing without treating it as a replay")
	}
	if w := check("POST", base+"/batches", auth, proof, diagnosticFixtureBody, 200); w.Body.String() != first {
		t.Fatal("ambiguous timing or policy toggling changed the existing receipt")
	}
	small := check("PUT", admin+"/settings", jwt, "", `{"enabled":true,"retention_days":0,"max_size":1,"max_unit":"KB"}`, 409)
	if !strings.Contains(small.Body.String(), `"code":"diagnostic_capacity"`) {
		t.Fatal("tiny limit hid the protected receipt cost")
	}
	check("PUT", admin+"/settings", jwt, "", `{"enabled":true,"retention_days":0,"max_gb":0}`, 200)
	if w := check("POST", base+"/batches", auth, proof, diagnosticFixtureBody, 200); w.Body.String() != first {
		t.Fatal("quota pressure lost the idempotent proof")
	}
	nextDraft, err := s.SaveDraft(0, 0, entity.AgreementContent{Version: "fixture-rotation-2", Summary: "rotation", Body: "rotation is not approved T06 content"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Publish(nextDraft.ID, nextDraft.Revision); err != nil {
		t.Fatal(err)
	}
	policy(`{"enabled":false,"transport":"receipt-v1"}`)
	check("POST", base+"/batches", auth, proof, diagnosticFixtureBody, 403)
	var bound, bills int64
	if e := db.Model(&entity.AccountDeviceBinding{}).Count(&bound).Error; e != nil {
		t.Fatal(e)
	}
	if e := db.Model(&entity.BillingRecord{}).Count(&bills).Error; e != nil {
		t.Fatal(e)
	}
	if bound != 0 || bills != 0 {
		t.Fatalf("diagnostics mutated devices or billing: %d %d", bound, bills)
	}
	t.Logf("actual router dialect=%s: pre-consent/accepted/disabled/rotated, exact retry 1x, pages/export share 2 sorted rows; business bindings=0, bills=0", db.Dialector.Name())
}

func TestDiagnosticReceiptPreflightUsesOnlyScopedAgreementHeaders(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	r, _ := newHostAdmissionRouter(t)
	for _, item := range []struct {
		path    string
		allowed bool
	}{
		{"/api/extension-logs/receipt-policy", true}, {"/api/extension-logs/batches", true},
		{"/api/extension-logs", false}, {"/api/agreements/contacts", false},
	} {
		req := httptest.NewRequest("OPTIONS", "https://fixture.invalid"+item.path, nil)
		req.RemoteAddr = "127.0.0.1:4491"
		req.Header.Set("Origin", "chrome-extension://abcdefghijklmnopabcdefghijklmnop")
		req.Header.Set("Access-Control-Request-Headers", "Authorization, X-Agreement-Device")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != 204 || strings.Contains(w.Header().Get("Access-Control-Allow-Headers"), "X-Agreement-Device") != item.allowed {
			t.Errorf("preflight %s status=%d allowed=%q", item.path, w.Code, w.Header().Get("Access-Control-Allow-Headers"))
		}
	}
}

func TestDiagnosticUnifiedRoutesPageAndExportSameSnapshot(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	r, db := newHostAdmissionRouter(t)
	const actor int32 = 958
	const owned = "diagnostic-synthetic-mixed-admin"
	if err := db.Create(&entity.User{ID: actor, Username: "diagnostic-owned-mixed", Role: "admin", Status: "enabled", Password: owned}).Error; err != nil {
		t.Fatal(err)
	}
	auth := util.GenerateJwtForUser(actor, owned)
	signWebUIForTest(t, r, actor, auth)
	src := extensionlogs.New("logs")
	meta := extensionlogs.Session{Mode: "extension", Version: "1.2.3", DeviceID: "mixed-owned-device",
		LaunchID: "11111111-1111-4111-8111-111111111111"}
	if _, err := src.Start(actor, meta); err != nil {
		t.Fatal(err)
	}
	if err := src.Append(actor, extensionlogs.Batch{Session: meta, Entries: []extensionlogs.Entry{
		{Time: time.Date(2026, 1, 1, 16, 0, 0, 0, time.UTC), Level: "info", Event: "settings.saved"},
		{Time: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC), Level: "info", Event: "extension.ready"},
	}}); err != nil {
		t.Fatal(err)
	}
	b := extensionlogs.ReceiptBatch{BatchID: "22222222-2222-4222-8222-222222222222", Entries: []extensionlogs.ReceiptEvent{
		{EventID: "33333333-3333-4333-8333-333333333333", EventSeq: 1, Time: "2026-01-01T14:00:00.000Z", Event: "sync.success", Level: "info"},
	}}
	if _, err := src.AppendReceipt(context.Background(), actor, meta, b); err != nil {
		t.Fatal(err)
	}
	const path = "/api/admin/extension-logs/receipts"
	w := diagnosticFixtureRequest(r, "GET", path+"?limit=2", auth, "", "")
	var first extensionlogs.UnifiedDiagnosticPage
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &first) != nil || len(first.Entries) != 2 ||
		first.Entries[0].Event != "extension.ready" || first.Entries[1].Event != "sync.success" ||
		first.Next == "" || first.Snapshot == "" {
		t.Fatalf("invalid mixed result: %d %s", w.Code, w.Body)
	}
	w = diagnosticFixtureRequest(r, "GET", path+"?limit=2&cursor="+first.Next, auth, "", "")
	var second extensionlogs.UnifiedDiagnosticPage
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &second) != nil || len(second.Entries) != 1 ||
		second.Entries[0].Event != "settings.saved" || second.Next != "" {
		t.Fatalf("invalid continuation: %d %s", w.Code, w.Body)
	}
	w = diagnosticFixtureRequest(r, "GET", path+"/export?snapshot="+first.Snapshot, auth, "", "")
	got := strings.Split(strings.TrimSpace(w.Body.String()), "\n")
	if w.Code != 200 || len(got) != 3 {
		t.Fatalf("invalid download: %d %d", w.Code, len(got))
	}
	for i, want := range append(first.Entries, second.Entries...) {
		var row extensionlogs.DiagnosticReceiptRow
		if e := json.Unmarshal([]byte(got[i]), &row); e != nil || row.Event != want.Event || row.Seq != want.Seq || row.DeviceID != want.DeviceID {
			t.Fatal("download diverged from page")
		}
	}
	t.Logf("actual mixed router dialect=%s: 3 events; pages 2+1 and signed-snapshot export match", db.Dialector.Name())
}

func TestAdminDiagnosticListRecoversReadableRowsWithoutHidingDamage(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	r, db := newHostAdmissionRouter(t)
	admin := entity.User{ID: 451, Username: "diagnostic-operator", Role: "admin", Status: "enabled", Password: "fixture-only"}
	if err := db.Create(&admin).Error; err != nil {
		t.Fatal(err)
	}
	token := util.GenerateJwtForUser(admin.ID, admin.Password)
	signWebUIForTest(t, r, admin.ID, token)
	const route = "/api/admin/extension-logs/receipts"
	const dir = "logs/client/.diagnostic-receipts"
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	journal, err := sql.Open("sqlite", dir+"/journal.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = journal.Exec("VACUUM"); err != nil {
		t.Fatal(err)
	}
	if err = journal.Close(); err != nil {
		t.Fatal(err)
	}
	get := func(url string) *httptest.ResponseRecorder {
		return diagnosticFixtureRequest(r, "GET", url, token, "", "")
	}
	if err := os.Chmod("logs", 0777); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"?limit=50", "/export"} {
		w := get(route + suffix)
		if w.Code != 503 || w.Header().Get("Cache-Control") != "no-store" ||
			w.Body.String() != `{"code":"diagnostic_unavailable","reason":"root_permissions"}` {
			t.Fatalf("shared log root: %d %s", w.Code, w.Body)
		}
	}
	if err := os.Chmod("logs", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir+"/journal.sqlite", 0644); err != nil {
		t.Fatal(err)
	}
	if w := get(route + "?limit=50"); w.Code != 503 || !strings.Contains(w.Body.String(), `"reason":"storage"`) {
		t.Fatalf("unprotected file: %d %s", w.Code, w.Body)
	}
	if err := os.Chmod(dir+"/journal.sqlite", 0600); err != nil {
		t.Fatal(err)
	}
	if w := get(route + "?limit=50"); w.Code != 200 || !strings.Contains(w.Body.String(), `"entries":[]`) {
		t.Fatalf("empty header: %d %s", w.Code, w.Body)
	}
	store := extensionlogs.New("logs")
	meta := extensionlogs.Session{Mode: "extension", Version: "1.0", DeviceID: "local", LaunchID: "11111111-1111-4111-8111-111111111111"}
	if _, err := store.Start(admin.ID, meta); err != nil {
		t.Fatal(err)
	}
	if err := store.Append(admin.ID, extensionlogs.Batch{Session: meta, Entries: []extensionlogs.Entry{{Time: time.Now(), Event: "sync.success", Level: "info"}}}); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob("logs/client/Browser_extensions/*.jsonl")
	if err != nil || len(files) != 1 {
		t.Fatalf("fixture files: %d %v", len(files), err)
	}
	raw, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(files[0], append(raw, []byte("private-malformed-row")...), 0600); err != nil {
		t.Fatal(err)
	}
	if w := get(route + "?limit=50"); w.Code != 200 || !strings.Contains(w.Body.String(), "sync.success") || !strings.Contains(w.Body.String(), `"incomplete":true`) || strings.Contains(w.Body.String(), "private-malformed") {
		t.Fatalf("admin list: %d %s", w.Code, w.Body)
	}
	if w := get(route + "/export"); w.Code != 503 {
		t.Fatalf("exported partial data: %d", w.Code)
	}
}
