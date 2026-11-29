package service

import (
	"strings"
	"sync"
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
)

// TODO.md §16.4 第二项：规则动作驱动自动批准 / 自动驳回。
//
// 这是**唯一会自己发钱**的路径，所以每条准入门槛都单独一条用例：
//   - stub 打分器（按哈希派生星级）不得自动放行；
//   - 置信度不足不得自动放行；
//   - 规则动作为 manual 不得自动放行；
//   - 自动批准只留一条 award，且复核人记为系统（0）；
//   - 自动驳回不产生 award，理由带规则里填的用户可见文案。

func TestReviewRebateAutoApproveWhenEvidenceIsSufficient(t *testing.T) {
	db := newIsolatedReviewRebateScorerTestDB(t)
	setReviewRebateSwitch(t, db, true)
	user := seedReviewRebateUser(t, db, 201, "rr-auto-approve", "user")
	program := seedReviewRebateProgram(t, db, true, 3, 5.04, 0.6)
	seedReviewRebateRule(t, db, entity.ReviewRebateRule{
		ProgramID: program.ID, MinStars: 5, MaxStars: 5, MinContentScore: 8, MaxContentScore: 10,
		Amount: 0.8, Priority: 20, Enabled: true, Action: entity.ReviewRebateRuleActionApprove,
	})
	digest := reviewRebateFixtureDigest("auto-approve")
	claim, err := CreateReviewRebateClaimWithDB(db, ReviewRebateClaimCreateInput{
		ProgramID: program.ID, Source: entity.ReviewRebateSourceEdge, UserID: user.ID,
		ScreenshotPath: writeReviewRebateTestScreenshot(t, user.ID, digest), ScreenshotSHA256: digest,
	})
	if err != nil {
		t.Fatalf("create claim: %v", err)
	}

	if _, err := ScoreReviewRebateClaimWithDB(db, claim.ID, fixedScoreScorer(5, 9, 0.93)); err != nil {
		t.Fatalf("score: %v", err)
	}

	decided, err := GetReviewRebateClaimWithDB(db, claim.ID)
	if err != nil {
		t.Fatalf("reload claim: %v", err)
	}
	if decided.Status != entity.ReviewRebateStatusApproved {
		t.Fatalf("status = %q, want approved by the auto rule", decided.Status)
	}
	if decided.ReviewedByUserID != 0 {
		t.Fatalf("reviewedByUserID = %d, want 0 for a system decision", decided.ReviewedByUserID)
	}
	if !strings.HasPrefix(decided.ReviewNote, ReviewRebateSystemReviewNotePrefix) {
		t.Fatalf("reviewNote = %q, want the 系统按规则处理 prefix", decided.ReviewNote)
	}
	var awards int64
	if err := db.Model(&entity.ReviewRebateAward{}).Where("claim_id = ?", claim.ID).Count(&awards).Error; err != nil {
		t.Fatalf("count awards: %v", err)
	}
	if awards != 1 {
		t.Fatalf("awards = %d, want exactly 1", awards)
	}
}

func TestReviewRebateAutoDecisionSkipsStubScorer(t *testing.T) {
	db := newIsolatedReviewRebateScorerTestDB(t)
	setReviewRebateSwitch(t, db, true)
	user := seedReviewRebateUser(t, db, 202, "rr-auto-stub", "user")
	program := seedReviewRebateProgram(t, db, true, 3, 5.04, 0.6)
	seedReviewRebateRule(t, db, entity.ReviewRebateRule{
		ProgramID: program.ID, MinStars: 5, MaxStars: 5, MinContentScore: 8, MaxContentScore: 10,
		Amount: 0.8, Priority: 20, Enabled: true, Action: entity.ReviewRebateRuleActionApprove,
	})
	digest := reviewRebateFixtureDigest("auto-stub")
	claim, err := CreateReviewRebateClaimWithDB(db, ReviewRebateClaimCreateInput{
		ProgramID: program.ID, Source: entity.ReviewRebateSourceEdge, UserID: user.ID,
		ScreenshotPath: writeReviewRebateTestScreenshot(t, user.ID, digest), ScreenshotSHA256: digest,
	})
	if err != nil {
		t.Fatalf("create claim: %v", err)
	}
	// 占位打分器：分数由截图摘要派生，不构成任何核验。它给出的 5 星不能自动发钱。
	stub := ReviewRebateScorerFunc(func(entity.ReviewRebateClaim) (ReviewRebateScore, error) {
		return ReviewRebateScore{Stars: 5, ContentScore: 10, Confidence: 1, Rationale: "hash-derived", Scorer: "stub"}, nil
	})
	if _, err := ScoreReviewRebateClaimWithDB(db, claim.ID, stub); err != nil {
		t.Fatalf("score: %v", err)
	}
	decided, err := GetReviewRebateClaimWithDB(db, claim.ID)
	if err != nil {
		t.Fatalf("reload claim: %v", err)
	}
	if decided.Status == entity.ReviewRebateStatusApproved {
		t.Fatal("stub scores must never auto-approve a payout")
	}
	var awards int64
	if err := db.Model(&entity.ReviewRebateAward{}).Where("claim_id = ?", claim.ID).Count(&awards).Error; err != nil {
		t.Fatalf("count awards: %v", err)
	}
	if awards != 0 {
		t.Fatalf("awards = %d, want 0 for a stub score", awards)
	}
}

