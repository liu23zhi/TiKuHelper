package service

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	ownerExamConsentLimit       = 50
	adminExamConsentAuditAction = 1 // Existing account-log update action.
)

var ErrAgreementAdminRequired = errors.New("active agreement administrator required")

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

type AdminExamConsent struct {
	OwnerExamConsent
	UserID   int32  `json:"userId"`
	Username string `json:"username,omitempty"`
	DeviceID string `json:"deviceId"`
}

type AdminExamConsentList struct {
	Items []AdminExamConsent `json:"items"`
	More  bool               `json:"more"`
}

// Consents are addressed by a row reference (not by installation proof or a
// credential). Both roles are limited to bound exam installations.
func examConsentRows(db *gorm.DB, ownerID *int32) *gorm.DB {
	q := db.Table("agreement_consents AS consent").
		Joins("JOIN agreement_devices AS installation ON installation.id = consent.device_id").
		Where("installation.user_id > 0 AND installation.client_kind = ?", ClientKindExamClient)
	if ownerID != nil {
		q = q.Where("installation.user_id = ?", *ownerID)
	}
	return q
}

// A valid exam consent may refer to other terms. These controls are
// specifically for the notices that can govern diagnostic receipt uploads.
func examDiagnosticConsentRelease(release entity.AgreementRelease) bool {
	return diagnosticSummaryMatches(release) &&
		isDiagnosticReceiptAgreement(release.Version, AgreementContentHash(release.Body))
}

func (s AgreementStore) OwnerExamConsents(ownerID int32) (out OwnerExamConsentList, err error) {
	out.Items = []OwnerExamConsent{}
	if ownerID <= 0 {
		return out, ErrAgreementProof
	}
	rows, err := s.activeExamConsents(&ownerID, ownerExamConsentLimit, 0)
	if err != nil {
		return out, err
	}
	out.More = rows.More
	for _, row := range rows.Items {
		out.Items = append(out.Items, row.OwnerExamConsent)
	}
	return out, nil
}

// AdminExamConsents is for a caller that has already authenticated an enabled
// administrator. A nil userID selects across accounts, not anonymous records.
func (s AgreementStore) AdminExamConsents(userID *int32, limit, offset int) (AdminExamConsentList, error) {
	if (userID != nil && *userID <= 0) || limit < 1 || limit > 100 || offset < 0 || offset > 1000000 {
		return AdminExamConsentList{}, ErrAgreementInput
	}
	return s.activeExamConsents(userID, limit, offset)
}

func (s AgreementStore) activeExamConsents(ownerID *int32, limit, offset int) (out AdminExamConsentList, err error) {
	out.Items = []AdminExamConsent{}
	err = s.DB.Transaction(func(tx *gorm.DB) error {
		head, err := agreementDecisionHead(tx, ClientKindExamClient)
		if err != nil || head.ReleaseID == 0 {
			return err
		}
		release, err := agreementDecisionRelease(tx, head)
		if err != nil {
			return err
		}
		if !examDiagnosticConsentRelease(release) {
			return nil
		}
		var rows []struct {
			ID         int64
			UserID     int32
			DeviceID   string
			AcceptedAt time.Time
			Epoch      *int64
			DecidedAt  *time.Time
		}
		// A relabelled/rebound installation does not make a prior
		// account's consent or a different type of consent effective here.
		err = examConsentRows(tx, ownerID).
			Select("consent.id, installation.user_id, consent.device_id, consent.accepted_at, decision.epoch, decision.decided_at").
			Joins(`LEFT JOIN agreement_decisions AS decision ON decision.device_id = consent.device_id
    AND decision.release_id = consent.release_id AND decision.epoch = (
     SELECT MAX(d.epoch) FROM agreement_decisions AS d
      WHERE d.release_id = consent.release_id AND d.device_id = consent.device_id
    )`).
			Where("consent.release_id = ?", release.ID).
			Where(`((decision.id IS NULL AND consent.user_id = installation.user_id AND consent.client_kind = ?) OR
    (decision.id IS NOT NULL AND decision.user_id = installation.user_id AND decision.client_kind = ? AND decision.action = ?))`,
				ClientKindExamClient, ClientKindExamClient, agreementDecisionAccept).
			Order("consent.id DESC").Limit(limit + 1).Offset(offset).Scan(&rows).Error
		if err != nil {
			return err
		}
		if len(rows) > limit {
			out.More = true
			rows = rows[:limit]
		}
		ids := make([]int32, 0, len(rows))
		for _, row := range rows {
			ids = append(ids, row.UserID)
		}
		names, _ := LookupUsernamesWithDB(tx, ids)
		for _, row := range rows {
			item := OwnerExamConsent{ConsentRef: strconv.FormatInt(row.ID, 10), Version: release.Version, AcceptedAt: row.AcceptedAt.UTC()}
			if row.Epoch != nil {
				item.Epoch = *row.Epoch
			}
			if row.DecidedAt != nil {
				item.AcceptedAt = row.DecidedAt.UTC()
			}
			out.Items = append(out.Items, AdminExamConsent{OwnerExamConsent: item, UserID: row.UserID, Username: names[row.UserID], DeviceID: row.DeviceID})
		}
		return nil
	})
	return
}

