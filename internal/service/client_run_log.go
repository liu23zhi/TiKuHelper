package service

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	MaxClientRunLogTextBytes    = 2 * 1024 * 1024
	MaxClientRunLogSegmentBytes = 256 * 1024
)

var (
	ErrClientRunLogInvalid        = errors.New("客户端运行日志格式无效")
	ErrClientRunLogConflict       = errors.New("该次运行已经保存了另一份客户端日志")
	ErrClientRunLogOffsetMismatch = errors.New("客户端运行日志分段偏移不一致")
)

// ClientRunLogOffsetMismatchError reports the server's committed UTF-8 byte
// length so a segmented uploader can re-align its cursor and resend safely.
type ClientRunLogOffsetMismatchError struct {
	ExpectedOffset int
}

func (e *ClientRunLogOffsetMismatchError) Error() string {
	return fmt.Sprintf("%s（expected_offset=%d）", ErrClientRunLogOffsetMismatch.Error(), e.ExpectedOffset)
}

func (e *ClientRunLogOffsetMismatchError) Unwrap() error {
	return ErrClientRunLogOffsetMismatch
}

type ClientRunLogFilter struct {
	UserID      int32
	Mode        string
	DeviceID    string
	LaunchID    string
	AuxDeviceSN string
}

type ClientRunLogSummary struct {
	ID          int64     `json:"id"`
	UserID      int32     `json:"user_id"`
	Username    string    `json:"username,omitempty"`
	Mode        string    `json:"mode"`
	DeviceID    string    `json:"device_id"`
	BrowserID   string    `json:"browser_id,omitempty"`
	AuxDeviceSN string    `json:"aux_device_sn,omitempty"`
	LaunchID    string    `json:"launch_id"`
	Version     string    `json:"version"`
	Bytes       int       `json:"bytes"`
	Lines       int       `json:"lines"`
	Truncated   bool      `json:"truncated"`
	InProgress  bool      `json:"in_progress"`
	StartedAt   time.Time `json:"started_at"`
	ReceivedAt  time.Time `json:"received_at"`
}

type ClientRunLogDetail struct {
	ClientRunLogSummary
	Text string `json:"text"`
}

func clientRunLogSummary(log entity.ClientRunLog, username string) ClientRunLogSummary {
	return ClientRunLogSummary{
		ID: log.ID, UserID: log.UserID, Username: username, Mode: log.Mode, DeviceID: log.DeviceKey, BrowserID: log.BrowserID, AuxDeviceSN: log.AuxDeviceSN, LaunchID: log.LaunchID,
		Version: log.Version, Bytes: log.ByteCount, Lines: log.LineCount, Truncated: log.Truncated, InProgress: log.InProgress,
		StartedAt: log.StartedAt, ReceivedAt: log.ReceivedAt,
	}
}

func normalizeClientRunLogDeviceID(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return ""
	}
	return "h:" + strings.TrimPrefix(value, "h:")
}

// ClientRunLogStore scopes both native modes to the same retention budget.
// Save and prune operations use the caller's transaction, including the
// existing authorization transaction for a diagnostic upload.
type ClientRunLogStore struct {
	DB     *gorm.DB
	Limits extensionlogs.RunLogLimits
}

// SaveScriptClientRunLogWithDB persists exactly one complete host log for an
// authorized script run. The owner/device/launch are derived by the caller
// from the live leased session, never accepted from the request body.
func SaveScriptClientRunLogWithDB(db *gorm.DB, grant ScriptReadyGrant, version, text string, truncated bool) error {
	return (ClientRunLogStore{DB: db}).SaveScript(grant, version, text, truncated)
}

