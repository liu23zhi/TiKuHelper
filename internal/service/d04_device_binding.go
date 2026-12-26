package service

import (
	"errors"
	"regexp"
	"strings"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrD04DeviceBinding = errors.New("verified D04 running device association required")

var d04RunningDeviceID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

func validD04RunningDeviceID(v string) bool {
	return d04RunningDeviceID.MatchString(v) && !strings.Contains(v, "..")
}

func d04OrdinaryToken(db *gorm.DB, c AgreementCredentials) (AccessTokenAuthContext, error) {
	parts := strings.Fields(c.Authorization)
	if db == nil || c.Secret == "" || c.Identity != "" ||
		len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return AccessTokenAuthContext{}, ErrAgreementProof
	}
	auth, err := ResolveDeviceHostAccessToken(db, c.Authorization)
	if errors.Is(err, ErrInvalidAccessTokenAuthorization) {
		return AccessTokenAuthContext{}, ErrAgreementProof
	}
	return auth, err
}

func d04BindingSchemaReady(db *gorm.DB) bool {
	return db.Migrator().HasTable(&entity.D04DiagnosticDeviceBinding{}) &&
		db.Migrator().HasColumn(&entity.AccountDeviceBinding{}, "D04Generation")
}

// AdmitD04DeviceHost is for a future HTTPS, first-party, explicit admission.
// It does not auto-associate old ordinary bindings, and is not a registered
// HTTP endpoint. The link is committed only together with the verified host.
func AdmitD04DeviceHost(db *gorm.DB, c AgreementCredentials, deviceID, instance string) (string, DevicePoolDecision, error) {
	return AdmitD04DeviceHostWithMode(db, c, deviceID, instance, "")
}

func AdmitD04DeviceHostWithMode(db *gorm.DB, c AgreementCredentials, deviceID, instance, mode string) (string, DevicePoolDecision, error) {
	if !validD04RunningDeviceID(deviceID) {
		return "", DevicePoolDecision{}, ErrDeviceHostInvalidIdentity
	}
	auth, err := d04OrdinaryToken(db, c)
	if err != nil {
		return "", DevicePoolDecision{}, err
	}
	admitted, decision, err := admitDeviceHost(db, auth, deviceID, instance, c.IP, mode,
		func(tx *gorm.DB, actor AccessTokenAuthContext, normalized string) (deviceHostAdmissionCommit, error) {
			if !d04BindingSchemaReady(tx) {
				return nil, ErrD04DeviceBinding
			}
			grant, err := diagnosticConsentForScope(tx, c, true, mode)
			if err != nil {
				return nil, err
			}
			if grant.owner != actor.User.ID || normalized != deviceID {
				return nil, ErrAgreementProof
			}
			return func(persist func() error) error {
				return associateD04Host(tx, grant, actor.AccessToken.ID, normalized, persist)
			}, nil
		})
	if err != nil {
		return "", DevicePoolDecision{}, err
	}
	if !decision.Allowed {
		return "", decision, nil
	}
	return admitted, decision, nil
}

func associateD04Host(tx *gorm.DB, grant diagnosticConsentGrant, tokenID int32, deviceID string, persist func() error) error {
	var binding entity.AccountDeviceBinding
	existing := devicePoolSession(tx).Where("user_id = ? AND device_id = ?", grant.owner, deviceID).
		Clauses(clause.Locking{Strength: "UPDATE"}).Take(&binding).Error
	if existing != nil && !errors.Is(existing, gorm.ErrRecordNotFound) {
		return existing
	}

	var link entity.D04DiagnosticDeviceBinding
	mapped := devicePoolSession(tx).Where("agreement_device_id = ?", grant.installation).
		Clauses(clause.Locking{Strength: "UPDATE"}).Take(&link).Error
	switch {
	case mapped == nil:
		if existing != nil || binding.ID != link.BindingID || binding.DeviceID != deviceID ||
			binding.OwnerKind != entity.DeviceBindingOwnerKindToken || binding.TokenID != tokenID ||
			link.TokenID != tokenID || link.AgreementDeviceID != grant.installation {
			return ErrD04DeviceBinding
		}
	case errors.Is(mapped, gorm.ErrRecordNotFound):
		// Having a bearer, a caller-supplied instance, and some installation
		// proof cannot establish an already existing unlinked device's origin.
		if existing == nil {
			return ErrD04DeviceBinding
		}
	default:
		return mapped
	}

	if err := persist(); err != nil {
		return err
	}
	saved, err := d04ActiveBinding(tx, grant.owner, deviceID, tokenID)
	if err != nil {
		return err
	}
	if mapped == nil && saved.ID != link.BindingID {
		return ErrD04DeviceBinding
	}
	next := entity.D04DiagnosticDeviceBinding{
		BindingID: saved.ID, AgreementDeviceID: grant.installation,
		ReleaseID: grant.releaseID, ConsentEpoch: grant.epoch,
		BindingGeneration: saved.D04Generation, TokenID: tokenID,
	}
	if mapped != nil {
		return devicePoolSession(tx).Create(&next).Error
	}
	return devicePoolSession(tx).Model(&entity.D04DiagnosticDeviceBinding{}).
		Where("binding_id = ? AND agreement_device_id = ?", saved.ID, grant.installation).
		Updates(map[string]any{
			"release_id": next.ReleaseID, "consent_epoch": next.ConsentEpoch,
			"binding_generation": next.BindingGeneration, "token_id": next.TokenID,
		}).Error
}

