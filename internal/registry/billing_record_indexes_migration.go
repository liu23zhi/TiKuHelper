package registry

import (
	"fmt"
	"strings"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

const billingRecordIndexesMigrationKey = "billing_record_indexes_v2"

type billingRecordIndexSpec struct {
	name    string
	columns []string
}

// ensureBillingRecordIndexes adds the indexes used by billing-record
// deduplication and request aggregation, including a covering usage index so
// current-page amount/token aggregation can avoid reading complete table rows.
// Existing v1 markers do not skip index checks: old databases must still gain
// the usage index, and rerunning this migration only reads index metadata.
// Raw CREATE INDEX is used after the
// dialect-neutral HasIndex check because GORM's CreateIndex cannot express a
// composite index's columns independently of model tags. Backtick quoting is
// accepted by both SQLite and MySQL.
func ensureBillingRecordIndexes(db *gorm.DB) error {
	if db == nil || !db.Migrator().HasTable(&entity.BillingRecord{}) {
		return nil
	}
	indexes := []billingRecordIndexSpec{
		{name: "idx_billing_records_dedup", columns: []string{"user_id", "request_id", "type", "hidden_from_statement", "id"}},
		{name: "idx_billing_records_aggregation", columns: []string{"type", "request_id", "user_id", "hidden_from_statement"}},
		{name: "idx_billing_records_usage", columns: []string{"type", "user_id", "request_id", "hidden_from_statement", "provider", "input_tokens", "cached_input_tokens", "amount"}},
	}
	for _, index := range indexes {
		hasIndex := db.Migrator().HasIndex(&entity.BillingRecord{}, index.name)
		if hasIndex {
			columns, err := billingRecordIndexColumns(db, index.name)
			if err != nil {
				return err
			}
			if strings.Join(columns, ",") == strings.Join(index.columns, ",") {
				continue
			}
			if err := db.Migrator().DropIndex(&entity.BillingRecord{}, index.name); err != nil {
				return fmt.Errorf("删除旧账单索引 %s 失败: %w", index.name, err)
			}
		}
		quotedColumns := make([]string, len(index.columns))
		for i, column := range index.columns {
			quotedColumns[i] = quoteBillingIdentifier(column)
		}
		statement := fmt.Sprintf("CREATE INDEX %s ON %s (%s)", quoteBillingIdentifier(index.name), quoteBillingIdentifier(entity.TableNameBillingRecord), strings.Join(quotedColumns, ", "))
		if err := db.Exec(schemaDDL(db, statement)).Error; err != nil {
			return fmt.Errorf("创建账单复合索引 %s 失败: %w", index.name, err)
		}
	}
	return setSystemSettingFlag(db, billingRecordIndexesMigrationKey)
}

func billingRecordIndexColumns(db *gorm.DB, name string) ([]string, error) {
	if db.Dialector.Name() == "postgres" {
		var names []string
		err := db.Raw(`SELECT a.attname FROM pg_index idx
            JOIN pg_class t ON t.oid=idx.indrelid JOIN pg_namespace ns ON ns.oid=t.relnamespace
            JOIN pg_class i ON i.oid=idx.indexrelid
            CROSS JOIN LATERAL unnest(idx.indkey) WITH ORDINALITY AS c(attnum,seq)
            JOIN pg_attribute a ON a.attrelid=t.oid AND a.attnum=c.attnum
            WHERE ns.nspname=current_schema() AND t.relname=? AND i.relname=? ORDER BY c.seq`, entity.TableNameBillingRecord, name).Scan(&names).Error
		return names, err
	}
	if strings.EqualFold(db.Dialector.Name(), "sqlite") {
		var rows []struct {
			Seq  int    `gorm:"column:seqno"`
			Name string `gorm:"column:name"`
		}
		if err := db.Raw("PRAGMA index_info(" + quoteBillingIdentifier(name) + ")").Scan(&rows).Error; err != nil {
			return nil, fmt.Errorf("读取账单索引 %s 失败: %w", name, err)
		}
		columns := make([]string, len(rows))
		for _, row := range rows {
			if row.Seq >= 0 && row.Seq < len(columns) {
				columns[row.Seq] = row.Name
			}
		}
		return columns, nil
	}
	var rows []struct {
		Seq  int    `gorm:"column:SEQ_IN_INDEX"`
		Name string `gorm:"column:COLUMN_NAME"`
	}
	if err := db.Raw("SELECT SEQ_IN_INDEX, COLUMN_NAME FROM INFORMATION_SCHEMA.STATISTICS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND INDEX_NAME = ? ORDER BY SEQ_IN_INDEX", entity.TableNameBillingRecord, name).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("读取账单索引 %s 失败: %w", name, err)
	}
	columns := make([]string, len(rows))
	for _, row := range rows {
		if row.Seq > 0 && row.Seq <= len(columns) {
			columns[row.Seq-1] = row.Name
		}
	}
	return columns, nil
}