func TestReviewRebateAutoDecisionSkipsLowConfidence(t *testing.T) {
	db := newIsolatedReviewRebateScorerTestDB(t)
	setReviewRebateSwitch(t, db, true)
	user := seedReviewRebateUser(t, db, 203, "rr-auto-lowconf", "user")
	program := seedReviewRebateProgram(t, db, true, 3, 5.04, 0.6)
	seedReviewRebateRule(t, db, entity.ReviewRebateRule{
		ProgramID: program.ID, MinStars: 5, MaxStars: 5, MinContentScore: 8, MaxContentScore: 10,
		Amount: 0.8, Priority: 20, Enabled: true, Action: entity.ReviewRebateRuleActionApprove,
	})
	digest := reviewRebateFixtureDigest("auto-lowconf")
	claim, err := CreateReviewRebateClaimWithDB(db, ReviewRebateClaimCreateInput{
		ProgramID: program.ID, Source: entity.ReviewRebateSourceEdge, UserID: user.ID,
		ScreenshotPath: writeReviewRebateTestScreenshot(t, user.ID, digest), ScreenshotSHA256: digest,
	})
	if err != nil {
		t.Fatalf("create claim: %v", err)
	}
	if _, err := ScoreReviewRebateClaimWithDB(db, claim.ID, fixedScoreScorer(5, 9, 0.2)); err != nil {
		t.Fatalf("score: %v", err)
	}
	decided, err := GetReviewRebateClaimWithDB(db, claim.ID)
	if err != nil {
		t.Fatalf("reload claim: %v", err)
	}
	if decided.Status != entity.ReviewRebateStatusPendingReview {
		t.Fatalf("status = %q, want pending_review for a low-confidence score", decided.Status)
	}
}

func TestReviewRebateAutoDecisionSkipsManualRule(t *testing.T) {
	db := newIsolatedReviewRebateScorerTestDB(t)
	setReviewRebateSwitch(t, db, true)
	user := seedReviewRebateUser(t, db, 204, "rr-auto-manual", "user")
	program := seedReviewRebateProgram(t, db, true, 3, 5.04, 0.6)
	seedReviewRebateRule(t, db, entity.ReviewRebateRule{
		ProgramID: program.ID, MinStars: 5, MaxStars: 5, MinContentScore: 8, MaxContentScore: 10,
		Amount: 0.8, Priority: 20, Enabled: true, Action: entity.ReviewRebateRuleActionManual,
	})
	digest := reviewRebateFixtureDigest("auto-manual")
	claim, err := CreateReviewRebateClaimWithDB(db, ReviewRebateClaimCreateInput{
		ProgramID: program.ID, Source: entity.ReviewRebateSourceEdge, UserID: user.ID,
		ScreenshotPath: writeReviewRebateTestScreenshot(t, user.ID, digest), ScreenshotSHA256: digest,
	})
	if err != nil {
		t.Fatalf("create claim: %v", err)
	}
	if _, err := ScoreReviewRebateClaimWithDB(db, claim.ID, fixedScoreScorer(5, 9, 0.95)); err != nil {
		t.Fatalf("score: %v", err)
	}
	decided, err := GetReviewRebateClaimWithDB(db, claim.ID)
	if err != nil {
		t.Fatalf("reload claim: %v", err)
	}
	if decided.Status != entity.ReviewRebateStatusScored {
		t.Fatalf("status = %q, want scored (manual rule keeps the human in the loop)", decided.Status)
	}
	var awards int64
	if err := db.Model(&entity.ReviewRebateAward{}).Where("claim_id = ?", claim.ID).Count(&awards).Error; err != nil {
		t.Fatalf("count awards: %v", err)
	}
	if awards != 0 {
		t.Fatalf("awards = %d, want 0 for a manual rule", awards)
	}
}

