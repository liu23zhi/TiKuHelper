package search

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-resty/resty/v2"
	"github.com/itihey/tikuAdapter/pkg/model"
)

func TestCustomChannelRequestValidationAndOrigin(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/unexpected", http.StatusFound)
		case "/large":
			io.WriteString(w, strings.Repeat("x", customResponseLimit+1))
		case "/lookup":
			if r.URL.Query().Get("q") != "x&inject=1" || r.URL.Query().Has("inject") {
				t.Error("unescaped query")
			}
			io.WriteString(w, `{"result":{"answers":[["甲#乙"]]}}`)
		default:
			t.Errorf("unexpected destination %q", r.URL.Path)
		}
	}))
	defer server.Close()
	t.Setenv("TIKU_ALLOW_PRIVATE_OUTBOUND", "true")
	api := API{URL: server.URL + "/lookup?q=${question}", Method: "GET", Answer: "result.answers.0.0"}
	req := model.SearchRequest{Question: "x&inject=1"}
	for _, unconfirmed := range []string{"", server.URL + "-other"} {
		if _, err := api.Search(req, unconfirmed); !errors.Is(err, errChannelDestination) {
			t.Fatalf("private request permitted: %v", err)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("premature dispatch")
	}
	answers, err := api.Search(req, server.URL)
	if err != nil || len(answers) != 1 || len(answers[0]) != 2 || answers[0][1] != "乙" {
		t.Fatalf("bad extraction: %v %v", answers, err)
	}
	for _, path := range []string{"/redirect", "/large"} {
		api.URL = server.URL + path
		if _, err := api.Search(req, server.URL); err == nil {
			t.Errorf("accepted %s", path)
		}
	}
	for _, u := range []string{"http://${question}.example/path", "file:///tmp/ignored", "https://token@example.com", "https://example.test:0"} {
		api.URL = u
		if _, err := api.Validate(); err == nil {
			t.Errorf("accepted %q", u)
		}
	}
	for _, value := range []string{"127.0.0.1:8060", "192.168.1.1:8680", "[::1]:9200", "169.254.169.254:80", "100.100.100.200:80", "[::ffff:169.254.169.254]:80", "[fd00:ec2::254]:80"} {
		ap := netip.MustParseAddrPort(value)
		if channelAddressAllowed(ap.Addr(), ap.Port(), true) {
			t.Errorf("accepted built-in or metadata target %s", value)
		}
	}
}

func TestCustomChannelTemplatesEscapeJSONAndForms(t *testing.T) {
	req := model.SearchRequest{Question: "题干\n\"&next=${type}", Type: -1, CourseName: "课&程", Options: []string{"a", "b"}}
	api := API{URL: "https://example.test/data", Method: "POST", Answer: "data", Body: `{"q":"${question}","type":"${type}","options":"${options}","course":"${courseName}"}`}
	request, err := api.render(req)
	if err != nil {
		t.Fatal(err)
	}
	defer request.Body.Close()
	var res struct {
		Q, Course string
		Options   []string
		Type      int
	}
	if err := json.NewDecoder(request.Body).Decode(&res); err != nil || res.Q != req.Question || res.Type != -1 || len(res.Options) != 2 || res.Course != req.CourseName {
		t.Fatalf("bad json %v %+v", err, res)
	}
	api.Body = `{"type":${type},"question":"${question}"}`
	if _, err := api.Validate(); err != nil {
		t.Fatalf("legacy numeric type was rejected: %v", err)
	}
	api.Body = "q=${question}&course=${courseName}"
	form, err := api.render(req)
	if err != nil {
		t.Fatal(err)
	}
	defer form.Body.Close()
	if form.PostFormValue("q") != req.Question || form.PostFormValue("next") != "" || form.PostFormValue("course") != req.CourseName {
		t.Fatal("form fields corrupted")
	}
}