func (s ClientRunLogStore) SaveScript(grant ScriptReadyGrant, version, text string, truncated bool) error {
	db := s.DB
	if db == nil || grant.Owner <= 0 || grant.Launch == "" || grant.Device == "" || grant.ActivatedAt.IsZero() {
		return ErrClientRunLogInvalid
	}
	if strings.TrimSpace(version) == "" || len(version) > 32 || len(text) == 0 || len(text) > MaxClientRunLogTextBytes ||
		strings.IndexByte(text, 0) >= 0 {
		return ErrClientRunLogInvalid
	}
	digest := sha256.Sum256([]byte(text))
	auxSN := ""
	if norm, ok := NormalizeAuxDeviceSN(grant.AuxDeviceSN); ok {
		auxSN = norm
	}
	entry := entity.ClientRunLog{
		UserID: grant.Owner, Mode: extensionlogs.ModeExam, LaunchID: grant.Launch,
		DeviceKey: extensionlogs.ReceiptDeviceID(grant.Device), AuxDeviceSN: auxSN, Version: version, Text: text,
		ContentHash: hex.EncodeToString(digest[:]), ByteCount: len(text),
		LineCount: lineCount(text), Truncated: truncated,
		StartedAt: grant.ActivatedAt.UTC(), ReceivedAt: time.Now().UTC(),
	}
	if err := s.save(entry); err != nil {
		return err
	}
	s.linkAuxUsageForGrant(grant, auxSN)
	return nil
}

// SaveScriptSnapshot persists an in-progress cumulative snapshot for a new
// streaming client. While the stored row is still in progress, a retry may
// repeat the same text or extend it by appending bytes. It may also finalize
// the same prefix. Shrinking, rewriting or reopening a finalized row conflicts.
// The final snapshot keeps the same launch row and therefore replaces the
// partial body instead of creating a second log entry.
func (s ClientRunLogStore) SaveScriptSnapshot(grant ScriptReadyGrant, version, text string, truncated, inProgress bool) error {
	db := s.DB
	if db == nil || grant.Owner <= 0 || grant.Launch == "" || grant.Device == "" || grant.ActivatedAt.IsZero() {
		return ErrClientRunLogInvalid
	}
	if strings.TrimSpace(version) == "" || len(version) > 32 || len(text) == 0 || len(text) > MaxClientRunLogTextBytes ||
		strings.IndexByte(text, 0) >= 0 {
		return ErrClientRunLogInvalid
	}
	digest := sha256.Sum256([]byte(text))
	auxSN := ""
	if norm, ok := NormalizeAuxDeviceSN(grant.AuxDeviceSN); ok {
		auxSN = norm
	}
	entry := entity.ClientRunLog{
		UserID: grant.Owner, Mode: extensionlogs.ModeExam, LaunchID: grant.Launch,
		DeviceKey: extensionlogs.ReceiptDeviceID(grant.Device), AuxDeviceSN: auxSN, Version: version, Text: text,
		ContentHash: hex.EncodeToString(digest[:]), ByteCount: len(text),
		LineCount: lineCount(text), Truncated: truncated, InProgress: inProgress,
		StartedAt: grant.ActivatedAt.UTC(), ReceivedAt: time.Now().UTC(),
	}
	var saveErr error
	if _, active := s.DB.Statement.ConnPool.(gorm.TxCommitter); active {
		saveErr = s.saveSnapshotInTx(entry)
	} else {
		saveErr = s.DB.Transaction(func(tx *gorm.DB) error {
			s.DB = tx
			return s.saveSnapshotInTx(entry)
		})
	}
	if saveErr == nil {
		s.linkAuxUsageForGrant(grant, auxSN)
	}
	return saveErr
}

func (s ClientRunLogStore) linkAuxUsageForGrant(grant ScriptReadyGrant, auxSN string) {
	if auxSN == "" || s.DB == nil || !s.DB.Migrator().HasTable(entity.TableNameAuxDeviceUsageLog) {
		return
	}
	var row entity.ClientRunLog
	if err := s.DB.Select("id").Where("user_id = ? AND mode = ? AND launch_id = ?", grant.Owner, extensionlogs.ModeExam, grant.Launch).First(&row).Error; err != nil {
		return
	}
	id := row.ID
	_ = RecordAuxDeviceUsageWithDB(s.DB, auxSN, grant.Owner, grant.ScriptID, grant.SessionID, &id, grant.Launch, "script_run_log", grant.ActivatedAt)
}

