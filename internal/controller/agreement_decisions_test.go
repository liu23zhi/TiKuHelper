package controller

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

func TestAgreementDecisionHTTPContract(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	if err = registry.EnsureAgreementSchema(db); err != nil {
		t.Fatal(err)
	}
	previous := agreementDB
	agreementDB = func() *gorm.DB { return db }
	defer func() { agreementDB = previous }()

	const path = "/api/agreements/decisions"
	const statusPath = "/api/agreements/status"
	const currentPath = "/api/agreements/current"
	const timestampAccept = "application/vnd.tikuhelper.agreement-status+json"
	const version = "v-withdrawal-fixture"
	const body = "Owned agreement decision fixture"
	const withdrawID = "008adbbd-3609-4227-86bf-64293c23c728"
	const acceptID = "65259521-b275-416d-9323-c1d2635f2191"
	digest := service.AgreementContentHash(body)
	store := service.AgreementStore{DB: db}
	draft, err := store.SaveDraft(0, 0, entity.AgreementContent{Version: version, Summary: "Owned notice", Body: body})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Publish(draft.ID, draft.Revision); err != nil {
		t.Fatal(err)
	}
	enrol := func() (string, string) {
		t.Helper()
		dev, proof, err := store.Enroll()
		if err != nil {
			t.Fatal(err)
		}
		if _, err = store.Accept(service.AgreementCredentials{Secret: proof, IP: "127.0.0.7"}, version); err != nil {
			t.Fatal(err)
		}
		return dev.ID, proof
	}
	device, proof := enrol()
	otherDevice, otherProof := enrol()
	initialAt := time.Date(2026, 11, 23, 9, 20, 30, 12000000, time.FixedZone("fixture", 8*60*60))
	otherAt := initialAt.Add(-time.Hour)
	for device, recorded := range map[string]time.Time{device: initialAt, otherDevice: otherAt} {
		if err = db.Model(&entity.AgreementConsent{}).Where("device_id = ?", device).Update("accepted_at", recorded).Error; err != nil {
			t.Fatal(err)
		}
	}

	r := gin.New()
	if err := r.SetTrustedProxies(nil); err != nil {
		t.Fatal(err)
	}
	r.GET(path, AgreementDecisionStatus)
	r.POST(path, SubmitAgreementDecision)
	r.GET(statusPath, AgreementDeviceStatus)
	r.GET(currentPath, CurrentAgreement)
	r.POST("/api/agreements/consents", SubmitAgreement)
	call := func(method, scheme, target, secret, payload string, want int, accept ...string) string {
		t.Helper()
		q := httptest.NewRequest(method, scheme+"://fixture.invalid"+target, strings.NewReader(payload))
		q.RemoteAddr = "127.0.0.7:9161"
		q.Header.Set(agreementDeviceHeader, secret)
		q.Header.Set("X-Device-Id", otherDevice) // Not authority.
		q.Header.Set("X-Forwarded-Proto", "https")
		if len(accept) != 0 {
			q.Header.Set("Accept", accept[0])
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, q)
		if w.Code != want || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s: got %d, want %d, cache=%q (%s)", method, target, w.Code, want, w.Header().Get("Cache-Control"), w.Body.String())
		}
		if proof != "" && strings.Contains(w.Body.String(), proof) || strings.Contains(w.Body.String(), otherProof) {
			t.Fatal("client reply exposed a private installation proof")
		}
		return w.Body.String()
	}
	check := func(raw, id string, epoch int64, accepted bool, rid string) *time.Time {
		t.Helper()
		var st service.AgreementDecisionState
		var shape map[string]json.RawMessage
		if json.Unmarshal([]byte(raw), &st) != nil || json.Unmarshal([]byte(raw), &shape) != nil ||
			st.Version != version || st.ContentHash != digest || st.DeviceID != id || st.Epoch != epoch ||
			st.Accepted != accepted || st.RequestID != rid ||
			(rid == "" && (len(shape) != 5 || st.DecidedAt != nil)) ||
			(rid != "" && (len(shape) != 7 || st.DecidedAt == nil || st.DecidedAt.IsZero())) {
			t.Fatalf("unexpected decision wire: %s", raw)
		}
		return st.DecidedAt
	}
	status := func(secret, id string, pending bool, wantAt *time.Time, accept ...string) {
		t.Helper()
		raw := call("GET", "https", statusPath, secret, "", 200, accept...)
		var shape map[string]json.RawMessage
		wantFields, stamp := 4, ""
		if wantAt != nil {
			wantFields++
			stamp = strconv.Quote(wantAt.UTC().Format(time.RFC3339Nano))
		}
		if json.Unmarshal([]byte(raw), &shape) != nil || len(shape) != wantFields ||
			string(shape["version"]) != strconv.Quote(version) || string(shape["content_hash"]) != strconv.Quote(digest) ||
			string(shape["deviceId"]) != strconv.Quote(id) || string(shape["needsAcceptance"]) != strconv.FormatBool(pending) ||
			string(shape["acceptedAt"]) != stamp {
			t.Fatalf("status: want %d fields, device %s, pending %t, acceptedAt %s; got %s", wantFields, id, pending, stamp, raw)
		}
	}
	post := func(action, rid string, epoch int) string {
		return fmt.Sprintf(`{"version":%q,"content_hash":%q,"epoch":%d,"request_id":%q,"action":%q}`, version, digest, epoch, rid, action)
	}
	first := post("withdraw", withdrawID, 0)
	call("GET", "http", path, proof, "", 403)
	call("GET", "https", path, "", "", 401)
	call("POST", "https", path, device, first, 401)
	call("POST", "https", path+"?deviceId="+otherDevice, proof, first, 400)
	for _, wrong := range []string{
		strings.Replace(first, `"action":`, `"Action":`, 1),
		strings.TrimSuffix(first, "}") + `,"action":"withdraw"}`,
		strings.Replace(first, `"epoch":0`, `"epoch":null`, 1),
		strings.Replace(first, `"epoch":0,`, "", 1),
		strings.TrimSuffix(first, "}") + `,"deviceId":"foreign"}`,
		first + "{}",
	} {
		call("POST", "https", path, proof, wrong, 400)
	}
	check(call("GET", "https", path, proof, "", 200), device, 0, true, "")
	status(proof, device, false, &initialAt, timestampAccept)
	status(proof, device, false, nil)
	status(proof, device, false, nil, "*/*")
	status(otherProof, otherDevice, false, &otherAt, timestampAccept)
	_, pendingProof, err := store.Enroll()
	if err != nil {
		t.Fatal(err)
	}
	pending, err := store.Status(service.AgreementCredentials{Secret: pendingProof})
	if err != nil {
		t.Fatal(err)
	}
	status(pendingProof, pending.DeviceID, true, nil, timestampAccept)
	call("GET", "https", statusPath+"?deviceId="+otherDevice, proof, "", 400, timestampAccept)
	call("GET", "https", statusPath, "", "", 401, timestampAccept)
	call("GET", "https", statusPath, device, "", 401, timestampAccept)
	call("GET", "http", statusPath, proof, "", 403, timestampAccept)
	check(call("GET", "https", path, proof, "", 200, timestampAccept), device, 0, true, "")
	for _, current := range []struct{ secret, need string }{{"", "null"}, {proof, "false"}} {
		raw := call("GET", "https", currentPath, current.secret, "", 200, timestampAccept)
		var shape map[string]json.RawMessage
		if json.Unmarshal([]byte(raw), &shape) != nil || len(shape) != 7 ||
			string(shape["needsAcceptance"]) != current.need || len(shape["acceptedAt"]) != 0 {
			t.Fatalf("current must retain its public/document shape, got %s", raw)
		}
	}
	varyRequest := httptest.NewRequest("GET", "https://fixture.invalid"+statusPath, nil)
	varyRequest.Header.Set(agreementDeviceHeader, proof)
	varyRequest.Header.Set("Accept", timestampAccept)
	varyResponse := httptest.NewRecorder()
	r.ServeHTTP(varyResponse, varyRequest)
	if varyResponse.Code != 200 || varyResponse.Header().Get("Vary") != "Accept" {
		t.Fatalf("status should vary by Accept, got %d %v", varyResponse.Code, varyResponse.Header())
	}
	r1 := call("POST", "https", path, proof, first, 200)
	check(r1, device, 1, false, withdrawID)
	if retry := call("POST", "https", path, proof, first, 200); retry != r1 {
		t.Fatal("retry changed the original decision receipt")
	}
	check(call("GET", "https", path, otherProof, "", 200), otherDevice, 0, true, "")
	original := `{"version":"v-withdrawal-fixture"}`
	call("POST", "https", "/api/agreements/consents", proof, original, 409)
	status(proof, device, true, nil)
	status(proof, device, true, nil, timestampAccept)
	call("POST", "https", path, proof, post("accept", acceptID, 0), 409)
	reaccepted := check(call("POST", "https", path, proof, post("accept", acceptID, 1), 200), device, 2, true, acceptID)
	status(proof, device, false, reaccepted, timestampAccept)
	status(proof, device, false, nil)
	call("POST", "https", path, proof, first, 409)
	check(call("GET", "https", path, otherProof, "", 200), otherDevice, 0, true, "")
}
