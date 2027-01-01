package service

import (
	"errors"
	"strings"
	"time"

	mysql "github.com/go-sql-driver/mysql"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

const activeUserBanExpiryCondition = "expires_at IS NULL OR expires_at > ?"

// UserBanListPredicate is the set-based form of IsBannedAt for a query on
// users. It preserves legacy bans without records, but a legacy status with
// only expired rows must not keep the account banned. EXISTS uses the
// user_bans (user_id, expires_at) index without duplicating paginated users.
func UserBanListPredicate(db *gorm.DB, now time.Time) (string, []any, error) {
	legacy := "LOWER(TRIM(" + entity.TableNameUser + ".status)) = 'banned'"
	exists, err := userBanTableExists(db)
	if err != nil {
		return "", nil, err
	}
	if !exists {
		return "(" + legacy + ")", nil, nil
	}
	byUser := "SELECT 1 FROM " + entity.TableNameUserBan + " WHERE user_id = " + entity.TableNameUser + ".id"
	return "(EXISTS (" + byUser + " AND (" + activeUserBanExpiryCondition + ")) OR (" +
		legacy + " AND NOT EXISTS (" + byUser + ")))", []any{now.UTC()}, nil
}

func userBanTableExists(db *gorm.DB) (bool, error) {
	// HasTable returns false on query errors as well as actual absence. Never
	// present a normal account on a failed read of its potential restrictions.
	if db.Dialector.Name() == "postgres" {
		// A direct probe of a missing relation would abort the list transaction.
		var exists bool
		err := db.Raw("SELECT to_regclass(?) IS NOT NULL", entity.TableNameUserBan).Row().Scan(&exists)
		return exists, err
	}
	rows, err := db.Raw("SELECT 1 FROM " + entity.TableNameUserBan + " WHERE 1 = 0").Rows()
	if rows != nil {
		if closeErr := rows.Close(); err == nil {
			err = closeErr
		}
	}
	if err != nil {
		var mysqlErr *mysql.MySQLError
		switch {
		case errors.As(err, &mysqlErr) && mysqlErr.Number == 1146,
			db.Dialector.Name() == "sqlite" && strings.Contains(err.Error(), "no such table: "+entity.TableNameUserBan):
			return false, nil
		default:
			return false, err
		}
	}
	return true, nil
}
