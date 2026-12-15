package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/controller"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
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
	list := func(query string) []service.AgreementRecord {
		t.Helper()
		w := do(http.MethodGet, recordsPath+"?"+query, "", http.StatusOK, admin)
		var rows []service.AgreementRecord
		if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || rows == nil {
			t.Fatalf("invalid rows: %s (%v)", w.Body, err)
		}
		if browserDigest != "" && (strings.Contains(w.Body.String(), browserDigest) || strings.Contains(w.Body.String(), cookieValue)) {
			t.Fatal("exposed browser receipt identifier")
		}
		return rows
	}
	store := service.AgreementStore{DB: db}
	const firstPage = "limit=26&offset=0"
	if rows := list(firstPage); len(rows) != 0 {
		t.Fatalf("freshly published agreement has %d unexpected records", len(rows))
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
	deviceOwner := ownerID
	if err := db.Create(&entity.AgreementDevice{ID: pendingDevice, SecretHash: pendingDevice, ClientKind: "extension", UserID: &deviceOwner}).Error; err != nil {
		t.Fatal(err)
	}
	do(http.MethodGet, recordsPath, "", http.StatusForbidden, owner)
	do(http.MethodGet, controller.WebAgreementAccountPath, "", http.StatusOK, owner)
	if rows := list(""); len(rows) != 1 || rows[0].DeviceID != pendingDevice || rows[0].Accepted {
		t.Fatalf("viewing the agreement is not acceptance, and pending devices remain separate: %+v", rows)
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

	for _, tc := range []struct {
		query string
		kinds []string
	}{
		{"", []string{"web_account", "web_browser", "extension"}},
		{"limit=1", []string{"web_account"}},
		{"limit=1&offset=1", []string{"web_browser"}},
		{"limit=1&offset=2", []string{"extension"}},
		{"clientKind=web_account", []string{"web_account"}},
		{"clientKind=web_browser", []string{"web_browser"}},
		{"clientKind=extension", []string{"extension"}},
		{"userId=751", []string{"web_account", "extension"}},
		{"accepted=false", []string{"extension"}},
		{"accepted=true", []string{"web_account", "web_browser"}},
		{"deviceId=" + pendingDevice, []string{"extension"}},
		{"accepted_from=" + url.QueryEscape(browserAt.Format(time.RFC3339Nano)), []string{"web_account", "web_browser"}},
		{"accepted_to=" + url.QueryEscape(browserAt.Format(time.RFC3339Nano)), nil},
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
				if row.UserID == nil || *row.UserID != ownerID {
					t.Fatalf("lost recorded account identity: %+v", row)
				}
			case "web_browser":
				wantAt = browserAt
				if row.UserID != nil {
					t.Fatalf("browser receipt must remain anonymous: %+v", row)
				}
			default:
				if row.DeviceID != pendingDevice || row.Accepted || row.DecisionState != "pending" || row.AcceptedAt != nil {
					t.Fatalf("web acceptance changed device decision: %+v", row)
				}
				continue
			}
			if row.DeviceID != "" || row.IP != nil || !row.Accepted || row.DecisionState != "accepted" ||
				row.AcceptedAt == nil || !row.AcceptedAt.Equal(wantAt) || row.WithdrawnAt != nil {
				t.Fatalf("web receipt mismatches explicit acceptance: %+v", row)
			}
		}
	}

	two := publish("web-records-2")
	if rows := list(""); len(rows) != 1 || rows[0].Version != two.Version || rows[0].Accepted {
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

	// The administrator's default query must combine actual web and device
	// receipts, including a NULL pending row and a populated decision clock.
	// Its SQL audit is independent of the client diagnostic journal directory.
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
	device, proof, err := store.Enroll()
	if err != nil {
		t.Fatal(err)
	}
	credentials := service.AgreementCredentials{Secret: proof, IP: "2001:db8::22"}
	var acceptedAt time.Time
	for i, action := range []string{"accept", "withdraw", "accept"} {
		epoch := int64(i)
		decision, err := store.ApplyDecision(credentials, service.AgreementDecisionInput{
			Version: two.Version, ContentHash: hash, Epoch: &epoch, Action: action,
			RequestID: fmt.Sprintf("c77ffeed-186d-4a99-b15f-7365da58c90%d", i),
		})
		if err != nil || decision.DecidedAt == nil {
			t.Fatalf("device decision %q: %v", action, err)
		}
		if i == 0 {
			acceptedAt = *decision.DecidedAt
		}
		rows := list(firstPage)
		if len(rows) != 3 || rows[0].ClientKind != "web_account" || rows[0].AcceptedAt == nil || !rows[0].AcceptedAt.Equal(accountAt) {
			t.Fatal("default page did not include the web login receipt")
		}
		byID := make(map[string]service.AgreementRecord)
		for _, row := range rows[1:] {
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
