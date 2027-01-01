package controller

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"regexp"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

const scriptReadyPath = "/api/extension-logs/script-ready"

var scriptReadyVersion = regexp.MustCompile(`^[0-9]{1,6}(\.[0-9]{1,6}){2}$`)

type scriptReadyInput struct {
	Version     string `json:"version"`
	ContentHash string `json:"content_hash"`
}

func localLoopbackScriptReadyHTTP(r *http.Request) bool {
	if r == nil || !service.IsLocalSiteAuthority(r.Host) {
		return false
	}
	peer := agreementPeer(r.RemoteAddr)
	if !peer.IsValid() || !peer.IsLoopback() {
		return false
	}
	if directClientHeaders(r.Header) {
		return true
	}
	// Bundled localhost gateway forwards a single loopback X-Forwarded-For.
	xff := r.Header.Values("X-Forwarded-For")
	if len(xff) != 1 {
		return false
	}
	ip, err := netip.ParseAddr(strings.TrimSpace(xff[0]))
	return err == nil && ip.Zone() == "" && ip.Unmap().IsLoopback()
}

func ScriptDiagnosticReady(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	r := c.Request
	if !service.SiteHostsEmpty() && !service.IsConfiguredSiteAuthority(r.Host) && !c.GetBool(scriptReadyLeaseHostKey) {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	if r.TLS == nil && !c.GetBool(privateClientHTTPKey) && !localLoopbackScriptReadyHTTP(r) && (!c.GetBool(scriptProxyHTTPSKey) || len(r.Header.Values("X-Forwarded-Proto")) != 1) {
		c.JSON(http.StatusForbidden, gin.H{"code": "https_required"})
		return
	}
	if len(r.Header.Values("Authorization")) != 1 || len(r.Header.Values("X-Script-Identity")) != 1 ||
		len(r.Header.Values(agreementDeviceHeader)) != 0 || len(r.Header.Values("Cookie")) != 0 {
		diagnosticReceiptError(c, service.ErrAgreementProof)
		return
	}
	get := r.Method == http.MethodGet
	if r.URL.RawQuery != "" || r.URL.ForceQuery || r.URL.RawPath != "" || (get && r.ContentLength != 0) {
		diagnosticReceiptError(c, extensionlogs.ErrBatch)
		return
	}
	var input scriptReadyInput
	if !get {
		if r.Method != http.MethodPost || len(r.Header.Values("Content-Type")) != 1 || c.ContentType() != "application/json" {
			diagnosticReceiptError(c, extensionlogs.ErrBatch)
			return
		}
		var raw json.RawMessage
		if !readLogJSON(c, &raw, 512) {
			return
		}
		if exactOwnedReadinessFields(raw, "version", "content_hash") == nil || json.Unmarshal(raw, &input) != nil ||
			!scriptReadyVersion.MatchString(input.Version) {
			diagnosticReceiptError(c, extensionlogs.ErrBatch)
			return
		}
	}
	db := diagnosticDB()
	if db == nil {
		diagnosticReceiptError(c, errors.New("diagnostic database unavailable"))
		return
	}
	store := service.AgreementStore{DB: db.WithContext(r.Context())}
	var contentHash string
	err := store.WithScriptReadyConsent(r.Header.Get("Authorization"), r.Header.Get("X-Script-Identity"), agreementSource(c), r.Host, func(grant service.ScriptReadyGrant, _ *gorm.DB) error {
		if get {
			p, err := extensionLogFiles.Policy()
			if err != nil {
				return err
			}
			if !p.Enabled && !grant.DebugMode {
				return extensionlogs.ErrDisabled
			}
			contentHash = grant.ContentHash
			return nil
		}
		if input.ContentHash != grant.ContentHash {
			return service.ErrDiagnosticConsent
		}
		meta := extensionlogs.Session{Mode: extensionlogs.ModeExam, Version: input.Version, DeviceID: grant.Device, LaunchID: grant.Launch}
		batch := extensionlogs.ReceiptBatch{BatchID: grant.Batch, Entries: []extensionlogs.ReceiptEvent{{
			EventID: grant.Event, EventSeq: 1, Time: grant.ActivatedAt.UTC().Format("2006-01-02T15:04:05.000Z"), Level: "info", Event: "sync.success",
		}}}
		// AppendReceipt rechecks policy and reads back the complete journal
		// proof, including the hashed device, version and event digest.
		proof, err := extensionLogFiles.AppendReceipt(r.Context(), grant.Owner, meta, batch)
		if err != nil {
			return err
		}
		if proof.Scope.OwnerID != grant.Owner || proof.Scope.Mode != meta.Mode || proof.Scope.LaunchID != grant.Launch ||
			proof.BatchID != grant.Batch || proof.Accepted != 1 || len(proof.AcceptedEventIDs) != 1 || proof.AcceptedEventIDs[0] != grant.Event {
			return extensionlogs.ErrReceiptConflict
		}
		return nil
	})
	if get && (errors.Is(err, service.ErrDiagnosticConsent) || errors.Is(err, extensionlogs.ErrDisabled)) {
		c.JSON(http.StatusOK, gin.H{"enabled": false})
	} else if err != nil {
		diagnosticReceiptError(c, err)
	} else if get {
		c.JSON(http.StatusOK, struct {
			Enabled     bool   `json:"enabled"`
			ContentHash string `json:"content_hash"`
		}{true, contentHash})
	} else {
		c.Status(http.StatusNoContent)
	}
}
