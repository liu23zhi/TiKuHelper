package registry

import (
	"fmt"
	"strings"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

const sensitiveWordSchemaMigrationKey = "sensitive_word_schema_v1"

// sensitiveWordColumns 是 logs 表上敏感词打标需要的四列。
//
// 顺序无关，HasColumn 幂等；名字与 entity.LogSensitive 的 column tag 必须一致。
var sensitiveWordColumns = []struct {
	field  string
	sqlite string
	mysql  string
}{
	// 只打标记不过滤：Flag 为 true 表示检测命中，答案原文保持不动。
	{field: "SensitiveFlag", sqlite: "sensitive_flag boolean not null default 0", mysql: "sensitive_flag tinyint(1) not null default 0 comment '命中敏感词（只打标记不过滤）'"},
	// 命中明细按检测对象分组存 JSON，便于区分题目命中与答案命中。
	{field: "SensitiveWords", sqlite: "sensitive_words text", mysql: "sensitive_words longtext comment '命中明细（按 question/answer 分组的 JSON）'"},
	// 检测时间留空表示「从未检测」（开关关闭或历史行）；前端据此区分「未检测」与「检测通过」。
	{field: "SensitiveCheckedAt", sqlite: "sensitive_checked_at datetime", mysql: "sensitive_checked_at datetime comment '检测完成时间'"},
	// 检测失败原因只作排障取证，绝不影响答题结果。
	{field: "SensitiveCheckError", sqlite: "sensitive_check_error varchar(255)", mysql: "sensitive_check_error varchar(255) comment '检测失败原因'"},
}

// ensureSensitiveWordSchema 给 logs 表补上敏感词打标的四列。
//
// 纪律与其它 ensure* 迁移一致：
//   - 结构性建列失败返回错误，让启动 FATAL 看见；
//   - 用 system_settings 标记保证只跑一次，失败不写标记，下次启动自动重试；
//   - 外层 recover 兜底，脏数据不能让服务反复崩溃；
//   - 只建列不回填：历史行没有检测结果，保持空值即「从未检测」，
//     不回填成 false（那会把「没检测」伪装成「检测通过」）。
//
// 无回填 ⇒ 无大表扫描，不存在「逐行扫大表」的性能风险。
func ensureSensitiveWordSchema(db *gorm.DB) (err error) {
	if db == nil {
		return nil
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("敏感词打标字段迁移异常: %v", recovered)
		}
	}()
	if systemSettingFlagIsSet(db, sensitiveWordSchemaMigrationKey) {
		return nil
	}
	if !db.Migrator().HasTable(entity.TableNameLog) {
		// logs 还没建出来（极端空库首次启动）：交给 AutoMigrate(Log)，
		// 这里直接返回，下次启动再补列。
		return nil
	}
	for _, column := range sensitiveWordColumns {
		if db.Migrator().HasColumn(entity.TableNameLog, columnNameOf(column.field)) {
			continue
		}
		if err := addSensitiveWordColumn(db, column.field, column.sqlite, column.mysql); err != nil {
			return err
		}
	}
	return setSystemSettingFlag(db, sensitiveWordSchemaMigrationKey)
}

// The legacy marker records a successful pass. It never substitutes for
// checking the table because an imported database can carry a stale marker.
const sensitiveWordCacheSchemaMigrationKey = "sensitive_word_cache_schema_ready"
const sensitiveWordCacheLookupIndex = "idx_sensitive_word_cache_checked_hash"

// ensureSensitiveWordCacheSchema adds only missing objects. Cached outcomes
// are preserved. If they cannot be interpreted faithfully, startup can keep
// serving answers and report the optional cache failure separately.
func ensureSensitiveWordCacheSchema(db *gorm.DB) (err error) {
	if db == nil {
		return nil
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("敏感词缓存表迁移异常: %v", recovered)
		}
	}()
	cache := &entity.SensitiveWordCache{}
	migrator := db.Migrator()
	if !migrator.HasTable(cache) {
		if err := db.AutoMigrate(cache); err != nil {
			return fmt.Errorf("建敏感词缓存表失败: %w", err)
		}
	} else if err := addMissingSensitiveWordCacheColumns(db, cache); err != nil {
		return err
	}
	if !migrator.HasIndex(cache, sensitiveWordCacheLookupIndex) {
		if err := db.Exec("CREATE INDEX " + sensitiveWordCacheLookupIndex + " ON " + entity.TableNameSensitiveWordCache + " (checked_at DESC, text_hash ASC)").Error; err != nil {
			return fmt.Errorf("建敏感词缓存分页索引失败: %w", err)
		}
	}
	if !systemSettingFlagIsSet(db, sensitiveWordCacheSchemaMigrationKey) {
		return setSystemSettingFlag(db, sensitiveWordCacheSchemaMigrationKey)
	}
	return nil
}

