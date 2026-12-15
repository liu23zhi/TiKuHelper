package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/controller"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/internal/testfixture"
	"github.com/itihey/tikuAdapter/pkg/util"
)

func TestAgreementRecordsReportWebAcceptances(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	_, db := newHostAdmissionRouter(t)
	router := gin.New()
	if err := router.SetTrustedProxies(nil); err != nil {
		t.Fatal(err)
	}
	router.Use(controller.ScriptHostBoundary(db), controller.AgreementSourcePolicy(nil, false))
	SetAPIRouter(router)

	const site = "https://web-records.fixture.invalid"
	const recordsPath = "/api/admin/agreements/records"
	const pendingDevice = "pending-device-fixture"
	const ownerID, adminID int32 = 751, 752
	auth := func(id int32, role string) *http.Cookie {
		t.Helper()
		u := entity.User{ID: id, Username: "web-records-" + role, Status: "enabled", Role: role, Password: "fixture-credential-hash"}
		if err := db.Create(&u).Error; err != nil {
			t.Fatal(err)
		}
		return &http.Cookie{Name: "tiku_token", Value: util.GenerateJwtForUser(id, u.Password)}
	}
	owner, admin := auth(ownerID, "user"), auth(adminID, "admin")
	do := func(method, path, body string, want int, cookie *http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, site+path, strings.NewReader(body))
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		if method == http.MethodPost {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", site)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s returned %d, want %d: %s", method, path, w.Code, want, w.Body)
		}
		return w
	}
	var browserDigest, cookieValue string
	listScope := func(scope, query string) []service.AgreementRecord {
		t.Helper()
		w := do(http.MethodGet, recordsPath+"?scope="+scope+"&"+query, "", http.StatusOK, admin)
		var rows []service.AgreementRecord
		if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || rows == nil {
			t.Fatalf("invalid rows: %s (%v)", w.Body, err)
		}
		if browserDigest != "" && (strings.Contains(w.Body.String(), browserDigest) || strings.Contains(w.Body.String(), cookieValue)) {
			t.Fatal("exposed browser receipt identifier")
		}
		return rows
	}
	list := func(query string) []service.AgreementRecord {
		t.Helper()
		return listScope(service.AgreementWebUI, query)
	}
	store := service.AgreementStore{DB: db, Scope: service.AgreementWebUI}
	const firstPage = "limit=26&offset=0"
	signWebUIForTest(t, router, adminID, admin.Value)
	if rows := list(firstPage); len(rows) != 1 || rows[0].UserID == nil || *rows[0].UserID != adminID {
		t.Fatal("the only receipt on a fresh site should be the administrator's explicit acceptance")
	}
	publish := func(version string) entity.AgreementRelease {
		t.Helper()
		draft, err := store.SaveDraft(0, 0, entity.AgreementContent{Version: version, Summary: "fixture", Body: "fixture body " + version})
		if err != nil {
			t.Fatal(err)
		}
		release, err := store.Publish(draft.ID, draft.Revision)
		if err != nil {
			t.Fatal(err)
		}
		return release
	}
	one := publish("web-records-1")
	signWebUIForTest(t, router, adminID, admin.Value)
	deviceOwner := ownerID
	if err := db.Create(&entity.AgreementDevice{ID: pendingDevice, SecretHash: pendingDevice, ClientKind: "extension", UserID: &deviceOwner}).Error; err != nil {
		t.Fatal(err)
	}
	do(http.MethodGet, recordsPath, "", http.StatusForbidden, owner)
	do(http.MethodGet, controller.WebAgreementAccountPath, "", http.StatusOK, owner)
	if rows := list("userId=751"); len(rows) != 0 {
		t.Fatalf("viewing the agreement is not acceptance: %+v", rows)
	}
	if rows := listScope(service.ClientKindExtension, ""); len(rows) != 1 || rows[0].DeviceID != pendingDevice || rows[0].Accepted {
		t.Fatalf("pending devices remain separate: %+v", rows)
	}

	readAcceptedAt := func(w *httptest.ResponseRecorder) time.Time {
		t.Helper()
		var response struct {
			AcceptedAt time.Time `json:"acceptedAt"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || response.AcceptedAt.IsZero() {
			t.Fatalf("missing acceptance timestamp in %s", w.Body)
		}
		return response.AcceptedAt
	}
	hash := service.AgreementContentHash(one.Body)
	adminAt := readAcceptedAt(do(http.MethodGet, controller.WebAgreementAccountPath, "", http.StatusOK, admin))
	browser := do(http.MethodPost, controller.WebAgreementBrowserPath,
		fmt.Sprintf(`{"version":%q,"content_hash":%q}`, one.Version, hash), http.StatusOK, nil)
	browserAt := readAcceptedAt(browser)
	browserCookie := browser.Result().Cookies()[0]
	cookieValue = browserCookie.Value
	browserDigest, _ = util.WebAgreementBrowserProof(cookieValue, time.Now().UTC())
	if browserDigest == "" {
		t.Fatal("no browser receipt proof in fixture")
	}
	accountPost := fmt.Sprintf(`{"version":%q,"content_hash":%q,"userId":%d}`, one.Version, hash, ownerID)
	accountAt := readAcceptedAt(do(http.MethodPost, controller.WebAgreementAccountPath, accountPost, http.StatusOK, owner))
	do(http.MethodPost, controller.WebAgreementAccountPath, accountPost, http.StatusOK, owner)
	do(http.MethodGet, recordsPath+"?scope=webui", "", http.StatusForbidden, owner)

	for _, tc := range []struct {
		query string
		kinds []string
	}{
		{"", []string{"web_account", "web_browser", "web_account"}},
		{"limit=1", []string{"web_account"}},
		{"limit=1&offset=1", []string{"web_browser"}},
		{"limit=1&offset=2", []string{"web_account"}},
		{"clientKind=web_account", []string{"web_account", "web_account"}},
		{"clientKind=web_browser", []string{"web_browser"}},
		{"clientKind=extension", nil},
		{"userId=751", []string{"web_account"}},
		{"accepted=false", nil},
		{"accepted=true", []string{"web_account", "web_browser", "web_account"}},
		{"deviceId=" + pendingDevice, nil},
		{"accepted_from=" + url.QueryEscape(browserAt.Format(time.RFC3339Nano)), []string{"web_account", "web_browser"}},
		{"accepted_to=" + url.QueryEscape(browserAt.Format(time.RFC3339Nano)), []string{"web_account"}},
		{"userId=unbound", nil},
		{"ip=192.0.2.53", nil},
	} {
		rows := list(tc.query)
		if len(rows) != len(tc.kinds) {
			t.Fatalf("%q returned %+v; want %v", tc.query, rows, tc.kinds)
		}
		for i, row := range rows {
			if row.Version != one.Version || row.ClientKind != tc.kinds[i] {
				t.Fatalf("%q returned %+v; want %v", tc.query, rows, tc.kinds)
			}
			var wantAt time.Time
			switch row.ClientKind {
			case "web_account":
				wantAt = accountAt
				if row.UserID != nil && *row.UserID == adminID {
					wantAt = adminAt
				} else if row.UserID == nil || *row.UserID != ownerID {
					t.Fatalf("lost recorded account identity: %+v", row)
				}
			case "web_browser":
				wantAt = browserAt
				if row.UserID != nil {
					t.Fatalf("browser receipt must remain anonymous: %+v", row)
				}
			default:
				t.Fatalf("a device leaked into WebUI records: %+v", row)
			}
			if row.DeviceID != "" || row.IP != nil || !row.Accepted || row.DecisionState != "accepted" ||
				row.AcceptedAt == nil || !row.AcceptedAt.Equal(wantAt) || row.WithdrawnAt != nil {
				t.Fatalf("web receipt mismatches explicit acceptance: %+v", row)
			}
		}
	}
	for _, q := range []string{"clientKind=extension", "userId=751", "accepted=false", "deviceId=" + pendingDevice} {
		if rows := listScope(service.ClientKindExtension, q); len(rows) != 1 || rows[0].DeviceID != pendingDevice || rows[0].Accepted {
			t.Fatalf("extension filter %q lost the pending device: %+v", q, rows)
		}
	}

	two := publish("web-records-2")
	signWebUIForTest(t, router, adminID, admin.Value)
	if rows := list(""); len(rows) != 1 || rows[0].Version != two.Version || rows[0].UserID == nil || *rows[0].UserID != adminID {
		t.Fatalf("current query carried over a Web decision from an older version: %+v", rows)
	}
	if rows := list("version=" + one.Version); len(rows) != 3 {
		t.Fatalf("historical version lost its separate acceptances: %+v", rows)
	}
	if err := db.Model(&entity.AgreementWebConsent{}).Where("release_id = ? AND user_id IS NULL", one.ID).
		Update("expires_at", time.Now().UTC().Add(-time.Second)).Error; err != nil {
		t.Fatal(err)
	}
	if rows := list("version=" + one.Version); len(rows) != 2 || rows[0].ClientKind != "web_account" {
		t.Fatalf("expired browser receipt must not appear before scheduled cleanup: %+v", rows)
	}

	// View Web receipts and device decisions separately even with a broken
	// client diagnostic directory, including a NULL pending timestamp.
	t.Chdir(t.TempDir())
	if err := os.Mkdir("logs", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod("logs", 0777); err != nil {
		t.Fatal(err)
	}
	hash = service.AgreementContentHash(two.Body)
	accountPost = fmt.Sprintf(`{"version":%q,"content_hash":%q,"userId":%d}`, two.Version, hash, ownerID)
	accountAt = readAcceptedAt(do(http.MethodPost, controller.WebAgreementAccountPath, accountPost, http.StatusOK, owner))
	extension := service.AgreementStore{DB: db, Scope: service.ClientKindExtension}
	current := requireBuiltInAgreementRelease(t, db, service.ClientKindExtension)
	device, proof, err := extension.Enroll()
	if err != nil {
		t.Fatal(err)
	}
	credentials := service.AgreementCredentials{Secret: proof, IP: "2001:db8::22"}
	var acceptedAt time.Time
	for i, action := range []string{"accept", "withdraw", "accept"} {
		epoch := int64(i)
		decision, err := extension.ApplyDecision(credentials, service.AgreementDecisionInput{
			Version: current.Version, ContentHash: service.AgreementContentHash(current.Body), Epoch: &epoch, Action: action,
			RequestID: fmt.Sprintf("c77ffeed-186d-4a99-b15f-7365da58c90%d", i),
		})
		if err != nil || decision.DecidedAt == nil {
			t.Fatalf("device decision %q: %v", action, err)
		}
		if i == 0 {
			acceptedAt = *decision.DecidedAt
		}
		webRows := list(firstPage)
		if len(webRows) != 2 || webRows[0].ClientKind != "web_account" || webRows[0].AcceptedAt == nil || !webRows[0].AcceptedAt.Equal(accountAt) {
			t.Fatal("default page did not include the web login receipt")
		}
		rows := listScope(service.ClientKindExtension, firstPage)
		if len(rows) != 2 {
			t.Fatalf("expected exactly two extension devices, got %d", len(rows))
		}
		byID := make(map[string]service.AgreementRecord)
		for _, row := range rows {
			byID[row.DeviceID] = row
		}
		got, pending := byID[device.ID], byID[pendingDevice]
		if pending.DecisionState != "pending" || pending.AcceptedAt != nil || pending.WithdrawnAt != nil || pending.IP != nil ||
			got.AcceptedAt == nil || !got.AcceptedAt.Equal(acceptedAt) || got.IP == nil || *got.IP != credentials.IP || got.UserID != nil {
			t.Fatal("pending and anonymous device receipts were mixed")
		}
		if action == "withdraw" {
			if got.Accepted || got.DecisionState != "withdrawn" || got.WithdrawnAt == nil || !got.WithdrawnAt.Equal(*decision.DecidedAt) {
				t.Fatal("lost device withdrawal")
			}
		} else if !got.Accepted || got.DecisionState != "accepted" || got.WithdrawnAt != nil {
			t.Fatal("wrong effective device acceptance")
		}
	}
}

func TestLegacyWebAndDeviceRecordsStayReadableButCannotAuthorizeCurrentWebUI(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	router, db := newHostAdmissionRouter(t)
	old := publishHistoricalNotice(t, db, testfixture.OptionalWindowsNotice())
	admin := entity.User{ID: 814, Username: "legacy-web-admin", Status: "enabled", Role: "admin", Password: "synthetic"}
	if err := db.Create(&admin).Error; err != nil {
		t.Fatal(err)
	}
	token := util.GenerateJwtForUser(admin.ID, admin.Password)
	signWebUIForTest(t, router, admin.ID, token)
	store := service.AgreementStore{DB: db}
	device, secret, err := store.Enroll()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.Accept(service.AgreementCredentials{Secret: secret, IP: "192.0.2.51"}, old.Version); err != nil {
		t.Fatal(err)
	}
	if err = registry.EnsureDefaultAgreementRelease(db); err != nil {
		t.Fatal(err)
	}
	const records = "/api/admin/agreements/records?scope="
	webAccountRequest(t, router, token, http.MethodGet, records+"legacy", nil, http.StatusForbidden)
	signWebUIForTest(t, router, admin.ID, token)
	list := func(query string) []service.AgreementRecord {
		t.Helper()
		res := webAccountRequest(t, router, token, http.MethodGet, records+query, nil, http.StatusOK)
		var rows []service.AgreementRecord
		if err := json.Unmarshal(res.Body.Bytes(), &rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	history := list("legacy")
	if len(history) != 2 || history[0].AcceptedAt == nil || history[1].AcceptedAt == nil || history[0].AcceptedAt.Before(*history[1].AcceptedAt) {
		t.Fatalf("legacy receipts must be ordered by latest acceptance: %+v", history)
	}
	web, installation := history[0], history[1]
	if installation.ClientKind == "web_account" {
		web, installation = installation, web
	}
	if web.ClientKind != "web_account" || web.UserID == nil || *web.UserID != admin.ID || web.DeviceID != "" ||
		installation.DeviceID != device.ID || installation.ClientKind != "unknown" || !web.Accepted || !installation.Accepted ||
		web.Version != old.Version || installation.Version != old.Version {
		t.Fatal("legacy audit must keep both the account and the original unclassified device")
	}
	if rows := list("legacy&offset=1&limit=1"); !reflect.DeepEqual(rows, history[1:]) {
		t.Fatal("legacy paging did not return the second-most recent receipt")
	}
	if rows := list("webui"); len(rows) != 1 || rows[0].ClientKind != "web_account" {
		t.Fatal("the historical common receipt must not be counted as a new WebUI acceptance")
	}
	webAccountRequest(t, router, token, http.MethodPost, "/api/admin/agreements/drafts?scope=legacy",
		map[string]any{"revision": 0, "version": "old-v2", "summary": "old", "body": "historical"}, http.StatusBadRequest)
}
