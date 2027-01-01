package service

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/pkg/util"
	"gorm.io/gorm"
)

// 敏感词检测记录的**只读**管理视图（123 号 T-27）。
//
// ⚠️ 这个文件只读；写入链路在 sensitive_words.go，已完整实现并且**只读不改**：
//   - 键是 textHash（sensitive_words.go:267）= sha256(profile + "\x00" + text)，
//     profile 是哈希域分隔前缀（:248），所以「不同 profile 的同一文本」是两个键；
//   - loadSensitiveWordCacheWithDB(:298) 命中即返回，零外呼；
//   - saveSensitiveWordCacheWithDB(:329) 用 OnConflict upsert；
//   - 失败上限 sensitiveWordCacheMaxAttempts=3(:242) 到顶后不再重试。
// ⇒ 「同一文本二次检测不产生上游调用」这条**本来就成立**，本文件不重复实现。
//
// 这里补的只是「列表 + 三态筛选」——controller/sensitive_words.go 里
// 一个 List 类 handler 都没有，所以之前管理端看不到这些记录。
//
// 原文可见性：缓存表**按设计不存原文**（entity/sensitive_word_cache.go:9-11），
// 列里只有 MaskedText。所以「原文不可看」是**后端事实**而不是前端隐藏
// （判据 ② 要求有后端断言 —— 见 sensitive_word_cache_test.go）。

var (
	// ErrSensitiveWordCacheFilterInvalid 表示筛选参数非法（日期格式 / 时间区间 / 状态枚举）。
	ErrSensitiveWordCacheFilterInvalid = errors.New("敏感词检测记录筛选参数无效")
	// ErrSensitiveWordCacheUnavailable 表示数据库不可用。
	ErrSensitiveWordCacheUnavailable = errors.New("敏感词检测记录不可用")
	ErrSensitiveWordCacheSchema      = errors.New("敏感词检测记录的数据表未就绪")
)

type sensitiveWordCacheReadError struct {
	stage string
	err   error
}

func (e *sensitiveWordCacheReadError) Error() string { return e.stage + ": " + e.err.Error() }
func (e *sensitiveWordCacheReadError) Unwrap() error { return e.err }

func sensitiveWordCacheReadFailure(stage string, err error) error {
	if _, column := missingManagementObject(err); column {
		err = errors.Join(ErrSensitiveWordCacheSchema, err)
	}
	return &sensitiveWordCacheReadError{stage: stage, err: err}
}

// SensitiveWordCacheFailureStage is safe to use in operational logs. The
// returned string is a fixed operation name and contains no SQL or input.
func SensitiveWordCacheFailureStage(err error) string {
	var readErr *sensitiveWordCacheReadError
	if errors.As(err, &readErr) {
		return readErr.stage
	}
	return "database"
}

// 敏感词检测记录的三种状态。判据 ① 要求按这三态筛选。
//
// 三态与缓存行的对应关系（与 resolveSensitiveWordPayloadWithDB 的决策表逐条对齐）：
//
//	hit       → Error 为空 且 Sensitive = true    （上游判定命中）
//	clean     → Error 为空 且 Sensitive = false   （上游判定未命中）
//	failed    → Error 非空                        （本次检测失败，含「达上限不再重试」）
const (
	SensitiveWordCacheStateHit    = "hit"
	SensitiveWordCacheStateClean  = "clean"
	SensitiveWordCacheStateFailed = "failed"
)

// SensitiveWordCacheListQuery 是管理端的筛选条件。
//
// Keyword 会同时匹配 text_hash / masked_text / api_status / error：
// 因为表里没有原文，管理员只能按这些字段反查（例如找某个错误文案的全部记录）。
type SensitiveWordCacheListQuery struct {
	Keyword     string `json:"keyword"`
	State       string `json:"state"`
	CheckedFrom string `json:"checkedFrom"`
	CheckedTo   string `json:"checkedTo"`
	SkipStates  bool   `json:"-"` // The console reads global counters independently.
}

