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

// 2026-11-30 用户定：**手动点「评分」是否发钱，取决于规则能不能通过**。
//
// 原话：「根据审核规则决定，如果能通过预设规则，则发，不能通过则触发人工复核」。
//
// 这两条用例正是那条要求的落点。此前已有的 7 条自动处置用例全部走
// ScoreReviewRebateClaimWithDB（manual=false），**没有一条验证管理员手动评分
// （ScoreReviewRebateClaimManuallyWithDB）也走同一套规则门** —— 也就是说
// 「手动点一下就能绕过规则直接发钱」这个缺陷，在测试里是隐形的。
//
// 判据设计：两条用例必须**成对**存在。
//   - 只测「手动 + 能过规则 → 发钱」：把手动路径改成「永不走自动处置」也绿；
//   - 只测「手动 + 过不了规则 → 转人工」：把自动处置整个删掉也绿。
// 两条一起，才钉住「手动与自动走的是同一个决策函数」。

// 手动评分命中 approve 规则 → 与自动队列一样发钱，且备注标注系统处置。
func TestReviewRebateManualScoreApprovesWhenRulePasses(t *testing.T) {
	db := newIsolatedReviewRebateScorerTestDB(t)
	setReviewRebateSwitch(t, db, true)
	user := seedReviewRebateUser(t, db, 211, "rr-manual-approve", "user")
	program := seedReviewRebateProgram(t, db, true, 3, 5.04, 0.6)
	seedReviewRebateRule(t, db, entity.ReviewRebateRule{
		ProgramID: program.ID, MinStars: 5, MaxStars: 5, MinContentScore: 8, MaxContentScore: 10,
		Amount: 0.8, Priority: 20, Enabled: true, Action: entity.ReviewRebateRuleActionApprove,
	})
	digest := reviewRebateFixtureDigest("manual-approve")
	claim, err := CreateReviewRebateClaimWithDB(db, ReviewRebateClaimCreateInput{
		ProgramID: program.ID, Source: entity.ReviewRebateSourceEdge, UserID: user.ID,
		ScreenshotPath: writeReviewRebateTestScreenshot(t, user.ID, digest), ScreenshotSHA256: digest,
	})
	if err != nil {
		t.Fatalf("create claim: %v", err)
	}

	// 关键差异：走 Manually 入口。
	if _, err := ScoreReviewRebateClaimManuallyWithDB(db, claim.ID, fixedScoreScorer(5, 9, 0.93)); err != nil {
		t.Fatalf("manual score: %v", err)
	}

	decided, err := GetReviewRebateClaimWithDB(db, claim.ID)
	if err != nil {
		t.Fatalf("reload claim: %v", err)
	}
	if decided.Status != entity.ReviewRebateStatusApproved {
		t.Fatalf("status = %q, want approved: 手动评分通过规则后应与自动路径一致", decided.Status)
	}
	if !strings.HasPrefix(decided.ReviewNote, ReviewRebateSystemReviewNotePrefix) {
		t.Fatalf("reviewNote = %q, want the 系统按规则处理 prefix (决策来自规则，不是人工点批准)", decided.ReviewNote)
	}
	var awards int64
	if err := db.Model(&entity.ReviewRebateAward{}).Where("claim_id = ?", claim.ID).Count(&awards).Error; err != nil {
		t.Fatalf("count awards: %v", err)
	}
	if awards != 1 {
		t.Fatalf("awards = %d, want exactly 1 after a rule-passing manual score", awards)
	}
}

// 手动评分过不了规则（无匹配规则）→ **不发钱**，落人工复核并登记待办。
func TestReviewRebateManualScoreFallsBackToHumanWhenRuleFails(t *testing.T) {
	db := newIsolatedReviewRebateScorerTestDB(t)
	setReviewRebateSwitch(t, db, true)
	user := seedReviewRebateUser(t, db, 212, "rr-manual-fail", "user")
	program := seedReviewRebateProgram(t, db, true, 3, 5.04, 0.6)
	// 只放一条 5 星 8-10 分的规则；下面打的分数刻意落在规则之外。
	seedReviewRebateRule(t, db, entity.ReviewRebateRule{
		ProgramID: program.ID, MinStars: 5, MaxStars: 5, MinContentScore: 8, MaxContentScore: 10,
		Amount: 0.8, Priority: 20, Enabled: true, Action: entity.ReviewRebateRuleActionApprove,
	})
	digest := reviewRebateFixtureDigest("manual-fail")
	claim, err := CreateReviewRebateClaimWithDB(db, ReviewRebateClaimCreateInput{
		ProgramID: program.ID, Source: entity.ReviewRebateSourceEdge, UserID: user.ID,
		ScreenshotPath: writeReviewRebateTestScreenshot(t, user.ID, digest), ScreenshotSHA256: digest,
	})
	if err != nil {
		t.Fatalf("create claim: %v", err)
	}

	// 3 星 4 分：不命中任何规则 → 状态应落 below_threshold，绝不能发钱。
	if _, err := ScoreReviewRebateClaimManuallyWithDB(db, claim.ID, fixedScoreScorer(3, 4, 0.9)); err != nil {
		t.Fatalf("manual score: %v", err)
	}

	decided, err := GetReviewRebateClaimWithDB(db, claim.ID)
	if err != nil {
		t.Fatalf("reload claim: %v", err)
	}
	if decided.Status == entity.ReviewRebateStatusApproved {
		t.Fatalf("status = approved: 规则未通过时手动评分绝不能发钱")
	}
	if decided.Status != entity.ReviewRebateStatusBelowThreshold {
		t.Fatalf("status = %q, want below_threshold", decided.Status)
	}
	var awards int64
	if err := db.Model(&entity.ReviewRebateAward{}).Where("claim_id = ?", claim.ID).Count(&awards).Error; err != nil {
		t.Fatalf("count awards: %v", err)
	}
	if awards != 0 {
		t.Fatalf("awards = %d, want 0 when the rule does not match", awards)
	}
	// 待办同样要登记：状态落到 below_threshold 时的 notifyReason 是 no_rule。
	var notifications int64
	if err := db.Model(&entity.TicketNotification{}).Where("event_type LIKE ? AND payload LIKE ?", ticketEventReviewRebateManual+"%", "%无可用规则%").Count(&notifications).Error; err != nil {
		t.Fatalf("count notifications: %v", err)
	}
	if notifications != 1 {
		t.Fatalf("notifications = %d, want exactly 1 (no_rule 待人工复核)", notifications)
	}
}
