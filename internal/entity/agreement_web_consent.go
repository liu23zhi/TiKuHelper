package entity

import "time"

// AgreementWebConsent records acceptance independently of client/device and
// diagnostics choices. Scope keys separate browser digests from account IDs.
type AgreementWebConsent struct {
	ReleaseID   int64      `gorm:"primaryKey;autoIncrement:false"`
	Subject     string     `gorm:"type:varchar(66);primaryKey"`
	UserID      *int32     `gorm:"index"`
	ContentHash string     `gorm:"type:varchar(64);not null"`
	AcceptedAt  time.Time  `gorm:"not null"`
	ExpiresAt   *time.Time `gorm:"index"` // only for anonymous browser receipts
}
