package entity

// D04DiagnosticDeviceBinding ties consent to one active lifetime of an account
// device binding. A binding and an agreement device may each have one mapping.
type D04DiagnosticDeviceBinding struct {
	BindingID         int64  `gorm:"column:binding_id;type:bigint;primaryKey;autoIncrement:false" json:"-"`
	AgreementDeviceID string `gorm:"column:agreement_device_id;type:varchar(36);not null;uniqueIndex:uk_d04_diagnostic_agreement_device" json:"-"`
	ReleaseID         int64  `gorm:"column:release_id;type:bigint;not null" json:"-"`
	ConsentEpoch      int64  `gorm:"column:consent_epoch;type:bigint;not null" json:"-"`
	BindingGeneration int64  `gorm:"column:binding_generation;type:bigint;not null" json:"-"`
	TokenID           int32  `gorm:"column:token_id;type:int;not null" json:"-"`
}

func (D04DiagnosticDeviceBinding) TableName() string {
	return "d04_diagnostic_device_bindings"
}
