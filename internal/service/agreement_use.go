package service

import (
	"errors"
	"strconv"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A zero result only applies before the one-time split. Once head 1 is
// marked historical, a missing, crossed or empty client head fails closed.
func currentClientRelease(db *gorm.DB, scope string) (int64, error) {
	id := AgreementHeadID(scope)
	if id < 2 || db == nil {
		return 0, ErrAgreementInput
	}
	var head entity.AgreementHead
	// Resolve the pointer and the publication's own scope in the same read.
	// Missing schema, a failed query and a crossed release are not legacy.
	result := db.Session(&gorm.Session{NewDB: true}).Table("agreement_heads AS h").
		Select("h.id,h.client_scope,COALESCE(r.id,0) AS release_id").
		Joins("LEFT JOIN agreement_releases r ON r.id=h.release_id AND r.client_scope=?", scope).
		Where("h.id IN ?", []int{1, id}).Order("h.id DESC").Limit(1).Find(&head)
	if result.Error != nil {
		return 0, result.Error
	}
	if result.RowsAffected == 0 {
		return 0, ErrAgreementConflict
	}
	if head.ID == 1 && head.Scope == "" {
		if err := checkCommonHead(db); err != nil {
			return 0, err
		}
		return 0, nil
	}
	if head.ID != id || head.Scope != scope || head.ReleaseID <= 0 {
		return 0, ErrAgreementConflict
	}
	return head.ReleaseID, nil
}

func WebAgreementCurrent(db *gorm.DB, userID int32) (bool, error) {
	id, err := currentClientRelease(db, AgreementWebUI)
	if err != nil || id == 0 {
		return err == nil, err
	}
	if userID <= 0 {
		return false, nil
	}
	var n int64
	who := WebAgreementPrincipal{UserID: userID}
	err = db.Session(&gorm.Session{NewDB: true}).Table("agreement_web_consents AS w").
		Joins("JOIN agreement_heads h ON h.release_id=w.release_id AND h.id=? AND h.client_scope=?", AgreementHeadID(AgreementWebUI), AgreementWebUI).
		Where("w.release_id=? AND w.user_id=? AND w.subject=? AND w.expires_at IS NULL", id, userID, who.subject(time.Now())).Count(&n).Error
	return n == 1, err
}

func clientAgreementKey(scope string, uid int32, device string) string {
	return agreementDigest("device-authorization/v1\x00" + scope + "\x00" + strconv.Itoa(int(uid)) + "\x00" + device)
}

// A migrated MariaDB may use different collations for the installation,
// decision and binding tables. Only fixed column expressions are passed here.
func agreementDeviceColumn(db *gorm.DB, column string) string {
	if db.Dialector.Name() == "mysql" {
		return "CAST(" + column + " AS BINARY)"
	}
	return column
}

// A device that already presented its installation proof stays subject to
// its agreement even if an older client omits X-Client-Mode. Look up the
// binding independently of the current release and decision so that both
// a new publication and a withdrawal keep the previous association gated.
func RecordedClientScope(db *gorm.DB, uid int32, device string) (string, error) {
	device = NormalizeDevicePoolDeviceID(device)
	if device == "" || uid <= 0 {
		return "", nil
	}
	if db == nil {
		return "", ErrAgreementInput
	}
	ext := clientAgreementKey(ClientKindExtension, uid, device)
	native := clientAgreementKey(AgreementNativeBrowser, uid, device)
	var bindings []string
	if err := db.Session(&gorm.Session{NewDB: true}).Model(&entity.AgreementUse{}).
		Where("binding IN ?", []string{ext, native}).Pluck("binding", &bindings).Error; err != nil {
		return "", err
	}
	if len(bindings) == 0 {
		return "", nil
	}
	if len(bindings) == 1 {
		switch bindings[0] {
		case ext:
			return ClientKindExtension, nil
		case native:
			return AgreementNativeBrowser, nil
		}
	}
	// Both modes on the same business ID require an explicit selection.
	return "", ErrAgreementConflict
}

// Only the protocol handler that holds BOTH an installation proof and
// a valid personal credential may remember an association. A renewal
// cannot silently move an old decision onto a new agreement.
func rememberDecision(tx *gorm.DB, release entity.AgreementRelease, principal *int32, tokenID int32, device string, current effectiveAgreementDecision) error {
	if principal == nil || device == "" || !current.state.Accepted || current.latest.ID == 0 || release.Scope == "" {
		return nil
	}
	if release.Scope != ClientKindExtension && release.Scope != AgreementNativeBrowser || !validDeviceHostIdentifier(device) || NormalizeDevicePoolDeviceID(device) != device {
		return ErrAgreementInput
	}
	use := entity.AgreementUse{Binding: clientAgreementKey(release.Scope, *principal, device), ReleaseID: release.ID, DeviceID: current.state.DeviceID, Epoch: current.state.Epoch}
	// Existing installations may only perform a status check on restart.
	// A claimed X-Device-Id alone is never evidence of an active account.
	active, err := agreementAccountBinding(tx, *principal, tokenID, device)
	if err != nil {
		return err
	}
	use.AccountBindingID, use.BindingGeneration = active.ID, active.D04Generation
	var prior entity.AgreementUse
	if err := tx.Where("binding = ?", use.Binding).Limit(1).Find(&prior).Error; err != nil {
		return err
	}
	if prior == use {
		return nil
	}
	return tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "binding"}}, DoUpdates: clause.AssignmentColumns([]string{"release_id", "device_id", "epoch", "account_binding_id", "binding_generation"})}).Create(&use).Error
}

