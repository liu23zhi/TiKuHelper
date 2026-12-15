package service

import (
	"fmt"
	"net/netip"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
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
	ScriptID      *int32     `json:"scriptId,omitempty"`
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
		err = s.DB.Where("client_scope = ? AND version = ?", s.StoredScope(), f.Version).First(&r).Error
	}
	if err != nil {
		return nil, err
	}
	historical := s.Scope == AgreementLegacy
	sqliteHistory := historical && s.DB.Dialector.Name() == "sqlite"
	timeColumn := func(column string) string {
		if sqliteHistory {
			return legacySQLiteRecordTime(column)
		}
		return column
	}
	timeBound := func(t time.Time) any {
		if sqliteHistory {
			return t.UTC().Format("2006-01-02 15:04:05.000000000")
		}
		return t.UTC()
	}
	filterTime := func(query *gorm.DB, column string) *gorm.DB {
		if f.AcceptedFrom != nil {
			query = query.Where(timeColumn(column)+" >= ?", timeBound(*f.AcceptedFrom))
		}
		if f.AcceptedTo != nil {
			query = query.Where(timeColumn(column)+" < ?", timeBound(*f.AcceptedTo))
		}
		return query
	}
	// Historic scripts can be retired but their individual acceptances
	// still belong to the original publication. Pre-script installations
	// have neither the table nor its later agreement column.
	includeScripts := (r.Scope == ClientKindExamClient || historical) && f.DeviceID == "" && !f.Unbound && ip == "" &&
		(f.Accepted == nil || *f.Accepted) && (f.ClientKind == "" || f.ClientKind == ClientKindExamClient)
	if historical && includeScripts {
		m := s.DB.Migrator()
		includeScripts = m.HasTable(entity.TableNameUserScript) && m.HasColumn(entity.TableNameUserScript, "agreement_release_id")
	}
	var scripts *gorm.DB
	if includeScripts {
		scripts = s.DB.Table(entity.TableNameUserScript).Where("agreement_release_id = ?", r.ID)
		if f.UserID != nil {
			scripts = scripts.Where("user_id = ?", *f.UserID)
		}
		scripts = filterTime(scripts, "created_at")
	}
	if r.Scope == ClientKindExamClient {
		rows = []AgreementRecord{}
		if !includeScripts {
			return rows, nil
		}
		err = scripts.Select("id AS script_id, user_id, created_at AS accepted_at, ? AS version, ? AS client_kind, 1 AS accepted, 'accepted' AS decision_state", r.Version, ClientKindExamClient).
			Order("created_at DESC, id DESC").Limit(f.Limit).Offset(f.Offset).Scan(&rows).Error
		return rows, err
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
	switch {
	case historical:
		// A new or never-signed installation has no evidence for this
		// historical release and must not be reported as pending on it.
		q = q.Where("(c.id IS NOT NULL OR a.id IS NOT NULL)")
	case r.Scope == AgreementWebUI:
		q = q.Where("1=0")
	case r.Scope == AgreementNativeBrowser || r.Scope == ClientKindExtension:
		q = q.Where("d.client_kind = ?", r.Scope)
	}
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
	q = filterTime(q, "c.accepted_at")
	if ip != "" {
		q = q.Where("c.ip = ?", ip)
	}

	// Device-only filters must not match a Web receipt. Web receipts represent
	// only affirmative actions; an anonymous receipt is not an unbound device.
	includeWeb := (r.Scope == "" || r.Scope == AgreementWebUI) && f.DeviceID == "" && !f.Unbound && ip == "" && (f.Accepted == nil || *f.Accepted) &&
		(f.ClientKind == "" || f.ClientKind == agreementRecordWebAccount || f.ClientKind == agreementRecordWebBrowser)
	if includeWeb || includeScripts {
		// SQLite can lose the declared type of a timestamp paired with
		// NULL. Carry only the withdrawal ID across the union, then join
		// the typed column. Separate tie-breakers avoid collating a Web
		// subject with a device ID on upgraded MariaDB installations.
		deviceRows := q.Select(deviceFields+"CASE WHEN a.action = 'withdraw' THEN a.id END AS withdrawal_id, "+
			"1 AS source_order, d.id AS device_sort_key, NULL AS web_sort_key, NULL AS script_id", r.Version)
		union, parts := "?", []any{deviceRows}
		if includeWeb {
			web := s.DB.Table("agreement_web_consents AS w").
				Select("'' AS device_id, w.user_id, ? AS version, "+webKind+" AS client_kind, "+
					"1 AS accepted, w.accepted_at, NULL AS ip, 'accepted' AS decision_state, NULL AS withdrawal_id, "+
					"0 AS source_order, NULL AS device_sort_key, w.subject AS web_sort_key, NULL AS script_id", r.Version).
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
			union += " UNION ALL ?"
			parts = append(parts, filterTime(web, "w.accepted_at"))
		}
		if includeScripts {
			union += " UNION ALL ?"
			parts = append(parts, scripts.Select("'' AS device_id, user_id, ? AS version, ? AS client_kind, "+
				"1 AS accepted, created_at AS accepted_at, NULL AS ip, 'accepted' AS decision_state, NULL AS withdrawal_id, "+
				"2 AS source_order, NULL AS device_sort_key, NULL AS web_sort_key, id AS script_id", r.Version, ClientKindExamClient))
		}
		q = s.DB.Table("("+union+") AS records", parts...).
			Select("records.device_id, records.user_id, records.version, records.client_kind, records.accepted, " +
				"records.accepted_at, records.ip, records.decision_state, records.script_id, withdrawal.decided_at AS withdrawn_at").
			Joins("LEFT JOIN agreement_decisions AS withdrawal ON withdrawal.id = records.withdrawal_id")
		if historical {
			q = q.Order(timeColumn("records.accepted_at") + " DESC").
				Order("source_order ASC, device_sort_key ASC, web_sort_key ASC, records.script_id DESC")
		} else {
			// Preserve the pre-split and WebUI listing contract.
			q = q.Order("source_order ASC, CASE WHEN source_order = 0 THEN records.accepted_at END DESC, device_sort_key ASC, web_sort_key ASC")
		}
	} else {
		q = q.Select(deviceFields+"a.decided_at AS withdrawn_at", r.Version)
		if historical {
			q = q.Order(timeColumn("c.accepted_at") + " DESC")
		}
		q = q.Order("d.id")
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

// SQLite stores Go timestamps as text with the original offset, so a script
// created at +08:00 may sort ahead of a later UTC receipt. Convert only the
// whole seconds to UTC: SQLite date functions round finer fractions to ms.
// Pad the original fraction to nine digits for exact, sortable UTC bounds.
// The column is always a fixed SQL expression from Records, never user input.
func legacySQLiteRecordTime(column string) string {
	return fmt.Sprintf(`(datetime(substr(%[1]s,1,19) ||
		CASE WHEN substr(%[1]s,-6,1) IN ('+','-') THEN substr(%[1]s,-6) ELSE '' END)
		|| '.' || substr(CASE
			WHEN substr(%[1]s,20,1) <> '.' THEN ''
			WHEN substr(%[1]s,-6,1) IN ('+','-') THEN substr(%[1]s,21,length(%[1]s)-26)
			ELSE rtrim(substr(%[1]s,21),'Z')
		END || '000000000',1,9))`, column)
}
