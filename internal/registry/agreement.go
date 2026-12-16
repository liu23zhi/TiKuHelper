package registry

import (
	"errors"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func EnsureAgreementSchema(db *gorm.DB) error {
	if err := db.AutoMigrate(&entity.AgreementHead{}, &entity.AgreementDraft{}, &entity.AgreementRelease{}, &entity.AgreementDevice{}, &entity.AgreementConsent{}, &entity.AgreementDecision{}, &entity.AgreementWebConsent{}, &entity.AgreementUse{}, &entity.D04DiagnosticDeviceBinding{},
		&entity.ExtensionSwitchState{}, &entity.ExtensionSwitchHour{}, &entity.ExtensionSwitchHistoryKey{}); err != nil {
		return err
	}
	// The composite index is created before removing the former global
	// version constraint. Every historic publication keeps the empty scope.
	m := db.Migrator()
	if !m.HasIndex(&entity.AgreementRelease{}, "uk_agreement_scope_version") {
		return errors.New("missing per-client publication index")
	}
	if m.HasIndex(&entity.AgreementRelease{}, "idx_agreement_releases_version") {
		if err := m.DropIndex(&entity.AgreementRelease{}, "idx_agreement_releases_version"); err != nil {
			return err
		}
	}
	// On fresh installs the device-pool migration creates the account bindings
	// table later. Only add the generation column here for existing tables.
	if err := ensureAccountDeviceBindingD04Generation(db); err != nil {
		return err
	}
	// Before the first publication this row serializes competing initializers.
	// A completed installation needs just the four client pointers.
	var heads int64
	if err := db.Model(&entity.AgreementHead{}).Count(&heads).Error; err != nil {
		return err
	}
	if heads == 0 {
		if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&entity.AgreementHead{ID: 1}).Error; err != nil {
			return err
		}
	}
	return service.InitializeExtensionSwitchPrivacy(db)
}

const (
	retiredAgreementScope         = "legacy"
	defaultAgreementDraftMarker   = "agreement_default_v1_draft_initialized"
	defaultAgreementReleaseMarker = "agreement_default_v1_release_initialized"
)

// EnsureDefaultAgreementRelease creates one immutable first release for each
// client. Keep any old common publication and signed records untouched.
// No common publication is created or exposed as another client scope.
func EnsureDefaultAgreementRelease(db *gorm.DB) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var legacy entity.AgreementHead
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", 1).Limit(1).Find(&legacy).Error; err != nil {
			return err
		}
		if legacy.ID == 0 || legacy.Scope == retiredAgreementScope {
			// A missing head is damaged state. Do not silently restore an older notice.
			for _, scope := range clientAgreementScopes {
				if _, err := (service.AgreementStore{DB: tx, Scope: scope}).Current(); err != nil {
					return err
				}
			}
			return nil
		}
		if legacy.Scope != "" {
			return errors.New("invalid legacy agreement head")
		}
		var initialized int64
		if err := tx.Model(&entity.AgreementRelease{}).Where("client_scope <> ?", "").Count(&initialized).Error; err != nil {
			return err
		}
		if initialized != 0 {
			return errors.New("missing client publication pointers")
		}

		// Old automatic drafts are retired only when the one-time marker, original
		// body, and first revision all match. Administrator drafts remain untouched.
		var count int64
		if err := tx.Model(&entity.SystemSetting{}).Where(clause.Eq{Column: "key", Value: defaultAgreementDraftMarker}).Count(&count).Error; err != nil {
			return err
		}
		var priorCount int64
		if err := tx.Model(&entity.AgreementRelease{}).Count(&priorCount).Error; err != nil {
			return err
		}
		if count > 0 && legacy.ReleaseID == 0 && priorCount == 0 {
			var drafts []entity.AgreementDraft
			if err := tx.Limit(2).Find(&drafts).Error; err != nil {
				return err
			}
			if len(drafts) == 1 && drafts[0].Revision == 1 && drafts[0].Scope == "" &&
				(service.IsLegacyDefaultAgreement(drafts[0].AgreementContent) || drafts[0].AgreementContent == service.ApprovedDiagnosticAgreementTemplate()) {
				if err := tx.Delete(&drafts[0]).Error; err != nil {
					return err
				}
			}
		}
		// Imported editions sometimes retain only the snapshot, with a DraftID
		// higher than the current draft sequence. Allocate distinct receipt IDs.
		var next int64
		if err := tx.Model(&entity.AgreementRelease{}).Select("COALESCE(MAX(draft_id),0)").Scan(&next).Error; err != nil {
			return err
		}
		var draftMax int64
		if err := tx.Model(&entity.AgreementDraft{}).Select("COALESCE(MAX(id),0)").Scan(&draftMax).Error; err != nil {
			return err
		}
		if draftMax > next {
			next = draftMax
		}
		for _, scope := range clientAgreementScopes {
			head := entity.AgreementHead{ID: service.AgreementHeadID(scope), Scope: scope}
			if err := tx.Create(&head).Error; err != nil {
				return err
			}
			next++
			seed := entity.AgreementDraft{ID: next, Scope: scope, Revision: 1, AgreementContent: service.AgreementTemplate(scope)}
			if err := tx.Create(&seed).Error; err != nil {
				return err
			}
			store := service.AgreementStore{DB: tx.Session(&gorm.Session{DisableNestedTransaction: true}), Scope: scope}
			if _, err := store.Publish(seed.ID, seed.Revision); err != nil {
				return err
			}
		}
		if legacy.ReleaseID == 0 {
			if err := tx.Delete(&legacy).Error; err != nil {
				return err
			}
		} else if err := tx.Model(&legacy).Update("client_scope", retiredAgreementScope).Error; err != nil {
			return err
		}
		setting := entity.SystemSetting{Key: defaultAgreementReleaseMarker, Value: "1", Remark: "内置协议发布已完成一次性初始化检查"}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&setting).Error
	})
}

var clientAgreementScopes = [...]string{service.ClientKindExtension, service.AgreementNativeBrowser, service.AgreementWebUI, service.ClientKindExamClient}