func agreementAccountBinding(tx *gorm.DB, userID, tokenID int32, device string) (entity.AccountDeviceBinding, error) {
	var binding entity.AccountDeviceBinding
	if tokenID <= 0 || !tx.Migrator().HasTable(&entity.AccountDeviceBinding{}) {
		return binding, nil
	}
	q := devicePoolSession(tx).Model(&entity.AccountDeviceBinding{}).
		Select("id, device_id, d04_generation").
		Where("user_id = ? AND device_id = ? AND owner_kind = ? AND token_id = ?",
			userID, device, entity.DeviceBindingOwnerKindToken, tokenID)
	err := ActiveOrdinaryDeviceBindings(tx, q).Limit(1).Find(&binding).Error
	// MySQL may compare device identifiers case-insensitively.
	if err != nil || binding.DeviceID != device {
		return entity.AccountDeviceBinding{}, err
	}
	return binding, nil
}

// AdmitClientDeviceHost links an existing authenticated use only after the
// ordinary quota, ownership and instance checks have all passed. It cannot
// create an agreement, change a decision, or make an unverified use valid.
func AdmitClientDeviceHost(db *gorm.DB, auth AccessTokenAuthContext, device, instance, ip, mode, scope string) (string, DevicePoolDecision, error) {
	if scope != ClientKindExtension && scope != AgreementNativeBrowser {
		return AdmitDeviceHostWithMode(db, auth, device, instance, ip, mode)
	}
	return admitDeviceHost(db, auth, device, instance, ip, mode,
		func(tx *gorm.DB, actor AccessTokenAuthContext, normalized string) (deviceHostAdmissionCommit, error) {
			return func(persist func() error) error {
				if err := persist(); err != nil {
					return err
				}
				b, err := agreementAccountBinding(tx, actor.User.ID, actor.AccessToken.ID, normalized)
				if err != nil || b.ID == 0 {
					return err
				}
				return devicePoolSession(tx).Model(&entity.AgreementUse{}).
					Where("binding = ? AND account_binding_id = 0", clientAgreementKey(scope, actor.User.ID, normalized)).
					Updates(map[string]any{"account_binding_id": b.ID, "binding_generation": b.D04Generation}).Error
			}, nil
		})
}