// 并发与重试：同一条 claim 被系统处置两次（重试、重复入队、人工同时点）时，
// 只能留下一条 award —— 这条由 award 的 claim_id 唯一索引兜底，
// 用例要证明的是「第二次不会变成 500，也不会多一条钱」。
func TestReviewRebateAutoDecisionIsIdempotentUnderConcurrency(t *testing.T) {
	db := newIsolatedReviewRebateScorerTestDB(t)
	setReviewRebateSwitch(t, db, true)
	user := seedReviewRebateUser(t, db, 206, "rr-auto-idem", "user")
	program := seedReviewRebateProgram(t, db, true, 3, 5.04, 0.6)
	seedReviewRebateRule(t, db, entity.ReviewRebateRule{
		ProgramID: program.ID, MinStars: 5, MaxStars: 5, MinContentScore: 8, MaxContentScore: 10,
		Amount: 0.8, Priority: 20, Enabled: true, Action: entity.ReviewRebateRuleActionApprove,
	})
	digest := reviewRebateFixtureDigest("auto-idem")
	claim, err := CreateReviewRebateClaimWithDB(db, ReviewRebateClaimCreateInput{
		ProgramID: program.ID, Source: entity.ReviewRebateSourceEdge, UserID: user.ID,
		ScreenshotPath: writeReviewRebateTestScreenshot(t, user.ID, digest), ScreenshotSHA256: digest,
	})
	if err != nil {
		t.Fatalf("create claim: %v", err)
	}
	if _, err := ScoreReviewRebateClaimWithDB(db, claim.ID, fixedScoreScorer(5, 9, 0.9)); err != nil {
		t.Fatalf("score: %v", err)
	}

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			_, errs[slot] = decideReviewRebateClaimBySystemWithDB(db, claim.ID, true, ReviewRebateSystemReviewNotePrefix+"重放")
		}(i)
	}
	wg.Wait()

	var awards int64
	if err := db.Model(&entity.ReviewRebateAward{}).Where("claim_id = ?", claim.ID).Count(&awards).Error; err != nil {
		t.Fatalf("count awards: %v", err)
	}
	if awards != 1 {
		t.Fatalf("awards = %d after two concurrent system decisions, want exactly 1", awards)
	}
	// 至少一次成功；另一次可以是幂等返回或状态冲突，但不能两个都失败。
	if errs[0] != nil && errs[1] != nil {
		t.Fatalf("both concurrent decisions failed: %v / %v", errs[0], errs[1])
	}
}

func TestReviewRebateAutoRejectUsesRuleReason(t *testing.T) {
	db := newIsolatedReviewRebateScorerTestDB(t)
	setReviewRebateSwitch(t, db, true)
	user := seedReviewRebateUser(t, db, 205, "rr-auto-reject", "user")
	program := seedReviewRebateProgram(t, db, true, 3, 5.04, 0.6)
	seedReviewRebateRule(t, db, entity.ReviewRebateRule{
		ProgramID: program.ID, MinStars: 1, MaxStars: 2, MinContentScore: 1, MaxContentScore: 3,
		Amount: 0, Priority: 20, Enabled: true,
		Action: entity.ReviewRebateRuleActionReject, RejectReason: "截图与评价内容不一致",
	})
	digest := reviewRebateFixtureDigest("auto-reject")
	claim, err := CreateReviewRebateClaimWithDB(db, ReviewRebateClaimCreateInput{
		ProgramID: program.ID, Source: entity.ReviewRebateSourceEdge, UserID: user.ID,
		ScreenshotPath: writeReviewRebateTestScreenshot(t, user.ID, digest), ScreenshotSHA256: digest,
	})
	if err != nil {
		t.Fatalf("create claim: %v", err)
	}
	if _, err := ScoreReviewRebateClaimWithDB(db, claim.ID, fixedScoreScorer(1, 2, 0.9)); err != nil {
		t.Fatalf("score: %v", err)
	}
	decided, err := GetReviewRebateClaimWithDB(db, claim.ID)
	if err != nil {
		t.Fatalf("reload claim: %v", err)
	}
	if decided.Status != entity.ReviewRebateStatusRejected {
		t.Fatalf("status = %q, want rejected by the auto rule", decided.Status)
	}
	if !strings.Contains(decided.ReviewNote, "截图与评价内容不一致") {
		t.Fatalf("reviewNote = %q, want the rule's user-facing reason", decided.ReviewNote)
	}
	if !strings.HasPrefix(decided.ReviewNote, ReviewRebateSystemReviewNotePrefix) {
		t.Fatalf("reviewNote = %q, want the 系统按规则处理 prefix", decided.ReviewNote)
	}
	var awards int64
	if err := db.Model(&entity.ReviewRebateAward{}).Where("claim_id = ?", claim.ID).Count(&awards).Error; err != nil {
		t.Fatalf("count awards: %v", err)
	}
	if awards != 0 {
		t.Fatalf("awards = %d, want 0 for an auto rejection", awards)
	}
}
