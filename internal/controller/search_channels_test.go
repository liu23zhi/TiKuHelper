package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/search"
	"github.com/itihey/tikuAdapter/internal/service"
	pkgerrors "github.com/itihey/tikuAdapter/pkg/errors"
	"github.com/itihey/tikuAdapter/pkg/model"
	"github.com/itihey/tikuAdapter/pkg/util"
	"gorm.io/gorm"
)

// Exercise the real dispatcher, custom transport, AI stream, bank budget,
// automatic collection, cache and wallet transaction. No remote network.
func TestSearchChannelPlanMixedChargesAndLocalShortCircuit(t *testing.T) {
	db := newSearchControllerTestDB(t)
	exerciseMixedChannelBilling(t, db, seedControllerAccessToken(t, db, "channel-owner"), 100, 0)
}

func exerciseMixedChannelBilling(t *testing.T, db *gorm.DB, token entity.AccessToken, principal, gift float64) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	t.Setenv("TIKU_ALLOW_PRIVATE_OUTBOUND", "true")
	previous := resolveSearchRequestContext
	resolveSearchRequestContext = func(_ context.Context, auth, ip string, q url.Values) (resolvedSearchRequestContext, error) {
		return resolveSearchRequestContextWithDB(db, auth, ip, q)
	}
	t.Cleanup(func() { resolveSearchRequestContext = previous; invalidateSearchResultCaches("") })
	invalidateSearchResultCaches("")
	var channelCalls, modelCalls atomic.Int32
	var first string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/a" || r.URL.Path == "/b" {
			channelCalls.Add(1)
			if r.Header.Get("Authorization") != "channel-test-secret" {
				t.Error("custom credentials missing")
			}
			if r.URL.Query().Get("q") == "无结果" {
				fmt.Fprint(w, `{"data":[]}`)
				return
			}
			fmt.Fprint(w, `{"data":["4"]}`)
			return
		}
		count := modelCalls.Add(1)
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "channel-test-secret") || strings.Contains(string(body), "${question}") {
			t.Error("model saw private template")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		item := map[string]any{"type": "message", "role": "assistant", "id": "answer", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": `{"answers":["4"]}`}}}
		if count <= 2 {
			query := "无结果"
			if count == 2 {
				query = "有结果"
			}
			args, _ := json.Marshal(map[string]any{"provider": first, "question": query, "options": []string{}, "type": -1})
			item = map[string]any{"type": "function_call", "id": fmt.Sprintf("fc_%d", count), "call_id": fmt.Sprintf("call_%d", count), "name": "tiku_search", "arguments": string(args), "status": "completed"}
		}
		event := func(name string, payload map[string]any) {
			data, _ := json.Marshal(payload)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, data)
		}
		event("response.output_item.done", map[string]any{"output_index": 0, "item": item})
		event("response.completed", map[string]any{"response": map[string]any{"id": fmt.Sprintf("resp_%d", count), "status": "completed", "output": []any{item}, "usage": map[string]any{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2}}})
	}))
	defer server.Close()
	on, off := true, false
	if _, err := service.UpdateSearchAccountConfigWithDB(db, "buguake", service.UpdateSearchAccountConfigInput{CallEnabled: &off}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.UpdateSearchAccountConfigWithDB(db, "local", service.UpdateSearchAccountConfigInput{CallEnabled: &on, AICallEnabled: &off, FlatPrice: .003}); err != nil {
		t.Fatal(err)
	}
	for i, label := range []string{"a", "b"} {
		var input service.UpdateSearchAccountConfigInput
		raw := fmt.Sprintf(`{"providerLabel":%q,"confirmedOrigin":%q,"template":{"method":"GET","url":%q,"headers":[{"key":"Authorization","value":"channel-test-secret"}],"answer":"data"}}`, label, server.URL, server.URL+"/"+label+"?q=${question}")
		if err := json.Unmarshal([]byte(raw), &input); err != nil {
			t.Fatal(err)
		}
		v, err := service.CreateSearchAccountConfigWithDB(db, input)
		if err != nil || v.CallEnabled || v.AICallEnabled {
			t.Fatalf("new row should be disabled: %+v %v", v, err)
		}
		input.CallEnabled = &on
		input.FlatPrice = .01 * float64(i+1)
		if i == 0 {
			first = v.Provider
			price := .005
			limit := 2
			input.AICallEnabled = &on
			input.AIFlatPrice = &price
			input.AIMaxCallsPerQuestion = &limit
		}
		if _, err := service.UpdateSearchAccountConfigWithDB(db, v.Provider, input); err != nil {
			t.Fatal(err)
		}
	}
	// Supply our own model credentials. Bank fees are still owed and all
	// three model rounds remain exempt from the system model tariff.
	target := "/api/search?url=" + url.QueryEscape(server.URL) + "&key=client-model-secret&model=fixture"
	const body = `{"question":"2+2=?","options":["4","5"],"courseName":"数学","type":0,"deepThinking":true}`
	for i := 0; i < 2; i++ {
		resp := performSearchRequest(t, target, body, "Basic channel-owner")
		if resp.Answer.AnswerText != "4" {
			t.Fatalf("unexpected response: %+v", resp)
		}
	}
	if channelCalls.Load() != 4 || modelCalls.Load() != 3 {
		t.Fatalf("expected two direct and two AI lookups without duplicate work, got channels=%d model=%d", channelCalls.Load(), modelCalls.Load())
	}
	var bills []entity.BillingRecord
	if err := db.Where("user_id = ? AND type = ?", token.UserID, searchBillingRecordTypeNormal).Order("id").Find(&bills).Error; err != nil {
		t.Fatal(err)
	}
	if len(bills) != 3 || bills[0].Amount != .01 || bills[1].Amount != .02 || bills[2].Amount != .005 || bills[2].Provider != "tiku_search" || !strings.Contains(bills[2].UnitPriceSnapshot, "channel="+first) {
		t.Fatalf("bad mixed bill: %+v", bills)
	}
	var user entity.User
	if err := db.First(&user, token.UserID).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.First(&token, token.ID).Error; err != nil {
		t.Fatal(err)
	}
	if util.RoundMoney(user.Balance) != util.RoundMoney(principal+gift-.035) || user.GiftBalance != 0 || token.TotalAmountUsed != .035 ||
		util.RoundMoney(bills[0].GiftCharged+bills[1].GiftCharged+bills[2].GiftCharged) != gift ||
		util.RoundMoney(bills[0].PrincipalCharged+bills[1].PrincipalCharged+bills[2].PrincipalCharged) != util.RoundMoney(.035-gift) {
		t.Fatalf("principal=%v gift=%v used=%v", user.Balance, user.GiftBalance, token.TotalAmountUsed)
	}
	// Simulate a lost acknowledgement and retry the same settled batch.
	retry := searchBillingContext{UserID: token.UserID, AccessTokenID: token.ID, RequestID: bills[0].RequestID,
		UsedDefaultAccount: bills[0].UsedDefaultAccount, ClientIP: bills[0].ClientIP, DeepThinking: true, AIRoute: bills[0].SearchMode}
	var charges []searchBillingCharge
	for _, bill := range bills {
		charges = append(charges, searchBillingCharge{Provider: bill.Provider, Snapshot: bill.UnitPriceSnapshot, Amount: bill.Amount})
	}
	if queued, err := persistSearchBillingRecordsWithRetry(db, retry, charges, nil); err != nil || queued {
		t.Fatalf("retry queued=%t err=%v", queued, err)
	}
	charges[0].Amount += .01
	if err := persistSearchBillingRecordsWithDB(db, retry, charges); !errors.Is(err, errSearchBillingRetryConflict) {
		t.Fatalf("accepted changed retry: %v", err)
	}
	if err := db.First(&token, token.ID).Error; err != nil || token.TotalAmountUsed != .035 {
		t.Fatalf("replay changed quota %v err=%v", token.TotalAmountUsed, err)
	}
	t.Logf("direct=%.3f+%.3f ai=%.3f gift=%.3f principal=%.3f replay suppressed", bills[0].Amount, bills[1].Amount, bills[2].Amount, gift, user.Balance)
	// A genuine cache miss now sees the collected local answer, without
	// spreading the question to any remote service a second time.
	invalidateSearchResultCaches("")
	performSearchRequest(t, target, body, "Basic channel-owner")
	if err := db.Where("user_id = ? AND type = ?", token.UserID, searchBillingRecordTypeNormal).Order("id").Find(&bills).Error; err != nil {
		t.Fatal(err)
	}
	if len(bills) != 4 || bills[3].Provider != "local" || bills[3].Amount != .003 || channelCalls.Load() != 4 || modelCalls.Load() != 3 {
		t.Fatalf("local did not short-circuit: %+v", bills)
	}
}

