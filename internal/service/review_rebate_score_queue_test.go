package service

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

// TODO.md §16.3 第一项：提交成功后必须自动进入评分，而不是停在 submitted 等管理员点。
//
// 队列的三条硬约束各有一条用例：
//  1. 入队的 claim 真的会被打分（端到端，不是「调用了函数」）；
//  2. 队列满时入队返回 false，调用方据此知道「这次没排上」；
//  3. 活动关闭后 worker 不打分 —— 关闭态下打分等于绕过运营开关。

// newIsolatedReviewRebateScorerTestDB 把工作目录切到临时目录再建库。
//
// 为什么必须：CreateReviewRebateClaimWithDB 会把截图路径按相对路径落盘，
// 不切目录就会在仓库里长出 internal/service/data/review-rebate/… 的测试残渣。
func newIsolatedReviewRebateScorerTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	t.Chdir(t.TempDir())
	return newReviewRebateScorerTestDB(t)
}

func seedDispatchedReviewRebateClaim(t *testing.T, db *gorm.DB, userID int32, seed string) (entity.ReviewRebateClaim, entity.ReviewRebateProgram) {
	t.Helper()
	user := seedReviewRebateUser(t, db, userID, "rr-dispatch-"+seed, "user")
	program := seedReviewRebateProgram(t, db, true, 3, 5.04, 0.6)
	digest := reviewRebateFixtureDigest(seed)
	claim, err := CreateReviewRebateClaimWithDB(db, ReviewRebateClaimCreateInput{
		ProgramID:        program.ID,
		Source:           entity.ReviewRebateSourceEdge,
		UserID:           user.ID,
		ScreenshotPath:   writeReviewRebateTestScreenshot(t, user.ID, digest),
		ScreenshotSHA256: digest,
	})
	if err != nil {
		t.Fatalf("create claim: %v", err)
	}
	if claim.Status != entity.ReviewRebateStatusSubmitted {
		t.Fatalf("new claim status = %q, want submitted", claim.Status)
	}
	return claim, program
}

