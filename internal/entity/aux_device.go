package entity

import "time"

const (
	TableNameAuxDevice          = "aux_devices"
	TableNameAuxFirmwareVersion = "aux_firmware_versions"
	TableNameAuxDeviceUsageLog  = "aux_device_usage_logs"

	AuxDeviceStatusNormal    = "normal"
	AuxDeviceStatusWhitelist = "whitelist"
	AuxDeviceStatusBlacklist = "blacklist"

	AuxDeviceAuthModeBlacklistOnly = "blacklist_only"
	AuxDeviceAuthModeWhitelistOnly = "whitelist_only"
)

// AuxDevice tracks a physical CH552 auxiliary hardware device keyed by its
// factory 4-byte chip unique ID (8 uppercase hex characters, ROM 0x3FFC..0x3FFF).
type AuxDevice struct {
	ID                int64      `gorm:"primaryKey;autoIncrement" json:"id"`
	SN                string     `gorm:"column:sn;type:varchar(16);not null;uniqueIndex:ux_aux_devices_sn" json:"sn"`
	Status            string     `gorm:"column:status;type:varchar(16);not null;default:normal;index:idx_aux_devices_status" json:"status"`
	Label             string     `gorm:"column:label;type:varchar(128);not null;default:''" json:"label"`
	Remark            string     `gorm:"column:remark;type:varchar(255);not null;default:''" json:"remark"`
	LastBoot0Version  int        `gorm:"column:last_boot0_version;not null;default:0" json:"lastBoot0Version"`
	LastBoot0Abi      int        `gorm:"column:last_boot0_abi;not null;default:0" json:"lastBoot0Abi"`
	LastBoot1Version  int        `gorm:"column:last_boot1_version;not null;default:0" json:"lastBoot1Version"`
	LastAppVersion    int        `gorm:"column:last_app_version;not null;default:0" json:"lastAppVersion"`
	LastSeenAt        *time.Time `gorm:"column:last_seen_at;index" json:"lastSeenAt,omitempty"`
	LastFlashAt       *time.Time `gorm:"column:last_flash_at" json:"lastFlashAt,omitempty"`
	LastFlashUserID   *int32     `gorm:"column:last_flash_user_id;index" json:"lastFlashUserId,omitempty"`
	LastFlashUsername string     `gorm:"column:last_flash_username;type:varchar(64);not null;default:''" json:"lastFlashUsername,omitempty"`
	CreatedBy         int32      `gorm:"column:created_by;not null;default:0" json:"createdBy"`
	CreatedAt         time.Time  `gorm:"column:created_at;autoCreateTime" json:"createdAt"`
	UpdatedAt         time.Time  `gorm:"column:updated_at;autoUpdateTime" json:"updatedAt"`
}

func (*AuxDevice) TableName() string { return TableNameAuxDevice }

// AuxFirmwareVersion stores an administrator-uploaded CH552 v3 unified firmware
// package parsed from firmware/Ch552WebHid (.bin / .hex / .json / .zip).
type AuxFirmwareVersion struct {
	ID              int32     `gorm:"primaryKey;autoIncrement" json:"id"`
	Version         string    `gorm:"column:version;type:varchar(64);not null" json:"version"`
	Filename        string    `gorm:"column:filename;type:varchar(255);not null" json:"filename"`
	Board           string    `gorm:"column:board;type:varchar(16);not null;default:CH552" json:"board"`
	ProtocolVersion int       `gorm:"column:protocol_version;not null;default:48" json:"protocolVersion"`
	LayoutID        int       `gorm:"column:layout_id;not null;default:1" json:"layoutId"`
	Boot0Version    int       `gorm:"column:boot0_version;not null;default:0" json:"boot0Version"`
	Boot0Abi        int       `gorm:"column:boot0_abi;not null;default:0" json:"boot0Abi"`
	Boot1Version    int       `gorm:"column:boot1_version;not null;default:0" json:"boot1Version"`
	AppVersion      int       `gorm:"column:app_version;not null;default:0" json:"appVersion"`
	CopierVersion   int       `gorm:"column:copier_version;not null;default:0" json:"copierVersion"`
	Boot0SHA256     string    `gorm:"column:boot0_sha256;type:char(64);not null;default:''" json:"boot0Sha256"`
	OnlyASHA256     string    `gorm:"column:onlya_sha256;type:char(64);not null;default:''" json:"onlyASha256"`
	CopierSHA256    string    `gorm:"column:copier_sha256;type:char(64);not null;default:''" json:"copierSha256"`
	FullSHA256      string    `gorm:"column:full_sha256;type:char(64);not null;index" json:"fullSha256"`
	Boot0Data       []byte    `gorm:"column:boot0_data;type:longblob;not null" json:"-"`
	OnlyAData       []byte    `gorm:"column:onlya_data;type:longblob;not null" json:"-"`
	CopierData      []byte    `gorm:"column:copier_data;type:longblob;not null" json:"-"`
	FullData        []byte    `gorm:"column:full_data;type:longblob;not null" json:"-"`
	ManifestJSON    string    `gorm:"column:manifest_json;type:text;not null" json:"-"`
	IsCurrent       bool      `gorm:"column:is_current;not null;default:false;index" json:"isCurrent"`
	Remark          string    `gorm:"column:remark;type:varchar(255);not null;default:''" json:"remark"`
	CreatedBy       int32     `gorm:"column:created_by;not null;default:0;index" json:"createdBy"`
	CreatedAt       time.Time `gorm:"column:created_at;autoCreateTime" json:"createdAt"`
}

func (*AuxFirmwareVersion) TableName() string { return TableNameAuxFirmwareVersion }

// AuxDeviceUsageLog links a detected CH552 chip SN to a script launch,
// ScriptRunSession, ClientRunLog, and UserID.
type AuxDeviceUsageLog struct {
	ID                 int64     `gorm:"primaryKey;autoIncrement" json:"id"`
	SN                 string    `gorm:"column:sn;type:varchar(16);not null;index:idx_aux_usage_sn" json:"sn"`
	UserID             int32     `gorm:"column:user_id;not null;index:idx_aux_usage_user" json:"userId"`
	ScriptID           int32     `gorm:"column:script_id;not null;index:idx_aux_usage_script" json:"scriptId"`
	ScriptRunSessionID int64     `gorm:"column:script_run_session_id;not null;default:0;index:idx_aux_usage_session" json:"scriptRunSessionId"`
	ClientRunLogID     *int64    `gorm:"column:client_run_log_id;index:idx_aux_usage_run_log" json:"clientRunLogId,omitempty"`
	LaunchID           string    `gorm:"column:launch_id;type:varchar(36);not null;default:'';index:idx_aux_usage_launch" json:"launchId,omitempty"`
	Source             string    `gorm:"column:source;type:varchar(32);not null;default:''" json:"source"`
	DetectedAt         time.Time `gorm:"column:detected_at;not null;index:idx_aux_usage_detected" json:"detectedAt"`
	CreatedAt          time.Time `gorm:"column:created_at;autoCreateTime" json:"createdAt"`
}

func (*AuxDeviceUsageLog) TableName() string { return TableNameAuxDeviceUsageLog }
