// Package tikuindex maintains a disposable search projection. SQL is always
// authoritative for permissions, archival status and answer contents.
package tikuindex

import (
	"errors"
	"fmt"
	"strings"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const pendingRebuild = "tiku_index_rebuild_v1"

type change struct {
	ID    int64  `gorm:"primaryKey;autoIncrement"`
	Kind  string `gorm:"type:varchar(12);not null"`
	RowID int64  `gorm:"not null"`
}

func (change) TableName() string { return "tiku_index_changes" }

var tables = []struct{ kind, table string }{{"tiku", "tiku"}, {"evidence", "tiku_answer_evidence"}}

// InstallOutbox captures inserts, updates and deletes in the SQL transaction.
// It reports whether missing triggers were installed, including during schema upgrades.
func InstallOutbox(db *gorm.DB) (bool, error) {
	if err := db.AutoMigrate(&change{}); err != nil {
		return false, err
	}
	driver := db.Dialector.Name()
	if driver == "postgres" {
		if err := db.Exec(`CREATE OR REPLACE FUNCTION tiku_es_capture() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_OP = 'DELETE' THEN
   INSERT INTO tiku_index_changes(kind,row_id) VALUES(TG_ARGV[0], OLD.id);
 ELSE
   INSERT INTO tiku_index_changes(kind,row_id) VALUES(TG_ARGV[0], NEW.id);
 END IF;
 RETURN NULL;
END; $$`).Error; err != nil {
			return false, err
		}
	}
	installed := false
	for _, source := range tables {
		for _, op := range []string{"INSERT", "UPDATE", "DELETE"} {
			name := "tiku_es_" + source.kind + "_" + strings.ToLower(op)
			row := "NEW"
			if op == "DELETE" {
				row = "OLD"
			}
			var count int64
			var check string
			switch driver {
			case "mysql":
				check = "SELECT count(*) FROM information_schema.triggers WHERE trigger_schema=database() AND trigger_name=?"
			case "postgres":
				check = "SELECT count(*) FROM information_schema.triggers WHERE trigger_schema=current_schema() AND trigger_name=?"
			case "sqlite":
				check = "SELECT count(*) FROM sqlite_master WHERE type='trigger' AND name=?"
			default:
				return false, errors.New("unsupported index driver")
			}
			if err := db.Raw(check, name).Scan(&count).Error; err != nil {
				return false, err
			}
			if count > 0 {
				continue
			}
			if !installed {
				// Persist intent before DDL. A restart while ES is offline must
				// not mistake the repaired triggers for a complete index.
				marker := entity.SystemSetting{Key: pendingRebuild, Value: "1"}
				if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&marker).Error; err != nil {
					return false, err
				}
			}
			body := fmt.Sprintf("INSERT INTO tiku_index_changes(kind,row_id) VALUES ('%s', %s.id)", source.kind, row)
			if driver == "sqlite" {
				body = "BEGIN " + body + "; END"
			}
			if driver == "postgres" {
				body = fmt.Sprintf("EXECUTE FUNCTION tiku_es_capture('%s')", source.kind)
			}
			stmt := "CREATE TRIGGER " + name + " AFTER " + op + " ON " + source.table + " FOR EACH ROW " + body
			if driver == "mysql" {
				// MySQL rejects CREATE TRIGGER via the prepared-statement
				// protocol (1295). This static DDL has no user parameters.
				pool, err := db.DB()
				if err != nil {
					return false, err
				}
				if _, err = pool.ExecContext(db.Statement.Context, stmt); err != nil {
					return false, err
				}
			} else if e := db.Exec(stmt).Error; e != nil {
				return false, e
			}
			installed = true
		}
	}
	return installed, nil
}
