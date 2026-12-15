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
)

func TestAdminCanManageExamDiagnosticConsentAcrossAccounts(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	m, err := manager.CreateManager()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.CloseManager() })
	db := m.GetDB()
	const host = "admin-diagnostic.fixture.invalid"
	const base = "/api/admin/agreements/diagnostic-consents"
	const ownerBase = "/api/user/diagnostic-agreements"
	const adminID, firstID, secondID int32 = 961, 962, 963
	if err := service.ConfigureSiteHosts([]string{host}); err != nil {
		t.Fatal(err)
	}
	jwt := func(id int32, role string) string {
		t.Helper()
		u := entity.User{ID: id, Username: fmt.Sprintf("fixture-%d", id), Status: "enabled", Role: role,
			LoginSessionID: fmt.Sprintf("fixture-session-%d", id)}
		if err := db.Create(&u).Error; err != nil {
			t.Fatal(err)
		}
		return util.GenerateJwtForUserSession(id, u.Password, u.LoginSessionID)
	}
	admin, first, second := jwt(adminID, "admin"), jwt(firstID, "user"), jwt(secondID, "user")
	router := gin.New()
	if err := router.SetTrustedProxies(nil); err != nil {
		t.Fatal(err)
	}
	router.Use(controller.ScriptHostBoundary(db), controller.AgreementSourcePolicy(nil, false))
	SetAPIRouter(router)
	signWebUIForTest(t, router, adminID, admin)
	signWebUIForTest(t, router, firstID, first)
	signWebUIForTest(t, router, secondID, second)
	call := func(method, scheme, target, token, site, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, scheme+"://"+host+target, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:42731"
		if token != "" {
			req.AddCookie(&http.Cookie{Name: "tiku_token", Value: token})
			req.Header.Set("Sec-Fetch-Site", site)
		}
		if method == http.MethodPost {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s got %d, want %d: %s", method, target, w.Code, status, w.Body.String())
		}
		return w
	}
	get := func(target, token string, status int) *httptest.ResponseRecorder {
		t.Helper()
		return call(http.MethodGet, "https", target, token, "same-origin", "", status)
	}
	post := func(target, token, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		return call(http.MethodPost, "https", target, token, "same-origin", body, status)
	}
	get(base, "", 401) // The old router returned 404 instead of protecting an admin resource.
	get(base, first, 403)
	post(base+"/withdraw", first, "{}", 403)
	call(http.MethodGet, "http", base, admin, "same-origin", "", 403)
	for _, query := range []string{"?userId=0", "?userId=962&userId=963", "?ownerId=962", "?limit=101", "?offset=-1"} {
		get(base+query, admin, 400)
	}

	store := service.AgreementStore{DB: db, Scope: service.ClientKindExamClient}
	release := requireBuiltInAgreementRelease(t, db, service.ClientKindExamClient)
	seed := func(id int32, kind string) (string, string) {
		t.Helper()
		d, _, err := store.Enroll()
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Model(&d).Updates(map[string]any{"user_id": id, "client_kind": kind}).Error; err != nil {
			t.Fatal(err)
		}
		row := entity.AgreementConsent{DeviceID: d.ID, ReleaseID: release.ID, Version: release.Version,
			ClientKind: kind, UserID: &id, AcceptedAt: time.Now().UTC(), IP: "192.0.2.42"}
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
		return strconv.FormatInt(row.ID, 10), d.ID
	}
	firstRef, _ := seed(firstID, service.ClientKindExamClient)
	secondRef, secondDevice := seed(secondID, service.ClientKindExamClient)
	otherRef, _ := seed(secondID, service.ClientKindUnknown)

	type item struct {
		Ref      string `json:"consentRef"`
		UserID   int32  `json:"userId"`
		DeviceID string `json:"deviceId"`
		Epoch    int64  `json:"epoch"`
	}
	read := func(target string) ([]item, bool) {
		t.Helper()
		w := get(target, admin, 200)
		var result struct {
			Items []item `json:"items"`
			More  bool   `json:"more"`
		}
		if w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Items == nil {
			t.Fatalf("invalid admin list: %s", w.Body.String())
		}
		for _, excluded := range []string{"192.0.2.42", "proof", "token", "secret"} {
			if strings.Contains(w.Body.String(), excluded) {
				t.Fatalf("admin list exposed unneeded field %q", excluded)
			}
		}
		return result.Items, result.More
	}
	all, more := read(base)
	wantSecond := item{Ref: secondRef, UserID: secondID, DeviceID: secondDevice, Epoch: 0}
	if len(all) != 2 || more || all[0] != wantSecond || all[1].Ref != firstRef || all[1].UserID != firstID {
		t.Fatalf("active consent scope: %+v, more=%v", all, more)
	}
	if page, more := read(base + "?limit=1&offset=0"); !reflect.DeepEqual(page, all[:1]) || !more {
		t.Fatalf("first page: %+v, more=%v", page, more)
	}
	if page, more := read(base + "?limit=1&offset=1"); !reflect.DeepEqual(page, all[1:]) || more {
		t.Fatalf("second page: %+v, more=%v", page, more)
	}
	if rows, more := read(base + "?userId=963"); !reflect.DeepEqual(rows, []item{wantSecond}) || more {
		t.Fatalf("target filter: %+v, more=%v", rows, more)
	}

	body := func(ref string, epoch int) string { return fmt.Sprintf(`{"consentRef":%q,"epoch":%d}`, ref, epoch) }
	call(http.MethodPost, "https", base+"/withdraw", admin, "cross-site", body(secondRef, 0), 403)
	post(ownerBase+"/withdraw", first, body(secondRef, 0), 404)
	post(base+"/withdraw", admin, body(otherRef, 0), 404)
	post(base+"/withdraw", admin, body(secondRef, 1), 409)
	if w := post(base+"/withdraw", admin, body(secondRef, 0), 204); w.Body.Len() != 0 {
		t.Fatal("withdraw must have an empty 204")
	}
	post(base+"/withdraw", admin, body(secondRef, 0), 409)
	if rows, more := read(base); !reflect.DeepEqual(rows, all[1:]) || more {
		t.Fatalf("withdraw changed the wrong account: %+v, more=%v", rows, more)
	}
	get(ownerBase, second, 200)
	var decision entity.AgreementDecision
	if err := db.Where("device_id = ? AND release_id = ? AND epoch = 1", secondDevice, release.ID).Take(&decision).Error; err != nil ||
		decision.Action != "withdraw" || decision.UserID == nil || *decision.UserID != secondID {
		t.Fatalf("withdraw was not persisted against the target account: %+v %v", decision, err)
	}
	var audit []entity.Log
	if err := db.Where("module = ? AND user_id = ? AND action = ?", "agreement", adminID, 1).Find(&audit).Error; err != nil ||
		len(audit) != 1 || audit[0].CorrelationID != decision.RequestID || !strings.Contains(audit[0].OldAnswer, `"targetUserId":963`) {
		t.Fatalf("expected exactly one audit with admin actor and target: %+v %v", audit, err)
	}
	// A closure-pending account may still have a login session, but it may
	// not read or mutate another user's diagnostic consent.
	if err := db.Model(&entity.User{}).Where("id = ?", adminID).Update("status", "closure_pending").Error; err != nil {
		t.Fatal(err)
	}
	get(base, admin, 403)
	post(base+"/withdraw", admin, body(firstRef, 0), 403)
	if err := db.Model(&entity.User{}).Where("id = ?", adminID).Update("status", "enabled").Error; err != nil {
		t.Fatal(err)
	}
	// Logged-in sessions do not retain administrator access after a role change.
	if err := db.Model(&entity.User{}).Where("id = ?", adminID).Update("role", "user").Error; err != nil {
		t.Fatal(err)
	}
	get(base, admin, 403)
	post(base+"/withdraw", admin, body(firstRef, 0), 403)
}
