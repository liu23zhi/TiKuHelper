package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/util"
)

// The mode annotates an authorized binding only. No authentication, additional
// quota or ability to change an existing browser is conferred by a header.
func TestDeviceClientModeInUserQuotaAndAdminLists(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	router, db := newHostAdmissionRouter(t)
	const uid = 1271
	const key = "tk_native_mode_fixture"
	const auth = "Bearer " + key
	const first, second = "40000000-0000-4000-8000-000000000007", "40000000-0000-4000-8000-000000000008"
	const adminPassword = "test-only-mode-admin"
	seedHostAccount(t, db, uid, key, 4)
	if err := db.Create(&entity.User{ID: uid + 1, Username: "mode-test-admin", Password: adminPassword, Role: "admin", Status: "enabled"}).Error; err != nil {
		t.Fatal(err)
	}
	adminJWT, userJWT := util.GenerateJwtForUser(uid+1, adminPassword), util.GenerateJwtForUser(uid, "")
	signWebUIForTest(t, router, uid+1, adminJWT)
	signWebUIForTest(t, router, uid, userJWT)
	release := requireBuiltInAgreementRelease(t, db, service.AgreementNativeBrowser)
	signNative := func(id string) {
		t.Helper()
		_, proof, err := (service.AgreementStore{DB: db, Scope: service.AgreementNativeBrowser}).Enroll()
		if err != nil {
			t.Fatal(err)
		}
		// The ordinary EXE signs with its installation proof, then checks
		// the same receipt with its business ID and personal token.
		for _, method := range []string{http.MethodPost, http.MethodGet} {
			payload := ""
			if method == http.MethodPost {
				payload = extensionAcceptance(release)
			}
			req := httptest.NewRequest(method, "https://127.0.0.1/api/agreements/decisions", strings.NewReader(payload))
			req.Header.Set("X-Client-Mode", "native_browser")
			req.Header.Set("X-Agreement-Device", proof)
			if method == http.MethodPost {
				req.Header.Set("Content-Type", "application/json")
			}
			if method == http.MethodGet {
				req.Header.Set("Authorization", auth)
				req.Header.Set("X-Device-Id", id)
			}
			out := httptest.NewRecorder()
			router.ServeHTTP(out, req)
			var state service.AgreementDecisionState
			if out.Code != http.StatusOK || json.Unmarshal(out.Body.Bytes(), &state) != nil || !state.Accepted {
				t.Fatalf("native consent %s returned HTTP %d", method, out.Code)
			}
		}
	}
	admit := func(id, token, mode string, want int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/user/device-admission", strings.NewReader(fmt.Sprintf(`{"deviceId":%q,"clientInstance":"session-mode"}`, id)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", token)
		if mode != "" {
			req.Header.Set("X-Client-Mode", mode)
		}
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		if out.Code != want {
			t.Fatalf("mode admission: %d want %d %s", out.Code, want, out.Body)
		}
	}
	type item struct {
		DeviceID, ClientMode string
		SessionCount         *int32
	}
	verify := func(count int32, legacy bool) {
		t.Helper()
		for path, token := range map[string]string{"/api/user/devices": userJWT, "/api/user/device-quota": auth, "/api/admin/devices": adminJWT} {
			rec := hostFixtureRequest(router, http.MethodGet, path, token, "", "")
			if rec.Code != http.StatusOK {
				t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
			}
			var rows []item
			switch path {
			case "/api/user/devices":
				var body struct{ Data struct{ Devices []item } }
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
					t.Fatal(err)
				}
				rows = body.Data.Devices
			case "/api/user/device-quota":
				var body struct {
					Devices []item
					Used    int32
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
					t.Fatal(err)
				}
				if body.Used != max(count, 1)+1 {
					t.Fatalf("mode changed quota: %s", rec.Body)
				}
				rows = body.Devices
			default:
				var body struct{ Data []item }
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
					t.Fatal(err)
				}
				rows = body.Data
			}
			if len(rows) != 2 {
				t.Fatalf("unexpected device count on %s: %d", path, len(rows))
			}
			for _, row := range rows {
				if row.DeviceID == first || legacy {
					want := count
					if row.DeviceID == second {
						want = 0
					}
					if row.ClientMode != "native_browser" || row.SessionCount == nil || *row.SessionCount != want {
						t.Fatalf("%s: expected a Windows device with %d sessions, got %s", path, want, rec.Body)
					}
				} else if row.ClientMode != "" {
					t.Fatalf("unknown device labelled as native on %s", path)
				}
			}
		}
	}
	admit(first, "", "native_browser", http.StatusUnauthorized)
	admit(first, auth, "native_browser", http.StatusForbidden)
	signNative(first)
	admit(first, auth, "native_browser", http.StatusOK)
	admit(second, auth, "", http.StatusOK)
	admit(second, auth, "native_browser", http.StatusForbidden)
	signNative(second)
	admit(second, auth, "native_browser", http.StatusOK)
	verify(0, false)
	report := func(id string, n int) {
		t.Helper()
		res := hostFixtureRequest(router, http.MethodPost, "/api/user/device-sessions", auth, "", fmt.Sprintf(`{"deviceId":%q,"count":%d}`, id, n))
		if res.Code != http.StatusNoContent {
			t.Fatalf("heartbeat: %d %s", res.Code, res.Body)
		}
	}
	report(first, 3)
	admit(first, auth, "native_browser", http.StatusOK)
	verify(3, false)
	report(second, 0) // Older clients lack a mode header, but do send heartbeats.
	if err := db.Model(&entity.AccountDeviceBinding{}).Where("device_id = ?", first).
		UpdateColumn("session_reported_at", time.Now().Add(-4*time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	verify(0, true)
}
