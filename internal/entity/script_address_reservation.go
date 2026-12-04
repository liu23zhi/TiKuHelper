package entity

// ScriptAddressReservation keeps both types of address reserved until the
// owning script is deleted, even after authorization expiry or replacement.
type ScriptAddressReservation struct {
	AddressKey string `gorm:"column:address_key;type:char(64);primaryKey"`
	ScriptID   int32  `gorm:"column:script_id;not null;index"`
	Kind       string `gorm:"column:kind;type:varchar(5);not null"`
}

func (ScriptAddressReservation) TableName() string { return "script_address_reservations" }
