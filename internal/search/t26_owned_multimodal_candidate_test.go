package search

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/itihey/tikuAdapter/internal/uapi"
	pkgerrors "github.com/itihey/tikuAdapter/pkg/errors"
	"github.com/itihey/tikuAdapter/pkg/model"
)

type t26LoopbackPrompt struct {
	name, configured, effective string
}

func t26LoopbackMultimodalPrompts() []t26LoopbackPrompt {
	const custom = "自定义回环提示词：不使用内置候选。"
	return []t26LoopbackPrompt{
		{"current default", "", DefaultAISearchPrompt()},
		{"offline candidate", t26OwnedTextPromptCandidate, t26OwnedTextPromptCandidate},
		{"configured custom", custom, custom},
	}
}

type t26MultimodalWireItem struct {
	Role    string          `json:"role"`
	Type    string          `json:"type"`
	Content json.RawMessage `json:"content"`
	CallID  string          `json:"call_id"`
	Output  string          `json:"output"`
}

type t26MultimodalWireRequest struct {
	Model  string                  `json:"model"`
	Stream bool                    `json:"stream"`
	Input  []t26MultimodalWireItem `json:"input"`
	Tools  []struct {
		Name string `json:"name"`
	} `json:"tools"`
	ToolChoice struct {
		Type string `json:"type"`
		Name string `json:"name"`
	} `json:"tool_choice"`
}

const t26MultimodalFixtureModel = "t26-owned-multimodal-fixture"

func t26ReadMultimodalRequest(w http.ResponseWriter, r *http.Request) (out t26MultimodalWireRequest, ok bool) {
	if r.Method != http.MethodPost || r.URL.Path != "/v1/responses" || json.NewDecoder(r.Body).Decode(&out) != nil {
		http.Error(w, "unexpected model fixture request", http.StatusBadRequest)
		return out, false
	}
	return out, true
}

func t26AssertMultimodalPrompt(t *testing.T, spec t26LoopbackPrompt, wire t26MultimodalWireRequest, question string) []openAIImagePartPayload {
	t.Helper()
	if wire.Model != t26MultimodalFixtureModel || !wire.Stream || len(wire.Input) < 2 || wire.Input[0].Role != "system" || wire.Input[1].Role != "user" {
		t.Fatalf("unexpected model request envelope: model=%q stream=%t input items=%d", wire.Model, wire.Stream, len(wire.Input))
	}
	var system string
	if err := json.Unmarshal(wire.Input[0].Content, &system); err != nil || !strings.HasPrefix(system, spec.effective+"\n") {
		t.Fatalf("actual model request did not carry the selected %s prompt: %v", spec.name, err)
	}
	var parts []openAIImagePartPayload
	if err := json.Unmarshal(wire.Input[1].Content, &parts); err != nil {
		t.Fatalf("decode exercise input: %v", err)
	}
	if len(parts) == 0 || parts[0].Type != "input_text" || !strings.Contains(parts[0].Text, question) {
		t.Fatalf("original exercise missing from request: %+v", parts)
	}
	return parts
}

func t26ReceiveMultimodalRequest(t *testing.T, requests <-chan t26MultimodalWireRequest) t26MultimodalWireRequest {
	t.Helper()
	select {
	case wire := <-requests:
		return wire
	default:
		t.Fatal("expected request did not reach the loopback model endpoint")
		return t26MultimodalWireRequest{}
	}
}

func t26RequireLoopbackAnswer(t *testing.T, got [][]string, err error, want []string) {
	t.Helper()
	if want == nil {
		if !errors.Is(err, pkgerrors.ErrTargetNoAnswer) || len(got) != 0 {
			t.Fatalf("expected structured no-answer, got %v; error=%v", got, err)
		}
	} else if err != nil || !reflect.DeepEqual(got, [][]string{want}) {
		t.Fatalf("answers=%v, want=%v; error=%v", got, want, err)
	}
}

