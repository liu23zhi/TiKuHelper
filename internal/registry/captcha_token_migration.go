package registry

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"gorm.io/gorm"
)

const (
	captchaTokenChallengeIDTargetLength = 128
	captchaTokenChallengeIDIndexName    = "idx_captcha_tokens_challenge_id"
)

var (
	sqliteCaptchaTokenTableNamePattern   = regexp.MustCompile("(?i)(CREATE\\s+TABLE\\s+(?:IF\\s+NOT\\s+EXISTS\\s+)?[`\"']?)captcha_tokens([`\"']?)")
	sqliteCaptchaTokenChallengeIDPattern = regexp.MustCompile("(?i)([`\"']?challenge_id[`\"']?\\s+varchar\\s*\\(\\s*)(\\d+)(\\s*\\))")
)

// ensureCaptchaTokenSchema upgrades legacy captcha_tokens tables before AutoMigrate:
//  1. Widens challenge_id from varchar(64) to varchar(128) across SQLite, MySQL/MariaDB, and PostgreSQL
//     (sqliteQuietDialector disables GORM AlterColumn so SQLite needs an explicit rebuild).
//  2. Deduplicates any historical duplicate challenge_id rows (from before remote-captcha replay
//     protection existed) while preserving the newest active/latest row's challenge_id intact.
//  3. Replaces the legacy non-unique idx_captcha_tokens_challenge_id index with a UNIQUE index
//     (GORM AutoMigrate skips recreating an index when HasIndex finds an existing index with the same name).
//
// Fresh databases skip this cleanly because the table does not exist yet; AutoMigrate then creates
// the canonical schema directly. Already-upgraded databases exit after two cheap metadata checks.
func ensureCaptchaTokenSchema(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	table := entity.TableNameCaptchaToken
	if !db.Migrator().HasTable(table) || !db.Migrator().HasColumn(table, "challenge_id") {
		return nil
	}

	dialect := strings.ToLower(strings.TrimSpace(db.Dialector.Name()))
	needsWidening, err := captchaTokenChallengeIDNeedsWidening(db, table)
	if err != nil {
		return err
	}
	if needsWidening {
		switch dialect {
		case "mysql":
			if err := db.Exec("ALTER TABLE `" + table + "` MODIFY COLUMN `challenge_id` varchar(128) NOT NULL").Error; err != nil {
				return fmt.Errorf("widen %s.challenge_id on mysql: %w", table, err)
			}
		case "postgres":
			if err := db.Exec(`ALTER TABLE "` + table + `" ALTER COLUMN "challenge_id" TYPE varchar(128)`).Error; err != nil {
				return fmt.Errorf("widen %s.challenge_id on postgres: %w", table, err)
			}
		case "sqlite":
			if err := widenCaptchaTokenChallengeIDOnSQLite(db, table); err != nil {
				return err
			}
		}
		logger.SysLog(fmt.Sprintf("已将 %s.challenge_id 扩宽至 varchar(%d)", table, captchaTokenChallengeIDTargetLength))
	}

	indexExists, indexUnique, err := captchaTokenChallengeIDIndexState(db, table, dialect)
	if err != nil {
		return err
	}
	if indexExists && indexUnique {
		return nil
	}

	if err := deduplicateCaptchaTokenChallengeIDs(db, table); err != nil {
		return fmt.Errorf("deduplicate %s.challenge_id: %w", table, err)
	}

	if indexExists {
		var dropSQL string
		switch dialect {
		case "mysql":
			dropSQL = "DROP INDEX `" + captchaTokenChallengeIDIndexName + "` ON `" + table + "`"
		case "postgres":
			dropSQL = `DROP INDEX IF EXISTS "` + captchaTokenChallengeIDIndexName + `"`
		case "sqlite":
			dropSQL = "DROP INDEX IF EXISTS `" + captchaTokenChallengeIDIndexName + "`"
		default:
			if err := db.Migrator().DropIndex(&entity.CaptchaToken{}, captchaTokenChallengeIDIndexName); err != nil {
				return fmt.Errorf("drop legacy %s on %s: %w", captchaTokenChallengeIDIndexName, table, err)
			}
		}
		if dropSQL != "" {
			if err := db.Exec(dropSQL).Error; err != nil {
				return fmt.Errorf("drop legacy %s on %s: %w", captchaTokenChallengeIDIndexName, table, err)
			}
		}
	}

	var createSQL string
	switch dialect {
	case "mysql", "sqlite":
		createSQL = "CREATE UNIQUE INDEX `" + captchaTokenChallengeIDIndexName + "` ON `" + table + "` (`challenge_id`)"
	case "postgres":
		createSQL = `CREATE UNIQUE INDEX "` + captchaTokenChallengeIDIndexName + `" ON "` + table + `" ("challenge_id")`
	default:
		if err := db.Migrator().CreateIndex(&entity.CaptchaToken{}, "ChallengeID"); err != nil {
			return fmt.Errorf("create unique %s on %s: %w", captchaTokenChallengeIDIndexName, table, err)
		}
	}
	if createSQL != "" {
		if err := db.Exec(createSQL).Error; err != nil {
			return fmt.Errorf("create unique %s on %s: %w", captchaTokenChallengeIDIndexName, table, err)
		}
	}
	logger.SysLog(fmt.Sprintf("已将 %s.%s 升级为唯一索引", table, captchaTokenChallengeIDIndexName))
	return nil
}

