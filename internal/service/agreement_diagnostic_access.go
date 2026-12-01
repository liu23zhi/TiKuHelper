package service

import (
	"errors"

	"gorm.io/gorm"
)

var ErrDiagnosticConsent = errors.New("current diagnostic agreement not accepted")

// WithDiagnosticConsent resolves a current account or lease and a real
// installation receipt. The published head cannot advance before use completes.
// No registration, accounting, lease renewal or consent write is performed.
func (s AgreementStore) WithDiagnosticConsent(c AgreementCredentials, use func(owner int32) error) error {
	if c.Secret == "" || c.Authorization == "" {
		return ErrAgreementProof
	}
	return s.DB.Transaction(func(tx *gorm.DB) error {
		head, err := agreementDecisionHead(tx)
		if err != nil {
			return err
		}
		// An explicit withdrawal takes the exclusive lock for this same
		// installation; no upload can commit after that withdrawal succeeds.
		d, owner, kind, err := agreementPrincipal(tx, c, "SHARE")
		if err != nil {
			return err
		}
		if owner == nil {
			return ErrAgreementProof
		}
		if head.ReleaseID == 0 {
			return ErrDiagnosticConsent
		}
		release, err := agreementDecisionRelease(tx, head)
		if err != nil {
			return err
		}
		current, err := readEffectiveAgreementDecision(tx, release, d.ID)
		if err != nil {
			return err
		}
		if !current.state.Accepted || !IsApprovedDiagnosticAgreement(release.Version, current.state.ContentHash) {
			return ErrDiagnosticConsent
		}
		consentUser, consentKind := current.initial.UserID, current.initial.ClientKind
		if current.latest.ID != 0 {
			consentUser, consentKind = current.latest.UserID, current.latest.ClientKind
		}
		// Anonymous plain-extension consent remains scoped to the same private
		// installation proof. A lease must have expressly accepted as that owner.
		if (consentUser != nil && *consentUser != *owner) ||
			(kind == ClientKindExamClient && (consentUser == nil || consentKind != kind)) ||
			(kind != ClientKindExamClient && consentKind == ClientKindExamClient) {
			return ErrDiagnosticConsent
		}
		return use(*owner)
	})
}