func TestSearchSelectionMatchesCompleteIDs(t *testing.T) {
	for _, id := range []string{"aidian", "tikuhai", "custom_ai_01", "custom_local"} {
		if hasExplicitAIMode(url.Values{"use": {id}}) || selectedProvider(id, "ai") || selectedProvider(id, "local") {
			t.Fatalf("substring accepted for %s", id)
		}
	}
	if requestedProviders(url.Values{"use": {" local,ai,local, custom_a "}}) != "ai,custom_a,local" {
		t.Fatal("selection did not normalize exact ids")
	}
}

func TestFallbackCollectionDistinguishesMissingAnswersAndFailures(t *testing.T) {
	db := newSearchControllerTestDB(t)
	if err := db.Create(&entity.SystemSetting{Key: "record_empty_answer", Value: "true"}).Error; err != nil {
		t.Fatal(err)
	}
	req := model.SearchRequest{Question: "无答案后补", CourseName: "课程", Type: 4}
	for _, code := range []service.AIFallbackErrorCode{service.AIFallbackErrorCodeUpstreamError, service.AIFallbackErrorCodeAIUnavailable, service.AIFallbackErrorCodeUnsafeToAnswer} {
		collectFallbackAnswer(req, service.AIFallbackResult{Error: &service.AIFallbackError{Code: code}})
	}
	var rows []entity.Tiku
	if err := db.Find(&rows).Error; err != nil || len(rows) != 0 {
		t.Fatalf("failed lookup collected: %v %+v", err, rows)
	}
	miss := service.AIFallbackResult{Error: &service.AIFallbackError{Code: service.AIFallbackErrorCodeNoAnswer}}
	collectFallbackAnswer(req, miss)
	if err := db.Find(&rows).Error; err != nil || len(rows) != 1 || rows[0].Answer != "[]" {
		t.Fatalf("empty row not collected: %v %+v", err, rows)
	}
	collectFallbackAnswer(req, service.AIFallbackResult{Success: true, Result: &service.AIFallbackAnswer{Answers: []string{"答案"}}})
	collectFallbackAnswer(req, miss)
	if err := db.Find(&rows).Error; err != nil || len(rows) != 1 || rows[0].Answer != `["答案"]` {
		t.Fatalf("fill and protect existing answer: %v %+v", err, rows)
	}
}

