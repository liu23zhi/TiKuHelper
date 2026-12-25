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

const MaxClientRunLogTextBytes = 2 * 1024 * 1024

var (
	ErrClientRunLogInvalid  = errors.New("客户端运行日志格式无效")
	ErrClientRunLogConflict = errors.New("该次运行已经保存了另一份客户端日志")
)

type ClientRunLogFilter struct {
	UserID   int32
	Mode     string
	DeviceID string
	LaunchID string
}

type ClientRunLogSummary struct {
	ID         int64     `json:"id"`
	UserID     int32     `json:"user_id"`
	Username   string    `json:"username,omitempty"`
	Mode       string    `json:"mode"`
	DeviceID   string    `json:"device_id"`
	BrowserID  string    `json:"browser_id,omitempty"`
	LaunchID   string    `json:"launch_id"`
	Version    string    `json:"version"`
	Bytes      int       `json:"bytes"`
	Lines      int       `json:"lines"`
	Truncated  bool      `json:"truncated"`
	StartedAt  time.Time `json:"started_at"`
	ReceivedAt time.Time `json:"received_at"`
}

type ClientRunLogDetail struct {
	ClientRunLogSummary
	Text string `json:"text"`
}

func clientRunLogSummary(log entity.ClientRunLog, username string) ClientRunLogSummary {
	return ClientRunLogSummary{
		ID: log.ID, UserID: log.UserID, Username: username, Mode: log.Mode, DeviceID: log.DeviceKey, BrowserID: log.BrowserID, LaunchID: log.LaunchID,
		Version: log.Version, Bytes: log.ByteCount, Lines: log.LineCount, Truncated: log.Truncated,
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

// SaveScriptClientRunLogWithDB persists exactly one complete host log for an
// authorized script run. The owner/device/launch are derived by the caller
// from the live leased session, never accepted from the request body.
func SaveScriptClientRunLogWithDB(db *gorm.DB, grant ScriptReadyGrant, version, text string, truncated bool) error {
	if db == nil || grant.Owner <= 0 || grant.Launch == "" || grant.Device == "" || grant.ActivatedAt.IsZero() {
		return ErrClientRunLogInvalid
	}
	if strings.TrimSpace(version) == "" || len(version) > 32 || len(text) == 0 || len(text) > MaxClientRunLogTextBytes ||
		strings.IndexByte(text, 0) >= 0 {
		return ErrClientRunLogInvalid
	}
	digest := sha256.Sum256([]byte(text))
	entry := entity.ClientRunLog{
		UserID: grant.Owner, Mode: extensionlogs.ModeExam, LaunchID: grant.Launch,
		DeviceKey: extensionlogs.ReceiptDeviceID(grant.Device), Version: version, Text: text,
		ContentHash: hex.EncodeToString(digest[:]), ByteCount: len(text),
		LineCount: lineCount(text), Truncated: truncated,
		StartedAt: grant.ActivatedAt.UTC(), ReceivedAt: time.Now().UTC(),
	}
	result := db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}, {Name: "mode"}, {Name: "launch_id"}},
		DoNothing: true,
	}).Create(&entry)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 1 {
		return nil
	}
	var existing entity.ClientRunLog
	if err := db.Where("user_id = ? AND mode = ? AND launch_id = ?", entry.UserID, entry.Mode, entry.LaunchID).First(&existing).Error; err != nil {
		return err
	}
	if existing.ContentHash != entry.ContentHash {
		return ErrClientRunLogConflict
	}
	return nil
}

// SaveNativeBrowserClientRunLogWithDB persists one complete audit log for a
// browser session owned by the native multi-browser EXE. The owner comes from
// the authenticated personal token and current native-browser agreement. The
// session identifiers use the same validation/pseudonymisation as receipt-v1,
// so admin filtering sees the same hashed device ID as the receipt view.
func SaveNativeBrowserClientRunLogWithDB(db *gorm.DB, owner int32, session extensionlogs.Session, text string, truncated bool, startedAt time.Time) error {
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
	result := db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}, {Name: "mode"}, {Name: "launch_id"}},
		DoNothing: true,
	}).Create(&entry)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 1 {
		return nil
	}
	var existing entity.ClientRunLog
	if err := db.Where("user_id = ? AND mode = ? AND launch_id = ?", entry.UserID, entry.Mode, entry.LaunchID).First(&existing).Error; err != nil {
		return err
	}
	if existing.ContentHash != entry.ContentHash {
		return ErrClientRunLogConflict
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
	if db == nil || limit < 1 || limit > 100 {
		return nil, 0, ErrClientRunLogInvalid
	}
	q := db.Model(&entity.ClientRunLog{}).
		Select("id, user_id, mode, launch_id, device_key, browser_id, version, byte_count, line_count, truncated, started_at, received_at")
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
	if db == nil || id <= 0 {
		return ClientRunLogDetail{}, gorm.ErrRecordNotFound
	}
	var row entity.ClientRunLog
	if err := db.First(&row, id).Error; err != nil {
		return ClientRunLogDetail{}, err
	}
	usernames, _ := LookupUsernamesWithDB(db, []int32{row.UserID})
	return ClientRunLogDetail{ClientRunLogSummary: clientRunLogSummary(row, usernames[row.UserID]), Text: row.Text}, nil
}

func PruneClientRunLogsWithDB(db *gorm.DB, cutoff time.Time) error {
	if db == nil || cutoff.IsZero() {
		return nil
	}
	return db.Where("received_at < ?", cutoff).Delete(&entity.ClientRunLog{}).Error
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
