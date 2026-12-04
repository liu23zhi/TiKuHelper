package service

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/pkg/logger"
)

// 本文件钉住 2026-12-05 修复的两条口径。两条都是**现场故障的直接复现**，
// 不是假想的边界：
//
//  1. 模型照提示词返回 stars=0 / contentScore=0（「截图里读不出依据」）。
//     旧实现把 0 当非法值，返回 ErrReviewRebateInvalidInput（HTTP 400），
//     整条评价落到 agent_score_run=failed，且失败点在打分器**之外**，
//     连 trace 都写不出来 —— 界面只有「评分失败」四个字。
//  2. 模型给出越界分数（9 星）。这属于「模型没按格式答」= 上游问题，
//     必须是 ErrReviewRebateScoringFailed（管理端 502「可重试」），
//     而不是 InvalidInput（400「参数无效」）—— 后者会让运营去改自己的输入。

// 模型说「读不出依据」时：分数 0 照样落库、强制人工、不算金额、不套规则。
func TestReviewRebateZeroEvidenceGoesToManualReviewWithTrace(t *testing.T) {
	t.Chdir(t.TempDir())
	db := newReviewRebateScorerTestDB(t)
	setReviewRebateSwitch(t, db, true)
	user := seedReviewRebateUser(t, db, 91, "rr-zero-evidence", "user")
	program := seedReviewRebateProgram(t, db, true, 3, 5.04, 0.6)
	// 规则覆盖 0 星：如果实现错误地「按 0 分去匹配规则」，就会命中它并算出金额。
	seedReviewRebateRule(t, db, entity.ReviewRebateRule{
		ProgramID: program.ID, MinStars: 0, MaxStars: 5, MinContentScore: 0, MaxContentScore: 10,
		Amount: 5, Priority: 1, Enabled: true,
	})

	logDir := t.TempDir()
	prevLogDir := *logger.LogDir
	*logger.LogDir = logDir
	if err := logger.SetupGinLog(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = logger.Close(); *logger.LogDir = prevLogDir })

	digest := reviewRebateFixtureDigest("z1")
	claim, err := CreateReviewRebateClaimWithDB(db, ReviewRebateClaimCreateInput{
		ProgramID:        program.ID,
		UserID:           user.ID,
		ScreenshotPath:   writeReviewRebateTestScreenshot(t, user.ID, digest),
		ScreenshotSHA256: digest,
	})
	if err != nil {
		t.Fatalf("create claim: %v", err)
	}

	const rationale = "截图显示的是串口调试工具，未显示评价星级与正文，无法据此评分。"
	completer := &fakeReviewRebateCompleter{response: agentJSON(0, 0, 0.05, rationale)}
	scored, err := ScoreReviewRebateClaimWithDB(db, claim.ID, NewReviewRebateAgentScorer(db, completer))
	if err != nil {
		t.Fatalf("0 stars is a legitimate %q answer, must not fail: %v", "no evidence", err)
	}

	// 1) 落库：分数 0、状态强制人工、金额 0、规则 0。
	if scored.Status != entity.ReviewRebateStatusPendingReview {
		t.Fatalf("status = %q, want %q (no evidence must go to human review)",
			scored.Status, entity.ReviewRebateStatusPendingReview)
	}
	if scored.AgentStars != 0 || scored.AgentContentScore != 0 {
		t.Fatalf("model-declared zeros must be persisted as-is, got %+v", scored)
	}
	if scored.AgentScorer != ReviewRebateScorerKindAgent {
		t.Fatalf("scorer provenance = %q, want agent", scored.AgentScorer)
	}
	if scored.AwardAmount != 0 || scored.MatchedRuleID != 0 {
		t.Fatalf("no evidence must not match a rule or compute an amount, got amount=%.2f rule=%d",
			scored.AwardAmount, scored.MatchedRuleID)
	}
	// 2) 理由必须是模型原文：管理员靠它判断要不要自己看图。
	if !strings.Contains(scored.AgentRationale, "串口调试工具") {
		t.Fatalf("rationale must keep what the model actually saw, got %q", scored.AgentRationale)
	}
	// 3) 绝不能发钱。
	var awards int64
	if err := db.Model(&entity.ReviewRebateAward{}).Count(&awards).Error; err != nil {
		t.Fatalf("count awards: %v", err)
	}
	if awards != 0 {
		t.Fatalf("no-evidence scoring must never award, got %d", awards)
	}

	// 4) trace 必须落到独立文件，且 outcome 能与「正常给分」区分。
	trace := readReviewRebateTrace(t, logDir)
	if !strings.Contains(trace, `"outcome":"no_evidence"`) {
		t.Fatalf("trace must record outcome=no_evidence, got %s", trace)
	}
	if !strings.Contains(trace, rationale) {
		t.Fatalf("trace must carry the model rationale, got %s", trace)
	}
}

