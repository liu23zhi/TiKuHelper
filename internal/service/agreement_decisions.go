package service

import (
	"net/netip"
	"regexp"
	"time"

	"github.com/google/uuid"
	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

const (
	agreementDecisionAccept   = "accept"
	agreementDecisionWithdraw = "withdraw"
	// Keep decimal epochs exactly representable across the browser and Win32
	// transport. A request at this limit cannot create a subsequent action.
	maxAgreementDecisionEpoch int64 = 1<<53 - 1
)

var agreementDecisionBodyHash = regexp.MustCompile(`^[0-9a-f]{64}$`)

type AgreementDecisionInput struct {
	Version     string `json:"version"`
	ContentHash string `json:"content_hash"`
	Epoch       *int64 `json:"epoch"`
	RequestID   string `json:"request_id"`
	Action      string `json:"action"`
}

type AgreementDecisionState struct {
	Version     string     `json:"version"`
	ContentHash string     `json:"content_hash"`
	DeviceID    string     `json:"deviceId"`
	Epoch       int64      `json:"epoch"`
	Accepted    bool       `json:"accepted"`
	DecidedAt   *time.Time `json:"decidedAt,omitempty"`
	RequestID   string     `json:"request_id,omitempty"`
}

// The publication pointer is always locked before the proven installation.
// Read paths can share those locks; actions take the installation update lock.
func agreementDecisionHead(tx *gorm.DB, scope string) (entity.AgreementHead, error) {
	return publicationHead(tx, scope, "SHARE")
}

func agreementDecisionRelease(tx *gorm.DB, head entity.AgreementHead) (r entity.AgreementRelease, err error) {
	if head.ReleaseID == 0 {
		return r, gorm.ErrRecordNotFound
	}
	if AgreementHeadID(head.Scope) != head.ID {
		return r, ErrAgreementConflict
	}
	err = tx.Where("client_scope = ?", head.Scope).First(&r, head.ReleaseID).Error
	return
}

func latestAgreementDecision(tx *gorm.DB, releaseID int64, deviceID string) (decision entity.AgreementDecision, found bool, err error) {
	// The head and device are already locked before the transaction's first
	// snapshot read. Do not take range/gap locks on the ledger: adjacent
	// installations may start independent decisions concurrently.
	q := tx.Where("release_id = ? AND device_id = ?", releaseID, deviceID).
		Order("epoch DESC").Limit(1).Find(&decision)
	return decision, q.RowsAffected == 1, q.Error
}

func firstAgreementConsent(tx *gorm.DB, releaseID int64, deviceID string) (receipt entity.AgreementConsent, found bool, err error) {
	q := tx.Where("release_id = ? AND device_id = ?", releaseID, deviceID).Limit(1).Find(&receipt)
	return receipt, q.RowsAffected == 1, q.Error
}

type effectiveAgreementDecision struct {
	state   AgreementDecisionState
	initial entity.AgreementConsent
	latest  entity.AgreementDecision
}

func (d effectiveAgreementDecision) acceptedAt() *time.Time {
	if !d.state.Accepted {
		return nil
	}
	at := d.initial.AcceptedAt
	if d.latest.ID != 0 {
		// A fresh acceptance supersedes the time of the immutable first receipt.
		at = d.latest.DecidedAt
	}
	if at.IsZero() {
		return nil
	}
	utc := at.UTC()
	return &utc
}

func readEffectiveAgreementDecision(tx *gorm.DB, r entity.AgreementRelease, deviceID string) (out effectiveAgreementDecision, err error) {
	out.state = AgreementDecisionState{Version: r.Version, ContentHash: AgreementContentHash(r.Body), DeviceID: deviceID}
	var hasConsent, hasDecision bool
	if out.initial, hasConsent, err = firstAgreementConsent(tx, r.ID, deviceID); err != nil {
		return out, err
	}
	if out.latest, hasDecision, err = latestAgreementDecision(tx, r.ID, deviceID); err != nil {
		return out, err
	}
	out.state.Accepted = hasConsent && (!hasDecision || out.latest.Action == agreementDecisionAccept)
	out.state.Epoch = out.latest.Epoch
	return out, nil
}

func (s AgreementStore) effectiveDecision(c AgreementCredentials) (out effectiveAgreementDecision, err error) {
	err = s.DB.Transaction(func(tx *gorm.DB) error {
		head, e := agreementDecisionHead(tx, s.Scope)
		if e != nil {
			return e
		}
		device, owner, kind, tokenID, e := agreementPrincipal(tx, c, "SHARE")
		if e != nil {
			return e
		}
		release, e := agreementDecisionRelease(tx, head)
		if e != nil {
			return e
		}
		if _, e = checkInstallationScope(release, device, kind); e != nil {
			return e
		}
		out, e = readEffectiveAgreementDecision(tx, release, device.ID)
		if e != nil {
			return e
		}
		return rememberDecision(tx, release, owner, tokenID, c.BusinessDevice, out)
	})
	return
}

func (s AgreementStore) DecisionStatus(c AgreementCredentials) (AgreementDecisionState, error) {
	current, err := s.effectiveDecision(c)
	return current.state, err
}

func agreementDecisionReceipt(current AgreementDecisionState, event entity.AgreementDecision) AgreementDecisionState {
	decidedAt := event.DecidedAt.UTC()
	current.Accepted = event.Action == agreementDecisionAccept
	current.Epoch, current.RequestID, current.DecidedAt = event.Epoch, event.RequestID, &decidedAt
	return current
}

// ApplyDecision requires an explicit, version-and-epoch-bound decision. Only an
// exact retry of the latest committed action can return its stored receipt.
func (s AgreementStore) ApplyDecision(c AgreementCredentials, in AgreementDecisionInput) (out AgreementDecisionState, err error) {
	requestID, uuidErr := uuid.Parse(in.RequestID)
	if !agreementVersion.MatchString(in.Version) || !agreementDecisionBodyHash.MatchString(in.ContentHash) ||
		in.Epoch == nil || *in.Epoch < 0 || *in.Epoch >= maxAgreementDecisionEpoch ||
		(in.Action != agreementDecisionAccept && in.Action != agreementDecisionWithdraw) ||
		uuidErr != nil || requestID.Version() != 4 || requestID.Variant() != uuid.RFC4122 || requestID.String() != in.RequestID {
		return out, ErrAgreementInput
	}
	ip, ipErr := netip.ParseAddr(c.IP)
	if ipErr != nil || ip.Zone() != "" {
		return out, ErrAgreementInput
	}
	err = s.DB.Transaction(func(tx *gorm.DB) error {
		head, e := agreementDecisionHead(tx, s.Scope)
		if e != nil {
			return e
		}
		device, owner, kind, tokenID, e := agreementPrincipal(tx, c, "UPDATE")
		if e != nil {
			return e
		}
		checkHistoricalWithdrawal := false
		if kind == ClientKindExamClient {
			allowed, e := agreementExamScopeAllowed(tx, device)
			if e != nil {
				return e
			}
			if !allowed {
				// Fail closed for acceptance on a historically mixed proof,
				// but preserve an owner's ability to withdraw its own exam
				// consent. Never use an exam credential to withdraw an
				// ordinary decision just because the device was relabelled.
				if in.Action != agreementDecisionWithdraw || device.ClientKind != ClientKindExamClient || device.UserID == nil {
					return ErrAgreementProof
				}
				checkHistoricalWithdrawal = true
			}
		} else if device.ClientKind == ClientKindExamClient {
			return ErrAgreementProof
		}
		release, e := agreementDecisionRelease(tx, head)
		if e != nil {
			return e
		}
		if kind, e = checkInstallationScope(release, device, kind); e != nil {
			return e
		}
		if release.Version != in.Version || AgreementContentHash(release.Body) != in.ContentHash {
			return ErrAgreementConflict
		}
		current, e := readEffectiveAgreementDecision(tx, release, device.ID)
		if e != nil {
			return e
		}
		if checkHistoricalWithdrawal {
			latestKind := current.initial.ClientKind
			if current.latest.ID != 0 {
				latestKind = current.latest.ClientKind
			}
			if latestKind != ClientKindExamClient {
				return ErrAgreementProof
			}
		}
		if current.latest.RequestID == in.RequestID {
			if current.latest.Action != in.Action || current.latest.Epoch != *in.Epoch+1 ||
				current.state.Accepted != (in.Action == agreementDecisionAccept) {
				return ErrAgreementConflict
			}
			out = agreementDecisionReceipt(current.state, current.latest)
			return nil
		}
		accept := in.Action == agreementDecisionAccept
		if *in.Epoch != current.state.Epoch || accept == current.state.Accepted {
			return ErrAgreementConflict
		}
		var earlier entity.AgreementDecision
		history := tx.Where("release_id = ? AND device_id = ? AND request_id = ?", release.ID, device.ID, in.RequestID).Limit(1).Find(&earlier)
		if history.Error != nil {
			return history.Error
		}
		if history.RowsAffected != 0 {
			return ErrAgreementConflict
		}
		now := time.Now().UTC()
		if accept {
			if e = bindAgreementConsent(tx, device, owner, kind); e != nil {
				return e
			}
			if current.initial.ID == 0 {
				receipt := entity.AgreementConsent{ReleaseID: release.ID, Version: release.Version,
					DeviceID: device.ID, UserID: owner, ClientKind: kind, IP: ip.Unmap().String(), AcceptedAt: now}
				if e = tx.Create(&receipt).Error; e != nil {
					return e
				}
			}
		}
		event := entity.AgreementDecision{ReleaseID: release.ID, DeviceID: device.ID, Epoch: current.state.Epoch + 1,
			RequestID: in.RequestID, Action: in.Action, UserID: owner, ClientKind: kind, DecidedAt: now}
		if e = tx.Create(&event).Error; e != nil {
			return e
		}
		// Return storage precision, not a different pre-commit timestamp.
		if e = tx.First(&event, event.ID).Error; e != nil {
			return e
		}
		out = agreementDecisionReceipt(current.state, event)
		// The extension can re-sign a new release on a device which is
		// already admitted. Capture that verified link in the same transaction
		// instead of relying on a later status request reaching this server.
		if accept && owner != nil && tokenID > 0 && (release.Scope == ClientKindExtension || release.Scope == AgreementNativeBrowser) &&
			validDeviceHostIdentifier(c.BusinessDevice) && NormalizeDevicePoolDeviceID(c.BusinessDevice) == c.BusinessDevice {
			active, err := agreementAccountBinding(tx, *owner, tokenID, c.BusinessDevice)
			if err != nil {
				return err
			}
			if active.ID > 0 {
				return storeAgreementUse(tx, release, *owner, c.BusinessDevice, out, active)
			}
		}
		return nil
	})
	return
}
