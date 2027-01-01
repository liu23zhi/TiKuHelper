package tikuindex

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

func withMySQLConn(db *gorm.DB, run func(*sql.Conn) error) error {
	ctx := db.Statement.Context
	if conn, ok := db.Statement.ConnPool.(*sql.Conn); ok {
		return run(conn)
	}
	if pool, ok := db.Statement.ConnPool.(interface {
		WithPinnedConnection(context.Context, func(*sql.Conn) error) error
	}); ok {
		return pool.WithPinnedConnection(ctx, run)
	}
	pool, err := db.DB()
	if err != nil {
		return err
	}
	conn, err := pool.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	return run(conn)
}

func execMySQLTrigger(db *gorm.DB, stmt string) error {
	return withMySQLConn(db, func(conn *sql.Conn) error {
		// MySQL rejects CREATE TRIGGER in the prepared statement protocol.
		_, err := conn.ExecContext(db.Statement.Context, stmt)
		return err
	})
}

func mysqlDefiner(account string) (string, bool) {
	at := strings.LastIndexByte(account, '@')
	if at <= 0 || at == len(account)-1 || strings.ContainsAny(account, "\x00\r\n") {
		return "", false
	}
	return mysqlIdentifier(account[:at]) + "@" + mysqlIdentifier(account[at+1:]), true
}

func mysqlIdentifier(s string) string { return "`" + strings.ReplaceAll(s, "`", "``") + "`" }

func pinnedCaptureDB(db *gorm.DB, conn *sql.Conn) *gorm.DB {
	tx := db.Session(&gorm.Session{NewDB: true, Context: db.Statement.Context})
	tx.Statement.ConnPool = conn
	return tx
}

var (
	errProvisionTarget = errors.New("应用连接和管理员连接未指向同一实例的同一数据库")
	errDefinerGrants   = errors.New("应用账号缺少直接授予的触发器运行权限，请核对两张业务表的 TRIGGER、id 的 SELECT 及队列的 INSERT")
)

// ProvisionMySQLTriggers installs missing canonical triggers with the
// authenticated application account as DEFINER. The two independent handles
// must select the same database on the same MySQL/MariaDB server. Privileged
// access is used only for trigger DDL and its catalog checks.
func ProvisionMySQLTriggers(appDB, ddlDB *gorm.DB) (bool, error) {
	if appDB == nil || ddlDB == nil || appDB.Dialector.Name() != "mysql" || ddlDB.Dialector.Name() != "mysql" {
		return false, errors.New("一次性补装只支持 MariaDB/MySQL")
	}
	appPool, appErr := appDB.DB()
	ddlPool, ddlErr := ddlDB.DB()
	if appErr != nil || ddlErr != nil || appPool == ddlPool {
		return false, errors.New("一次性补装需要独立的应用和管理员数据库连接")
	}
	appDB, ddlDB = quietCaptureDB(appDB), quietCaptureDB(ddlDB)
	ctx := appDB.Statement.Context
	var installed bool
	err := withMySQLConn(appDB, func(appConn *sql.Conn) error {
		var schema sql.NullString
		var account string
		var connectionID int64
		if err := appConn.QueryRowContext(ctx, "SELECT DATABASE(), CURRENT_USER(), CONNECTION_ID()").Scan(&schema, &account, &connectionID); err != nil {
			return captureError("确认应用数据库和账号", err)
		}
		definer, ok := mysqlDefiner(account)
		if !schema.Valid || schema.String == "" || !ok {
			return errors.New("无法确认应用数据库或触发器 DEFINER")
		}
		lock := "tiku-outbox-" + uuid.NewString()
		// The random lock belongs to this physical app session. An admin
		// DSN that leads to another server cannot see that connection hold it.
		defer releaseProvisionLock(appConn, lock)
		var acquired sql.NullInt64
		if err := appConn.QueryRowContext(ctx, "SELECT GET_LOCK(?, 0)", lock).Scan(&acquired); err != nil {
			return captureError("验证数据库连接身份", err)
		}
		if !acquired.Valid || acquired.Int64 != 1 {
			return errors.New("无法验证数据库连接身份")
		}
		return withMySQLConn(ddlDB, func(ddlConn *sql.Conn) error {
			var ddlSchema sql.NullString
			var owner sql.NullInt64
			if err := ddlConn.QueryRowContext(ddlDB.Statement.Context, "SELECT DATABASE(), IS_USED_LOCK(?)", lock).Scan(&ddlSchema, &owner); err != nil {
				return captureError("确认管理员连接的数据库", err)
			}
			if !ddlSchema.Valid || ddlSchema.String != schema.String || !owner.Valid || owner.Int64 != connectionID {
				return errProvisionTarget
			}
			app, ddl := pinnedCaptureDB(appDB, appConn), pinnedCaptureDB(ddlDB, ddlConn)
			var err error
			installed, err = maintainCapture(app, ddl, definer, nil)
			return err
		})
	})
	var safe *outboxError
	if err != nil && (errors.As(err, &safe) || errors.Is(err, errOutboxConflict) || errors.Is(err, errOutboxIncomplete) ||
		errors.Is(err, errProvisionTarget) || errors.Is(err, errQueueConflict) || errors.Is(err, errDefinerGrants)) {
		return installed, err
	}
	if err != nil {
		// Errors from checkout may contain driver or connection details.
		return installed, &outboxError{"索引触发器补装失败，请确认应用连接和管理员连接指向同一实例的同一数据库", err}
	}
	return installed, nil
}

