package service

import (
	"errors"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrDeviceHostInvalidIdentity = errors.New("缺少或无效的设备标识/客户端实例")
	ErrDeviceHostUnavailable     = errors.New("设备登记暂不可用")
	ErrDeviceHostAccountBanned   = errors.New("账号已被封禁")
	errDeviceRegistrationDenied  = errors.New("registration decision rejected")
)

// Capacity is account-scoped, not device-scoped. Use the existing user row
// for cross-process ordering on MariaDB and the T17 device transaction for
// same-device state transitions. Compatibility callers may have an old schema;
// only explicit admission requires both protections to be ready.
var sqliteDeviceAccountLocks [64]sync.Mutex

func sqliteDeviceAccountLock(userID int32) *sync.Mutex {
	return &sqliteDeviceAccountLocks[uint32(userID)%uint32(len(sqliteDeviceAccountLocks))]
}

func withDeviceRegistrationWrite(db *gorm.DB, userID int32, deviceID string, strict bool, action func(*gorm.DB) error) error {
	return withDeviceRegistrationWriteUsing(db, userID, deviceID, strict, nil, action)
}

func withDeviceRegistrationWriteUsing(db *gorm.DB, userID int32, deviceID string, strict bool, transact deviceTransaction, action func(*gorm.DB) error) error {
	usesRowLocks := db.Dialector.Name() != "sqlite"
	if !usesRowLocks {
		lock := sqliteDeviceAccountLock(userID)
		lock.Lock()
		defer lock.Unlock()
	}
	hasUserTable := db.Migrator().HasTable(&entity.User{})
	if strict && (!hasUserTable || !db.Migrator().HasTable(&entity.DeviceLifecycleLock{})) {
		return ErrDeviceHostUnavailable
	}

	if transact == nil && strict && db.Dialector.Name() == "sqlite" {
		transact = withSQLiteHostTransaction
	}
	return withDeviceLifecycleWriteUsing(db, deviceID, transact, func(tx *gorm.DB) error {
		if usesRowLocks && hasUserTable {
			var owner struct{ ID int32 }
			err := devicePoolSession(tx).Table(entity.TableNameUser).
				Select("id").Where("id = ?", userID).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&owner).Error
			if errors.Is(err, gorm.ErrRecordNotFound) && strict {
				return ErrInvalidAccessTokenAuthorization
			}
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
		}
		return action(tx)
	})
}

func checkDeviceHostAccount(db *gorm.DB, user entity.User) error {
	banned, err := IsBanned(db, user.ID)
	if err != nil {
		return err
	}
	if banned {
		return ErrDeviceHostAccountBanned
	}
	if !strings.EqualFold(strings.TrimSpace(user.Status), "enabled") {
		return ErrInvalidAccessTokenAuthorization
	}
	return nil
}

func validDeviceHostIdentifier(raw string) bool {
	return utf8.ValidString(raw) && !strings.ContainsRune(raw, utf8.RuneError) &&
		strings.IndexFunc(raw, unicode.IsControl) < 0
}

func hostAdmissionSchemaReady(db *gorm.DB) bool {
	return deviceRevocationColumnsAvailable(db) && deviceConflictInstanceColumnAvailable(db) && userLevelSchemaAvailable(db) &&
		devicePoolSessionCountColumnAvailable(db) && db.Migrator().HasTable(&entity.UserBan{}) &&
		db.Migrator().HasTable(&entity.UserDeviceBlock{}) && db.Migrator().HasTable(&entity.BlacklistEntry{}) &&
		db.Migrator().HasColumn(entity.TableNameAccountDeviceBinding, "owner_kind") &&
		db.Migrator().HasColumn(entity.TableNameAccountDeviceBinding, "token_id") &&
		db.Migrator().HasColumn(entity.TableNameUser, "device_limit_override")
}

// AdmitDeviceHost never confuses a compatibility allow/fail-open with a
// registered device. The caller's identity is from the ordinary access-key resolver.
func AdmitDeviceHost(db *gorm.DB, auth AccessTokenAuthContext, rawDevice, rawInstance, clientIP string) (string, DevicePoolDecision, error) {
	return AdmitDeviceHostWithMode(db, auth, rawDevice, rawInstance, clientIP, "")
}

