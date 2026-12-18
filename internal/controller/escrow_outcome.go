package controller

import (
	"context"
	"errors"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry/dbqueue"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"gorm.io/gorm"
)

// The client may have gone away before the outcome became known.
func markEscrowForReview(ctx searchBillingContext, state string) {
	if !ctx.escrowWorkTracked || ctx.ScriptBilling.mode != entity.ScriptBillingModeEscrow {
		return
	}
	recordEscrowReview(resolveSearchPersistenceDB(), ctx, state)
}

func recordEscrowReview(db *gorm.DB, ctx searchBillingContext, state string) {
	if db == nil {
		return
	}
	write, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	d := withDatabasePriority(db, write, dbqueue.PriorityHigh)
	if err := service.MarkEscrowWorkReviewInTx(d, ctx.ScriptID, ctx.RequestID, state); err != nil {
		logger.SysWarn("脚本托管核对状态暂未写入，保留冻结金")
	}
}

func escrowFailureState(err error) string {
	if errors.Is(err, errAccessTokenQuotaExceeded) || errors.Is(err, service.ErrInvalidAccessTokenAuthorization) || errors.Is(err, service.ErrInsufficientSearchBalance) {
		return entity.EscrowWorkRejected
	}
	return entity.EscrowWorkConflict
}
