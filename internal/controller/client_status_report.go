package controller

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/internal/service"
)

var errDiagnosticStatusNoticeRequired = errors.New("published agreement does not authorize client status reports")

// UploadClientStatusReport preserves the TLS, credential and current consent
// checks of diagnosticGrant. The approved diagnostic agreement covers receipt
// events but does not disclose the separate queue/error report. No published
// agreement is approved for status ingestion yet; never persist this request.
func UploadClientStatusReport(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1024))
	if !validClientStatusJSON(dec) {
		c.JSON(http.StatusBadRequest, gin.H{"code": "invalid_status_report"})
		return
	}
	device := strings.TrimSpace(c.Query("device_id"))
	if device == "" {
		c.JSON(http.StatusBadRequest, gin.H{"code": "missing_device_id"})
		return
	}
	if !(extensionlogs.Filter{DeviceID: device}).Valid() {
		c.JSON(http.StatusBadRequest, gin.H{"code": "invalid_status_report"})
		return
	}
	err, ok := diagnosticGrant(c, c.Query("mode"), func(_ int32) error {
		p, err := extensionLogFiles.Policy()
		if err != nil || !p.Enabled {
			return err
		}
		return errDiagnosticStatusNoticeRequired
	})
	if !ok {
		return
	}
	switch {
	case errors.Is(err, service.ErrAgreementProof):
		c.JSON(http.StatusUnauthorized, gin.H{"code": "proof_required"})
	case errors.Is(err, service.ErrDiagnosticConsent):
		c.JSON(http.StatusUnprocessableEntity, gin.H{"code": "consent_required"})
	case errors.Is(err, errDiagnosticStatusNoticeRequired):
		c.JSON(http.StatusForbidden, gin.H{"code": "status_notice_required"})
	case err != nil:
		diagnosticWriteError(c, err)
	default:
		// A disabled policy is a no-op, not a durable acknowledgement.
		c.JSON(http.StatusOK, gin.H{"accepted": false})
	}
}

const maxD04PendingBatches = 64

// Require the reviewed D04 shape before attempting authentication. An explicit
// zero denotes demonstrated absence of eligible events, not a failed upload.
// Validation is not consent: this endpoint still never persists a report.
func validClientStatusJSON(dec *json.Decoder) bool {
	open, err := dec.Token()
	if err != nil || open != json.Delim('{') {
		return false
	}
	var queue *int
	var lastError *string
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return false
		}
		switch key {
		case "queued_batches":
			if queue != nil || dec.Decode(&queue) != nil || queue == nil || *queue < 0 || *queue > maxD04PendingBatches {
				return false
			}
		case "last_error":
			if lastError != nil || dec.Decode(&lastError) != nil || lastError == nil ||
				*lastError == "" || !extensionlogs.ValidClientStatusError(*lastError) {
				return false
			}
		default:
			return false
		}
	}
	close, err := dec.Token()
	if err != nil || close != json.Delim('}') || queue == nil || (*queue == 0 && lastError != nil) {
		return false
	}
	_, err = dec.Token()
	return errors.Is(err, io.EOF)
}
