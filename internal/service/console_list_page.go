package service

import (
	"errors"
	"math"
)

const (
	ConsoleListDefaultPageSize = 20
	ConsoleListMaxPageSize     = 100
)

var ErrConsoleListPage = errors.New("分页参数无效")

// ConsoleListPage is shared by the opt-in paginated console endpoints. The
// extra selected ID determines whether there is another page without a count.
type ConsoleListPage[T any] struct {
	Items    []T  `json:"items"`
	Page     int  `json:"page"`
	PageSize int  `json:"pageSize"`
	HasNext  bool `json:"hasNext"`
}

func ConsoleListOffset(page, pageSize int) (int, error) {
	if page < 1 || pageSize < 1 || pageSize > ConsoleListMaxPageSize || page-1 > (math.MaxInt-pageSize-1)/pageSize {
		return 0, ErrConsoleListPage
	}
	return (page - 1) * pageSize, nil
}

func splitConsolePageIDs(ids []int32, pageSize int) ([]int32, bool) {
	if len(ids) <= pageSize {
		return ids, false
	}
	return ids[:pageSize], true
}
