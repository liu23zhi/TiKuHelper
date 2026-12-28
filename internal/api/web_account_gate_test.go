package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/controller"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/util"
)

func webAccountRequest(t *testing.T, router http.Handler, token, method, path string, body any, want int) *httptest.ResponseRecorder {
	t.Helper()
	const origin = "https://web-ui.example.test"
	var payload []byte
	if body != nil {
		var err error
		payload, err = json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, origin+path, bytes.NewReader(payload))
	req.RemoteAddr = "127.0.0.1:5771"
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)
	}
	if token != "" {
		req.AddCookie(&http.Cookie{Name: "tiku_token", Value: token})
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != want {
		var failure struct{ Code string }
		_ = json.Unmarshal(w.Body.Bytes(), &failure)
		t.Fatalf("%s %s returned HTTP %d (%s), want %d", method, path, w.Code, failure.Code, want)
	}
	return w
}

// Explicit fixture action. Neither creating a user nor constructing an
// authenticated request accepts anything on behalf of the account.
func signWebUIForTest(t *testing.T, router http.Handler, userID int32, token string) {
	t.Helper()
	const path = controller.WebAgreementAccountPath
	w := webAccountRequest(t, router, token, http.MethodGet, path, nil, http.StatusOK)
	var current struct {
		UserID    int32
		Agreement struct {
			Version, Body string
			Hash          string `json:"content_hash"`
		}
	}
	if json.Unmarshal(w.Body.Bytes(), &current) != nil || current.UserID != userID || current.Agreement.Version == "" ||
		current.Agreement.Body == "" || current.Agreement.Hash != service.AgreementContentHash(current.Agreement.Body) {
		t.Fatal("missing current WebUI notice for the expected fixture account")
	}
	w = webAccountRequest(t, router, token, http.MethodPost, path, map[string]any{
		"userId": userID, "version": current.Agreement.Version, "content_hash": current.Agreement.Hash,
	}, http.StatusOK)
	var receipt struct {
		UserID   int32
		Accepted bool
		Version  string
		Hash     string `json:"content_hash"`
	}
	if json.Unmarshal(w.Body.Bytes(), &receipt) != nil || !receipt.Accepted || receipt.UserID != userID ||
		receipt.Version != current.Agreement.Version || receipt.Hash != current.Agreement.Hash {
		t.Fatal("WebUI approval was not confirmed for the current publication")
	}
}

func TestWebLoginAndProtectedWritesRequireCurrentWebUIOnly(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	router, db := newHostAdmissionRouter(t)
	const password = "OwnedFixture17!"
	hash, err := util.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	user := entity.User{ID: 1754, Username: "web-gate-user", Password: hash, Status: "enabled", Role: "user", RegisterSource: "system"}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	answer := sha256.Sum256([]byte("AB23CD"))
	challenge := entity.CaptchaChallenge{ChallengeID: "web-gate-fixture", Scene: service.CaptchaSceneLoginPassword,
		AnswerHash: hex.EncodeToString(answer[:]), Status: service.CaptchaChallengeStatusPending, RequestIP: "127.0.0.1",
		ExpiresAt: time.Now().Add(time.Minute)}
	if err := db.Create(&challenge).Error; err != nil {
		t.Fatal(err)
	}
	captcha, err := service.VerifyCaptchaChallengeWithDB(db, challenge.ChallengeID, challenge.Scene, "AB23CD", challenge.RequestIP)
	if err != nil {
		t.Fatal(err)
	}
	login := webAccountRequest(t, router, "", http.MethodPost, "/api/user/login", map[string]string{
		"username": user.Username, "password": password, "captchaToken": captcha.Token,
	}, http.StatusOK)
	var token string
	for _, cookie := range login.Result().Cookies() {
		if cookie.Name == "tiku_token" {
			token = cookie.Value
		}
	}
	if token == "" {
		t.Fatal("login must be available before WebUI acceptance")
	}
	const path = "/api/user/device-limit"
	write := func(limit, want int) {
		t.Helper()
		w := webAccountRequest(t, router, token, http.MethodPut, path, map[string]int{"limit": limit}, want)
		if want == http.StatusForbidden {
			var got struct{ Code, ClientKind string }
			if json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Code != "agreement_required" || got.ClientKind != "webui" {
				t.Fatal("missing WebUI recheck instruction")
			}
		}
	}
	webAccountRequest(t, router, token, http.MethodGet, "/api/user/session", nil, http.StatusOK)
	write(1, http.StatusForbidden)
	signWebUIForTest(t, router, user.ID, token)
	write(1, http.StatusOK)
	publish := func(scope string) {
		t.Helper()
		store := service.AgreementStore{DB: db, Scope: scope}
		draft, err := store.SaveDraft(0, 0, entity.AgreementContent{Version: "fixture-v2", Summary: scope, Body: "New terms for " + scope})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.Publish(draft.ID, draft.Revision); err != nil {
			t.Fatal(err)
		}
	}
	for _, other := range []string{service.ClientKindExtension, service.AgreementNativeBrowser, service.ClientKindExamClient} {
		publish(other)
		webAccountRequest(t, router, token, http.MethodGet, path, nil, http.StatusOK)
	}
	publish(service.AgreementWebUI)
	write(0, http.StatusForbidden)
	webAccountRequest(t, router, token, http.MethodGet, "/api/user/session", nil, http.StatusOK)
	webAccountRequest(t, router, token, http.MethodPost, controller.WebAgreementAccountPath, map[string]any{
		"userId": user.ID, "version": "fixture-v2", "content_hash": service.AgreementContentHash("New terms for exam_client"),
	}, http.StatusConflict)
	write(0, http.StatusForbidden)
	signWebUIForTest(t, router, user.ID, token)
	var saved int32
	if err := db.Table("users").Where("id = ?", user.ID).Select("device_limit_override").Scan(&saved).Error; err != nil || saved != 1 {
		t.Fatal("a denied write was applied before or during re-acceptance")
	}
	write(0, http.StatusOK)
}

