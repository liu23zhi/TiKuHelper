package logger

import (
	"archive/zip"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

type Level int

const (
	DebugLevel Level = iota
	InfoLevel
	WarnLevel
	ErrorLevel
	FatalLevel
	PanicLevel
)

const MaxLogFileBytes int64 = 10 * 1024 * 1024
const DefaultMaxTotalLogBytes int64 = 5 * 1024 * 1024 * 1024

// ThinkingLogSizeFactor 是 Tiku-thinking.txt 相对常规日志的单文件上限倍数。
//
// 为什么单独放宽（task_doc/45 §0.26.1、task_doc/77 §11.1）：
// 2026-11-11 三档并两档后，Tiku-thinking.txt 除了几百字节的编排轨迹，
// 还要装完整提示词与完整响应 —— 一轮搜题可能几十 KB，体积比拆分时
// 涨一到两个数量级。若仍用 10 MiB，一天就能滚出几十个归档文件，
// 排查「某轮到底发了什么」时要在多个 .gz 里翻。
//
// 取 6 倍 = 生产 60 MiB（落在 45 号文档建议的 32~64 MiB 区间）。
// **不动 MaxLogFileBytes 常量本身**：那会同时放大 Tiku / Tiku-error /
// Tiku-review-rebate，属于误伤；只有这一档需要更大。
// 用倍数而不是绝对字节数还有第二个好处：单测传小额度（如 1 KiB）时，
// 上限按同一比例放大，「写满即轮转」的行为仍可复现。
const ThinkingLogSizeFactor int64 = 6

// thinkingFileLimit 返回 Tiku-thinking.txt 的单文件上限。
func thinkingFileLimit(maxBytes int64) int64 {
	if maxBytes <= 0 {
		// setupLoggerWithLimits 会在更早处拒绝非正数，这里只做溢出防护。
		return maxBytes
	}
	if maxBytes > (1<<62)/ThinkingLogSizeFactor {
		return maxBytes
	}
	return maxBytes * ThinkingLogSizeFactor
}

var LogDir = flag.String("log-dir", "logs", "specify the log directory")

// DefaultMaxLogAgeDays 是日志归档的默认保留天数（0 = 不按年龄清理）。
//
// 为什么默认 0（关闭）而不是给一个「看起来合理」的 30 天：
// 总量上限（DefaultMaxTotalLogBytes）已经是主策略，年龄清理只是**追加**的
// 第二道闸。默认打开会改变既有部署的可见行为（升级即开始删历史归档），
// 而删日志是不可逆的。要按年龄清理必须显式配置。
const DefaultMaxLogAgeDays = 0

var (
	stateMu                sync.Mutex
	active                 *loggerState
	ginStatusPattern       = regexp.MustCompile(`^\[GIN\].*?\|\s*(\d{3})\s*\|`)
	ansiPattern            = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)
	logTimestampPattern    = regexp.MustCompile(`(\d{4})/(\d{2})/(\d{2})[ -]+(\d{2}):(\d{2}):(\d{2})`)
	logBatchArchivePattern = regexp.MustCompile(`^\d{8}_\d{6}(?:_\d{2})?\.zip$`)
	// reviewRebateLegacyLogPattern 匹配评价返现追踪通道在 2026-11-30 改名前的**明文**文件：
	// Tiku-review-rebate-thinking.txt 与轮转出的 Tiku-review-rebate-thinking01.txt。
	// 不含 .gz —— 轮转归档要解压才能追加，且它们仍由 pruneLogFiles/ByAge 管理。
	reviewRebateLegacyLogPattern = regexp.MustCompile(`^Tiku-review-rebate-thinking(\d*)\.txt$`)
)

type loggerState struct {
	mu    sync.Mutex
	files [3]*rotatingFile
	// thinking 是 AI 搜题通道：**编排轨迹 + 完整提示词 + 完整响应**。
	//
	// 原本完整报文单独写 Tiku-ai-payload.txt，用户 2026-11-11 定案「只要
	// Tiku-review-rebate.txt 与 Tiku-thinking.txt 两个，都保留完整提示词、
	// 回复记录等」（task_doc/45 §0.26.1、task_doc/77 §11.1），因此这一档
	// 现在既装结构化轨迹，也装完整请求体 / 响应体 / 来源 / 结果摘要。
	thinking *rotatingFile
	// reviewRebate 是评价返现打分的专用追踪（task_doc/73）。
	reviewRebate *rotatingFile
	// sensitiveImage 是工单图片敏感检测的专用追踪；不写图片字节或密钥。
	sensitiveImage *rotatingFile
	stdout         io.Writer
	stderr         io.Writer
	standard       io.Writer
	standardFlags  int
	out            *outputWriter
	err            *outputWriter
	closed         bool
	logDir         string
	maxTotalBytes  int64
	// maxLogAgeDays 是归档的保留天数（0 = 关闭按年龄清理）。
	//
	// 与 maxTotalBytes 是**两条独立策略**，不是替代关系：
	// 总量上限保证磁盘不被撑爆，年龄上限保证「三个月前的日志不再占位」。
	// 两者都必须扫同样两份白名单（见 pruneLogFilesByAge）。
	maxLogAgeDays int
	// lastPruneAt 是上一次真正执行 pruneLogFiles 的时刻（节流用，见 pruneThrottled）。
	lastPruneAt time.Time
}

