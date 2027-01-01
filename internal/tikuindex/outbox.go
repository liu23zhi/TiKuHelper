// Package tikuindex maintains a disposable search projection. SQL is always
// authoritative for permissions, archival status and answer contents.
package tikuindex

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	mysql "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	gormlogger "gorm.io/gorm/logger"
)

const pendingRebuild = "tiku_index_rebuild_v1"

type change struct {
	ID    int64  `gorm:"primaryKey;autoIncrement"`
	Kind  string `gorm:"type:varchar(12);not null"`
	RowID int64  `gorm:"not null"`
}

func (change) TableName() string { return "tiku_index_changes" }

var tables = []struct{ kind, table string }{{"tiku", "tiku"}, {"evidence", "tiku_answer_evidence"}}

type triggerSpec struct {
	name, table, kind, event string
	pgType                   int
}

var captureTriggers = func() []triggerSpec {
	var specs []triggerSpec
	for _, source := range tables {
		for _, op := range []struct {
			name string
			mask int
		}{{"INSERT", 5}, {"UPDATE", 17}, {"DELETE", 9}} {
			specs = append(specs, triggerSpec{
				"tiku_es_" + source.kind + "_" + strings.ToLower(op.name), source.table, source.kind, op.name, op.mask,
			})
		}
	}
	return specs
}()

var captureTriggerNames = func() []string {
	names := make([]string, 0, len(captureTriggers))
	for _, spec := range captureTriggers {
		names = append(names, spec.name)
	}
	return names
}()

const pgCaptureBody = `
BEGIN
 IF TG_OP = 'DELETE' THEN
   INSERT INTO tiku_index_changes(kind,row_id) VALUES(TG_ARGV[0], OLD.id);
 ELSE
   INSERT INTO tiku_index_changes(kind,row_id) VALUES(TG_ARGV[0], NEW.id);
 END IF;
 RETURN NULL;
END; `

const pgCaptureDDL = "CREATE FUNCTION tiku_es_capture() RETURNS trigger LANGUAGE plpgsql AS $$" + pgCaptureBody + "$$"

func (s triggerSpec) body() string {
	row := "NEW"
	if s.event == "DELETE" {
		row = "OLD"
	}
	return fmt.Sprintf("INSERT INTO tiku_index_changes(kind,row_id) VALUES ('%s', %s.id)", s.kind, row)
}

func (s triggerSpec) ddl(driver, definer string) string {
	prefix, body := "CREATE TRIGGER ", s.body()
	switch driver {
	case "sqlite":
		body = "BEGIN " + body + "; END"
	case "postgres":
		body = fmt.Sprintf("EXECUTE FUNCTION tiku_es_capture('%s')", s.kind)
	case "mysql":
		if definer != "" {
			prefix = "CREATE DEFINER=" + definer + " TRIGGER "
		}
	}
	return prefix + s.name + " AFTER " + s.event + " ON " + s.table + " FOR EACH ROW " + body
}

type outboxError struct {
	message string
	cause   error
}

func (e *outboxError) Error() string { return e.message }
func (e *outboxError) Unwrap() error { return e.cause }

func captureError(action string, cause error) error {
	var my *mysql.MySQLError
	if errors.As(cause, &my) {
		switch my.Number {
		case 1419:
			return &outboxError{action + "失败（MariaDB/MySQL 1419，二进制日志限制触发器创建，请由数据库管理员一次性补装）", cause}
		case 1044, 1142, 1143, 1227:
			return &outboxError{fmt.Sprintf("%s失败（MariaDB/MySQL %d，请检查 TRIGGER 或相应数据库权限）", action, my.Number), cause}
		default:
			return &outboxError{fmt.Sprintf("%s失败（MariaDB/MySQL %d）", action, my.Number), cause}
		}
	}
	var pg *pgconn.PgError
	if errors.As(cause, &pg) && pg.Code == "42501" {
		return &outboxError{action + "失败（PostgreSQL 42501，请检查 TRIGGER、函数或相应数据库权限）", cause}
	}
	return &outboxError{action + "失败", cause}
}

var (
	errOutboxConflict   = errors.New("索引触发器或函数与内置定义冲突，请检查数据库对象")
	errOutboxIncomplete = errors.New("索引变更队列或触发器不完整")
	triggerPunctuation  = regexp.MustCompile(`\s*([(),;])\s*`)
)

