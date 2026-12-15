package service

import (
	"net/netip"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
)

const (
	agreementRecordWebAccount = "web_account"
	agreementRecordWebBrowser = "web_browser"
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

// For the selected release, show explicit Web receipts separately from device
// decisions. Absence of a device receipt is not a rejection event. Default
// version is current.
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
	const webKind = "CASE WHEN w.user_id IS NULL THEN '" + agreementRecordWebBrowser + "' ELSE '" + agreementRecordWebAccount + "' END"
	deviceID, deviceKind := "d.id", "COALESCE(c.client_kind,d.client_kind)"
	if s.DB.Dialector.Name() == "mysql" {
		// Upgraded MariaDB tables may have different default collations.
		// Compare these opaque identifiers byte-for-byte, keeping the indexed
		// device_id columns on the receipt and decision tables unmodified.
		deviceID = "CAST(d.id AS BINARY)"
		deviceKind = "COALESCE(CAST(c.client_kind AS BINARY), CAST(d.client_kind AS BINARY))"
	}
	deviceFields := "d.id AS device_id, d.user_id, ? AS version, " + deviceKind + " AS client_kind, " +
		isAccepted + " AS accepted, c.accepted_at, c.ip, " +
		"CASE WHEN a.action = 'withdraw' THEN 'withdrawn' WHEN " + isAccepted + " THEN 'accepted' ELSE 'pending' END AS decision_state, "
	q := s.DB.Table("agreement_devices AS d").
		Joins("LEFT JOIN agreement_consents c ON c.device_id = "+deviceID+" AND c.release_id = ?", r.ID).
		Joins("LEFT JOIN agreement_decisions a ON a.device_id = "+deviceID+" AND a.release_id = ? AND "+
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
		q = q.Where(deviceKind+" = ?", f.ClientKind)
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

	// Device-only filters must not match a Web receipt. Web receipts represent
	// only affirmative actions; an anonymous receipt is not an unbound device.
	includeWeb := f.DeviceID == "" && !f.Unbound && ip == "" && (f.Accepted == nil || *f.Accepted) &&
		(f.ClientKind == "" || f.ClientKind == agreementRecordWebAccount || f.ClientKind == agreementRecordWebBrowser)
	if includeWeb {
		// SQLite can lose a datetime's declared type when UNION pairs it
		// with NULL. Carry the withdrawal's primary key through the union,
		// then read its timestamp directly from the typed table column.
		q = q.Select(deviceFields+"CASE WHEN a.action = 'withdraw' THEN a.id END AS withdrawal_id, "+
			"1 AS source_order, NULL AS sort_time, d.id AS device_sort_key, NULL AS web_sort_key", r.Version)
		web := s.DB.Table("agreement_web_consents AS w").
			Select("'' AS device_id, w.user_id, ? AS version, "+webKind+" AS client_kind, "+
				"1 AS accepted, w.accepted_at, NULL AS ip, 'accepted' AS decision_state, NULL AS withdrawal_id, "+
				"0 AS source_order, w.accepted_at AS sort_time, NULL AS device_sort_key, w.subject AS web_sort_key", r.Version).
			Where("w.release_id = ? AND (w.expires_at IS NULL OR w.expires_at > ?)", r.ID, time.Now().UTC())
		if f.UserID != nil {
			web = web.Where("w.user_id = ?", *f.UserID)
		}
		switch f.ClientKind {
		case agreementRecordWebBrowser:
			web = web.Where("w.user_id IS NULL")
		case agreementRecordWebAccount:
			web = web.Where("w.user_id IS NOT NULL")
		}
		if f.AcceptedFrom != nil {
			web = web.Where("w.accepted_at >= ?", f.AcceptedFrom.UTC())
		}
		if f.AcceptedTo != nil {
			web = web.Where("w.accepted_at < ?", f.AcceptedTo.UTC())
		}
		// Page once across both sources. Recent Web receipts stay visible even
		// when many devices are enrolled. The private subject only breaks sort
		// ties; it is not selected, returned or treated as a device identifier.
		// Keep the tie-breakers in separate UNION columns so an upgraded
		// database doesn't have to merge unrelated string collations.
		q = s.DB.Table("(? UNION ALL ?) AS records", q, web).
			Select("records.device_id, records.user_id, records.version, records.client_kind, records.accepted, " +
				"records.accepted_at, records.ip, records.decision_state, withdrawal.decided_at AS withdrawn_at").
			Joins("LEFT JOIN agreement_decisions AS withdrawal ON withdrawal.id = records.withdrawal_id").
			Order("source_order ASC, sort_time DESC, device_sort_key ASC, web_sort_key ASC")
	} else {
		q = q.Select(deviceFields+"a.decided_at AS withdrawn_at", r.Version).Order("d.id")
	}
	rows = []AgreementRecord{}
	err = q.Limit(f.Limit).Offset(f.Offset).Scan(&rows).Error
	// Select the datetime column directly so SQLite and MariaDB both scan it
	// as time.Time. Only expose it as a withdrawal when that is still active.
	for i := range rows {
		if rows[i].DecisionState != "withdrawn" {
			rows[i].WithdrawnAt = nil
		}
	}
	return
}