// The fixture provides predetermined model replies; successful wire checks do
// not imply that a real model would reason correctly about visual evidence.
func TestT26OwnedImageCandidateOfflineReplay(t *testing.T) {
	const png64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+a244AAAAASUVORK5CYII="
	png, err := base64.StdEncoding.DecodeString(png64)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, question, raw string
		present             bool
		want                []string
	}{
		{"actual attached image", "自有合成练习：图片宽度是几个像素？", `{"answers":["1"]}`, true, []string{"1"}},
		{"missing nonessential image", "自有合成练习：插图只作装饰。每箱 4 件、共 3 箱，合计几件？", `{"answers":["12"]}`, false, []string{"12"}},
		{"missing essential image", "自有合成练习：只根据图中的量表读取数值。", `{"answers":[]}`, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, spec := range t26LoopbackMultimodalPrompts() {
				t.Run(spec.name, func(t *testing.T) {
					requests := make(chan t26MultimodalWireRequest, 1)
					var imageCalls atomic.Int32
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if r.Method == http.MethodGet && r.URL.Path == "/figure.png" {
							imageCalls.Add(1)
							if !tc.present {
								http.NotFound(w, r)
								return
							}
							w.Header().Set("Content-Type", "image/png")
							_, _ = w.Write(png)
							return
						}
						wire, ok := t26ReadMultimodalRequest(w, r)
						if !ok {
							return
						}
						select {
						case requests <- wire:
						default:
							http.Error(w, "unexpected extra model call", http.StatusBadRequest)
							return
						}
						w.Header().Set("Content-Type", "text/event-stream")
						writeAIResponsesTextStream(w, []string{tc.raw}, nil)
					}))
					defer server.Close()

					client := ChatGptClient{
						Enable: true, BaseURL: server.URL + "/v1", APIKey: "fixture-only-key",
						Model: t26MultimodalFixtureModel, Prompt: spec.configured,
					}
					req := model.SearchRequest{Question: tc.question + " " + server.URL + "/figure.png", Type: 4}
					answers, usage, err := client.SearchAnswerWithUsage(req)
					t26RequireLoopbackAnswer(t, answers, err, tc.want)
					wire := t26ReceiveMultimodalRequest(t, requests)
					if usage.Route != AISearchRouteNormal || len(wire.Tools) != 0 || imageCalls.Load() != 1 {
						t.Fatalf("expected ordinary route, no tools and one local image request: route=%q tools=%d image requests=%d", usage.Route, len(wire.Tools), imageCalls.Load())
					}
					parts := t26AssertMultimodalPrompt(t, spec, wire, req.Question)
					// First and last parts are text; only a downloaded image adds a visual part.
					if tc.present {
						if len(parts) != 3 || parts[1].Type != "input_image" || parts[1].ImageURL != "data:image/png;base64,"+png64 {
							t.Fatal("exact bytes from the synthetic image did not reach the model request")
						}
						if parts[2].Type != "input_text" || !strings.Contains(parts[2].Text, "图一为") {
							t.Fatal("uploaded visual evidence lost its link to this exercise")
						}
					} else if len(parts) != 2 || parts[1].Type != "input_text" ||
						!strings.Contains(parts[1].Text, "图一下载失败") || !strings.Contains(parts[1].Text, "除非现有文字和图片确实不足以判断") {
						t.Fatal("missing attachment was not represented as unavailable text evidence")
					}
				})
			}
		})
	}
}

// Expose only the search interface from the real loopback UAPI client. No
// page-reading transport or its default external endpoint is reachable here.
type t26LoopbackSearchOnly struct{ AISearchTool }