// The mode never participates in the admission decision, token checks or device identity.
func AdmitDeviceHostWithMode(db *gorm.DB, auth AccessTokenAuthContext, rawDevice, rawInstance, clientIP, mode string) (string, DevicePoolDecision, error) {
	return admitDeviceHost(db, auth, rawDevice, rawInstance, clientIP, mode, nil)
}

// An optional prepare hook locks additional authority before the admission
// snapshot. Its returned commit hook persists the association atomically.
type deviceHostAdmissionCommit func(persist func() error) error
type deviceHostAdmissionPrepare func(*gorm.DB, AccessTokenAuthContext, string) (deviceHostAdmissionCommit, error)

func admitDeviceHost(db *gorm.DB, auth AccessTokenAuthContext, rawDevice, rawInstance, clientIP, mode string, prepare deviceHostAdmissionPrepare) (string, DevicePoolDecision, error) {
	deviceID, instance := NormalizeDevicePoolDeviceID(rawDevice), NormalizeDeviceClientInstance(rawInstance)
	if deviceID == "" || instance == "" || !validDeviceHostIdentifier(rawDevice) || !validDeviceHostIdentifier(rawInstance) {
		return "", DevicePoolDecision{}, ErrDeviceHostInvalidIdentity
	}
	userID, tokenID := auth.User.ID, auth.AccessToken.ID
	if userID <= 0 || tokenID <= 0 || auth.AccessToken.UserID != userID || auth.AccessToken.ScriptID != 0 {
		return "", DevicePoolDecision{}, ErrInvalidAccessTokenAuthorization
	}
	if db == nil {
		return "", DevicePoolDecision{}, ErrDeviceHostUnavailable
	}

	var decision DevicePoolDecision
	err := withDeviceRegistrationWrite(db, userID, deviceID, true, func(tx *gorm.DB) error {
		if !hostAdmissionSchemaReady(tx) {
			return ErrDeviceHostUnavailable
		}
		fresh := devicePoolSession(tx)

		// Validate the previously authenticated token again inside the commit
		// boundary. Explicit admission does not extend its credential scope.
		var token entity.AccessToken
		if err := fresh.Where("id = ? AND user_id = ?", tokenID, userID).
			Clauses(clause.Locking{Strength: "UPDATE"}).Take(&token).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrInvalidAccessTokenAuthorization
			}
			return err
		}
		if token.ScriptID != 0 || !strings.EqualFold(strings.TrimSpace(token.Status), "enabled") ||
			!AccessTokenQuotaLimitValid(token.TotalQuotaLimit) || token.TokenHash != auth.AccessToken.TokenHash {
			return ErrInvalidAccessTokenAuthorization
		}
		var commit deviceHostAdmissionCommit
		if prepare != nil {
			var err error
			// MariaDB repeatable read must not establish the business
			// snapshot until the agreement device has been locked.
			commit, err = prepare(tx, auth, deviceID)
			if err != nil {
				return err
			}
		}
		var user entity.User
		if err := fresh.Where("id = ?", userID).Take(&user).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrInvalidAccessTokenAuthorization
			}
			return err
		}
		if err := checkDeviceHostAccount(fresh, user); err != nil {
			return err
		}

		var policyErr error
		decision, policyErr = inspectHostAdmission(tx, userID, deviceID, instance)
		if policyErr != nil {
			return policyErr
		}
		if !decision.Allowed {
			// A rejected device must not leave even a new lock row behind.
			return errDeviceRegistrationDenied
		}
		persist := func() error {
			return persistAdmittedHost(tx, userID, deviceID, instance, clientIP, tokenID, mode == NativeBrowserMode)
		}
		if commit != nil {
			return commit(persist)
		}
		return persist()
	})
	if errors.Is(err, errDeviceRegistrationDenied) {
		err = nil
	}
	return deviceID, decision, err
}

