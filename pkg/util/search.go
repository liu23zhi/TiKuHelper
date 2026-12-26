package util

import (
	"strings"

	"gorm.io/gorm"
)

// SearchKeywordMaxLength 限制列表搜索关键词的长度，
// 避免超长匹配式拖慢查询。
const SearchKeywordMaxLength = 100

// NormalizeSearchKeyword 归一化列表搜索关键词：去首尾空白并截断到上限。
// 空关键词表示不参与过滤，调用方应据此跳过该条件。
//
// 按「字符数」截断：关键词多为中文，用 len() 得到的是字节数，
// 混用会把字符切成半个、产生乱码。
func NormalizeSearchKeyword(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}
	runes := []rune(trimmed)
	if len(runes) > SearchKeywordMaxLength {
		return string(runes[:SearchKeywordMaxLength])
	}
	return trimmed
}

func isPostgresSearchDialect(dialect string) bool {
	switch strings.ToLower(strings.TrimSpace(dialect)) {
	case "postgres", "postgresql", "pgx":
		return true
	default:
		return false
	}
}

// BuildInstrConditionForDialect 按数据库方言为若干列生成「包含关键词」的 OR 条件。
//
// SQLite / MySQL / MariaDB 输出 `INSTR(LOWER(列), LOWER(?)) > 0`；
// PostgreSQL 原生没有 INSTR 函数，输出语义等价的 `STRPOS(LOWER(列), LOWER(?)) > 0`。
func BuildInstrConditionForDialect(dialect, keyword string, columnsExpr ...string) (string, []interface{}) {
	normalized := NormalizeSearchKeyword(keyword)
	if normalized == "" || len(columnsExpr) == 0 {
		return "", nil
	}

	fn := "INSTR"
	if isPostgresSearchDialect(dialect) {
		fn = "STRPOS"
	}

	clauses := make([]string, 0, len(columnsExpr))
	args := make([]interface{}, 0, len(columnsExpr))
	for _, column := range columnsExpr {
		clauses = append(clauses, fn+"(LOWER("+column+"), LOWER(?)) > 0")
		args = append(args, normalized)
	}
	return "(" + strings.Join(clauses, " OR ") + ")", args
}

// BuildInstrConditionForDB 根据 GORM 数据库连接的方言生成「包含关键词」的 OR 条件。
func BuildInstrConditionForDB(db *gorm.DB, keyword string, columnsExpr ...string) (string, []interface{}) {
	dialect := ""
	if db != nil && db.Dialector != nil {
		dialect = db.Dialector.Name()
	}
	return BuildInstrConditionForDialect(dialect, keyword, columnsExpr...)
}

// BuildInstrCondition 为若干列生成一个「包含关键词」的 OR 条件，并返回查询参数。
//
// 生成的分支形如：INSTR(LOWER(COALESCE(列, ”)), LOWER(?)) > 0
//
// 为什么不用 LIKE：
//
//	LIKE '%kw%' 需要转义用户输入里的 % 与 _，而转义依赖 SQL 的 ESCAPE 子句；
//	实测 glebarez/sqlite（v1.10.0 / SQLite 3.41.2）下 ESCAPE 会静默失效 ——
//	`WHERE v LIKE '%!_%' ESCAPE '!'` 依然把 `_` 当通配符，输入 "_" 会匹配到全部记录。
//	根因是 GORM 会把 ESCAPE 的字面量渲染成双引号（`ESCAPE "!"`），
//	而 SQLite 里双引号是标识符；改用参数绑定也无法修复。
//
// 保留为向后兼容包装；新代码请使用 BuildInstrConditionForDB / BuildInstrConditionForDialect 以兼容 PostgreSQL。
func BuildInstrCondition(keyword string, columnsExpr ...string) (string, []interface{}) {
	return BuildInstrConditionForDialect("", keyword, columnsExpr...)
}
