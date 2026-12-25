package controller

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/internal/service"
)

const diagnosticReceiptTransport = "receipt-v1"

// Legacy senders do not carry an agreement proof or a stable receipt. Tell a
// legitimate sender to stop instead of accepting ungated or unrepeatable writes.
func LegacyDiagnosticPolicy(c *gin.Context) {
	header, ok := diagnosticBearer(c)
	if !ok {
		return
	}
	if _, ok = diagnosticOwner(c, header, c.Query("mode")); !ok {
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"enabled": false})
}

func LegacyDiagnosticWrite(c *gin.Context) {
	if _, ok := diagnosticBearer(c); !ok {
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusForbidden, gin.H{"enabled": false, "code": "receipt_transport_required"})
}

func diagnosticGrant(c *gin.Context, mode string, use func(owner int32, installation string) error) (error, bool) {
	if !c.GetBool(privateClientHTTPKey) && !agreementTLS(c, "diagnostic_receipt") {
		return nil, false
	}
	if _, ok := diagnosticBearer(c); !ok {
		return nil, false
	}
	if !extensionlogs.KnownMode(mode) {
		c.JSON(http.StatusBadRequest, gin.H{"code": "invalid_mode"})
		return nil, false
	}
	cred := agreementProof(c)
	if (mode == extensionlogs.ModeExam) != (cred.Identity != "") {
		return service.ErrAgreementProof, true
	}
	db := diagnosticDB()
	if db == nil {
		return errors.New("diagnostic database unavailable"), true
	}
	c.Header("Cache-Control", "no-store")
	s := service.AgreementStore{DB: db.WithContext(c.Request.Context())}
	if mode == extensionlogs.ModeBrowser {
		s.Scope = service.AgreementNativeBrowser
	}
	return s.WithDiagnosticReceiptConsent(cred, use), true
}

func DiagnosticReceiptPolicy(c *gin.Context) {
	var enabled bool
	err, ok := diagnosticGrant(c, c.Query("mode"), func(_ int32, _ string) error {
		p, e := extensionLogFiles.Policy()
		enabled = e == nil && p.Enabled
		return e
	})
	if !ok {
		return
	}
	if err != nil && !errors.Is(err, service.ErrDiagnosticConsent) {
		diagnosticReceiptError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"enabled": enabled, "transport": diagnosticReceiptTransport})
}

type diagnosticPacket struct {
	extensionlogs.Session
	extensionlogs.ReceiptBatch
}
type diagnosticReceiptResponse struct {
	Scope       extensionlogs.Session `json:"scope"`
	BatchID     string                `json:"batch_id"`
	AcceptedIDs []string              `json:"accepted_event_ids"`
}

type diagnosticReceiptRequest struct {
	packet          diagnosticPacket
	ambiguousTiming bool
}

func (r *diagnosticReceiptRequest) UnmarshalJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r.packet); err != nil {
		return err
	}
	// The normal decoder overwrites earlier keys and accepts case variants.
	// For the event array and its ordering keys this can hide an invalid
	// event clock or sequence. Check the original keys before using values.
	fields, ok := diagnosticReceiptWireFields(data, "entries")
	if !ok || fields["entries"] == nil {
		r.ambiguousTiming = !ok
		return nil // absent entries remain subject to the existing batch check
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(fields["entries"], &entries); err != nil {
		return err
	}
	for _, entry := range entries {
		if _, ok := diagnosticReceiptWireFields(entry, "time", "event_seq"); !ok {
			r.ambiguousTiming = true
			break
		}
	}
	return nil
}

func diagnosticReceiptWireFields(data []byte, keys ...string) (map[string]json.RawMessage, bool) {
	dec := json.NewDecoder(bytes.NewReader(data))
	fields := make(map[string]json.RawMessage, len(keys))
	first, err := dec.Token()
	if err != nil || first != json.Delim('{') {
		return fields, err == nil && first == nil // null has no fields
	}
	for dec.More() {
		token, err := dec.Token()
		name, named := token.(string)
		var value json.RawMessage
		if err != nil || !named || dec.Decode(&value) != nil {
			return nil, false
		}
		for _, key := range keys {
			if strings.EqualFold(name, key) {
				if name != key || fields[key] != nil {
					return nil, false
				}
				fields[key] = value
				break
			}
		}
	}
	end, err := dec.Token()
	return fields, err == nil && end == json.Delim('}')
}

// This wire shape is intentionally narrower than the ordinary receipt packet.
// Check exact, required keys before decoding: encoding/json alone accepts
// duplicate and case-folded keys and treats null as an omitted scalar.
type ownedDiagnosticReadinessPacket diagnosticPacket

