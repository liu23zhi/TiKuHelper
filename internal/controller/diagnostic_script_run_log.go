package controller

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

const (
	scriptRunLogPath      = "/api/extension-logs/script-run-log"
	scriptRunLogBodyLimit = 16 << 20
)

type scriptRunLogInput struct {
	Version     string `json:"version"`
	Text        string `json:"text"`
	Truncated   bool   `json:"truncated"`
	AuxDeviceSN string `json:"aux_device_sn"`
	// Nil is the legacy one-shot immutable upload. New streaming clients send
	// an explicit boolean: true while running, false for the final snapshot.
	InProgress *bool `json:"in_progress"`
}

var clientRunLogPolicy = func() (extensionlogs.Policy, error) {
	return extensionLogFiles.Policy()
}

// ScriptDiagnosticRunLog accepts the complete native-host audit log after a
// script run. The live leased session, current agreement and administrator
// policy authorize the upload; identity, device and launch keys are derived
// server-side and never taken from the request body.
func ScriptDiagnosticRunLog(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	r := c.Request
	if !service.SiteHostsEmpty() && !service.IsConfiguredSiteAuthority(r.Host) && !c.GetBool(scriptReadyLeaseHostKey) {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	if r.TLS == nil && !c.GetBool(privateClientHTTPKey) && !service.IsPrivateScriptHost(r.Host) &&
		(!c.GetBool(scriptProxyHTTPSKey) || len(r.Header.Values("X-Forwarded-Proto")) != 1) {
		c.JSON(http.StatusForbidden, gin.H{"code": "https_required"})
		return
	}
	if r.Method != http.MethodPost || r.URL.RawQuery != "" || r.URL.ForceQuery || r.URL.RawPath != "" {
		diagnosticReceiptError(c, extensionlogs.ErrBatch)
		return
	}
	if len(r.Header.Values("Authorization")) != 1 || len(r.Header.Values("X-Script-Identity")) != 1 ||
		len(r.Header.Values(agreementDeviceHeader)) != 0 || len(r.Header.Values("Cookie")) != 0 ||
		len(r.Header.Values("Content-Type")) != 1 || c.ContentType() != "application/json" {
		diagnosticReceiptError(c, service.ErrAgreementProof)
		return
	}
	var input scriptRunLogInput
	if !readLogJSON(c, &input, scriptRunLogBodyLimit) {
		return
	}
	if !scriptReadyVersion.MatchString(input.Version) || len(input.Text) == 0 || len(input.Text) > service.MaxClientRunLogTextBytes ||
		strings.IndexByte(input.Text, 0) >= 0 {
		diagnosticReceiptError(c, extensionlogs.ErrBatch)
		return
	}
	db := diagnosticDB()
	if db == nil {
		diagnosticReceiptError(c, errors.New("diagnostic database unavailable"))
		return
	}
	store := service.AgreementStore{DB: db.WithContext(r.Context())}
	consentFn := store.WithScriptReadyConsent
	if input.InProgress == nil || !*input.InProgress {
		// Final sealed snapshots are allowed for 60s after client_ended so the
		// exiting EXE can release its exclusive slot first without blocking restarts.
		consentFn = store.WithScriptReadyConsentAllowClientEnded
	}
	err := commitClientRunLog(db, func() error {
		return consentFn(r.Header.Get("Authorization"), r.Header.Get("X-Script-Identity"), agreementSource(c), r.Host, func(grant service.ScriptReadyGrant, tx *gorm.DB) error {
			// Gate CH552 aux_device_sn persistence on the exact current v1.0
			// exam agreement disclosing aux_device_sn (or admin debugMode).
			candidateSN := strings.TrimSpace(input.AuxDeviceSN)
			if candidateSN == "" {
				candidateSN = grant.AuxDeviceSN
			}
			if normSN, ok := service.NormalizeAuxDeviceSN(candidateSN); ok &&
				(grant.DebugMode || service.AuxDeviceDiagnosticAgreementCurrent(tx, grant.Owner, grant.ScriptID)) {
				grant.AuxDeviceSN = normSN
			} else {
				grant.AuxDeviceSN = ""
			}
			// When an administrator explicitly enables developer debugMode on
			// this script, bypass the global log-collection toggle so all debug
			// logs are persisted for troubleshooting.
			logs, err := currentClientRunLogs(tx, !grant.DebugMode)
			if err != nil {
				return err
			}
			if input.InProgress == nil {
				return logs.SaveScript(grant, input.Version, input.Text, input.Truncated)
			}
			return logs.SaveScriptSnapshot(grant, input.Version, input.Text, input.Truncated, *input.InProgress)
		})
	})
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
