package entity

// ScriptAddressReservation tracks active script address ownership and
// explicitly blocked legacy/conflicting addresses (script_id = 0). Short
// addresses are released when replaced or when the owning script is deleted.
type ScriptAddressReservation struct {
	AddressKey string `gorm:"column:address_key;type:char(64);primaryKey"`
	ScriptID   int32  `gorm:"column:script_id;not null;index"`
	Kind       string `gorm:"column:kind;type:varchar(5);not null"`
}

func (ScriptAddressReservation) TableName() string { return "script_address_reservations" }