func addMissingSensitiveWordCacheColumns(db *gorm.DB, cache *entity.SensitiveWordCache) error {
	migrator := db.Migrator()
	columns, err := readSensitiveWordCacheColumns(db)
	if err != nil {
		return fmt.Errorf("读取敏感词缓存结构失败: %w", err)
	}
	present := make(map[string]bool, len(columns))
	primaryColumns := 0
	for _, column := range columns {
		if column.PrimaryKey {
			primaryColumns++
		}
		present[column.Name] = column.PrimaryKey
	}
	if !present["text_hash"] || primaryColumns != 1 {
		return fmt.Errorf("敏感词缓存表缺少独立的 text_hash 主键")
	}
	fields := []struct {
		column, field    string
		neededForOutcome bool
	}{
		{"sensitive", "Sensitive", true},
		{"error", "Error", true},
		{"attempt_count", "AttemptCount", true},
		{"words", "Words", true},
		{"api_status", "APIStatus", true},
		{"masked_text", "MaskedText", false},
		{"checked_at", "CheckedAt", false},
	}
	for _, field := range fields {
		if _, exists := present[field.column]; exists || !field.neededForOutcome {
			continue
		}
		var key []string
		if err := db.Model(cache).Limit(1).Pluck("text_hash", &key).Error; err != nil {
			return fmt.Errorf("检查旧敏感词缓存记录失败: %w", err)
		}
		if len(key) > 0 {
			return fmt.Errorf("旧敏感词缓存缺少结论字段 %s，已有记录保持原样", field.column)
		}
		break
	}
	for _, field := range fields {
		if _, exists := present[field.column]; exists {
			continue
		}
		if err := migrator.AddColumn(cache, field.field); err != nil {
			return fmt.Errorf("补充敏感词缓存字段 %s 失败: %w", field.column, err)
		}
	}
	return nil
}

type sensitiveWordCacheColumn struct {
	Name       string
	PrimaryKey bool
}

// Read a stable projection of database metadata. A PostgreSQL prepared
// SELECT * may retain the old result shape after additive ALTER TABLE.
func readSensitiveWordCacheColumns(db *gorm.DB) ([]sensitiveWordCacheColumn, error) {
	var query string
	switch db.Dialector.Name() {
	case "sqlite":
		query = `SELECT name, pk > 0 AS primary_key FROM pragma_table_info(?)`
	case "mysql":
		query = `SELECT c.column_name AS name, EXISTS (
			SELECT 1 FROM information_schema.key_column_usage k
			WHERE k.table_schema = c.table_schema AND k.table_name = c.table_name
			  AND k.column_name = c.column_name AND k.constraint_name = 'PRIMARY'
		) AS primary_key FROM information_schema.columns c WHERE c.table_schema = DATABASE() AND c.table_name = ?`
	case "postgres":
		query = `SELECT a.attname AS name, EXISTS (
			SELECT 1 FROM pg_index i WHERE i.indrelid = a.attrelid AND i.indisprimary AND a.attnum = ANY(i.indkey)
		) AS primary_key FROM pg_attribute a WHERE a.attrelid = to_regclass(?) AND a.attnum > 0 AND NOT a.attisdropped`
	default:
		return nil, fmt.Errorf("敏感词缓存不支持此数据库类型")
	}
	var columns []sensitiveWordCacheColumn
	err := db.Raw(query, entity.TableNameSensitiveWordCache).Scan(&columns).Error
	return columns, err
}

// addSensitiveWordColumn 按驱动选择建列语句。
//
// SQLite 走显式 ALTER TABLE（类型写在语句里，避免依赖 GORM 的字段反射）；
// MySQL 走 Migrator().AddColumn，由实体 tag 决定类型与注释。
func addSensitiveWordColumn(db *gorm.DB, field string, sqliteDDL string, mysqlDDL string) error {
	column := columnNameOf(field)
	if strings.EqualFold(db.Dialector.Name(), "sqlite") {
		statement := "ALTER TABLE " + entity.TableNameLog + " ADD COLUMN " + sqliteDDL
		if err := db.Exec(statement).Error; err != nil {
			return fmt.Errorf("新增敏感词字段 %s 失败: %w", column, err)
		}
		return nil
	}
	_ = mysqlDDL // MySQL 的列类型/注释由实体 tag 提供，这里只借用字段名。
	if err := db.Migrator().AddColumn(&entity.LogSensitive{}, field); err != nil {
		return fmt.Errorf("新增敏感词字段 %s 失败: %w", column, err)
	}
	return nil
}

// columnNameOf 把 Go 字段名映射成 entity.LogSensitive 声明的列名。
//
// 用显式映射而不是反射：列名是持久化契约，改字段名不该悄悄改列名。
func columnNameOf(field string) string {
	switch field {
	case "SensitiveFlag":
		return "sensitive_flag"
	case "SensitiveWords":
		return "sensitive_words"
	case "SensitiveCheckedAt":
		return "sensitive_checked_at"
	case "SensitiveCheckError":
		return "sensitive_check_error"
	}
	return ""
}
