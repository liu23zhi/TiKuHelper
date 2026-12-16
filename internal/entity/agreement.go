package entity

import "time"

// Only drafts are editable; releases contain their own complete copy.
type AgreementContent struct {
	Version string `gorm:"size:48;not null" json:"version"`
	Summary string `gorm:"type:text;not null" json:"summary"`
	Body    string `gorm:"type:mediumtext;not null" json:"body"`
}
type AgreementDraft struct {
	Scope            string `gorm:"column:client_scope;type:varchar(24);not null;default:''" json:"scope,omitempty"`
	ID               int64  `gorm:"primaryKey" json:"id"`
	Revision         int64  `gorm:"not null" json:"revision"`
	AgreementContent `gorm:"embedded"`
}
type AgreementRelease struct {
	Scope       string    `gorm:"column:client_scope;type:varchar(24);not null;default:'';uniqueIndex:uk_agreement_scope_version,priority:1" json:"scope,omitempty"`
	ID          int64     `gorm:"primaryKey" json:"id"`
	DraftID     int64     `gorm:"uniqueIndex;not null" json:"draftId"`
	Revision    int64     `gorm:"not null" json:"revision"`
	Version     string    `gorm:"type:varchar(48);not null;uniqueIndex:uk_agreement_scope_version,priority:2" json:"version"`
	Summary     string    `gorm:"type:text;not null" json:"summary"`
	Body        string    `gorm:"type:mediumtext;not null" json:"body"`
	PublishedAt time.Time `gorm:"not null" json:"publishedAt"`
}

// Each client has one publication pointer. Retired common rows are never used by a client.
type AgreementHead struct {
	Scope     string `gorm:"column:client_scope;type:varchar(24);not null;default:''"`
	ID        int    `gorm:"primaryKey;autoIncrement:false"`
	ReleaseID int64  `gorm:"not null;default:0"`
}
type AgreementDevice struct {
	ID         string `gorm:"primaryKey;type:varchar(36)" json:"deviceId"`
	SecretHash string `gorm:"type:varchar(64);not null;uniqueIndex" json:"-"`
	UserID     *int32 `gorm:"index" json:"userId"`
	ClientKind string `gorm:"size:24;not null" json:"clientKind"`
}
type AgreementConsent struct {
	ID         int64     `gorm:"primaryKey" json:"id"`
	ReleaseID  int64     `gorm:"not null;uniqueIndex:uk_agreement_device_version" json:"releaseId"`
	DeviceID   string    `gorm:"type:varchar(36);not null;uniqueIndex:uk_agreement_device_version;index:idx_agreement_consents_device" json:"deviceId"`
	UserID     *int32    `gorm:"index" json:"userId"`
	Version    string    `gorm:"size:48;not null" json:"version"`
	ClientKind string    `gorm:"size:24;not null" json:"clientKind"`
	AcceptedAt time.Time `gorm:"not null" json:"acceptedAt"`
	IP         string    `gorm:"size:45;not null" json:"ip"`
}

// AgreementDecision is the append-only, explicit action ledger for a published
// release and its proven logical installation. Legacy consent rows remain
// immutable receipts; these rows only change which decision is effective.
type AgreementDecision struct {
	ID         int64  `gorm:"primaryKey"`
	ReleaseID  int64  `gorm:"not null;uniqueIndex:uk_agreement_decision_epoch;uniqueIndex:uk_agreement_decision_request"`
	DeviceID   string `gorm:"type:varchar(36);not null;uniqueIndex:uk_agreement_decision_epoch;uniqueIndex:uk_agreement_decision_request;index:idx_agreement_decisions_device"`
	Epoch      int64  `gorm:"not null;uniqueIndex:uk_agreement_decision_epoch"`
	RequestID  string `gorm:"type:varchar(36);not null;uniqueIndex:uk_agreement_decision_request"`
	Action     string `gorm:"type:varchar(8);not null"`
	UserID     *int32
	ClientKind string    `gorm:"size:24;not null"`
	DecidedAt  time.Time `gorm:"not null"`
}

// AgreementUse connects a proven installation decision to a business device
// without copying either a bearer token, a proof or a raw business ID.
type AgreementUse struct {
	Binding   string `gorm:"primaryKey;type:varchar(64)"`
	ReleaseID int64  `gorm:"not null"`
	DeviceID  string `gorm:"type:varchar(36);not null;index"`
	Epoch     int64  `gorm:"not null"`
	// Display only. Zero indicates no confirmed active device binding.
	// These columns never grant access or replace the signed principal.
	AccountBindingID  int64 `gorm:"not null;default:0" json:"-"`
	BindingGeneration int64 `gorm:"not null;default:0" json:"-"`
}
