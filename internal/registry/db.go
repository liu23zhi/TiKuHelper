package registry

import (
	"errors"
	"fmt"
	"github.com/itihey/tikuAdapter/configs"
	"github.com/itihey/tikuAdapter/internal/dao"
	"github.com/itihey/tikuAdapter/internal/registry/dbqueue"
	"gorm.io/driver/mysql"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"github.com/itihey/tikuAdapter/pkg/util"
	"gorm.io/gorm"
	"sync"
)

type userWechatBindingSchema struct {
	WechatID      *string    `gorm:"column:wechat_id;type:varchar(128)"`
	WechatBoundAt *time.Time `gorm:"column:wechat_bound_at"`
}

func (*userWechatBindingSchema) TableName() string {
	return entity.TableNameUser
}

var db *gorm.DB
var databaseScheduler *dbqueue.Scheduler
var once sync.Once
var idempotencyCleanupStop func()
var loginAttemptCleanupStop func()
var webAgreementCleanupStop func()

// CloseDB close db
func CloseDB() error {
	if idempotencyCleanupStop != nil {
		idempotencyCleanupStop()
		idempotencyCleanupStop = nil
	}
	if loginAttemptCleanupStop != nil {
		loginAttemptCleanupStop()
		loginAttemptCleanupStop = nil
	}
	if webAgreementCleanupStop != nil {
		webAgreementCleanupStop()
		webAgreementCleanupStop = nil
	}
	if databaseScheduler != nil {
		databaseScheduler.Close()
		databaseScheduler = nil
	}
	if db == nil {
		return nil
	}
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	err = sqlDB.Close()
	if err != nil {
		return err
	}
	return nil
}

func ensureAccountDomainDefaults(db *gorm.DB) {
	updates := []string{
		"UPDATE users SET role = 'admin' WHERE id = 1 AND (role IS NULL OR role = '')",
		"UPDATE users SET role = 'user' WHERE id <> 1 AND (role IS NULL OR role = '')",
		"UPDATE users SET status = 'enabled' WHERE status IS NULL OR status = ''",
		"UPDATE users SET register_source = 'system' WHERE id = 1 AND (register_source IS NULL OR register_source = '')",
		"UPDATE users SET register_source = 'legacy' WHERE id <> 1 AND (register_source IS NULL OR register_source = '')",
		"UPDATE users SET balance = 0 WHERE balance IS NULL",
	}
	for _, statement := range updates {
		if err := db.Exec(statement).Error; err != nil {
			logger.FatalLog(fmt.Errorf("initialize account-domain defaults fail: %w", err))
		}
	}
}

func ensureUserPhoneBindingSchema(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	if err := ensureUserPhoneBindingSchemaForDriver(db, db.Dialector.Name()); err != nil {
		return err
	}
	return ensureUserWechatBindingSchemaForDriver(db, db.Dialector.Name())
}

func ensureUserPhoneBindingSchemaForDriver(db *gorm.DB, driverName string) error {
	if db == nil {
		return nil
	}
	if !db.Migrator().HasTable(entity.TableNameUser) {
		return nil
	}

	normalizedDriver := strings.TrimSpace(strings.ToLower(driverName))
	if normalizedDriver == "" {
		normalizedDriver = strings.TrimSpace(strings.ToLower(db.Dialector.Name()))
	}

	if normalizedDriver == "sqlite" {
		if !db.Migrator().HasColumn(entity.TableNameUser, "phone") {
			if err := db.Exec("ALTER TABLE users ADD COLUMN phone varchar(32)").Error; err != nil {
				return err
			}
		}
		if !db.Migrator().HasColumn(entity.TableNameUser, "phone_bound_at") {
			if err := db.Exec("ALTER TABLE users ADD COLUMN phone_bound_at datetime").Error; err != nil {
				return err
			}
		}
		if !db.Migrator().HasIndex(entity.TableNameUser, "idx_users_phone") {
			if err := db.Exec("CREATE UNIQUE INDEX idx_users_phone ON users(phone)").Error; err != nil {
				return err
			}
		}
		return nil
	}

	if !db.Migrator().HasColumn(entity.TableNameUser, "phone") {
		if err := db.Migrator().AddColumn(&entity.User{}, "Phone"); err != nil {
			return err
		}
	}
	if !db.Migrator().HasColumn(entity.TableNameUser, "phone_bound_at") {
		if err := db.Migrator().AddColumn(&entity.User{}, "PhoneBoundAt"); err != nil {
			return err
		}
	}
	if !db.Migrator().HasIndex(entity.TableNameUser, "idx_users_phone") {
		if err := db.Migrator().CreateIndex(&entity.User{}, "Phone"); err != nil {
			return err
		}
	}
	return nil
}

func ensureUserWechatBindingSchemaForDriver(db *gorm.DB, driverName string) error {
	if db == nil {
		return nil
	}
	if !db.Migrator().HasTable(entity.TableNameUser) {
		return nil
	}

	normalizedDriver := strings.TrimSpace(strings.ToLower(driverName))
	if normalizedDriver == "" {
		normalizedDriver = strings.TrimSpace(strings.ToLower(db.Dialector.Name()))
	}

	if normalizedDriver == "sqlite" {
		if !db.Migrator().HasColumn(entity.TableNameUser, "wechat_id") {
			if err := db.Exec("ALTER TABLE users ADD COLUMN wechat_id varchar(128)").Error; err != nil {
				return err
			}
		}
		if !db.Migrator().HasColumn(entity.TableNameUser, "wechat_bound_at") {
			if err := db.Exec("ALTER TABLE users ADD COLUMN wechat_bound_at datetime").Error; err != nil {
				return err
			}
		}
		if !db.Migrator().HasIndex(entity.TableNameUser, "idx_users_wechat_id") {
			if err := db.Exec("CREATE UNIQUE INDEX idx_users_wechat_id ON users(wechat_id)").Error; err != nil {
				return err
			}
		}
		return nil
	}

	if !db.Migrator().HasColumn(entity.TableNameUser, "wechat_id") {
		if err := db.Migrator().AddColumn(&userWechatBindingSchema{}, "WechatID"); err != nil {
			return err
		}
	}
	if !db.Migrator().HasColumn(entity.TableNameUser, "wechat_bound_at") {
		if err := db.Migrator().AddColumn(&userWechatBindingSchema{}, "WechatBoundAt"); err != nil {
			return err
		}
	}
	if !db.Migrator().HasIndex(entity.TableNameUser, "idx_users_wechat_id") {
		if err := db.Migrator().CreateIndex(&entity.User{}, "WechatID"); err != nil {
			return err
		}
	}
	return nil
}

func ensureSMSVerificationSchema(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	return ensureSMSVerificationSchemaForDriver(db, db.Dialector.Name())
}