type outputWriter struct {
	state *loggerState
	level Level
}

func SetupGinLog() error {
	return setupLoggerWithLimits(*LogDir, MaxLogFileBytes, DefaultMaxTotalLogBytes)
}

func setupLogger(dir string, maxBytes int64) error {
	return setupLoggerWithLimits(dir, maxBytes, DefaultMaxTotalLogBytes)
}

func setupLoggerWithLimits(dir string, maxBytes int64, maxTotalBytes int64) error {
	return setupLoggerWithRetention(dir, maxBytes, maxTotalBytes, DefaultMaxLogAgeDays)
}

// setupLoggerWithRetention 是 setupLoggerWithLimits 的完整形态，额外接受保留天数。
//
// 拆成两个函数而不是给 setupLoggerWithLimits 加第四个参数：
// 那条签名有 20 多处调用方（含大量既有测试），加参数等于全量改签名；
// 而按年龄清理是**新增**能力，只有需要它的调用方走这条入口。
func setupLoggerWithRetention(dir string, maxBytes int64, maxTotalBytes int64, maxLogAgeDays int) error {
	if strings.TrimSpace(dir) == "" {
		return errors.New("log directory must not be empty")
	}
	if maxBytes <= 0 {
		return errors.New("log file size limit must be positive")
	}
	if maxTotalBytes < 0 {
		return errors.New("total log size limit must not be negative")
	}
	if maxLogAgeDays < 0 {
		return errors.New("log retention days must not be negative")
	}
	stateMu.Lock()
	defer stateMu.Unlock()
	if active != nil {
		if err := active.close(); err != nil {
			return err
		}
		active = nil
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create log directory: %w", err)
	}
	if err := archiveExistingLogs(dir); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "归档旧日志失败 directory=%s error=%v\n", dir, err)
	}
	s := &loggerState{stdout: gin.DefaultWriter, stderr: gin.DefaultErrorWriter, standard: log.Writer(), standardFlags: log.Flags(), logDir: dir, maxTotalBytes: maxTotalBytes, maxLogAgeDays: maxLogAgeDays}
	for index, name := range []string{"Tiku", "Tiku-warning", "Tiku-error"} {
		file, err := openRotatingFile(dir, name, maxBytes)
		if err != nil {
			for _, opened := range s.files {
				if opened != nil {
					_ = opened.close()
				}
			}
			return fmt.Errorf("open %s log: %w", name, err)
		}
		s.files[index] = file
	}
	thinkingFile, err := openRotatingFile(dir, "Tiku-thinking", thinkingFileLimit(maxBytes))
	if err != nil {
		for _, opened := range s.files {
			if opened != nil {
				_ = opened.close()
			}
		}
		return fmt.Errorf("open Tiku-thinking log: %w", err)
	}
	s.thinking = thinkingFile
	// 2026-11-30 用户定：留存策略与 Tiku-thinking.txt 一致 ——
	// 单文件上限同样放大 ThinkingLogSizeFactor 倍。
	//
	// 为什么必须跟着放大，而不是「反正都归 pruneLogFiles 管」：
	// 总量上限（DefaultMaxTotalLogBytes）与年龄策略确实是所有文件共用的
	// 同一套（pruneLogFiles / pruneLogFilesByAge），但**轮转点**是按单文件
	// 大小算的。review-rebate 的每条记录都带完整提示词与原始输出，单条几十 KB，
	// 用常规上限会让它比 Tiku-thinking.txt 早 6 倍触发轮转 ——
	// 同一段时间的复盘记录因此被切成 6 倍数量的碎片文件，
	// 「按时间连续看一次打分过程」就断在轮转边界上。
	reviewRebateFile, err := openRotatingFile(dir, "Tiku-review-rebate", thinkingFileLimit(maxBytes))
	if err != nil {
		for _, opened := range s.files {
			if opened != nil {
				_ = opened.close()
			}
		}
		if s.thinking != nil {
			_ = s.thinking.close()
		}
		return fmt.Errorf("open Tiku-review-rebate log: %w", err)
	}
	s.reviewRebate = reviewRebateFile
	// 改名前的历史文件必须在这里收拢：留着它只会让人打开一个永远不更新的空文件。
	// 用户 2026-12-06 报的正是「Tiku-review-rebate-thinking.txt 没有详细日志」——
	// 那个文件从 2026-11-30 改成 Tiku-review-rebate 之后就没有任何写入方了。
	// 处理口径：有内容并入当前文件后删旧文件，空的直接删；失败只报 stderr，不阻断启动。
	migrated, removedLegacy, migrateErr := migrateLegacyReviewRebateLog(dir, s.reviewRebate)
	if migrateErr != nil {
		_, _ = fmt.Fprintf(os.Stderr, "收拢历史评价返现日志失败 directory=%s error=%v\n", dir, migrateErr)
	}
	writeReviewRebateChannelBanner(s.reviewRebate, migrated, removedLegacy)
	s.sensitiveImage, err = openRotatingFile(dir, "Tiku-sensitive-image", maxBytes)
	if err != nil {
		for _, opened := range s.files {
			if opened != nil {
				_ = opened.close()
			}
		}
		if s.thinking != nil {
			_ = s.thinking.close()
		}
		if s.reviewRebate != nil {
			_ = s.reviewRebate.close()
		}
		return fmt.Errorf("open Tiku-sensitive-image log: %w", err)
	}
	// 顺序固定：先按年龄删超龄归档，再按总量删最旧。
	//
	// 反过来也能收敛（总量那次会把年龄该删的也删掉一部分），但**日志无法区分
	// 是谁删的**：排查「某个归档为什么不见了」时，先年龄后总量能让
	// 「超龄」这个明确原因优先命中。而且年龄是硬条件、总量是软条件，
	// 硬条件先执行更符合直觉。
	if err := pruneLogFilesByAge(dir, maxLogAgeDays); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "清理超龄日志失败 directory=%s error=%v\n", dir, err)
	}
	if err := pruneLogFiles(dir, maxTotalBytes); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "清理超限日志失败 directory=%s error=%v\n", dir, err)
	}
	s.out = &outputWriter{state: s, level: InfoLevel}
	s.err = &outputWriter{state: s, level: ErrorLevel}
	gin.DefaultWriter = s.out
	gin.DefaultErrorWriter = s.err
	log.SetOutput(Writer(InfoLevel))
	log.SetFlags(0)
	active = s
	return nil
}

