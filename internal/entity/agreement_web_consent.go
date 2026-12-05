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
	AcceptedIP  *string    `gorm:"column:accepted_ip;type:varchar(45)" json:"-"` // only verified IPs from account consent writes
	ExpiresAt   *time.Time `gorm:"index"`                                        // only for anonymous browser receipts
}
