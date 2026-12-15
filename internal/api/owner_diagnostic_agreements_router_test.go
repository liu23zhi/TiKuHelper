package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/controller"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry/manager"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/util"
	"gorm.io/gorm"
)

func TestOwnerCanWithdrawOnlyOwnExamDiagnosticConsentWithoutALiveLease(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	m, err := manager.CreateManager()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.CloseManager() })
	db := m.GetDB()
	const host = "diagnostic-withdraw.fixture.invalid"
	const origin = "https://" + host
	const list = "/api/user/diagnostic-agreements"
	const withdraw = list + "/withdraw"
	const ownerID, otherID int32 = 923, 924
	ownerRef := ownerID
	const ordinaryKey = "tk_synthetic_owner_consent_policy"
	if err = service.ConfigureSiteHosts([]string{host}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.ConfigureSiteHosts(nil) })
	seedHostAccount(t, db, ownerID, ordinaryKey, 3)
	seedHostAccount(t, db, otherID, "tk_synthetic_unrelated_consent", 3)
	for _, id := range []int32{ownerID, otherID} {
		if err = db.Model(&entity.User{}).Where("id = ?", id).Update("login_session_id", fmt.Sprintf("fixture-session-%d", id)).Error; err != nil {
			t.Fatal(err)
		}
	}
	jwt := func(id int32) string {
		t.Helper()
		var u entity.User
		if err := db.First(&u, id).Error; err != nil {
			t.Fatal(err)
		}
		return util.GenerateJwtForUserSession(id, u.Password, u.LoginSessionID)
	}
	ownerJWT, otherJWT := jwt(ownerID), jwt(otherID)
	router := gin.New()
	if err = router.SetTrustedProxies(nil); err != nil {
		t.Fatal(err)
	}
	router.Use(controller.ScriptHostBoundary(db), controller.AgreementSourcePolicy(nil, false))
	SetAPIRouter(router)
	signWebUIForTest(t, router, ownerID, ownerJWT)
	signWebUIForTest(t, router, otherID, otherJWT)
	call := func(method, target, auth, body, ct, site string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:42731"
		if site != "" {
			req.AddCookie(&http.Cookie{Name: "tiku_token", Value: auth})
			req.Header.Set("Sec-Fetch-Site", site)
		} else if auth != "" {
			req.Header.Set("Authorization", "Bearer "+auth)
		}
		if ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s got HTTP %d, want %d; %s", method, req.URL.Path, w.Code, status, w.Body.String())
		}
		return w
	}
	call(http.MethodGet, origin+list, "", "", "", "", 401) // RED: old router has no account privacy route.
	call(http.MethodGet, origin+list, ordinaryKey, "", "", "", 401)
	call(http.MethodGet, origin+list, "sr_synthetic_lease_not_login", "", "", "", 401)
	call(http.MethodGet, "https://other.fixture.invalid"+list, ownerJWT, "", "", "", 404)
	httpAttempt := call(http.MethodGet, "http://"+host+list, ownerJWT, "", "", "same-origin", 403)
	if len(httpAttempt.Result().Cookies()) != 0 {
		t.Fatal("plaintext must reject before auth cookie refresh")
	}

	store := service.AgreementStore{DB: db, Scope: service.ClientKindExamClient}
	publish := func(doc entity.AgreementContent) entity.AgreementRelease {
		t.Helper()
		d, e := store.SaveDraft(0, 0, doc)
		if e != nil {
			t.Fatal(e)
		}
		r, e := store.Publish(d.ID, d.Revision)
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	release := requireBuiltInAgreementRelease(t, db, service.ClientKindExamClient)
	now := time.Now().UTC().Truncate(time.Second)
	makeState := func(id int32, deviceKind, decisionKind string, releaseID int64, epoch int64, action string) (entity.AgreementDevice, entity.AgreementConsent) {
		t.Helper()
		device, _, err := store.Enroll()
		if err != nil {
			t.Fatal(err)
		}
		if err = db.Model(&device).Updates(map[string]any{"user_id": id, "client_kind": deviceKind}).Error; err != nil {
			t.Fatal(err)
		}
		c := entity.AgreementConsent{UserID: &id, ReleaseID: releaseID, Version: release.Version, DeviceID: device.ID, ClientKind: deviceKind, IP: "127.0.0.1", AcceptedAt: now}
		if err = db.Create(&c).Error; err != nil {
			t.Fatal(err)
		}
		if epoch > 0 {
			row := entity.AgreementDecision{UserID: &id, ReleaseID: releaseID, DeviceID: device.ID, ClientKind: decisionKind,
				Epoch: epoch, Action: action, RequestID: "71cc7fae-4cf6-4904-91e8-9aa21522ea54", DecidedAt: now}
			if err = db.Create(&row).Error; err != nil {
				t.Fatal(err)
			}
		}
		return device, c
	}
	device, own := makeState(ownerID, service.ClientKindExamClient, service.ClientKindExamClient, release.ID, 1, "accept")
	_, foreign := makeState(otherID, service.ClientKindExamClient, service.ClientKindExamClient, release.ID, 1, "accept")
	_, ordinary := makeState(ownerID, service.ClientKindUnknown, service.ClientKindUnknown, release.ID, 1, "accept")
	_, wrongKind := makeState(ownerID, service.ClientKindExamClient, service.ClientKindUnknown, release.ID, 1, "accept")
	_, withdrawn := makeState(ownerID, service.ClientKindExamClient, service.ClientKindExamClient, release.ID, 1, "withdraw")
	var n int64
	if err = db.Model(&entity.ScriptRunSession{}).Count(&n).Error; err != nil || n != 0 {
		t.Fatalf("fixture should lack a live lease: %d / %v", n, err)
	}
	// Mock historical mixed proof, whose own exam consent still can be withdrawn.
	historical := entity.AgreementConsent{UserID: &ownerRef, ReleaseID: release.ID + 100, Version: "prior", DeviceID: device.ID, ClientKind: service.ClientKindUnknown, IP: "127.0.0.1", AcceptedAt: now}
	if err = db.Create(&historical).Error; err != nil {
		t.Fatal(err)
	}
	type item struct {
		ConsentRef string    `json:"consentRef"`
		Version    string    `json:"version"`
		AcceptedAt time.Time `json:"acceptedAt"`
		Epoch      int64     `json:"epoch"`
	}
	read := func(token string) []item {
		t.Helper()
		w := call(http.MethodGet, origin+list, token, "", "", "same-origin", 200)
		var out struct {
			Items []item `json:"items"`
			More  bool   `json:"more"`
		}
		if w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Items == nil || out.More {
			t.Fatalf("invalid account list: %s", w.Body.String())
		}
		for _, secret := range []string{device.ID, "deviceId", "clientKind", "userId", "127.0.0.1", "agd_", "sr_"} {
			if strings.Contains(w.Body.String(), secret) {
				t.Fatal("list exposed private field")
			}
		}
		return out.Items
	}
	ref := strconv.FormatInt(own.ID, 10)
	got := read(ownerJWT)
	if len(got) != 1 || got[0].ConsentRef != ref || got[0].Version != release.Version || got[0].Epoch != 1 || !got[0].AcceptedAt.Equal(now) {
		t.Fatalf("wrong scoped list %+v", got)
	}
	body := func(r string, epoch int) string { return fmt.Sprintf(`{"consentRef":%q,"epoch":%d}`, r, epoch) }
	jsonType := "application/json"
	call(http.MethodPost, origin+withdraw, ownerJWT, body(ref, 1), jsonType, "cross-site", 403)
	call(http.MethodPost, origin+withdraw, ownerJWT, body(ref, 1), "text/plain", "same-origin", 400)
	call(http.MethodPost, origin+withdraw, ownerJWT, `{"epoch":1,"epoch":1,"consentRef":"1"}`, jsonType, "same-origin", 400)
	call(http.MethodPost, origin+withdraw+"?epoch=1", ownerJWT, body(ref, 1), jsonType, "same-origin", 400)
	for _, row := range []entity.AgreementConsent{foreign, ordinary, wrongKind} {
		call(http.MethodPost, origin+withdraw, ownerJWT, body(strconv.FormatInt(row.ID, 10), 1), jsonType, "same-origin", 404)
	}
	call(http.MethodPost, origin+withdraw, otherJWT, body(ref, 1), jsonType, "same-origin", 404)
	call(http.MethodPost, origin+withdraw, ownerJWT, body(strconv.FormatInt(withdrawn.ID, 10), 1), jsonType, "same-origin", 409)
	call(http.MethodPost, origin+withdraw, ownerJWT, body(ref, 0), jsonType, "same-origin", 409)
	snapshot := func() []int64 {
		t.Helper()
		var counts []int64
		for _, row := range []any{&entity.AccountDeviceBinding{}, &entity.BillingRecord{}, &entity.ScriptRunSession{}, &entity.ScriptExchangeToken{}, &entity.AgreementDevice{}, &entity.AgreementConsent{}} {
			var x int64
			if err := db.Model(row).Count(&x).Error; err != nil {
				t.Fatal(err)
			}
			counts = append(counts, x)
		}
		return counts
	}
	before := snapshot()
	w := call(http.MethodPost, origin+withdraw, ownerJWT, body(ref, 1), jsonType, "same-origin", 204)
	if w.Body.Len() != 0 {
		t.Fatal("204 must be empty")
	}
	if len(read(ownerJWT)) != 0 || len(read(otherJWT)) != 1 {
		t.Fatal("withdraw did not affect only owner record")
	}
	call(http.MethodPost, origin+withdraw, ownerJWT, body(ref, 1), jsonType, "same-origin", 409)
	var action entity.AgreementDecision
	if err = db.Where("release_id = ? AND device_id = ? AND epoch = 2", release.ID, device.ID).Take(&action).Error; err != nil || action.Action != "withdraw" || action.UserID == nil || *action.UserID != ownerID || action.ClientKind != service.ClientKindExamClient {
		t.Fatalf("invalid audit event: %v", err)
	}
	if !reflect.DeepEqual(before, snapshot()) {
		t.Fatal("withdraw changed unrelated tables")
	}
	next := publish(entity.AgreementContent{Version: "synthetic-v2", Summary: "Synthetic", Body: "Isolated new version."})
	sameDeviceConsent := own
	sameDeviceConsent.ID = 0
	sameDeviceConsent.ReleaseID = next.ID
	sameDeviceConsent.Version = next.Version
	if err = db.Create(&sameDeviceConsent).Error; err != nil {
		t.Fatal(err)
	}
	if err = db.Transaction(func(tx *gorm.DB) error {
		return tx.Create(&entity.AgreementDecision{UserID: &ownerRef, ReleaseID: next.ID, DeviceID: device.ID,
			ClientKind: service.ClientKindExamClient, Epoch: 1, Action: "accept", RequestID: "71cc7fae-4cf6-4904-91e8-9aa21522ea54", DecidedAt: now}).Error
	}); err != nil {
		t.Fatal(err)
	}
	call(http.MethodPost, origin+withdraw, ownerJWT, body(ref, 1), jsonType, "same-origin", 409)
	// An unrelated exam agreement is not a diagnostic consent. The account
	// control must not list or revoke it just because its installation is exam.
	if active := read(ownerJWT); len(active) != 0 {
		t.Fatal("unapproved diagnostic document appeared in owner list")
	}
	call(http.MethodPost, origin+withdraw, ownerJWT, body(strconv.FormatInt(sameDeviceConsent.ID, 10), 1), jsonType, "same-origin", 404)
	var current entity.AgreementDecision
	if err := db.Where("release_id = ? AND device_id = ?", next.ID, device.ID).Order("epoch DESC").Take(&current).Error; err != nil ||
		current.Epoch != 1 || current.Action != "accept" {
		t.Fatal("old release or unrelated document request altered new acceptance")
	}
}