func TestSearchChannelNoAnswerGate(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := newSearchControllerTestDB(t)
	var answer [][]string
	var failure error
	withStubSearchDependencies(t, nil, func(string, string, url.Values) (resolvedSearchRequestContext, error) {
		return resolvedSearchRequestContext{SearchMode: searchModeNormal, Tokens: map[string]string{"icodef": "explicit"}}, nil
	}, func(resolvedSearchRequestContext, string) []func(model.SearchRequest) ([][]string, error) {
		return []func(model.SearchRequest) ([][]string, error){func(model.SearchRequest) ([][]string, error) { return answer, failure }}
	}, nil, func() {
		ask := func(q, query string) {
			performSearchRequest(t, "/api/search?use=icodef"+query, fmt.Sprintf(`{"question":%q,"type":4}`, q), "")
		}
		ask("未开启", "")
		if err := db.Create(&entity.SystemSetting{Key: "record_empty_answer", Value: "true"}).Error; err != nil {
			t.Fatal(err)
		}
		ask("明确不记录", "&noRecord=1")
		failure = errors.New("upstream unavailable")
		ask("上游异常", "")
		failure = pkgerrors.ErrTargetAPIFlow
		ask("题库流控", "")
		failure = nil
		answer = [][]string{{"无法回答"}}
		ask("明确拒绝回答", "")
		answer = nil
		ask("确实无答案", "")
		var rows []entity.Tiku
		if err := db.Find(&rows).Error; err != nil || len(rows) != 1 || rows[0].Question != "确实无答案" || rows[0].Answer != "[]" {
			t.Fatalf("wrong empty-answer records: %v %+v", err, rows)
		}
	})
}

