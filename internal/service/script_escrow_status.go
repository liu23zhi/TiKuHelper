package service

import (
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

// Ordering is deliberately independent of request or database row order.
// A pending review must stay visible even when a newer retry is in progress.
const escrowLegacy = "legacy"

func settlementPriority(state string) int {
	switch state {
	case entity.EscrowWorkConflict:
		return 6
	case entity.EscrowWorkRejected:
		return 5
	case entity.EscrowWorkUnknown:
		return 4
	case escrowLegacy:
		return 3
	case entity.EscrowWorkRetry:
		return 2
	case entity.EscrowWorkRunning:
		return 1
	}
	return 0
}

func pendingEscrowResult(state string) ScriptCloseResult {
	return ScriptCloseResult{Status: ScriptCloseStatusSettling, EscrowSettlementState: state,
		NeedsReconciliation: settlementPriority(state) >= settlementPriority(escrowLegacy)}
}

func pendingEscrowStates(db *gorm.DB, ids []int32, now time.Time) (map[int32]string, error) {
	var rows []entity.ScriptEscrowWork
	if err := db.Session(&gorm.Session{NewDB: true}).Select("script_id", "state", "created_at").
		Where("script_id IN ? AND done_at IS NULL", ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	states := make(map[int32]string, len(ids))
	for _, row := range rows {
		state := row.State
		switch state {
		case "", entity.EscrowWorkDone:
			// A tracked script may have more historical receipts than fit in
			// this pass. Continue polling until the worker checks the rest.
			state = entity.EscrowWorkRetry
		case entity.EscrowWorkRunning:
			// Longer than the 180s model deadline and normal settlement budget.
			// Presentation only: an active writer can still commit its real result.
			if row.CreatedAt.IsZero() || now.Sub(row.CreatedAt) > 5*time.Minute {
				state = entity.EscrowWorkUnknown
			}
		case entity.EscrowWorkRetry, entity.EscrowWorkUnknown, entity.EscrowWorkConflict, entity.EscrowWorkRejected:
		default:
			state = entity.EscrowWorkConflict
		}
		if settlementPriority(state) > settlementPriority(states[row.ScriptID]) {
			states[row.ScriptID] = state
		}
	}
	return states, nil
}

// Keep settlement visibility separate from the optional revocation notice.
// Do not project retry payloads, credentials or provider errors into either API.
func attachEscrowSettlementStates(db *gorm.DB, items []ScriptListItem) error {
	closing := make(map[int32]*ScriptListItem)
	ids := make([]int32, 0)
	for i := range items {
		item := &items[i]
		if item.BillingMode != entity.ScriptBillingModeEscrow || item.EscrowClosingAt == nil {
			continue
		}
		if !item.EscrowWorkTracked {
			item.EscrowSettlementState = escrowLegacy
			item.EscrowNeedsReconciliation = true
			continue
		}
		closing[item.ID] = item
		ids = append(ids, item.ID)
	}
	now := time.Now()
	for start := 0; start < len(ids); start += 128 {
		batch := ids[start:min(start+128, len(ids))]
		states, err := pendingEscrowStates(db, batch, now)
		if err != nil {
			return err
		}
		// A ready script can still be waiting on a transient release error.
		// A missing or inconsistent journal requires explicit intervention.
		var ready []int32
		for _, id := range batch {
			if states[id] == "" {
				ready = append(ready, id)
				states[id] = entity.EscrowWorkConflict
			}
		}
		if len(ready) > 0 {
			last := db.Session(&gorm.Session{NewDB: true}).Model(&entity.ScriptEscrowEntry{}).Select("MAX(id)").
				Where("script_id IN ?", ready).Group("script_id")
			var entries []entity.ScriptEscrowEntry
			if err := db.Session(&gorm.Session{NewDB: true}).Where("id IN (?)", last).Find(&entries).Error; err != nil {
				return err
			}
			for _, entry := range entries {
				item := closing[entry.ScriptID]
				if item != nil && item.UserID == entry.UserID && item.EscrowAvailableMicros != nil &&
					entry.Kind != scriptEscrowRelease && entry.EscrowAfterMicros == *item.EscrowAvailableMicros {
					states[item.ID] = entity.EscrowWorkRetry
				}
			}
		}
		for _, id := range batch {
			item := closing[id]
			result := pendingEscrowResult(states[id])
			item.EscrowSettlementState = result.EscrowSettlementState
			item.EscrowNeedsReconciliation = result.NeedsReconciliation
		}
	}
	return nil
}
