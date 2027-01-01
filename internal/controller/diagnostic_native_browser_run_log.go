package controller

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

const (
	nativeBrowserRunLogPath      = "/api/extension-logs/native-browser-run-log"
	nativeBrowserRunLogBodyLimit = 16 << 20
)

type nativeBrowserRunLogInput struct {
	Version    string    `json:"version"`
	Text       string    `json:"text"`
	Truncated  bool      `json:"truncated"`
	DeviceID   string    `json:"device_id"`
	BrowserID  string    `json:"browser_id"`
	LaunchID   string    `json:"launch_id"`
	StartedAt  time.Time `json:"started_at"`
	Offset     *int      `json:"offset,omitempty"`
	ChunkIndex *int      `json:"chunk_index,omitempty"`
	InProgress *bool     `json:"in_progress,omitempty"`
}

// NativeBrowserDiagnosticRunLog accepts either a legacy one-shot native
// multi-browser session audit log or segmented delta chunks (offset +
// in_progress) while the session runs and upon exit. Authentication uses the
// same personal token + native-browser agreement proof as receipt-v1; the
// owner/hash/launch scope is still server-derived rather than an account ID
// chosen by the request.
func NativeBrowserDiagnosticRunLog(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	r := c.Request
	if r.TLS == nil && !c.GetBool(privateClientHTTPKey) &&
		(!c.GetBool(scriptProxyHTTPSKey) || len(r.Header.Values("X-Forwarded-Proto")) != 1) {
		c.JSON(http.StatusForbidden, gin.H{"code": "https_required"})
		return
	}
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
	segmented := input.Offset != nil || input.InProgress != nil || input.ChunkIndex != nil
	if !session.Valid() || strings.IndexByte(input.Text, 0) >= 0 {
		diagnosticReceiptError(c, extensionlogs.ErrBatch)
		return
	}
	offset := 0
	inProgress := false
	if segmented {
		if input.Offset != nil {
			offset = *input.Offset
		}
		if input.InProgress != nil {
			inProgress = *input.InProgress
		}
		if input.ChunkIndex != nil && *input.ChunkIndex < 0 {
			diagnosticReceiptError(c, extensionlogs.ErrBatch)
			return
		}
		if offset < 0 || offset > service.MaxClientRunLogTextBytes || len(input.Text) > service.MaxClientRunLogSegmentBytes ||
			(len(input.Text) == 0 && (offset == 0 || inProgress)) {
			diagnosticReceiptError(c, extensionlogs.ErrBatch)
			return
		}
	} else if len(input.Text) == 0 || len(input.Text) > service.MaxClientRunLogTextBytes {
		diagnosticReceiptError(c, extensionlogs.ErrBatch)
		return
	}
	db := diagnosticDB()
	if db == nil {
		diagnosticReceiptError(c, errors.New("diagnostic database unavailable"))
		return
	}
	store := service.AgreementStore{DB: db.WithContext(r.Context()), Scope: service.AgreementNativeBrowser}
	err := commitClientRunLog(db, func() error {
		return store.WithDiagnosticReceiptConsentTx(agreementProof(c), func(owner int32, _ string, tx *gorm.DB) error {
			logs, err := currentClientRunLogs(tx, true)
			if err != nil {
				return err
			}
			if segmented {
				return logs.SaveSegmentedRunLog(owner, session, offset, input.Text, input.Truncated, inProgress, input.StartedAt)
			}
			return logs.SaveNativeBrowser(owner, session, input.Text, input.Truncated, input.StartedAt)
		})
	})
	var mismatch *service.ClientRunLogOffsetMismatchError
	if errors.As(err, &mismatch) {
		c.JSON(http.StatusConflict, gin.H{"code": "run_log_offset_mismatch", "expected_offset": mismatch.ExpectedOffset})
		return
	}
	if errors.Is(err, service.ErrClientRunLogConflict) {
		c.JSON(http.StatusConflict, gin.H{"code": "run_log_conflict"})
		return
	}
	if err != nil {
		diagnosticReceiptError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
