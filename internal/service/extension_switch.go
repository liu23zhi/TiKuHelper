package service

import (
	"errors"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrExtensionSwitchBinding = errors.New("verified extension device required")

type ExtensionSwitchReport struct {
	DeviceID string `json:"device_id"`
	Enabled  bool   `json:"enabled"`
	Changed  bool   `json:"changed"`
}

const switchDays = 30

var switchZone = time.FixedZone("Asia/Shanghai", 8*60*60)

func switchDay(at time.Time) int {
	y, m, d := at.In(switchZone).Date()
	return y*10000 + int(m)*100 + d
}

func switchFirstDay(now time.Time) int {
	return switchDay(now.In(switchZone).AddDate(0, 0, 1-switchDays))
}

func expireExtensionSwitchDates(db *gorm.DB, now time.Time) error {
	// A zero stamp keeps only the lifetime device/hour deduplication key.
	return db.Model(&entity.ExtensionSwitchHour{}).Where("last_day > 0 AND last_day < ?", switchFirstDay(now)).UpdateColumn("last_day", 0).Error
}

// LinkExtensionSwitch is only called after a successful ordinary admission.
// The optional proof cannot grant or consume a slot. Failures leave the
// admission intact; the switch endpoint still rechecks all authorization.
func (s AgreementStore) LinkExtensionSwitch(c AgreementCredentials, deviceID, instance string, policy func() error) error {
	if instance == "" {
		return ErrExtensionSwitchBinding
	}
	return s.extensionSwitch(c, deviceID, instance, nil, policy)
}

func (s AgreementStore) ReportExtensionSwitch(c AgreementCredentials, report ExtensionSwitchReport, policy func() error) error {
	return s.extensionSwitch(c, report.DeviceID, "", &report, policy)
}

func (s AgreementStore) extensionSwitch(c AgreementCredentials, deviceID, admittedInstance string, report *ExtensionSwitchReport, policy func() error) error {
	if !validD04RunningDeviceID(deviceID) || deviceID != NormalizeDevicePoolDeviceID(deviceID) {
		return ErrDeviceHostInvalidIdentity
	}
	auth, err := d04OrdinaryToken(s.DB, c)
	if err != nil {
		return err
	}
	if policy == nil {
		return ErrDeviceHostUnavailable
	}
	// Keep the admission lock order (device, account, token, release, proof,
	// binding). No registration, quota update or heartbeat occurs here.
	return withDeviceRegistrationWrite(s.DB, auth.User.ID, deviceID, true, func(tx *gorm.DB) error {
		if err := lockD04Token(tx, auth); err != nil {
			return err
		}
		grant, err := diagnosticConsentLocked(tx, c, false)
		if err != nil {
			return err
		}
		if grant.owner != auth.User.ID || !grant.allowsSwitch {
			return ErrDiagnosticConsent
		}
		b, err := d04ActiveBinding(tx, grant.owner, deviceID, auth.AccessToken.ID)
		if errors.Is(err, ErrD04DeviceBinding) {
			return ErrExtensionSwitchBinding
		}
		if err != nil {
			return err
		}
		if b.ClientInstance == "" || b.SessionReportedAt != nil || b.SessionCount != 0 ||
			(admittedInstance != "" && admittedInstance != b.ClientInstance) {
			return ErrExtensionSwitchBinding
		}
		bans, err := LoadActiveDeviceBansWithDB(tx, []string{deviceID}, time.Now())
		if err != nil {
			return err
		}
		if _, blocked := bans[deviceID]; blocked {
			return ErrExtensionSwitchBinding
		}
		if err := policy(); err != nil {
			return err
		}
		row, err := linkExtensionSwitch(tx, b, grant.installation, admittedInstance != "")
		if err != nil || report == nil {
			return err
		}
		return storeExtensionSwitch(tx, row, *report, time.Now().UTC())
	})
}

func extensionSwitchDeviceKey(deviceID string) string {
	return agreementDigest("extension-device:" + deviceID)
}

func linkExtensionSwitch(tx *gorm.DB, b entity.AccountDeviceBinding, installation string, admission bool) (entity.ExtensionSwitchState, error) {
	next := entity.ExtensionSwitchState{
		DeviceKey:         extensionSwitchDeviceKey(b.DeviceID),
		InstallationKey:   agreementDigest("extension-installation:" + installation),
		BindingID:         b.ID,
		BindingGeneration: b.D04Generation,
	}
	var prior entity.ExtensionSwitchState
	found := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("device_key = ?", next.DeviceKey).Limit(1).Find(&prior)
	if found.Error != nil {
		return next, found.Error
	}
	if found.RowsAffected != 0 {
		if prior.BindingID == b.ID && prior.BindingGeneration == b.D04Generation {
			if prior.InstallationKey != next.InstallationKey {
				return next, ErrExtensionSwitchBinding
			}
			return prior, nil
		}
		// A new generation can come from an ordinary business rebind without
		// an admission request. Only the original proof may follow that exact
		// binding. Moving to another account requires an explicit admission.
		if !admission && (prior.BindingID != b.ID || prior.InstallationKey != next.InstallationKey) {
			return next, ErrExtensionSwitchBinding
		}
		var old entity.AccountDeviceBinding
		r := tx.Where("id = ? AND revoked_at IS NULL", prior.BindingID).Limit(1).Find(&old)
		if r.Error != nil {
			return next, r.Error
		}
		if r.RowsAffected > 0 && old.ID != b.ID && old.ClientInstance != b.ClientInstance {
			return next, ErrExtensionSwitchBinding
		}
	} else {
		// Older installations have no proof link yet. Accept the first report only
		// when the exact active binding is unambiguous even across accounts.
		var competing int64
		if err := tx.Model(&entity.AccountDeviceBinding{}).Where("device_id = ? AND id <> ? AND revoked_at IS NULL", b.DeviceID, b.ID).Count(&competing).Error; err != nil {
			return next, err
		}
		if competing != 0 {
			return next, ErrExtensionSwitchBinding
		}
	}
	// A replacement business ID may reuse an installation only after the
	// earlier binding has ended. Expire that association, never its hour keys.
	var mapped entity.ExtensionSwitchState
	r := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("installation_key = ? AND device_key <> ?", next.InstallationKey, next.DeviceKey).Limit(1).Find(&mapped)
	if r.Error != nil {
		return next, r.Error
	}
	if r.RowsAffected != 0 {
		var live int64
		if err := tx.Model(&entity.AccountDeviceBinding{}).
			Where("id = ? AND d04_generation = ? AND revoked_at IS NULL", mapped.BindingID, mapped.BindingGeneration).
			Count(&live).Error; err != nil {
			return next, err
		}
		if live != 0 {
			return next, ErrExtensionSwitchBinding
		}
		if err := tx.Delete(&mapped).Error; err != nil {
			return next, err
		}
	}
	if found.RowsAffected == 0 {
		return next, tx.Create(&next).Error
	}
	// Clear the old owner's state on transfer. A later snapshot, not admission,
	// provides evidence of the new owner's switch position.
	return next, tx.Model(&prior).Select("InstallationKey", "BindingID", "BindingGeneration", "Enabled", "ReceivedUS").Updates(&next).Error
}

func storeExtensionSwitch(tx *gorm.DB, row entity.ExtensionSwitchState, report ExtensionSwitchReport, now time.Time) error {
	if err := tx.Model(&row).Updates(map[string]any{"enabled": report.Enabled, "received_us": now.UnixMicro()}).Error; err != nil {
		return err
	}
	if !report.Changed || !report.Enabled {
		return nil
	}
	// A real browser switch transition is explicit. A first snapshot, or a
	// change inferred from another device's current value, is not an opening.
	secret, err := readSwitchHistoryKey(tx)
	if err != nil {
		return err
	}
	if secret == nil {
		return errSwitchHistoryKey
	}
	hour := now.In(switchZone).Hour()
	stamp := entity.ExtensionSwitchHour{DeviceKey: switchHourKey(secret, row.DeviceKey, hour), Hour: hour, LastDay: switchDay(now)}
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "device_key"}, {Name: "hour"}},
		DoUpdates: clause.AssignmentColumns([]string{"last_day"}),
	}).Create(&stamp).Error
}

