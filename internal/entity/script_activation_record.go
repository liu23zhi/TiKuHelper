package entity

import "time"

const TableNameScriptActivationRecord = "script_activation_records"

// ScriptActivationRecord preserves the binding history when an unused code
// is returned and its entitlement can be linked to a different script.
type ScriptActivationRecord struct {
	ScriptID      int32     `gorm:"primaryKey;autoIncrement:false;index:idx_activation_record_owner,priority:4" json:"scriptId"`
	Action        string    `gorm:"primaryKey;size:8;index:idx_activation_record_owner,priority:2" json:"action"`
	UserID        int32     `gorm:"not null;index:idx_activation_record_owner,priority:1" json:"-"`
	EntitlementID int64     `gorm:"not null" json:"entitlementId"`
	ScriptName    string    `gorm:"size:128;not null" json:"scriptName"`
	CreatedAt     time.Time `gorm:"not null;index:idx_activation_record_owner,priority:3" json:"createdAt"`
	Restored      *bool     `json:"restored,omitempty"`
}

func (*ScriptActivationRecord) TableName() string { return TableNameScriptActivationRecord }