// SetMaxTotalLogBytes applies the persisted system setting without restarting the process.
func SetMaxTotalLogBytes(maxTotalBytes int64) error {
	if maxTotalBytes <= 0 {
		return errors.New("total log size limit must be positive")
	}
	stateMu.Lock()
	defer stateMu.Unlock()
	if active == nil {
		return errors.New("logger is not initialized")
	}
	active.mu.Lock()
	defer active.mu.Unlock()
	active.maxTotalBytes = maxTotalBytes
	if err := pruneLogFilesByAge(active.logDir, active.maxLogAgeDays); err != nil {
		return err
	}
	if err := pruneLogFiles(active.logDir, maxTotalBytes); err != nil {
		return err
	}
	return nil
}

// SetMaxLogAgeDays 应用保留天数设置，不重启进程。
//
// 传 0 表示关闭按年龄清理（不删任何归档）。负数是无效输入。
// 与 SetMaxTotalLogBytes 同构：都是「设置变了立刻生效」，
// 因为管理员在系统设置页点保存时不会重启进程。
func SetMaxLogAgeDays(maxLogAgeDays int) error {
	if maxLogAgeDays < 0 {
		return errors.New("log retention days must not be negative")
	}
	stateMu.Lock()
	defer stateMu.Unlock()
	if active == nil {
		return errors.New("logger is not initialized")
	}
	active.mu.Lock()
	defer active.mu.Unlock()
	active.maxLogAgeDays = maxLogAgeDays
	if err := pruneLogFilesByAge(active.logDir, maxLogAgeDays); err != nil {
		return err
	}
	return nil
}

func Close() error { return closeLogger() }

func closeLogger() error {
	stateMu.Lock()
	defer stateMu.Unlock()
	if active == nil {
		return nil
	}
	err := active.close()
	active = nil
	return err
}

func (s *loggerState) close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	var errs []error
	for _, file := range s.files {
		if file != nil {
			errs = append(errs, file.close())
		}
	}
	if s.thinking != nil {
		errs = append(errs, s.thinking.close())
	}
	if s.reviewRebate != nil {
		errs = append(errs, s.reviewRebate.close())
	}
	if s.sensitiveImage != nil {
		errs = append(errs, s.sensitiveImage.close())
	}
	s.mu.Unlock()
	if gin.DefaultWriter == s.out {
		gin.DefaultWriter = s.stdout
	}
	if gin.DefaultErrorWriter == s.err {
		gin.DefaultErrorWriter = s.stderr
	}
	log.SetOutput(s.standard)
	log.SetFlags(s.standardFlags)
	return errors.Join(errs...)
}

func (w *outputWriter) Write(p []byte) (int, error) {
	s := w.state
	text := ansiPattern.ReplaceAllString(RedactSecrets(string(p)), "")
	level := classifyLevel(text, w.level)
	s.mu.Lock()
	defer s.mu.Unlock()
	console := s.stdout
	if level >= ErrorLevel {
		console = s.stderr
	}
	if console != nil {
		if _, err := io.WriteString(console, text); err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "write console log: %v\n", err)
		}
	}
	if !s.closed {
		for index, file := range s.files {
			if index == 1 && level < WarnLevel || index == 2 && level < ErrorLevel {
				continue
			}
			if err := file.write([]byte(text)); err != nil {
				_, _ = fmt.Fprintf(os.Stderr, "write %s log: %v\n", file.name, err)
			}
		}
		s.pruneThrottled()
	}
	// Logging must not turn a successfully handled request into a business failure.
	return len(p), nil
}

