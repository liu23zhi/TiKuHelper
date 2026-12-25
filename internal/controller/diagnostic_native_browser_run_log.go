package controller

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"gorm.io/gorm"
)

const (
	nativeBrowserRunLogPath      = "/api/extension-logs/native-browser-run-log"
	nativeBrowserRunLogBodyLimit = 16 << 20
)

type nativeBrowserRunLogInput struct {
	Version   string    `json:"version"`
	Text      string    `json:"text"`
	Truncated bool      `json:"truncated"`
	DeviceID  string    `json:"device_id"`
	BrowserID string    `json:"browser_id"`
	LaunchID  string    `json:"launch_id"`
	StartedAt time.Time `json:"started_at"`
}

// NativeBrowserDiagnosticRunLog accepts the complete native multi-browser
// session audit log after the EXE-owned browser exits. Authentication uses the
// same personal token + native-browser agreement proof as receipt-v1; the
// owner/hash/launch scope is still server-derived rather than an account ID
// chosen by the request.
func NativeBrowserDiagnosticRunLog(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	r := c.Request
	if r.Method != http.MethodPost || r.URL.RawQuery != "" || r.URL.ForceQuery || r.URL.RawPath != "" {
		diagnosticReceiptError(c, extensionlogs.ErrBatch)
		return
	}
	if len(r.Header.Values("Authorization")) != 1 || len(r.Header.Values(agreementDeviceHeader)) != 1 ||
		len(r.Header.Values("X-Client-Mode")) != 1 || r.Header.Get("X-Client-Mode") != extensionlogs.ModeBrowser ||
		len(r.Header.Values("X-Script-Identity")) != 0 || len(r.Header.Values("Origin")) != 0 ||
		len(r.Header.Values("Cookie")) != 0 || len(r.Header.Values("Content-Type")) != 1 ||
		c.ContentType() != "application/json" {
		diagnosticReceiptError(c, service.ErrAgreementProof)
		return
	}
	var input nativeBrowserRunLogInput
	if !readLogJSON(c, &input, nativeBrowserRunLogBodyLimit) {
		return
	}
	session := extensionlogs.Session{Mode: extensionlogs.ModeBrowser, Version: input.Version, DeviceID: input.DeviceID,
		BrowserID: input.BrowserID, LaunchID: input.LaunchID}
	if !session.Valid() || len(input.Text) == 0 || len(input.Text) > service.MaxClientRunLogTextBytes ||
		strings.IndexByte(input.Text, 0) >= 0 {
		diagnosticReceiptError(c, extensionlogs.ErrBatch)
		return
	}
	db := diagnosticDB()
	if db == nil {
		diagnosticReceiptError(c, errors.New("diagnostic database unavailable"))
		return
	}
	store := service.AgreementStore{DB: db.WithContext(r.Context()), Scope: service.AgreementNativeBrowser}
	err := store.WithDiagnosticReceiptConsentTx(agreementProof(c), func(owner int32, _ string, tx *gorm.DB) error {
		policy, err := clientRunLogPolicy()
		if err != nil {
			return err
		}
		if !policy.Enabled {
			return extensionlogs.ErrDisabled
		}
		if err := service.SaveNativeBrowserClientRunLogWithDB(tx, owner, session, input.Text, input.Truncated, input.StartedAt); err != nil {
			return err
		}
		if policy.RetentionDays > 0 {
			_ = service.PruneClientRunLogsWithDB(tx, time.Now().Add(-time.Duration(policy.RetentionDays)*24*time.Hour))
		}
		return nil
	})
	if errors.Is(err, service.ErrClientRunLogConflict) {
		c.JSON(http.StatusConflict, gin.H{"code": "run_log_conflict"})
		return
	}
	if err != nil {
		diagnosticReceiptError(c, err)
		return
	}
	if checkpointErr := service.CheckpointClientRunLogs(db); checkpointErr != nil {
		logger.SysError("完整多浏览器运行日志持久化检查点失败：" + logger.RedactSecrets(checkpointErr.Error()))
	}
	c.Status(http.StatusNoContent)
}
