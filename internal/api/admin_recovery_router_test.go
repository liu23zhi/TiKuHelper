package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/controller"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/util"
)

// Exercise the same cookie and agreement paths as the browser, from a
// synthetic restricted address in a child process with its own SQLite file.
func TestAdminRecoveryLoginFromRestrictedNetwork(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	router, db := newHostAdmissionRouter(t)
	const password = "LocalFixtureOnly-07"
	hash, err := util.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	admin := entity.User{ID: 1321, Username: "fixture-recovery", Password: hash, Role: "admin", Status: "enabled", RegisterSource: "system"}
	member := entity.User{ID: 1322, Username: "fixture-member", Password: hash, Role: "user", Status: "enabled", RegisterSource: "system"}
	if err := db.Create([]entity.User{admin, member}).Error; err != nil {
		t.Fatal(err)
	}
	memberSession := util.GenerateJwtForUser(member.ID, member.Password)
	signWebUIForTest(t, router, member.ID, memberSession)
	if _, err := service.CreateBlacklistEntryWithDB(db, service.CreateBlacklistEntryInput{
		Kind: service.BlacklistKindIP, Pattern: "127.0.0.1", MatchType: service.BlacklistMatchExact,
		Reason: "synthetic restricted address", CreatedBy: admin.ID, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := service.SetBlacklistEnabledWithDB(db, true); err != nil {
		t.Fatal(err)
	}
	if err := service.ReloadDefaultBlacklistCache(db); err != nil {
		t.Fatal(err)
	}

	const entry = "/api/admin-login"
	const toggle = "/api/admin/blacklist-switch"
	webAccountRequest(t, router, "", http.MethodGet, "/api/public/register-status", nil, http.StatusForbidden)
	webAccountRequest(t, router, "", http.MethodPost, "/api/user/login", map[string]string{}, http.StatusForbidden)
	webAccountRequest(t, router, "", http.MethodGet, controller.AdminSessionPath, nil, http.StatusUnauthorized)
	for _, path := range []string{controller.AdminSessionPath, controller.AdminWebAgreementPath, toggle, "/api/blacklist"} {
		webAccountRequest(t, router, memberSession, http.MethodGet, path, nil, http.StatusForbidden)
	}
	const logoutPath = "/api/admin/logout"
	webAccountRequest(t, router, "", http.MethodPost, logoutPath, nil, http.StatusUnauthorized)
	webAccountRequest(t, router, memberSession, http.MethodPost, logoutPath, nil, http.StatusForbidden)

	// A newly published agreement must not prevent an administrator from
	// signing out. Logout still requires the authenticated, same-origin cookie.
	unsigned, err := service.IssueUserLoginJWTWithDB(db, &admin, "127.0.0.1", "")
	if err != nil {
		t.Fatal(err)
	}
	webAccountRequest(t, router, unsigned, http.MethodGet, toggle, nil, http.StatusForbidden)
	crossSite := httptest.NewRequest(http.MethodPost, "https://web-ui.example.test"+logoutPath, nil)
	crossSite.RemoteAddr = "127.0.0.1:5771"
	crossSite.Header.Set("Sec-Fetch-Site", "cross-site")
	crossSite.AddCookie(&http.Cookie{Name: "tiku_token", Value: unsigned})
	rejected := httptest.NewRecorder()
	router.ServeHTTP(rejected, crossSite)
	if rejected.Code != http.StatusForbidden {
		t.Fatalf("cross-site logout returned HTTP %d", rejected.Code)
	}
	webAccountRequest(t, router, unsigned, http.MethodGet, controller.AdminSessionPath, nil, http.StatusOK)
	logout := webAccountRequest(t, router, unsigned, http.MethodPost, logoutPath, nil, http.StatusOK)
	cleared := false
	for _, cookie := range logout.Result().Cookies() {
		if cookie.Name == "tiku_token" && cookie.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
		t.Fatal("administrator logout must clear the browser session cookie")
	}
	webAccountRequest(t, router, unsigned, http.MethodGet, controller.AdminSessionPath, nil, http.StatusUnauthorized)
	settings := webAccountRequest(t, router, "", http.MethodGet, entry, nil, http.StatusOK)
	var fields map[string]any
	if err := json.Unmarshal(settings.Body.Bytes(), &fields); err != nil || len(fields) != 4 ||
		fields["siteName"] == nil || fields["captchaProvider"] == nil || fields["captchaType"] == nil ||
		fields["captchaApiBaseUrl"] == nil || settings.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("expected only site name and public CAPTCHA settings")
	}
	// No password-only admission. The existing controller tests also exercise
	// the independent lockout and ordinary-user rejection.
	webAccountRequest(t, router, "", http.MethodPost, entry, map[string]string{
		"username": admin.Username, "password": password,
	}, http.StatusBadRequest)
	answer := sha256.Sum256([]byte("AB23CD"))
	challenge := entity.CaptchaChallenge{
		ChallengeID: "fixture-recovery-challenge", Scene: service.CaptchaSceneLoginPassword,
		AnswerHash: hex.EncodeToString(answer[:]), Status: service.CaptchaChallengeStatusPending,
		RequestIP: "127.0.0.1", ExpiresAt: time.Now().Add(time.Minute),
	}
	if err := db.Create(&challenge).Error; err != nil {
		t.Fatal(err)
	}
	captcha, err := service.VerifyCaptchaChallengeWithDB(db, challenge.ChallengeID, challenge.Scene, "AB23CD", challenge.RequestIP)
	if err != nil {
		t.Fatal(err)
	}
	login := webAccountRequest(t, router, "", http.MethodPost, entry, map[string]string{
		"username": admin.Username, "password": password, "captchaToken": captcha.Token,
	}, http.StatusOK)
	var token string
	for _, cookie := range login.Result().Cookies() {
		if cookie.Name == "tiku_token" {
			token = cookie.Value
		}
	}
	if token == "" {
		t.Fatal("administrator must receive a session cookie")
	}
	session := webAccountRequest(t, router, token, http.MethodGet, controller.AdminSessionPath, nil, http.StatusOK)
	fields = nil
	if json.Unmarshal(session.Body.Bytes(), &fields) != nil || fields["username"] != admin.Username ||
		fields["id"] != float64(admin.ID) || fields["role"] != "admin" || fields["status"] != "enabled" || len(fields) != 5 {
		t.Fatal("unexpected administrator session identity")
	}
	webAccountRequest(t, router, token, http.MethodGet, "/api/user/info", nil, http.StatusForbidden)
	webAccountRequest(t, router, token, http.MethodGet, toggle, nil, http.StatusForbidden)
	webAccountRequest(t, router, token, http.MethodGet, "/api/blacklist", nil, http.StatusForbidden)
	consent := webAccountRequest(t, router, token, http.MethodGet, controller.AdminWebAgreementPath, nil, http.StatusOK)
	var notice struct {
		UserID    int32
		Accepted  bool
		Agreement struct {
			Version string
			Hash    string `json:"content_hash"`
		}
	}
	if json.Unmarshal(consent.Body.Bytes(), &notice) != nil || notice.UserID != admin.ID ||
		notice.Accepted || notice.Agreement.Hash == "" {
		t.Fatal("administrator must explicitly accept the current web agreement")
	}
	webAccountRequest(t, router, token, http.MethodPost, controller.AdminWebAgreementPath, map[string]any{
		"userId": admin.ID, "version": notice.Agreement.Version, "content_hash": notice.Agreement.Hash,
	}, http.StatusOK)
	webAccountRequest(t, router, token, http.MethodGet, controller.AdminWebAgreementPath+"?scope=exam_client", nil, http.StatusBadRequest)
	webAccountRequest(t, router, token, http.MethodGet, "/api/blacklist", nil, http.StatusOK)
	webAccountRequest(t, router, token, http.MethodGet, "/api/system-settings", nil, http.StatusForbidden)
	webAccountRequest(t, router, token, http.MethodGet, toggle, nil, http.StatusOK)
	webAccountRequest(t, router, token, http.MethodPut, toggle, map[string]bool{"blacklistEnabled": false}, http.StatusOK)
	webAccountRequest(t, router, "", http.MethodGet, "/api/public/register-status", nil, http.StatusOK)
	webAccountRequest(t, router, token, http.MethodPost, logoutPath, nil, http.StatusOK)
	webAccountRequest(t, router, token, http.MethodGet, controller.AdminSessionPath, nil, http.StatusUnauthorized)
}
