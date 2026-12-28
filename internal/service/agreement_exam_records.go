package service

import (
	"strconv"
	"strings"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

const (
	examScriptAvailable   = "available"
	examScriptUnavailable = "unavailable"
	examScriptDeleted     = "deleted"
	examRecordBatchSize   = 100
	examRecordScanLimit   = 500
)

type ExamAgreementRecord struct {
	ScriptID   int32               `json:"scriptId"`
	UserID     int32               `json:"userId"`
	Username   string              `json:"username,omitempty"`
	Version    string              `json:"version"`
	AcceptedAt time.Time           `json:"acceptedAt"`
	State      string              `json:"state"`
	Reason     string              `json:"reason,omitempty"`
	DeletedAt  *time.Time          `json:"deletedAt,omitempty"`
	LongEntry  *ExamAgreementEntry `json:"longEntry,omitempty"`
	ShortEntry *ExamAgreementEntry `json:"shortEntry,omitempty"`
}

type ExamAgreementEntry struct {
	State         string `json:"state"`
	Unlimited     bool   `json:"unlimited,omitempty"`
	RemainingUses *int64 `json:"remainingUses,omitempty"`
}

type ExamAgreementRecordPage struct {
	Items      []ExamAgreementRecord `json:"items"`
	NextCursor string                `json:"nextCursor,omitempty"`
}

// ExamRecords reports current command authorization alongside immutable signing
// evidence. It does not reserve a run, inspect balances, or resolve a live lease.
func (s AgreementStore) ExamRecords(f AgreementFilter, state, reason, cursor string) (ExamAgreementRecordPage, error) {
	return s.examRecordsAt(f, state, reason, cursor, time.Now())
}

func (s AgreementStore) examRecordsAt(f AgreementFilter, state, reason, cursor string, now time.Time) (out ExamAgreementRecordPage, err error) {
	if s.Scope != ClientKindExamClient || (state != examScriptAvailable && state != examScriptUnavailable) ||
		(reason != "" && (state != examScriptUnavailable || reason != examScriptDeleted)) ||
		f.Limit < 1 || f.Limit > 100 || f.Offset != 0 || f.DeviceID != "" || f.Unbound || f.IP != "" ||
		(f.Accepted != nil && !*f.Accepted) || (f.ClientKind != "" && f.ClientKind != ClientKindExamClient) ||
		(f.AcceptedFrom != nil && f.AcceptedTo != nil && !f.AcceptedFrom.Before(*f.AcceptedTo)) {
		return out, ErrAgreementInput
	}
	var cursorReleaseID int64
	var beforeID int32
	if cursor != "" {
		var ok bool
		cursorReleaseID, beforeID, ok = parseExamRecordsCursor(cursor)
		if !ok {
			return out, ErrAgreementInput
		}
	}
	current, err := s.Current()
	if err != nil {
		return out, err
	}
	release := current
	if f.Version != "" && f.Version != current.Version {
		release = entity.AgreementRelease{}
		if err := s.DB.Select("id", "version").Where("client_scope = ? AND version = ?", s.Scope, f.Version).First(&release).Error; err != nil {
			return out, err
		}
	}
	if cursorReleaseID != 0 && cursorReleaseID != release.ID {
		return out, ErrAgreementConflict
	}
	out.Items = make([]ExamAgreementRecord, 0, f.Limit)
	isCurrent := current.ID == release.ID
	if state == examScriptAvailable && !isCurrent {
		return out, nil
	}
	query := s.DB.Table(entity.TableNameUserScript).Where("agreement_release_id = ?", release.ID)
	if f.UserID != nil {
		query = query.Where("user_id = ?", *f.UserID)
	}
	if state == examScriptAvailable {
		// Filters here only narrow the candidates. Compare the exact clock and
		// stored windows in Go with the same rules used by script admission.
		query = query.Where("deleted_at IS NULL AND enabled = ? AND escrow_closing_at IS NULL", true).
			Where(`((launcher_disabled = ? AND launcher_needs_replacement = ? AND (launcher_max_uses <= 0 OR launcher_used_count < launcher_max_uses)) OR
			(short_entry_disabled = ? AND short_entry_needs_replacement = ? AND short_entry_address_key IS NOT NULL AND (short_entry_max_uses <= 0 OR short_entry_used_count < short_entry_max_uses)))`, false, false, false, false)
	} else if reason == examScriptDeleted {
		query = query.Where("deleted_at IS NOT NULL")
	}
	timeColumn := "created_at"
	timeBound := func(t time.Time) any { return t.UTC() }
	if s.DB.Dialector.Name() == "sqlite" {
		timeColumn = agreementSQLiteRecordTime(timeColumn)
		timeBound = func(t time.Time) any { return t.UTC().Format("2006-01-02 15:04:05.000000000") }
	}
	if f.AcceptedFrom != nil {
		query = query.Where(timeColumn+" >= ?", timeBound(*f.AcceptedFrom))
	}
	if f.AcceptedTo != nil {
		query = query.Where(timeColumn+" < ?", timeBound(*f.AcceptedTo))
	}
	query = query.Select(`id, user_id, created_at, deleted_at, enabled, escrow_closing_at, billing_mode,
		base_domain, scheme, use_wildcard_domain, short_code, launcher_locator, launcher_needs_replacement,
		launcher_disabled, launcher_starts_at, launcher_expires_at, launcher_windows, launcher_max_uses, launcher_used_count,
		short_entry_address, short_entry_address_key, short_entry_needs_replacement, short_entry_disabled,
		short_entry_starts_at, short_entry_expires_at, short_entry_windows, short_entry_max_uses, short_entry_used_count`)
	// IDs are assigned at creation. Bound the number of candidates examined
	// per request, even when several pages of scripts share unsuitable windows.
	more := false
scan:
	for scanned := 0; scanned < examRecordScanLimit; {
		var scripts []entity.UserScript
		batch := query.Session(&gorm.Session{}).Order("id DESC").Limit(examRecordBatchSize + 1)
		if beforeID != 0 {
			batch = batch.Where("id < ?", beforeID)
		}
		if err := batch.Find(&scripts).Error; err != nil {
			return out, err
		}
		more = len(scripts) > examRecordBatchSize
		if more {
			scripts = scripts[:examRecordBatchSize]
		}
		grants, err := examRecordGrants(s.DB, scripts, isCurrent)
		if err != nil {
			return out, err
		}
		for _, script := range scripts {
			record := examAgreementRecord(script, release.Version, isCurrent, grants[script.ID], now)
			if record.State == state && (reason == "" || record.Reason == reason) {
				if len(out.Items) == f.Limit {
					more = true // Continue before this first matching row not yet returned.
					break scan
				}
				out.Items = append(out.Items, record)
			}
			beforeID = script.ID
			scanned++
		}
		if !more {
			break
		}
	}
	if more && beforeID > 0 {
		out.NextCursor = strconv.FormatInt(release.ID, 10) + "." + strconv.FormatInt(int64(beforeID), 10)
	}
	ids := make([]int32, 0, len(out.Items))
	for _, row := range out.Items {
		ids = append(ids, row.UserID)
	}
	names, _ := LookupUsernamesWithDB(s.DB, ids)
	for i := range out.Items {
		out.Items[i].Username = names[out.Items[i].UserID]
	}
	return out, nil
}

func parseExamRecordsCursor(cursor string) (int64, int32, bool) {
	if len(cursor) > 30 {
		return 0, 0, false
	}
	oldRelease, before, ok := strings.Cut(cursor, ".")
	releaseID, e1 := strconv.ParseInt(oldRelease, 10, 64)
	id, e2 := strconv.ParseInt(before, 10, 32)
	return releaseID, int32(id), ok && e1 == nil && e2 == nil && releaseID > 0 && id > 0 &&
		oldRelease == strconv.FormatInt(releaseID, 10) && before == strconv.FormatInt(id, 10)
}

func examRecordGrants(db *gorm.DB, scripts []entity.UserScript, current bool) (map[int32]entity.ScriptActivationEntitlement, error) {
	var ids []int32
	if current {
		for _, script := range scripts {
			if script.DeletedAt == nil && script.EscrowClosingAt == nil && script.Enabled && script.BillingMode == entity.ScriptBillingModeActivation {
				ids = append(ids, script.ID)
			}
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	var grants []entity.ScriptActivationEntitlement
	if err := db.Select("script_id", "user_id", "redeemer_id", "archived_script_id", "activation_ticket_id", "run_session_id", "run_consumed_at").
		Where("script_id IN ? AND redeemed_at IS NOT NULL", ids).Find(&grants).Error; err != nil {
		return nil, err
	}
	byScript := make(map[int32]entity.ScriptActivationEntitlement, len(grants))
	for _, grant := range grants {
		if grant.ScriptID != nil {
			byScript[*grant.ScriptID] = grant
		}
	}
	return byScript, nil
}

func examAgreementRecord(script entity.UserScript, version string, current bool, grant entity.ScriptActivationEntitlement, now time.Time) ExamAgreementRecord {
	r := ExamAgreementRecord{ScriptID: script.ID, UserID: script.UserID, Version: version, AcceptedAt: script.CreatedAt,
		State: examScriptUnavailable, DeletedAt: script.DeletedAt}
	switch {
	case script.DeletedAt != nil:
		r.Reason = examScriptDeleted
	case script.EscrowClosingAt != nil:
		r.Reason = "closing"
	case !script.Enabled:
		r.Reason = "script_disabled"
	case !current:
		r.Reason = "agreement_obsolete"
	case script.BillingMode == entity.ScriptBillingModeActivation && (grant.ScriptID == nil || activationEntitlementRedeemer(grant) != script.UserID):
		r.Reason = "activation_missing"
	case script.BillingMode == entity.ScriptBillingModeActivation && scriptActivationSpent(grant):
		r.Reason = "activation_consumed"
	default:
		script.LauncherNeedsReplacement = script.LauncherNeedsReplacement || scriptLauncherRootReserved(script)
		r.LongEntry = examAgreementEntry(script, false, now)
		if script.ShortEntryAddress != "" {
			r.ShortEntry = examAgreementEntry(script, true, now)
		}
		if r.LongEntry.State == "active" || (r.ShortEntry != nil && r.ShortEntry.State == "active") {
			r.State = examScriptAvailable
		} else {
			r.Reason = "entries_unavailable"
		}
	}
	return r
}

func examAgreementEntry(script entity.UserScript, short bool, now time.Time) *ExamAgreementEntry {
	state, _ := storedScriptAuthorizationStatus(script, short, now)
	maximum, used := script.LauncherMaxUses, script.LauncherUsedCount
	if short {
		maximum, used = script.ShortEntryMaxUses, script.ShortEntryUsedCount
		if state == "active" && normalizeScriptScheme(script.Scheme) != "https" {
			state = "transport_unavailable"
		}
	} else if state == "active" && !scriptLauncherSchemeAllowed(script) {
		state = "transport_unavailable"
	}
	entry := &ExamAgreementEntry{State: state, Unlimited: maximum <= 0}
	if !entry.Unlimited {
		remaining := max(0, maximum-max(0, used))
		entry.RemainingUses = &remaining
	}
	return entry
}
