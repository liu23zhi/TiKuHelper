package search

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/go-resty/resty/v2"
	pkgerrors "github.com/itihey/tikuAdapter/pkg/errors"
	"github.com/itihey/tikuAdapter/pkg/model"
	"github.com/itihey/tikuAdapter/pkg/util"
)

// ChannelLookup is constructed server-side from an authorized snapshot. The
// model chooses a provider ID, never a target URL, token or request template.
type ChannelLookup func(model.SearchRequest) ([][]string, error)

func RemoteChannel(provider, token string, template *API, confirmedOrigin string) ChannelLookup {
	lookup := remoteLookup(provider, token, template, confirmedOrigin)
	if lookup == nil {
		return nil
	}
	return func(req model.SearchRequest) ([][]string, error) {
		var written atomic.Bool
		req.RequestContext = observeWrites(req.RequestContext, &written)
		result, err := lookup(req)
		if err != nil && !written.Load() {
			err = noChargeFailure(err)
		}
		return result, err
	}
}

func remoteLookup(provider, token string, template *API, confirmedOrigin string) ChannelLookup {
	if template != nil {
		return func(req model.SearchRequest) ([][]string, error) { return template.Search(req, confirmedOrigin) }
	}
	switch provider {
	case "buguake":
		return (&BuguakeClient{Enable: true}).SearchAnswer
	case "icodef":
		return (&IcodefClient{Enable: true, Token: token}).SearchAnswer
	case "wanneng":
		return (&WannengClient{Enable: true, Token: token}).SearchAnswer
	case "tikuhai":
		return (&TikuhaiClient{Enable: true, Token: token}).SearchAnswer
	case "enncy":
		return (&EnncyClient{Enable: true, Token: token}).SearchAnswer
	case "aidian":
		return (&AidianClient{Enable: true, YToken: token}).SearchAnswer
	case "lemon":
		return (&LemonClient{Enable: true, Token: token}).SearchAnswer
	}
	return nil
}

// Preserve HTTP throttling in channel diagnostics, including when a client
// returns a response together with a transport error.
func channelHTTPFailure(resp *resty.Response) error {
	if resp != nil {
		if resp.StatusCode() == http.StatusTooManyRequests {
			return pkgerrors.ErrTargetAPIFlow
		}
		if rejectedWithoutExecution(resp.StatusCode()) {
			return noChargeFailure(pkgerrors.ErrTargetServerError)
		}
	}
	return pkgerrors.ErrTargetServerError
}

// Several built-ins use HTTP 200 for a business error. Only classify known
// failure signals here. Each adapter retains its own success and miss codes.
func channelBusinessFailure(code int, message string) error {
	switch {
	case code == http.StatusTooManyRequests, strings.Contains(message, "触发流控限制"),
		strings.Contains(message, "IP超出每日限额"), strings.Contains(message, "已限流"),
		strings.Contains(message, "请求过于频繁"), strings.Contains(message, "请求频率过高"):
		return pkgerrors.ErrTargetAPIFlow
	case code == http.StatusUnauthorized, code == http.StatusForbidden:
		return noChargeFailure(pkgerrors.ErrTargetServerError)
	case code >= 500 && code < 600:
		return pkgerrors.ErrTargetServerError
	}
	return nil
}

// A group is atomic: never bill or return a partially mapped choice or a
// missing slot. FillAnswerResponse normalizes its input, so isolate each call.
func UsableChannelAnswers(req model.SearchRequest, groups [][]string) (usable [][]string, refused bool) {
	for _, group := range groups {
		valid := len(group) > 0
		for _, answer := range group {
			if IsUnsafeAnswerPlaceholder(answer) {
				refused = true
				valid = false
			}
			if strings.TrimSpace(answer) == "" || IsUncertainAnswerPlaceholder(answer) {
				valid = false
			}
		}
		if !valid {
			continue
		}
		copyReq := req
		copyReq.Options = append([]string(nil), req.Options...)
		resp := util.FillAnswerResponse([][]string{group}, &copyReq)
		if len(resp.Answer.BestAnswer) == 0 {
			continue
		}
		if util.IsObjectiveQuestionType(req.Type) && len(req.Options) > 0 && len(resp.Answer.AnswerKey) == 0 {
			continue
		}
		usable = append(usable, append([]string(nil), group...))
	}
	return
}

type remoteTikuTool struct {
	lookup ChannelLookup
	label  string
}

func NewRemoteTikuTool(lookup ChannelLookup, label string) AITikuSearchTool {
	return remoteTikuTool{lookup, label}
}

