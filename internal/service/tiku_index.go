package service

import (
	"context"
	"github.com/itihey/tikuAdapter/internal/tikuindex"
	"gorm.io/gorm"
)

func StartTikuIndex(ctx context.Context, db *gorm.DB) func() { return tikuindex.Start(ctx, db) }
