package controller

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	searchpkg "github.com/itihey/tikuAdapter/internal/search"
	"github.com/itihey/tikuAdapter/internal/service"
)

func TestCalculateAIStagedTokenMultiplierUsesFixedInclusiveBands(t *testing.T) {
	tests := []struct {
		tokens int64
		want   float64
	}{
		{tokens: 0, want: 4},
		{tokens: 2999, want: 4},
		{tokens: 3000, want: 2},
		{tokens: 9999, want: 2},
		{tokens: 10000, want: 1},
		{tokens: 29999, want: 1},
		{tokens: 30000, want: 0.65},
		{tokens: 99999, want: 0.65},
		{tokens: 100000, want: 0.3},
		{tokens: 250000, want: 0.3},
	}

	for _, test := range tests {
		if got := calculateAIStagedTokenMultiplier(test.tokens, false); got != test.want {
			t.Errorf("tokens=%d: got %.6f, want %.6f", test.tokens, got, test.want)
		}
	}
}

func TestCalculateAIStagedTokenMultiplierSmoothlyInterpolatesWithConstantEnds(t *testing.T) {
	tests := []struct {
		tokens int64
		want   float64
	}{
		{tokens: 0, want: 4},
		{tokens: 1500, want: 4},
		{tokens: 2999, want: 4},
		{tokens: 3000, want: 2},
		{tokens: 6500, want: 1.5},
		{tokens: 10000, want: 1},
		{tokens: 20000, want: 0.825},
		{tokens: 30000, want: 0.65},
		{tokens: 65000, want: 0.475},
		{tokens: 100000, want: 0.3},
		{tokens: 150000, want: 0.3},
	}

	previous := 4.0
	for _, test := range tests {
		got := calculateAIStagedTokenMultiplier(test.tokens, true)
		if got != test.want {
			t.Errorf("tokens=%d: got %.6f, want %.6f", test.tokens, got, test.want)
		}
		if got > previous {
			t.Errorf("multiplier must not increase: tokens=%d previous=%.6f got=%.6f", test.tokens, previous, got)
		}
		previous = got
	}
}

func TestCalculateAIStagedTokenMultiplierUsesCustomPoints(t *testing.T) {
	points := []service.AIStagedTokenMultiplierPoint{
		{Tokens: 0, Multiplier: 4},
		{Tokens: 5000, Multiplier: 2},
		{Tokens: 100000, Multiplier: 0.3},
	}
	if got := calculateAIStagedTokenMultiplierWithPoints(4999, false, points); got != 4 {
		t.Fatalf("expected fixed multiplier 4 before custom threshold, got %v", got)
	}
	if got := calculateAIStagedTokenMultiplierWithPoints(5000, false, points); got != 2 {
		t.Fatalf("expected custom threshold multiplier 2, got %v", got)
	}
	if got := calculateAIStagedTokenMultiplierWithPoints(2500, true, points); got != 4 {
		t.Fatalf("expected first node multiplier to remain constant before the second node, got %v", got)
	}
	if got := calculateAIStagedTokenMultiplierWithPoints(52500, true, points); got != 1.15 {
		t.Fatalf("expected smooth custom multiplier 1.15, got %v", got)
	}
}

func TestCalculateAIStagedTokenMultiplierDoesNotClampCustomValues(t *testing.T) {
	points := []service.AIStagedTokenMultiplierPoint{
		{Tokens: 0, Multiplier: 12.5},
		{Tokens: 2_000_000_000, Multiplier: 12.5},
		{Tokens: 9_000_000_000, Multiplier: -3.25},
	}
	if got := calculateAIStagedTokenMultiplierWithPoints(5_500_000_000, false, points); got != 12.5 {
		t.Fatalf("expected fixed mode to preserve custom multiplier above 4x, got %v", got)
	}
	if got := calculateAIStagedTokenMultiplierWithPoints(5_500_000_000, true, points); got != 4.625 {
		t.Fatalf("expected smooth mode to interpolate custom multiplier range without clamping, got %v", got)
	}
	if got := calculateAIStagedTokenMultiplierWithPoints(9_000_000_000, true, points); got != -3.25 {
		t.Fatalf("expected smooth tail to preserve custom negative multiplier, got %v", got)
	}
}