// WithdrawOwnerExamConsent is intentionally one-way: no installation is
// created or rebound, no lease is required/renewed/ended, and no prior data is
// deleted. The same device lock serializes this action with native uploads.
func (s AgreementStore) WithdrawOwnerExamConsent(ownerID int32, ref string, epoch *int64) error {
	return s.withdrawExamConsent(&ownerID, 0, ref, epoch)
}

// WithdrawAdminExamConsent appends a decision on behalf of its actual owner.
// The operator is independently recorded in an audit in the same transaction.
func (s AgreementStore) WithdrawAdminExamConsent(adminID int32, ref string, epoch *int64) error {
	return s.withdrawExamConsent(nil, adminID, ref, epoch)
}

func (s AgreementStore) withdrawExamConsent(ownerID *int32, adminID int32, ref string, epoch *int64) error {
	id, err := strconv.ParseInt(ref, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != ref || epoch == nil || *epoch < 0 || *epoch >= maxAgreementDecisionEpoch {
		return ErrAgreementInput
	}
	if ownerID != nil && *ownerID <= 0 {
		return ErrAgreementProof
	}
	if ownerID == nil && adminID <= 0 {
		return ErrAgreementAdminRequired
	}
	// Discover the bound row without establishing a transaction snapshot.
	// Inside the transaction lock the release head then that same account's
	// installation before any snapshot reads of the ledger.
	var candidate struct {
		ReleaseID int64
		DeviceID  string
		UserID    int32
	}
	if err = examConsentRows(s.DB, ownerID).
		Select("consent.release_id, consent.device_id, installation.user_id").
		Where("consent.id = ?", id).Take(&candidate).Error; err != nil {
		return err
	}
	return s.DB.Transaction(func(tx *gorm.DB) error {
		head, err := agreementDecisionHead(tx, ClientKindExamClient)
		if err != nil {
			return err
		}
		var device entity.AgreementDevice
		if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND user_id = ? AND client_kind = ?", candidate.DeviceID, candidate.UserID, ClientKindExamClient).
			Take(&device).Error; err != nil {
			return err
		}
		var actor entity.User
		if ownerID == nil {
			// Use a current locked account row instead of trusting a role from
			// the initial HTTP authentication. Do not select credentials.
			err = tx.Clauses(clause.Locking{Strength: "SHARE"}).
				Select("id", "username", "role", "status").First(&actor, adminID).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAgreementAdminRequired
			}
			if err != nil {
				return err
			}
			if !strings.EqualFold(strings.TrimSpace(actor.Role), "admin") || !strings.EqualFold(strings.TrimSpace(actor.Status), "enabled") {
				return ErrAgreementAdminRequired
			}
		}
		if head.ReleaseID != candidate.ReleaseID {
			return ErrAgreementConflict
		}
		release, err := agreementDecisionRelease(tx, head)
		if err != nil {
			return err
		}
		if !examDiagnosticConsentRelease(release) {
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
		if current.initial.ID != id || who == nil || *who != candidate.UserID || kind != ClientKindExamClient {
			return gorm.ErrRecordNotFound
		}
		if !current.state.Accepted || current.state.Epoch != *epoch {
			return ErrAgreementConflict
		}
		requestID, err := uuid.NewRandom()
		if err != nil {
			return err
		}
		if err = tx.Create(&entity.AgreementDecision{
			ReleaseID: release.ID, DeviceID: device.ID, Epoch: *epoch + 1, RequestID: requestID.String(),
			Action: agreementDecisionWithdraw, UserID: &candidate.UserID, ClientKind: ClientKindExamClient, DecidedAt: time.Now().UTC(),
		}).Error; err != nil || ownerID != nil {
			return err
		}
		return WriteAccountAuditWithDB(tx, AccountAuditEvent{
			UserID: actor.ID, Username: actor.Username, Module: "agreement", Action: adminExamConsentAuditAction,
			Description: "管理员撤回考试诊断同意", CorrelationID: requestID.String(),
			Request: map[string]any{"targetUserId": candidate.UserID, "epoch": *epoch},
			Result:  map[string]any{"status": "withdrawn", "epoch": *epoch + 1},
		})
	})
}
