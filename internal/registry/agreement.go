package registry

import (
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func EnsureAgreementSchema(db *gorm.DB) error {
	if err := db.AutoMigrate(&entity.AgreementHead{}, &entity.AgreementDraft{}, &entity.AgreementRelease{}, &entity.AgreementDevice{}, &entity.AgreementConsent{}, &entity.AgreementDecision{}, &entity.AgreementWebConsent{}, &entity.D04DiagnosticDeviceBinding{},
		&entity.ExtensionSwitchState{}, &entity.ExtensionSwitchHour{}, &entity.ExtensionSwitchHistoryKey{}); err != nil {
		return err
	}
	// On fresh installs the device-pool migration creates the account bindings
	// table later. Only add the generation column here for existing tables.
	if err := ensureAccountDeviceBindingD04Generation(db); err != nil {
		return err
	}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&entity.AgreementHead{ID: 1}).Error; err != nil {
		return err
	}
	return service.InitializeExtensionSwitchPrivacy(db)
}

const (
	defaultAgreementDraftMarker   = "agreement_default_v1_draft_initialized"
	defaultAgreementReleaseMarker = "agreement_default_v1_release_initialized"
)

// EnsureDefaultAgreementRelease publishes the built-in notice in an empty
// agreement workspace, and also handles the untouched seed from older builds.
// It does not restore a discarded legacy seed, publish administrator drafts,
// change release history, or record consent.
func EnsureDefaultAgreementRelease(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var head entity.AgreementHead
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&head, 1).Error; err != nil {
			return err
		}

		var markers []string
		if err := tx.Model(&entity.SystemSetting{}).
			Where(clause.IN{Column: clause.Column{Name: "key"}, Values: []interface{}{defaultAgreementDraftMarker, defaultAgreementReleaseMarker}}).
			Pluck("key", &markers).Error; err != nil {
			return err
		}
		legacyInitialized := false
		for _, marker := range markers {
			if marker == defaultAgreementReleaseMarker {
				return nil
			}
			legacyInitialized = legacyInitialized || marker == defaultAgreementDraftMarker
		}

		// Older builds kept published drafts. The immutable snapshots retain
		// their full contents and origin IDs after we remove their draft rows.
		publishedDrafts := tx.Model(&entity.AgreementRelease{}).Select("draft_id")
		if err := tx.Where("id IN (?)", publishedDrafts).Delete(&entity.AgreementDraft{}).Error; err != nil {
			return err
		}

		var releases int64
		if err := tx.Model(&entity.AgreementRelease{}).Count(&releases).Error; err != nil {
			return err
		}
		if releases == 0 && head.ReleaseID == 0 {
			var drafts []entity.AgreementDraft
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Limit(2).Find(&drafts).Error; err != nil {
				return err
			}
			template := service.ApprovedDiagnosticAgreementTemplate()
			// Keep the original one-time marker and serialize the seed change and
			// publication with the same transaction that locked the release head.
			store := service.AgreementStore{DB: tx.Session(&gorm.Session{DisableNestedTransaction: true})}
			var seed entity.AgreementDraft
			switch {
			case !legacyInitialized && len(drafts) == 0:
				seed = entity.AgreementDraft{Revision: 1, AgreementContent: template}
				if err := tx.Create(&seed).Error; err != nil {
					return err
				}
			case legacyInitialized && len(drafts) == 1 && drafts[0].Revision == 1:
				draft := drafts[0]
				switch {
				case draft.AgreementContent == template:
					seed = draft
				case service.IsLegacyDefaultAgreement(draft.AgreementContent):
					updated, err := store.SaveDraft(draft.ID, draft.Revision, template)
					if err != nil {
						return err
					}
					seed = updated
				}
			}
			if seed.ID != 0 {
				// Publish participates in this transaction; a failure here or
				// writing the marker rolls back the snapshot and draft removal.
				if _, err := store.Publish(seed.ID, seed.Revision); err != nil {
					return err
				}
			}
		}
		setting := entity.SystemSetting{Key: defaultAgreementReleaseMarker, Value: "1", Remark: "内置协议发布已完成一次性初始化检查"}
		return tx.Create(&setting).Error
	})
}
