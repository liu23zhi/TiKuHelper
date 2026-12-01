package controller

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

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

	r := gin.New()
	if err := r.SetTrustedProxies(nil); err != nil {
		t.Fatal(err)
	}
	r.GET(path, AgreementDecisionStatus)
	r.POST(path, SubmitAgreementDecision)
	r.GET("/api/agreements/status", AgreementDeviceStatus)
	r.POST("/api/agreements/consents", SubmitAgreement)
	call := func(method, scheme, target, secret, payload string, want int) string {
		t.Helper()
		q := httptest.NewRequest(method, scheme+"://fixture.invalid"+target, strings.NewReader(payload))
		q.RemoteAddr = "127.0.0.7:9161"
		q.Header.Set(agreementDeviceHeader, secret)
		q.Header.Set("X-Device-Id", otherDevice) // Not authority.
		q.Header.Set("X-Forwarded-Proto", "https")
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
	check := func(raw, id string, epoch int64, accepted bool, rid string) {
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
	r1 := call("POST", "https", path, proof, first, 200)
	check(r1, device, 1, false, withdrawID)
	if retry := call("POST", "https", path, proof, first, 200); retry != r1 {
		t.Fatal("retry changed the original decision receipt")
	}
	check(call("GET", "https", path, otherProof, "", 200), otherDevice, 0, true, "")
	original := `{"version":"v-withdrawal-fixture"}`
	call("POST", "https", "/api/agreements/consents", proof, original, 409)
	raw := call("GET", "https", "/api/agreements/status", proof, "", 200)
	var legacy map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &legacy) != nil || len(legacy) != 4 || string(legacy["needsAcceptance"]) != "true" {
		t.Fatalf("legacy status changed shape or allowed withdrawn device: %s", raw)
	}
	call("POST", "https", path, proof, post("accept", acceptID, 0), 409)
	check(call("POST", "https", path, proof, post("accept", acceptID, 1), 200), device, 2, true, acceptID)
	call("POST", "https", path, proof, first, 409)
	check(call("GET", "https", path, otherProof, "", 200), otherDevice, 0, true, "")
}
