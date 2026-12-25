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
	scriptRunLogPath      = "/api/extension-logs/script-run-log"
	scriptRunLogBodyLimit = 16 << 20
)

type scriptRunLogInput struct {
	Version   string `json:"version"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated"`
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
	err := store.WithScriptReadyConsent(r.Header.Get("Authorization"), r.Header.Get("X-Script-Identity"), agreementSource(c), r.Host, func(grant service.ScriptReadyGrant, tx *gorm.DB) error {
		policy, err := clientRunLogPolicy()
		if err != nil {
			return err
		}
		if !policy.Enabled {
			return extensionlogs.ErrDisabled
		}
		if err := service.SaveScriptClientRunLogWithDB(tx, grant, input.Version, input.Text, input.Truncated); err != nil {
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
	// The log is already committed. Flush SQLite's WAL into the main file now:
	// otherwise a container recreation on a Docker Desktop bind mount can lose
	// the just-written run log even though this request succeeded.
	if checkpointErr := service.CheckpointClientRunLogs(db); checkpointErr != nil {
		logger.SysError("完整运行日志持久化检查点失败：" + logger.RedactSecrets(checkpointErr.Error()))
	}
	c.Status(http.StatusNoContent)
}