type PortraitExtensionSwitch struct {
	Enabled    bool      `json:"enabled"`
	ReceivedAt time.Time `json:"receivedAt"`
}

type PortraitExtensionHour struct {
	Hour    int   `json:"hour"`
	Devices int64 `json:"devices"`
}

type PortraitExtensionSwitchTotals struct {
	Enabled  int64                     `json:"enabled"`
	Disabled int64                     `json:"disabled"`
	Unknown  *int64                    `json:"unknown"`
	Hours    [24]PortraitExtensionHour `json:"hours"`
	AllHours [24]PortraitExtensionHour `json:"allHours"`
	Days     int                       `json:"days"`
}

// Unknown is null: ordinary host bindings include native hosts and older
// clients, so neither account counts nor all device slots are a denominator.
func fillExtensionSwitchPortrait(db *gorm.DB, p *UserPortrait) {
	if !db.Migrator().HasTable(&entity.ExtensionSwitchState{}) {
		p.ExtensionSwitchUnavailable = true
		return
	}
	q := devicePoolSession(db).Table("extension_switch_states AS s").
		Joins("JOIN account_device_bindings AS b ON b.id = s.binding_id AND b.d04_generation = s.binding_generation").
		Joins("JOIN users AS u ON u.id = b.user_id AND u.deleted_at IS NULL").
		Where("s.received_us > 0 AND b.revoked_at IS NULL AND b.owner_kind = ? AND b.session_count = 0 AND b.session_reported_at IS NULL", entity.DeviceBindingOwnerKindToken)
	if p.TargetUserID > 0 {
		var row entity.ExtensionSwitchState
		r := q.Select("s.enabled,s.received_us").Where("b.user_id = ?", p.TargetUserID).Order("s.received_us DESC, s.device_key").Limit(1).Find(&row)
		if r.Error != nil {
			p.ExtensionSwitchUnavailable = true
			return
		}
		if r.RowsAffected == 1 {
			p.ExtensionSwitch = &PortraitExtensionSwitch{Enabled: row.Enabled, ReceivedAt: time.UnixMicro(row.ReceivedUS).UTC()}
		}
		return
	}
	totals := PortraitExtensionSwitchTotals{Days: switchDays}
	var counts []struct {
		Enabled bool
		Devices int64
	}
	if q.Select("s.enabled, COUNT(*) AS devices").Group("s.enabled").Scan(&counts).Error != nil {
		return
	}
	for _, row := range counts {
		if row.Enabled {
			totals.Enabled = row.Devices
		} else {
			totals.Disabled = row.Devices
		}
	}
	var buckets []struct {
		Hour    int
		Devices int64
		Recent  int64
	}
	if devicePoolSession(db).Model(&entity.ExtensionSwitchHour{}).
		Select("hour, COUNT(*) AS devices, SUM(CASE WHEN last_day BETWEEN ? AND ? THEN 1 ELSE 0 END) AS recent", switchFirstDay(p.GeneratedAt), switchDay(p.GeneratedAt)).
		Group("hour").Scan(&buckets).Error != nil {
		return
	}
	for i := range totals.Hours {
		totals.Hours[i].Hour = i
		totals.AllHours[i].Hour = i
	}
	for _, bucket := range buckets {
		if bucket.Hour < 0 || bucket.Hour >= len(totals.Hours) {
			return
		}
		totals.Hours[bucket.Hour].Devices = bucket.Recent
		totals.AllHours[bucket.Hour].Devices = bucket.Devices
	}
	p.ExtensionSwitchTotals = &totals
}