// pruneLogFilesThrottle 是两条清理策略的**最小执行间隔**。
//
// # 为什么必须节流（2026-11-17 实测的真实故障）
//
// 原实现是「每写一条日志就调一次 pruneLogFiles」。而 pruneLogFiles 的代价是
// **os.ReadDir 两次**（logs/ 与 logs/archive/）+ 一次全量 sort + 逐项 Stat，
// 与日志目录里归档文件的数量成正比。
//
// 实测：本机 logs/archive/ 有 351 个文件（31 MB）。此时单次 pruneLogFiles
// 在 Windows 上约 200ms —— 于是**每一条日志都额外付出 200ms**。
// 启动阶段串行迁移会打约 700 条日志，总代价 150 秒以上：
//
//	09:19:48 启动 → 09:22:20 结束 = 151.6 秒
//	666 条日志，相邻行间隔中位数 214ms
//	而日志里每条 SQL 自身的 duration 都在 20–900 微秒之间
//
// 也就是说「启动迁移很慢」的真相不是迁移慢，是**日志写入被日志清理拖慢**。
// SQL 的 duration= 字段反而是干净的对照：它证明查询本身没退化。
//
// # 为什么是 5 秒
//
// 清理的目的只是「别让磁盘被撑爆」，它不是精确的容量控制：
//   - 5 秒内的日志增量对 256 MB 量级的 maxTotalBytes 完全可以忽略；
//   - 而 5 秒已足够把「一次请求打几十条日志」压缩成一次扫描。
//
// 取 1 秒会更频繁（收益有限），取 30 秒会让单次超限后多写几十 MB 才收敛。
const pruneLogFilesThrottle = 5 * time.Second

// pruneThrottled 按 pruneLogFilesThrottle 节流地执行总量清理。
//
// 调用方必须已持有 s.mu（与写入序列化，见 outputWriter.Write）。
// 时间戳在**加锁区内**读写，因此不需要额外的原子操作。
//
// ⚠️ 刻意**不**把 lastPruneAt 提前到调用前再判定：如果 pruneLogFiles 返回错误，
// 下次仍要等到下一个窗口才重试 —— 但那种情况下磁盘也不会在 5 秒内爆掉，
// 而每写一条日志都重试同一个失败的目录扫描会把故障放大成雪崩。
func (s *loggerState) pruneThrottled() {
	now := time.Now()
	if !s.lastPruneAt.IsZero() && now.Sub(s.lastPruneAt) < pruneLogFilesThrottle {
		return
	}
	s.lastPruneAt = now
	if err := pruneLogFiles(s.logDir, s.maxTotalBytes); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "清理超限日志失败 directory=%s error=%v\n", s.logDir, err)
	}
}

func classifyLevel(text string, fallback Level) Level {
	if strings.HasPrefix(text, "[GIN-debug] [WARNING]") || strings.HasPrefix(text, "[WARNING]") {
		return WarnLevel
	}
	for level, prefix := range map[Level]string{
		DebugLevel: "[DEBUG]", InfoLevel: "[INFO]", WarnLevel: "[WARN]", ErrorLevel: "[ERROR]", FatalLevel: "[FATAL]", PanicLevel: "[PANIC]",
	} {
		if strings.HasPrefix(text, prefix) {
			return level
		}
	}
	if matches := ginStatusPattern.FindStringSubmatch(text); len(matches) == 2 {
		status, _ := strconv.Atoi(matches[1])
		if status >= 500 {
			return ErrorLevel
		}
		if status >= 400 {
			return WarnLevel
		}
	}
	return fallback
}

type levelWriter struct{ level Level }

func Writer(level Level) io.Writer { return levelWriter{level: level} }

func (w levelWriter) Write(p []byte) (int, error) {
	writeMessage(w.level, string(p))
	return len(p), nil
}

func writeMessage(level Level, text string) {
	labels := [...]string{"DEBUG", "INFO", "WARN", "ERROR", "FATAL", "PANIC"}
	if level < DebugLevel || level > PanicLevel {
		level = InfoLevel
	}
	writer := gin.DefaultWriter
	if level >= ErrorLevel {
		writer = gin.DefaultErrorWriter
	}
	_, _ = fmt.Fprintf(writer, "[%s] %s | %s\n", labels[level], time.Now().In(ShanghaiLocation()).Format("2006/01/02 - 15:04:05"), singleLineLogText(text))
}

// singleLineLogText 先把消息脱敏，再把内嵌换行转义成字面量 \n。
//
// 一行一事件是文件日志能被 grep / 解析的前提：上游 SSE 原文（data: {...}）、
// 多行 SQL、panic 堆栈都带换行，直接写出会让一个事件占多行、级别前缀只落在第一行，
// 线上实测 Tiku-error.txt 里混进了 68 行没有前缀的裸 data 片段。
func singleLineLogText(text string) string {
	message := strings.TrimRight(RedactSecrets(text), "\r\n")
	if !strings.ContainsAny(message, "\r\n") {
		return message
	}
	return strings.NewReplacer("\r\n", `\n`, "\n", `\n`, "\r", `\r`).Replace(message)
}

// AIThinking writes the observable AI search trace to its dedicated file.
// It intentionally does not mirror the trace to the console or regular logs.
func AIThinking(text string) {
	AIThinkingWithSecrets(text)
}

// AIThinkingWithSecrets 把 AI 搜题通道的一条记录写进 Tiku-thinking.txt。
//
// 这一档同时承载**编排轨迹**（阶段/耗时/模型/状态等结构化字段）与
// **完整报文**（完整提示词 RequestBody、完整响应 FullResponse、来源、结果摘要）。
// 2026-11-11 用户定案取消 Tiku-ai-payload.txt，把完整报文并入本文件
// （task_doc/45 §0.26.1、task_doc/77 §11.1）；合并的代价是这一档体积
// 涨一到两个数量级，因此它的单文件上限由 thinkingFileLimit 单独放宽。
//
// secrets 用于抹掉调用方已知的具体凭据（如 APIKey）。
func AIThinkingWithSecrets(text string, secrets ...string) {
	writeDedicatedFile("thinking", "Tiku-thinking", "[AI-THINKING]", text, secrets...)
}

