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

func TestExtensionSwitchRoutes(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	r, db := newHostAdmissionRouter(t)
	const path = "/api/extension-logs/switch-state"
	const admission = "/api/user/device-admission"
	const auth = "Bearer ordinary-switch-token"
	const device = "d0a10223-95f0-482f-92cb-2216741875cd"
	const body = `{"device_id":"` + device + `","enabled":true,"changed":false}`
	const register = `{"deviceId":"` + device + `","clientInstance":"12345678-1234-4321-8123-123456789012"}`
	seedHostAccount(t, db, 965, "ordinary-switch-token", 3)
	seedHostToken(t, db, 965, "fixture-script-token", 17)
	seedHostAccount(t, db, 966, "other-switch-token", 3)
	const pw = "owned-test-admin"
	if err := db.Create(&entity.User{ID: 967, Username: "switch-admin", Role: "admin", Status: "enabled", Password: pw}).Error; err != nil {
		t.Fatal(err)
	}
	admin := util.GenerateJwtForUser(967, pw)
	signWebUIForTest(t, r, 967, admin)
	s := service.AgreementStore{DB: db, Scope: service.ClientKindExtension}
	_, proof, err := s.Enroll()
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, url, key, secret, input string, want int) string {
		t.Helper()
		w := diagnosticFixtureRequest(r, method, url, key, secret, input)
		if w.Code != want {
			t.Fatalf("%s %s: got %d want %d", method, url, w.Code, want)
		}
		return w.Body.String()
	}
	post := func(input string, want int) { t.Helper(); call("POST", path, auth, proof, input, want) }
	for _, url := range []string{path, admission} {
		q := httptest.NewRequest("OPTIONS", "https://fixture.invalid"+url, nil)
		q.Header.Set("Origin", "chrome-extension://abcdefghijklmnopabcdefghijklmnop")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, q)
		if w.Code != 204 || !strings.Contains(w.Header().Get("Access-Control-Allow-Headers"), "X-Agreement-Device") {
			t.Fatalf("preflight %s", url)
		}
	}
	q := httptest.NewRequest("POST", "http://fixture.invalid"+path, strings.NewReader(body))
	q.Header.Set("X-Forwarded-Proto", "https")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, q)
	if w.Code != 403 {
		t.Fatalf("untrusted HTTP: %d", w.Code)
	}
	post(body, 403)
	current := requireBuiltInAgreementRelease(t, db)
	call("POST", "/api/agreements/decisions", auth, proof, extensionAcceptance(current), 200)
	post(body, 409)
	if n, err := service.CountDevices(db, 965); err != nil || n != 0 {
		t.Fatalf("new slots %d %v", n, err)
	}
	call("POST", admission, auth, proof, register, 200)
	call("POST", path, "", proof, body, 401)
	call("POST", path, "Bearer fixture-script-token", proof, body, 401)
	call("POST", path, "Bearer other-switch-token", proof, body, 401)
	call("POST", path, auth, "", body, 401)
	for _, bad := range []string{`{"enabled":true,"changed":false}`, strings.Replace(body, "true", "null", 1), strings.Replace(body, "false", "0", 1), strings.Replace(body, "enabled", "Enabled", 1), strings.Replace(body, `"changed"`, `"nonce":1,"changed"`, 1), strings.Replace(body, `"changed"`, `"changed":true,"changed"`, 1), body + body} {
		post(bad, 400)
	}
	post(strings.Replace(body, device, "unknown-device", 1), 409)
	post(body, 204)
	post(strings.ReplaceAll(body, "true", "false"), 204)
	post(strings.Replace(body, "false", "true", 1), 204)
	const overview = "/api/admin/portrait/overview"
	const user = "/api/admin/users/965/portrait"
	call("GET", overview, "", "", "", 401)
	got := call("GET", user, admin, "", "", 200)
	var person struct {
		Switch *struct {
			Enabled    bool
			ReceivedAt time.Time
		} `json:"extensionSwitch"`
	}
	if err := json.Unmarshal([]byte(got), &person); err != nil || person.Switch == nil || !person.Switch.Enabled || person.Switch.ReceivedAt.IsZero() || strings.Contains(got, device) || strings.Contains(got, proof) {
		t.Fatalf("invalid private profile: %v", err)
	}
	var summary struct {
		Totals *struct {
			Enabled, Disabled, Days int
			Unknown                 *int
			Hours, AllHours         []struct{ Hour, Devices int }
		} `json:"extensionSwitchTotals"`
	}
	got = call("GET", overview, admin, "", "", 200)
	if err := json.Unmarshal([]byte(got), &summary); err != nil || summary.Totals == nil || summary.Totals.Enabled != 1 || summary.Totals.Disabled != 0 || summary.Totals.Unknown != nil || summary.Totals.Days != 30 || len(summary.Totals.Hours) != 24 || len(summary.Totals.AllHours) != 24 || strings.Contains(got, device) {
		t.Fatalf("invalid totals: %v", err)
	}
	var total int
	for _, h := range summary.Totals.Hours {
		total += h.Devices
	}
	if total != 1 {
		t.Fatalf("active switches %d", total)
	}
	var binding entity.AccountDeviceBinding
	if err := db.Where("user_id=? AND device_id=?", 965, device).Take(&binding).Error; err != nil {
		t.Fatal(err)
	}
	owner := util.GenerateJwtForUser(965, "")
	signWebUIForTest(t, r, 965, owner)
	assertRemoved := func() {
		t.Helper()
		var count int64
		if err := db.Model(&entity.ExtensionSwitchState{}).Where("binding_id = ?", binding.ID).Count(&count).Error; err != nil || count != 0 {
			t.Fatal("the state and installation link must be deleted together", count, err)
		}
	}
	assertUnlinked := func() {
		t.Helper()
		if !strings.Contains(call("GET", user, admin, "", "", 200), `"extensionSwitch":null`) {
			t.Fatal("unlinked device remained in profile")
		}
		if err := json.Unmarshal([]byte(call("GET", overview, admin, "", "", 200)), &summary); err != nil || summary.Totals == nil || summary.Totals.Enabled+summary.Totals.Disabled != 0 {
			t.Fatal("unlinked device remained in current total", err)
		}
		n := 0
		for _, hour := range summary.Totals.AllHours {
			n += hour.Devices
		}
		if n != 1 {
			t.Fatal("unbinding erased activity or duplicated it", n)
		}
	}
	call("POST", fmt.Sprintf("/api/admin/devices/%d/unbind", binding.ID), admin, "", "", 200)
	assertRemoved()
	assertUnlinked()
	post(body, 409)
	call("POST", admission, auth, proof, register, 200)
	assertUnlinked()
	post(body, 204)
	call("POST", fmt.Sprintf("/api/user/devices/%d/remove", binding.ID), owner, "", "", 200)
	assertRemoved()
	assertUnlinked()
	call("DELETE", fmt.Sprintf("/api/user/devices/%d", binding.ID), owner, "", "", 200)
	assertRemoved()
	assertUnlinked()
	call("POST", admission, auth, proof, register, 200)
	assertUnlinked()
	post(body, 204)
	call("PUT", "/api/admin/extension-logs/settings", admin, "", `{"enabled":false,"retention_days":7,"max_gb":10}`, http.StatusOK)
	post(body, 403)
}