func TestCalculateAIStagedTokenMultiplierInterpolatesFiniteExtremesWithoutOverflow(t *testing.T) {
	points := []service.AIStagedTokenMultiplierPoint{
		{Tokens: 0, Multiplier: math.MaxFloat64},
		{Tokens: 1, Multiplier: math.MaxFloat64},
		{Tokens: 3, Multiplier: -math.MaxFloat64},
	}
	if got := calculateAIStagedTokenMultiplierWithPoints(2, true, points); got != 0 {
		t.Fatalf("expected midpoint interpolation between finite extremes to be zero, got %v", got)
	}
}

func TestCalculateAIStagedTokenMultiplierKeepsTailNodeMultiplierConstant(t *testing.T) {
	points := []service.AIStagedTokenMultiplierPoint{
		{Tokens: 0, Multiplier: 4},
		{Tokens: 3000, Multiplier: 2},
		{Tokens: 80000, Multiplier: 0.3},
	}
	for _, tokens := range []int64{80000, 100000, 250000} {
		if got := calculateAIStagedTokenMultiplierWithPoints(tokens, true, points); got != 0.3 {
			t.Errorf("tokens=%d: expected the final node multiplier to stay constant, got %v", tokens, got)
		}
	}
}

func TestCalculateAIStagedTokenMultiplierRoundsSmoothValuesToMoneyPrecision(t *testing.T) {
	points := []service.AIStagedTokenMultiplierPoint{
		{Tokens: 0, Multiplier: 1.23456789},
		{Tokens: 2, Multiplier: 1.23456789},
		{Tokens: 4, Multiplier: 0.12345678},
	}
	if got := calculateAIStagedTokenMultiplierWithPoints(3, true, points); got != 0.679012 {
		t.Fatalf("expected smooth multiplier rounded to six decimal places, got %.9f", got)
	}
	if got := calculateAIStagedTokenMultiplierWithPoints(1, true, points); got != 1.234568 {
		t.Fatalf("expected first smooth interval endpoint value rounded to six decimal places, got %.9f", got)
	}
	if got := calculateAIStagedTokenMultiplierWithPoints(5, true, points); got != 0.123457 {
		t.Fatalf("expected constant tail value rounded to six decimal places, got %.9f", got)
	}
}

func TestCalculateAIStagedTokenBillingPricesEachModelResponseBeforeRounding(t *testing.T) {
	price := service.ResolvedAIModelTokenPrice{
		ModelName:           "model-a",
		Multiplier:          2,
		InputUnitPrice:      1,
		CachedUnitPrice:     0.5,
		CacheWriteUnitPrice: 1.5,
		OutputUnitPrice:     2,
	}
	usage := searchpkg.AISearchUsage{ModelCalls: []searchpkg.AIModelCallUsage{
		{Index: 1, Model: "model-a", InputTokens: 1_000_000, TotalTokens: 3_000},
		{Index: 2, Model: "model-a", InputTokens: 2_000_000, CachedInputTokens: 500_000, CacheWriteTokens: 100_000, OutputTokens: 1_000_000, TotalTokens: 99_999},
	}}

	got := calculateAIStagedTokenBilling(price, usage, service.AIStagedTokenBillingSettings{Enabled: true}, true)
	// First call: base 1.0 * 2x. Second call: 1.5 + 0.25 + 0.15 + 2 = 3.9 * 0.65x.
	if got.BaseAmount != 4.9 || got.Amount != 4.535 {
		t.Fatalf("expected unrounded total base/staged amount 4.9/4.535, got %v/%v", got.BaseAmount, got.Amount)
	}
	if len(got.Calls) != 2 {
		t.Fatalf("expected one explanation per model response, got %+v", got.Calls)
	}
	if got.Calls[0].StageMultiplier != 2 || got.Calls[0].FinalMultiplier != 4 {
		t.Fatalf("expected price multiplier * stage multiplier for first response, got %+v", got.Calls[0])
	}
	if got.Calls[1].StageMultiplier != 0.65 || got.Calls[1].FinalMultiplier != 1.3 {
		t.Fatalf("expected price multiplier * stage multiplier for second response, got %+v", got.Calls[1])
	}
	if got.RoundedAmount != 4.535 {
		t.Fatalf("expected final rounding once at money precision, got %v", got.RoundedAmount)
	}
}

func TestCalculateAIStagedTokenBillingUsesOneAggregateFallbackWhenCallDetailsMissing(t *testing.T) {
	price := service.ResolvedAIModelTokenPrice{ModelName: "model-a", Multiplier: 1.5, InputUnitPrice: 2}
	usage := searchpkg.AISearchUsage{InputTokens: 1_000_000, TotalTokens: 3_000}
	got := calculateAIStagedTokenBilling(price, usage, service.AIStagedTokenBillingSettings{Enabled: true}, true)
	if got.BaseAmount != 2 || got.Amount != 4 || got.RoundedAmount != 4 || len(got.Calls) != 1 {
		t.Fatalf("expected one backwards-compatible aggregate call, got %+v", got)
	}
	if call := got.Calls[0]; call.Amount != 4 || call.StageMultiplier != 2 || call.FinalMultiplier != 3 || call.CallIndex != 0 {
		t.Fatalf("expected aggregate fallback explanation, got %+v", call)
	}
}