// writeDedicatedFile 是三类「独立日志文件」通道的共用写入路径。
//
// field 是 loggerState 上的字段名（便于错误信息定位是哪一档写失败），
// file 是文件名前缀，tag 是行首标记，text 是正文，secrets 用于定向脱敏。
//
// 三条不可协商的性质（三档共用）：
//   - 只写文件，不镜像到控制台或常规日志；
//   - 必过 RedactSecrets —— 调用方的错误/报文里可能带供应商地址与密钥；
//   - 写完立即 pruneLogFiles，避免这一档绕过总量上限。
//
// 拿不到 state 时静默返回：日志初始化失败不该让业务路径 panic。
func writeDedicatedFile(field, file, tag, text string, secrets ...string) {
	writeDedicatedFileLine(field, file, tag, text, true, secrets...)
}

// writeDedicatedFileUnredacted 与 writeDedicatedFile 的唯一区别是**不走**
// RedactSecrets。仅用于明确决定「不做脱敏」的第一方运维通道
// （目前只有 review-rebate trace，理由见 ReviewRebateTrace 的注释）。
//
// 保留轮转、总量清理、关闭态检查等全部既有语义 —— 只是跳过改写那一步，
// 所以调用方不会因为它而少掉任何磁盘保护。
func writeDedicatedFileUnredacted(field, file, tag, text string) {
	writeDedicatedFileLine(field, file, tag, text, false)
}

func writeDedicatedFileLine(field, file, tag, text string, redact bool, secrets ...string) {
	stateMu.Lock()
	s := active
	stateMu.Unlock()
	if s == nil {
		return
	}

	body := strings.TrimRight(text, "\r\n")
	if redact {
		body = strings.TrimRight(RedactSecrets(body, secrets...), "\r\n")
	}
	line := fmt.Sprintf("%s %s | %s\n", tag,
		time.Now().In(ShanghaiLocation()).Format("2006/01/02 - 15:04:05"),
		body)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	target := dedicatedFileOf(s, field)
	if target == nil {
		return
	}
	if err := target.write([]byte(line)); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "write %s log: %v\n", file, err)
	}
	if err := pruneLogFiles(s.logDir, s.maxTotalBytes); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "清理超限日志失败 directory=%s error=%v\n", s.logDir, err)
	}
}

// dedicatedFileOf 按字段名取对应的轮转文件句柄。
//
// 用字符串分派而不是传 *rotatingFile：调用方在拿 state 之前
// 无法安全地解引用字段（state 可能为 nil，且字段本身可能尚未初始化）。
func dedicatedFileOf(s *loggerState, field string) *rotatingFile {
	switch field {
	case "thinking":
		return s.thinking
	case "reviewRebate":
		return s.reviewRebate
	case "sensitiveImage":
		return s.sensitiveImage
	default:
		return nil
	}
}

// ReviewRebateTrace writes the review-rebate Agent scoring trace to its own
// dedicated file (Tiku-review-rebate.txt), task_doc/73 + TODO.md §16.3.
//
// 为什么不复用 AIThinking：
// AIThinking 写的是 Tiku-thinking.txt，那是 AI **搜题**的通道。评价返现的
// 判断过程混进去之后，两类日志都无法按主题检索 —— 排查「某条评价为什么被判
// 0.8 元」时要在整份搜题 trace 里翻。
//
// # 2026-11-30 用户定：本通道**不做脱敏**
//
// 原话：「不要脱敏追踪，如果脱敏了，就没办法追踪是哪个用户，不利于排查问题」。
//
// 这是有意的取舍，不是遗漏：
//   - 本文件是**第一方运维通道**，只有能读服务器文件系统的人看得到，
//     不对外、不进 web 接口、不随诊断日志上传。定位到具体用户正是它的用途；
//   - RedactSecrets 的 namedSecretPattern 会把 `token` / `key` / `password`
//     这类**词**当密钥，中文提示词里「评分标准 key: 五星」会被整段换成
//     [REDACTED]，反而毁掉复盘用的上下文（已实测，见 redact_test.go）；
//   - 真正的凭据泄露防线不在这一层：调用方拼 payload 时就不塞 API Key，
//     且模型返回体本身不含我方密钥。
//
// 保留的三个性质：只写文件不镜像；写完立即 pruneLogFiles；文件名与归档
// 进 managedLogPrefixes 白名单（否则轮转会绕过总量上限）。
//
// ⚠️ 新增本文件时必须同时改 isManagedLogFile 与 isManagedLogArchive 两处白名单。
func ReviewRebateTrace(text string, secrets ...string) {
	writeDedicatedFileUnredacted("reviewRebate", "Tiku-review-rebate", "[REVIEW-REBATE]", text)
}

