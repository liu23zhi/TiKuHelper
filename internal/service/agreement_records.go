package service

import (
	"net/netip"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
)

type AgreementFilter struct {
	DeviceID, Version, ClientKind string
	UserID                        *int32
	Unbound                       bool
	Accepted                      *bool
	AcceptedFrom, AcceptedTo      *time.Time // Inclusive lower, exclusive upper.
	IP                            string
	Limit, Offset                 int
}
type AgreementRecord struct {
	DeviceID      string     `json:"deviceId"`
	UserID        *int32     `json:"userId"`
	Version       string     `json:"version"`
	ClientKind    string     `json:"clientKind"`
	Accepted      bool       `json:"accepted"`
	DecisionState string     `json:"decisionState"`
	WithdrawnAt   *time.Time `json:"withdrawnAt,omitempty"`
	AcceptedAt    *time.Time `json:"acceptedAt"`
	IP            *string    `json:"ip"`
}

// One row per enrolled device for the selected version. Absence is not a
// rejection event: it has no invented timestamp/IP. Default version is current.
func (s AgreementStore) Records(f AgreementFilter) (rows []AgreementRecord, err error) {
	if f.Limit < 1 || f.Limit > 100 || f.Offset < 0 ||
		(f.AcceptedFrom != nil && f.AcceptedTo != nil && !f.AcceptedFrom.Before(*f.AcceptedTo)) {
		return nil, ErrAgreementInput
	}
	var ip string
	if f.IP != "" {
		addr, parseErr := netip.ParseAddr(f.IP)
		if parseErr != nil || addr.Zone() != "" {
			return nil, ErrAgreementInput
		}
		ip = addr.Unmap().String() // Same canonical form used by Accept.
	}
	var r entity.AgreementRelease
	if f.Version == "" {
		r, err = s.Current()
	} else {
		err = s.DB.Where("version = ?", f.Version).First(&r).Error
	}
	if err != nil {
		return nil, err
	}
	// Preserve the acceptance-time/IP filters on the original receipt.
	// A missing decision is compatible with old accepted or pending rows.
	const isAccepted = "(c.id IS NOT NULL AND (a.id IS NULL OR a.action = 'accept'))"
	q := s.DB.Table("agreement_devices AS d").
		Select("d.id AS device_id, d.user_id, ? AS version, COALESCE(c.client_kind,d.client_kind) AS client_kind, "+
			isAccepted+" AS accepted, c.accepted_at, c.ip, "+
			"CASE WHEN a.action = 'withdraw' THEN 'withdrawn' WHEN "+isAccepted+" THEN 'accepted' ELSE 'pending' END AS decision_state, "+
			"a.decided_at AS withdrawn_at", r.Version).
		Joins("LEFT JOIN agreement_consents c ON c.device_id = d.id AND c.release_id = ?", r.ID).
		Joins("LEFT JOIN agreement_decisions a ON a.device_id = d.id AND a.release_id = ? AND "+
			"a.epoch = (SELECT MAX(x.epoch) FROM agreement_decisions x WHERE x.device_id = a.device_id AND x.release_id = a.release_id)", r.ID)
	if f.DeviceID != "" {
		q = q.Where("d.id = ?", f.DeviceID)
	}
	if f.Unbound {
		q = q.Where("d.user_id IS NULL")
	} else if f.UserID != nil {
		q = q.Where("d.user_id = ?", *f.UserID)
	}
	if f.ClientKind != "" {
		q = q.Where("COALESCE(c.client_kind,d.client_kind) = ?", f.ClientKind)
	}
	if f.Accepted != nil {
		if *f.Accepted {
			q = q.Where(isAccepted)
		} else {
			q = q.Where("NOT " + isAccepted)
		}
	}
	if f.AcceptedFrom != nil {
		q = q.Where("c.accepted_at >= ?", f.AcceptedFrom.UTC())
	}
	if f.AcceptedTo != nil {
		q = q.Where("c.accepted_at < ?", f.AcceptedTo.UTC())
	}
	if ip != "" {
		q = q.Where("c.ip = ?", ip)
	}
	rows = []AgreementRecord{}
	err = q.Order("d.id").Limit(f.Limit).Offset(f.Offset).Scan(&rows).Error
	// Select the datetime column directly so SQLite and MariaDB both scan it
	// as time.Time. Only expose it as a withdrawal when that is still active.
	for i := range rows {
		if rows[i].DecisionState != "withdrawn" {
			rows[i].WithdrawnAt = nil
		}
	}
	return
}