func ensureSMSVerificationSchemaForDriver(db *gorm.DB, driverName string) error {
	if db == nil {
		return nil
	}
	normalizedDriver := strings.TrimSpace(strings.ToLower(driverName))
	if normalizedDriver == "" {
		normalizedDriver = strings.TrimSpace(strings.ToLower(db.Dialector.Name()))
	}

	if !db.Migrator().HasTable(entity.TableNameSMSVerificationCode) {
		if normalizedDriver == "sqlite" {
			var legacyExists bool
			if err := db.Raw("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = ?)", "sms_verification_codes__legacy_scene").Scan(&legacyExists).Error; err != nil {
				return fmt.Errorf("inspect SMS migration shadow metadata: %w", err)
			}
			if legacyExists {
				var legacyHasRows bool
				if err := db.Raw("SELECT EXISTS(SELECT 1 FROM sms_verification_codes__legacy_scene LIMIT 1)").Scan(&legacyHasRows).Error; err != nil {
					return fmt.Errorf("inspect SMS migration shadow records: %w", err)
				}
				if legacyHasRows {
					return errors.New("unfinished SMS verification migration: primary is absent and legacy shadow retains records; manual recovery required; tables left unchanged")
				}
			}
		}
		return nil
	}

	if normalizedDriver == "sqlite" {
		needsScene := !db.Migrator().HasColumn(entity.TableNameSMSVerificationCode, "scene")
		needsIndex := !db.Migrator().HasIndex(entity.TableNameSMSVerificationCode, "idx_sms_verification_codes_scene")
		if !needsScene && !needsIndex {
			// An interrupted older rebuild can leave all records in the shadow.
			// Inspect only; recovery must be explicit and must preserve both tables.
			var legacyExists bool
			if err := db.Raw("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = ?)", "sms_verification_codes__legacy_scene").Scan(&legacyExists).Error; err != nil {
				return fmt.Errorf("inspect SMS migration shadow metadata: %w", err)
			}
			if legacyExists {
				var rows struct {
					PrimaryHasRows bool `gorm:"column:primary_has_rows"`
					LegacyHasRows  bool `gorm:"column:legacy_has_rows"`
				}
				if err := db.Raw("SELECT EXISTS(SELECT 1 FROM sms_verification_codes LIMIT 1) AS primary_has_rows, EXISTS(SELECT 1 FROM sms_verification_codes__legacy_scene LIMIT 1) AS legacy_has_rows").Scan(&rows).Error; err != nil {
					return fmt.Errorf("inspect SMS migration shadow records: %w", err)
				}
				if !rows.PrimaryHasRows && rows.LegacyHasRows {
					return errors.New("unfinished SMS verification migration: primary is empty and legacy shadow retains records; manual recovery required; both tables preserved")
				}
			}
			return nil
		}
		return withSQLiteSMSMigrationBoundary(db, func(tx *gorm.DB) error {
			if !tx.Migrator().HasColumn(entity.TableNameSMSVerificationCode, "scene") {
				statements := []string{
					"ALTER TABLE sms_verification_codes RENAME TO sms_verification_codes__legacy_scene",
					"CREATE TABLE sms_verification_codes (`id` integer PRIMARY KEY AUTOINCREMENT,`phone` varchar(32) NOT NULL,`scene` varchar(32) NOT NULL DEFAULT '',`code_hash` char(64) NOT NULL,`status` varchar(32) NOT NULL,`expires_at` datetime NOT NULL,`consumed_at` datetime,`request_ip` varchar(64),`created_at` datetime,`updated_at` datetime)",
					"INSERT INTO sms_verification_codes (`id`,`phone`,`scene`,`code_hash`,`status`,`expires_at`,`consumed_at`,`request_ip`,`created_at`,`updated_at`) SELECT `id`,`phone`,'' AS `scene`,`code_hash`,`status`,`expires_at`,`consumed_at`,`request_ip`,`created_at`,`updated_at` FROM sms_verification_codes__legacy_scene",
					"DROP TABLE sms_verification_codes__legacy_scene",
				}
				for _, statement := range statements {
					if err := tx.Exec(statement).Error; err != nil {
						return err
					}
				}
			}
			if !tx.Migrator().HasIndex(entity.TableNameSMSVerificationCode, "idx_sms_verification_codes_scene") {
				return tx.Exec("CREATE INDEX idx_sms_verification_codes_scene ON sms_verification_codes(scene)").Error
			}
			return nil
		})
	}

	if !db.Migrator().HasColumn(entity.TableNameSMSVerificationCode, "scene") {
		if err := db.Migrator().AddColumn(&entity.SMSVerificationCode{}, "Scene"); err != nil {
			return err
		}
	}
	if !db.Migrator().HasIndex(entity.TableNameSMSVerificationCode, "idx_sms_verification_codes_scene") {
		if err := db.Migrator().CreateIndex(&entity.SMSVerificationCode{}, "Scene"); err != nil {
			return err
		}
	}
	return nil
}

// billingQuestionTextBackfilledKey 记录历史账单的题目回溯只跑过一次。
const billingQuestionTextBackfilledKey = "billing_question_text_backfilled"

// billingQuestionTextBackfillBatchSize 控制回溯时的批大小，避免一次性把整表读进内存。
const billingQuestionTextBackfillBatchSize = 500

// billingQuestionTextMaxLength 是 question_text 列允许的最大字符数。
// 注意是「字符数」：varchar(512) 在 MySQL 下按字符计数。
const billingQuestionTextMaxLength = 512

// ensureBillingQuestionTextSchema 为账单表补上 question_text 列，
// 并把历史账单里 URL 编码在 unit_price_snapshot 中的题目解码后回填一次。
//
// 用 system_settings 标记保证只跑一次；中途失败不会写标记，下次启动会继续。
//
// 建列失败会返回错误（结构性故障必须让人看到）；但**回溯失败只记录日志**：
// 题目回填只是搜索增强，不能因为它让整个服务起不来。
func ensureBillingQuestionTextSchema(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	if !db.Migrator().HasTable(entity.TableNameBillingRecord) {
		return nil
	}

	if !db.Migrator().HasColumn(&entity.BillingRecord{}, "question_text") {
		if err := db.Migrator().AddColumn(&entity.BillingRecord{}, "QuestionText"); err != nil {
			return err
		}
	}

	if billingQuestionTextBackfillDone(db) {
		return nil
	}

	if err := safeBackfillBillingQuestionText(db); err != nil {
		logger.SysLog(fmt.Sprintf("账单题目回溯失败（不影响启动，将保留在下次启动重试）：%v", err))
		return nil
	}
	if err := markBillingQuestionTextBackfilled(db); err != nil {
		logger.SysLog(fmt.Sprintf("写入账单题目回溯标记失败（下次启动会重新回溯）：%v", err))
	}
	return nil
}

// safeBackfillBillingQuestionText 在回溯外面兜一层 recover。
// 历史快照格式不可控，任何一条脏数据都不应该让服务反复崩溃重启。
func safeBackfillBillingQuestionText(db *gorm.DB) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("panic: %v", recovered)
		}
	}()
	return backfillBillingQuestionText(db)
}

func billingQuestionTextBackfillDone(db *gorm.DB) bool {
	if !db.Migrator().HasTable(entity.TableNameSystemSetting) {
		return false
	}
	var setting entity.SystemSetting
	// key 是 MySQL/MariaDB 的保留字，必须让 GORM 生成带反引号的标识符（见 map 条件）。
	if err := db.Where(map[string]any{"key": billingQuestionTextBackfilledKey}).First(&setting).Error; err != nil {
		return false
	}
	return strings.TrimSpace(setting.Value) == "1"
}

func markBillingQuestionTextBackfilled(db *gorm.DB) error {
	_ = db.Where(map[string]any{"key": billingQuestionTextBackfilledKey}).Delete(&entity.SystemSetting{}).Error
	return db.Create(&entity.SystemSetting{
		Key:   billingQuestionTextBackfilledKey,
		Value: "1",
	}).Error
}

// backfillBillingQuestionText 分批把历史账单的题目从快照里解出来写进新列。
// 使用主键游标 id > lastID 分页，确保整批存在无法解析的脏快照时也不会提前中止或重复扫描。
func backfillBillingQuestionText(db *gorm.DB) error {
	if db == nil {
		return fmt.Errorf("账单题目回溯：数据库未初始化")
	}

	var lastID int32
	for {
		var rows []entity.BillingRecord
		err := db.Session(&gorm.Session{NewDB: true}).
			Select("id, unit_price_snapshot, question_text").
			Where("id > ? AND (question_text IS NULL OR question_text = '') AND unit_price_snapshot LIKE ?", lastID, "%question=%").
			Order("id asc").
			Limit(billingQuestionTextBackfillBatchSize).
			Find(&rows).Error
		if err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "no such table") {
				return nil
			}
			return err
		}
		if len(rows) == 0 {
			return nil
		}

		advanced := false
		for _, row := range rows {
			if row.ID > lastID {
				lastID = row.ID
				advanced = true
			}
			question := service.ExtractBillingSnapshotField(row.UnitPriceSnapshot, "question")
			if question == "" {
				continue
			}
			// 必须按「字符数」而不是字节数截断：
			// question 多为中文，len() 是字节长度，直接切 []rune 会越界 panic。
			question = truncateRunes(question, billingQuestionTextMaxLength)
			if updateErr := db.Session(&gorm.Session{NewDB: true}).Model(&entity.BillingRecord{}).
				Where("id = ?", row.ID).
				Update("question_text", question).Error; updateErr != nil {
				return updateErr
			}
		}

		if !advanced || len(rows) < billingQuestionTextBackfillBatchSize {
			return nil
		}
	}
}

// truncateRunes 按字符数截断字符串，返回值不会破坏多字节字符。
func truncateRunes(value string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(value)
	if len(runes) <= maxRunes {
		return value
	}
	return string(runes[:maxRunes])
}

// ensureAIModelPriceSchema 为历史价格表补上新增列。
// GORM 的 AutoMigrate 会处理新列，但旧库上先手动兜底可以避免
// 「列缺失 → 查询报错 → 计费整体失败」；已存在时是空操作。
func ensureAIModelPriceSchema(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	if !db.Migrator().HasTable(entity.TableNameAIModelPrice) {
		return nil
	}

	columns := []struct {
		field string
		name  string
	}{
		{field: "CacheWritePrice", name: "cache_write_price"},
		{field: "Multiplier", name: "multiplier"},
		{field: "ContextWindowTokens", name: "context_window_tokens"},
	}

	for _, column := range columns {
		if db.Migrator().HasColumn(entity.TableNameAIModelPrice, column.name) {
			continue
		}
		if err := db.Migrator().AddColumn(&entity.AIModelPrice{}, column.field); err != nil {
			return err
		}
	}

	// 历史行补默认倍率 1，避免出现 0 倍率导致"命中价格却按 0 计费"。
	return db.Model(&entity.AIModelPrice{}).
		Where("multiplier IS NULL OR multiplier <= 0").
		Update("multiplier", 1).Error
}

