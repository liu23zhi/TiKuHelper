package api

import (
	"encoding/json"
	"errors"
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
	"github.com/itihey/tikuAdapter/internal/testfixture"
	"gorm.io/gorm"
)

func newScriptReadyLease(t *testing.T, db *gorm.DB, ownerID int32, peer string, notice entity.AgreementContent) (service.ScriptRunSessionGrant, string) {
	t.Helper()
	return newScriptReadyLeaseAt(t, db, ownerID, peer, "fixture.invalid", notice)
}
func newScriptReadyLeaseAt(t *testing.T, db *gorm.DB, ownerID int32, peer, host string, notice entity.AgreementContent) (service.ScriptRunSessionGrant, string) {
	t.Helper()
	seedHostAccount(t, db, ownerID, fmt.Sprintf("tk_synthetic_script_owner_%d", ownerID), 4)
	if err := db.Model(&entity.User{}).Where("id = ?", ownerID).Update("balance", 100).Error; err != nil {
		t.Fatal(err)
	}
	owner := entity.User{ID: ownerID}
	version, err := service.UploadScriptVersionWithDB(db, entity.User{ID: 1, Role: "admin"}, "6.3.0", "fixture.exe", []byte("MZfixture"), true)
	if err != nil {
		t.Fatal(err)
	}
	// Model the site's publication before any script or device has signed.
	release := requireBuiltInAgreementRelease(t, db, service.ClientKindExamClient)
	if notice.Body != release.Body {
		publishHistoricalNotice(t, db, notice)
	}
	script, err := service.CreateUserScriptWithDB(db, owner, service.CreateUserScriptInput{
		Agreement: &service.ScriptAgreementAcceptance{Accepted: true, Version: notice.Version, ContentHash: service.AgreementContentHash(notice.Body)},
		Name:      "script ready fixture", VersionID: version.ID, SkipOwnerBindingCheck: true,
		LauncherOrigin: &service.ScriptLauncherOrigin{Host: host, HTTPS: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	exchange, err := service.IssueScriptExchangeTokenWithDB(db, owner, script.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	activation, err := service.ExchangeScriptTokenWithDB(db, exchange.ShortCode, exchange.Token)
	if err != nil || activation.LaunchOrigin != "https://"+host {
		t.Fatalf("wrong fixture origin: %v", err)
	}
	identity := strings.Repeat("71", 32)
	lease, err := service.ActivateLeasedScriptRunSessionWithDB(db, script.ShortCode, activation.ActivationToken, identity, peer, 5)
	if err != nil {
		t.Fatal(err)
	}
	return lease, identity
}

const (
	readyPath        = "/api/extension-logs/script-ready"
	readyHash        = service.ExamAgreementHash
	readyBody        = `{"version":"6.3.0","content_hash":"` + readyHash + `"}`
	readyOwner int32 = 2136
)

type scriptReadyFixture struct {
	router   *gin.Engine
	db       *gorm.DB
	lease    service.ScriptRunSessionGrant
	identity string
	session  entity.ScriptRunSession
}

func scriptReadyRouter(t *testing.T, gateway bool) scriptReadyFixture {
	t.Helper()
	return scriptReadyRouterWithNotice(t, gateway, service.AgreementTemplate(service.ClientKindExamClient))
}

func scriptReadyRouterWithNotice(t *testing.T, gateway bool, notice entity.AgreementContent) scriptReadyFixture {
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
	if err := service.ConfigureSiteHosts([]string{"fixture.invalid", "other.fixture.invalid"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.ConfigureSiteHosts(nil) })
	gin.SetMode(gin.TestMode)
	db := mgr.GetDB()
	var proxies []string
	if gateway {
		proxies = []string{"127.0.0.1"}
	}
	router := gin.New()
	router.Use(controller.ScriptProxyHTTPS(proxies), controller.ScriptHostBoundaryWithGateway(db, gateway, ""), controller.AgreementSourcePolicy(proxies, gateway))
	SetAPIRouter(router)
	lease, id := newScriptReadyLease(t, db, readyOwner, "127.0.0.1", notice)
	f := scriptReadyFixture{router: router, db: db, lease: lease, identity: id}
	if err := db.Where("script_id = ?", lease.ScriptID).Take(&f.session).Error; err != nil {
		t.Fatal(err)
	}
	return f
}

func (f scriptReadyFixture) request(method, body string) *http.Request {
	req := httptest.NewRequest(method, "https://fixture.invalid"+readyPath, strings.NewReader(body))
	req.RemoteAddr = "127.0.0.1:3440"
	req.Header.Set("Authorization", "Bearer "+f.lease.Token)
	req.Header.Set("X-Script-Identity", f.identity)
	if method == "POST" {
		req.Header.Set("Content-Type", "application/json")
	}
	return req
}

func (f scriptReadyFixture) call(t *testing.T, req *http.Request, want int) string {
	t.Helper()
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, req)
	if w.Code != want || w.Header().Get("Cache-Control") != "no-store" || (want == 204 && w.Body.Len() != 0) {
		t.Fatalf("unexpected %s response: got %d, cache=%q, size=%d want %d", req.Method, w.Code, w.Header().Get("Cache-Control"), w.Body.Len(), want)
	}
	return w.Body.String()
}

func (f scriptReadyFixture) noJournal(t *testing.T) {
	t.Helper()
	if _, err := os.Stat("logs/client/.diagnostic-receipts"); !os.IsNotExist(err) {
		t.Fatalf("unauthorized request created a receipt journal: %v", err)
	}
}

func TestScriptReadyRecordsOneVerifiedEvent(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	f := scriptReadyRouter(t, false)
	var ledgerBefore, ledgerAfter []entity.BillingRecord
	if err := f.db.Order("id").Find(&ledgerBefore).Error; err != nil {
		t.Fatal(err)
	}
	if body := f.call(t, f.request("GET", ""), 200); body != `{"enabled":true,"content_hash":"`+readyHash+`"}` {
		t.Fatal("policy must only return the approved digest and enabled flag")
	}
	f.noJournal(t)
	// Concurrent deliveries and a later retry after a lost response have the
	// same scope, batch and event. A conflicting replay cannot alter the row.
	codes := make(chan int, 5)
	for range cap(codes) {
		go func() {
			w := httptest.NewRecorder()
			f.router.ServeHTTP(w, f.request("POST", readyBody))
			codes <- w.Code
		}()
	}
	for range cap(codes) {
		if code := <-codes; code != 204 {
			t.Fatalf("concurrent retry returned %d", code)
		}
	}
	f.call(t, f.request("POST", readyBody), 204)
	f.call(t, f.request("POST", strings.Replace(readyBody, "6.3.0", "6.3.1", 1)), 409)
	rows, _, err := extensionlogs.Default.ReadReceipts(t.Context(), extensionlogs.Filter{Mode: extensionlogs.ModeExam, UserID: readyOwner}, 10, "")
	if err != nil || len(rows) != 1 {
		t.Fatalf("expected one durable event, rows=%d err=%v", len(rows), err)
	}
	row := rows[0]
	if row.Time != f.session.ActivatedAt.UTC().Format("2006-01-02T15:04:05.000Z") || row.Event != "sync.success" || row.Level != "info" ||
		row.Version != "6.3.0" || row.UserID != readyOwner || row.Mode != extensionlogs.ModeExam || row.BrowserID != "" || row.DeviceID == "" ||
		row.LaunchID == "" || row.Count != nil || row.DurationMS != nil {
		t.Fatal("unexpected event metadata")
	}
	raw, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{f.identity, f.lease.Token, f.session.TokenHash, f.session.IdentityHash, "script_id", "scriptId", "content_hash"} {
		if strings.Contains(string(raw), s) {
			t.Fatal("diagnostics exposed a credential or internal field")
		}
	}
	var after entity.ScriptRunSession
	if err := f.db.First(&after, f.session.ID).Error; err != nil || !reflect.DeepEqual(after, f.session) {
		t.Fatal("readiness changed lease state")
	}
	if err := f.db.Order("id").Find(&ledgerAfter).Error; err != nil || !reflect.DeepEqual(ledgerBefore, ledgerAfter) {
		t.Fatal("readiness changed the existing billing ledger")
	}
	for _, row := range []any{&entity.AgreementConsent{}, &entity.AgreementDevice{}, &entity.AgreementDecision{}, &entity.AccountDeviceBinding{}} {
		var n int64
		if err := f.db.Model(row).Count(&n).Error; err != nil || n != 0 {
			t.Fatalf("unexpected side effect on %T: n=%d err=%v", row, n, err)
		}
	}
	var script entity.UserScript
	if err := f.db.First(&script, f.lease.ScriptID).Error; err != nil {
		t.Fatal(err)
	}
	if err := service.EndScriptRunSessionWithDB(f.db, script.ShortCode, "Bearer "+f.lease.Token, f.identity, "127.0.0.1", "fixture.invalid"); err != nil {
		t.Fatal(err)
	}
	// A durable receipt is not permission to acknowledge a revoked session.
	f.call(t, f.request("GET", ""), 401)
	f.call(t, f.request("POST", readyBody), 401)
}

func TestScriptReadyRefusesOtherCredentialsAndAmbiguousPackets(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	f := scriptReadyRouter(t, false)
	for _, tc := range []struct {
		name   string
		status int
		mutate func(*http.Request)
	}{
		{"foreign host", 404, func(r *http.Request) { r.Host = "foreign.invalid" }},
		{"different platform origin", 401, func(r *http.Request) { r.Host = "other.fixture.invalid" }},
		{"plain HTTP", 403, func(r *http.Request) { r.TLS = nil; r.Header.Set("X-Forwarded-Proto", "https") }},
		{"bad peer", 401, func(r *http.Request) { r.RemoteAddr = "not-a-peer" }},
		{"wrong zone", 401, func(r *http.Request) { r.RemoteAddr = "192.0.2.71:1870"; r.Header.Set("X-Forwarded-For", "127.0.0.1") }},
		{"no identity", 401, func(r *http.Request) { r.Header.Del("X-Script-Identity") }},
		{"wrong identity", 401, func(r *http.Request) { r.Header.Set("X-Script-Identity", strings.Repeat("72", 32)) }},
		{"duplicate identity", 401, func(r *http.Request) { r.Header.Add("X-Script-Identity", f.identity) }},
		{"account", 401, func(r *http.Request) {
			r.Header.Set("Authorization", fmt.Sprintf("Bearer tk_synthetic_script_owner_%d", readyOwner))
		}},
		{"different scheme", 401, func(r *http.Request) { r.Header.Set("Authorization", "Basic "+f.lease.Token) }},
		{"duplicate bearer", 401, func(r *http.Request) { r.Header.Add("Authorization", "Bearer "+f.lease.Token) }},
		{"mixed proof", 401, func(r *http.Request) { r.Header.Set("X-Agreement-Device", "agd_fixture") }},
		{"query", 400, func(r *http.Request) { r.URL.RawQuery = "debug=true" }},
		{"browser", 403, func(r *http.Request) { r.Header.Set("Origin", "https://other.invalid") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, method := range []string{"GET", "POST"} {
				body := ""
				if method == "POST" {
					body = readyBody
				}
				r := f.request(method, body)
				tc.mutate(r)
				f.call(t, r, tc.status)
			}
		})
	}
	f.call(t, f.request("GET", "{}"), 400)
	for _, body := range []string{
		"{}", readyBody + "{}", readyBody[:len(readyBody)-1] + `,"device_id":"untrusted"}`,
		readyBody[:len(readyBody)-1] + `,"version":"6.3.0"}`, readyBody[:len(readyBody)-1] + `,"content_hash":"` + readyHash + `"}`,
		strings.Replace(readyBody, "version", "Version", 1), strings.Replace(readyBody, `"6.3.0"`, "null", 1),
		strings.Replace(readyBody, `"6.3.0"`, "123", 1),
	} {
		f.call(t, f.request("POST", body), 400)
	}
	for _, version := range []string{"6.3", "6.3.0.1", "dev", "6.3.0-rc1", "text", "1234567.3.0", "6.3.0 "} {
		f.call(t, f.request("POST", strings.Replace(readyBody, "6.3.0", version, 1)), 400)
	}
	f.call(t, f.request("POST", strings.Repeat(" ", 513)+readyBody), 413)
	r := f.request("POST", readyBody)
	r.Header.Set("Content-Type", "text/plain")
	f.call(t, r, 400)
	f.call(t, f.request("POST", strings.Replace(readyBody, readyHash, service.AgreementContentHash(testfixture.OptionalWindowsNotice().Body), 1)), 403)
	f.noJournal(t)
}

func TestScriptReadyRechecksLeaseAgreementAndPolicyBeforeAppend(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	f := scriptReadyRouter(t, false)
	release := requireBuiltInAgreementRelease(t, f.db, service.ClientKindExamClient)
	f.call(t, f.request("GET", ""), 200)
	for _, tc := range []struct {
		model        any
		id           any
		column       string
		bad, restore any
		status       int
	}{
		{&entity.UserScript{}, f.lease.ScriptID, "agreement_release_id", nil, release.ID, 403},
		{&entity.UserScript{}, f.lease.ScriptID, "agreement_release_id", release.ID + 1, release.ID, 403},
		{&entity.AgreementRelease{}, release.ID, "body", testfixture.OptionalWindowsNotice().Body, release.Body, 403},
		{&entity.AgreementRelease{}, release.ID, "summary", "different", release.Summary, 403},
		{&entity.UserScript{}, f.lease.ScriptID, "enabled", false, true, 401},
		{&entity.User{}, readyOwner, "status", "disabled", "enabled", 401},
		{&entity.AccessToken{}, f.lease.AccessTokenID, "status", "disabled", "enabled", 401},
		{&entity.ScriptRunSession{}, f.session.ID, "lease_slot", nil, f.lease.ScriptID, 401},
		{&entity.ScriptRunSession{}, f.session.ID, "source_zone_hash", "", f.session.SourceZoneHash, 401},
		{&entity.ScriptRunSession{}, f.session.ID, "end_origin_hash", "", f.session.EndOriginHash, 401},
		{&entity.ScriptRunSession{}, f.session.ID, "expires_at", time.Now().Add(-time.Hour), f.session.ExpiresAt, 401},
		{&entity.ScriptRunSession{}, f.session.ID, "last_heartbeat_at", time.Now().Add(-time.Hour), f.session.LastHeartbeatAt, 401},
		{&entity.ScriptRunSession{}, f.session.ID, "revoked_at", time.Now(), nil, 401},
	} {
		t.Run(tc.column, func(t *testing.T) {
			set := func(value any) {
				t.Helper()
				if result := f.db.Model(tc.model).Where("id = ?", tc.id).UpdateColumn(tc.column, value); result.Error != nil || result.RowsAffected != 1 {
					t.Fatalf("fixture update %s failed: %v", tc.column, result.Error)
				}
			}
			set(tc.bad)
			defer set(tc.restore)
			f.call(t, f.request("POST", readyBody), tc.status)
			f.noJournal(t)
		})
	}
	p, err := extensionlogs.Default.Policy()
	if err != nil {
		t.Fatal(err)
	}
	p.Enabled = false
	if err := extensionlogs.Default.SetPolicy(p); err != nil {
		t.Fatal(err)
	}
	if body := f.call(t, f.request("GET", ""), 200); body != `{"enabled":false}` {
		t.Fatal("policy switch ignored")
	}
	f.call(t, f.request("POST", readyBody), 403)
	f.noJournal(t)
	p.Enabled = true
	if err := extensionlogs.Default.SetPolicy(p); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll("logs/client", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("logs/client/.diagnostic-receipts", []byte("blocked path"), 0600); err != nil {
		t.Fatal(err)
	}
	f.call(t, f.request("POST", readyBody), 503)
}

func TestScriptReadyGatewayRequiresTrustedSingleSource(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	f := scriptReadyRouter(t, true)
	request := func() *http.Request {
		r := f.request("POST", readyBody)
		r.TLS = nil
		r.Header.Set("X-Forwarded-Proto", "https")
		r.Header.Set("X-Forwarded-For", "127.0.0.1")
		r.Header.Set("Forwarded", "by=_tiku_agreement_gateway")
		return r
	}
	for _, field := range []string{"Forwarded", "X-Forwarded-For"} {
		r := request()
		r.Header.Del(field)
		f.call(t, r, 401)
		r = request()
		r.Header.Add(field, r.Header.Get(field))
		f.call(t, r, 401)
	}
	r := request()
	r.Header.Set("X-Forwarded-For", "127.0.0.1, 192.0.2.1")
	f.call(t, r, 401)
	r = request()
	r.Header.Add("X-Forwarded-Proto", "http")
	f.call(t, r, 403)
	f.noJournal(t)
	f.call(t, request(), 204)
}

func TestScriptReadyNewNoticeDoesNotGrantDeviceExamUploads(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	f := scriptReadyRouter(t, false)
	store := service.AgreementStore{DB: f.db, Scope: service.ClientKindExamClient}
	device, secret, err := store.Enroll()
	if err != nil {
		t.Fatal(err)
	}
	cred := service.AgreementCredentials{Secret: secret, Authorization: "Bearer " + f.lease.Token, Identity: f.identity, IP: "127.0.0.1"}
	if _, err = store.DecisionStatus(cred); !errors.Is(err, service.ErrAgreementProof) {
		t.Fatal("script consent cannot be treated as a device agreement", err)
	}
	var epoch int64
	if _, err = store.ApplyDecision(cred, service.AgreementDecisionInput{
		Version: service.ImageAgreementVersion, ContentHash: readyHash, Epoch: &epoch, Action: "accept", RequestID: "64ef81d0-bda3-4208-bd95-295886c0f819",
	}); !errors.Is(err, service.ErrAgreementProof) {
		t.Fatal("device cannot sign the current exam agreement", err)
	}
	deviceCall := func(method, path, body string, want int) string {
		req := f.request(method, body)
		req.URL.Path = "/api/extension-logs/" + path
		if method == "GET" {
			req.URL.RawQuery = "mode=native_exam"
		}
		req.Header.Set("X-Agreement-Device", secret)
		return f.call(t, req, want)
	}
	if body := deviceCall("GET", "receipt-policy", "", 200); body != `{"enabled":false,"transport":"receipt-v1"}` {
		t.Fatal("ordinary device consent granted exam policy")
	}
	batch := strings.NewReplacer(`"extension"`, `"native_exam"`, "owned-diagnostic-device", device.ID).Replace(diagnosticFixtureBody)
	deviceCall("POST", "batches", batch, 403)
	f.noJournal(t)
	f.call(t, f.request("POST", readyBody), 204)
}

func TestScriptReadyPreservesExistingAutomaticWindowsRelease(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	previous := testfixture.AutomaticWindowsNotice()
	f := scriptReadyRouterWithNotice(t, false, previous)
	hash := service.AgreementContentHash(previous.Body)
	if hash == readyHash || f.call(t, f.request("GET", ""), 200) != `{"enabled":true,"content_hash":"`+hash+`"}` {
		t.Fatal("a signed script must retain its own publication's digest")
	}
	f.call(t, f.request("POST", readyBody), 403)
	f.noJournal(t)
	f.call(t, f.request("POST", strings.Replace(readyBody, readyHash, hash, 1)), 204)
}

func TestScriptReadyPublicationBetweenCheckAndWrite(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	f := scriptReadyRouter(t, false)
	f.call(t, f.request("GET", ""), 200)
	store := service.AgreementStore{DB: f.db, Scope: service.ClientKindExamClient}
	draft, err := store.SaveDraft(0, 0, entity.AgreementContent{Version: "updated-fixture", Summary: "新协议", Body: "更新测试正文"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Publish(draft.ID, draft.Revision); err != nil {
		t.Fatal(err)
	}
	if body := f.call(t, f.request("GET", ""), 200); body != `{"enabled":false}` {
		t.Fatal("previous release remained active")
	}
	f.call(t, f.request("POST", readyBody), 403)
	f.noJournal(t)
}