// migrateLegacyReviewRebateLog 在启动时收拢改名前的评价返现追踪文件。
//
// 背景（2026-11-30 改名，2026-12-06 用户报问题）：通道基名从
// Tiku-review-rebate-thinking 改成 Tiku-review-rebate 之后，旧文件再没有任何
// 写入方，却仍然留在日志目录里。运维打开它看到 0 字节，结论必然是「详细日志
// 没生效」，而真实原因是「这个文件已经废弃」—— 用户本轮报的就是这个现象。
//
// 处理口径：
//   - 有内容 → 原样并入当前文件（历史记录不丢），然后删掉旧文件；
//   - 空文件 → 直接删（没有任何信息可丢）；
//   - .gz 归档不动：要解压才能追加，且它们仍由 pruneLogFiles/ByAge 管理。
//
// 顺序固定（先写轮转出的 NNN.txt、再写基名文件）：「最早的在最前」必须可复现，
// 否则同一份目录两次启动会得到两种历史顺序。
func migrateLegacyReviewRebateLog(dir string, target *rotatingFile) (migrated, removedEmpty int, err error) {
	if target == nil {
		return 0, 0, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0, err
	}
	type legacyFile struct {
		path string
		seq  int
	}
	files := make([]legacyFile, 0, 2)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		match := reviewRebateLegacyLogPattern.FindStringSubmatch(entry.Name())
		if match == nil {
			continue
		}
		// 基名文件是**当前**那一份，永远排在已轮转的 NNN.txt 之后。
		seq := int(^uint(0) >> 1)
		if match[1] != "" {
			if parsed, convErr := strconv.Atoi(match[1]); convErr == nil {
				seq = parsed
			}
		}
		files = append(files, legacyFile{path: filepath.Join(dir, entry.Name()), seq: seq})
	}
	if len(files) == 0 {
		return 0, 0, nil
	}
	sort.SliceStable(files, func(i, j int) bool { return files[i].seq < files[j].seq })
	var firstErr error
	for _, file := range files {
		content, readErr := os.ReadFile(file.path)
		if readErr != nil {
			if firstErr == nil {
				firstErr = readErr
			}
			continue
		}
		empty := strings.TrimSpace(string(content)) == ""
		if !empty {
			if writeErr := target.write(withTrailingNewline(content)); writeErr != nil {
				// 写入失败就不删源文件：宁可留一份重复，也不能丢掉唯一的历史记录。
				if firstErr == nil {
					firstErr = writeErr
				}
				continue
			}
			migrated++
		}
		if removeErr := os.Remove(file.path); removeErr != nil && !os.IsNotExist(removeErr) {
			if firstErr == nil {
				firstErr = removeErr
			}
			continue
		}
		if empty {
			removedEmpty++
		}
	}
	return migrated, removedEmpty, firstErr
}

// withTrailingNewline 保证并入的内容以换行结尾，避免与下一条记录粘成一行。
func withTrailingNewline(content []byte) []byte {
	if len(content) == 0 || content[len(content)-1] == '\n' {
		return content
	}
	return append(content, '\n')
}

// writeReviewRebateChannelBanner 在每次启动时往评价返现追踪通道写一行「通道就绪」。
//
// 为什么必须有这一行：文件为空有两种完全不同的原因 —— 「通道坏了」和
// 「还没打过分」。两者在磁盘上长得一模一样。有了 banner，判据就变成确定的：
// 没有 banner = 通道没起来（或 log-dir 配错）；有 banner 没有后续行 =
// 通道正常，只是这个进程还没发生打分。
//
// 刻意**不写成 JSON**：本通道的读法是「一行一条 JSON Lines」，service 侧的
// trace 解析器按 `{` 取行（review_rebate_scorer_test.go 的
// readReviewRebateTraceRecords 就是这套口径）。banner 不含 `{`，
// 因此不会被当成一条打分记录污染统计。
func writeReviewRebateChannelBanner(target *rotatingFile, migrated, removedLegacy int) {
	if target == nil {
		return
	}
	line := fmt.Sprintf(
		"[REVIEW-REBATE] %s | trace channel ready: file=Tiku-review-rebate.txt limit_bytes=%d legacy_migrated=%d legacy_removed=%d; 本进程尚未发生打分时，文件里只有这一行\n",
		time.Now().In(ShanghaiLocation()).Format("2006/01/02 - 15:04:05"),
		target.maxBytes, migrated, removedLegacy,
	)
	_ = target.write([]byte(line))
}

// SensitiveImageTrace writes structured, redacted image-detection diagnostics.
// It records metadata and upstream errors, never image bytes, API keys or raw
// upstream responses.
func SensitiveImageTrace(text string, secrets ...string) {
	writeDedicatedFile("sensitiveImage", "Tiku-sensitive-image", "[SENSITIVE-IMAGE]", text, secrets...)
}

var shanghaiLocation = func() *time.Location {
	location, err := time.LoadLocation("Asia/Shanghai")
	if err == nil {
		return location
	}
	return time.FixedZone("Asia/Shanghai", 8*60*60)
}()

// ShanghaiLocation is the single timezone used by application logs and audit timestamps.
func ShanghaiLocation() *time.Location { return shanghaiLocation }