func definition(sql string) string {
	return triggerPunctuation.ReplaceAllString(strings.Join(strings.Fields(sql), " "), "$1")
}

type triggerRow struct {
	Name, SourceTable, Body, Timing, Event, Orientation string
	TriggerType                                         int
	TriggerArgs                                         []byte
	Valid                                               bool
}

type captureCatalog struct {
	present  map[string]bool
	function bool
}

func (c captureCatalog) complete() bool { return len(c.present) == len(captureTriggers) }

func inspectPGCapture(db *gorm.DB) (bool, error) {
	var functions []struct {
		Body  string
		Valid bool
	}
	err := db.Raw(`SELECT p.prosrc AS body,
		p.prokind='f' AND p.prorettype='pg_catalog.trigger'::regtype AND NOT p.proretset
		AND l.lanname='plpgsql' AND NOT p.prosecdef AND NOT p.proisstrict AND p.proconfig IS NULL
		AND p.provolatile='v' AND p.proparallel='u' AS valid
		FROM pg_proc p JOIN pg_language l ON l.oid=p.prolang
		WHERE p.pronamespace=to_regnamespace(quote_ident(current_schema()))
		AND p.proname='tiku_es_capture' AND p.pronargs=0`).Scan(&functions).Error
	if err != nil {
		return false, captureError("检查索引触发函数", err)
	}
	if len(functions) == 0 {
		return false, nil
	}
	if len(functions) != 1 || !functions[0].Valid || definition(functions[0].Body) != definition(pgCaptureBody) {
		return false, errOutboxConflict
	}
	return true, nil
}

func inspectCapture(db *gorm.DB) (captureCatalog, error) {
	driver := db.Dialector.Name()
	var query string
	switch driver {
	case "sqlite":
		query = "SELECT name, tbl_name AS source_table, sql AS body FROM sqlite_master WHERE type='trigger' AND name IN ?"
	case "mysql":
		query = `SELECT trigger_name AS name,event_object_table AS source_table,action_statement AS body,
			action_timing AS timing,event_manipulation AS event,action_orientation AS orientation
			FROM information_schema.triggers WHERE trigger_schema=database() AND trigger_name IN ?`
	case "postgres":
		query = `SELECT g.tgname AS name, c.relname AS source_table, p.prosrc AS body,
			g.tgtype AS trigger_type, g.tgargs AS trigger_args,
			g.tgenabled='O' AND g.tgqual IS NULL AND g.tgconstraint=0 AND g.tgnargs=1
			AND g.tgattr::text='' AND g.tgoldtable IS NULL AND g.tgnewtable IS NULL
			AND p.pronamespace=c.relnamespace AND p.proname='tiku_es_capture'
			AND l.lanname='plpgsql' AND p.pronargs=0 AND NOT p.prosecdef AND p.proconfig IS NULL AS valid
			FROM pg_trigger g JOIN pg_class c ON c.oid=g.tgrelid
			JOIN pg_proc p ON p.oid=g.tgfoid JOIN pg_language l ON l.oid=p.prolang
			WHERE c.relnamespace=to_regnamespace(quote_ident(current_schema())) AND NOT g.tgisinternal AND g.tgname IN ?`
	default:
		return captureCatalog{}, errors.New("数据库类型不支持安装索引触发器")
	}
	catalog := captureCatalog{present: make(map[string]bool, len(captureTriggers))}
	var rows []triggerRow
	if err := db.Raw(query, captureTriggerNames).Find(&rows).Error; err != nil {
		return captureCatalog{}, captureError("检查索引触发器", err)
	}
	if driver == "postgres" {
		function, err := inspectPGCapture(db)
		if err != nil {
			return captureCatalog{}, err
		}
		catalog.function = function
	}
	for _, row := range rows {
		// The PostgreSQL check also sees reserved names on other tables.
		matched := false
		for _, spec := range captureTriggers {
			if row.Name != spec.name || row.SourceTable != spec.table || catalog.present[spec.name] {
				continue
			}
			switch driver {
			case "sqlite":
				matched = definition(row.Body) == definition(spec.ddl(driver, ""))
			case "mysql":
				matched = row.Timing == "AFTER" && row.Event == spec.event && row.Orientation == "ROW" &&
					definition(row.Body) == definition(spec.body())
			case "postgres":
				matched = catalog.function && row.Valid && row.TriggerType == spec.pgType &&
					string(row.TriggerArgs) == spec.kind+"\x00" && definition(row.Body) == definition(pgCaptureBody)
			}
			if matched {
				catalog.present[spec.name] = true
			}
			break
		}
		if !matched {
			return captureCatalog{}, fmt.Errorf("%w（%s）", errOutboxConflict, safeTriggerName(row.Name))
		}
	}
	return catalog, nil
}