func checkMySQLDefinerGrants(db *gorm.DB, privileged bool) error {
	var identity struct{ Account, DBName, ServerVersion string }
	if err := db.Raw("SELECT CURRENT_USER() AS account, DATABASE() AS db_name, VERSION() AS server_version").Scan(&identity).Error; err != nil {
		return captureError("确认应用数据库和账号", err)
	}
	// MySQL allows the ordinary connection's default roles for DEFINER
	// execution. MariaDB can fail when a different account writes a row and
	// only the creator's role grants the privileges. For DBA-assisted DDL,
	// explicitly prove the application's grants before creating a trigger.
	if !privileged && !strings.Contains(strings.ToLower(identity.ServerVersion), "mariadb") {
		return nil
	}
	account, schema := identity.Account, identity.DBName
	// A trigger's DEFINER cannot rely on roles enabled only in this session.
	at := strings.LastIndexByte(account, '@')
	if at <= 0 || at == len(account)-1 || schema == "" {
		return errDefinerGrants
	}
	grantee := "'" + account[:at] + "'@'" + account[at+1:] + "'"
	escapedSchema := strings.NewReplacer("\\", "\\\\", "%", "\\%", "_", "\\_").Replace(schema)
	var grants []struct {
		Privilege, SourceTable, SourceColumn string
		IsGlobal                             bool
	}
	const query = `SELECT privilege_type AS privilege, '' AS source_table, '' AS source_column, 1 AS is_global
		FROM information_schema.user_privileges WHERE grantee=? AND privilege_type IN ('TRIGGER','SELECT','INSERT')
		UNION ALL SELECT privilege_type,'','',0 FROM information_schema.schema_privileges
		WHERE grantee=? AND table_schema IN (?,?) AND privilege_type IN ('TRIGGER','SELECT','INSERT')
		UNION ALL SELECT privilege_type,table_name,'',0 FROM information_schema.table_privileges
		WHERE grantee=? AND table_schema=? AND privilege_type IN ('TRIGGER','SELECT','INSERT')
		UNION ALL SELECT privilege_type,table_name,column_name,0 FROM information_schema.column_privileges
		WHERE grantee=? AND table_schema=? AND privilege_type IN ('SELECT','INSERT')`
	if err := db.Raw(query, grantee, grantee, schema, escapedSchema, grantee, schema, grantee, schema).Scan(&grants).Error; err != nil {
		return captureError("检查应用账号的触发器权限", err)
	}
	revoked := map[string]bool{}
	for _, grant := range grants {
		if !grant.IsGlobal {
			continue
		}
		// MySQL 8 partial revokes are not exposed by USER_PRIVILEGES.
		var statements []string
		if err := db.Raw("SHOW GRANTS FOR CURRENT_USER()").Scan(&statements).Error; err != nil {
			return captureError("检查应用账号的库级权限", err)
		}
		for _, stmt := range statements {
			if list, rest, ok := strings.Cut(strings.TrimPrefix(stmt, "REVOKE "), " ON "); strings.HasPrefix(stmt, "REVOKE ") && ok &&
				strings.HasPrefix(rest, mysqlIdentifier(schema)+".* FROM ") {
				for _, priv := range strings.Split(list, ",") {
					revoked[strings.TrimSpace(priv)] = true
				}
			}
		}
		break
	}
	allowed := func(priv, table, column string) bool {
		for _, g := range grants {
			if g.Privilege == priv && (!g.IsGlobal || !revoked[priv]) && (g.SourceTable == "" || g.SourceTable == table) &&
				(g.SourceColumn == "" || g.SourceColumn == column) {
				return true
			}
		}
		return false
	}
	for _, spec := range tables {
		if !allowed("TRIGGER", spec.table, "") || !allowed("SELECT", spec.table, "id") {
			return errDefinerGrants
		}
	}
	if !allowed("INSERT", "tiku_index_changes", "kind") || !allowed("INSERT", "tiku_index_changes", "row_id") {
		return errDefinerGrants
	}
	return nil
}

func releaseProvisionLock(conn *sql.Conn, name string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var released sql.NullInt64
	if err := conn.QueryRowContext(ctx, "SELECT RELEASE_LOCK(?)", name).Scan(&released); err != nil || !released.Valid || released.Int64 != 1 {
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	}
}