func TestAIChannelPerQuestionBudgetAndConcurrentReuse(t *testing.T) {
	a, b := &testAITikuSearchTool{}, &testAITikuSearchTool{}
	client := ChatGptClient{TikuSearchTool: NewAITikuChannels([]AITikuChannel{
		{Provider: "bank_a", Tool: a, Limit: 1}, {Provider: "bank_b", Tool: b},
	})}
	run := func(id, q string) (string, AISearchUsage) {
		args, _ := json.Marshal(map[string]string{"provider": id, "question": q})
		cmd := openAIToolCall{Type: "function", Function: openAIToolFunction{Name: "tiku_search", Arguments: string(args)}}
		web, lookups := 2, 0
		usage := AISearchUsage{}
		result, abort := client.executeAITikuSearchTool(t.Context(), cmd, &web, &lookups, 2, map[string]string{}, nil, &usage)
		if abort || web != 2 {
			t.Errorf("channel improperly affected other tools or web budget")
		}
		return result, usage
	}
	var wg sync.WaitGroup
	var executed atomic.Int32
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			text, usage := run("bank_a", "题目甲")
			if strings.Contains(text, "error") {
				t.Errorf("duplicate not reused: %s", text)
			}
			executed.Add(int32(len(usage.TikuSearchCalls)))
		}()
	}
	wg.Wait()
	if a.calls != 1 || executed.Load() != 1 {
		t.Fatalf("lookups=%d usage=%d", a.calls, executed.Load())
	}
	if text, usage := run("bank_a", "题目乙"); !strings.Contains(text, "用尽") || usage.TikuSearchCalls[0].Attempts != 0 {
		t.Fatalf("budget bypass: %v %+v", text, usage)
	}
	if text, _ := run("", "旧版"); !strings.Contains(text, "不可用") {
		t.Fatal("missing ID fell back to external lookup")
	}
	for _, q := range []string{"甲", "乙", "丙"} {
		run("bank_b", q)
	}
	if b.calls != 3 || a.calls != 1 {
		t.Fatal("channel limits not isolated")
	}
}

func TestAIChannelRetriesRequireAnotherSlot(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { requests.Add(1); w.WriteHeader(503) }))
	defer srv.Close()
	ch := AITikuChannel{Provider: "retry", Limit: 1, Tool: NewRemoteTikuTool(func(req model.SearchRequest) ([][]string, error) {
		c := resty.New().SetRetryCount(1).SetRetryWaitTime(time.Millisecond).AddRetryCondition(func(resp *resty.Response, err error) bool { return err == nil && resp.StatusCode() == 503 })
		_, err := channelRequest(c, req).Get(srv.URL)
		return nil, err
	}, "测试")}
	client := ChatGptClient{TikuSearchTool: NewAITikuChannels([]AITikuChannel{ch})}
	w, l := 0, 0
	usage := AISearchUsage{}
	_, _ = client.executeAITikuSearchTool(t.Context(), openAIToolCall{Type: "function", Function: openAIToolFunction{Name: "tiku_search", Arguments: `{"provider":"retry","question":"题目"}`}}, &w, &l, 1, nil, nil, &usage)
	if requests.Load() != 1 || l != 1 || usage.TikuSearchCalls[0].Delivered != 0 {
		t.Fatalf("budget bypass: %d, %d %+v", requests.Load(), l, usage)
	}
}

func TestUsableChannelAnswersRequiresCompleteObjectiveGroups(t *testing.T) {
	req := model.SearchRequest{Type: 1, Options: []string{"甲", "乙", "丙"}}
	usable, refused := UsableChannelAnswers(req, [][]string{{"甲", "未知内容"}, {"NO_ANSWER"}, {"无法回答"}, {""}, {"甲", "乙"}})
	if len(usable) != 1 || len(usable[0]) != 2 || !refused {
		t.Fatalf("invalid answer accepted: %v refusal=%t", usable, refused)
	}
}