func (p *ownedDiagnosticReadinessPacket) UnmarshalJSON(data []byte) error {
	fields := exactOwnedReadinessFields(data, "mode", "version", "device_id", "launch_id", "batch_id", "entries")
	if fields == nil {
		return extensionlogs.ErrBatch
	}
	var entries []json.RawMessage
	if json.Unmarshal(fields["entries"], &entries) != nil || len(entries) != 1 ||
		exactOwnedReadinessFields(entries[0], "event_id", "event_seq", "time", "event", "level") == nil {
		return extensionlogs.ErrBatch
	}
	var packet diagnosticPacket
	if json.Unmarshal(data, &packet) != nil || packet.Mode != extensionlogs.ModeExam {
		return extensionlogs.ErrBatch
	}
	e := packet.Entries[0]
	if e.Event != "sync.success" || e.Level != "info" || e.EventSeq != 1 {
		return extensionlogs.ErrBatch
	}
	*p = ownedDiagnosticReadinessPacket(packet)
	return nil
}

func exactOwnedReadinessFields(data []byte, keys ...string) map[string]json.RawMessage {
	dec := json.NewDecoder(bytes.NewReader(data))
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return nil
	}
	fields := make(map[string]json.RawMessage, len(keys))
	for _, key := range keys {
		fields[key] = nil
	}
	remaining := len(keys)
	for dec.More() {
		token, err := dec.Token()
		key, _ := token.(string)
		if prev, known := fields[key]; err != nil || !known || prev != nil {
			return nil
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil || bytes.Equal(value, []byte("null")) {
			return nil
		}
		fields[key] = value
		remaining--
	}
	if token, err := dec.Token(); err != nil || token != json.Delim('}') || remaining != 0 {
		return nil
	}
	return fields
}

func UploadDiagnosticReceiptBatch(c *gin.Context) {
	uploadDiagnosticReceiptBatch(c, false)
}

// DiagnosticOwnedReadinessBatchHandler is for a private, explicitly mounted
// first-party readiness test service only. The production router continues to
// use UploadDiagnosticReceiptBatch and never mounts this handler.
func DiagnosticOwnedReadinessBatchHandler(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !service.SiteHostsEmpty() && !service.IsConfiguredSiteAuthority(c.Request.Host) {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	uploadDiagnosticReceiptBatch(c, true)
}

func uploadDiagnosticReceiptBatch(c *gin.Context, ownedReadinessOnly bool) {
	if !c.GetBool(privateClientHTTPKey) && !agreementTLS(c, "diagnostic_receipt") {
		return
	}
	if _, ok := diagnosticBearer(c); !ok {
		return
	}
	var b diagnosticPacket
	var ambiguousTiming bool
	if ownedReadinessOnly {
		var raw json.RawMessage
		if !readLogJSON(c, &raw, 64<<10) {
			return
		}
		if err := json.Unmarshal(raw, (*ownedDiagnosticReadinessPacket)(&b)); err != nil {
			diagnosticReceiptError(c, err)
			return
		}
	} else {
		var request diagnosticReceiptRequest
		if !readLogJSON(c, &request, 64<<10) {
			return
		}
		b, ambiguousTiming = request.packet, request.ambiguousTiming
	}
	var proof extensionlogs.ReceiptProof
	err, ok := diagnosticGrant(c, b.Mode, func(owner int32, installation string) error {
		// An exam receipt must use the installation whose consent was proven.
		if b.Mode == extensionlogs.ModeExam && b.DeviceID != installation {
			return service.ErrDiagnosticConsent
		}
		if ambiguousTiming {
			// Keep the locked store policy ahead of batch validation. Discard
			// ambiguous entries so an enabled store rejects them without writing.
			b.Entries = nil
		}
		var e error
		proof, e = extensionLogFiles.AppendReceipt(c.Request.Context(), owner, b.Session, b.ReceiptBatch)
		return e
	})
	if !ok {
		return
	}
	if err != nil {
		diagnosticReceiptError(c, err)
		return
	}
	c.JSON(http.StatusOK, diagnosticReceiptResponse{b.Session, proof.BatchID, proof.AcceptedEventIDs})
}

func diagnosticReceiptError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrAgreementProof):
		c.JSON(http.StatusUnauthorized, gin.H{"code": "proof_required"})
	case errors.Is(err, service.ErrDiagnosticConsent), errors.Is(err, extensionlogs.ErrDisabled):
		c.JSON(http.StatusForbidden, gin.H{"enabled": false, "code": "diagnostic_disabled"})
	case errors.Is(err, extensionlogs.ErrBatch):
		c.JSON(http.StatusBadRequest, gin.H{"code": "invalid_batch"})
	case errors.Is(err, service.ErrClientRunLogInvalid):
		c.JSON(http.StatusBadRequest, gin.H{"code": "invalid_batch"})
	case errors.Is(err, extensionlogs.ErrReceiptConflict):
		c.JSON(http.StatusConflict, gin.H{"code": "receipt_conflict"})
	case errors.Is(err, extensionlogs.ErrReceiptCapacity):
		c.JSON(http.StatusTooManyRequests, gin.H{"code": "diagnostic_capacity"})
	default:
		c.JSON(http.StatusServiceUnavailable, gin.H{"code": "diagnostic_unavailable"})
	}
}