func TestScriptCreationRequiresTheCurrentExamNoticeAfterPublication(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	router, db := newHostAdmissionRouter(t)
	phone, wechat, bound := "13700001755", "exam-notice-fixture", time.Now()
	actor := entity.User{ID: 1755, Username: "exam-notice-admin", Password: "synthetic", Role: "admin",
		Status: "enabled", Balance: 300, Phone: &phone, PhoneBoundAt: &bound, WechatID: &wechat, WechatBoundAt: &bound}
	if err := db.Create(&actor).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := service.UploadScriptVersionWithDB(db, actor, "fixture", "fixture.exe", []byte("MZfixture"), true); err != nil {
		t.Fatal(err)
	}
	token := util.GenerateJwtForUser(actor.ID, actor.Password)
	signWebUIForTest(t, router, actor.ID, token)
	const scripts = "/api/scripts"
	const exam = "/api/user/agreement?scope=exam_client"
	const drafts = "/api/admin/agreements/drafts"
	read := func(path string) service.ScriptAgreementAcceptance {
		t.Helper()
		out := webAccountRequest(t, router, token, http.MethodGet, path, nil, http.StatusOK)
		var data struct {
			UserID    int32
			Accepted  bool
			Agreement service.ScriptAgreementAcceptance
		}
		if json.Unmarshal(out.Body.Bytes(), &data) != nil || data.UserID != actor.ID ||
			data.Accepted != (path == controller.WebAgreementAccountPath) || data.Agreement.ContentHash == "" {
			t.Fatal("the account and script signing obligations must remain distinct")
		}
		data.Agreement.Accepted = true
		return data.Agreement
	}
	create := func(notice service.ScriptAgreementAcceptance, want int) int32 {
		t.Helper()
		out := webAccountRequest(t, router, token, http.MethodPost, scripts, map[string]any{
			"name": "owned-exam-instruction", "agreement": notice,
		}, want)
		var result struct {
			ID   int32
			Code string
		}
		if json.Unmarshal(out.Body.Bytes(), &result) != nil || (want == http.StatusConflict && result.Code != "SCRIPT_AGREEMENT_REQUIRED") ||
			(want == http.StatusOK && result.ID <= 0) {
			t.Fatal("wrong script signing result")
		}
		return result.ID
	}
	web, first := read(controller.WebAgreementAccountPath), read(exam)
	if web.Version != "v1.0" || first.Version != service.ImageAgreementVersion || web.ContentHash == first.ContentHash {
		t.Fatal("expected independent WebUI and image-enabled exam notices")
	}
	create(web, http.StatusConflict)
	web.Version = first.Version
	create(web, http.StatusConflict)
	oldID := create(first, http.StatusOK)
	saved := webAccountRequest(t, router, token, http.MethodPost, drafts+"?scope=exam_client",
		map[string]any{"revision": 0, "version": "exam-fixture-v2", "summary": "exam", "body": "Revised exam terms"}, http.StatusOK)
	var draft entity.AgreementDraft
	if json.Unmarshal(saved.Body.Bytes(), &draft) != nil || draft.ID == 0 || draft.Revision == 0 {
		t.Fatal("missing exam draft receipt")
	}
	webAccountRequest(t, router, token, http.MethodPost, fmt.Sprintf("%s/%d/publish?scope=exam_client", drafts, draft.ID),
		map[string]int64{"revision": draft.Revision}, http.StatusOK)
	create(first, http.StatusConflict)
	freshID := create(read(exam), http.StatusOK)
	out := webAccountRequest(t, router, token, http.MethodGet, scripts, nil, http.StatusOK)
	var rows []service.ScriptListItem
	if json.Unmarshal(out.Body.Bytes(), &rows) != nil || len(rows) != 2 || rows[0].ID != freshID || !rows[0].AgreementSigned ||
		rows[1].ID != oldID || rows[1].AgreementSigned || rows[1].Command != "" || rows[1].CompatibilityCommand != "" || rows[1].DownloadURL != "" {
		t.Fatal("only the newly signed script should retain current authorization")
	}
}
