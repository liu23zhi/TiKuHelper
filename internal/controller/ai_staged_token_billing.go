package controller

import (
	"fmt"
	"strconv"
	"strings"

	searchpkg "github.com/itihey/tikuAdapter/internal/search"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/util"
)

// aiStagedTokenBillingCall explains one token-bearing upstream model response.
// CallIndex is zero only for the compatibility aggregate fallback, where the
// old caller did not provide per-response usage details.
type aiStagedTokenBillingCall struct {
	CallIndex         int
	Model             string
	Round             int
	Attempt           int
	Sequence          int
	InputTokens       int64
	CachedInputTokens int64
	CacheWriteTokens  int64
	OutputTokens      int64
	TotalTokens       int64
	BaseAmount        float64
	MinFee            float64
	ProgressiveAmount float64
	Amount            float64
	BillingMode       string
	StageMultiplier   float64
	FinalMultiplier   float64
	PriceMatched      bool
	Applicable        bool
	AggregateFallback bool
}

type resolvedAIModelPriceLookup struct {
	Price   service.ResolvedAIModelTokenPrice
	Matched bool
}

type aiStagedTokenBillingResult struct {
	BaseAmount    float64
	Amount        float64
	RoundedAmount float64
	Calls         []aiStagedTokenBillingCall
}

func aiStagedTokenBillingMode(settings service.AIStagedTokenBillingSettings) string {
	switch settings.EffectiveStrategy() {
	case service.AIBillingStrategyProgressive:
		return service.AIBillingStrategyProgressive
	case service.AIBillingStrategyStaged:
		if settings.SmoothFactor {
			return "smooth"
		}
		return "fixed"
	default:
		return "disabled"
	}
}

func calculateAIProgressiveAmount(baseAmount float64, cfg service.AIProgressiveBillingConfig) (minFee float64, progressiveAmount float64, totalAmount float64) {
	return service.CalculateAIProgressiveBillingAmount(baseAmount, cfg)
}

func calculateAIStagedTokenMultiplier(totalTokens int64, smooth bool) float64 {
	return calculateAIStagedTokenMultiplierWithPoints(totalTokens, smooth, service.DefaultAIStagedTokenMultiplierPoints())
}

func calculateAIStagedTokenMultiplierWithPoints(totalTokens int64, smooth bool, points []service.AIStagedTokenMultiplierPoint) float64 {
	if len(points) == 0 {
		points = service.DefaultAIStagedTokenMultiplierPoints()
	}
	if totalTokens < 0 {
		totalTokens = 0
	}
	if !smooth {
		for index := 1; index < len(points); index++ {
			if totalTokens < points[index].Tokens {
				return service.RoundAIStagedTokenMultiplier(points[index-1].Multiplier)
			}
		}
		return service.RoundAIStagedTokenMultiplier(points[len(points)-1].Multiplier)
	}

	// The first node is a flat-rate floor before the second node. The last node
	// is a flat-rate tail after its threshold; only interior ranges interpolate.
	if len(points) < 2 || totalTokens < points[1].Tokens {
		return service.RoundAIStagedTokenMultiplier(points[0].Multiplier)
	}
	last := points[len(points)-1]
	if totalTokens >= last.Tokens {
		return service.RoundAIStagedTokenMultiplier(last.Multiplier)
	}
	for index := 2; index < len(points); index++ {
		left := points[index-1]
		right := points[index]
		if totalTokens > right.Tokens {
			continue
		}
		if totalTokens == left.Tokens {
			return service.RoundAIStagedTokenMultiplier(left.Multiplier)
		}
		if totalTokens == right.Tokens {
			return service.RoundAIStagedTokenMultiplier(right.Multiplier)
		}
		ratio := float64(totalTokens-left.Tokens) / float64(right.Tokens-left.Tokens)
		return service.RoundAIStagedTokenMultiplier((1-ratio)*left.Multiplier + ratio*right.Multiplier)
	}

	return service.RoundAIStagedTokenMultiplier(last.Multiplier)
}

// calculateAIStagedTokenBilling prices each actual model response separately.
// Unit prices already contain the price-row multiplier, so only the stage
// multiplier is applied here. Intermediate amounts stay unrounded until the
// final billing-record boundary.
func calculateAIStagedTokenBilling(price service.ResolvedAIModelTokenPrice, usage searchpkg.AISearchUsage, settings service.AIStagedTokenBillingSettings, matched bool) aiStagedTokenBillingResult {
	return calculateAIStagedTokenBillingWithPrices(price, matched, nil, usage, settings)
}

