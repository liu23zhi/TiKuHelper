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
	return s.WithDiagnosticReceiptConsent(c, func(owner int32, _ string) error {
		return use(owner)
	})
}

// WithDiagnosticReceiptConsent exposes the proven installation ID to the
// receipt writer under the existing consent locks. It does not grant D04.
func (s AgreementStore) WithDiagnosticReceiptConsent(c AgreementCredentials, use func(owner int32, installation string) error) error {
	return s.withDiagnosticConsent(c, false, use)
}

// WithDiagnosticReceiptConsentTx is the transactional variant used when a
// diagnostic upload writes to the same database. The consent decision and the
// insert/retention work share one transaction, so a withdrawal cannot commit
// between the authorization check and the stored run log.
func (s AgreementStore) WithDiagnosticReceiptConsentTx(c AgreementCredentials,
	use func(owner int32, installation string, tx *gorm.DB) error) error {
	if c.Secret == "" || c.Authorization == "" {
		return ErrAgreementProof
	}
	return s.DB.Transaction(func(tx *gorm.DB) error {
		grant, err := diagnosticConsentForScope(tx, c, false, s.Scope)
		if err != nil {
			return err
		}
		return use(grant.owner, grant.installation, tx)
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
		grant, err := diagnosticConsentForScope(tx, c, status, s.Scope)
		if err != nil {
			return err
		}
		return use(grant.owner, grant.installation)
	})
}

type diagnosticConsentGrant struct {
	allowsSwitch bool
	owner        int32
	installation string
	releaseID    int64
	epoch        int64
}

// This helper acquires the release/consent locks inside the caller's
// transaction. The binding path needs to hold these during ordinary admission
// and the eventual use of an associated device. On repeatable-read databases,
// callers must not have established a consistent-read snapshot already.
func diagnosticConsentLocked(tx *gorm.DB, c AgreementCredentials, status bool) (diagnosticConsentGrant, error) {
	return diagnosticConsentForScope(tx, c, status, ClientKindExtension)
}
func diagnosticConsentForScope(tx *gorm.DB, c AgreementCredentials, status bool, scope string) (diagnosticConsentGrant, error) {
	if c.Secret == "" || c.Authorization == "" {
		return diagnosticConsentGrant{}, ErrAgreementProof
	}
	if c.Identity != "" {
		scope = ClientKindExamClient
	} else if scope == "" {
		scope = ClientKindExtension
	}
	head, err := agreementDecisionHead(tx, scope)
	if err != nil {
		return diagnosticConsentGrant{}, err
	}
	// An explicit withdrawal takes the exclusive lock for this same
	// installation; no upload can commit after that withdrawal succeeds.
	d, owner, kind, _, err := agreementPrincipal(tx, c, "SHARE")
	if err != nil {
		return diagnosticConsentGrant{}, err
	}
	if owner == nil {
		return diagnosticConsentGrant{}, ErrAgreementProof
	}
	if head.ReleaseID == 0 {
		return diagnosticConsentGrant{}, ErrDiagnosticConsent
	}
	release, err := agreementDecisionRelease(tx, head)
	if err != nil {
		return diagnosticConsentGrant{}, err
	}
	if release.Scope != "" && (d.ClientKind != scope || release.Scope != scope) {
		return diagnosticConsentGrant{}, ErrDiagnosticConsent
	}
	current, err := readEffectiveAgreementDecision(tx, release, d.ID)
	if err != nil {
		return diagnosticConsentGrant{}, err
	}
	if !current.state.Accepted || !diagnosticSummaryMatches(release) {
		return diagnosticConsentGrant{}, ErrDiagnosticConsent
	}
	if status {
		// Only an explicit decision for the reviewed digest may authorize
		// new status fields, not a legacy version-only or anonymous receipt.
		if !isDiagnosticStatusAgreement(release.Version, current.state.ContentHash) ||
			current.latest.ID == 0 || d.UserID == nil || current.latest.UserID == nil {
			return diagnosticConsentGrant{}, ErrDiagnosticConsent
		}
	} else if !isDiagnosticReceiptAgreement(release.Version, current.state.ContentHash) {
		return diagnosticConsentGrant{}, ErrDiagnosticConsent
	}
	consentUser, consentKind := current.initial.UserID, current.initial.ClientKind
	if current.latest.ID != 0 {
		consentUser, consentKind = current.latest.UserID, current.latest.ClientKind
	}
	// Anonymous plain-extension consent remains scoped to the same private
	// installation proof. A lease must have expressly accepted as that owner.
	if (consentUser != nil && *consentUser != *owner) ||
		(kind == ClientKindExamClient && (consentUser == nil || consentKind != kind ||
			d.ClientKind != ClientKindExamClient || current.latest.ID == 0)) ||
		(kind != ClientKindExamClient && (d.ClientKind == ClientKindExamClient || consentKind == ClientKindExamClient)) {
		return diagnosticConsentGrant{}, ErrDiagnosticConsent
	}
	if kind == ClientKindExamClient {
		// The current notice authorizes a single script startup signal only.
		// A device decision must never grant a generic exam upload under it.
		if isAutomaticWindowsAgreement(release.Version, current.state.ContentHash) {
			return diagnosticConsentGrant{}, ErrDiagnosticConsent
		}
		allowed, err := agreementExamScopeAllowed(tx, d)
		if err != nil {
			return diagnosticConsentGrant{}, err
		}
		if !allowed {
			return diagnosticConsentGrant{}, ErrDiagnosticConsent
		}
	}
	return diagnosticConsentGrant{allowsSwitch: isExtensionSwitchAgreement(release.Version, current.state.ContentHash), owner: *owner, installation: d.ID, releaseID: head.ReleaseID, epoch: current.state.Epoch}, nil
}