// SensitiveWordCacheListItem 是下发给管理端的一条记录。
//
// **刻意不含任何原文字段**：既没有 question/answer，也没有 text。
// 表的列里本来就没有原文，这个结构保证将来有人往查询里加列时不会
// 顺手把原文带出去（原文根本不存在，加了也是空）。
type SensitiveWordCacheListItem struct {
	TextHash     string    `json:"textHash"`
	Sensitive    bool      `json:"sensitive"`
	Words        []string  `json:"words"`
	MaskedText   string    `json:"maskedText"`
	APIStatus    string    `json:"apiStatus"`
	Error        string    `json:"error"`
	AttemptCount int       `json:"attemptCount"`
	CheckedAt    time.Time `json:"checkedAt"`
	// State 是三态归类的结论，直接下发免去前端重复推导（前端推导易与后端漂移）。
	State string `json:"state"`
}

// SensitiveWordCacheListResult 是分页结果。
type SensitiveWordCacheListResult struct {
	Data     []SensitiveWordCacheListItem `json:"data"`
	Total    int64                        `json:"total"`
	Page     int                          `json:"page"`
	PageSize int                          `json:"pageSize"`
	// States 是当前筛选条件下的三态计数，方便管理员一眼看到分布。
	States SensitiveWordCacheStateCounts `json:"states"`
}

// SensitiveWordCacheStateCounts 是三态计数。
type SensitiveWordCacheStateCounts struct {
	Hit    int64 `json:"hit"`
	Clean  int64 `json:"clean"`
	Failed int64 `json:"failed"`
}

// classifySensitiveWordCacheState 把一行缓存归类成三态之一。
//
// 判定顺序不能反：**Error 非空优先于 Sensitive**。
// 理由与 service 层一致 —— 失败不等于命中，一行既有 Error 又有
// Sensitive=true 是不可能的组合（resolve 里失败分支固定写 Sensitive=false），
// 但脏数据真出现时必须归到 failed，不能因为 Sensitive 被误读成"命中"。
func classifySensitiveWordCacheState(sensitive bool, errorText string) string {
	if strings.TrimSpace(errorText) != "" {
		return SensitiveWordCacheStateFailed
	}
	if sensitive {
		return SensitiveWordCacheStateHit
	}
	return SensitiveWordCacheStateClean
}

// normalizeSensitiveWordCacheState 校验并归一化状态筛选值。
//
// 空串 = 不筛选（返回 ""）。非法值必须**报错而不是静默忽略**：
// 静默忽略会让管理员以为"筛选生效了、就是这些"，实际看到的是全量 ——
// 这是「看起来在筛、其实是没筛」的典型误导。
func normalizeSensitiveWordCacheState(state string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(state))
	switch normalized {
	case "":
		return "", nil
	case SensitiveWordCacheStateHit, SensitiveWordCacheStateClean, SensitiveWordCacheStateFailed:
		return normalized, nil
	}
	return "", fmt.Errorf("%w: 状态只能是 hit / clean / failed", ErrSensitiveWordCacheFilterInvalid)
}

// parseSensitiveWordCacheDate 解析筛选日期（与 OCR 缓存同一口径）。
func parseSensitiveWordCacheDate(value string, endOfDay bool) (*time.Time, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		parsed, err = time.ParseInLocation("2006-01-02", value, time.Local)
		if err == nil && endOfDay {
			parsed = parsed.AddDate(0, 0, 1)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("%w: 日期格式无效", ErrSensitiveWordCacheFilterInvalid)
	}
	return &parsed, nil
}

func parseSensitiveWordCacheRange(filters SensitiveWordCacheListQuery) (from, to *time.Time, err error) {
	from, err = parseSensitiveWordCacheDate(filters.CheckedFrom, false)
	if err != nil {
		return nil, nil, err
	}
	to, err = parseSensitiveWordCacheDate(filters.CheckedTo, true)
	if err != nil {
		return nil, nil, err
	}
	if from != nil && to != nil && !from.Before(*to) {
		return nil, nil, fmt.Errorf("%w: 开始时间必须早于结束时间", ErrSensitiveWordCacheFilterInvalid)
	}
	return from, to, nil
}