func TestCalculateAIStagedTokenBillingKeepsCallsUnpricedAtZero(t *testing.T) {
	price := service.ResolvedAIModelTokenPrice{Multiplier: 3}
	got := calculateAIStagedTokenBilling(price, searchpkg.AISearchUsage{ModelCalls: []searchpkg.AIModelCallUsage{{Index: 1, Model: "unpriced", TotalTokens: 1000}}}, service.AIStagedTokenBillingSettings{Enabled: true}, false)
	if got.BaseAmount != 0 || got.RoundedAmount != 0 {
		t.Fatalf("unpriced call must remain zero, got %+v", got)
	}
	if len(got.Calls) != 1 || got.Calls[0].Applicable {
		t.Fatalf("expected non-applicable explanation for zero-price call, got %+v", got.Calls)
	}
}

func TestApplyAIStagedBillingToSearchAuditRefreshesRawResponse(t *testing.T) {
	usage := searchpkg.AISearchUsage{
		Trace: []searchpkg.AISearchTrace{{
			Stage:          "model_response",
			ModelCallIndex: 1,
			InputTokens:    1000,
			TotalTokens:    1000,
		}},
	}
	billing := calculateAIStagedTokenBilling(
		service.ResolvedAIModelTokenPrice{ModelName: "model-a", Multiplier: 1, InputUnitPrice: 1},
		searchpkg.AISearchUsage{ModelCalls: []searchpkg.AIModelCallUsage{{Index: 1, Model: "model-a", InputTokens: 1000, TotalTokens: 1000}}},
		service.AIStagedTokenBillingSettings{Enabled: true},
		true,
	)
	audit := searchAuditMetadata{RawResponse: `{"status":"success"}`}
	applyAIStagedBillingToSearchAudit(&audit, usage.Trace, []searchBillingCharge{{
		Provider:        searchModeAI,
		AIStagedBilling: &billing,
		AIPrice:         service.ResolvedAIModelTokenPrice{ModelName: "model-a", Multiplier: 1},
		AIPriceMatched:  true,
		AIStageSettings: service.AIStagedTokenBillingSettings{Enabled: true},
	}})

	var payload struct {
		AISearchTrace []searchpkg.AISearchTrace `json:"aiSearchTrace"`
	}
	if err := json.Unmarshal([]byte(audit.RawResponse), &payload); err != nil {
		t.Fatalf("unmarshal refreshed audit response: %v", err)
	}
	if len(payload.AISearchTrace) != 1 || payload.AISearchTrace[0].StageMultiplier != 4 || !payload.AISearchTrace[0].MultiplierApplicable {
		t.Fatalf("expected final multiplier in refreshed audit response, got %+v", payload.AISearchTrace)
	}
}

