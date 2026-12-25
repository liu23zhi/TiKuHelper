package controller

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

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
	filter := service.ClientRunLogFilter{Mode: strings.TrimSpace(c.Query("mode")), DeviceID: strings.TrimSpace(c.Query("device_id")), LaunchID: strings.TrimSpace(c.Query("launch_id"))}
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
	// Retention applies to raw run logs as well; cleanup is best-effort here and
	// an unavailable policy must not hide already stored diagnostics.
	if policy, err := clientRunLogPolicy(); err == nil && policy.RetentionDays > 0 {
		_ = service.PruneClientRunLogsWithDB(db, time.Now().Add(-time.Duration(policy.RetentionDays)*24*time.Hour))
	}
	entries, next, err := service.ListClientRunLogsWithDB(db, filter, limit, beforeID)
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
	detail, err := service.ReadClientRunLogWithDB(db, id)
	if err != nil {
		clientRunLogReadError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, detail)
}