func ClientAgreementCurrent(db *gorm.DB, scope string, userID int32, deviceID string) (bool, error) {
	if scope != ClientKindExtension && scope != AgreementNativeBrowser {
		return false, ErrAgreementInput
	}
	id, err := currentClientRelease(db, scope)
	if err != nil || id == 0 {
		return err == nil, err
	}
	if userID <= 0 || deviceID == "" || !validDeviceHostIdentifier(deviceID) || NormalizeDevicePoolDeviceID(deviceID) != deviceID {
		return false, nil
	}
	var count int64
	// Resolve the current decision again, including a withdrawal between
	// the last client check and this call. Never trust a stale cached boolean.
	device := agreementDeviceColumn(db, "u.device_id")
	err = db.Session(&gorm.Session{NewDB: true}).Table("agreement_uses AS u").Joins("JOIN agreement_heads h ON h.release_id=u.release_id AND h.id=?", AgreementHeadID(scope)).
		Joins("JOIN agreement_decisions a ON a.release_id=u.release_id AND a.device_id="+device+" AND a.epoch=u.epoch").
		Where("u.binding = ? AND u.release_id = ? AND a.client_kind = ? AND a.action = ?", clientAgreementKey(scope, userID, deviceID), id, scope, agreementDecisionAccept).
		Where("NOT EXISTS (SELECT 1 FROM agreement_decisions b WHERE b.release_id=u.release_id AND b.device_id=" + device + " AND b.epoch>u.epoch)").Count(&count).Error
	return count == 1, err
}

// Admission can also be the first occasion on which a business device is
// known. A header never grants access on its own.
func ConfirmDeviceAgreement(db *gorm.DB, scope string, userID int32, deviceID string, cred AgreementCredentials) (bool, error) {
	if scope == "" {
		scope = ClientKindExtension
	}
	if scope != ClientKindExtension && scope != AgreementNativeBrowser {
		return false, ErrAgreementProof
	}
	id, err := currentClientRelease(db, scope)
	if err != nil || id == 0 {
		return err == nil, err
	}
	if cred.Secret != "" {
		cred.BusinessDevice = deviceID
		status, e := (AgreementStore{DB: db, Scope: scope}).DecisionStatus(cred)
		if e != nil || !status.Accepted {
			return false, e
		}
	}
	return ClientAgreementCurrent(db, scope, userID, deviceID)
}

func scriptAgreementCurrent(db *gorm.DB, script entity.UserScript) bool {
	if !scriptAgreementSigned(script) {
		return false
	}
	id, err := currentClientRelease(db, ClientKindExamClient)
	return err == nil && (id == 0 || *script.AgreementReleaseID == id)
}

// Apply after attaching both grants. Their addresses can start a launcher,
// while LongAddress only reads status and remains useful with the history.
func (item *ScriptListItem) hideObsoleteLaunchers() {
	item.AgreementSigned = false
	item.Command, item.CompatibilityCommand, item.HTACommand, item.DownloadURL, item.Instruction = "", "", "", "", ""
	for _, grant := range []*ScriptShortAuthorizationView{item.ShortAuthorization, item.LauncherAuthorization} {
		if grant != nil {
			grant.Address, grant.Command, grant.HTACommand = "", "", ""
		}
	}
}

func checkScriptListAgreements(db *gorm.DB, items []ScriptListItem) error {
	if len(items) == 0 {
		return nil
	}
	id, err := currentClientRelease(db, ClientKindExamClient)
	if err != nil || id == 0 {
		return err
	}
	for i := range items {
		item := &items[i]
		if item.AgreementReleaseID == nil || *item.AgreementReleaseID != id {
			item.hideObsoleteLaunchers()
		}
	}
	return nil
}

func AgreementScopeError(err error) bool {
	return errors.Is(err, ErrAgreementProof) || errors.Is(err, ErrAgreementInput) || errors.Is(err, ErrAgreementConflict)
}