func calculateAIStagedTokenBillingWithPrices(fallbackPrice service.ResolvedAIModelTokenPrice, fallbackMatched bool, callPrices map[string]resolvedAIModelPriceLookup, usage searchpkg.AISearchUsage, settings service.AIStagedTokenBillingSettings) aiStagedTokenBillingResult {
	strategy := settings.EffectiveStrategy()
	mode := aiStagedTokenBillingMode(settings)
	calls := usage.ModelCalls
	if len(calls) == 0 {
		baseAmount, amount := float64(0), float64(0)
		if fallbackMatched {
			baseAmount, amount = calculateAIModelPriceTableAmount(fallbackPrice, usage)
		}
		totalTokens := usage.TotalTokens
		if totalTokens == 0 {
			totalTokens = usage.InputTokens + usage.OutputTokens
		}
		unroundedAmount := baseAmount
		minFee := float64(0)
		progressiveAmount := float64(0)
		stageMultiplier := 1.0
		finalMultiplier := fallbackPrice.Multiplier
		applicable := fallbackMatched && totalTokens > 0
		switch strategy {
		case service.AIBillingStrategyProgressive:
			if fallbackMatched && totalTokens > 0 && baseAmount > 0 {
				minFee, progressiveAmount, unroundedAmount = calculateAIProgressiveAmount(baseAmount, settings.Progressive)
				amount = util.RoundMoney(unroundedAmount)
				stageMultiplier = service.RoundAIStagedTokenMultiplier(unroundedAmount / baseAmount)
				finalMultiplier = service.RoundAIStagedTokenMultiplier(fallbackPrice.Multiplier * (unroundedAmount / baseAmount))
			} else {
				unroundedAmount = 0
				amount = 0
				applicable = false
			}
		case service.AIBillingStrategyStaged:
			if fallbackMatched && totalTokens > 0 {
				stageMultiplier = calculateAIStagedTokenMultiplierWithPoints(totalTokens, settings.SmoothFactor, settings.MultiplierPoints)
				unroundedAmount = baseAmount * stageMultiplier
				amount = util.RoundMoney(unroundedAmount)
				finalMultiplier = fallbackPrice.Multiplier * stageMultiplier
			}
		}
		return aiStagedTokenBillingResult{
			BaseAmount:    baseAmount,
			Amount:        unroundedAmount,
			RoundedAmount: amount,
			Calls: []aiStagedTokenBillingCall{{
				CallIndex:         0,
				Model:             strings.TrimSpace(fallbackPrice.ModelName),
				InputTokens:       usage.InputTokens,
				CachedInputTokens: usage.CachedInputTokens,
				CacheWriteTokens:  usage.CacheWriteTokens,
				OutputTokens:      usage.OutputTokens,
				TotalTokens:       totalTokens,
				BaseAmount:        baseAmount,
				MinFee:            minFee,
				ProgressiveAmount: progressiveAmount,
				Amount:            unroundedAmount,
				BillingMode:       mode,
				StageMultiplier:   stageMultiplier,
				FinalMultiplier:   finalMultiplier,
				PriceMatched:      fallbackMatched,
				Applicable:        applicable,
				AggregateFallback: true,
			}},
		}
	}

	result := aiStagedTokenBillingResult{Calls: make([]aiStagedTokenBillingCall, 0, len(calls))}
	for _, call := range calls {
		callModel := strings.TrimSpace(call.Model)
		callPrice := fallbackPrice
		callMatched := fallbackMatched
		if callPrices != nil {
			if lookup, ok := callPrices[callModel]; ok {
				callPrice = lookup.Price
				callMatched = lookup.Matched
			} else if callModel == "" {
				if lookup, ok := callPrices[strings.TrimSpace(fallbackPrice.ModelName)]; ok {
					callPrice = lookup.Price
					callMatched = lookup.Matched
				}
			}
		}

		totalTokens := call.TotalTokens
		if totalTokens == 0 {
			totalTokens = call.InputTokens + call.OutputTokens
		}
		if totalTokens < 0 {
			totalTokens = 0
		}
		explanation := aiStagedTokenBillingCall{
			CallIndex:         call.Index,
			Model:             call.Model,
			Round:             call.Round,
			Attempt:           call.Attempt,
			InputTokens:       call.InputTokens,
			CachedInputTokens: call.CachedInputTokens,
			CacheWriteTokens:  call.CacheWriteTokens,
			OutputTokens:      call.OutputTokens,
			TotalTokens:       totalTokens,
			BillingMode:       mode,
			PriceMatched:      callMatched,
		}
		if totalTokens <= 0 || !callMatched {
			result.Calls = append(result.Calls, explanation)
			continue
		}

		callUsage := searchpkg.AISearchUsage{
			InputTokens:       call.InputTokens,
			CachedInputTokens: call.CachedInputTokens,
			CacheWriteTokens:  call.CacheWriteTokens,
			OutputTokens:      call.OutputTokens,
			TotalTokens:       totalTokens,
		}
		baseAmount, _ := calculateAIModelPriceTableAmount(callPrice, callUsage)
		if strategy == service.AIBillingStrategyProgressive {
			if baseAmount <= 0 {
				result.Calls = append(result.Calls, explanation)
				continue
			}
			minFee, progressiveAmount, amount := calculateAIProgressiveAmount(baseAmount, settings.Progressive)
			explanation.BaseAmount = baseAmount
			explanation.MinFee = minFee
			explanation.ProgressiveAmount = progressiveAmount
			explanation.Amount = amount
			explanation.StageMultiplier = service.RoundAIStagedTokenMultiplier(amount / baseAmount)
			explanation.FinalMultiplier = service.RoundAIStagedTokenMultiplier(callPrice.Multiplier * (amount / baseAmount))
			explanation.Applicable = true
			result.BaseAmount += baseAmount
			result.Amount += amount
			result.Calls = append(result.Calls, explanation)
			continue
		}

		stageMultiplier := 1.0
		if strategy == service.AIBillingStrategyStaged {
			stageMultiplier = calculateAIStagedTokenMultiplierWithPoints(totalTokens, settings.SmoothFactor, settings.MultiplierPoints)
		}
		amount := baseAmount * stageMultiplier
		explanation.BaseAmount = baseAmount
		explanation.Amount = amount
		explanation.StageMultiplier = stageMultiplier
		explanation.FinalMultiplier = callPrice.Multiplier * stageMultiplier
		explanation.Applicable = true
		result.BaseAmount += baseAmount
		result.Amount += amount
		result.Calls = append(result.Calls, explanation)
	}
	result.RoundedAmount = util.RoundMoney(result.Amount)
	return result
}