func (tool remoteTikuTool) SearchTiku(ctx context.Context, req model.SearchRequest) (AITikuSearchResult, error) {
	req.RequestContext = ctx
	result := AITikuSearchResult{Query: req.Question, MatchKind: "none"}
	answers, err := tool.lookup(req)
	if err != nil && !errors.Is(err, pkgerrors.ErrTargetNoAnswer) {
		return result, err
	}
	usable, _ := UsableChannelAnswers(req, answers)
	for _, group := range usable {
		result.Candidates = append(result.Candidates, AITikuSearchCandidate{Question: req.Question, Type: req.Type, Options: req.Options, CourseName: req.CourseName, Answers: group, Source: tool.label, Status: "unverified"})
	}
	if len(result.Candidates) > 0 {
		result.MatchKind = "remote"
	}
	result.CandidateCount = len(result.Candidates)
	return result, nil
}

type AITikuChannel struct {
	Provider, Label string
	Price           float64
	Limit           int
	Tool            AITikuSearchTool
	// Validate before reserving a call when input must be rendered.
	Validate func(model.SearchRequest) error
}

// One set belongs to exactly one question execution. Native, backup and MCP
// routes share it. Synchronizing per provider also coalesces duplicate calls
// before the next one can consume a slot or get billed a second time.
type aiChannelState struct {
	AITikuChannel
	mu    sync.Mutex
	used  int
	cache map[string]string
}
type aiTikuChannels struct{ providers []*aiChannelState }

func NewAITikuChannels(specs []AITikuChannel) AITikuSearchTool {
	if len(specs) == 0 {
		return nil
	}
	set := &aiTikuChannels{}
	for _, spec := range specs {
		set.providers = append(set.providers, &aiChannelState{AITikuChannel: spec, cache: make(map[string]string)})
	}
	return set
}

func (set *aiTikuChannels) find(provider string) *aiChannelState {
	for _, p := range set.providers {
		if p.Provider == provider {
			return p
		}
	}
	return nil
}

// Preserve the local-only interface for integrations that cannot choose a provider.
func (set *aiTikuChannels) SearchTiku(ctx context.Context, req model.SearchRequest) (AITikuSearchResult, error) {
	channel := set.find("local")
	if channel == nil {
		return AITikuSearchResult{}, errChannelUnavailable
	}
	channel.mu.Lock()
	defer channel.mu.Unlock()
	if !channel.reserve() {
		return AITikuSearchResult{}, errChannelBudget
	}
	return channel.Tool.SearchTiku(ctx, req)
}

var (
	errChannelBudget      = errors.New("该题库本题调用次数已用尽")
	errChannelUnavailable = errors.New("该题库未授权或不可用")
)

func (state *aiChannelState) reserve() bool {
	if state.Limit > 0 && state.used >= state.Limit {
		return false
	}
	state.used++
	return true
}

type retryBudgetKey struct{}

// The initial lookup reserves its slot before dispatch. Resty runs this hook
// for every attempt, including internal retries otherwise invisible to the AI.
func channelRequest(c *resty.Client, req model.SearchRequest) *resty.Request {
	ctx := req.RequestContext
	if ctx == nil {
		ctx = context.Background()
	}
	if reserve, ok := ctx.Value(retryBudgetKey{}).(func() bool); ok {
		c.SetRedirectPolicy(resty.NoRedirectPolicy())
		c.OnBeforeRequest(func(_ *resty.Client, r *resty.Request) error {
			if r.Attempt > 1 && !reserve() {
				return errChannelBudget
			}
			return nil
		})
	}
	return c.R().SetContext(ctx)
}

// Count actual dispatches, not invalid or rejected tool arguments.
func (usage AISearchUsage) TikuLookupAttempts() int {
	n := 0
	for _, call := range usage.TikuSearchCalls {
		n += call.Attempts
	}
	return n
}

func (in *ChatGptClient) activeTikuChannels() ([]string, string) {
	if in.TikuSearchTool == nil {
		return nil, ""
	}
	set, ok := in.TikuSearchTool.(*aiTikuChannels)
	if !ok {
		return []string{"local"}, "local（本地题库，不限次数）"
	}
	ids, limits := []string{}, []string{}
	for _, ch := range set.providers {
		ch.mu.Lock()
		remaining := ch.Limit - ch.used
		ch.mu.Unlock()
		if ch.Limit > 0 && remaining <= 0 {
			continue
		}
		count := "不限次数"
		if ch.Limit > 0 {
			count = fmt.Sprintf("剩余 %d 次", remaining)
		}
		ids = append(ids, ch.Provider)
		limits = append(limits, ch.Provider+"（"+ch.Label+"，"+count+"）")
	}
	return ids, strings.Join(limits, "、")
}

func tikuPrompt(available string) string {
	if available == "" {
		return "本轮不可使用 tiku_search。"
	}
	return "本轮可以使用 tiku_search，provider 每次指定一个可用题库 ID。题库与 web_search 分开计数。可用题库为 " + available + "。"
}
