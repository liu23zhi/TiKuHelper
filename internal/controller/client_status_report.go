package controller

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/internal/middleware"
	"github.com/itihey/tikuAdapter/internal/service"
)

var errDiagnosticStatusNoticeRequired = errors.New("published agreement does not authorize client status reports")

// D04StatusTransportBoundary runs after the first-party Host and verified
// source middleware but before CORS, including for OPTIONS without credentials.
func D04StatusTransportBoundary(c *gin.Context) {
	if !middleware.DiagnosticStatusTransportPath(c.Request.URL.Path) {
		c.Next()
		return
	}
	c.Header("Cache-Control", "no-store")
	if c.Request.TLS == nil && len(c.Request.Header.Values("X-Forwarded-Proto")) != 1 {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"code": "https_required", "operation": "diagnostic_receipt"})
		return
	}
	if !agreementTLS(c, "diagnostic_receipt") {
		c.Abort()
		return
	}
	if agreementSource(c) == "" {
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"code": "diagnostic_unavailable"})
		return
	}
	c.Next()
}

// UploadClientStatusReport writes only the reviewed v1.1 status snapshot,
// using the authenticated binding's device identity, not a self-reported owner.
func UploadClientStatusReport(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1024))
	report, valid := decodeClientStatusJSON(dec)
	if !valid {
		c.JSON(http.StatusBadRequest, gin.H{"code": "invalid_status_report"})
		return
	}
	mode, device, valid := middleware.DiagnosticStatusTransportQuery(c.Request)
	if !valid {
		c.JSON(http.StatusBadRequest, gin.H{"code": "invalid_mode"})
		return
	}
	if device == "" {
		c.JSON(http.StatusBadRequest, gin.H{"code": "missing_device_id"})
		return
	}
	if !(extensionlogs.Filter{DeviceID: device}).Valid() {
		c.JSON(http.StatusBadRequest, gin.H{"code": "invalid_status_report"})
		return
	}
	store, cred, ok := d04StatusCredentials(c, "diagnostic_receipt")
	if !ok {
		return
	}
	store.Scope = mode
	var accepted bool
	err := store.WithDiagnosticStatusConsent(cred, func(int32, string) error { return nil })
	if errors.Is(err, service.ErrDiagnosticConsent) {
		// Keep the existing receipt-only response for older versions. This
		// branch cannot write snapshots even if consent changes mid-request.
		err = store.WithDiagnosticConsent(cred, func(int32) error {
			p, err := extensionLogFiles.Policy()
			if err != nil || !p.Enabled {
				return err
			}
			return errDiagnosticStatusNoticeRequired
		})
	} else if err == nil {
		// Recheck current status consent AND the real admitted device within
		// one transaction; the compatibility check above is never authority.
		err = store.WithD04AdmittedDevice(cred, device, func(owner int32, verifiedDevice string) error {
			var err error
			accepted, err = extensionLogFiles.SaveD04StatusSnapshot(owner, verifiedDevice, report)
			return err
		})
	}
	switch {
	case errors.Is(err, errDiagnosticStatusNoticeRequired):
		c.JSON(http.StatusForbidden, gin.H{"code": "status_notice_required"})
	case err != nil:
		d04StatusError(c, err)
	default:
		// A disabled policy is a no-op, not a durable acknowledgement.
		c.JSON(http.StatusOK, gin.H{"accepted": accepted})
	}
}

func d04StatusCredentials(c *gin.Context, op string) (service.AgreementStore, service.AgreementCredentials, bool) {
	if !(op == "extension_switch" && c.GetBool(privateClientHTTPKey)) && !agreementTLS(c, op) {
		return service.AgreementStore{}, service.AgreementCredentials{}, false
	}
	if _, ok := diagnosticBearer(c); !ok {
		return service.AgreementStore{}, service.AgreementCredentials{}, false
	}
	h := c.Request.Header
	if len(h.Values("Authorization")) != 1 || len(h.Values(agreementDeviceHeader)) != 1 ||
		len(h.Values("X-Script-Identity")) != 0 || len(h.Values("X-Script-Token")) != 0 {
		d04StatusError(c, service.ErrAgreementProof)
		return service.AgreementStore{}, service.AgreementCredentials{}, false
	}
	cred := agreementProof(c)
	db := diagnosticDB()
	if db == nil || cred.IP == "" {
		c.JSON(http.StatusServiceUnavailable, gin.H{"code": "diagnostic_unavailable"})
		return service.AgreementStore{}, service.AgreementCredentials{}, false
	}
	return service.AgreementStore{DB: db.WithContext(c.Request.Context())}, cred, true
}

func d04StatusError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrAgreementProof), errors.Is(err, service.ErrInvalidAccessTokenAuthorization):
		c.JSON(http.StatusUnauthorized, gin.H{"code": "proof_required"})
	case errors.Is(err, service.ErrDiagnosticConsent):
		c.JSON(http.StatusUnprocessableEntity, gin.H{"code": "consent_required"})
	case errors.Is(err, service.ErrD04DeviceBinding):
		c.JSON(http.StatusConflict, gin.H{"code": "binding_required"})
	case errors.Is(err, service.ErrDeviceHostAccountBanned):
		c.JSON(http.StatusForbidden, gin.H{"code": "ACCOUNT_BANNED"})
	case errors.Is(err, extensionlogs.ErrClientStatusReport), errors.Is(err, service.ErrDeviceHostInvalidIdentity):
		c.JSON(http.StatusBadRequest, gin.H{"code": "invalid_status_report"})
	default:
		c.JSON(http.StatusServiceUnavailable, gin.H{"code": "diagnostic_unavailable"})
	}
}

const maxD04PendingBatches = 64

// Require the reviewed D04 shape before attempting authentication. An explicit
// zero denotes demonstrated absence of eligible events, not a failed upload.
// Validation is not consent; the caller also checks the admitted device.
func decodeClientStatusJSON(dec *json.Decoder) (out extensionlogs.ClientStatusReport, ok bool) {
	open, err := dec.Token()
	if err != nil || open != json.Delim('{') {
		return out, false
	}
	var queue *int
	var lastError *string
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return out, false
		}
		switch key {
		case "queued_batches":
			if queue != nil || dec.Decode(&queue) != nil || queue == nil || *queue < 0 || *queue > maxD04PendingBatches {
				return out, false
			}
		case "last_error":
			if lastError != nil || dec.Decode(&lastError) != nil || lastError == nil ||
				*lastError == "" || !extensionlogs.ValidClientStatusError(*lastError) {
				return out, false
			}
		default:
			return out, false
		}
	}
	close, err := dec.Token()
	if err != nil || close != json.Delim('}') || queue == nil || (*queue == 0 && lastError != nil) {
		return out, false
	}
	_, err = dec.Token()
	if !errors.Is(err, io.EOF) {
		return out, false
	}
	out.QueuedBatches = *queue
	if lastError != nil {
		out.LastError = *lastError
	}
	return out, true
}
