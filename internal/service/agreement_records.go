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
	ScriptID       *int32     `json:"scriptId,omitempty"`
	DeviceID       string     `json:"deviceId"`
	UserID         *int32     `json:"userId"` // The original receipt principal, never inferred from later usage.
	BoundUserIDs   []int32    `gorm:"-" json:"boundUserIds,omitempty"`
	Username       string     `gorm:"-" json:"username,omitempty"`
	BoundUsernames []string   `gorm:"-" json:"boundUsernames,omitempty"`
	Version        string     `json:"version"`
	ClientKind     string     `json:"clientKind"`
	Accepted       bool       `json:"accepted"`
	DecisionState  string     `json:"decisionState"`
	WithdrawnAt    *time.Time `json:"withdrawnAt,omitempty"`
	AcceptedAt     *time.Time `json:"acceptedAt"`
	IP             *string    `json:"ip"`
}

// For the selected release, show explicit Web receipts separately from device
// decisions. Absence of a device receipt is not a rejection event. Default
// version is current.
func (s AgreementStore) Records(f AgreementFilter) (rows []AgreementRecord, err error) {
	if AgreementHeadID(s.Scope) == 0 || f.Limit < 1 || f.Limit > 100 || f.Offset < 0 ||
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
		if s.Scope == "" {
			// An omitted scope follows the same extension default as Current.
			// Never use an empty scope to find archived releases by version.
			s, err = ClientAgreementStore(s.DB, ClientKindExtension)
			if err != nil {
				return nil, err
			}
		}
		err = s.DB.Where("client_scope = ? AND version = ?", s.Scope, f.Version).First(&r).Error
	}
	if err != nil {
		return nil, err
	}
	sqlite := s.DB.Dialector.Name() == "sqlite"
	timeColumn := func(column string) string {
		if sqlite {
			return agreementSQLiteRecordTime(column)
		}
		return column
	}
	timeBound := func(t time.Time) any {
		if sqlite {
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
	if r.Scope == ClientKindExamClient {
		rows = []AgreementRecord{}
		if f.DeviceID != "" || f.Unbound || ip != "" || (f.Accepted != nil && !*f.Accepted) ||
			(f.ClientKind != "" && f.ClientKind != ClientKindExamClient) {
			return rows, nil
		}
		scripts := s.DB.Table(entity.TableNameUserScript).Where("agreement_release_id = ?", r.ID)
		if f.UserID != nil {
			scripts = scripts.Where("user_id = ?", *f.UserID)
		}
		err = filterTime(scripts, "created_at").Select("id AS script_id, user_id, created_at AS accepted_at, ? AS version, ? AS client_kind, 1 AS accepted, 'accepted' AS decision_state", r.Version, ClientKindExamClient).
			Order(timeColumn("created_at") + " DESC, id DESC").Limit(f.Limit).Offset(f.Offset).Scan(&rows).Error
		fillAgreementRecordUsernames(s.DB, rows)
		return rows, err
	}
	// Preserve the acceptance-time/IP filters on the original receipt.
	// A missing decision is compatible with old accepted or pending rows.
	const isAccepted = "(c.id IS NOT NULL AND (a.id IS NULL OR a.action = 'accept'))"
	const webKind = "CASE WHEN w.user_id IS NULL THEN '" + agreementRecordWebBrowser + "' ELSE '" + agreementRecordWebAccount + "' END"
	deviceID, deviceKind := agreementDeviceColumn(s.DB, "d.id"), "COALESCE(c.client_kind,d.client_kind)"
	if s.DB.Dialector.Name() == "mysql" {
		deviceKind = "COALESCE(CAST(c.client_kind AS BINARY), CAST(d.client_kind AS BINARY))"
	}
	principal := "d.user_id"
	var accounts *gorm.DB
	q := s.DB.Table("agreement_devices AS d").
		Joins("LEFT JOIN agreement_consents c ON c.device_id = "+deviceID+" AND c.release_id = ?", r.ID).
		Joins("LEFT JOIN agreement_decisions a ON a.device_id = "+deviceID+" AND a.release_id = ? AND "+
			"a.epoch = (SELECT MAX(x.epoch) FROM agreement_decisions x WHERE x.device_id = a.device_id AND x.release_id = a.release_id)", r.ID)
	switch r.Scope {
	case AgreementWebUI:
		q = q.Where("1=0")
	case AgreementNativeBrowser, ClientKindExtension:
		// Older code could backfill a first anonymous consent when a user
		// signed a later release. The append-only first event is authoritative.
		q = q.Where("d.client_kind = ?", r.Scope).
			Joins("LEFT JOIN agreement_decisions first_event ON first_event.device_id = "+deviceID+" AND first_event.release_id = ? AND first_event.epoch = 1 AND first_event.action = 'accept'", r.ID)
		principal = "CASE WHEN first_event.id IS NULL THEN c.user_id ELSE first_event.user_id END"
		accounts = agreementRecordAccounts(s.DB, r)
	}
	if f.DeviceID != "" {
		q = q.Where(deviceID+" = ?", f.DeviceID)
	}
	if accounts != nil {
		// Filter before pagination, without duplicating installations that
		// have multiple independently proven, still active account bindings.
		if f.Unbound {
			q = q.Where(deviceID+" NOT IN (?)", accounts.Session(&gorm.Session{}).Select("u.device_id"))
		} else if f.UserID != nil {
			matches := accounts.Session(&gorm.Session{}).Select("u.device_id").Where("account_device_bindings.user_id = ?", *f.UserID)
			q = q.Where("("+principal+" = ? OR "+deviceID+" IN (?))", *f.UserID, matches)
		}
	} else if f.Unbound {
		q = q.Where(principal + " IS NULL")
	} else if f.UserID != nil {
		q = q.Where(principal+" = ?", *f.UserID)
	}
	deviceFields := "d.id AS device_id, " + principal + " AS user_id, ? AS version, " + deviceKind + " AS client_kind, " +
		isAccepted + " AS accepted, c.accepted_at, c.ip, " +
		"CASE WHEN a.action = 'withdraw' THEN 'withdrawn' WHEN " + isAccepted + " THEN 'accepted' ELSE 'pending' END AS decision_state, "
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
	if includeWeb {
		// SQLite can lose the declared type of a timestamp paired with
		// NULL. Carry only the withdrawal ID across the union, then join
		// the typed column. Separate tie-breakers avoid collating a Web
		// subject with a device ID on upgraded MariaDB installations.
		deviceRows := q.Select(deviceFields+"CASE WHEN a.action = 'withdraw' THEN a.id END AS withdrawal_id, "+
			"1 AS source_order, d.id AS device_sort_key, NULL AS web_sort_key", r.Version)
		web := s.DB.Table("agreement_web_consents AS w").
			Select("'' AS device_id, w.user_id, ? AS version, "+webKind+" AS client_kind, "+
				"1 AS accepted, w.accepted_at, NULL AS ip, 'accepted' AS decision_state, NULL AS withdrawal_id, "+
				"0 AS source_order, NULL AS device_sort_key, w.subject AS web_sort_key", r.Version).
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
		q = s.DB.Table("(? UNION ALL ?) AS records", deviceRows, filterTime(web, "w.accepted_at")).
			Select("records.device_id, records.user_id, records.version, records.client_kind, records.accepted, " +
				"records.accepted_at, records.ip, records.decision_state, withdrawal.decided_at AS withdrawn_at").
			Joins("LEFT JOIN agreement_decisions AS withdrawal ON withdrawal.id = records.withdrawal_id")
		q = q.Order("source_order ASC, CASE WHEN source_order = 0 THEN records.accepted_at END DESC, device_sort_key ASC, web_sort_key ASC")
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
	if err != nil || len(rows) == 0 {
		return rows, err
	}
	if accounts == nil {
		fillAgreementRecordUsernames(s.DB, rows)
		return rows, nil
	}
	devices := make([]string, len(rows))
	index := make(map[string]int, len(rows))
	for i, row := range rows {
		devices[i], index[row.DeviceID] = row.DeviceID, i
	}
	var links []struct {
		DeviceID string
		UserID   int32
	}
	err = accounts.Select("DISTINCT u.device_id, account_device_bindings.user_id").
		Where("u.device_id IN ?", devices).Order("account_device_bindings.user_id").Scan(&links).Error
	if err != nil {
		return nil, err
	}
	for _, link := range links {
		if i, found := index[link.DeviceID]; found {
			rows[i].BoundUserIDs = append(rows[i].BoundUserIDs, link.UserID)
		}
	}
	fillAgreementRecordUsernames(s.DB, rows)
	return rows, nil
}

func fillAgreementRecordUsernames(db *gorm.DB, rows []AgreementRecord) {
	ids := make([]int32, 0, len(rows))
	for _, row := range rows {
		if row.UserID != nil {
			ids = append(ids, *row.UserID)
		}
		ids = append(ids, row.BoundUserIDs...)
	}
	names, _ := LookupUsernamesWithDB(db, ids)
	for i := range rows {
		if rows[i].UserID != nil {
			rows[i].Username = names[*rows[i].UserID]
		}
		for _, id := range rows[i].BoundUserIDs {
			rows[i].BoundUsernames = append(rows[i].BoundUsernames, names[id])
		}
	}
}

// This association is valid only for the exact device lifetime and decision
// verified by the server. A later approval, withdrawal, unbind or restoration
// cannot revive an earlier link. Never join by a user-provided device string.
func agreementRecordAccounts(db *gorm.DB, r entity.AgreementRelease) *gorm.DB {
	device := agreementDeviceColumn(db, "u.device_id")
	q := db.Table("agreement_uses AS u").
		Joins("JOIN account_device_bindings ON account_device_bindings.id = u.account_binding_id AND account_device_bindings.d04_generation = u.binding_generation").
		Joins("JOIN agreement_decisions verified ON verified.device_id = "+device+" AND verified.release_id = u.release_id AND verified.epoch = u.epoch").
		Where("u.release_id = ? AND verified.client_kind = ? AND verified.action = 'accept'", r.ID, r.Scope).
		Where("NOT EXISTS (SELECT 1 FROM agreement_decisions newer WHERE newer.device_id = "+device+" AND newer.release_id = u.release_id AND newer.epoch > u.epoch)").
		Where("account_device_bindings.owner_kind = ? AND account_device_bindings.token_id > 0", entity.DeviceBindingOwnerKindToken).
		Where("EXISTS (SELECT 1 FROM access_tokens token WHERE token.id = account_device_bindings.token_id AND "+
			"token.user_id = account_device_bindings.user_id AND (token.script_id = 0 OR token.script_id IS NULL))").
		Where("EXISTS (SELECT 1 FROM users WHERE users.id = account_device_bindings.user_id AND users.deleted_at IS NULL)")
	return ActiveOrdinaryDeviceBindings(db, q)
}

// SQLite stores Go timestamps as text with the original offset, so a script
// created at +08:00 may sort ahead of a later UTC receipt. Convert only the
// whole seconds to UTC: SQLite date functions round finer fractions to ms.
// Pad the original fraction to nine digits for exact, sortable UTC bounds.
// The column is always a fixed SQL expression from Records, never user input.
func agreementSQLiteRecordTime(column string) string {
	return fmt.Sprintf(`(datetime(substr(%[1]s,1,19) ||
		CASE WHEN substr(%[1]s,-6,1) IN ('+','-') THEN substr(%[1]s,-6) ELSE '' END)
		|| '.' || substr(CASE
			WHEN substr(%[1]s,20,1) <> '.' THEN ''
			WHEN substr(%[1]s,-6,1) IN ('+','-') THEN substr(%[1]s,21,length(%[1]s)-26)
			ELSE rtrim(substr(%[1]s,21),'Z')
		END || '000000000',1,9))`, column)
}