// moneyColumn 描述一个需要按 6 位小数存储的金额列。
type moneyColumn struct {
	Table  string
	Field  string // Go 结构体字段名（供 Migrator().AlterColumn 使用）
	Column string // 数据库 snake_case 列名（供 HasColumn / ColumnTypes 比对使用）
}

// ensureMoneyPrecisionSchema 把历史 decimal(18,2) 金额列扩宽到 decimal(18,6)。
//
// 背景：余额与账务金额改为 6 位小数后，单次 AI 调用可能只有 0.000062 元，
// 若列本身仍是 2 位精度（MySQL 的 DECIMAL 会真实截断），这些扣费会被抹成 0。
// SQLite 只有 NUMERIC 亲和性、不做定标截断，且 AutoMigrate 会顺带改写建表语句，
// 因此这里只对真正会截断的驱动做显式迁移。
func ensureMoneyPrecisionSchema(db *gorm.DB) error {
	return ensureMoneyPrecisionSchemaWithOptions(db, false)
}

func ensureMoneyPrecisionSchemaWithOptions(db *gorm.DB, skipAccessTokenQuotaLimit bool) error {
	if db == nil {
		return nil
	}

	normalizedDriver := strings.TrimSpace(strings.ToLower(db.Dialector.Name()))
	if normalizedDriver == "sqlite" || normalizedDriver == "" {
		return nil
	}

	columns := []moneyColumn{
		{Table: entity.TableNameUser, Field: "Balance", Column: "balance"},
		{Table: entity.TableNameBillingRecord, Field: "BalanceBefore", Column: "balance_before"},
		{Table: entity.TableNameBillingRecord, Field: "BalanceAfter", Column: "balance_after"},
		{Table: entity.TableNameAccessToken, Field: "TotalQuotaLimit", Column: "total_quota_limit"},
		{Table: entity.TableNameAccessToken, Field: "TotalAmountUsed", Column: "total_amount_used"},
		{Table: entity.TableNameRechargeOrder, Field: "Amount", Column: "amount"},
	}

	for _, item := range columns {
		if skipAccessTokenQuotaLimit && item.Table == entity.TableNameAccessToken && item.Column == "total_quota_limit" {
			continue
		}
		narrow, err := moneyColumnNeedsWidening(db, item)
		if err != nil {
			return err
		}
		if !narrow {
			continue
		}
		if err := alterMoneyColumn(db, item); err != nil {
			return err
		}
		logger.SysLog(fmt.Sprintf("已将 %s.%s 的金额精度扩展到 6 位小数", item.Table, item.Column))
	}
	return nil
}

// moneyColumnNeedsWidening 只在列的小数位不足 6 位时才返回 true，
// 避免每次启动都对大表做一次 MODIFY COLUMN。
func moneyColumnNeedsWidening(db *gorm.DB, item moneyColumn) (bool, error) {
	colName := strings.TrimSpace(item.Column)
	if colName == "" {
		colName = strings.TrimSpace(item.Field)
	}
	if !db.Migrator().HasTable(item.Table) || !db.Migrator().HasColumn(item.Table, colName) {
		return false, nil
	}

	columnTypes, err := db.Migrator().ColumnTypes(item.Table)
	if err != nil {
		return false, err
	}
	for _, columnType := range columnTypes {
		if !strings.EqualFold(columnType.Name(), colName) {
			continue
		}
		return moneyColumnTypeNeedsWidening(columnType), nil
	}
	return false, nil
}

func isDecimalDatabaseType(databaseType string) bool {
	normalized := strings.ToLower(strings.TrimSpace(databaseType))
	return normalized == "decimal" || strings.HasPrefix(normalized, "decimal(") ||
		normalized == "numeric" || strings.HasPrefix(normalized, "numeric(")
}

func moneyColumnTypeNeedsWidening(columnType gorm.ColumnType) bool {
	if columnType == nil {
		return false
	}
	dbType := columnType.DatabaseTypeName()
	fullType, hasFullType := columnType.ColumnType()
	if isDecimalDatabaseType(dbType) || (hasFullType && isDecimalDatabaseType(fullType)) {
		if precision, scale, ok := columnType.DecimalSize(); ok && precision > 0 {
			return scale < util.MoneyPrecision
		}
	}
	if hasFullType {
		if scale, ok := parseDecimalScale(fullType); ok {
			return scale < util.MoneyPrecision
		}
	}
	if scale, ok := parseDecimalScale(dbType); ok {
		return scale < util.MoneyPrecision
	}
	return false
}

// parseDecimalScale 从 "decimal(18,2)" / "numeric(18,2)" 这类类型名里取出小数位数。
func parseDecimalScale(databaseType string) (int, bool) {
	normalized := strings.ToLower(strings.TrimSpace(databaseType))
	open := strings.Index(normalized, "(")
	closeIdx := strings.Index(normalized, ")")
	if (!strings.HasPrefix(normalized, "decimal") && !strings.HasPrefix(normalized, "numeric")) || open < 0 || closeIdx < open {
		return 0, false
	}

	parts := strings.Split(normalized[open+1:closeIdx], ",")
	if len(parts) != 2 {
		return 0, false
	}
	scale, err := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err != nil {
		return 0, false
	}
	return scale, true
}

func alterMoneyColumn(db *gorm.DB, item moneyColumn) error {
	var model any
	switch item.Table {
	case entity.TableNameUser:
		model = &entity.User{}
	case entity.TableNameBillingRecord:
		model = &entity.BillingRecord{}
	case entity.TableNameAccessToken:
		model = &entity.AccessToken{}
	case entity.TableNameRechargeOrder:
		model = &entity.RechargeOrder{}
	default:
		return nil
	}
	field := strings.TrimSpace(item.Field)
	if field == "" {
		field = strings.TrimSpace(item.Column)
	}
	return db.Migrator().AlterColumn(model, field)
}

const clientRunLogBrowserIDTargetLength = 128

var (
	sqliteClientRunLogTableNamePattern = regexp.MustCompile("(?i)(CREATE\\s+TABLE\\s+(?:IF\\s+NOT\\s+EXISTS\\s+)?[`\"']?)client_run_logs([`\"']?)")
	sqliteClientRunLogBrowserIDPattern = regexp.MustCompile("(?i)([`\"']?browser_id[`\"']?\\s+varchar\\s*\\(\\s*)(\\d+)(\\s*\\))")
	varcharColumnLengthPattern         = regexp.MustCompile(`(?i)(?:var)?char(?:acter\s+varying)?\s*\(\s*(\d+)\s*\)`)
)

// ensureClientRunLogBrowserIDSchema 将存量库中的 client_run_logs.browser_id 从 varchar(64)
// 安全幂等地扩宽到 varchar(128)，与 extensionlogs.Session.Valid() 的 128 字符上限保持一致。
func ensureClientRunLogBrowserIDSchema(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	table := (entity.ClientRunLog{}).TableName()
	if !db.Migrator().HasTable(table) || !db.Migrator().HasColumn(table, "browser_id") {
		return nil
	}
	needsWidening, err := clientRunLogBrowserIDNeedsWidening(db, table)
	if err != nil || !needsWidening {
		return err
	}

	dialect := strings.ToLower(strings.TrimSpace(db.Dialector.Name()))
	switch dialect {
	case "mysql":
		if err := db.Exec("ALTER TABLE `" + table + "` MODIFY COLUMN `browser_id` varchar(128)").Error; err != nil {
			return fmt.Errorf("widen %s.browser_id on mysql: %w", table, err)
		}
	case "postgres":
		if err := db.Exec(`ALTER TABLE "` + table + `" ALTER COLUMN "browser_id" TYPE varchar(128)`).Error; err != nil {
			return fmt.Errorf("widen %s.browser_id on postgres: %w", table, err)
		}
	case "sqlite":
		if err := widenClientRunLogBrowserIDOnSQLite(db, table); err != nil {
			return err
		}
	default:
		return nil
	}
	logger.SysLog(fmt.Sprintf("已将 %s.browser_id 扩宽至 varchar(%d)", table, clientRunLogBrowserIDTargetLength))
	return nil
}

func clientRunLogBrowserIDNeedsWidening(db *gorm.DB, table string) (bool, error) {
	columnTypes, err := db.Migrator().ColumnTypes(table)
	if err != nil {
		return false, err
	}
	for _, columnType := range columnTypes {
		if !strings.EqualFold(columnType.Name(), "browser_id") {
			continue
		}
		if length, ok := columnType.Length(); ok && length > 0 {
			return length < clientRunLogBrowserIDTargetLength, nil
		}
		if fullType, ok := columnType.ColumnType(); ok {
			if length, ok := parseVarcharLength(fullType); ok {
				return length < clientRunLogBrowserIDTargetLength, nil
			}
		}
		if length, ok := parseVarcharLength(columnType.DatabaseTypeName()); ok {
			return length < clientRunLogBrowserIDTargetLength, nil
		}
		return false, nil
	}
	return false, nil
}

