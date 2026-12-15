package controller

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/internal/service"
)

func extensionSwitchPolicy() error {
	p, err := extensionLogFiles.Policy()
	if err != nil {
		return err
	}
	if !p.Enabled {
		return extensionlogs.ErrDisabled
	}
	return nil
}

func ReportExtensionSwitch(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if c.Request.TLS == nil && !c.GetBool(privateClientHTTPKey) && len(c.Request.Header.Values("X-Forwarded-Proto")) != 1 {
		c.JSON(http.StatusForbidden, gin.H{"code": "https_required"})
		return
	}
	store, cred, ok := d04StatusCredentials(c, "extension_switch")
	if !ok {
		return
	}
	if c.Request.URL.RawQuery != "" || c.Request.URL.RawPath != "" || c.ContentType() != "application/json" {
		c.JSON(400, gin.H{"code": "invalid_switch_state"})
		return
	}
	var raw json.RawMessage
	if !readLogJSON(c, &raw, 1024) {
		return
	}
	var report service.ExtensionSwitchReport
	if exactOwnedReadinessFields(raw, "device_id", "enabled", "changed") == nil || json.Unmarshal(raw, &report) != nil {
		c.JSON(400, gin.H{"code": "invalid_switch_state"})
		return
	}
	err := store.ReportExtensionSwitch(cred, report, extensionSwitchPolicy)
	switch {
	case err == nil:
		c.Status(http.StatusNoContent)
	case errors.Is(err, service.ErrExtensionSwitchBinding):
		c.JSON(409, gin.H{"code": "binding_required"})
	case errors.Is(err, service.ErrDiagnosticConsent), errors.Is(err, extensionlogs.ErrDisabled):
		diagnosticReceiptError(c, err)
	default:
		d04StatusError(c, err)
	}
}
