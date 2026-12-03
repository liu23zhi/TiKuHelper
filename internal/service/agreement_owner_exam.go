package service

import (
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const ownerExamConsentLimit = 50

type OwnerExamConsent struct {
	ConsentRef string    `json:"consentRef"`
	Version    string    `json:"version"`
	AcceptedAt time.Time `json:"acceptedAt"`
	Epoch      int64     `json:"epoch"`
}

type OwnerExamConsentList struct {
	Items []OwnerExamConsent `json:"items"`
	More  bool               `json:"more"`
}

// Consents are addressed by a row reference (not by installation proof or a
// credential). A release, owner and client kind constrain every read and write.
func ownerExamConsentRows(db *gorm.DB, ownerID int32) *gorm.DB {
	return db.Table("agreement_consents AS consent").
		Joins("JOIN agreement_devices AS installation ON installation.id = consent.device_id").
		Where("installation.user_id = ? AND installation.client_kind = ?", ownerID, ClientKindExamClient)
}

// A valid exam consent may refer to other terms. This account control is
// specifically for the notices that can govern diagnostic receipt uploads.
func ownerExamDiagnosticRelease(release entity.AgreementRelease) bool {
	return (release.Version != approvedDiagnosticStatusAgreementVersion || release.Summary == approvedDiagnosticAgreementSummary) &&
		isDiagnosticReceiptAgreement(release.Version, AgreementContentHash(release.Body))
}

func (s AgreementStore) OwnerExamConsents(ownerID int32) (out OwnerExamConsentList, err error) {
	out.Items = []OwnerExamConsent{}
	if ownerID <= 0 {
		return out, ErrAgreementProof
	}
	err = s.DB.Transaction(func(tx *gorm.DB) error {
		head, err := agreementDecisionHead(tx)
		if err != nil || head.ReleaseID == 0 {
			return err
		}
		release, err := agreementDecisionRelease(tx, head)
		if err != nil {
			return err
		}
		if !ownerExamDiagnosticRelease(release) {
			return nil
		}
		var rows []struct {
			ID         int64
			AcceptedAt time.Time
			Epoch      *int64
			DecidedAt  *time.Time
		}
		// Include effective exam consents only; a relabelled installation does
		// not make its ordinary decision visible or mutable on this page.
		err = ownerExamConsentRows(tx, ownerID).
			Select("consent.id, consent.accepted_at, decision.epoch, decision.decided_at").
			Joins(`LEFT JOIN agreement_decisions AS decision ON decision.device_id = consent.device_id
    AND decision.release_id = consent.release_id AND decision.epoch = (
     SELECT MAX(d.epoch) FROM agreement_decisions AS d
      WHERE d.release_id = consent.release_id AND d.device_id = consent.device_id
    )`).
			Where("consent.release_id = ?", release.ID).
			Where(`((decision.id IS NULL AND consent.user_id = ? AND consent.client_kind = ?) OR
    (decision.id IS NOT NULL AND decision.user_id = ? AND decision.client_kind = ? AND decision.action = ?))`,
				ownerID, ClientKindExamClient, ownerID, ClientKindExamClient, agreementDecisionAccept).
			Order("consent.id DESC").Limit(ownerExamConsentLimit + 1).Scan(&rows).Error
		if err != nil {
			return err
		}
		if len(rows) > ownerExamConsentLimit {
			out.More = true
			rows = rows[:ownerExamConsentLimit]
		}
		for _, row := range rows {
			item := OwnerExamConsent{ConsentRef: strconv.FormatInt(row.ID, 10), Version: release.Version, AcceptedAt: row.AcceptedAt.UTC()}
			if row.Epoch != nil {
				item.Epoch = *row.Epoch
			}
			if row.DecidedAt != nil {
				item.AcceptedAt = row.DecidedAt.UTC()
			}
			out.Items = append(out.Items, item)
		}
		return nil
	})
	return
}

// WithdrawOwnerExamConsent is intentionally one-way: no installation is
// created or rebound, no lease is required/renewed/ended, and no prior data is
// deleted. The same device lock serializes this action with native uploads.
func (s AgreementStore) WithdrawOwnerExamConsent(ownerID int32, ref string, epoch *int64) error {
	id, err := strconv.ParseInt(ref, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != ref || epoch == nil || *epoch < 0 || *epoch >= maxAgreementDecisionEpoch {
		return ErrAgreementInput
	}
	if ownerID <= 0 {
		return ErrAgreementProof
	}
	// Discover an owned row before opening the write transaction. Inside it,
	// lock the release head then the device before the first ledger read, so a
	// repeatable-read snapshot cannot predate a competing device decision.
	var candidate entity.AgreementConsent
	if err = ownerExamConsentRows(s.DB, ownerID).
		Select("consent.id, consent.release_id, consent.device_id").
		Where("consent.id = ?", id).Take(&candidate).Error; err != nil {
		return err
	}
	return s.DB.Transaction(func(tx *gorm.DB) error {
		head, err := agreementDecisionHead(tx)
		if err != nil {
			return err
		}
		var device entity.AgreementDevice
		if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND user_id = ? AND client_kind = ?", candidate.DeviceID, ownerID, ClientKindExamClient).
			Take(&device).Error; err != nil {
			return err
		}
		if head.ReleaseID != candidate.ReleaseID {
			return ErrAgreementConflict
		}
		release, err := agreementDecisionRelease(tx, head)
		if err != nil {
			return err
		}
		if !ownerExamDiagnosticRelease(release) {
			return gorm.ErrRecordNotFound
		}
		current, err := readEffectiveAgreementDecision(tx, release, device.ID)
		if err != nil {
			return err
		}
		who, kind := current.initial.UserID, current.initial.ClientKind
		if current.latest.ID != 0 {
			who, kind = current.latest.UserID, current.latest.ClientKind
		}
		if current.initial.ID != id || who == nil || *who != ownerID || kind != ClientKindExamClient {
			return gorm.ErrRecordNotFound
		}
		if !current.state.Accepted || current.state.Epoch != *epoch {
			return ErrAgreementConflict
		}
		requestID, err := uuid.NewRandom()
		if err != nil {
			return err
		}
		return tx.Create(&entity.AgreementDecision{
			ReleaseID: release.ID, DeviceID: device.ID, Epoch: *epoch + 1, RequestID: requestID.String(),
			Action: agreementDecisionWithdraw, UserID: &ownerID, ClientKind: ClientKindExamClient, DecidedAt: time.Now().UTC(),
		}).Error
	})
}