func TestT26OwnedToolCandidateOfflineReplay(t *testing.T) {
	const (
		query    = "自有合成器材架格数"
		callID   = "t26-owned-search"
		question = "自有合成练习：仅按允许的本地资料，器材架有几格？"
	)
	for _, tc := range []struct {
		name, source, raw string
		want              []string
	}{
		{"sufficient tool evidence", "合成器材架有四格。", `{"answers":["4"]}`, []string{"4"}},
		{"insufficient tool evidence", "合成记录只载明器材架的颜色。", `{"answers":[]}`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, spec := range t26LoopbackMultimodalPrompts() {
				t.Run(spec.name, func(t *testing.T) {
					var modelCalls, toolCalls atomic.Int32
					requests := make(chan t26MultimodalWireRequest, 2)
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if r.Method == http.MethodPost && r.URL.Path == "/fixture/search" {
							var request uapi.SearchAggregateRequest
							if json.NewDecoder(r.Body).Decode(&request) != nil || request.Query != query ||
								r.Header.Get("Authorization") != "Bearer uapi-t26-fixture" || modelCalls.Load() != 1 || toolCalls.Add(1) != 1 {
								http.Error(w, "unexpected loopback search operation", http.StatusBadRequest)
								return
							}
							w.Header().Set("Content-Type", "application/json")
							_ = json.NewEncoder(w).Encode(uapi.SearchAggregateResponse{
								Query: query, TotalResults: 1, Results: []uapi.SearchResult{{
									Title: "自有合成证据", Snippet: tc.source,
								}},
							})
							return
						}
						wire, ok := t26ReadMultimodalRequest(w, r)
						if !ok {
							return
						}
						select {
						case requests <- wire:
						default:
							http.Error(w, "unexpected extra model call", http.StatusBadRequest)
							return
						}

						switch modelCalls.Add(1) {
						case 1:
							if toolCalls.Load() != 0 {
								http.Error(w, "tool called before first model round", http.StatusBadRequest)
								return
							}
							writeAIToolStream(w, callID, query)
						case 2:
							if toolCalls.Load() != 1 {
								http.Error(w, "model finalized before exactly one tool call", http.StatusBadRequest)
								return
							}
							w.Header().Set("Content-Type", "text/event-stream")
							writeAIResponsesTextStream(w, []string{tc.raw}, map[string]any{"input_tokens": 4, "output_tokens": 2, "total_tokens": 6})
						default:
							http.Error(w, "model budget exceeded", http.StatusBadRequest)
						}
					}))
					defer server.Close()

					client := ChatGptClient{
						Enable: true, BaseURL: server.URL + "/v1", APIKey: "fixture-only-key",
						Model: t26MultimodalFixtureModel, Prompt: spec.configured, MaxAISearchModelCalls: 2, MaxAISearches: 1,
						SearchTool: t26LoopbackSearchOnly{uapi.NewClient("uapi-t26-fixture").
							SetSearchAggregateURL(server.URL + "/fixture/search").SetMaxRetries(0)},
					}
					req := model.SearchRequest{Question: question, Type: 4, DeepThinking: true}
					answers, usage, err := client.SearchAnswerWithUsage(req)
					t26RequireLoopbackAnswer(t, answers, err, tc.want)
					first := t26ReceiveMultimodalRequest(t, requests)
					final := t26ReceiveMultimodalRequest(t, requests)
					t26AssertMultimodalPrompt(t, spec, first, question)
					t26AssertMultimodalPrompt(t, spec, final, question)
					if len(first.Tools) != 1 || first.Tools[0].Name != "web_search" ||
						first.ToolChoice.Type != "function" || first.ToolChoice.Name != "web_search" || len(final.Tools) != 0 {
						t.Fatal("tool exposure must be a single required local search followed by a tool-free answer")
					}
					found := false
					for _, item := range final.Input {
						if item.Type == "function_call_output" && item.CallID == callID && strings.Contains(item.Output, tc.source) {
							found = true
						}
					}
					if !found || len(usage.ModelCalls) != 2 || len(usage.SearchCalls) != 1 || usage.SearchCalls[0].Query != query ||
						len(usage.TikuSearchCalls) != 0 || len(usage.WebReadCalls) != 0 || toolCalls.Load() != 1 || modelCalls.Load() != 2 {
						t.Fatalf("expected exact local tool evidence and bounded usage: found=%t model calls=%d search calls=%d", found, modelCalls.Load(), toolCalls.Load())
					}
				})
			}
		})
	}
}