func TestCalculateAIProgressiveBillingSchemeBCheckpointsAndMonotonicity(t *testing.T) {
	cfg := service.DefaultAIProgressiveBillingConfig()
	solPrice := service.ResolvedAIModelTokenPrice{
		ModelName:           "gpt-6.1-sol",
		Multiplier:          1,
		InputPrice:          2,
		CachedPrice:         2,
		CacheWritePrice:     2.5,
		OutputPrice:         10,
		InputUnitPrice:      2,
		CachedUnitPrice:     2,
		CacheWriteUnitPrice: 2.5,
		OutputUnitPrice:     10,
	}
	settings := service.AIStagedTokenBillingSettings{
		Strategy:    service.AIBillingStrategyProgressive,
		Progressive: cfg,
	}

	// Verify exact historical sample checkpoints from the backup analysis.
	cases := []struct {
		name     string
		in, out  int64
		wantAmt  float64
		wantMin  float64
		wantProg float64
	}{
		{name: "tiny_138_tok", in: 124, out: 14, wantAmt: 0.022834, wantMin: 0.022, wantProg: 0.0008342},
		{name: "recent_peak_1470_tok", in: 1451, out: 19, wantAmt: 0.028505, wantMin: 0.022, wantProg: 0.0065052},
		{name: "classic_peak_5700_tok", in: 5683, out: 17, wantAmt: 0.033572, wantMin: 0.022, wantProg: 0.0115716},
		{name: "tier3_11730_tok", in: 11720, out: 10, wantAmt: 0.040197, wantMin: 0.022, wantProg: 0.018197},
		{name: "tier4_23997_tok", in: 23922, out: 75, wantAmt: 0.053047, wantMin: 0.022, wantProg: 0.031047},
		{name: "tier5_53911_tok", in: 53859, out: 52, wantAmt: 0.078045, wantMin: 0.022, wantProg: 0.0560452},
		{name: "tier7_147705_tok", in: 147671, out: 34, wantAmt: 0.139455, wantMin: 0.022, wantProg: 0.1174546},
	}

	prev := 0.0
	for _, tc := range cases {
		usage := searchpkg.AISearchUsage{
			ModelCalls: []searchpkg.AIModelCallUsage{{
				Index:        1,
				Model:        "gpt-6.1-sol",
				InputTokens:  tc.in,
				OutputTokens: tc.out,
				TotalTokens:  tc.in + tc.out,
			}},
		}
		got := calculateAIStagedTokenBilling(solPrice, usage, settings, true)
		if got.RoundedAmount != tc.wantAmt {
			t.Fatalf("%s: got amount %.6f, want %.6f (detail=%+v)", tc.name, got.RoundedAmount, tc.wantAmt, got.Calls[0])
		}
		if got.RoundedAmount < cfg.MinFee {
			t.Fatalf("%s: amount %.6f dropped below minFee %.6f", tc.name, got.RoundedAmount, cfg.MinFee)
		}
		if got.RoundedAmount <= prev {
			t.Fatalf("%s: expected strictly increasing cost > %.6f, got %.6f", tc.name, prev, got.RoundedAmount)
		}
		prev = got.RoundedAmount
		call := got.Calls[0]
		if call.BillingMode != service.AIBillingStrategyProgressive || call.MinFee != tc.wantMin || math.Abs(call.ProgressiveAmount-tc.wantProg) > 1e-6 {
			t.Fatalf("%s: unexpected progressive breakdown: %+v", tc.name, call)
		}
	}

	// Verify strict monotonicity & concavity across fine baseAmount grid from 0.0001 to 0.50.
	prevCost := cfg.MinFee
	prevSlope := math.Inf(1)
	step := 0.001
	for b := step; b <= 0.50; b += step {
		_, _, cost := calculateAIProgressiveAmount(b, cfg)
		if cost <= prevCost {
			t.Fatalf("progressive cost not strictly increasing at base=%.4f: prev=%.8f curr=%.8f", b, prevCost, cost)
		}
		slope := (cost - prevCost) / step
		if slope > prevSlope+1e-9 {
			t.Fatalf("progressive marginal slope increased at base=%.4f: prev=%.6f curr=%.6f", b, prevSlope, slope)
		}
		prevCost = cost
		prevSlope = slope
	}
}

