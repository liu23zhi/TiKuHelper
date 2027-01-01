package service

import (
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/pkg/util"
	"gorm.io/gorm"
	"gorm.io/hints"
)

type AccessTokenPageItem struct {
	ID              int32      `json:"id"`
	UserID          int32      `json:"userId"`
	Username        string     `json:"username,omitempty"`
	Name            string     `json:"name"`
	TokenValue      string     `json:"tokenValue"`
	Status          string     `json:"status"`
	TotalQuotaLimit float64    `json:"totalQuotaLimit"`
	TotalAmountUsed float64    `json:"totalAmountUsed"`
	LastUsedAt      *time.Time `json:"lastUsedAt"`
	LastUsedIP      string     `json:"lastUsedIp"`
	Remark          string     `json:"remark"`
}

type AccessTokenListSummary struct {
	Total           int64   `json:"total"`
	EnabledCount    int64   `json:"enabledCount"`
	DisabledCount   int64   `json:"disabledCount"`
	TotalAmountUsed float64 `json:"totalAmountUsed"`
}

func accessTokenOwnerScope(db *gorm.DB, operator entity.User, all bool) *gorm.DB {
	query := db.Session(&gorm.Session{NewDB: true}).Table(entity.TableNameAccessToken + " AS access_tokens")
	if !all || !isAdminUser(operator) {
		query = query.Where("access_tokens.user_id = ?", operator.ID)
	}
	return query
}

func accessTokenListScope(db *gorm.DB, operator entity.User, all bool) *gorm.DB {
	return accessTokenOwnerScope(db, operator, all).Where("(access_tokens.script_id = 0 OR access_tokens.script_id IS NULL)")
}

func findAccessTokenPageIDs(db *gorm.DB, operator entity.User, all bool, offset, limit int) ([]int32, error) {
	// Zero and legacy NULL are disjoint ranges. Read each in index order, then
	// merge their bounded candidates. An OR followed by ORDER BY can sort every
	// ordinary token before returning even the first page on some databases.
	branch := func(condition string) *gorm.DB {
		query := accessTokenOwnerScope(db, operator, all).Select("access_tokens.id").
			Where(condition).Order("access_tokens.id DESC").Limit(offset + limit)
		if db.Dialector.Name() == "mysql" {
			// MySQL 8.4 can choose a skip scan on the owner index for a global
			// page, which reads the entire zero range and sorts it before LIMIT.
			index := "idx_access_tokens_user_script_id_id"
			if all && isAdminUser(operator) {
				index = "idx_access_tokens_script_id_id"
			}
			query = query.Clauses(hints.ForceIndex(index))
		}
		return query
	}
	var ids []int32
	err := db.Session(&gorm.Session{NewDB: true}).
		Table(`(SELECT id FROM (?) AS normal_tokens UNION ALL SELECT id FROM (?) AS legacy_tokens) AS token_ids`,
			branch("access_tokens.script_id = 0"), branch("access_tokens.script_id IS NULL")).
		Order("token_ids.id DESC").Limit(limit).Offset(offset).Pluck("token_ids.id", &ids).Error
	return ids, err
}

func ListAccessTokenPageWithDB(db *gorm.DB, operator entity.User, all bool, page, pageSize int) (ConsoleListPage[AccessTokenPageItem], error) {
	result := ConsoleListPage[AccessTokenPageItem]{Items: []AccessTokenPageItem{}, Page: page, PageSize: pageSize}
	offset, err := ConsoleListOffset(page, pageSize)
	if err != nil {
		return result, err
	}
	ids, err := findAccessTokenPageIDs(db, operator, all, offset, pageSize+1)
	if err != nil {
		return result, err
	}
	ids, result.HasNext = splitConsolePageIDs(ids, pageSize)
	if len(ids) == 0 {
		return result, nil
	}
	const columns = "access_tokens.id, access_tokens.user_id, access_tokens.name, access_tokens.token_value, " +
		"access_tokens.status, access_tokens.total_quota_limit, access_tokens.total_amount_used, access_tokens.last_used_at, " +
		"access_tokens.last_used_ip, access_tokens.remark"
	query := accessTokenListScope(db, operator, all)
	if all && isAdminUser(operator) {
		query = query.Select(columns + ", users.username AS username").
			Joins("LEFT JOIN " + entity.TableNameUser + " AS users ON users.id = access_tokens.user_id")
	} else {
		query = query.Select(columns)
	}
	err = query.Where("access_tokens.id IN ?", ids).Order("access_tokens.id DESC").Find(&result.Items).Error
	return result, err
}

func GetAccessTokenListSummaryWithDB(db *gorm.DB, operator entity.User, all bool) (AccessTokenListSummary, error) {
	var summary AccessTokenListSummary
	// Match the prior console's case-insensitive comparison, including legacy
	// statuses. The length check keeps trailing spaces distinct on MySQL.
	err := accessTokenListScope(db, operator, all).Select(`COUNT(*) AS total,
		COALESCE(SUM(CASE WHEN LOWER(access_tokens.status) = 'disabled' AND LENGTH(access_tokens.status) = 8 THEN 1 ELSE 0 END),0) AS disabled_count,
		COALESCE(SUM(access_tokens.total_amount_used),0) AS total_amount_used`).Scan(&summary).Error
	summary.EnabledCount = summary.Total - summary.DisabledCount
	summary.TotalAmountUsed = util.RoundMoney(summary.TotalAmountUsed)
	return summary, err
}