func (s ClientRunLogStore) saveSnapshotInTx(entry entity.ClientRunLog) error {
	var existing entity.ClientRunLog
	err := s.DB.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ? AND mode = ? AND launch_id = ?", entry.UserID, entry.Mode, entry.LaunchID).
		First(&existing).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if s.Limits.Limited && int64(entry.ByteCount) > s.Limits.RemainingBytes {
			return extensionlogs.ErrReceiptCapacity
		}
		if err := s.DB.Create(&entry).Error; err != nil {
			return err
		}
		return s.confirmSnapshotRetained(entry.ID)
	}
	if err != nil {
		return err
	}
	if !existing.InProgress {
		// A delayed duplicate of the finalized snapshot is idempotent. A late
		// partial cannot reopen a finalized row; different final content also
		// conflicts, preserving the old one-shot immutability guarantee.
		if existing.ContentHash == entry.ContentHash && existing.Truncated == entry.Truncated && existing.Version == entry.Version {
			return nil
		}
		return ErrClientRunLogConflict
	}
	if !strings.HasPrefix(entry.Text, existing.Text) || (existing.Truncated && !entry.Truncated) {
		return ErrClientRunLogConflict
	}
	if existing.ContentHash == entry.ContentHash && existing.InProgress == entry.InProgress &&
		existing.Truncated == entry.Truncated && existing.Version == entry.Version {
		return nil
	}
	if s.Limits.Limited && int64(entry.ByteCount) > s.Limits.RemainingBytes {
		return extensionlogs.ErrReceiptCapacity
	}
	entry.ID = existing.ID
	entry.StartedAt = existing.StartedAt
	entry.ReceivedAt = time.Now().UTC()
	updates := map[string]any{
		"version": entry.Version, "text": entry.Text, "content_hash": entry.ContentHash,
		"byte_count": entry.ByteCount, "line_count": entry.LineCount,
		"truncated": entry.Truncated, "in_progress": entry.InProgress, "received_at": entry.ReceivedAt,
	}
	if entry.AuxDeviceSN != "" && existing.AuxDeviceSN == "" {
		updates["aux_device_sn"] = entry.AuxDeviceSN
	}
	err = s.DB.Model(&entity.ClientRunLog{}).Where("id = ?", existing.ID).Updates(updates).Error
	if err != nil {
		return err
	}
	return s.confirmSnapshotRetained(existing.ID)
}

func (s ClientRunLogStore) confirmSnapshotRetained(id int64) error {
	removed, err := s.prune()
	if err != nil {
		return err
	}
	if removed == 0 {
		return nil
	}
	var kept int64
	if err = s.DB.Model(&entity.ClientRunLog{}).Where("id = ?", id).Count(&kept).Error; err != nil {
		return err
	}
	if kept != 1 {
		return extensionlogs.ErrReceiptCapacity
	}
	return nil
}

// SaveNativeBrowserClientRunLogWithDB persists one complete audit log for a
// browser session owned by the native multi-browser EXE. The owner comes from
// the authenticated personal token and current native-browser agreement. The
// session identifiers use the same validation/pseudonymisation as receipt-v1,
// so admin filtering sees the same hashed device ID as the receipt view.
func SaveNativeBrowserClientRunLogWithDB(db *gorm.DB, owner int32, session extensionlogs.Session, text string, truncated bool, startedAt time.Time) error {
	return (ClientRunLogStore{DB: db}).SaveNativeBrowser(owner, session, text, truncated, startedAt)
}

func (s ClientRunLogStore) SaveNativeBrowser(owner int32, session extensionlogs.Session, text string, truncated bool, startedAt time.Time) error {
	db := s.DB
	if db == nil || owner <= 0 || session.Mode != extensionlogs.ModeBrowser || !session.Valid() {
		return ErrClientRunLogInvalid
	}
	if len(text) == 0 || len(text) > MaxClientRunLogTextBytes || strings.IndexByte(text, 0) >= 0 ||
		startedAt.IsZero() || startedAt.Year() < 2000 || startedAt.After(time.Now().Add(5*time.Minute)) {
		return ErrClientRunLogInvalid
	}
	digest := sha256.Sum256([]byte(text))
	entry := entity.ClientRunLog{
		UserID: owner, Mode: extensionlogs.ModeBrowser, LaunchID: strings.ToLower(session.LaunchID),
		DeviceKey: extensionlogs.ReceiptDeviceID(session.DeviceID), BrowserID: session.BrowserID, Version: session.Version, Text: text,
		ContentHash: hex.EncodeToString(digest[:]), ByteCount: len(text), LineCount: lineCount(text),
		Truncated: truncated, StartedAt: startedAt.UTC(), ReceivedAt: time.Now().UTC(),
	}
	return s.save(entry)
}