func TestCalculateAIProgressiveBillingMultiRoundRowMultiplierAndZeroGuards(t *testing.T) {
	cfg := service.DefaultAIProgressiveBillingConfig()
	settings := service.AIStagedTokenBillingSettings{
		Strategy:    service.AIBillingStrategyProgressive,
		Progressive: cfg,
	}

	// Multi-round deep search with row multiplier 2.0: each call priced independently, rounded once.
	price := service.ResolvedAIModelTokenPrice{
		ModelName:       "gpt-6.1-sol",
		Multiplier:      2,
		InputPrice:      2,
		CachedPrice:     2,
		OutputPrice:     10,
		InputUnitPrice:  4,
		CachedUnitPrice: 4,
		OutputUnitPrice: 20,
	}
	usage := searchpkg.AISearchUsage{
		ModelCalls: []searchpkg.AIModelCallUsage{
			{Index: 1, Model: "gpt-6.1-sol", Round: 1, InputTokens: 1500, OutputTokens: 10, TotalTokens: 1510},
			{Index: 2, Model: "gpt-6.1-sol", Round: 2, InputTokens: 3000, OutputTokens: 20, TotalTokens: 3020},
		},
		Trace: []searchpkg.AISearchTrace{
			{Stage: "第 1 轮模型响应", ModelCallIndex: 1, InputTokens: 1500, OutputTokens: 10, TotalTokens: 1510},
			{Stage: "第 2 轮模型响应", ModelCallIndex: 2, InputTokens: 3000, OutputTokens: 20, TotalTokens: 3020},
		},
	}
	got := calculateAIStagedTokenBilling(price, usage, settings, true)
	// Call 1 base = (1500*4 + 10*20)/1e6 = 0.0062 -> 0.022 + 0.003*2.15 + 0.0032*0.60 = 0.030370
	// Call 2 base = (3000*4 + 20*20)/1e6 = 0.0124 -> 0.022 + 0.003*2.15 + 0.009*0.60 + 0.0004*0.55 = 0.034070
	wantTotal := 0.064440
	if got.RoundedAmount != wantTotal {
		t.Fatalf("multi-round progressive total: got %.6f, want %.6f (calls=%+v)", got.RoundedAmount, wantTotal, got.Calls)
	}
	// Verify FinalMultiplier reflects row multiplier (2.0) * (amount / baseAmount) = amount / unmultipliedBaseline.
	wantFinal1 := service.RoundAIStagedTokenMultiplier(2.0 * (0.03037 / 0.0062))
	if got.Calls[0].FinalMultiplier != wantFinal1 {
		t.Fatalf("call1 final multiplier: got %.6f, want %.6f", got.Calls[0].FinalMultiplier, wantFinal1)
	}
	traces := decorateAIStagedBillingTrace(usage.Trace, got, price, settings, true)
	if len(traces) != 2 || traces[0].StageBillingMode != service.AIBillingStrategyProgressive || !traces[0].MultiplierApplicable {
		t.Fatalf("unexpected progressive trace decoration: %+v", traces)
	}

	// Snapshot includes progressive metadata and per-call breakdown.
	snapshot := appendAIStagedBillingSnapshot("provider=ai pricing=model_price_table", settings, got, got.BaseAmount, got.RoundedAmount, true)
	for _, needle := range []string{
		"aiBillingStrategy=progressive",
		"stageBillingEnabled=false",
		"stageBillingMode=progressive",
		"progressiveMinFee=0.022000",
		"progressiveTiers=",
		"billingMode%3Dprogressive",
		"minFee%3D0.022000",
		"progressiveAmount%3D",
	} {
		if !strings.Contains(snapshot, needle) {
			t.Fatalf("snapshot missing %q: %s", needle, snapshot)
		}
	}

	// Zero-token, unpriced, and zero-price models must stay 0 (never charge minFee).
	zeroUsage := calculateAIStagedTokenBilling(price, searchpkg.AISearchUsage{ModelCalls: []searchpkg.AIModelCallUsage{{Index: 1, Model: "gpt-6.1-sol", TotalTokens: 0}}}, settings, true)
	if zeroUsage.RoundedAmount != 0 || zeroUsage.Calls[0].Applicable {
		t.Fatalf("zero-token call must stay 0 in progressive mode, got %+v", zeroUsage)
	}
	unpriced := calculateAIStagedTokenBilling(price, searchpkg.AISearchUsage{ModelCalls: []searchpkg.AIModelCallUsage{{Index: 1, Model: "unpriced", InputTokens: 1000, TotalTokens: 1000}}}, settings, false)
	if unpriced.RoundedAmount != 0 || unpriced.Calls[0].Applicable {
		t.Fatalf("unpriced call must stay 0 in progressive mode, got %+v", unpriced)
	}
	freeModel := service.ResolvedAIModelTokenPrice{ModelName: "omni-moderation-latest", Multiplier: 1}
	freeCall := calculateAIStagedTokenBilling(freeModel, searchpkg.AISearchUsage{ModelCalls: []searchpkg.AIModelCallUsage{{Index: 1, Model: "omni-moderation-latest", InputTokens: 1000, TotalTokens: 1000}}}, settings, true)
	if freeCall.RoundedAmount != 0 || freeCall.Calls[0].Applicable {
		t.Fatalf("zero-price model must stay 0 in progressive mode, got %+v", freeCall)
	}

	// Aggregate fallback (legacy callers without ModelCalls).
	agg := calculateAIStagedTokenBilling(
		service.ResolvedAIModelTokenPrice{ModelName: "gpt-6.1-sol", Multiplier: 1, InputUnitPrice: 2, CachedUnitPrice: 2, OutputUnitPrice: 10},
		searchpkg.AISearchUsage{InputTokens: 1451, OutputTokens: 19, TotalTokens: 1470},
		settings,
		true,
	)
	if agg.RoundedAmount != 0.028505 || len(agg.Calls) != 1 || agg.Calls[0].BillingMode != service.AIBillingStrategyProgressive {
		t.Fatalf("aggregate fallback progressive billing mismatch: %+v", agg)
	}
}
