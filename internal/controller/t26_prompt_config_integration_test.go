package controller

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry/manager"
	internalsearch "github.com/itihey/tikuAdapter/internal/search"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/internal/uapi"
	"github.com/itihey/tikuAdapter/pkg/model"
)

const (
	t26FixtureChild        = "TIKU_T26_PROMPT_CONFIG_TEST_CHILD"
	t26PromptChainEvidence = "verified save, fresh GET, draft preview isolation, plain/image/tool model payloads, two-cache invalidation, rollback, and built-in fallback"
)

// A subprocess owns the real singleton manager, its SQLite database and logs.
// No registry, settings, credentials, or cache state is shared with other tests.
func TestT26PromptConfigChain(t *testing.T) {
	if os.Getenv(t26FixtureChild) != "1" {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(ctx, exe, "-test.run=^TestT26PromptConfigChain$", "-test.v")
		cmd.Dir = t.TempDir()
		cmd.Env = append(cmd.Environ(),
			t26FixtureChild+"=1", "SQL_DSN=", "TIKU_ADMIN_PASSWORD=IsolatedT26AdminOnly123!",
			"TIKU_ALLOW_PRIVATE_OUTBOUND=true", "HTTP_PROXY=", "HTTPS_PROXY=", "ALL_PROXY=",
			"http_proxy=", "https_proxy=", "all_proxy=")
		out, err := cmd.CombinedOutput()
		if err != nil {
			// Extract fixture assertions without flooding the report with SQL logs.
			var failures [][]byte
			for _, line := range bytes.Split(out, []byte{'\n'}) {
				if bytes.HasPrefix(bytes.TrimSpace(line), []byte("t26_prompt_config_integration_test.go:")) {
					failures = append(failures, line)
				}
			}
			const diagnosticTail = 4_000
			if len(out) > diagnosticTail {
				out = out[len(out)-diagnosticTail:]
			}
			t.Fatalf("isolated prompt chain: %v\n%s\nchild log tail:\n%s", err, bytes.Join(failures, []byte{'\n'}), out)
		}
		if !bytes.Contains(out, []byte(t26PromptChainEvidence)) {
			t.Fatal("isolated process did not execute the prompt chain")
		}
		t.Log(t26PromptChainEvidence)
		return
	}

	gin.SetMode(gin.TestMode)
	mg, err := manager.CreateManager()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := mg.CloseManager(); err != nil {
			t.Error(err)
		}
	})
	db := mg.GetDB()
	if db.Dialector.Name() != "sqlite" || service.GetUAPIAPIKeyWithDB(db) != "" {
		t.Fatal("fixture must use SQLite and must not configure an external tool")
	}

	type wireMessage struct {
		Role    string          `json:"role"`
		Type    string          `json:"type"`
		CallID  string          `json:"call_id"`
		Content json.RawMessage `json:"content"`
		Output  string          `json:"output"`
	}
	type wireRequest struct {
		Model string        `json:"model"`
		Input []wireMessage `json:"input"`
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	captured := make(chan wireRequest, 24)
	toolTraffic := make(chan string, 2)
	png, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+a244AAAAASUVORK5CYII=")
	if err != nil {
		t.Fatal(err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/fixture.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(png)
		case r.Method == http.MethodPost && r.URL.Path == "/fixture/search":
			var request uapi.SearchAggregateRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Query != "第一方合成资料" || r.Header.Get("Authorization") != "Bearer uapi-t26-fixture" {
				http.Error(w, "unexpected synthetic search request", http.StatusBadRequest)
				return
			}
			select {
			case toolTraffic <- request.Query:
			default:
				http.Error(w, "unexpected repeated synthetic search", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"query":"第一方合成资料","total_results":1,"results":[{"title":"本地合成工具证据","url":"https://fixture.invalid/evidence","snippet":"synthetic evidence"}]}`)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/responses":
			var request wireRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			select {
			case captured <- request:
			default:
				http.Error(w, "unexpected repeated model request", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			for _, tool := range request.Tools {
				if tool.Name == "web_search" {
					t26WriteEvent(w, "response.completed", map[string]any{"response": map[string]any{
						"id": "resp_tool", "status": "completed", "output": []map[string]any{{
							"type": "function_call", "id": "fc_fixture", "call_id": "call_fixture", "name": "web_search",
							"arguments": `{"query":"第一方合成资料"}`, "status": "completed",
						}},
					}})
					return
				}
			}
			const answer = `{"answers":["fixture-answer"]}`
			t26WriteEvent(w, "response.output_text.delta", map[string]any{"delta": answer})
			t26WriteEvent(w, "response.completed", map[string]any{"response": map[string]any{
				"id": "resp_answer", "status": "completed", "output": []map[string]any{{
					"type": "message", "id": "msg_fixture", "role": "assistant", "status": "completed",
					"content": []map[string]any{{"type": "output_text", "text": answer, "annotations": []any{}}},
				}},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	const (
		oldPrompt    = "合成管理员规则 A：保留自定义甲。"
		newPrompt    = "合成管理员规则 B：保留自定义乙。"
		draftPrompt  = "临时预览：不保存到配置。"
		fixtureModel = "t26-fixture-model"
	)
	const normalQuestion = "第一方合成练习，不含真实课程"
	result := [][]string{{"fixture-answer"}}
	question := model.SearchRequest{Question: normalQuestion, Type: 4}
	request := func(method string, path string, body any, h gin.HandlerFunc) *httptest.ResponseRecorder {
		t.Helper()
		var encoded []byte
		if body != nil {
			encoded, err = json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
		}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(method, path, bytes.NewReader(encoded))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set("user", &entity.User{ID: 1, Role: "admin", Status: "enabled"})
		h(c)
		if w.Code != http.StatusOK {
			t.Fatalf("%s %s status=%d: %s", method, path, w.Code, w.Body.String())
		}
		return w
	}
	readConfigPrompt := func(response *httptest.ResponseRecorder) string {
		t.Helper()
		var saved service.AISearchConfigView
		if err := json.Unmarshal(response.Body.Bytes(), &saved); err != nil {
			t.Fatal(err)
		}
		return saved.Prompt
	}
	configPath := "/api/ai-search-config"
	initial := readConfigPrompt(request(http.MethodGet, configPath, nil, AISearchConfigDetail))
	if strings.TrimSpace(initial) == "" {
		t.Fatal("fresh isolated config must show a nonempty built-in default")
	}

	savePrompt := func(rawPrompt, want string) {
		t.Helper()
		config := map[string]any{"enabled": true, "baseUrl": upstream.URL + "/v1", "apiKey": "fixture-only", "model": fixtureModel, "prompt": rawPrompt}
		if got := readConfigPrompt(request(http.MethodPut, configPath, config, UpdateAISearchConfig)); got != want {
			t.Fatalf("save response prompt=%q, want %q", got, want)
		}
		if got := readConfigPrompt(request(http.MethodGet, configPath, nil, AISearchConfigDetail)); got != want {
			t.Fatalf("fresh GET prompt=%q, want %q", got, want)
		}
	}
	takeWire := func(want string) wireRequest {
		t.Helper()
		var request wireRequest
		select {
		case request = <-captured:
		default:
			t.Fatal("model received no request")
		}
		if request.Model != fixtureModel || len(request.Input) < 2 || request.Input[0].Role != "system" {
			t.Fatalf("expected first system message using fixture model, got %+v", request)
		}
		var system string
		if err := json.Unmarshal(request.Input[0].Content, &system); err != nil {
			t.Fatal(err)
		}
		if system != want && !strings.HasPrefix(system, want+"\n") {
			t.Fatalf("wrong effective system prompt: %q, want %q", system, want)
		}
		return request
	}
	preview := func(draft, want string) {
		t.Helper()
		response := request(http.MethodPost, configPath+"/test", map[string]string{"prompt": draft}, TestAISearchConfig)
		var debug struct {
			RequestBody string   `json:"requestBody"`
			Answers     []string `json:"answers"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &debug); err != nil {
			t.Fatal(err)
		}
		seen := takeWire(want)
		var previewed wireRequest
		if err := json.Unmarshal([]byte(debug.RequestBody), &previewed); err != nil {
			t.Fatalf("decode preview's model request: %v", err)
		}
		if !reflect.DeepEqual(previewed, seen) || !reflect.DeepEqual(debug.Answers, result[0]) {
			t.Fatalf("preview does not describe the actual mock-model request and parsed response: %+v", debug)
		}
	}
	resolve := func() resolvedSearchRequestContext {
		t.Helper()
		resolved, err := service.BuildAISearchRequestConfigWithDB(db, nil, true)
		if err != nil || !resolved.UsedDefaultAccount || resolved.Config.BaseURL != upstream.URL+"/v1" {
			t.Fatalf("resolve saved local account: localEndpoint=%t defaultAccount=%t err=%v", resolved.Config.BaseURL == upstream.URL+"/v1", resolved.UsedDefaultAccount, err)
		}
		return resolvedSearchRequestContext{Context: context.Background(), AIConfig: resolved.Config, UserID: 4242}
	}
	runNormal := func(req model.SearchRequest, want string) wireRequest {
		t.Helper()
		got, usage, err := searchAIAnswer(resolve(), req)
		if err != nil || usage.Route != internalsearch.AISearchRouteNormal || !reflect.DeepEqual(got, result) {
			t.Fatalf("normal path: route=%s answers=%v err=%v", usage.Route, got, err)
		}
		return takeWire(want)
	}
	primeCaches := func() func() {
		t.Helper()
		key, epoch, encoded := buildSearchResultCacheKey(resolve(), question, "ai")
		fallbackKey, fallbackEpoch, fallbackEncoded := buildFallbackResultCacheKey(4242, question)
		if !encoded || !fallbackEncoded {
			t.Fatal("could not create cache keys")
		}
		searchResultCache.put(key, searchAnswerPayload{answers: result}, epoch, searchAnswerPayloadUsable)
		storeCachedAIFallbackResult(4242, question, service.AIFallbackResult{
			Success: true, Result: &service.AIFallbackAnswer{Question: question.Question, Answers: result[0]},
		})
		if _, found := searchResultCache.get(key, epoch); !found {
			t.Fatal("search cache did not prime")
		}
		if _, found := fallbackResultCache.get(fallbackKey, fallbackEpoch); !found {
			t.Fatal("fallback cache did not prime")
		}
		return func() {
			t.Helper()
			if _, found := searchResultCache.get(key, epoch); found {
				t.Error("saving a prompt retained the old search cache")
			}
			if _, found := fallbackResultCache.get(fallbackKey, fallbackEpoch); found {
				t.Error("saving a prompt retained the old fallback cache")
			}
			if t.Failed() {
				t.FailNow()
			}
		}
	}

	savePrompt("  "+oldPrompt+"  ", oldPrompt)
	preview("", oldPrompt)
	preview(draftPrompt, draftPrompt)
	runNormal(question, oldPrompt) // previewing a draft must not mutate saved config.
	checkInvalidated := primeCaches()
	savePrompt(newPrompt, newPrompt)
	checkInvalidated()
	preview("", newPrompt)
	runNormal(question, newPrompt)

	imageQuestion := question
	imageQuestion.Question += " " + upstream.URL + "/fixture.png"
	imageWire := runNormal(imageQuestion, newPrompt)
	var parts []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		ImageURL string `json:"image_url"`
	}
	if err := json.Unmarshal(imageWire.Input[1].Content, &parts); err != nil {
		t.Fatal(err)
	}
	if len(parts) < 2 || parts[0].Type != "input_text" || !strings.Contains(parts[0].Text, normalQuestion) {
		t.Fatalf("expected original question text before image; got %+v", parts)
	}
	if parts[1].Type != "input_image" || parts[1].ImageURL != "data:image/png;base64,"+base64.StdEncoding.EncodeToString(png) {
		t.Fatal("expected the exact local image bytes alongside the new saved prompt")
	}

	// Keep both the Responses and tool requests directed to the loopback fixture.
	// Configuration, tool dispatch and parsing still exercise the real clients.
	conf := resolve().AIConfig
	client := &internalsearch.ChatGptClient{
		Enable: true, BaseURL: conf.BaseURL, APIKey: conf.APIKey, Model: conf.Model,
		Prompt: conf.Prompt, MaxAISearchModelCalls: 2, MaxAISearches: 1,
		SearchTool: uapi.NewClient("uapi-t26-fixture").SetSearchAggregateURL(upstream.URL + "/fixture/search").SetMaxRetries(0),
	}
	toolQuestion := question
	toolQuestion.DeepThinking = true
	got, usage, err := client.SearchAnswerWithUsage(toolQuestion)
	if err != nil || usage.Route != internalsearch.AISearchRouteDeepNative || !reflect.DeepEqual(got, result) {
		t.Fatalf("tool path: route=%s answers=%v err=%v", usage.Route, got, err)
	}
	firstTool, finalTool := takeWire(newPrompt), takeWire(newPrompt)
	searchRegistrations := 0
	for _, tool := range firstTool.Tools {
		if tool.Name == "web_search" {
			searchRegistrations++
		}
	}
	if searchRegistrations != 1 || len(finalTool.Tools) != 0 {
		t.Fatal("expected one web_search registration initially and no tools on the final model call")
	}
	observedTool := false
	for _, input := range finalTool.Input {
		if input.Type == "function_call_output" && input.CallID == "call_fixture" && strings.Contains(input.Output, "本地合成工具证据") {
			observedTool = true
		}
	}
	if !observedTool || len(toolTraffic) != 1 {
		t.Fatal("expected exactly one loopback search and its evidence in the final model call")
	}
	checkInvalidated = primeCaches()
	savePrompt(oldPrompt, oldPrompt) // explicit rollback; do not resurrect the old epoch.
	checkInvalidated()
	runNormal(question, oldPrompt)

	checkInvalidated = primeCaches()
	savePrompt(" \t ", initial) // clearing custom config falls back, not a rewrite.
	checkInvalidated()
	preview("", initial)
	runNormal(question, initial)
	if len(captured) != 0 {
		t.Fatalf("%d unaccounted model requests", len(captured))
	}
	t.Log(t26PromptChainEvidence)
}

func t26WriteEvent(w http.ResponseWriter, event string, payload map[string]any) {
	body, _ := json.Marshal(payload)
	fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, body)
}