// SaveSegmentedRunLog appends or finalizes a UTF-8 delta chunk for one
// authorized client run (native_browser, extension, or native_exam). Overlapping
// retries whose bytes match the stored slice are idempotent; gaps or mismatched
// overlaps return *ClientRunLogOffsetMismatchError with the committed offset so
// the client can self-heal without re-sending the entire log.
func (s ClientRunLogStore) SaveSegmentedRunLog(owner int32, session extensionlogs.Session, offset int, chunkText string, truncated, inProgress bool, startedAt time.Time) error {
	db := s.DB
	if db == nil || owner <= 0 || !extensionlogs.KnownMode(session.Mode) || !session.Valid() {
		return ErrClientRunLogInvalid
	}
	if offset < 0 || offset > MaxClientRunLogTextBytes || len(chunkText) > MaxClientRunLogSegmentBytes ||
		strings.IndexByte(chunkText, 0) >= 0 ||
		startedAt.IsZero() || startedAt.Year() < 2000 || startedAt.After(time.Now().Add(5*time.Minute)) {
		return ErrClientRunLogInvalid
	}
	// Empty chunks are only valid when finalizing an already-uploaded run.
	if len(chunkText) == 0 && (offset == 0 || inProgress) {
		return ErrClientRunLogInvalid
	}
	entry := entity.ClientRunLog{
		UserID: owner, Mode: session.Mode, LaunchID: strings.ToLower(session.LaunchID),
		DeviceKey: extensionlogs.ReceiptDeviceID(session.DeviceID), BrowserID: session.BrowserID,
		Version: session.Version, Truncated: truncated, InProgress: inProgress,
		StartedAt: startedAt.UTC(), ReceivedAt: time.Now().UTC(),
	}
	if _, active := s.DB.Statement.ConnPool.(gorm.TxCommitter); active {
		return s.saveSegmentedInTx(entry, offset, chunkText)
	}
	return s.DB.Transaction(func(tx *gorm.DB) error {
		s.DB = tx
		return s.saveSegmentedInTx(entry, offset, chunkText)
	})
}

