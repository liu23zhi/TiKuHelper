package controller

import (
	"cmp"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"

	"github.com/itihey/tikuAdapter/internal/search"
	"github.com/itihey/tikuAdapter/internal/service"
	pkgerrors "github.com/itihey/tikuAdapter/pkg/errors"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"github.com/itihey/tikuAdapter/pkg/model"
	"github.com/itihey/tikuAdapter/pkg/util"
)

func selectedProvider(use, provider string) bool {
	for _, id := range strings.Split(use, ",") {
		if strings.TrimSpace(id) == provider {
			return true
		}
	}
	return false
}

func requestedProviders(query url.Values) string {
	if strings.EqualFold(strings.TrimSpace(query.Get("mode")), searchModeAI) {
		return searchModeAI
	}
	return normalizeSearchUseKey(strings.Join(query["use"], ","))
}

func (r resolvedSearchRequestContext) channel(id string) (service.SearchAccountConfigView, bool) {
	for _, v := range r.Channels {
		if v.Provider == id {
			return v, true
		}
	}
	return service.SearchAccountConfigView{}, false
}

type providerAnswer struct {
	provider string
	answers  [][]string
	usage    search.AISearchUsage
	refused  bool
}

type channelOutcome struct {
	answers [][]string
	hits    []string
	direct  []string
	source  string
	refused bool
	local   bool
	usage   search.AISearchUsage
}

// Execute requests concurrently but aggregate in configuration order. A
// provider can contribute multiple complete groups and only one direct fee.
func runSearchProviders(resolved resolvedSearchRequestContext, req model.SearchRequest, use string, aiEnabled, record bool, failures *searchFailureCollector) channelOutcome {
	out := channelOutcome{direct: []string{}}
	if resolved.AccessTokenID > 0 && shouldEnableNormalSearchProvider(resolved, use, searchBillingProviderLocal) {
		failures.beginAttempt()
		localReq := req
		if !record {
			// The local adapter may enrich an existing row with Extra on a hit.
			localReq.Extra = ""
		}
		local, err := defaultDBSearchProvider()(localReq)
		if err != nil {
			failures.record(resolved, searchBillingProviderLocal, err)
		} else {
			out.answers, out.refused = search.UsableChannelAnswers(req, local)
			if len(out.answers) > 0 {
				out.local = true
				out.source = searchBillingProviderLocal
				out.hits = []string{out.source}
				out.direct = []string{out.source}
				return out
			}
		}
	}

	var bindings []searchClientBinding
	if resolved.SearchMode != searchModeAI {
		for _, binding := range buildSearchClientBindings(resolved, use) {
			if binding.Provider != searchModeAI && shouldEnableNormalSearchProvider(resolved, use, binding.Provider) {
				bindings = append(bindings, binding)
			}
		}
	}
	if aiEnabled {
		bindings = append(bindings, searchClientBinding{Provider: searchModeAI})
		if len(bindings) > 1 {
			// AI joins the same stable ordering as ordinary channels. The
			// winner of an answer tie cannot depend on network latency.
			order := make(map[string]int, len(resolved.Channels))
			for i, v := range resolved.Channels {
				order[v.Provider] = i
			}
			slices.SortStableFunc(bindings, func(a, b searchClientBinding) int { return cmp.Compare(order[a.Provider], order[b.Provider]) })
		}
	}
	results := make([]providerAnswer, len(bindings))
	var wg sync.WaitGroup
	for i, binding := range bindings {
		failures.beginAttempt()
		wg.Add(1)
		go func() {
			defer wg.Done()
			row := &results[i]
			row.provider = binding.Provider
			// Gin recovery does not cover a provider's worker goroutine.
			defer func() {
				if recover() != nil {
					row.answers = nil
					failures.record(resolved, binding.Provider, pkgerrors.ErrTargetServerError)
				}
			}()
			request := req
			request.Options = append([]string(nil), req.Options...)
			var answers [][]string
			var err error
			if binding.Provider == searchModeAI {
				answers, row.usage, err = searchAIAnswer(resolved, request)
			} else {
				request.QuestionEvidence = req.QuestionEvidence.WithoutImageData()
				answers, err = binding.Search(request)
			}
			if err != nil {
				failures.record(resolved, binding.Provider, err)
				return
			}
			row.answers, row.refused = search.UsableChannelAnswers(req, answers)
		}()
	}
	wg.Wait()
	for _, row := range results {
		if row.provider == searchModeAI {
			out.usage = row.usage
		}
		out.refused = out.refused || row.refused
		if len(row.answers) == 0 {
			continue
		}
		logger.SysLog(fmt.Sprintf("渠道搜题命中 requestId=%s provider=%s answers=%s", resolved.RequestID, row.provider, buildSearchAnswerGroupsDebugSummary(row.answers)))
		out.answers = append(out.answers, row.answers...)
		if slices.Contains(out.hits, row.provider) {
			continue
		}
		out.hits = append(out.hits, row.provider)
		if row.provider != searchModeAI {
			out.direct = append(out.direct, row.provider)
		}
	}
	if len(out.hits) > 0 {
		copyReq := req
		copyReq.Options = append([]string(nil), req.Options...)
		best := util.FillAnswerResponse(out.answers, &copyReq).Answer.BestAnswer
		for _, row := range results {
			for _, group := range row.answers {
				copyReq = req
				copyReq.Options = append([]string(nil), req.Options...)
				if slices.Equal(util.FillAnswerResponse([][]string{group}, &copyReq).Answer.BestAnswer, best) {
					out.source = row.provider
					return out
				}
			}
		}
	}
	return out
}
