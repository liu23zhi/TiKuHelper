package entity

// One row per business device. BindingID links the current owner without
// copying the raw device ID, access key or installation proof. Admission can
// establish that link without reporting a state (ReceivedUS == 0).
type ExtensionSwitchState struct {
	DeviceKey         string `gorm:"type:char(64);primaryKey" json:"-"`
	InstallationKey   string `gorm:"type:char(64);not null;uniqueIndex" json:"-"`
	BindingID         int64  `gorm:"not null;index" json:"-"`
	BindingGeneration int64  `gorm:"not null" json:"-"`
	Enabled           bool   `gorm:"not null" json:"-"`
	ReceivedUS        int64  `gorm:"not null" json:"-"`
}

// DeviceKey here is a keyed per-hour pseudonym, distinct from the live key.
// A device can have at most one day stamp for each Beijing hour. There are
// no user IDs, individual event timestamps or counters in this table.
// LastDay becomes zero outside the 30-day window. The key remains for all time.
type ExtensionSwitchHour struct {
	DeviceKey string `gorm:"type:char(64);primaryKey" json:"-"`
	Hour      int    `gorm:"primaryKey;autoIncrement:false" json:"-"`
	LastDay   int    `gorm:"not null;index" json:"-"`
}

// ExtensionSwitchHistoryKey is private to the aggregation service. It is
// independent of authentication keys, which can change during normal operation.
type ExtensionSwitchHistoryKey struct {
	ID       int    `gorm:"primaryKey;autoIncrement:false" json:"-"`
	Material []byte `gorm:"type:blob;not null" json:"-"`
}