// This is the Unicode White_Space set used by strings.TrimSpace. SQL TRIM's
// default removes only spaces. The arguments preserve tabs and non-ASCII
// whitespace across dialects, without modifying any stored detector result.
const sensitiveWordCacheWhitespace = "\t\n\v\f\r \u0085\u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000"

func sensitiveWordCacheFailedPredicate(db *gorm.DB) (string, string) {
	errorText := "COALESCE(" + db.Statement.Quote("error") + ", '')"
	switch db.Dialector.Name() {
	case "mysql": // includes MariaDB
		return errorText + " REGEXP ?", "[^" + sensitiveWordCacheWhitespace + "]"
	case "postgres":
		return "BTRIM(" + errorText + ", ?) <> ''", sensitiveWordCacheWhitespace
	default:
		return "TRIM(" + errorText + ", ?) <> ''", sensitiveWordCacheWhitespace
	}
}

func applySensitiveWordCacheFilters(query *gorm.DB, filters SensitiveWordCacheListQuery, from, to *time.Time) *gorm.DB {
	if condition, args := util.BuildInstrConditionForDB(query, filters.Keyword,
		"COALESCE(text_hash, '')", "COALESCE(masked_text, '')",
		"COALESCE(api_status, '')", "COALESCE("+query.Statement.Quote("error")+", '')", "COALESCE(words, '')"); condition != "" {
		query = query.Where(condition, args...)
	}
	if from != nil {
		query = query.Where("checked_at >= ?", *from)
	}
	if to != nil {
		query = query.Where("checked_at < ?", *to)
	}
	return query
}

func filterSensitiveWordCacheState(query *gorm.DB, state string) *gorm.DB {
	failed, whitespace := sensitiveWordCacheFailedPredicate(query)
	sensitive := "COALESCE(" + query.Statement.Quote("sensitive") + ", FALSE)"
	switch state {
	case SensitiveWordCacheStateFailed:
		return query.Where(failed, whitespace)
	case SensitiveWordCacheStateHit:
		return query.Where("NOT ("+failed+") AND "+sensitive+" = TRUE", whitespace)
	case SensitiveWordCacheStateClean:
		return query.Where("NOT ("+failed+") AND "+sensitive+" = FALSE", whitespace)
	default:
		return query
	}
}

func countSensitiveWordCacheStates(query *gorm.DB) (SensitiveWordCacheStateCounts, error) {
	var tally struct {
		Total  int64
		Failed int64
		Hit    int64
	}
	failed, whitespace := sensitiveWordCacheFailedPredicate(query)
	sensitive := "COALESCE(" + query.Statement.Quote("sensitive") + ", FALSE)"
	err := query.Select("COUNT(*) AS total, COUNT(CASE WHEN "+failed+" THEN 1 END) AS failed, "+
		"COUNT(CASE WHEN NOT ("+failed+") AND "+sensitive+" = TRUE THEN 1 END) AS hit",
		whitespace, whitespace).Scan(&tally).Error
	return SensitiveWordCacheStateCounts{Hit: tally.Hit, Clean: tally.Total - tally.Hit - tally.Failed, Failed: tally.Failed}, err
}

func (counts SensitiveWordCacheStateCounts) total(state string) int64 {
	switch state {
	case SensitiveWordCacheStateFailed:
		return counts.Failed
	case SensitiveWordCacheStateHit:
		return counts.Hit
	case SensitiveWordCacheStateClean:
		return counts.Clean
	default:
		return counts.Hit + counts.Clean + counts.Failed
	}
}

