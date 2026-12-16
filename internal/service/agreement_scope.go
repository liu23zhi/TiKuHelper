package service

import (
	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	AgreementWebUI         = "webui"
	AgreementNativeBrowser = "native_browser"
)

// Slot 1 belongs only to the pre-split migration. It is not a client scope.
// Do not infer layout from version strings: all four initial releases are v1.0.
func AgreementHeadID(scope string) int {
	switch scope {
	case "":
		return 1
	case ClientKindExtension:
		return 2
	case AgreementNativeBrowser:
		return 3
	case AgreementWebUI:
		return 4
	case ClientKindExamClient:
		return 5
	default:
		return 0
	}
}

// Old databases that have not yet been split contain only head 1 with
// an empty scope. A retired pointer can never authorize new work.
func publicationHead(tx *gorm.DB, scope, lock string) (h entity.AgreementHead, err error) {
	id := AgreementHeadID(scope)
	if id == 0 {
		return h, ErrAgreementInput
	}
	q := tx.Session(&gorm.Session{NewDB: true})
	if lock != "" {
		q = q.Clauses(clause.Locking{Strength: lock})
	}
	err = q.Where("id IN ?", []int{1, id}).Order("id DESC").Take(&h).Error
	if err != nil {
		return
	}
	if h.ID == 1 && h.Scope == "" {
		return h, checkCommonHead(tx)
	}
	if h.ID != id || h.Scope != scope {
		return entity.AgreementHead{}, gorm.ErrRecordNotFound
	}
	return
}

func ClientAgreementStore(db *gorm.DB, scope string) (AgreementStore, error) {
	h, err := publicationHead(db, scope, "")
	if err != nil {
		return AgreementStore{}, err
	}
	return AgreementStore{DB: db, Scope: h.Scope}, nil
}

func scopeKind(scope string) string {
	if scope == "" {
		return ClientKindUnknown
	}
	return scope
}

func checkInstallationScope(release entity.AgreementRelease, device entity.AgreementDevice, kind string) (string, error) {
	if release.Scope == "" {
		return kind, nil
	}
	if release.Scope != ClientKindExtension && release.Scope != AgreementNativeBrowser {
		return "", ErrAgreementProof
	}
	if kind == ClientKindExamClient || (device.ClientKind != ClientKindUnknown && device.ClientKind != release.Scope) {
		return "", ErrAgreementProof
	}
	return release.Scope, nil
}

// An interrupted migration or lost pointers must not turn an initialized
// installation back into a common, pre-split database.
func checkCommonHead(db *gorm.DB) error {
	var scoped int64
	if err := db.Session(&gorm.Session{NewDB: true}).Model(&entity.AgreementHead{}).Where("id <> 1").Count(&scoped).Error; err != nil {
		return err
	}
	if scoped != 0 {
		return ErrAgreementConflict
	}
	if err := db.Session(&gorm.Session{NewDB: true}).Model(&entity.AgreementRelease{}).
		Where("client_scope <> ?", "").Count(&scoped).Error; err != nil {
		return err
	}
	if scoped != 0 {
		return ErrAgreementConflict
	}
	return nil
}
