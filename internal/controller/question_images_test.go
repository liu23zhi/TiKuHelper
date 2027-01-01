package controller

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/middleware"
	"github.com/itihey/tikuAdapter/internal/search"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/internal/testfixture/agreements"
	"github.com/itihey/tikuAdapter/pkg/model"
)

func fixturePNG(t *testing.T, value uint8) string {
	t.Helper()
	var buf bytes.Buffer
	img := image.NewGray(image.Rect(0, 0, 2, 2))
	img.SetGray(0, 0, color.Gray{Y: value})
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestInlineQuestionImageAgreementAndTransport(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newSearchControllerTestDB(t)
	agreements.Publish(t, db)
	token := seedControllerAccessToken(t, db, "question-image-test")
	user := entity.User{}
	if err := db.First(&user, token.UserID).Error; err != nil {
		t.Fatal(err)
	}
	store := service.AgreementStore{DB: db, Scope: service.ClientKindExtension}
	release, err := store.Current()
	if err != nil {
		t.Fatal(err)
	}
	_, secret, err := store.Enroll()
	if err != nil {
		t.Fatal(err)
	}
	const device = "test-browser-image-device"
	cred := service.AgreementCredentials{IP: "127.0.0.1", Secret: secret}
	epoch := int64(0)
	decide := func(action string) {
		t.Helper()
		state, e := store.ApplyDecision(cred, service.AgreementDecisionInput{Version: release.Version, ContentHash: service.AgreementContentHash(release.Body), Epoch: &epoch, RequestID: uuid.NewString(), Action: action})
		if e != nil {
			t.Fatal(e)
		}
		epoch = state.Epoch
	}
	ctx := func(method, path, body string) (*gin.Context, *httptest.ResponseRecorder) {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(method, path, strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Request.Header.Set("X-Client-Mode", store.Scope)
		c.Request.Header.Set(middleware.DeviceIDHeader, device)
		c.Request.Header.Set("Authorization", "Bearer "+token.TokenValue)
		c.Set("user", &user)
		return c, w
	}
	checkVersion := func(want int) {
		t.Helper()
		c, w := ctx(http.MethodGet, "/api/search/health", "")
		GetSearchTaskHealth(c)
		var r searchTaskResponse
		if json.Unmarshal(w.Body.Bytes(), &r) != nil || r.ImageEvidenceVersion != want {
			t.Fatalf("image capability got %s want %d", w.Body.String(), want)
		}
	}
	checkVersion(0)
	decide("accept")
	auth := cred
	auth.Authorization = "Bearer " + token.TokenValue
	auth.BusinessDevice = device
	if _, err = store.DecisionStatus(auth); err != nil {
		t.Fatal(err)
	}
	checkVersion(2)
	pngText := fixturePNG(t, 11)
	shot := fixturePNG(t, 66)
	body := `{"question":"计算","type":0,"options":["A. 甲","B. 乙"],"questionEvidence":{"version":2,"stemImages":[{"url":"https://example.invalid/1.png","base64":"` + pngText + `"}]}}`
	retry := strings.TrimSuffix(body, "}}") + `,"questionScreenshot":{"base64":"` + shot + `"}}}`
	requests := make(chan model.SearchRequest, 4)
	withStubSearchDependencies(t, (&stubSearchClient{}).SearchAnswer,
		func(string, string, url.Values) (resolvedSearchRequestContext, error) {
			return resolvedSearchRequestContext{UserID: user.ID, AccessTokenID: token.ID, SearchMode: searchModeAI, RequestID: uuid.NewString(), AIConfig: service.AISearchRequestConfig{BaseURL: "https://example.invalid", APIKey: "test", Model: "fixture"}}, nil
		}, nil,
		func(_ resolvedSearchRequestContext, req model.SearchRequest) ([][]string, search.AISearchUsage, error) {
			requests <- req
			return [][]string{{"甲"}}, search.AISearchUsage{}, nil
		}, func() {
			c, w := ctx("POST", "/api/search?use=ai&noRecord=1", body)
			Search(c)
			if w.Code != 200 || strings.Contains(w.Body.String(), pngText) {
				t.Fatalf("search: %d", w.Code)
			}
			c, w = ctx("POST", "/api/search/tasks?use=ai&noRecord=1", retry)
			CreateSearchTask(c)
			var task searchTaskResponse
			if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &task) != nil || waitForSearchTask(t, user.ID, task.TaskID).Status != searchTaskStatusSucceeded {
				t.Fatalf("async search: %d, %s", w.Code, w.Body.String())
			}

		})
	if len(requests) != 2 {
		t.Fatalf("image requests %d", len(requests))
	}
	a, b := <-requests, <-requests
	if a.QuestionEvidence.StemImages[0].Base64 != pngText || a.QuestionEvidence.StemImages[0].SHA256 == "" || a.QuestionEvidence.QuestionScreenshot != nil || b.QuestionEvidence.QuestionScreenshot.Base64 != shot {
		t.Fatal("lost or leaked image evidence")
	}
	if a.ImageLookupQuestion("计算") == b.ImageLookupQuestion("计算") {
		t.Fatal("local question identity lost screenshot")
	}
	initialKey, _, ok := buildSearchResultCacheKey(resolvedSearchRequestContext{}, a, "")
	retryKey, _, retryOK := buildSearchResultCacheKey(resolvedSearchRequestContext{}, b, "")
	if !ok || !retryOK || initialKey == retryKey {
		t.Fatal("same cache key")
	}
	original := runAIFallbackService
	defer func() { runAIFallbackService = original }()
	runAIFallbackService = func(req model.SearchRequest) service.AIFallbackResult {
		requests <- req
		return service.BuildAIFallbackUnavailableResult()
	}
	c, w := ctx("POST", "/api/ai-fallback?noRecord=1", retry)
	AIFallback(c)
	if w.Code != 200 || len(requests) != 1 || (<-requests).QuestionEvidence.QuestionScreenshot.Base64 != shot {
		t.Fatalf("fallback status %d", w.Code)
	}
	c, w = ctx("POST", "/api/ai-fallback/tasks?noRecord=1", retry)
	CreateAIFallbackTask(c)
	var task aiFallbackTaskResponse
	if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &task) != nil {
		t.Fatalf("async fallback: %d", w.Code)
	}
	eventuallyAIFallbackTaskStatus(t, defaultAIFallbackTaskStore, task.TaskID, user.ID, aiFallbackTaskStatusFailed)
	if len(requests) != 1 || (<-requests).QuestionEvidence.QuestionScreenshot.Base64 != shot {
		t.Fatal("lost async fallback screenshot")
	}
	var logs []entity.Log
	if err = db.Find(&logs).Error; err != nil || len(logs) < 4 {
		t.Fatalf("audit rows: %d %v", len(logs), err)
	}
	for _, l := range logs {
		data, _ := json.Marshal(l)
		if bytes.Contains(data, []byte("iVBOR")) {
			t.Fatal("raw image leaked to audit")
		}
	}
	if strings.Contains(imageSafeSearchBody(retry), "iVBOR") {
		t.Fatal("image leaked in unauthorized response")
	}
	decide("withdraw")
	checkVersion(0)
	c, w = ctx("POST", "/api/ai-fallback", retry)
	AIFallback(c)
	if w.Code != 403 || len(requests) != 0 {
		t.Fatal("withdrawn installation reached AI")
	}
}