// ListSensitiveWordCacheWithDB 返回敏感词检测记录的管理端分页视图。
//
// 只读：不改任何缓存行。缓存行的写入/重试完全由 sensitive_words.go 负责。
func ListSensitiveWordCacheWithDB(db *gorm.DB, filters SensitiveWordCacheListQuery, page, pageSize int) (SensitiveWordCacheListResult, error) {
	result := SensitiveWordCacheListResult{Data: make([]SensitiveWordCacheListItem, 0)}
	state, err := normalizeSensitiveWordCacheState(filters.State)
	if err != nil {
		return result, err
	}
	from, to, err := parseSensitiveWordCacheRange(filters)
	if err != nil {
		return result, err
	}
	if db == nil {
		return result, ErrSensitiveWordCacheUnavailable
	}
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}
	if page-1 > int(^uint(0)>>1)/pageSize {
		return result, fmt.Errorf("%w: 分页参数格式无效", ErrSensitiveWordCacheFilterInvalid)
	}
	result.Page, result.PageSize = page, pageSize
	base := applySensitiveWordCacheFilters(db.Session(&gorm.Session{NewDB: true}).Model(&entity.SensitiveWordCache{}), filters, from, to)
	pageRows := filterSensitiveWordCacheState(base.Session(&gorm.Session{}), state)
	if filters.SkipStates {
		// The default page needs a count, not classification of every record.
		err = pageRows.Session(&gorm.Session{}).Count(&result.Total).Error
	} else {
		// Date and keyword still scope all three counts for legacy callers.
		result.States, err = countSensitiveWordCacheStates(base.Session(&gorm.Session{}))
		result.Total = result.States.total(state)
	}
	if err != nil {
		if missing, _ := missingManagementObject(err); missing {
			return result, nil
		}
		return result, sensitiveWordCacheReadFailure("list_counts", err)
	}
	var rows []entity.SensitiveWordCache
	if err := pageRows.
		Select("text_hash", "sensitive", "words", "masked_text", "api_status", "error", "attempt_count", "checked_at").
		Order("checked_at DESC, text_hash ASC").
		Limit(pageSize).Offset((page - 1) * pageSize).Find(&rows).Error; err != nil {
		return result, sensitiveWordCacheReadFailure("list_page", err)
	}
	for _, row := range rows {
		result.Data = append(result.Data, SensitiveWordCacheListItem{
			TextHash:     row.TextHash,
			Sensitive:    row.Sensitive,
			Words:        decodeSensitiveWordCacheWords(row.Words),
			MaskedText:   cacheDisplayMaskedText(row.TextHash, row.MaskedText),
			APIStatus:    row.APIStatus,
			Error:        safeSensitiveWordDiagnostic(row.Error),
			AttemptCount: row.AttemptCount,
			CheckedAt:    row.CheckedAt,
			State:        classifySensitiveWordCacheState(row.Sensitive, row.Error),
		})
	}
	return result, nil
}

// SensitiveWordCacheStatusWithDB 返回缓存表的总量与最近一次检测时间。
//
// 给管理页显示"这张表有没有在动"，与 OCR 缓存的 Status 接口同形。
func SensitiveWordCacheStatusWithDB(db *gorm.DB) (SensitiveWordCacheStateCounts, *time.Time, error) {
	var counts SensitiveWordCacheStateCounts
	if db == nil {
		return counts, nil, ErrSensitiveWordCacheUnavailable
	}
	counts, err := countSensitiveWordCacheStates(db.Session(&gorm.Session{NewDB: true}).Model(&entity.SensitiveWordCache{}))
	if err != nil {
		if missing, _ := missingManagementObject(err); missing {
			return counts, nil, nil
		}
		return counts, nil, sensitiveWordCacheReadFailure("status_counts", err)
	}
	var latest entity.SensitiveWordCache
	if err := db.Session(&gorm.Session{NewDB: true}).Select("checked_at").Where("checked_at IS NOT NULL").
		Order("checked_at DESC").Limit(1).Find(&latest).Error; err != nil {
		return counts, nil, sensitiveWordCacheReadFailure("status_latest", err)
	}
	if latest.CheckedAt.IsZero() {
		return counts, nil, nil
	}
	checkedAt := latest.CheckedAt
	return counts, &checkedAt, nil
}

// An upstream masked value may echo the input. Discard a match against the
// cached fingerprint without changing the original detection or cached keys.
func cacheDisplayMaskedText(textHash, text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" || textHash == hashSensitiveWordText(trimmed) || (trimmed != text && textHash == hashSensitiveWordText(text)) {
		return ""
	}
	return text
}
