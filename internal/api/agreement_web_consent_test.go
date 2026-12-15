package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/controller"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/util"
)

func TestWebAgreementConsentSeparatesBrowserAccountAndDevice(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	_, db := newHostAdmissionRouter(t)
	r := gin.New()
	if err := r.SetTrustedProxies(nil); err != nil {
		t.Fatal(err)
	}
	r.Use(controller.ScriptHostBoundary(db), controller.AgreementSourcePolicy([]string{"192.0.2.9"}, false))
	SetAPIRouter(r)
	const anonymousPath = "/api/agreements/web-consent"
	const accountPath = "/api/user/agreement"
	const site = "https://web-consent.fixture.invalid"
	const a, b int32 = 751, 752
	for _, id := range []int32{a, b} {
		u := entity.User{ID: id, Username: map[int32]string{a: "web-owner-a", b: "web-owner-b"}[id], Status: "enabled", Role: "user", Password: "fixture-credential-hash"}
		if err := db.Create(&u).Error; err != nil {
			t.Fatal(err)
		}
	}
	authCookie := func(id int32) *http.Cookie {
		return &http.Cookie{Name: "tiku_token", Value: util.GenerateJwtForUser(id, "fixture-credential-hash")}
	}
	type webResponse struct {
		Agreement *struct {
			Version string `json:"version"`
			Body    string `json:"body"`
			Hash    string `json:"content_hash"`
		} `json:"agreement"`
		UserID     int32     `json:"userId"`
		Accepted   bool      `json:"accepted"`
		AcceptedAt time.Time `json:"acceptedAt"`
		AcceptedIP *string   `json:"acceptedIp"`
	}
	peer, forwarded := "192.0.2.10:1234", "198.51.100.44"
	call := func(method, path, body, origin string, want int, cookies ...*http.Cookie) (webResponse, *http.Response) {
		t.Helper()
		req := httptest.NewRequest(method, site+path, strings.NewReader(body))
		req.RemoteAddr = peer
		req.Header.Set("X-Forwarded-For", forwarded)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if method == http.MethodPost {
			req.Header.Set("Content-Type", "application/json")
		}
		for _, cookie := range cookies {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s got HTTP %d, want %d: %s", method, path, w.Code, want, w.Body.String())
		}
		var out webResponse
		if want == http.StatusOK && (w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &out) != nil) {
			t.Fatalf("invalid response headers %v, body %s", w.Header(), w.Body.String())
		}
		return out, w.Result()
	}
	get := func(path string, cookies ...*http.Cookie) webResponse {
		t.Helper()
		out, _ := call(http.MethodGet, path, "", "", http.StatusOK, cookies...)
		return out
	}

	initial, err := (service.AgreementStore{DB: db, Scope: service.AgreementWebUI}).Current()
	if err != nil || initial.Body != service.AgreementTemplate(service.AgreementWebUI).Body {
		t.Fatal("missing WebUI terms", err)
	}
	wantInitial := func(view webResponse, userID int32) {
		t.Helper()
		if view.Agreement == nil || view.Agreement.Version != initial.Version ||
			view.Agreement.Body != initial.Body || view.Agreement.Hash != service.AgreementContentHash(initial.Body) ||
			view.UserID != userID || view.Accepted || !view.AcceptedAt.IsZero() || view.AcceptedIP != nil {
			t.Fatalf("first visit must show the exact built-in notice without assuming consent (user=%d)", userID)
		}
	}
	wantInitial(get(anonymousPath), 0)
	wantInitial(get(accountPath, authCookie(a)), a)
	call(http.MethodPost, accountPath, "{}", site, http.StatusUnauthorized)

	store := service.AgreementStore{DB: db, Scope: service.AgreementWebUI}
	publish := func(version, body string) entity.AgreementRelease {
		t.Helper()
		draft, err := store.SaveDraft(0, 0, entity.AgreementContent{Version: version, Summary: "Web consent fixture", Body: body})
		if err != nil {
			t.Fatal(err)
		}
		release, err := store.Publish(draft.ID, draft.Revision)
		if err != nil {
			t.Fatal(err)
		}
		return release
	}
	one := publish("web-fixture-1", "示例协议正文一")
	view := get(anonymousPath)
	if view.Accepted || view.Agreement == nil || view.Agreement.Version != one.Version || view.Agreement.Body != one.Body || view.Agreement.Hash != service.AgreementContentHash(one.Body) {
		t.Fatalf("first visit didn't display the exact published document: %#v", view)
	}
	input, err := json.Marshal(map[string]string{"version": one.Version, "content_hash": view.Agreement.Hash})
	if err != nil {
		t.Fatal(err)
	}
	count := func(table, query string, args ...any) int64 {
		t.Helper()
		var n int64
		if err := db.Table(table).Where(query, args...).Count(&n).Error; err != nil {
			t.Fatal(err)
		}
		return n
	}
	call(http.MethodPost, anonymousPath, string(input), "https://cross-site.invalid", http.StatusForbidden)
	if count("agreement_web_consents", "1=1") != 0 {
		t.Fatal("viewing/sending cross-origin generated a receipt")
	}
	badHash := strings.Repeat("0", 64)
	call(http.MethodPost, anonymousPath, strings.ReplaceAll(string(input), view.Agreement.Hash, badHash), site, http.StatusConflict)
	anon, resp := call(http.MethodPost, anonymousPath, string(input), site, http.StatusOK)
	cookies := resp.Cookies()
	if !anon.Accepted || anon.AcceptedAt.IsZero() || len(cookies) != 1 || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteStrictMode || cookies[0].Path != anonymousPath || cookies[0].Domain != "" || cookies[0].MaxAge <= 0 {
		t.Fatalf("anonymous receipt/cookie incorrect: %#v (cookies=%d)", anon, len(cookies))
	}
	browser := cookies[0]
	if again := get(anonymousPath, browser); !again.Accepted || !again.AcceptedAt.Equal(anon.AcceptedAt) || again.AcceptedIP != nil {
		t.Fatal("same browser failed to restore its recorded consent")
	}
	anonRetry, retryResponse := call(http.MethodPost, anonymousPath, string(input), site, http.StatusOK, browser)
	if !anonRetry.AcceptedAt.Equal(anon.AcceptedAt) || len(retryResponse.Cookies()) != 0 {
		t.Fatal("anonymous acceptance retry must preserve the existing receipt")
	}
	if other := get(anonymousPath); other.Accepted {
		t.Fatal("fresh browser inherited consent")
	}
	if account := get(accountPath, authCookie(a), browser); account.Accepted || account.UserID != a {
		t.Fatal("account inherited the anonymous browser consent")
	}
	accountInput := fmt.Sprintf(`{"version":%q,"content_hash":%q,"userId":%d}`, one.Version, view.Agreement.Hash, a)
	call(http.MethodPost, accountPath, accountInput, site, http.StatusConflict, authCookie(b), browser) // Session changed underneath the open dialog.
	call(http.MethodPost, anonymousPath, accountInput, site, http.StatusBadRequest, browser)
	account, _ := call(http.MethodPost, accountPath, accountInput, site, http.StatusOK, authCookie(a), browser)
	peer, forwarded = "192.0.2.9:1234", "2001:DB8::31"
	retry, _ := call(http.MethodPost, accountPath, accountInput, site, http.StatusOK, authCookie(a), browser)
	ownerRead := get(accountPath, authCookie(a))
	otherRead := get(accountPath+"?userId=751", authCookie(b), browser)
	if !account.Accepted || !account.AcceptedAt.Equal(retry.AcceptedAt) || !ownerRead.Accepted || !ownerRead.AcceptedAt.Equal(account.AcceptedAt) ||
		otherRead.Accepted || otherRead.AcceptedIP != nil || !otherRead.AcceptedAt.IsZero() {
		t.Fatal("account acceptance is not owner-scoped and idempotent")
	}
	if ownerRead.AcceptedIP == nil || *ownerRead.AcceptedIP != "192.0.2.10" {
		t.Fatalf("expected first direct source (not spoofed, retry or GET source); acceptedIp=%v", ownerRead.AcceptedIP)
	}
	if account.AcceptedIP == nil || retry.AcceptedIP == nil || *account.AcceptedIP != *ownerRead.AcceptedIP || *retry.AcceptedIP != *ownerRead.AcceptedIP {
		t.Fatal("account acceptance and replay must return the persisted IP")
	}
	if anon.AcceptedIP != nil || anonRetry.AcceptedIP != nil || get(anonymousPath, authCookie(a), browser).AcceptedIP != nil {
		t.Fatal("account consent IP leaked to the anonymous route")
	}
	if count("agreement_web_consents", "release_id = ? AND user_id IS NULL", one.ID) != 1 ||
		count("agreement_web_consents", "release_id = ? AND user_id = ?", one.ID, a) != 1 ||
		count("agreement_devices", "1=1") != 0 || count("agreement_consents", "1=1") != 0 || count("agreement_decisions", "1=1") != 0 {
		t.Fatal("receipts are not isolated from device and diagnostics consent")
	}

	two := publish("web-fixture-2", "示例协议正文二")
	if newer := get(anonymousPath, browser); newer.Agreement == nil || newer.Agreement.Version != two.Version || newer.Accepted {
		t.Fatal("browser inherited consent across release change")
	}
	if newer := get(accountPath, authCookie(a)); newer.Agreement == nil || newer.Agreement.Version != two.Version || newer.Accepted || newer.AcceptedIP != nil || !newer.AcceptedAt.IsZero() {
		t.Fatal("account inherited consent across release change")
	}
	call(http.MethodPost, anonymousPath, string(input), site, http.StatusConflict, browser)
	call(http.MethodPost, accountPath, accountInput, site, http.StatusConflict, authCookie(a))
	if err := db.Create(&entity.UserBan{UserID: b, Reason: "isolated Web consent fixture", BannedAt: time.Now().UTC()}).Error; err != nil {
		t.Fatal(err)
	}
	if banned := get(accountPath, authCookie(b)); banned.Agreement == nil || banned.Accepted || banned.UserID != b {
		t.Fatal("agreement gate must not block banned users from their permitted appeal")
	}
	call(http.MethodGet, "/api/access-tokens", "", "", http.StatusForbidden, authCookie(b))
	if count("agreement_web_consents", "release_id = ?", two.ID) != 0 {
		t.Fatal("stale submission recorded acceptance of an unseen document")
	}
	secondInput := fmt.Sprintf(`{"version":%q,"content_hash":%q,"userId":%d}`, two.Version, service.AgreementContentHash(two.Body), a)
	call(http.MethodPost, accountPath, secondInput, site, http.StatusOK, authCookie(a))
	if view := get(accountPath, authCookie(a)); view.AcceptedIP == nil || *view.AcceptedIP != "2001:db8::31" {
		t.Fatalf("trusted proxy IPv6 was not recorded: %+v", view)
	}
	three := publish("web-fixture-3", "示例协议正文三")
	thirdInput := fmt.Sprintf(`{"version":%q,"content_hash":%q,"userId":%d}`, three.Version, service.AgreementContentHash(three.Body), a)
	forwarded = "198.51.100.44, 198.51.100.45"
	call(http.MethodPost, accountPath, thirdInput, site, http.StatusOK, authCookie(a))
	forwarded = "2001:db8::31"
	thirdRetry, _ := call(http.MethodPost, accountPath, thirdInput, site, http.StatusOK, authCookie(a))
	if view := get(accountPath, authCookie(a)); !view.Accepted || view.AcceptedAt.IsZero() ||
		view.AcceptedIP != nil || thirdRetry.AcceptedIP != nil || !view.AcceptedAt.Equal(thirdRetry.AcceptedAt) {
		t.Fatalf("a verified consent must still work without a provable client IP: %+v", view)
	}
	if err := service.PurgeExpiredWebAgreementReceipts(db, time.Now().UTC().Add(31*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if count("agreement_web_consents", "user_id IS NULL") != 0 ||
		count("agreement_web_consents", "user_id = ?", a) != 3 {
		t.Fatal("expiry must remove only browser receipts")
	}
	t.Log("startup notice offered without consent; pre-login receipt=1; saved browser accepted; first account independent and recorded once; other account=false; banned appeal prerequisites preserved; stale=409; device/diagnostic rows=0; expiry purges only browser receipt")
}