// WithD04AdmittedDevice requires a current, exact v1.1, privately proven
// installation and its still-active admitted running device. The callback may
// persist the bounded D04 snapshot while these locks are held; it must not
// acquire the same device lock or perform device/consent mutations.
func (s AgreementStore) WithD04AdmittedDevice(c AgreementCredentials, deviceID string, use func(owner int32, verifiedDeviceID string) error) error {
	if !validD04RunningDeviceID(deviceID) || use == nil {
		return ErrD04DeviceBinding
	}
	auth, err := d04OrdinaryToken(s.DB, c)
	if err != nil {
		return err
	}
	if !hostAdmissionSchemaReady(s.DB) || !d04BindingSchemaReady(s.DB) || !s.DB.Migrator().HasTable(&entity.DeviceLifecycleLock{}) {
		return ErrD04DeviceBinding
	}
	// Share the device lifecycle ordering used by rebind/remove, including
	// SQLite's write-serialized lock, without re-admitting or reviving anything.
	var transact deviceTransaction
	if s.DB.Dialector.Name() == "sqlite" {
		transact = withSQLiteHostTransaction
	}
	return withDeviceLifecycleWriteUsing(s.DB, deviceID, transact, func(tx *gorm.DB) error {
		// Keep admission/use lock order: lifecycle, token, release, installation,
		// then the active device row and association.
		if err := lockD04Token(tx, auth); err != nil {
			return err
		}
		grant, err := diagnosticConsentForScope(tx, c, true, s.Scope)
		if err != nil {
			return err
		}
		if grant.owner != auth.User.ID {
			return ErrAgreementProof
		}
		tokenID := auth.AccessToken.ID
		binding, err := d04ActiveBinding(tx, grant.owner, deviceID, tokenID)
		if err != nil {
			return err
		}
		var link entity.D04DiagnosticDeviceBinding
		err = devicePoolSession(tx).Where("binding_id = ?", binding.ID).
			Clauses(clause.Locking{Strength: "SHARE"}).Take(&link).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrD04DeviceBinding
		}
		if err != nil {
			return err
		}
		if link.AgreementDeviceID != grant.installation || link.ReleaseID != grant.releaseID ||
			link.ConsentEpoch != grant.epoch || link.BindingGeneration != binding.D04Generation || link.TokenID != tokenID {
			return ErrD04DeviceBinding
		}
		return use(grant.owner, binding.DeviceID)
	})
}

func lockD04Token(tx *gorm.DB, auth AccessTokenAuthContext) error {
	var token entity.AccessToken
	err := devicePoolSession(tx).Where("id = ? AND user_id = ?", auth.AccessToken.ID, auth.User.ID).
		Clauses(clause.Locking{Strength: "SHARE"}).Take(&token).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrAgreementProof
	}
	if err != nil {
		return err
	}
	if token.ScriptID != 0 || !strings.EqualFold(strings.TrimSpace(token.Status), "enabled") ||
		!AccessTokenQuotaLimitValid(token.TotalQuotaLimit) || token.TokenHash != auth.AccessToken.TokenHash {
		return ErrAgreementProof
	}
	return nil
}

func d04ActiveBinding(tx *gorm.DB, owner int32, deviceID string, tokenID int32) (entity.AccountDeviceBinding, error) {
	var binding entity.AccountDeviceBinding
	q := devicePoolSession(tx).Model(&entity.AccountDeviceBinding{}).
		Where("user_id = ? AND device_id = ? AND revoked_at IS NULL", owner, deviceID).
		Clauses(clause.Locking{Strength: "SHARE"})
	err := ActiveOrdinaryDeviceBindings(tx, q).Take(&binding).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return binding, ErrD04DeviceBinding
	}
	if err != nil {
		return binding, err
	}
	if binding.ID <= 0 || binding.DeviceID != deviceID ||
		binding.OwnerKind != entity.DeviceBindingOwnerKindToken || binding.TokenID != tokenID {
		return binding, ErrD04DeviceBinding
	}
	return binding, nil
}
