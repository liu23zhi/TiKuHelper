package search

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/itihey/tikuAdapter/internal/uapi"
	"github.com/itihey/tikuAdapter/pkg/model"
)

type webReadTestTool struct {
	urls    []string
	queries []string
}

func (tool *webReadTestTool) SearchAggregate(_ context.Context, req uapi.SearchAggregateRequest) (uapi.SearchAggregateResponse, error) {
	tool.queries = append(tool.queries, req.Query)
	return uapi.SearchAggregateResponse{Query: req.Query, TotalResults: 1, Results: []uapi.SearchResult{{Title: "参考资料", URL: "https://example.com/article", Snippet: "参考网页"}}}, nil
}

func (tool *webReadTestTool) ReadWebPage(_ context.Context, rawURL string) (uapi.WebToMarkdownTask, error) {
	tool.urls = append(tool.urls, rawURL)
	return uapi.WebToMarkdownTask{TaskID: "web-task-1", Status: "completed", Result: &uapi.WebToMarkdownResult{Markdown: "网页正文：答案是4。"}, RawJSON: `{"status":"completed"}`}, nil
}

func writeAIWebReadToolStream(w http.ResponseWriter, callID, rawURL string) {
	w.Header().Set("Content-Type", "text/event-stream")
	arguments, _ := json.Marshal(map[string]string{"url": rawURL})
	item := map[string]any{"type": "function_call", "id": "fc_" + callID, "call_id": callID, "name": "web_read", "arguments": string(arguments), "status": "completed"}
	writeResponsesEvent(w, "response.output_item.done", map[string]any{"output_index": 0, "item": item})
	writeResponsesEvent(w, "response.completed", map[string]any{"response": map[string]any{
		"status": "completed", "output": []any{item}, "usage": map[string]any{"input_tokens": 10, "output_tokens": 4, "total_tokens": 14},
	}})
}

func TestAISearchWebReadToolUsesBudgetAndRecordsUsage(t *testing.T) {
	tool := &webReadTestTool{}
	modelCalls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		modelCalls++
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if modelCalls == 1 {
			tools, ok := payload["tools"].([]any)
			if !ok || len(tools) != 2 {
				t.Fatalf("expected web_search and web_read tools, got %#v", payload["tools"])
			}
			budget := payload["input"].([]any)
			last := budget[len(budget)-1].(map[string]any)["content"].(string)
			if !strings.Contains(last, "web_read 网页读取还剩 1 次") {
				t.Fatalf("missing web-read budget: %s", last)
			}
			writeAIToolStream(w, "search-1", "2+2")
			return
		}
		if modelCalls == 2 {
			input := payload["input"].([]any)
			budget := input[len(input)-1].(map[string]any)["content"].(string)
			if !strings.Contains(budget, "优先用 web_read 核验已有相关原文") {
				t.Errorf("with one tool turn remaining, guide the model toward relevant source text: %s", budget)
			}
			writeAIWebReadToolStream(w, "read-1", "https://example.com/article")
			return
		}
		for _, raw := range payload["input"].([]any) {
			message := raw.(map[string]any)
			if message["type"] == "function_call_output" && strings.Contains(message["output"].(string), "网页正文") {
				writeAIFinalStream(w)
				return
			}
		}
		t.Fatal("model did not receive web-read evidence")
	}))
	defer server.Close()

	client := &ChatGptClient{Enable: true, BaseURL: server.URL + "/v1", APIKey: "sk-test", Model: "test", SearchTool: tool, MaxAISearchModelCalls: 3, MaxAISearches: 3, MaxAIWebReads: 1}
	answer, usage, err := client.SearchAnswerWithUsage(model.SearchRequest{Question: "2+2=?", DeepThinking: true})
	if err != nil || !reflect.DeepEqual(answer, [][]string{{"4"}}) {
		t.Fatalf("answer=%v err=%v", answer, err)
	}
	if modelCalls != 3 || !reflect.DeepEqual(tool.queries, []string{"2+2"}) || len(tool.urls) != 1 || len(usage.WebReadCalls) != 1 || usage.WebReadCalls[0].Status != "success" || usage.WebReadCalls[0].TaskID != "web-task-1" {
		t.Fatalf("calls=%d urls=%v webReads=%+v", modelCalls, tool.urls, usage.WebReadCalls)
	}
	var readBudgets []int
	for _, trace := range usage.Trace {
		if trace.Stage == "模型响应" {
			readBudgets = append(readBudgets, trace.RemainingWebReads)
		}
	}
	if !reflect.DeepEqual(readBudgets, []int{1, 1, 0}) {
		t.Errorf("reported model web-read budgets = %v, want [1 1 0]", readBudgets)
	}
}
