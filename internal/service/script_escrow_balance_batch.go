package service

import (
	"fmt"
	"math/big"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	gormlog "gorm.io/gorm/logger"
)

// GetUserScriptEscrowBalancesWithDB returns exact yuan strings for the
// requested owners using the caller's snapshot. A successful zero is present;
// an owner with an invalid amount is absent. Only canonical escrow rows count.
func GetUserScriptEscrowBalancesWithDB(db *gorm.DB, ownerIDs []int32) (map[int32]string, error) {
	balances := make(map[int32]string, len(ownerIDs))
	if len(ownerIDs) == 0 {
		return balances, nil
	}
	totals := make(map[int32]*big.Int, len(ownerIDs))
	for _, id := range ownerIDs {
		if id > 0 {
			totals[id] = new(big.Int)
		}
	}
	rows, err := db.Session(&gorm.Session{NewDB: true, Logger: gormlog.Discard}).Model(&entity.ScriptEscrow{}).
		Select("user_id, available_micros").Where("user_id IN ? AND available_micros <> 0", ownerIDs).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	// Stream the rows once for the current page. SQLite integer SUM can
	// overflow even when every escrow row fits a signed int64.
	var amount big.Int
	for rows.Next() {
		var ownerID int32
		var micros int64
		if err := rows.Scan(&ownerID, &micros); err != nil {
			return nil, err
		}
		if micros < 0 || micros > maxScriptEscrowMicros {
			delete(totals, ownerID)
		} else if total := totals[ownerID]; total != nil {
			total.Add(total, amount.SetInt64(micros))
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	divisor := big.NewInt(ScriptEscrowMicrosPerYuan)
	var yuan, remainder big.Int
	for ownerID, total := range totals {
		yuan.QuoRem(total, divisor, &remainder)
		balances[ownerID] = fmt.Sprintf("%s.%06d", yuan.String(), remainder.Int64())
	}
	return balances, nil
}