func archiveExistingLogs(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	archiveDir := filepath.Join(dir, "archive")
	if err := os.MkdirAll(archiveDir, 0755); err != nil {
		return err
	}
	type source struct {
		name string
		path string
	}
	sources := make([]source, 0, len(entries))
	var earliest time.Time
	for _, entry := range entries {
		if entry.IsDir() || !isManagedLogFile(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Size() == 0 {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		startedAt := logFileStartTime(path, info.ModTime())
		if earliest.IsZero() || startedAt.Before(earliest) {
			earliest = startedAt
		}
		sources = append(sources, source{name: entry.Name(), path: path})
	}
	if len(sources) == 0 {
		return nil
	}
	sort.Slice(sources, func(i, j int) bool { return sources[i].name < sources[j].name })
	baseName := earliest.In(ShanghaiLocation()).Format("20060102_150405")
	archivePath := filepath.Join(archiveDir, baseName+".zip")
	for suffix := 1; ; suffix++ {
		if _, err := os.Lstat(archivePath); os.IsNotExist(err) {
			break
		} else if err != nil {
			return err
		}
		archivePath = filepath.Join(archiveDir, fmt.Sprintf("%s_%02d.zip", baseName, suffix))
	}
	tempPath := archivePath + ".tmp"
	_ = os.Remove(tempPath)
	output, err := os.Create(tempPath)
	if err != nil {
		return err
	}
	archive := zip.NewWriter(output)
	for _, item := range sources {
		entryWriter, err := archive.Create(item.name)
		if err != nil {
			_ = archive.Close()
			_ = output.Close()
			_ = os.Remove(tempPath)
			return err
		}
		input, err := os.Open(item.path)
		if err != nil {
			_ = archive.Close()
			_ = output.Close()
			_ = os.Remove(tempPath)
			return err
		}
		_, copyErr := io.Copy(entryWriter, input)
		closeErr := input.Close()
		if err := errors.Join(copyErr, closeErr); err != nil {
			_ = archive.Close()
			_ = output.Close()
			_ = os.Remove(tempPath)
			return err
		}
	}
	if err := archive.Close(); err != nil {
		_ = output.Close()
		_ = os.Remove(tempPath)
		return err
	}
	if err := output.Close(); err != nil {
		_ = os.Remove(tempPath)
		return err
	}
	if err := os.Rename(tempPath, archivePath); err != nil {
		_ = os.Remove(tempPath)
		return err
	}
	for _, item := range sources {
		if err := os.Remove(item.path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func logFileStartTime(path string, fallback time.Time) time.Time {
	file, err := os.Open(path)
	if err != nil {
		return fallback
	}
	defer file.Close()
	content, err := io.ReadAll(io.LimitReader(file, 64*1024))
	if err != nil {
		return fallback
	}
	matches := logTimestampPattern.FindStringSubmatch(string(content))
	if len(matches) != 7 {
		return fallback
	}
	value, err := time.ParseInLocation("2006/01/02 15:04:05", fmt.Sprintf("%s/%s/%s %s:%s:%s", matches[1], matches[2], matches[3], matches[4], matches[5], matches[6]), ShanghaiLocation())
	if err != nil {
		return fallback
	}
	return value
}

type logFileCandidate struct {
	path    string
	modTime time.Time
}

func pruneLogFiles(dir string, maxTotalBytes int64) error {
	if maxTotalBytes <= 0 {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var total int64
	archives := make([]logFileCandidate, 0)
	for _, entry := range entries {
		if entry.IsDir() || !isManagedLogFile(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		total += info.Size()
		if isManagedLogArchive(entry.Name()) {
			archives = append(archives, logFileCandidate{path: filepath.Join(dir, entry.Name()), modTime: info.ModTime()})
		}
	}
	archiveDir := filepath.Join(dir, "archive")
	archiveEntries, archiveErr := os.ReadDir(archiveDir)
	if archiveErr == nil {
		for _, entry := range archiveEntries {
			if entry.IsDir() || !isManagedLogBatchArchive(entry.Name()) {
				continue
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			total += info.Size()
			archives = append(archives, logFileCandidate{path: filepath.Join(archiveDir, entry.Name()), modTime: info.ModTime()})
		}
	} else if !os.IsNotExist(archiveErr) {
		return archiveErr
	}
	sort.SliceStable(archives, func(i, j int) bool {
		if archives[i].modTime.Equal(archives[j].modTime) {
			return archives[i].path < archives[j].path
		}
		return archives[i].modTime.Before(archives[j].modTime)
	})
	for total > maxTotalBytes && len(archives) > 0 {
		oldest := archives[0]
		archives = archives[1:]
		info, statErr := os.Stat(oldest.path)
		if statErr == nil {
			total -= info.Size()
		}
		if err := os.Remove(oldest.path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// pruneLogFilesByAge 删除**超龄**的归档文件，与总量上限无关。
//
// maxLogAgeDays <= 0 时直接返回：0 是「关闭」而不是「全部删光」。
// 这个取值约定必须与 DefaultMaxLogAgeDays 一致 —— 把 0 当成「零天保留」
// 会让一次误配清空全部历史日志，且不可恢复。
//
// # 必须同时遍历两个白名单
//
// 本仓有两处不同位置的归档，两处都要扫（漏一处就是「删不干净」）：
//
//	① 日志目录下的轮转归档 —— isManagedLogArchive，如 Tiku01.txt.gz
//	② 归档子目录里的批量包 —— isManagedLogBatchArchive（logBatchArchivePattern），
//	   即 archive/20260101_000000.zip
//
// 这两处是**不同的命名规则、不同的目录、不同的判定函数**，只扫其中一个
// 会出现「按年龄删完之后磁盘还在涨」，而且在总量上限宽松的部署里完全看不出来。
//
// 反过来也不能放宽成「扫目录下所有文件」：archive/ 之外的用户自建文件、
// 以及历史上已停止管理的 Tiku-ai-payload*.txt 都不能被这里误删 ——
// 后者需要人工处置，让清理逻辑碰它就是把「已废弃但仍可能有价值」的数据删掉。
//
// 判据用 ModTime 而不是文件名里的时间戳：批量包名里有时间戳，轮转归档名里
// 只有序号（Tiku01.txt.gz），两套格式无法统一解析。ModTime 是两者共有的、
// 且与「这个文件多久没更新」语义一致的口径。
func pruneLogFilesByAge(dir string, maxLogAgeDays int) error {
	if maxLogAgeDays <= 0 {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	// 毫秒级截断：文件时间精度与 time.Duration 的纳秒精度不一致，
	// 直接用 cutoff 比较会让「恰好等于 N 天」的文件在边界上抖动。
	expiredBefore := time.Now().Add(-time.Duration(maxLogAgeDays) * 24 * time.Hour)
	var expired []logFileCandidate
	for _, entry := range entries {
		if entry.IsDir() || !isManagedLogArchive(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.ModTime().Before(expiredBefore) {
			expired = append(expired, logFileCandidate{path: filepath.Join(dir, entry.Name()), modTime: info.ModTime()})
		}
	}
	archiveDir := filepath.Join(dir, "archive")
	archiveEntries, archiveErr := os.ReadDir(archiveDir)
	if archiveErr == nil {
		for _, entry := range archiveEntries {
			if entry.IsDir() || !isManagedLogBatchArchive(entry.Name()) {
				continue
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if info.ModTime().Before(expiredBefore) {
				expired = append(expired, logFileCandidate{path: filepath.Join(archiveDir, entry.Name()), modTime: info.ModTime()})
			}
		}
	} else if !os.IsNotExist(archiveErr) {
		return archiveErr
	}
	// 稳定排序只为让「同一批删哪些」在多机/多日志间可复现，不影响正确性。
	sort.SliceStable(expired, func(i, j int) bool {
		if expired[i].modTime.Equal(expired[j].modTime) {
			return expired[i].path < expired[j].path
		}
		return expired[i].modTime.Before(expired[j].modTime)
	})
	for _, item := range expired {
		if err := os.Remove(item.path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

// managedLogPrefixes 是全部独立日志文件的名字前缀。
//
// ⚠️ 增删任何一个前缀都必须同步 isManagedLogFile 与 isManagedLogArchive
// **两处**（后者由前者调用，但两处都用这个切片，所以只改一处会漏）：
// 只在一个函数里登记，轮转出的 .txtN / .txtN.gz 归档就不再被 pruneLogFiles
// 识别，磁盘会无限增长（task_doc/73 记录过这个坑）。
//
// Tiku-ai-payload 已删除（2026-11-11 用户定案三档并两档，
// 完整报文并入 Tiku-thinking，见 task_doc/45 §0.26.1）。历史上轮转出的
// Tiku-ai-payload*.txt 因此不再被清理，需要人工删一次。
// managedLogPrefixes 是 pruneLogFiles 认得的全部日志名前缀。
//
// ⚠️ 两种前缀必须区分：
//   - 轮转的**基名**（如 Tiku-review-rebate）覆盖 .txt / .txt.N / .txt.gz；
//   - 历史名（如 Tiku-review-rebate-thinking）**只留在这里**，用于让旧归档
//     仍被清理 —— 删掉它历史文件就再也不会被 prune，磁盘会无限涨。
//
// 2026-11-30：review-rebate 的基名从 Tiku-review-rebate-thinking 改成
// Tiku-review-rebate（用户定：写独立文件 Tiku-review-rebate.txt），
// 旧前缀保留只为清理历史归档，不再有新写入。
var managedLogPrefixes = []string{"Tiku", "Tiku-warning", "Tiku-error", "Tiku-thinking", "Tiku-review-rebate", "Tiku-review-rebate-thinking", "Tiku-sensitive-image"}

func isManagedLogFile(name string) bool {
	for _, prefix := range managedLogPrefixes {
		if name == prefix+".txt" || name == prefix+".txt.gz" || isManagedLogArchive(name) {
			return true
		}
	}
	return false
}

func isManagedLogArchive(name string) bool {
	for _, prefix := range managedLogPrefixes {
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		remainder := strings.TrimPrefix(name, prefix)
		for _, suffix := range []string{".txt", ".txt.gz"} {
			digits := strings.TrimSuffix(remainder, suffix)
			if digits != remainder && digits != "" && strings.IndexFunc(digits, func(r rune) bool { return r < '0' || r > '9' }) < 0 {
				return true
			}
		}
	}
	return false
}

func isManagedLogBatchArchive(name string) bool {
	return logBatchArchivePattern.MatchString(name)
}

func SysLog(s string)   { writeMessage(InfoLevel, s) }
func SysWarn(s string)  { writeMessage(WarnLevel, s) }
func SysError(s string) { writeMessage(ErrorLevel, s) }
func PanicLog(v ...any) { writeMessage(PanicLevel, fmt.Sprint(v...)) }

func FatalLog(v ...any) {
	writeMessage(FatalLevel, fmt.Sprint(v...))
	_ = Close()
	os.Exit(1)
}