// 越界分数：必须报「打分失败」（可重试），不是「参数无效」；且必须留下 trace。
//
// 为什么用**注入打分器**而不是让模型回 9 星：模型回 9 星会被
// ParseReviewRebateAgentScore 先拦下（那条路径已有 outcome=parse_error 的 trace）。
// 这里要覆盖的是**取值域校验层** —— 将来若有别的打分实现（或解析放宽）
// 直接返回越界值，这一层必须把它当上游问题、并自己补一条 trace。
func TestReviewRebateOutOfRangeScoreIsScoringFailureWithTrace(t *testing.T) {
	t.Chdir(t.TempDir())
	db := newReviewRebateScorerTestDB(t)
	setReviewRebateSwitch(t, db, true)
	user := seedReviewRebateUser(t, db, 92, "rr-out-of-range", "user")
	program := seedReviewRebateProgram(t, db, true, 3, 5.04, 0.6)

	logDir := t.TempDir()
	prevLogDir := *logger.LogDir
	*logger.LogDir = logDir
	if err := logger.SetupGinLog(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = logger.Close(); *logger.LogDir = prevLogDir })

	digest := reviewRebateFixtureDigest("z2")
	claim, err := CreateReviewRebateClaimWithDB(db, ReviewRebateClaimCreateInput{
		ProgramID:        program.ID,
		UserID:           user.ID,
		ScreenshotPath:   writeReviewRebateTestScreenshot(t, user.ID, digest),
		ScreenshotSHA256: digest,
	})
	if err != nil {
		t.Fatalf("create claim: %v", err)
	}

	scorer := &outOfRangeReviewRebateScorer{
		score: ReviewRebateScore{Stars: 9, ContentScore: 8, Confidence: 0.9, Rationale: "星数越界"},
	}
	_, err = ScoreReviewRebateClaimWithDB(db, claim.ID, scorer)
	if err == nil {
		t.Fatal("out-of-range stars must fail")
	}
	if !errors.Is(err, ErrReviewRebateScoringFailed) {
		t.Fatalf("err = %v, want ErrReviewRebateScoringFailed (upstream/format problem, retryable)", err)
	}
	if errors.Is(err, ErrReviewRebateInvalidInput) {
		t.Fatalf("err = %v, must not be ErrReviewRebateInvalidInput (that renders as «invalid parameter»)", err)
	}

	// 分数一个都不能写；租约必须标 failed，让管理端能「重试评分」。
	var stored entity.ReviewRebateClaim
	if err := db.Where("id = ?", claim.ID).First(&stored).Error; err != nil {
		t.Fatalf("reload claim: %v", err)
	}
	if stored.Status != entity.ReviewRebateStatusSubmitted {
		t.Fatalf("status = %q, want submitted", stored.Status)
	}
	if stored.AgentScoreRun != reviewRebateScoreFailed {
		t.Fatalf("agent_score_run = %q, want %q", stored.AgentScoreRun, reviewRebateScoreFailed)
	}
	if stored.AgentStars != 0 || stored.AgentContentScore != 0 {
		t.Fatalf("failed scoring must not write any score, got %+v", stored)
	}

	// 这是本用例存在的**主要理由**：越界是「最需要看原始值」的失败，
	// 旧实现在校验失败处直接 return，trace 一个字都没有。
	trace := readReviewRebateTrace(t, logDir)
	if !strings.Contains(trace, `"outcome":"score_invalid"`) {
		t.Fatalf("trace must record outcome=score_invalid, got %s", trace)
	}
	if !strings.Contains(trace, `"stars":9`) {
		t.Fatalf("trace must carry the raw parsed values, got %s", trace)
	}
}

// outOfRangeReviewRebateScorer 直接返回越界分数，绕开解析层，专门打取值域校验。
type outOfRangeReviewRebateScorer struct {
	score ReviewRebateScore
}

func (s *outOfRangeReviewRebateScorer) Score(entity.ReviewRebateClaim) (ReviewRebateScore, error) {
	return s.score, nil
}

// 让取值域校验路径也能写 trace：只有提供 reviewRebateTraceFor 的打分器才写，
// 没有过程信息的实现（本测试用不到）保持静默。
func (s *outOfRangeReviewRebateScorer) reviewRebateTraceFor() (reviewRebateTraceContext, bool) {
	return reviewRebateTraceContext{Model: "fixture-model", StartedAt: time.Now()}, true
}

// readReviewRebateTrace 读取独立 trace 文件内容（不存在则返回空串）。
func readReviewRebateTrace(t *testing.T, dir string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "Tiku-review-rebate.txt"))
	if err != nil {
		if os.IsNotExist(err) {
			return ""
		}
		t.Fatalf("read trace: %v", err)
	}
	return string(raw)
}