func inspectHostAdmission(db *gorm.DB, userID int32, deviceID, instance string) (DevicePoolDecision, error) {
	bans, err := LoadActiveDeviceBansWithDB(db, []string{deviceID}, time.Now())
	if err != nil {
		return DevicePoolDecision{}, err
	}
	if ban, blocked := bans[deviceID]; blocked {
		return DevicePoolDecision{Reason: DevicePoolReasonDeviceBlacklisted, Used: DevicePoolUsedUnknown, Message: "该设备已被限制使用", BlacklistEntryID: ban.EntryID}, nil
	}
	blocked, err := AccountDeviceHasBlock(db, userID, deviceID)
	if err != nil {
		return DevicePoolDecision{}, err
	}
	if blocked {
		return DevicePoolDecision{Reason: DevicePoolReasonUserBlocked, Used: DevicePoolUsedUnknown, Message: "你已拉黑该设备"}, nil
	}

	// A MariaDB collation-equivalent value can hit the same-account unique
	// index without being the requested device identifier. Reject that collision
	// while the account lock is still held, before touching either binding.
	var stored struct{ DeviceID string }
	err = devicePoolSession(db).Model(&entity.AccountDeviceBinding{}).
		Select("device_id").Where("user_id = ? AND device_id = ?", userID, deviceID).Take(&stored).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return DevicePoolDecision{}, err
	}
	if err == nil && stored.DeviceID != deviceID {
		return DevicePoolDecision{Reason: DevicePoolReasonDeviceIDConflict, Used: DevicePoolUsedUnknown, Message: DeviceConflictMessage}, nil
	}

	_, bound, err := activeDeviceBindingID(db, userID, deviceID)
	if err != nil {
		return DevicePoolDecision{}, err
	}
	if !bound {
		claimed, err := loadDeviceConflictClaimedInstances(db, deviceID)
		if err != nil {
			return DevicePoolDecision{}, err
		}
		for _, other := range claimed {
			if other != "" && other != instance {
				return DevicePoolDecision{Reason: DevicePoolReasonDeviceIDConflict, Used: DevicePoolUsedUnknown, Message: DeviceConflictMessage}, nil
			}
		}
	}
	limit, source, err := EffectiveDeviceLimit(db, userID)
	if err != nil {
		return DevicePoolDecision{}, err
	}
	// 读到的名额一直保护到本次登记提交。已绑定宿主仍可重新登记并上报
	// 关闭后的真实会话数，业务请求另行按最新占用检查。
	used, err := countDeviceSlots(db, userID, true)
	if err != nil {
		return DevicePoolDecision{}, err
	}
	decision := DevicePoolDecision{Limit: limit, Used: used, LimitSource: source, Enforced: limit != 0}
	switch {
	case limit < 0:
		decision.Reason, decision.Message = DevicePoolReasonForbidden, "当前账号等级不允许在任何设备上使用，请联系管理员"
	case limit > 0 && !bound && used >= int64(limit):
		decision.Reason, decision.Message = DevicePoolReasonLimitExceeded, BuildDevicePoolLimitExceededMessage(limit, used)
	default:
		decision.Allowed = true
		decision.Reason = DevicePoolReasonWithinLimit
		if bound {
			decision.Reason = DevicePoolReasonAlreadyRegistered
		}
	}
	return decision, nil
}

func persistAdmittedHost(db *gorm.DB, userID int32, deviceID, instance, clientIP string, tokenID int32, native bool) error {
	if err := persistDeviceBinding(db, userID, deviceID, DeviceBindingRegisterOptions{
		OwnerKind: entity.DeviceBindingOwnerKindToken, TokenID: tokenID, ClientInstance: instance, ClientIP: clientIP,
		initialNativeSession: native,
	}); err != nil {
		return err
	}
	// Explicit success can only name an effective binding with the exact
	// normalized identifier. Do not let a broad storage collation prove it.
	query := devicePoolSession(db).Model(&entity.AccountDeviceBinding{}).
		Select("device_id").Where("user_id = ? AND device_id = ?", userID, deviceID)
	var stored struct{ DeviceID string }
	if err := ActiveOrdinaryDeviceBindings(db, query).Take(&stored).Error; err != nil {
		return err
	}
	if stored.DeviceID != deviceID {
		return ErrDeviceHostUnavailable
	}
	return nil
}
