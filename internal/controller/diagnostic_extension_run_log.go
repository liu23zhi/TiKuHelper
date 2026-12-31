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
	extensionRunLogPath      = "/api/extension-logs/extension-run-log"
	extensionRunLogBodyLimit = 1 << 20
)

type extensionRunLogInput struct {
	Version    string    `json:"version"`
	Text       string    `json:"text"`
	Truncated  bool      `json:"truncated"`
	DeviceID   string    `json:"device_id"`
	LaunchID   string    `json:"launch_id"`
	StartedAt  time.Time `json:"started_at"`
	Offset     int       `json:"offset"`
	ChunkIndex *int      `json:"chunk_index,omitempty"`
	InProgress bool      `json:"in_progress"`
}

// ExtensionDiagnosticRunLog accepts redacted segmented run-log chunks from the
// plain browser extension. It enforces the same HTTPS/private-HTTP transport,
// personal token, and v1.0 extension diagnostic consent lock as receipt-v1.
func ExtensionDiagnosticRunLog(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	r := c.Request
	if !c.GetBool(privateClientHTTPKey) && !agreementTLS(c, "diagnostic_receipt") {
		return
	}
	if r.Method != http.MethodPost || r.URL.RawQuery != "" || r.URL.ForceQuery || r.URL.RawPath != "" {
		diagnosticReceiptError(c, extensionlogs.ErrBatch)
		return
	}
	if len(r.Header.Values("Authorization")) != 1 || len(r.Header.Values(agreementDeviceHeader)) != 1 ||
		len(r.Header.Values("X-Client-Mode")) != 1 || r.Header.Get("X-Client-Mode") != extensionlogs.ModeExtension ||
		len(r.Header.Values("X-Script-Identity")) != 0 || len(r.Header.Values("Cookie")) != 0 ||
		len(r.Header.Values("Content-Type")) != 1 || c.ContentType() != "application/json" {
		diagnosticReceiptError(c, service.ErrAgreementProof)
		return
	}
	var input extensionRunLogInput
	if !readLogJSON(c, &input, extensionRunLogBodyLimit) {
		return
	}
	if input.ChunkIndex != nil && *input.ChunkIndex < 0 {
		diagnosticReceiptError(c, extensionlogs.ErrBatch)
		return
	}
	session := extensionlogs.Session{
		Mode:     extensionlogs.ModeExtension,
		Version:  input.Version,
		DeviceID: input.DeviceID,
		LaunchID: input.LaunchID,
	}
	if !session.Valid() || input.Offset < 0 || input.Offset > service.MaxClientRunLogTextBytes ||
		len(input.Text) > service.MaxClientRunLogSegmentBytes || strings.IndexByte(input.Text, 0) >= 0 ||
		(len(input.Text) == 0 && (input.Offset == 0 || input.InProgress)) {
		diagnosticReceiptError(c, extensionlogs.ErrBatch)
		return
	}
	db := diagnosticDB()
	if db == nil {
		diagnosticReceiptError(c, errors.New("diagnostic database unavailable"))
		return
	}
	store := service.AgreementStore{DB: db.WithContext(r.Context()), Scope: service.ClientKindExtension}
	err := commitClientRunLog(db, func() error {
		return store.WithDiagnosticReceiptConsentTx(agreementProof(c), func(owner int32, _ string, tx *gorm.DB) error {
			logs, err := currentClientRunLogs(tx, true)
			if err != nil {
				return err
			}
			return logs.SaveSegmentedRunLog(owner, session, input.Offset, input.Text, input.Truncated, input.InProgress, input.StartedAt)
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
