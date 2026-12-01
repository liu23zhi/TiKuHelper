package registry

import (
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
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

const defaultAgreementDraftMarker = "agreement_default_v1_draft_initialized"

// EnsureDefaultAgreementDraft initializes a new agreement workspace once. The
// marker and optional draft commit together, so editing or deleting the row
// does not cause startup to overwrite or recreate it.
func EnsureDefaultAgreementDraft(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var head entity.AgreementHead
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&head, 1).Error; err != nil {
			return err
		}

		var initialized int64
		if err := tx.Model(&entity.SystemSetting{}).Where(clause.Eq{Column: clause.Column{Name: "key"}, Value: defaultAgreementDraftMarker}).Count(&initialized).Error; err != nil {
			return err
		}
		if initialized != 0 {
			return nil
		}

		var drafts, releases int64
		if err := tx.Model(&entity.AgreementDraft{}).Count(&drafts).Error; err != nil {
			return err
		}
		if err := tx.Model(&entity.AgreementRelease{}).Count(&releases).Error; err != nil {
			return err
		}
		if drafts == 0 && releases == 0 && head.ReleaseID == 0 {
			draft := entity.AgreementDraft{Revision: 1, AgreementContent: service.ApprovedDiagnosticAgreementTemplate()}
			if err := tx.Create(&draft).Error; err != nil {
				return err
			}
		}
		setting := entity.SystemSetting{Key: defaultAgreementDraftMarker, Value: "1", Remark: "默认协议草稿已完成一次性初始化"}
		return tx.Create(&setting).Error
	})
}