func parseVarcharLength(databaseType string) (int64, bool) {
	match := varcharColumnLengthPattern.FindStringSubmatch(strings.TrimSpace(databaseType))
	if len(match) != 2 {
		return 0, false
	}
	length, err := strconv.ParseInt(match[1], 10, 64)
	if err != nil || length <= 0 {
		return 0, false
	}
	return length, true
}

func widenClientRunLogBrowserIDOnSQLite(db *gorm.DB, table string) error {
	const tempTable = "client_run_logs__browser_id_widen"
	var createSQL string
	if err := db.Raw("SELECT sql FROM sqlite_master WHERE type = 'table' AND name = ?", table).Scan(&createSQL).Error; err != nil {
		return fmt.Errorf("inspect sqlite %s schema: %w", table, err)
	}
	if strings.TrimSpace(createSQL) == "" {
		return nil
	}
	widenedSQL := sqliteClientRunLogBrowserIDPattern.ReplaceAllString(createSQL, "${1}128${3}")
	if widenedSQL == createSQL {
		return nil
	}
	tempCreateSQL := sqliteClientRunLogTableNamePattern.ReplaceAllString(widenedSQL, "${1}"+tempTable+"${2}")
	if tempCreateSQL == widenedSQL {
		return fmt.Errorf("rewrite sqlite %s schema for widening failed", table)
	}

	var indexDDLs []string
	if err := db.Raw("SELECT sql FROM sqlite_master WHERE type = 'index' AND tbl_name = ? AND sql IS NOT NULL", table).Scan(&indexDDLs).Error; err != nil {
		return fmt.Errorf("inspect sqlite %s indexes: %w", table, err)
	}

	return db.Session(&gorm.Session{NewDB: true}).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("DROP TABLE IF EXISTS `" + tempTable + "`").Error; err != nil {
			return err
		}
		if err := tx.Exec(tempCreateSQL).Error; err != nil {
			return err
		}
		if err := tx.Exec("INSERT INTO `" + tempTable + "` SELECT * FROM `" + table + "`").Error; err != nil {
			return err
		}
		if err := tx.Exec("DROP TABLE `" + table + "`").Error; err != nil {
			return err
		}
		if err := tx.Exec("ALTER TABLE `" + tempTable + "` RENAME TO `" + table + "`").Error; err != nil {
			return err
		}
		for _, idxSQL := range indexDDLs {
			if strings.TrimSpace(idxSQL) == "" {
				continue
			}
			if err := tx.Exec(idxSQL).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// RegisterDB 注册数据库
// RegisterDB preserves the legacy entry while policy failures stop before migration.
func RegisterDB(config configs.Config) *gorm.DB {
	database, err := RegisterDBWithError(config)
	if err != nil {
		logger.FatalLog(err)
	}
	return database
}

// openMySQLDialector 是生产唯一的 MySQL/MariaDB dialector 构造点。
//
// 为什么必须显式 DisableWithReturning —— 一个真实的重复加款漏洞：
//
// gorm.io/driver/mysql@v1.6.0 在 `SELECT VERSION()` 含 "MariaDB" 且版本 ≥10.5 时
// 会给 Create/Update/Delete 子句追加 `RETURNING`（mysql.go:135-183）。MariaDB 的
// `INSERT ... ON DUPLICATE KEY UPDATE pk=pk RETURNING pk` **撞键时仍然返回一行**，
// 而 gorm 一旦发现子句里有 RETURNING 就走 `QueryContext + Scan`
// （gorm callbacks/create.go:80-106），把「扫描到的行数」当成 RowsAffected。
//
// 后果落在资金路径上：`clause.OnConflict{DoNothing: true}` 的幂等判据本来是
// 「RowsAffected==1 才算首次入账」，而 MariaDB 上**重投也能拿到 1**
// （实测 11.4.13：单行 first=1 replay=1）⇒ 网关重投会被判成首次入账 ⇒ 二次加款。
// 关掉 RETURNING 后回到服务器原生语义（原生 ROW_COUNT() = 1 / 0），判定恢复正确。
//
// 影响面核实（实测，非推断）：
//   - 全仓没有任何 `clause.Returning` / `Returning{...}` 使用者，dao 生成代码里的
//     `Returning()` 方法零调用方 ⇒ 关掉不会让谁拿不到返回值。
//   - 自增主键改走 `LastInsertId()` 回填（callbacks/create.go:142-151），首次插入
//     照常拿到 ID。
//   - MySQL 8.0 **不受影响**：`checkVersion(..., "10.5")` 只在
//     `strings.Contains(ServerVersion, "MariaDB")` 分支里被调用，8.0.46 实测
//     dry-run SQL 不含 RETURNING。
func openMySQLDialector(normalizedDSN string) gorm.Dialector {
	return mysql.New(mysql.Config{
		DSN:                  normalizedDSN,
		DisableWithReturning: true,
	})
}

func registerPreparedDB(config configs.Config, plan adminBootstrapPlan) *gorm.DB {
	once.Do(func() {
		var err error
		var conn gorm.Dialector
		database := config.Database
		if database.Driver == "sqlite" {
			path, memory, err := sqliteFilesystemPath(database.Path)
			if err != nil {
				logger.FatalLog(err)
				return
			}
			if !memory {
				if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
					logger.FatalLog(fmt.Errorf("create database directory: %w", err))
					return
				}
			}
			conn = sqliteQuietDialector{Dialector: sqlite.Open(sqliteProductionDSN(database.Path))}
		} else {
			conn = ServerDialector(database)
		}
		logger.SysLog("数据库驱动：" + database.Driver)
		prepareStmt := database.Driver == "mysql"
		db, err = gorm.Open(conn, &gorm.Config{
			PrepareStmt: prepareStmt,
			Logger:      newDatabaseLogger(),
		})
		if err != nil {
			logger.FatalLog(errors.New("数据库连接失败，请核对 SQL_DSN、数据库权限和服务状态"))
		}
		maxActive := 1
		WarnIfSQLiteStorage(db)
		if db.Dialector.Name() == "sqlite" {
			if err := configureSQLiteConnection(db, config.Database.Path); err != nil {
				logger.FatalLog(fmt.Errorf("configure sqlite connection fail: %w", err))
			}
		} else {
			poolSettings, poolErr := configureMySQLConnection(db, config.Database.MySQLPool)
			if poolErr != nil {
				logger.FatalLog(fmt.Errorf("configure database connection pool fail: %w", poolErr))
			}
			maxActive = poolSettings.MaxOpenConns
			logger.SysLog(fmt.Sprintf(database.Driver+" 连接池：最大连接=%d，最大空闲=%d，连接最长存活=%s，最大空闲时长=%s",
				poolSettings.MaxOpenConns, poolSettings.MaxIdleConns, poolSettings.ConnMaxLifetime, poolSettings.ConnMaxIdleTime))
		}
		databaseScheduler = dbqueue.NewScheduler(maxActive)
		managedPool := dbqueue.Wrap(db.ConnPool, databaseScheduler)
		db.ConnPool = managedPool
		db.Config.ConnPool = managedPool
		db.Statement.ConnPool = managedPool
		dao.SetDefault(db)
	})
	if err := validateExistingSQLiteBillingLookupIndex(db); err != nil {
		logger.FatalLog(err)
	}
	if db.Dialector.Name() == "postgres" {
		if err := runStartupMigration("migratePostgresCharColumnsToVarchar", func() error {
			return migratePostgresCharColumnsToVarchar(db)
		}); err != nil {
			logger.FatalLog(fmt.Errorf("migrate postgres char columns fail: %w", err))
		}
	}

	err := db.AutoMigrate(&entity.Tiku{})
	if err != nil {
		logger.FatalLog(fmt.Errorf("auto migrate fail: %w", err))
	}
	if err := db.AutoMigrate(&entity.TikuAnswerEvidence{}); err != nil {
		logger.FatalLog(fmt.Errorf("auto migrate tiku answer evidence fail: %w", err))
	}

	if err := ensureUserPhoneBindingSchema(db); err != nil {
		logger.FatalLog(fmt.Errorf("prepare user phone binding schema fail: %w", err))
	}

	err = db.AutoMigrate(&entity.User{})
	if err != nil {
		logger.FatalLog(fmt.Errorf("auto migrate fail: %w", err))
	}

	// register_ip 必须在 users 表存在之后补列；回填依赖 logs 表，失败只记日志。
	if err := runStartupMigration("ensureUserRegisterIPSchema", func() error { return ensureUserRegisterIPSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare user register ip schema fail: %w", err))
	}

	err = db.AutoMigrate(&entity.Log{})
	if err != nil {
		logger.FatalLog(fmt.Errorf("auto migrate fail: %w", err))
	}

	err = db.AutoMigrate(&entity.SearchAccountConfig{})
	if err != nil {
		logger.FatalLog(fmt.Errorf("auto migrate fail: %w", err))
	}

	err = db.AutoMigrate(&entity.AISearchConfig{})
	if err != nil {
		logger.FatalLog(fmt.Errorf("auto migrate fail: %w", err))
	}

	// Create the marker table before repairing legacy quotas, but repair access_tokens
	// before its AutoMigrate can convert the column to DECIMAL(18,6) on MySQL.
	if err := db.AutoMigrate(&entity.SystemSetting{}); err != nil {
		logger.FatalLog(fmt.Errorf("auto migrate system settings fail: %w", err))
	}
	if err := service.MigrateSearchChannelsWithDB(db); err != nil {
		logger.FatalLog(fmt.Errorf("migrate search channels: %w", err))
	}
	if err := runStartupMigration("ensureAgreementSchema", func() error { return EnsureAgreementSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare agreement schema fail: %w", err))
		return nil
	}
	if err := runStartupMigration("ensureDefaultAgreementRelease", func() error { return EnsureDefaultAgreementRelease(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("initialize default agreement release fail: %w", err))
		return nil
	}
	// Historical invalid quota must never be silently converted to unlimited.
	preserveDisabledInvalidQuota := false
	if err := runStartupMigration("ensureAccessTokenQuotaLimitData", func() error {
		var inspectErr error
		preserveDisabledInvalidQuota, inspectErr = inspectAccessTokenQuotaLimitData(db)
		return inspectErr
	}); err != nil {
		logger.FatalLog(fmt.Errorf("validate access token quota fail; preserve data for manual recovery: %w", err))
	}

	if err := ensureSMSVerificationSchema(db); err != nil {
		logger.FatalLog(fmt.Errorf("prepare sms verification schema fail: %w", err))
	}
	if err := runStartupMigration("ensureCaptchaTokenSchema", func() error { return ensureCaptchaTokenSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare captcha token schema fail: %w", err))
	}
	if err := runStartupMigration("migrateScriptVersionSchema", func() error { return migrateScriptVersionSchema(db) }); err != nil {
		logger.FatalLog(err)
	}

	accountDomainModels := []any{
		&entity.SystemSetting{},
		&entity.PriceRule{},
		&entity.PaymentMethod{},
		&entity.RechargeOrder{},
		&entity.IdempotencyRecord{},
		&entity.BillingRecord{},
		// ai_model_architectures（模型绑定）已移除：旧库中的表保留但不再由 AutoMigrate 管理。
		&entity.AIModelPrice{},
		&entity.SMSVerificationCode{},
		&entity.CaptchaChallenge{},
		&entity.CaptchaToken{},
		// 归属地查询结果的持久化缓存（节省按积分计费的 UAPI 调用）。
		&entity.LocationCache{},
		&entity.Ticket{},
		&entity.TicketAppealProof{},
		&entity.TicketMessage{},
		&entity.TicketNotification{},
		&entity.TicketRefund{},
		&entity.TicketRefundOrderLine{},
		&entity.TicketRefundLedger{},
		&entity.TicketRefundProof{},
		&entity.RefundPayoutQrMemory{},
		&entity.RefundPayoutQrBinding{},
		&entity.RefundPayoutQrChallenge{},
		&entity.AIOCRCache{},
		&entity.AIOCRCacheSequence{},
		&entity.UserScript{},
		&entity.ScriptAddressReservation{},
		&entity.ScriptExchangeToken{},
		&entity.ScriptRunSession{},
		&entity.ScriptEscrow{},
		&entity.ScriptEscrowEntry{},
		&entity.ScriptEscrowWork{},
		&entity.ScriptActivationEntitlement{},
		&entity.ScriptActivationRecord{},
		&entity.ScriptSubsidizedUsage{},
		&entity.ClientRunLog{},
		&entity.AuxDevice{},
		&entity.AuxFirmwareVersion{},
		&entity.AuxDeviceUsageLog{},
	}
	// Keep the historical quota column byte-for-byte when its disabled values
	// cannot be converted. An additive column still lets ordinary Key queries
	// and the new script Key path coexist on that older token schema.
	if !preserveDisabledInvalidQuota {
		accountDomainModels = append([]any{&entity.AccessToken{}}, accountDomainModels...)
	} else if err := ensureScriptKeyLinkOnPreservedQuotaSchema(db); err != nil {
		logger.FatalLog(fmt.Errorf("prepare script Key link without changing quota: %w", err))
	}
	err = autoMigrateAccountDomainWithBillingLookupIndex(db, accountDomainModels)
	if err != nil {
		logger.FatalLog(fmt.Errorf("auto migrate fail: %w", err))
	}
	if err := runStartupMigration("backfillScriptAddressReservations", func() error { return service.BackfillScriptAddressReservationsWithDB(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("backfill script address reservations: %w", err))
	}
	if err := service.PauseLegacyScriptLinks(db); err != nil {
		logger.FatalLog(fmt.Errorf("pause legacy script links: %w", err))
	}
	if err := runStartupMigration("ensureAuxDeviceAndBootstrapV2Schema", func() error { return ensureAuxDeviceAndBootstrapV2Schema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare aux device and bootstrap v2 schema fail: %w", err))
	}
	if err := runStartupMigration("ensureAIOCRCacheIDs", func() error { return ensureAIOCRCacheIDs(db) }); err != nil {
		logger.SysLog(fmt.Sprintf("OCR 缓存 ID 回填失败（不影响启动，将在下次启动重试）：%v", err))
	}

	if err := runStartupMigration("ensureBillingRecordIndexes", func() error { return ensureBillingRecordIndexes(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare billing record indexes fail: %w", err))
	}

	if err := ensureSQLiteBillingLookupIndex(db); err != nil {
		logger.FatalLog(err)
	}

	if err := runStartupMigration("ensureLargeTableQueryIndexes", func() error { return ensureLargeTableQueryIndexes(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare large table query indexes fail: %w", err))
	}
	if err := runStartupMigration("ensureConsoleListIndexes", func() error { return ensureConsoleListIndexes(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare console list indexes fail: %w", err))
	}

	if err := runStartupMigration("ensureAuditCorrelationSchema", func() error { return ensureAuditCorrelationSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare audit correlation schema fail: %w", err))
	}

	// 敏感词打标：给 logs 补四列（flag / words / checked_at / error）。
	// 只建列不回填 —— 历史行没有检测结论，留空即「从未检测」，不能伪装成「检测通过」。
	// 无回填 ⇒ 无大表扫描，不存在「逐行扫大表」的性能风险。
	if err := runStartupMigration("ensureSensitiveWordSchema", func() error { return ensureSensitiveWordSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare sensitive word schema fail: %w", err))
	}

	// 敏感词缓存表：按文本哈希复用检测结论，避免同一文本反复外呼消耗 API 额度。
	// 只建表不迁移数据；表不可用时调用方 fail-open（直接外呼），不阻断答题。
	if err := runStartupMigration("ensureSensitiveWordCacheSchema", func() error { return ensureSensitiveWordCacheSchema(db) }); err != nil {
		logger.SysWarn("敏感词检测记录的缓存结构暂不可用，已保留现有记录，下次启动将重试修复")
	}

	if err := runStartupMigration("ensureMoneyPrecisionSchema", func() error {
		return ensureMoneyPrecisionSchemaWithOptions(db, preserveDisabledInvalidQuota)
	}); err != nil {
		logger.FatalLog(fmt.Errorf("prepare money precision schema fail: %w", err))
	}

	if err := runStartupMigration("ensureClientRunLogBrowserIDSchema", func() error {
		return ensureClientRunLogBrowserIDSchema(db)
	}); err != nil {
		logger.FatalLog(fmt.Errorf("prepare client run log browser_id schema fail: %w", err))
	}

	if err := runStartupMigration("ensureAIModelPriceSchema", func() error { return ensureAIModelPriceSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare ai model price schema fail: %w", err))
	}

	if err := runStartupMigration("ensureBillingQuestionTextSchema", func() error { return ensureBillingQuestionTextSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare billing question text schema fail: %w", err))
	}

	// 账单来源 IP（供账单明细展示归属地）。历史行无法回溯，只建列。
	if err := runStartupMigration("ensureBillingClientIPSchema", func() error { return ensureBillingClientIPSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare billing client ip schema fail: %w", err))
	}

	// 账单搜索模式（深度思考 / 普通搜索），供账单明细与账单流水展示。历史行只建列。
	if err := runStartupMigration("ensureBillingSearchModeSchema", func() error { return ensureBillingSearchModeSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare billing search mode schema fail: %w", err))
	}
	if err := runStartupMigration("ensureScriptPriceMultiplierSchema", func() error { return ensureScriptPriceMultiplierSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare script answer price schema fail: %w", err))
	}
	// 会话撤销原因（2026-11-17）：「我的脚本」通知区要靠它区分「心跳中断」
	// 与「用户自己关闭」。缺列不会让任何查询报错（本列只读不参与 WHERE），
	// 但会让通知区对所有撤销都只能说「已撤销」—— 属于「静默失去诊断能力」，
	// 因此与其它结构性列一样按 Fatal 处理，宁可启动失败也不带病上线。
	if err := runStartupMigration("ensureScriptRunSessionRevokeReasonSchema", func() error {
		return ensureScriptRunSessionRevokeReasonSchema(db)
	}); err != nil {
		logger.FatalLog(fmt.Errorf("prepare script run session revoke reason schema fail: %w", err))
	}
	// 远程自毁指令标记（2026-12-06）：撤销应答路径靠它区分「管理员撤销」与
	// 「带自毁指示的销毁」。缺列会让客户端只失效不自删 —— 功能静默不生效，
	// 与撤销原因列同一处置：Fatal，不带病上线。
	if err := runStartupMigration("ensureScriptRunSessionDestroyRequestSchema", func() error {
		return ensureScriptRunSessionDestroyRequestSchema(db)
	}); err != nil {
		logger.FatalLog(fmt.Errorf("prepare script run session destroy request schema fail: %w", err))
	}

	// 邀请码与充值返佣：建 referral_invites / referral_rebates 表，并给 users 补归因两列。
	// 结构性失败 FATAL（要让人看见）；标记写失败只记日志，下次启动幂等重跑。
	if err := runStartupMigration("ensureReferralSchema", func() error { return ensureReferralSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare referral schema fail: %w", err))
	}

	// 评价返现：建四张表，并给 users 补 gift_balance（赠金来源标记）。
	// 结构性失败 FATAL（要让人看见）；标记写失败只记日志，下次启动幂等重跑。
	if err := runStartupMigration("ensureReviewRebateSchema", func() error { return ensureReviewRebateSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare review rebate schema fail: %w", err))
	}

	// 工单图片附件：只建新表 ticket_attachments，不动 tickets / ticket_messages，
	// 也没有数据回填。结构性失败 FATAL；标记写失败只记日志，下次启动幂等重跑。
	if err := runStartupMigration("ensureTicketAttachmentSchema", func() error { return ensureTicketAttachmentSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare ticket attachment schema fail: %w", err))
	}

	// 工单多类型（69-*.md §3）：给 tickets 补 origin / category / context 三列。
	// 关键是**存量回填 origin='user'** —— 列的 default 只作用于插入，已有行会落空串，
	// 不回填则按 origin 过滤会漏掉全部历史工单。结构性失败 FATAL（缺列=静默漏单）；
	// 数据类回填失败只记日志、不写标记，下次启动重试。
	if err := runStartupMigration("ensureTicketTypeSchema", func() error { return ensureTicketTypeSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare ticket type schema fail: %w", err))
	}

	// 退款工单合并（T-209）：给 ticket_refunds 补 ticket_id 关联列，
	// 并给存量退款补建壳工单，让历史退款也出现在工单列表里。
	// 必须在 ensureTicketTypeSchema 之后 —— 壳工单要用 category/origin 两列。
	if err := runStartupMigration("ensureTicketRefundTicketSchema", func() error {
		return ensureTicketRefundTicketSchema(db)
	}); err != nil {
		logger.FatalLog(fmt.Errorf("prepare ticket refund ticket schema fail: %w", err))
	}

	// 额度周期（P14）：只建叠加层 access_token_quota_epochs（含唯一 (token_id, epoch)）。
	// 不动 access_tokens.total_amount_used —— 它是历史累计，永不清零。
	// 没有 epoch 行的老令牌天然是「从未重置」，无需回填。
	if err := runStartupMigration("ensureAccessTokenQuotaEpochSchema", func() error { return ensureAccessTokenQuotaEpochSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare access token quota epoch schema fail: %w", err))
	}

	// 充值阶梯赠送：建 recharge_promotion_grants（赠送发放账本，recharge_order_id 唯一）。
	// 发放由配置档位决定，账本结构始终准备就绪。
	// 必须排在 ensureReviewRebateSchema 之后 —— 它依赖 users.gift_balance 已存在。
	if err := runStartupMigration("ensureRechargePromotionSchema", func() error { return ensureRechargePromotionSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare recharge promotion schema fail: %w", err))
	}

	// 双桶钱包拆账（用户 2026-11-09 选方案 A）：把旧模型累加出来的 gift_balance 清零。
	// 旧模型下 gift_balance 是「累计发放额」（只增不减），新模型下它是**可用余额**，
	// 不清零等于让用户凭历史计数器重复消费。balance（充值本金）不动。
	// 必须排在 ensureReviewRebateSchema 之后（依赖 gift_balance 列已存在）；
	// 数据类失败只记日志不阻断启动，一次性标记保证只跑一次。
	if err := runStartupMigration("ensureWalletBucketSplitSchema", func() error { return ensureWalletBucketSplitSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare wallet bucket split fail: %w", err))
	}

	// 账单分桶列：gift_charged / principal_charged。
	// 双桶模型下「可退金额」只能由已消耗本金决定，这两列是唯一可靠来源。
	// 只建列不回填（历史行没有分桶信息，无法还原）。
	if err := runStartupMigration("ensureBillingWalletSplitSchema", func() error { return ensureBillingWalletSplitSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare billing wallet split fail: %w", err))
	}

	// 支付已入账唯一事件：建 payment_events（order_no 唯一），并按 paid_at 回填历史订单。
	// 这是充值加款幂等的锚点 —— 订单被改成 refunded 后，旧成功回调也不会再加款。
	// 结构性失败 FATAL；回填失败只记日志、不写标记，下次启动重试。
	if err := runStartupMigration("ensurePaymentEventSchema", func() error { return ensurePaymentEventSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare payment event schema fail: %w", err))
	}

	// 黑名单（46-黑名单设计.md §2.3）：建 blacklist_entries / blacklist_hits 两张表 + 索引。
	// 与开关解耦：blacklist_enabled 默认 false，表照建，运营打开开关时结构已就位。
	// 没有数据回填，也不 DROP TABLE。结构性失败 FATAL；标记写失败只记日志（下次幂等重跑）。
	if err := runStartupMigration("ensureBlacklistSchema", func() error { return ensureBlacklistSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare blacklist schema fail: %w", err))
	}

	// 两套登录限流（45-*.md §0.1.4）：建 login_attempts（scope+subject_key 复合主键）。
	// 与开关解耦：login_rate_limit_enabled 默认 true，但普通模式可关闭；表照建。
	// 管理员入口（ip 维度）不可关闭，也没有对应的 enabled 键。
	if err := runStartupMigration("ensureLoginAttemptSchema", func() error { return ensureLoginAttemptSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare login attempt schema fail: %w", err))
	}

	// 绑定记录表（18-*.md §7.2 / 44-*.md §1.2）：建 user_binding_records。
	// 这张表是「注销保留区 + 二次注册判定 + 换绑追缴」三者的共同前置。
	// 关键列 release_reason（rebind/closure/admin 二分类）与 release_source（操作来源）
	// 是两个字段，不能合并 —— 合并会让 19 号的四个开关静默退化成一个。
	// 结构性失败 FATAL（缺列等于核心需求静默失效）；数据类回填失败只记日志。
	// 必须排在 users AutoMigrate 之后：它要读 users.phone / wechat_id 做活跃绑定回填。
	if err := runStartupMigration("ensureUserBindingRecordSchema", func() error { return ensureUserBindingRecordSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare user binding record schema fail: %w", err))
	}

	// source-aware 归属地缓存使用新表，旧表保留以兼容 SQLite 和回滚；
	// 回填失败只记日志，下一次启动会因未写标记而重试。
	if err := runStartupMigration("ensureLocationCacheEntriesSchema", func() error { return ensureLocationCacheEntriesSchema(db) }); err != nil {
		logger.SysLog(fmt.Sprintf("归属地缓存迁移失败（不影响启动）：%v", err))
	}

	// IP 段归属表（task_doc/71）。它让「一次上游查询覆盖一整段」真正生效：
	// 段内后续 IP 由区间查询命中，不再各自调一次计费接口。
	//
	// 与归属地缓存不同，这里失败**不静默**：表缺失会让段命中永久失效，
	// 表现为「每个 IP 都重新计费」，是很难从日志看出来的慢性成本问题。
	if err := runStartupMigration("ensureIPSegmentSchema", func() error { return ensureIPSegmentSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("initialize IP 段归属: %w", err))
		return nil
	}

	// 用户归档字段（task_doc/76 §3.2.2 / task_doc/77）：软删除 + 归档原因。
	// 与 IP 段同理，失败不静默 —— users 加不上 deleted_at 会让「删除用户」
	// 仍然物理删，而这正是本需求要消灭的行为。
	//
	// ⚠️ 这一块必须**独立**于上面的 IP 段迁移，不能写在它的 error 分支里。
	// 历史 bug（2026-11-11 由 CI 根因排查发现）：它曾被误放在
	// `if err := runStartupMigration("ensureIPSegmentSchema", ...); err != nil {` 的
	// 大括号内部，导致只有 IP 段迁移**失败**时才补 users 归档列。
	// 生产上 IP 段迁移通常成功 ⇒ deleted_at 列永不创建 ⇒ 用户软删除失效
	// （dao.User 查询不会附 deleted_at IS NULL，删了但还在列表里），
	// 而 ensureIPSegmentSchema 的成功静默掩盖了这一点，极难察觉。
	if err := runStartupMigration("ensureUserArchiveSchema", func() error { return ensureUserArchiveSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("initialize user archive: %w", err))
		return nil
	}

	// 题库 hash 迁移与 plat 列删除。两者都依赖 system_settings 表，
	// 因此必须放在上面的 AutoMigrate（含 SystemSetting）之后。
	// hash 失败仍只记日志；plat 仅在确认 MySQL 危险残留列时阻断启动。
	// 其它失败维持原来的日志/下次重试行为。
	if err := runStartupMigration("ensureTikuHashWithoutPlatSchema", func() error { return ensureTikuHashWithoutPlatSchema(db) }); err != nil {
		logger.SysLog(fmt.Sprintf("题库 hash 迁移失败（不影响启动）：%v", err))
	}
	if err := runStartupMigration("ensureTikuPlatColumnDropped", func() error { return ensureTikuPlatColumnDropped(db) }); err != nil {
		var guardErr *tikuPlatStartupGuardError
		if errors.As(err, &guardErr) && guardErr != nil {
			logger.FatalLog(fmt.Errorf("prepare tiku.plat writable schema fail: %w", err))
		}
		// 非确认旧列的迁移错误（包括包装的 panic）维持原来的日志/继续策略。
		logger.SysLog(fmt.Sprintf("tiku.plat 列删除失败（不影响启动）：%v", err))
	}

	// 题库软删除（归档）：补 deleted_at / archived_reason / archived_at / archived_by_user_id
	// 四列 + idx_tikus_deleted_at 索引（Q77-1，见 77-*.md §3.1 §11.3）。
	//
	// 结构性失败必须阻断启动：缺 deleted_at 列时 dao.Tiku 的每一条查询都会报错，
	// 等于题库整体不可用，带病启动只会在运行期变成一堆找不到原因的 500。
	// 本函数返回 *gorm.DB 而不是 error，因此照既有写法 FatalLog 后 return nil
	// （FatalLog 内部 os.Exit(1)，return nil 只是让控制流对编译器/静态检查成立）。
	if err := runStartupMigration("ensureTikuArchiveSchema", func() error { return ensureTikuArchiveSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare tiku archive schema fail: %w", err))
		return nil
	}

	// 等级体系（Q75-3 / Q75-6 / Q75-7，94-*.md §2 C1）：
	// 建 user_levels / user_level_histories 两张表 + 给 users 补 level_id 列。
	//
	// 必须排在 users 的 AutoMigrate 之后：本迁移要先确认 users 存在才加列，
	// 否则空库首次启动会「建了等级表但没有落点」，而标记一旦写上就再也不会重跑。
	//
	// 结构性失败阻断启动：level_id 缺失时每一次等级评估都会静默降级，
	// 表现为「等级功能上线了但谁都不升级」，比直接启动失败更难发现。
	if err := runStartupMigration("ensureUserLevelSchema", func() error { return ensureUserLevelSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare user level schema fail: %w", err))
		return nil
	}

	// 充值阶梯赠送的可配置档位表（Q75-2，94-*.md §2 C2）。
	// 只建表、不写数据：表空表示不赠送，不回退到默认六档。
	if err := runStartupMigration("ensureRechargePromotionTierSchema", func() error { return ensureRechargePromotionTierSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare recharge promotion tier schema fail: %w", err))
		return nil
	}

	// ─────────────────────────────────────────────────────────────────────
	// 2026-11-13 批量落地的九张新表（task_doc 121 §4 / 122）。
	//
	// 顺序按依赖排，不按编号：
	//   1. 客户来源列（logs / access_tokens）—— 无依赖，最轻
	//   2. 公告 —— 无依赖，且失败可降级（见下）
	//   3. 异步任务 —— u-grant 的批次进度可选消费它，先建表
	//   4. 工单图片 blob —— 依赖 ticket_attachments 已存在（AutoMigrate 在更早处）
	//   5. 敏感图片双表 —— 额度表依赖 users，users 的 AutoMigrate 在更早处
	//   6. 风控双表 —— 无依赖；risk_rules 的种子数据在迁移内部写
	//
	// 失败策略严格按 121 §5 决策 2：
	//   - 结构性失败（建表/加列失败）→ FatalLog（缺表等于功能 100% 失效且无报错）
	//   - 唯一例外是公告：113 §4 要求「公告读不出来也不能影响搜题」，
	//     所以它用 SysLog 降级，与 ensureLocationCacheEntriesSchema 同类。
	// ─────────────────────────────────────────────────────────────────────

	// 调用来源 client_kind：logs 与 access_tokens 各加一列（107 Q11）。
	// 列检测型迁移：结构存在即完成，不写 system_settings 标记（121 决策 1 的 A 规则）。
	// 结构性失败必须 FATAL：缺列时「调用来源」判定会静默退化成恒 unknown。
	if err := runStartupMigration("ensureClientKindSchema", func() error { return EnsureClientKindSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare client kind schema fail: %w", err))
		return nil
	}

	// 公告（112 §4.3 / 113）。**这是九张表里唯一 fail-open 的**：
	// 公告读不出来时搜题必须照常，所以迁移失败只降级记日志，不阻断启动。
	if err := runStartupMigration("ensureAnnouncementSchema", func() error { return EnsureAnnouncementSchema(db) }); err != nil {
		logger.SysLog(fmt.Sprintf("公告表迁移失败（已按无公告降级，不影响搜题；下次启动会重试）：%v", err))
	}

	// 异步任务（Q12 / N3 共用表，121 §4.10）。
	if err := runStartupMigration("ensureAsyncTaskSchema", func() error { return EnsureAsyncTaskSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare async task schema fail: %w", err))
		return nil
	}

	// 工单图片去重（112 N1 → 117，121 §4.4 说明这是唯一含数据回填的一张）。
	// 迁移内部已区分：结构失败返回 error（这里 FATAL），回填失败只 SysLog 且不写标记。
	if err := runStartupMigration("ensureTicketAttachmentBlobSchema", func() error { return EnsureTicketAttachmentBlobSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare ticket attachment blob schema fail: %w", err))
		return nil
	}

	// 敏感图片检测缓存 + 每日额度（107 Q1 → 111 Q1-g，121 §4.1/§4.2）。
	// 额度表依赖 users 存在（外键语义），必须排在 users 的 AutoMigrate 之后 —— 本处已满足。
	if err := runStartupMigration("ensureSensitiveImageSchema", func() error { return EnsureSensitiveImageSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare sensitive image schema fail: %w", err))
		return nil
	}

	// 风控告警记录与规则（96 / 118 §2，121 §4.6/§4.7）。
	// 建表失败 FATAL；3 条欠款规则的种子写入失败在迁移内部只记 SysLog（表已建好，管理员可后台补）。
	if err := runStartupMigration("ensureRiskSchema", func() error { return EnsureRiskSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare risk schema fail: %w", err))
		return nil
	}

	// logs 的 (user_id, create_time) 复合索引 —— R3 impossible_travel 的时间序列前提。
	//
	// ⚠️ 与上面的建表迁移**失败语义不同**：索引缺失不会让功能失效（R3 仍能跑，
	// 只是退化成「取出全部行 + 内存排序」），所以这里**不 FATAL**，只把错误记进 SysLog。
	// 理由是「索引是性能优化，不该让服务起不来」；而表缺失会让功能静默消失，必须 FATAL。
	if err := ensureLogsUserTimeIndex(db); err != nil {
		logger.SysLog(fmt.Sprintf(
			"logs 复合索引创建失败（R3 判定仍可运行，但时间序列查询会变慢，下次启动重试）：%v", err))
	}

	// 失败登录流水表（R9 credential_stuffing，task_doc/125 设计稿）。
	//
	// ⚠️ 与 R3 的索引不同，这里是**建表**，失败必须 FATAL：
	// 表不存在时 R9 会静默失效（`HasTable` 为假 → collector 直接返回 nil，
	// 不报错也不告警）。而「静默失效的安全规则」正是 121 §4.7 要求 FATAL 的情形。
	//
	// 注意本表的写入是**旁路**（写失败不影响登录响应），所以「表不存在」不会
	// 让任何人登录失败 —— 它只让 R9 无声无息地不工作。这恰恰更需要 FATAL。
	if err := runStartupMigration("ensureLoginFailureEventSchema",
		func() error { return EnsureLoginFailureEventSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare login failure event schema fail: %w", err))
		return nil
	}

	// 账号封禁表（97 §0/§2.3，T-03）。
	//
	// ⚠️ **不注册这张表的后果是静默的**：service/user_ban.go 的 hasUnexpiredUserBan 在
	// HasTable 为假时返回 false, nil，只打一条 SysWarn。于是「临时封禁」100% 失效，
	// 而「永久封禁」因还读 users.status 看起来一切正常 —— 这种「一半活着」的状态
	// 没有任何报错，只能靠启动日志里的那一条 warn 发现。所以建表失败必须 FATAL。
	if err := runStartupMigration("ensureUserBansSchema", func() error { return EnsureUserBansSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare user bans schema fail: %w", err))
		return nil
	}

	// 历史禁用账号迁移成封禁记录（用户需求：「原先旧的禁用的账号要迁移到封禁账号」）。
	//
	// 必须排在 EnsureUserBansSchema **之后**：本迁移要往 user_bans 写行，
	// 表还没建就是空转。
	//
	// 与上面建表不同，这里**数据类失败只记日志、不 FATAL**：
	//   - 迁移没跑完不影响任何准入判定（disabled 本来就已经拦住了这批人），
	//     所以不该让整个服务起不来；
	//   - 迁移是幂等收敛的，下次启动会只补没登记过的部分。
	//
	// 不迁移的后果同样是**静默的**：这批账号在封禁管理页里完全看不到，
	// 运营无法回答「他们为什么被禁」也无法走正规解封流程 —— 只有把
	// users.status 与 user_bans 对照着看才会发现少了人。
	if migrated, err := EnsureLegacyDisabledUsersMigratedToBan(db); err != nil {
		logger.SysLog(fmt.Sprintf("历史禁用账号迁移失败（下次启动会重试，已迁移 %d 条）：%v", migrated, err))
	}

	// 白名单表（T-04）。与黑名单共用同一套判定链：白名单命中时根本不进黑名单判定。
	// 建表失败 FATAL —— 缺表时白名单中间件恒不命中，被误封的管理员将无法自救。
	if err := runStartupMigration("ensureWhitelistSchema", func() error { return EnsureWhitelistSchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare whitelist schema fail: %w", err))
		return nil
	}

	// 账号设备绑定（T-25 设备池）。缺表时设备上限判定降级为「不限制」，
	// 属于放开而非收紧，故失败只记 SysLog 不阻断启动（与 user_bans 相反）。
	if err := runStartupMigration("ensureAccountDeviceBindingsSchema", func() error { return ensureAccountDeviceBindingsSchema(db) }); err != nil {
		logger.SysLog(fmt.Sprintf("账号设备绑定表迁移失败（设备上限暂不生效，下次启动会重试）：%v", err))
	}

	// 工单图片保留策略的 purged_at 列（T-11 按时间 + 按大小清理）。
	//
	// 必须排在 ensureTicketAttachmentSchema（更早处）之后 —— 它要先确认附件表存在。
	// 失败只记 SysLog：列缺失让清理任务跳过「已清理」标记（重复清理同一批），
	// 不会误删数据，属可降级。
	if err := runStartupMigration("ensureTicketAttachmentRetentionSchema", func() error { return EnsureTicketAttachmentRetentionSchema(db) }); err != nil {
		logger.SysLog(fmt.Sprintf("工单图片保留策略列迁移失败（清理任务会重跑，幂等）：%v", err))
	}

	// 工单附件扫描来源列 scan_marked_by（区分「上游真判敏感」与「额度耗尽兜底」）。
	//
	// 缺这一列时两类图片的 scan_state 同为 "sensitive"，而处置动作完全相反
	// （封禁/下架 vs 补额度后重检）。所以结构性失败必须 FATAL —— 静默降级会让
	// 管理员按错误的证据处置。迁移本身是列检测型，重复执行只是一次 HasColumn。
	if err := runStartupMigration("ensureTicketAttachmentScanMarkedBySchema", func() error { return EnsureTicketAttachmentScanMarkedBySchema(db) }); err != nil {
		logger.FatalLog(fmt.Errorf("prepare ticket attachment scan marked by schema fail: %w", err))
		return nil
	}

	// IP 段归属的**存量回填**（71 号补口，T-28）。
	//
	// 上面 ensureIPSegmentSchema 只建表、不写数据；新发生的查询由 service/location.go
	// 的两条路径自动沉淀（上游成功 → 实时写入；缓存命中 → 读时补写）。唯独
	// 「先查过 IP、后来才上线段表」的那批历史行两条路径都走不到，必须靠这里补一次。
	//
	// 失败**不 FATAL**：段表结构已就位，缺的只是存量数据；回填失败不写标记，
	// 下次启动重跑（Upsert 幂等）。与段表建表本身失败必须 FATAL 不同类。
	if err := runStartupMigration("ensureIPSegmentBackfill", func() error { return EnsureIPSegmentBackfill(db) }); err != nil {
		logger.SysLog(fmt.Sprintf("IP 段归属存量回填失败（不影响启动，下次启动会重试）：%v", err))
	}

	// 管理员预生成的一次性脚本激活码。
	//
	// 建表失败必须 FATAL：这张表的 code 唯一索引就是「一次性」的物理保障，
	// 表/索引缺失时兑换会退化成非原子（同一码可能被兑换两次），属于
	// 必须让运维立刻看见的结构性问题，不能像回填那样只记日志。
	if err := runStartupMigration("ensureAdminScriptActivationCodeSchema", func() error {
		return EnsureAdminScriptActivationCodeSchema(db)
	}); err != nil {
		logger.FatalLog(fmt.Errorf("ensure admin script activation code schema fail: %w", err))
	}

	ensureAccountDomainDefaults(db)

	// Apply only the preflighted credential plan. Environment never resets an existing account.
	if err := applyAdminBootstrap(db, plan); err != nil {
		logger.FatalLog(fmt.Errorf("apply admin bootstrap policy fail: %w", err))
	}

	ensureAccountDomainDefaults(db)
	if db.Dialector.Name() == "postgres" {
		if err := advancePostgresUserSequence(db); err != nil {
			logger.FatalLog(err)
		}
	}
	if idempotencyCleanupStop == nil {
		idempotencyCleanupStop = service.StartIdempotencyCleanup(db, time.Hour)
	}
	// 登录限流表清理：过期且无生效锁定的行每 10 分钟删一次，防止撞库把表灌爆。
	// 判定不依赖清理（RecordLoginFailure 自己会重置过期窗口），
	// 所以清理任务挂了只会让表变大，不会让限流失效。
	if loginAttemptCleanupStop == nil {
		loginAttemptCleanupStop = service.StartLoginAttemptCleanup(db, service.LoginAttemptCleanupInterval)
	}
	if webAgreementCleanupStop == nil {
		webAgreementCleanupStop = service.StartWebAgreementReceiptCleanup(db)
	}
	return db
}

// bootstrapAdminAccount 保证 id=1 的管理员存在。
//
// 不存在 → 创建；已存在且密码仍是空或明文 123456 → 升级为新哈希；
// **已存在时绝不再次插入** —— 历史实现是无条件 Create，管理员已存在时
// 每次启动都会撞 `users.id` 唯一键，被数据库日志记成一条 ERROR
// （线上每次启动都能看到）。
func bootstrapAdminAccount(db *gorm.DB, hashedPassword string) {
	if db == nil {
		return
	}
	var adminCount int64
	if err := db.Model(&entity.User{}).Where("id = ?", 1).Count(&adminCount).Error; err != nil {
		logger.SysLog(fmt.Sprintf("检查管理员账号失败（不影响启动）：%v", err))
	}
	if adminCount > 0 {
		var existing entity.User
		if err := db.Where("id = ?", 1).First(&existing).Error; err == nil &&
			(existing.Password == "" || existing.Password == "123456") {
			if updateErr := db.Model(&entity.User{}).Where("id = ?", 1).
				Update("password", hashedPassword).Error; updateErr != nil {
				logger.FatalLog(fmt.Errorf("migrate legacy admin password fail: %w", updateErr))
			}
		}
		return
	}

	user := entity.User{
		ID:             1,
		Username:       "admin",
		Password:       hashedPassword,
		Nickname:       "管理员",
		Role:           "admin",
		Status:         "enabled",
		Balance:        0,
		RegisterSource: "system",
	}
	if err := db.Create(&user).Error; err != nil {
		logger.SysLog(fmt.Sprintf("初始化管理员账号失败（可能已存在，不影响启动）：%v", err))
	}
}