func TestSearchChannelLegacyScriptGetsOneDirectTariffPlusRealTools(t *testing.T) {
	db := newSearchControllerTestDB(t)
	input := resolvedSearchRequestContext{
		SearchMode: searchModeNormal, ScriptID: 23, ScriptHadNormalAnswer: true,
		ScriptTariff: &scriptAnswerTariff{enabled: true, unitPrice: .05, amount: .05, multiplier: 1},
		DirectHits:   []string{"a", "b"},
		Channels:     []service.SearchAccountConfigView{{Provider: "a", FlatPrice: .01}, {Provider: "b", FlatPrice: .02}},
	}
	usage := search.AISearchUsage{TikuSearchCalls: []search.AITikuSearchCallUsage{{Provider: "a", Status: "success", Delivered: 1, UnitPrice: .005}}}
	charges, _, err := resolveCompletedSearchBillingCharges(db, input, "", model.SearchRequest{}, usage, false, true)
	if err != nil || len(charges) != 2 || charges[0].Provider != "script_answer" || charges[0].Amount != .05 || charges[1].Provider != "tiku_search" || charges[1].Amount != .005 {
		t.Fatalf("unexpected legacy tariff %+v, err=%v", charges, err)
	}
}

func TestSearchUsesCredentialSourceForModelFees(t *testing.T) {
	db := newSearchControllerTestDB(t)
	token := seedControllerAccessToken(t, db, "byok-owner")
	const endpoint = "https://model.fixture.invalid/v1"
	const modelID = "gpt-4o-mini"
	if _, err := service.UpdateAISearchConfigWithDB(db, service.UpdateAISearchConfigInput{Enabled: true, BaseURL: endpoint, Model: modelID, APIKey: "fixture-system"}); err != nil {
		t.Fatal(err)
	}
	if err := service.EnsureDefaultAIModelPricesWithDB(db); err != nil {
		t.Fatal(err)
	}
	priorResolve, priorAI := resolveSearchRequestContext, searchAIAnswer
	resolveSearchRequestContext = func(_ context.Context, auth, ip string, q url.Values) (resolvedSearchRequestContext, error) {
		return resolveSearchRequestContextWithDB(db, auth, ip, q)
	}
	t.Cleanup(func() {
		resolveSearchRequestContext, searchAIAnswer = priorResolve, priorAI
		invalidateSearchResultCaches("")
	})
	searchAIAnswer = func(r resolvedSearchRequestContext, _ model.SearchRequest) ([][]string, search.AISearchUsage, error) {
		if r.AIConfig.BaseURL != endpoint || r.AIConfig.Model != modelID {
			return nil, search.AISearchUsage{}, errors.New("wrong model settings")
		}
		if r.AIConfig.APIKey != "fixture-client" && r.AIConfig.APIKey != "fixture-system" {
			return nil, search.AISearchUsage{}, errors.New("wrong model credential")
		}
		return [][]string{{"答案"}}, search.AISearchUsage{InputTokens: 100000, TotalTokens: 100000, TikuSearchCalls: []search.AITikuSearchCallUsage{{Provider: "local", Status: "success", Delivered: 1, UnitPrice: .005}}}, nil
	}
	for i, query := range []string{"&key=fixture-client", "&key=fixture-client&model=" + modelID, "&key=fixture-client&url=" + url.QueryEscape(endpoint), "&key=fixture-client&url=" + url.QueryEscape(endpoint) + "&model=" + modelID, ""} {
		res := performSearchRequest(t, "/api/search?use=ai&noRecord=1"+query, `{"question":"费用来源","type":4,"skipCache":true}`, "Basic byok-owner")
		if res.Answer.AnswerText != "答案" {
			t.Fatalf("case %d unexpected result: %+v", i, res)
		}
		var bills []entity.BillingRecord
		if err := db.Order("id").Find(&bills).Error; err != nil {
			t.Fatal(err)
		}
		modelCount, bankCount := 0, 0
		for _, bill := range bills {
			switch bill.Provider {
			case "ai":
				modelCount++
			case "tiku_search":
				bankCount++
			default:
				t.Fatalf("unexpected provider %q", bill.Provider)
			}
		}
		wantModel := 0
		if query == "" {
			wantModel = 1
		}
		if modelCount != wantModel || bankCount != i+1 {
			t.Fatalf("case %d: got %d model and %d bank entries, want %d and %d", i, modelCount, bankCount, wantModel, i+1)
		}
		var user entity.User
		if err := db.First(&token, token.ID).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.First(&user, token.UserID).Error; err != nil {
			t.Fatal(err)
		}
		if query != "" {
			want := util.RoundMoney(float64(i+1) * .005)
			if token.TotalAmountUsed != want || user.Balance != util.RoundMoney(100-want) {
				t.Fatalf("own model key charged extra: used %.6f balance %.6f", token.TotalAmountUsed, user.Balance)
			}
		} else if token.TotalAmountUsed <= .025 {
			t.Fatal("system model usage was not charged")
		}
	}
}

