package controller

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"gorm.io/gorm"
)

func currentClientRunLogs(db *gorm.DB, uploading bool) (service.ClientRunLogStore, error) {
	policy, err := clientRunLogPolicy()
	if err != nil {
		return service.ClientRunLogStore{}, err
	}
	if uploading && !policy.Enabled {
		return service.ClientRunLogStore{}, extensionlogs.ErrDisabled
	}
	limits, err := extensionLogFiles.RunLogLimits(policy)
	return service.ClientRunLogStore{DB: db, Limits: limits}, err
}

// Serialize both modes before opening their consent transactions. Acquiring
// this lock from inside an authorization transaction would deadlock with a
// policy edit on a one-connection SQLite pool. Keep it until commit.
func commitClientRunLog(db *gorm.DB, authorizeAndSave func() error) error {
	diagnosticPolicyUpdateMu.Lock()
	defer diagnosticPolicyUpdateMu.Unlock()
	if err := authorizeAndSave(); err != nil {
		return err
	}
	// The transaction has committed. A failed WAL checkpoint is retryable
	// with the same launch ID and body; never claim a durable success early.
	if err := service.CheckpointClientRunLogs(db); err != nil {
		logger.SysError("完整运行日志持久化检查点失败：" + logger.RedactSecrets(err.Error()))
		return err
	}
	return nil
}

// Called with diagnosticPolicyUpdateMu held and the file store unlocked.
func pruneClientRunLogs(ctx context.Context, db *gorm.DB, policy extensionlogs.Policy) error {
	limits, err := extensionLogFiles.RunLogLimits(policy)
	if err != nil || (!limits.Limited && limits.Cutoff.IsZero()) {
		return err
	}
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return (service.ClientRunLogStore{DB: tx, Limits: limits}).Prune()
	})
}

// CleanupClientRunLogs runs after the file retention sweep, including at
// startup. Re-measure file usage even when ingestion is disabled.
func CleanupClientRunLogs(ctx context.Context) error {
	diagnosticPolicyUpdateMu.Lock()
	defer diagnosticPolicyUpdateMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	db := diagnosticDB()
	if db == nil {
		return errors.New("diagnostic database unavailable")
	}
	policy, err := clientRunLogPolicy()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if err = pruneClientRunLogs(ctx, db, policy); err != nil {
		return errors.New("complete run-log cleanup unavailable")
	}
	return nil
}

func clientRunLogReadError(c *gin.Context, err error) {
	c.Header("Cache-Control", "no-store")
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"code": "run_log_not_found"})
		return
	}
	c.JSON(http.StatusServiceUnavailable, gin.H{"code": "run_log_unavailable"})
}

func AdminClientRunLogs(c *gin.Context) {
	db := diagnosticDB()
	if db == nil {
		clientRunLogReadError(c, errors.New("diagnostic database unavailable"))
		return
	}
	filter := service.ClientRunLogFilter{
		Mode:        strings.TrimSpace(c.Query("mode")),
		DeviceID:    strings.TrimSpace(c.Query("device_id")),
		LaunchID:    strings.TrimSpace(c.Query("launch_id")),
		AuxDeviceSN: strings.TrimSpace(c.Query("aux_device_sn")),
	}
	if filter.Mode != "" && !extensionlogs.KnownMode(filter.Mode) {
		c.JSON(http.StatusBadRequest, gin.H{"code": "invalid_filter"})
		return
	}
	if raw, ok := c.GetQuery("user_id"); ok {
		value, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || value < 1 {
			c.JSON(http.StatusBadRequest, gin.H{"code": "invalid_filter"})
			return
		}
		filter.UserID = int32(value)
	}
	limit, err := strconv.Atoi(c.DefaultQuery("limit", "50"))
	if err != nil || limit < 1 || limit > 100 {
		c.JSON(http.StatusBadRequest, gin.H{"code": "invalid_filter"})
		return
	}
	var beforeID int64
	if raw := strings.TrimSpace(c.Query("cursor")); raw != "" {
		beforeID, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || beforeID <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"code": "invalid_filter"})
			return
		}
	}
	// A GET never cleans up data. Apply the global boundary before filters
	// and pagination, including after a file-side increase in usage.
	var entries []service.ClientRunLogSummary
	var next int64
	diagnosticPolicyUpdateMu.RLock()
	logs, err := currentClientRunLogs(db.WithContext(c.Request.Context()), false)
	if err == nil {
		entries, next, err = logs.List(filter, limit, beforeID)
	}
	diagnosticPolicyUpdateMu.RUnlock()
	if err != nil {
		clientRunLogReadError(c, err)
		return
	}
	nextCursor := ""
	if next > 0 {
		nextCursor = strconv.FormatInt(next, 10)
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"entries": entries, "next_cursor": nextCursor})
}

func AdminClientRunLog(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		clientRunLogReadError(c, gorm.ErrRecordNotFound)
		return
	}
	db := diagnosticDB()
	if db == nil {
		clientRunLogReadError(c, errors.New("diagnostic database unavailable"))
		return
	}
	var detail service.ClientRunLogDetail
	diagnosticPolicyUpdateMu.RLock()
	logs, err := currentClientRunLogs(db.WithContext(c.Request.Context()), false)
	if err == nil {
		detail, err = logs.Read(id)
	}
	diagnosticPolicyUpdateMu.RUnlock()
	if err != nil {
		clientRunLogReadError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, detail)
}
