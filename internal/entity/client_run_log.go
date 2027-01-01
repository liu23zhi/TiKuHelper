package entity

import "time"

// ClientRunLog stores the complete native-host log for one authorized
// script run. IDs are the same hashed/pseudonymous identifiers used by the
// diagnostic receipt rows, so the run can be joined without storing tokens.
type ClientRunLog struct {
	ID          int64  `gorm:"primaryKey;autoIncrement" json:"id"`
	UserID      int32  `gorm:"not null;uniqueIndex:ux_client_run_log_scope,priority:1" json:"user_id"`
	Mode        string `gorm:"type:varchar(24);not null;uniqueIndex:ux_client_run_log_scope,priority:2" json:"mode"`
	LaunchID    string `gorm:"column:launch_id;type:varchar(36);not null;uniqueIndex:ux_client_run_log_scope,priority:3" json:"launch_id"`
	DeviceKey   string `gorm:"column:device_key;type:varchar(96);not null" json:"device_id"`
	BrowserID   string `gorm:"column:browser_id;type:varchar(128)" json:"browser_id,omitempty"`
	AuxDeviceSN string `gorm:"column:aux_device_sn;type:varchar(16);not null;default:'';index:idx_client_run_log_aux_sn" json:"aux_device_sn,omitempty"`
	Version     string `gorm:"type:varchar(32);not null" json:"version"`
	Text        string `gorm:"type:longtext;not null" json:"-"`
	ContentHash string `gorm:"column:content_hash;type:char(64);not null" json:"-"`
	ByteCount   int    `gorm:"not null" json:"bytes"`
	LineCount   int    `gorm:"not null" json:"lines"`
	Truncated   bool   `gorm:"not null" json:"truncated"`
	// InProgress marks a cumulative streaming snapshot that has not received
	// its final upload yet. Existing one-shot rows default to false (final).
	InProgress bool      `gorm:"not null;default:false" json:"in_progress"`
	StartedAt  time.Time `gorm:"not null" json:"started_at"`
	ReceivedAt time.Time `gorm:"not null;index:idx_client_run_log_received" json:"received_at"`
	UpdatedAt  time.Time `json:"-"`
}

func (ClientRunLog) TableName() string { return "client_run_logs" }