func waitReviewRebateStatus(t *testing.T, db *gorm.DB, id int32, want string, timeout time.Duration) entity.ReviewRebateClaim {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		claim, err := GetReviewRebateClaimWithDB(db, id)
		if err != nil {
			t.Fatalf("read claim: %v", err)
		}
		if claim.Status == want {
			return claim
		}
		if time.Now().After(deadline) {
			t.Fatalf("claim %d stayed %q for %s, want %q", id, claim.Status, timeout, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func fixedScoreScorer(stars, contentScore int, confidence float64) ReviewRebateScorer {
	return ReviewRebateScorerFunc(func(entity.ReviewRebateClaim) (ReviewRebateScore, error) {
		return ReviewRebateScore{
			Stars: stars, ContentScore: contentScore, Confidence: confidence,
			Rationale: "fixture: 5 星 9 分", Scorer: "agent",
		}, nil
	})
}

func TestReviewRebateScoreDispatcherScoresSubmittedClaim(t *testing.T) {
	db := newIsolatedReviewRebateScorerTestDB(t)
	setReviewRebateSwitch(t, db, true)
	claim, program := seedDispatchedReviewRebateClaim(t, db, 91, "dispatch-ok")
	// 必须有一条命中规则，否则打分会落到 below_threshold —— 那是「打分做完了但没有金额」，
	// 与「没打分」是两种状态，用例要钉的是后者变前者。
	seedReviewRebateRule(t, db, entity.ReviewRebateRule{
		ProgramID: program.ID, MinStars: 5, MaxStars: 5, MinContentScore: 8, MaxContentScore: 10,
		Amount: 0.8, Priority: 20, Enabled: true,
	})

	dispatcher := NewReviewRebateScoreDispatcher(db, fixedScoreScorer(5, 9, 0.9), 4)
	if !dispatcher.Enqueue(claim.ID) {
		t.Fatal("enqueue must accept a claim while the queue has room")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go dispatcher.Run(ctx)

	scored := waitReviewRebateStatus(t, db, claim.ID, entity.ReviewRebateStatusScored, 3*time.Second)
	if scored.AgentStars != 5 || scored.AgentContentScore != 9 {
		t.Fatalf("scored = %d 星 / %d 分, want 5 / 9", scored.AgentStars, scored.AgentContentScore)
	}
	if scored.AgentScorer != "agent" {
		t.Fatalf("agent scorer = %q, want agent", scored.AgentScorer)
	}
	if scored.AwardAmount != 0.8 {
		t.Fatalf("candidate amount = %v, want 0.8 from the matched rule", scored.AwardAmount)
	}
}

func TestReviewRebateScoreDispatcherScoresOncePerClaim(t *testing.T) {
	db := newIsolatedReviewRebateScorerTestDB(t)
	setReviewRebateSwitch(t, db, true)
	claim, program := seedDispatchedReviewRebateClaim(t, db, 94, "dispatch-once")
	seedReviewRebateRule(t, db, entity.ReviewRebateRule{
		ProgramID: program.ID, MinStars: 5, MaxStars: 5, MinContentScore: 8, MaxContentScore: 10,
		Amount: 0.8, Priority: 20, Enabled: true,
	})

	var calls int32
	scorer := ReviewRebateScorerFunc(func(entity.ReviewRebateClaim) (ReviewRebateScore, error) {
		atomic.AddInt32(&calls, 1)
		return ReviewRebateScore{Stars: 5, ContentScore: 9, Confidence: 0.9, Rationale: "fixture", Scorer: "agent"}, nil
	})
	dispatcher := NewReviewRebateScoreDispatcher(db, scorer, 16)
	// 同一 claim 连投 5 次：重复入队必须只换来一次真实打分。
	// 每次打分都是一次模型调用（真金白银），重复消费等于重复付费。
	for i := 0; i < 5; i++ {
		if !dispatcher.Enqueue(claim.ID) {
			t.Fatalf("enqueue #%d rejected while the queue had room", i+1)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go dispatcher.Run(ctx)

	waitReviewRebateStatus(t, db, claim.ID, entity.ReviewRebateStatusScored, 3*time.Second)
	// 再等一会，让可能存在的重复消费跑完，避免「刚好还没跑到」造成的假绿。
	time.Sleep(200 * time.Millisecond)

	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("scorer called %d times for one claim, want exactly 1", got)
	}
}

func TestReviewRebateScoreDispatcherRejectsWhenQueueIsFull(t *testing.T) {
	db := newIsolatedReviewRebateScorerTestDB(t)
	setReviewRebateSwitch(t, db, true)
	claim, _ := seedDispatchedReviewRebateClaim(t, db, 92, "dispatch-full")

	// 容量 1 且不启动 worker：第二次入队必须被拒绝，而不是静默丢弃。
	dispatcher := NewReviewRebateScoreDispatcher(db, fixedScoreScorer(5, 9, 0.9), 1)
	if !dispatcher.Enqueue(claim.ID) {
		t.Fatal("first enqueue must be accepted")
	}
	if dispatcher.Enqueue(claim.ID) {
		t.Fatal("enqueue must report false when the bounded queue is full")
	}
}

func TestReviewRebateScoreDispatcherSkipsWhenProgramIsDisabled(t *testing.T) {
	db := newIsolatedReviewRebateScorerTestDB(t)
	setReviewRebateSwitch(t, db, true)
	claim, program := seedDispatchedReviewRebateClaim(t, db, 93, "dispatch-off")
	// 关掉活动行（GetReviewRebateEnabledWithDB 判的是活动 enabled，不是遗留总开关键）。
	if err := db.Model(&entity.ReviewRebateProgram{}).Where("id = ?", program.ID).
		Update("enabled", false).Error; err != nil {
		t.Fatalf("disable program: %v", err)
	}

	dispatcher := NewReviewRebateScoreDispatcher(db, fixedScoreScorer(5, 9, 0.9), 4)
	if !dispatcher.Enqueue(claim.ID) {
		t.Fatal("enqueue must be accepted regardless of the activity switch")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go dispatcher.Run(ctx)

	time.Sleep(300 * time.Millisecond)
	current, err := GetReviewRebateClaimWithDB(db, claim.ID)
	if err != nil {
		t.Fatalf("read claim: %v", err)
	}
	if current.Status != entity.ReviewRebateStatusSubmitted {
		t.Fatalf("status = %q, want submitted while the activity is disabled", current.Status)
	}
}