func TestLocalExtraFollowsRecordingPolicy(t *testing.T) {
	db := newSearchControllerTestDB(t)
	seedControllerAccessToken(t, db, "extra-owner")
	prior := resolveSearchRequestContext
	resolveSearchRequestContext = func(_ context.Context, auth, ip string, q url.Values) (resolvedSearchRequestContext, error) {
		return resolveSearchRequestContextWithDB(db, auth, ip, q)
	}
	t.Cleanup(func() { resolveSearchRequestContext = prior; invalidateSearchResultCaches("") })
	for _, tc := range []struct {
		name     string
		answers  []string
		noRecord bool
		want     string
	}{
		{"empty-no-record", []string{}, true, ""},
		{"empty-recording-off", []string{}, false, ""},
		{"unmappable", []string{"不存在"}, false, ""},
		{"hit-no-record", []string{"甲"}, true, ""},
		{"hit-record", []string{"甲"}, false, "允许补充"},
	} {
		row := seedControllerLocalTiku(t, db, tc.name, []string{"甲", "乙"}, tc.answers, "记录测试", "", "")
		target := "/api/search?use=local"
		if tc.noRecord {
			target += "&noRecord=1"
		}
		body := fmt.Sprintf(`{"question":%q,"type":0,"options":["甲","乙"],"courseName":"记录测试","extra":"允许补充"}`, tc.name)
		performSearchRequest(t, target, body, "Basic extra-owner")
		if err := db.First(&row, row.ID).Error; err != nil {
			t.Fatal(err)
		}
		if row.Extra != tc.want {
			t.Errorf("%s: stored Extra=%q, want %q", tc.name, row.Extra, tc.want)
		}
	}
}