func (s ClientRunLogStore) saveSegmentedInTx(entry entity.ClientRunLog, offset int, chunkText string) error {
	var existing entity.ClientRunLog
	err := s.DB.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("user_id = ? AND mode = ? AND launch_id = ?", entry.UserID, entry.Mode, entry.LaunchID).
		First(&existing).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if offset != 0 {
			return &ClientRunLogOffsetMismatchError{ExpectedOffset: 0}
		}
		if len(chunkText) == 0 {
			return ErrClientRunLogInvalid
		}
		if s.Limits.Limited && int64(len(chunkText)) > s.Limits.RemainingBytes {
			return extensionlogs.ErrReceiptCapacity
		}
		digest := sha256.Sum256([]byte(chunkText))
		entry.Text = chunkText
		entry.ContentHash = hex.EncodeToString(digest[:])
		entry.ByteCount = len(chunkText)
		entry.LineCount = lineCount(chunkText)
		if err := s.DB.Create(&entry).Error; err != nil {
			return err
		}
		return s.confirmSnapshotRetained(entry.ID)
	}
	if err != nil {
		return err
	}
	if !existing.InProgress {
		// Allow idempotent retries of already-finalized segments or empty finalize
		// calls matching the committed tail, while preventing reopening or mutation.
		if !entry.InProgress {
			if offset == existing.ByteCount && len(chunkText) == 0 {
				return nil
			}
			if offset >= 0 && offset+len(chunkText) <= existing.ByteCount &&
				existing.Text[offset:offset+len(chunkText)] == chunkText {
				return nil
			}
		}
		return ErrClientRunLogConflict
	}
	if offset > existing.ByteCount {
		return &ClientRunLogOffsetMismatchError{ExpectedOffset: existing.ByteCount}
	}
	overlapEnd := offset + len(chunkText)
	if overlapEnd > existing.ByteCount {
		overlapEnd = existing.ByteCount
	}
	overlapLen := overlapEnd - offset
	if overlapLen > 0 && existing.Text[offset:overlapEnd] != chunkText[:overlapLen] {
		return &ClientRunLogOffsetMismatchError{ExpectedOffset: existing.ByteCount}
	}
	suffix := chunkText[overlapLen:]
	mergedTruncated := existing.Truncated || entry.Truncated
	if len(suffix) == 0 {
		// Duplicate retry of an already-committed segment. Only write when
		// finalizing at the exact tail or advancing the truncated flag.
		finalizeTail := !entry.InProgress && offset+len(chunkText) == existing.ByteCount
		if !finalizeTail && mergedTruncated == existing.Truncated {
			return nil
		}
		nextInProgress := existing.InProgress && !finalizeTail
		now := time.Now().UTC()
		if err := s.DB.Model(&entity.ClientRunLog{}).Where("id = ?", existing.ID).Updates(map[string]any{
			"version": entry.Version, "truncated": mergedTruncated,
			"in_progress": nextInProgress, "received_at": now,
		}).Error; err != nil {
			return err
		}
		return s.confirmSnapshotRetained(existing.ID)
	}
	newByteCount := existing.ByteCount + len(suffix)
	if newByteCount > MaxClientRunLogTextBytes {
		return ErrClientRunLogInvalid
	}
	if s.Limits.Limited && int64(newByteCount) > s.Limits.RemainingBytes {
		return extensionlogs.ErrReceiptCapacity
	}
	fullText := existing.Text + suffix
	digest := sha256.Sum256([]byte(fullText))
	now := time.Now().UTC()
	if err := s.DB.Model(&entity.ClientRunLog{}).Where("id = ?", existing.ID).Updates(map[string]any{
		"version": entry.Version, "text": fullText,
		"content_hash": hex.EncodeToString(digest[:]),
		"byte_count":   newByteCount, "line_count": lineCount(fullText),
		"truncated": mergedTruncated, "in_progress": entry.InProgress, "received_at": now,
	}).Error; err != nil {
		return err
	}
	return s.confirmSnapshotRetained(existing.ID)
}

func (s ClientRunLogStore) save(entry entity.ClientRunLog) error {
	if _, active := s.DB.Statement.ConnPool.(gorm.TxCommitter); active {
		return s.saveInTx(entry)
	}
	return s.DB.Transaction(func(tx *gorm.DB) error {
		s.DB = tx
		return s.saveInTx(entry)
	})
}

func (s ClientRunLogStore) saveInTx(entry entity.ClientRunLog) error {
	// Eviction removes the body's unique key. Keep only a short-lived,
	// hashed receipt in the existing idempotency table so a lost 204 cannot
	// cause the same launch to evict newer logs. Never store the text twice.
	scope := fmt.Sprintf("run-log:%d:%s", entry.UserID, entry.Mode)
	receipt, fresh, err := ClaimIdempotencyWithDB(s.DB, scope, "client-run-log", entry.LaunchID, []byte(entry.ContentHash))
	if errors.Is(err, ErrIdempotencyConflict) {
		return ErrClientRunLogConflict
	}
	if err != nil {
		return err
	}
	if !fresh {
		if receipt.Status != IdempotencyStatusSucceeded {
			return ErrIdempotencyPending
		}
		return nil
	}
	if err := s.saveBody(entry); err != nil {
		return err
	}
	return CompleteIdempotencyWithDB(s.DB, receipt.ID, 204, nil)
}

func (s ClientRunLogStore) saveBody(entry entity.ClientRunLog) error {
	// Reject an individually impossible upload before it can evict any history.
	if s.Limits.Limited && int64(entry.ByteCount) > s.Limits.RemainingBytes {
		return extensionlogs.ErrReceiptCapacity
	}
	result := s.DB.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}, {Name: "mode"}, {Name: "launch_id"}},
		DoNothing: true,
	}).Create(&entry)
	if result.Error != nil {
		return result.Error
	}
	// CLIENT_FOUND_ROWS can report a matched MySQL no-op as one affected row.
	// Never reload a multi-megabyte body merely to validate a retry.
	if result.RowsAffected != 1 || s.DB.Dialector.Name() == "mysql" {
		var existing entity.ClientRunLog
		if err := s.DB.Select("id", "content_hash").Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("user_id = ? AND mode = ? AND launch_id = ?", entry.UserID, entry.Mode, entry.LaunchID).
			First(&existing).Error; err != nil {
			return err
		}
		if existing.ContentHash != entry.ContentHash {
			return ErrClientRunLogConflict
		}
		entry.ID = existing.ID
	}
	removed, err := s.prune()
	if err != nil || removed == 0 {
		return err
	}
	// A retry never advances the original receiving time. Do not acknowledge
	// success if the entry itself fell outside the retained prefix.
	var kept int64
	if err = s.DB.Model(&entity.ClientRunLog{}).Where("id = ?", entry.ID).Count(&kept).Error; err != nil {
		return err
	}
	if kept != 1 {
		return extensionlogs.ErrReceiptCapacity
	}
	return nil
}