func captchaTokenChallengeIDNeedsWidening(db *gorm.DB, table string) (bool, error) {
	columnTypes, err := db.Migrator().ColumnTypes(table)
	if err != nil {
		return false, err
	}
	for _, columnType := range columnTypes {
		if !strings.EqualFold(columnType.Name(), "challenge_id") {
			continue
		}
		if length, ok := columnType.Length(); ok && length > 0 {
			return length < captchaTokenChallengeIDTargetLength, nil
		}
		if fullType, ok := columnType.ColumnType(); ok {
			if length, ok := parseVarcharLength(fullType); ok {
				return length < captchaTokenChallengeIDTargetLength, nil
			}
		}
		if length, ok := parseVarcharLength(columnType.DatabaseTypeName()); ok {
			return length < captchaTokenChallengeIDTargetLength, nil
		}
		return false, nil
	}
	return false, nil
}

func widenCaptchaTokenChallengeIDOnSQLite(db *gorm.DB, table string) error {
	const tempTable = "captcha_tokens__challenge_id_widen"
	var createSQL string
	if err := db.Raw("SELECT sql FROM sqlite_master WHERE type = 'table' AND name = ?", table).Scan(&createSQL).Error; err != nil {
		return fmt.Errorf("inspect sqlite %s schema: %w", table, err)
	}
	if strings.TrimSpace(createSQL) == "" {
		return nil
	}
	widenedSQL := sqliteCaptchaTokenChallengeIDPattern.ReplaceAllString(createSQL, "${1}128${3}")
	if widenedSQL == createSQL {
		return nil
	}
	tempCreateSQL := sqliteCaptchaTokenTableNamePattern.ReplaceAllString(widenedSQL, "${1}"+tempTable+"${2}")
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

func captchaTokenChallengeIDIndexState(db *gorm.DB, table, dialect string) (exists bool, unique bool, err error) {
	switch dialect {
	case "sqlite":
		var rows []struct {
			SQL string `gorm:"column:sql"`
		}
		if err := db.Raw(
			"SELECT COALESCE(sql, '') AS sql FROM sqlite_master WHERE type = 'index' AND tbl_name = ? AND name = ?",
			table, captchaTokenChallengeIDIndexName,
		).Scan(&rows).Error; err != nil {
			return false, false, err
		}
		if len(rows) > 0 {
			upper := strings.ToUpper(rows[0].SQL)
			return true, strings.Contains(upper, "CREATE UNIQUE INDEX"), nil
		}
		return false, false, nil
	case "mysql":
		var rows []struct {
			NonUnique int `gorm:"column:non_unique"`
		}
		if err := db.Raw(
			"SELECT NON_UNIQUE AS non_unique FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND INDEX_NAME = ? LIMIT 1",
			table, captchaTokenChallengeIDIndexName,
		).Scan(&rows).Error; err != nil {
			return false, false, err
		}
		if len(rows) > 0 {
			return true, rows[0].NonUnique == 0, nil
		}
		return false, false, nil
	case "postgres":
		var rows []struct {
			IsUnique bool `gorm:"column:is_unique"`
		}
		if err := db.Raw(
			`SELECT i.indisunique AS is_unique
			 FROM pg_index i
			 JOIN pg_class c ON c.oid = i.indexrelid
			 JOIN pg_class t ON t.oid = i.indrelid
			 JOIN pg_namespace n ON n.oid = t.relnamespace
			 WHERE n.nspname = current_schema() AND t.relname = ? AND c.relname = ?
			 LIMIT 1`,
			table, captchaTokenChallengeIDIndexName,
		).Scan(&rows).Error; err != nil {
			return false, false, err
		}
		if len(rows) > 0 {
			return true, rows[0].IsUnique, nil
		}
		return false, false, nil
	default:
		indexes, err := db.Migrator().GetIndexes(table)
		if err != nil {
			return false, false, err
		}
		for _, idx := range indexes {
			if strings.EqualFold(idx.Name(), captchaTokenChallengeIDIndexName) {
				isUnique, _ := idx.Unique()
				return true, isUnique, nil
			}
		}
		return false, false, nil
	}
}

func deduplicateCaptchaTokenChallengeIDs(db *gorm.DB, table string) error {
	var duplicates []string
	if err := db.Session(&gorm.Session{NewDB: true}).
		Table(table).
		Select("challenge_id").
		Group("challenge_id").
		Having("COUNT(*) > 1").
		Pluck("challenge_id", &duplicates).Error; err != nil {
		return err
	}
	if len(duplicates) == 0 {
		return nil
	}

	return db.Session(&gorm.Session{NewDB: true}).Transaction(func(tx *gorm.DB) error {
		for _, challengeID := range duplicates {
			var rows []struct {
				ID int32 `gorm:"column:id"`
			}
			if err := tx.Table(table).
				Select("id").
				Where("challenge_id = ?", challengeID).
				Order("CASE WHEN status = 'active' THEN 0 ELSE 1 END ASC, id DESC").
				Scan(&rows).Error; err != nil {
				return err
			}
			for i := 1; i < len(rows); i++ {
				rewritten := formatLegacyDuplicateChallengeID(rows[i].ID, challengeID)
				if err := tx.Table(table).
					Where("id = ?", rows[i].ID).
					Update("challenge_id", rewritten).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func formatLegacyDuplicateChallengeID(id int32, original string) string {
	prefix := "legacy-dup:" + strconv.FormatInt(int64(id), 10) + ":"
	budget := captchaTokenChallengeIDTargetLength - len(prefix)
	if budget <= 0 {
		return prefix[:captchaTokenChallengeIDTargetLength]
	}
	if len(original) <= budget {
		return prefix + original
	}
	// Trim on a valid UTF-8 rune boundary within budget bytes.
	cut := budget
	for cut > 0 && !utf8.ValidString(original[:cut]) {
		cut--
	}
	return prefix + original[:cut]
}
