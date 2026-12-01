package registry

import (
	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func EnsureAgreementSchema(db *gorm.DB) error {
	if err := db.AutoMigrate(&entity.AgreementHead{}, &entity.AgreementDraft{}, &entity.AgreementRelease{}, &entity.AgreementDevice{}, &entity.AgreementConsent{}, &entity.AgreementDecision{}, &entity.D04DiagnosticDeviceBinding{}); err != nil {
		return err
	}
	// On fresh installs the device-pool migration creates the account bindings
	// table later. Only add the generation column here for existing tables.
	binding := &entity.AccountDeviceBinding{}
	m := db.Migrator()
	if m.HasTable(binding) && !m.HasColumn(binding, "D04Generation") {
		if err := m.AddColumn(binding, "D04Generation"); err != nil {
			return err
		}
	}
	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&entity.AgreementHead{ID: 1}).Error
}
