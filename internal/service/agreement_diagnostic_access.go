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
	return s.withDiagnosticConsent(c, false, func(owner int32, _ string) error {
		return use(owner)
	})
}

// WithDiagnosticStatusConsent checks the distinct D04 capability while the
// publication and installation locks are held. The installation ID is
// server-derived; this does not validate a client-supplied running-device ID.
// Callers must enforce run-device binding before using this for writes.
func (s AgreementStore) WithDiagnosticStatusConsent(c AgreementCredentials, use func(owner int32, agreementDeviceID string) error) error {
	return s.withDiagnosticConsent(c, true, use)
}

func (s AgreementStore) withDiagnosticConsent(c AgreementCredentials, status bool, use func(int32, string) error) error {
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
		if !current.state.Accepted || (release.Version == approvedDiagnosticStatusAgreementVersion && release.Summary != approvedDiagnosticAgreementSummary) {
			return ErrDiagnosticConsent
		}
		if status {
			// Only an explicit decision for the reviewed digest may authorize
			// new status fields, not a legacy version-only or anonymous receipt.
			if !isDiagnosticStatusAgreement(release.Version, current.state.ContentHash) ||
				current.latest.ID == 0 || d.UserID == nil || current.latest.UserID == nil {
				return ErrDiagnosticConsent
			}
		} else if !isDiagnosticReceiptAgreement(release.Version, current.state.ContentHash) {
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
		return use(*owner, d.ID)
	})
}