func decorateAIStagedBillingTrace(traces []searchpkg.AISearchTrace, billing aiStagedTokenBillingResult, price service.ResolvedAIModelTokenPrice, settings service.AIStagedTokenBillingSettings, matched bool) []searchpkg.AISearchTrace {
	decorated := append([]searchpkg.AISearchTrace(nil), traces...)
	mode := aiStagedTokenBillingMode(settings)
	for index := range decorated {
		trace := &decorated[index]
		if strings.TrimSpace(trace.Stage) == "" || (trace.InputTokens == 0 && trace.OutputTokens == 0 && trace.TotalTokens == 0) {
			continue
		}
		var explanation *aiStagedTokenBillingCall
		for callIndex := range billing.Calls {
			call := &billing.Calls[callIndex]
			if call.CallIndex > 0 && call.CallIndex == trace.ModelCallIndex {
				explanation = call
				break
			}
		}
		if explanation == nil && len(billing.Calls) == 1 && billing.Calls[0].CallIndex == 0 {
			explanation = &billing.Calls[0]
		}
		if explanation == nil {
			continue
		}
		trace.StageBillingMode = mode
		if explanation.AggregateFallback {
			trace.StageBillingMode = "aggregate_fallback_legacy"
		}
		callMatched := explanation.PriceMatched || (matched && explanation.Applicable)
		if !callMatched {
			trace.StageBillingMode = "unpriced"
			trace.MultiplierApplicable = false
			continue
		}
		if !explanation.Applicable {
			trace.StageBillingMode = "not_applicable"
			trace.MultiplierApplicable = false
			continue
		}
		trace.StageMultiplier = explanation.StageMultiplier
		trace.FinalMultiplier = explanation.FinalMultiplier
		trace.MultiplierApplicable = true
	}
	return decorated
}

func formatAIStagedBillingMultiplierSummary(billing aiStagedTokenBillingResult) string {
	if len(billing.Calls) == 0 {
		return "none"
	}
	capacity := len(billing.Calls)
	if capacity > 20 {
		capacity = 20
	}
	parts := make([]string, 0, capacity)
	for index, call := range billing.Calls {
		if index >= 20 {
			parts = append(parts, "omitted="+strconv.Itoa(len(billing.Calls)-index))
			break
		}
		if !call.Applicable {
			if call.AggregateFallback && call.TotalTokens > 0 {
				parts = append(parts, fmt.Sprintf("call=aggregate stage=legacy final=%.4fx tokens=%d", call.FinalMultiplier, call.TotalTokens))
				continue
			}
			parts = append(parts, fmt.Sprintf("call=%d stage=na final=na tokens=%d", call.CallIndex, call.TotalTokens))
			continue
		}
		parts = append(parts, fmt.Sprintf("call=%d stage=%.4fx final=%.4fx tokens=%d", call.CallIndex, call.StageMultiplier, call.FinalMultiplier, call.TotalTokens))
	}
	return strings.Join(parts, ";")
}

func formatAIProgressiveTiersSnapshot(cfg service.AIProgressiveBillingConfig) string {
	normalized, err := service.NormalizeAIProgressiveBillingConfig(cfg)
	if err != nil {
		normalized = service.DefaultAIProgressiveBillingConfig()
	}
	parts := make([]string, 0, len(normalized.Tiers))
	for _, tier := range normalized.Tiers {
		parts = append(parts, fmt.Sprintf("%s:%s",
			strconv.FormatFloat(tier.BaseAmount, 'f', -1, 64),
			strconv.FormatFloat(tier.MarginalMultiplier, 'f', -1, 64),
		))
	}
	return strings.Join(parts, ",")
}
