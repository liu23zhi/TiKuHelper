package service

import (
	"errors"
	"strings"

	sqlite "github.com/glebarez/go-sqlite"
	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
)

// PostgreSQL reports the actual unique index even without GORM TranslateError.
// Do not convert a conflicting primary key or a different unique index into a
// business conflict. Callers must return the error to roll back the transaction.
func postgresUniqueConflict(err error, table, index string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.TableName == table && pgErr.ConstraintName == index
}

// A missing object and a failed connection have different meanings on read
// endpoints. Keep the driver error private and classify only known conditions.
func missingManagementObject(err error) (table, column bool) {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "42P01", pgErr.Code == "42703"
	}
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) {
		return mysqlErr.Number == 1146, mysqlErr.Number == 1054
	}
	var sqliteErr *sqlite.Error
	if errors.As(err, &sqliteErr) && sqliteErr.Code() == 1 { // SQLITE_ERROR
		message := strings.ToLower(sqliteErr.Error())
		return strings.Contains(message, "no such table:"), strings.Contains(message, "no such column:")
	}
	return false, false
}