func quoteBillingIdentifier(value string) string {
	return "`" + strings.ReplaceAll(value, "`", "``") + "`"
}

const largeTableQueryIndexesMigrationKey = "large_table_query_indexes_v1"

type tableCompositeIndexSpec struct {
	model        any
	table        string
	name         string
	columns      []string
	skipDialects []string
}

// ensureLargeTableQueryIndexes adds composite indexes used by deferred-join
// pagination and filtered list queries on large tables (billing_records, logs,
// tiku, location_cache) across SQLite, MySQL/MariaDB and PostgreSQL.
func ensureLargeTableQueryIndexes(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	if systemSettingFlagIsSet(db, largeTableQueryIndexesMigrationKey) {
		return nil
	}
	specs := []tableCompositeIndexSpec{
		// SQLite already maintains idx_billing_records_user_request_type_id via
		// ensureSQLiteBillingLookupIndex; create it on MySQL/MariaDB/PostgreSQL too.
		{model: &entity.BillingRecord{}, table: entity.TableNameBillingRecord, name: billingLookupIndexName, columns: []string{"user_id", "request_id", "type", "id"}, skipDialects: []string{"sqlite"}},
		{model: &entity.BillingRecord{}, table: entity.TableNameBillingRecord, name: "idx_billing_records_user_hidden_id", columns: []string{"user_id", "hidden_from_statement", "id"}},
		{model: &entity.BillingRecord{}, table: entity.TableNameBillingRecord, name: "idx_billing_records_created_id", columns: []string{"created_at", "id"}},
		{model: &entity.Log{}, table: entity.TableNameLog, name: "idx_logs_user_id_id", columns: []string{"user_id", "id"}},
		{model: &entity.Log{}, table: entity.TableNameLog, name: "idx_logs_module_id", columns: []string{"module", "id"}},
		{model: &entity.Log{}, table: entity.TableNameLog, name: "idx_logs_action_id", columns: []string{"action", "id"}},
		{model: &entity.Tiku{}, table: entity.TableNameTiku, name: "idx_tiku_deleted_id", columns: []string{"deleted_at", "id"}},
		{model: &entity.LocationCache{}, table: entity.TableNameLocationCache, name: "idx_location_cache_kind_fetched", columns: []string{"kind", "fetched_at"}},
	}
	dialect := strings.ToLower(strings.TrimSpace(db.Dialector.Name()))
	for _, spec := range specs {
		skip := false
		for _, skipped := range spec.skipDialects {
			if dialect == skipped {
				skip = true
				break
			}
		}
		if skip || !db.Migrator().HasTable(spec.model) || db.Migrator().HasIndex(spec.model, spec.name) {
			continue
		}
		quotedColumns := make([]string, len(spec.columns))
		for i, col := range spec.columns {
			quotedColumns[i] = quoteBillingIdentifier(col)
		}
		statement := fmt.Sprintf("CREATE INDEX %s ON %s (%s)", quoteBillingIdentifier(spec.name), quoteBillingIdentifier(spec.table), strings.Join(quotedColumns, ", "))
		if err := db.Exec(schemaDDL(db, statement)).Error; err != nil {
			return fmt.Errorf("创建大表复合索引 %s 失败: %w", spec.name, err)
		}
	}
	return setSystemSettingFlag(db, largeTableQueryIndexesMigrationKey)
}
