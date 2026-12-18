package search

import (
	"context"
	"errors"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/itihey/tikuAdapter/pkg/model"
)

func TestStructuredQuestionEvidencePreservesImageOrderAndAlt(t *testing.T) {
	req := model.SearchRequest{Question: "图片题 https://example.com/legacy.png", Type: -1, QuestionEvidence: &model.QuestionEvidence{
		StemImages:   []model.QuestionImageEvidence{{URL: "https://example.com/stem.png", Alt: "x≤4 的函数图", Index: 0}, {Alt: "懒加载未取得地址的辅助文字", Index: 1}},
		OptionImages: []model.QuestionImageEvidence{{URL: "https://example.com/option.png", Alt: "选项甲", Index: 0}, {URL: "https://example.com/stem.png", Index: 1}, {URL: "data:image/png;base64,AAAA", Index: 2}},
	}}
	urls := extractAISearchURLs(req)
	if !reflect.DeepEqual(urls, []string{"https://example.com/stem.png", "https://example.com/option.png", "https://example.com/legacy.png"}) {
		t.Fatalf("image order or compatibility changed: %v", urls)
	}
	prompt := buildAISearchPrompt(req)
	for _, expected := range []string{"x≤4 的函数图", "懒加载未取得地址的辅助文字", "选项甲", "alt仅为辅助文字"} {
		if !strings.Contains(prompt, expected) {
			t.Errorf("missing structured image context: %s", expected)
		}
	}
}

func TestStructuredImageURLDoesNotStripSignedQueryPunctuation(t *testing.T) {
	const address = "https://example.com/figure(1).png?signature=abc)"
	req := model.SearchRequest{QuestionEvidence: &model.QuestionEvidence{StemImages: []model.QuestionImageEvidence{{URL: address}}}}
	if got := extractAISearchURLs(req); !reflect.DeepEqual(got, []string{address}) {
		t.Fatalf("structured URL was rewritten: %v", got)
	}
}

func TestTextQuestionDoesNotAdvertiseEmptyImageEvidence(t *testing.T) {
	req := model.SearchRequest{
		Question:         "马克思主义的根本特性是( )",
		Type:             1,
		Options:          []string{"发展性", "实践性", "科学性", "人民性"},
		QuestionEvidence: &model.QuestionEvidence{},
	}
	prompt := buildAISearchPrompt(req)
	if strings.Contains(prompt, "客户端图片证据") {
		t.Fatal("a text-only question should not tell the model to verify missing images")
	}
	for _, option := range []string{"A. 发展性", "B. 实践性", "C. 科学性", "D. 人民性"} {
		if !strings.Contains(prompt, option) {
			t.Errorf("missing current option %q", option)
		}
	}
}

func TestLocalTikuSearchIndependentBudgetCachesQueriesAndRecordsFailures(t *testing.T) {
	tool := &testAITikuSearchTool{result: AITikuSearchResult{MatchKind: "none", Candidates: []AITikuSearchCandidate{}}}
	client := &ChatGptClient{TikuSearchTool: tool}
	web, local := 1, 0
	cache := map[string]string{}
	usage := AISearchUsage{}
	call := openAIToolCall{Type: "function", Function: openAIToolFunction{Name: "tiku_search", Arguments: `{"question":"无命中题目","type":-1,"options":[]}`}}
	first, abort := client.executeAITikuSearchTool(context.Background(), call, &web, &local, 2, cache, nil, &usage)
	if abort || local != 1 || tool.calls != 1 || len(usage.TikuSearchCalls) != 1 || usage.TikuSearchCalls[0].Status != "success" {
		t.Fatalf("successful no-hit query must be counted: %+v local=%d", usage, local)
	}
	second, abort := client.executeAITikuSearchTool(context.Background(), call, &web, &local, 2, cache, nil, &usage)
	if abort || first != second || tool.calls != 1 || len(usage.TikuSearchCalls) != 1 || len(usage.Trace) != 1 {
		t.Fatalf("cached query must not consume billing sequence: %+v", usage)
	}
	call.Function.Arguments = `{"question":"另一个题目","type":-1,"options":[]}`
	_, abort = client.executeAITikuSearchTool(context.Background(), call, &web, &local, 2, cache, nil, &usage)
	if abort || tool.calls != 2 || local != 2 || web != 1 {
		t.Fatal("local calls cannot consume web search budget")
	}
	call.Function.Arguments = `{"question":"失败题","type":-1,"options":[]}`
	tool.err = errors.New("isolated database error")
	_, _ = client.executeAITikuSearchTool(context.Background(), call, &web, &local, 3, cache, nil, &usage)
	if tool.calls != 3 || usage.TikuSearchCalls[len(usage.TikuSearchCalls)-1].Status != "error" {
		t.Fatal("database failure must be recorded as nonbillable error")
	}
}

func TestLocalTikuToolAcceptsLongStructuredArguments(t *testing.T) {
	question := strings.Repeat("题干", 1500)
	arguments := `{"question":"` + question + `","type":-1,"options":[]}`
	if len(arguments) <= aiToolMaxArgumentBytes {
		t.Fatal("test must exceed old web-search argument limit")
	}
	if len(arguments) > aiToolArgumentLimit("tiku_search") {
		t.Fatal("valid long question exceeds tiku tool transport allowance")
	}
	tool := &testAITikuSearchTool{result: AITikuSearchResult{MatchKind: "none"}}
	client := &ChatGptClient{TikuSearchTool: tool}
	web, local := 1, 0
	usage := AISearchUsage{}
	call := openAIToolCall{Type: "function", Function: openAIToolFunction{Name: "tiku_search", Arguments: arguments}}
	_, abort := client.executeAITikuSearchTool(context.Background(), call, &web, &local, 2, map[string]string{}, nil, &usage)
	if abort || tool.calls != 1 || usage.TikuSearchCalls[0].Status != "success" {
		t.Fatalf("long local question was rejected: %+v", usage)
	}
	recorder := httptest.NewRecorder()
	writeAITikuSearchToolStream(recorder, "long-tiku", map[string]any{"question": question, "type": -1, "options": []string{}})
	stream, err := readAIToolStream(strings.NewReader(recorder.Body.String()))
	if err != nil || len(stream.Calls) != 1 {
		t.Fatalf("long tiku SSE transport rejected: %+v err=%v", stream.Calls, err)
	}
}