func diagnosticReceiptFilter(c *gin.Context) (extensionlogs.Filter, bool) {
	f := extensionlogs.Filter{Mode: c.Query("mode"), DeviceID: c.Query("device_id"), BrowserID: c.Query("browser_id"), LaunchID: c.Query("launch_id")}
	if raw, ok := c.GetQuery("user_id"); ok {
		n, e := strconv.ParseInt(raw, 10, 32)
		if e != nil || n < 1 {
			return f, false
		}
		f.UserID = int32(n)
	}
	return f, f.Valid()
}

// Return only stable categories to the administrator. Filesystem paths and
// SQLite errors can contain private identifiers.
func adminReceiptReadError(c *gin.Context, err error) {
	reason := "read"
	var shared *extensionlogs.LogRootPermissionsError
	switch {
	case errors.As(err, &shared):
		reason = "root_permissions"
	case errors.Is(err, extensionlogs.ErrReceiptPath), errors.Is(err, fs.ErrPermission):
		reason = "storage"
	case errors.Is(err, extensionlogs.ErrPolicy):
		reason = "policy"
	case errors.Is(err, extensionlogs.ErrLegacyRecord):
		reason = "history"
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusServiceUnavailable, gin.H{"code": "diagnostic_unavailable", "reason": reason})
}

func AdminDiagnosticReceiptLogs(c *gin.Context) {
	f, ok := diagnosticReceiptFilter(c)
	n, err := strconv.Atoi(c.DefaultQuery("limit", "50"))
	if !ok || err != nil || n < 1 || n > 100 {
		c.JSON(http.StatusBadRequest, gin.H{"code": "invalid_filter"})
		return
	}
	page, err := extensionLogFiles.ReadAdminPreview(c.Request.Context(), f, n, c.Query("cursor"))
	if errors.Is(err, extensionlogs.ErrCursor) {
		c.JSON(http.StatusGone, gin.H{"code": "diagnostic_cursor_expired"})
		return
	}
	if err != nil {
		adminReceiptReadError(c, err)
		return
	}
	if names, lookupErr := service.LookupUsernamesWithDB(diagnosticDB(), receiptRowUserIDs(page.Entries)); lookupErr == nil {
		for i := range page.Entries {
			page.Entries[i].Username = names[page.Entries[i].UserID]
		}
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, page)
}

func AdminExportDiagnosticReceiptLogs(c *gin.Context) {
	f, ok := diagnosticReceiptFilter(c)
	if !ok || c.Query("cursor") != "" {
		c.JSON(http.StatusBadRequest, gin.H{"code": "invalid_filter"})
		return
	}
	rows, err := extensionLogFiles.ExportReceipts(c.Request.Context(), f, c.Query("snapshot"))
	if errors.Is(err, extensionlogs.ErrCursor) {
		c.JSON(http.StatusGone, gin.H{"code": "diagnostic_cursor_expired"})
		return
	}
	if errors.Is(err, extensionlogs.ErrDiagnosticExportLimit) {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"code": "narrow_diagnostic_filter"})
		return
	}
	if err != nil {
		adminReceiptReadError(c, err)
		return
	}
	if names, lookupErr := service.LookupUsernamesWithDB(diagnosticDB(), receiptRowUserIDs(rows)); lookupErr == nil {
		for i := range rows {
			rows[i].Username = names[rows[i].UserID]
		}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, row := range rows {
		if err = enc.Encode(row); err != nil {
			adminReceiptReadError(c, err)
			return
		}
	}
	c.Header("Cache-Control", "no-store")
	c.Header("Content-Disposition", `attachment; filename="diagnostic-receipts.jsonl"`)
	c.Data(http.StatusOK, "application/x-ndjson", buf.Bytes())
}