func safeTriggerName(name string) string {
	for _, expected := range captureTriggerNames {
		if name == expected {
			return expected
		}
	}
	return "保留名称"
}

func quietCaptureDB(db *gorm.DB) *gorm.DB {
	return db.Session(&gorm.Session{NewDB: true, Logger: gormlogger.Discard})
}

func markCaptureRebuild(db *gorm.DB) error {
	// A fresh generation prevents an in-flight rebuild from retiring work
	// requested by another repair. Existing numeric markers remain readable.
	marker := entity.SystemSetting{Key: pendingRebuild, Value: uuid.NewString()}
	return db.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "key"}},
		DoUpdates: clause.AssignmentColumns([]string{"value", "updated_at"})}).Create(&marker).Error
}

// InstallOutbox captures inserts, updates and deletes in the SQL transaction.
// It reports whether this call installed any missing triggers and leaves
// existing definitions and ownership unchanged.
func InstallOutbox(db *gorm.DB) (bool, error) {
	db = quietCaptureDB(db)
	return maintainCapture(db, db, "", nil)
}

func requireCapture(db *gorm.DB) error {
	catalog, err := inspectCapture(db)
	if err != nil {
		return err
	}
	queue, err := inspectQueue(db)
	if err != nil {
		return err
	}
	if !catalog.complete() || !queue {
		return errOutboxIncomplete
	}
	return nil
}

func maintainCapture(app, ddl *gorm.DB, definer string, beforeRepair func()) (bool, error) {
	catalog, err := inspectCapture(ddl)
	if err != nil && !errors.Is(err, errOutboxConflict) {
		return false, err
	}
	queue, queueErr := inspectQueue(app)
	if queueErr != nil && !errors.Is(queueErr, errQueueConflict) {
		return false, queueErr
	}
	if err == nil && catalog.complete() && queue && queueErr == nil {
		if app != ddl {
			return false, requireCapture(app)
		}
		return false, nil
	}
	if beforeRepair != nil {
		beforeRepair()
	}
	driver := ddl.Dialector.Name()
	var grantErr error
	if err == nil && queueErr == nil && driver == "mysql" && !catalog.complete() {
		grantErr = checkMySQLDefinerGrants(app, app != ddl)
		if grantErr != nil && app != ddl {
			return false, grantErr
		}
	}
	// Commit this independently of DDL, which can partially succeed or fail.
	if markerErr := markCaptureRebuild(app); markerErr != nil {
		return false, captureError("记录索引重建状态", markerErr)
	}
	if err != nil {
		return false, err
	}
	if queueErr != nil {
		return false, queueErr
	}
	if grantErr != nil {
		return false, grantErr
	}
	if !queue {
		if err := app.AutoMigrate(&change{}); err != nil {
			// Another worker may have created the same table.
			if exists, probeErr := inspectQueue(app); !exists || probeErr != nil {
				return false, captureError("建立索引变更队列", err)
			}
		}
	}
	if driver == "postgres" && !catalog.function {
		// A read-only check of an existing function works for trigger users
		// who do not own the function. An unexpected body is never overwritten.
		if err := ddl.Exec(pgCaptureDDL).Error; err != nil {
			exists, inspectErr := inspectPGCapture(ddl)
			if inspectErr != nil {
				return false, inspectErr
			}
			if !exists {
				return false, captureError("创建索引触发函数", err)
			}
		}
	}
	installed := false
	for _, spec := range captureTriggers {
		if catalog.present[spec.name] {
			continue
		}
		stmt := spec.ddl(driver, definer)
		var err error
		if driver == "mysql" {
			err = execMySQLTrigger(ddl, stmt)
		} else {
			err = ddl.Exec(stmt).Error
		}
		if err != nil {
			// Catalog comparison after an error recognizes a concurrent
			// installer without accepting a conflicting trigger by name alone.
			current, inspectErr := inspectCapture(ddl)
			if inspectErr != nil {
				return installed, inspectErr
			}
			if !current.present[spec.name] {
				return installed, captureError("创建索引触发器 "+spec.name, err)
			}
		} else {
			installed = true
		}
	}
	return installed, requireCapture(app)
}