func lineCount(text string) int {
	if text == "" {
		return 0
	}
	n := strings.Count(text, "\n")
	if !strings.HasSuffix(text, "\n") {
		n++
	}
	return n
}

func ListClientRunLogsWithDB(db *gorm.DB, filter ClientRunLogFilter, limit int, beforeID int64) ([]ClientRunLogSummary, int64, error) {
	return (ClientRunLogStore{DB: db}).List(filter, limit, beforeID)
}

func (s ClientRunLogStore) List(filter ClientRunLogFilter, limit int, beforeID int64) ([]ClientRunLogSummary, int64, error) {
	db := s.DB
	if db == nil || limit < 1 || limit > 100 {
		return nil, 0, ErrClientRunLogInvalid
	}
	q, err := s.visible()
	if err != nil {
		return nil, 0, err
	}
	q = q.Select("id, user_id, mode, launch_id, device_key, browser_id, aux_device_sn, version, byte_count, line_count, truncated, in_progress, started_at, received_at")
	if filter.UserID > 0 {
		q = q.Where("user_id = ?", filter.UserID)
	}
	if filter.Mode != "" {
		q = q.Where("mode = ?", filter.Mode)
	}
	if device := normalizeClientRunLogDeviceID(filter.DeviceID); device != "" {
		q = q.Where("device_key = ?", device)
	}
	if launch := strings.ToLower(strings.TrimSpace(filter.LaunchID)); launch != "" {
		q = q.Where("launch_id = ?", launch)
	}
	if sn := strings.ToUpper(strings.TrimSpace(filter.AuxDeviceSN)); sn != "" {
		q = q.Where("aux_device_sn = ?", sn)
	}
	if beforeID > 0 {
		q = q.Where("id < ?", beforeID)
	}
	var rows []entity.ClientRunLog
	if err := q.Order("id DESC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	next := int64(0)
	if len(rows) > limit {
		rows = rows[:limit]
		next = rows[len(rows)-1].ID
	}
	result := make([]ClientRunLogSummary, 0, len(rows))
	userIDs := make([]int32, 0, len(rows))
	for _, row := range rows {
		userIDs = append(userIDs, row.UserID)
	}
	usernames, _ := LookupUsernamesWithDB(db, userIDs)
	for _, row := range rows {
		result = append(result, clientRunLogSummary(row, usernames[row.UserID]))
	}
	return result, next, nil
}

func ReadClientRunLogWithDB(db *gorm.DB, id int64) (ClientRunLogDetail, error) {
	return (ClientRunLogStore{DB: db}).Read(id)
}

func (s ClientRunLogStore) Read(id int64) (ClientRunLogDetail, error) {
	db := s.DB
	if db == nil || id <= 0 {
		return ClientRunLogDetail{}, gorm.ErrRecordNotFound
	}
	q, err := s.visible()
	if err != nil {
		return ClientRunLogDetail{}, err
	}
	var row entity.ClientRunLog
	if err := q.First(&row, id).Error; err != nil {
		return ClientRunLogDetail{}, err
	}
	usernames, _ := LookupUsernamesWithDB(db, []int32{row.UserID})
	return ClientRunLogDetail{ClientRunLogSummary: clientRunLogSummary(row, usernames[row.UserID]), Text: row.Text}, nil
}

// All three client run-log modes share the same retention budget.
func (s ClientRunLogStore) managed() *gorm.DB {
	return s.DB.Model(&entity.ClientRunLog{}).Where("mode IN ?", []string{extensionlogs.ModeExtension, extensionlogs.ModeBrowser, extensionlogs.ModeExam})
}

// retention computes one global predicate before filtering or pagination.
// The byte count is measured from the UTF-8 text on ingestion. The SUM stays
// in SQL. Only an over-budget store needs to stream the oldest metadata
// until it has identified the exact (received_at, id) removal boundary.
func (s ClientRunLogStore) retention() (string, []any, error) {
	var conditions []string
	var args []any
	if !s.Limits.Cutoff.IsZero() {
		conditions = append(conditions, "received_at > ?")
		args = append(args, s.Limits.Cutoff)
	}
	if !s.Limits.Limited {
		return strings.Join(conditions, " AND "), args, nil
	}
	if s.Limits.RemainingBytes < 0 {
		return "", nil, extensionlogs.ErrPolicy
	}
	if s.Limits.RemainingBytes == 0 {
		return "1 = 0", nil, nil
	}
	// A previously permitted single log may exceed a newly lowered cap.
	// Discard such entries first, rather than losing all smaller ones too.
	conditions = append(conditions, "byte_count <= ?")
	args = append(args, s.Limits.RemainingBytes)
	where := strings.Join(conditions, " AND ")
	var total int64
	if err := s.managed().Where(where, args...).Select("COALESCE(SUM(byte_count), 0)").Scan(&total).Error; err != nil {
		return "", nil, err
	}
	excess := total - s.Limits.RemainingBytes
	if excess <= 0 {
		return where, args, nil
	}
	rows, err := s.managed().Where(where, args...).Select("id, received_at, byte_count").Order("received_at ASC, id ASC").Rows()
	if err != nil {
		return "", nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, size int64
		var received time.Time
		if err := rows.Scan(&id, &received, &size); err != nil {
			return "", nil, err
		}
		excess -= size
		if excess <= 0 {
			if err := rows.Close(); err != nil {
				return "", nil, err
			}
			return where + " AND (received_at > ? OR (received_at = ? AND id > ?))", append(args, received, received, id), nil
		}
	}
	if err := rows.Err(); err != nil {
		return "", nil, err
	}
	return "", nil, errors.New("run-log retention boundary unavailable")
}

func (s ClientRunLogStore) visible() (*gorm.DB, error) {
	where, args, err := s.retention()
	if err != nil {
		return nil, err
	}
	return s.managed().Where(where, args...), nil
}

func (s ClientRunLogStore) prune() (int64, error) {
	if s.DB == nil {
		return 0, ErrClientRunLogInvalid
	}
	where, args, err := s.retention()
	if err != nil || where == "" {
		return 0, err
	}
	res := s.managed().Where("NOT ("+where+")", args...).Delete(&entity.ClientRunLog{})
	return res.RowsAffected, res.Error
}

func (s ClientRunLogStore) Prune() error {
	_, err := s.prune()
	return err
}

func PruneClientRunLogsWithDB(db *gorm.DB, cutoff time.Time) error {
	if db == nil || cutoff.IsZero() {
		return nil
	}
	return (ClientRunLogStore{DB: db, Limits: extensionlogs.RunLogLimits{Cutoff: cutoff}}).Prune()
}

// CheckpointClientRunLogs forces committed SQLite WAL frames into the main
// database file before the upload request is acknowledged. Docker Desktop
// bind mounts can lose uncheckpointed WAL frames when a container is recreated,
// which made complete run logs disappear even though the INSERT succeeded.
// MySQL/PostgreSQL are already durable and need no equivalent step.
func CheckpointClientRunLogs(db *gorm.DB) error {
	if db == nil || db.Dialector.Name() != "sqlite" {
		return nil
	}
	row := db.Raw("PRAGMA wal_checkpoint(TRUNCATE)").Row()
	if row == nil {
		return errors.New("SQLite run-log checkpoint returned no result")
	}
	var busy, logFrames, checkpointed int
	if err := row.Scan(&busy, &logFrames, &checkpointed); err != nil {
		return err
	}
	if busy != 0 {
		return fmt.Errorf("SQLite run-log checkpoint is busy (log=%d checkpointed=%d)", logFrames, checkpointed)
	}
	return nil
}
