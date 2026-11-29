package service

import (
	"context"
	"sync"

	"github.com/itihey/tikuAdapter/pkg/logger"
	"gorm.io/gorm"
)

// 评价返现的「提交即评分」队列（TODO.md §16.3 第一项）。
//
// # 为什么需要一层队列
//
// 打分要调上游模型，耗时从几百毫秒到十几秒。放进 HTTP 请求里会让「提交截图」
// 这个动作卡住，用户点一次要等十秒才知道成没成；而它本来可以立刻返回
// 「已收到」，后续状态由列表刷新呈现。
//
// # 为什么是「有界 + 单 worker」
//
//   - 有界：进程内存不能被突发提交打爆。队列满时入队返回 false，
//     调用方**知道**这次没排上（claim 保持 unscored，管理端「待评分」可见并可手动触发），
//     而不是静默丢进一个无界队列。
//   - 单 worker：上游是同一个模型配额，并行只会把限流放大。串行也顺带保证
//     同一用户的多次提交不会互相抢租约。
//
// # 与并发的关系
//
// 队列**不承担**去重语义。同一 claim 被重复入队是允许的：真正的互斥在
// `beginReviewRebateScoreRun` 的 CAS 租约里（第二次会拿到 ErrReviewRebateClaimState）。
// 换句话说，队列丢消息最多是「这次没打」，绝不会变成「打了两次钱」——
// 打分本身不发钱。

const (
	// reviewRebateScoreQueueSize 是待打分队列容量。
	//
	// 64 的依据：正常运营下秒级并发提交是个位数，64 足够吸收突发；
	// 真被打满说明要么上游长期不可用、要么有人在刷 —— 两种都该让管理端看见
	// 「一堆待评分」而不是让内存先涨起来。
	reviewRebateScoreQueueSize = 64
)

// ReviewRebateScoreDispatcher 负责把 claim ID 从「提交」搬到「打分」。
type ReviewRebateScoreDispatcher struct {
	db     *gorm.DB
	scorer ReviewRebateScorer
	queue  chan int32
}

// NewReviewRebateScoreDispatcher 构造一个队列。
//
// scorer 传 nil 表示「每次打分时按当前 AI 配置现取」（生产路径）；
// 测试注入固定打分器，避免依赖外部模型。
func NewReviewRebateScoreDispatcher(db *gorm.DB, scorer ReviewRebateScorer, size int) *ReviewRebateScoreDispatcher {
	if size <= 0 {
		size = reviewRebateScoreQueueSize
	}
	return &ReviewRebateScoreDispatcher{db: db, scorer: scorer, queue: make(chan int32, size)}
}

// Enqueue 把一条 claim 放进待打分队列。
//
// 返回 false 表示**没有排上**（队列满或参数非法），调用方不必回滚提交：
// claim 已经落库，只是评分延后。
func (d *ReviewRebateScoreDispatcher) Enqueue(claimID int32) bool {
	if d == nil || claimID <= 0 {
		return false
	}
	select {
	case d.queue <- claimID:
		return true
	default:
		return false
	}
}

// Run 启动消费循环，直到 ctx 结束。
//
// 单 goroutine 串行消费：一个 claim 打完再取下一条。
func (d *ReviewRebateScoreDispatcher) Run(ctx context.Context) {
	if d == nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case claimID := <-d.queue:
			d.scoreOne(claimID)
		}
	}
}

// scoreOne 是消费一条 claim 的全部逻辑。
//
// 任何错误只记日志：入队方已经返回了「提交成功」，这里失败不能让任何人以为
// 提交失败了。claim 的评分状态由 agent_score_run 自己表达（failed / scored）。
func (d *ReviewRebateScoreDispatcher) scoreOne(claimID int32) {
	if d.db == nil {
		return
	}
	// 总开关关闭时**不打分**：关闭态下继续打分等于绕过运营开关，
	// 且会让「关闭期间提交的单」带着一份从未被要求的模型结论。
	if !GetReviewRebateEnabledWithDB(d.db) {
		return
	}
	scorer := d.scorer
	if scorer == nil {
		// 现取：AI 配置可能在进程运行期间被管理员改过。
		scorer = NewReviewRebateScorerWithDB(d.db)
	}
	// 已经拿到过分数的不再重打。
	//
	// 为什么要在这里拦一道：`ScoreReviewRebateClaimWithDB`（manual=false）对所有
	// 非终态都允许重算 —— 那是给内部调用用的语义。队列可能因为重复入队、
	// 进程内重试而多次投递同一条，若直接透传，每次都会真调一次模型：
	// 既浪费配额，也会把 agent_score_run 反复改写，让「第几次打分」失去意义。
	claim, err := GetReviewRebateClaimWithDB(d.db, claimID)
	if err != nil {
		logger.SysWarn("评价返现自动评分读取失败: " + logger.RedactSecrets(err.Error()))
		return
	}
	if ReviewRebateAgentScoreState(claim) == reviewRebateScoreScored {
		return
	}
	if _, err := ScoreReviewRebateClaimWithDB(d.db, claimID, scorer); err != nil {
		logger.SysWarn("评价返现自动评分失败: " + logger.RedactSecrets(err.Error()))
	}
}

var (
	reviewRebateScoreDispatcherMu sync.Mutex
	reviewRebateScoreDispatcher   *ReviewRebateScoreDispatcher
)

// SetReviewRebateScoreDispatcher 替换全局队列（测试注入用；传 nil 复位）。
func SetReviewRebateScoreDispatcher(d *ReviewRebateScoreDispatcher) {
	reviewRebateScoreDispatcherMu.Lock()
	defer reviewRebateScoreDispatcherMu.Unlock()
	reviewRebateScoreDispatcher = d
}

// EnqueueReviewRebateScore 把一条刚提交的 claim 交给全局队列。
//
// 首次调用时惰性创建 dispatcher 并启动 worker：这样不需要在 main 里再加一条
// 启动顺序依赖，也不会在没有评价返现流量的部署上常驻一个空转 goroutine。
func EnqueueReviewRebateScore(db *gorm.DB, claimID int32) bool {
	reviewRebateScoreDispatcherMu.Lock()
	dispatcher := reviewRebateScoreDispatcher
	if dispatcher == nil && db != nil {
		dispatcher = NewReviewRebateScoreDispatcher(db, nil, reviewRebateScoreQueueSize)
		reviewRebateScoreDispatcher = dispatcher
		go dispatcher.Run(context.Background())
	}
	reviewRebateScoreDispatcherMu.Unlock()
	if dispatcher == nil {
		return false
	}
	return dispatcher.Enqueue(claimID)
}
