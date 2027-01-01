package service

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrScriptRunIdentityRequired = errors.New("脚本身份码不能为空")

type ScriptRunSessionGrant struct {
	Token         string    `json:"token"`
	ExpiresAt     time.Time `json:"expiresAt"`
	ScriptID      int32     `json:"scriptId"`
	AccessTokenID int32     `json:"accessTokenId"`
	HeartbeatURL  string    `json:"heartbeatUrl,omitempty"`
	EndUDPPort    int       `json:"endUdpPort,omitempty"`
}

// ActivateScriptRunSessionWithDB consumes the short-lived activation ticket
// and binds a new 150-minute session to this executable identity.
func ActivateScriptRunSessionWithDB(db *gorm.DB, shortCode, activationToken, identity string) (ScriptRunSessionGrant, error) {
	return activateScriptRunSessionWithDB(db, shortCode, activationToken, identity, nil)
}

// PreflightLeasedScriptRunSessionWithDB runs the same validation, quota and
// single-device checks as a managed activation inside a transaction that is
// always rolled back. It consumes no ticket, counts no run and creates no
// lease. Success is only a point-in-time answer: the caller must still use the
// authoritative activation after starting the client. This lets the native
// host reject an already-online script before launching an exam client.
func PreflightLeasedScriptRunSessionWithDB(db *gorm.DB, shortCode, activationToken, identity, clientIP string, durationMinutes int) error {
	if db == nil {
		return errors.New("数据库不可用")
	}
	// Warm IP geolocation outside the rolled-back preflight transaction so a
	// valid ticket populates the cache permanently and holds no DB lock during
	// any upstream lookup.
	lease, err := prepareScriptRunLease(db, shortCode, activationToken, identity, clientIP, durationMinutes)
	if err != nil {
		return err
	}
	tx := db.Begin()
	if tx.Error != nil {
		return tx.Error
	}
	_, activationErr := activateScriptRunSessionWithDB(tx, shortCode, activationToken, identity, lease)
	rollbackErr := tx.Rollback().Error
	if activationErr != nil {
		return activationErr
	}
	return rollbackErr
}

func activateScriptRunSessionWithDB(db *gorm.DB, shortCode, activationToken, identity string, lease *scriptRunLeaseRequest) (ScriptRunSessionGrant, error) {
	shortCode = strings.TrimSpace(shortCode)
	activationToken = strings.TrimSpace(activationToken)
	identity = strings.TrimSpace(identity)
	if shortCode == "" || activationToken == "" {
		return ScriptRunSessionGrant{}, ErrScriptTokenRequired
	}
	if identity == "" {
		return ScriptRunSessionGrant{}, ErrScriptRunIdentityRequired
	}
	if len(identity) > 256 {
		return ScriptRunSessionGrant{}, ErrScriptRunIdentityRequired
	}
	if db == nil {
		return ScriptRunSessionGrant{}, errors.New("数据库不可用")
	}

	var plainSessionToken string
	if lease != nil {
		plainSessionToken = scriptLeaseToken(activationToken, identity)
	} else {
		secret, err := randomScriptSecret(32)
		if err != nil {
			return ScriptRunSessionGrant{}, err
		}
		plainSessionToken = "sr_" + secret
	}
	ticketHash := hashScriptSecret(activationToken)
	fresh := db.Session(&gorm.Session{NewDB: true})
	var locator entity.ScriptExchangeToken
	if err := fresh.Select("id", "script_id").Where("token_hash = ? AND purpose = ?", ticketHash, "activation").Take(&locator).Error; err != nil {
		return ScriptRunSessionGrant{}, ErrScriptTokenInvalid
	}
	var result ScriptRunSessionGrant
	err := fresh.Transaction(func(tx *gorm.DB) error {
		var script entity.UserScript
		// Lock script then ticket, matching issuance; re-read the ticket under
		// lock to see concurrent consumption even on MySQL REPEATABLE READ.
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND short_code = ? AND enabled = ? AND deleted_at IS NULL", locator.ScriptID, shortCode, true).First(&script).Error; err != nil {
			return ErrScriptTokenInvalid
		}
		// Tickets created before the signing requirement cannot start an unsigned script.
		if !scriptAgreementCurrent(tx, script) {
			return ErrScriptAgreementRequired
		}
		var activation entity.ScriptExchangeToken
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND script_id = ? AND token_hash = ? AND purpose = ?", locator.ID, script.ID, ticketHash, "activation").Take(&activation).Error; err != nil {
			return ErrScriptTokenInvalid
		}
		now := time.Now()
		if !now.Before(activation.ExpiresAt) || (lease == nil && activation.UsedAt != nil) {
			return ErrScriptTokenInvalid
		}
		if activation.UsedAt == nil {
			if err := validateIssuedScriptAuthorization(script, activation, now); err != nil {
				return err
			}
			if err := validateScriptLauncherDomainWithDB(tx, script, activation.LaunchAddress); err != nil {
				return err
			}
		}
		if script.AccessTokenID <= 0 {
			return ErrScriptTokenInvalid
		}
		var accessToken entity.AccessToken
		if err := tx.Where("id = ? AND script_id = ? AND user_id = ? AND status = ?", script.AccessTokenID, script.ID, script.UserID, "enabled").First(&accessToken).Error; err != nil {
			return ErrScriptTokenInvalid
		}
		if !AccessTokenQuotaLimitValid(accessToken.TotalQuotaLimit) {
			return ErrScriptTokenInvalid
		}
		var user entity.User
		if err := tx.Where("id = ? AND status = ?", script.UserID, "enabled").First(&user).Error; err != nil {
			return ErrScriptTokenInvalid
		}
		if banned, err := IsBanned(tx, user.ID); err != nil || banned {
			return ErrScriptTokenInvalid
		}
		if script.BillingMode != "" && lease == nil {
			return ErrScriptTokenInvalid
		}
		ttl := ScriptRunSessionTTL
		var zoneHash string
		if lease != nil {
			ttl = lease.ttl
			var err error
			zoneHash, err = scriptSourceZoneHash(tx, lease.clientIP)
			if err != nil {
				return err
			}
			if activation.UsedAt != nil {
				var prior entity.ScriptRunSession
				if err := tx.Where("token_hash = ? AND script_id = ? AND access_token_id = ? AND user_id = ?",
					hashScriptSecret(plainSessionToken), script.ID, accessToken.ID, user.ID).First(&prior).Error; err != nil ||
					!ScriptRunSessionUsableAt(prior, now) || prior.LeaseSlot == nil ||
					subtle.ConstantTimeCompare([]byte(prior.SourceZoneHash), []byte(zoneHash)) != 1 ||
					subtle.ConstantTimeCompare([]byte(prior.IdentityHash), []byte(hashScriptSecret(identity))) != 1 {
					return ErrScriptTokenInvalid
				}
				if err := validateExistingLeaseDomain(tx, script, prior); err != nil {
					return err
				}
				result = scriptRunLeaseGrant(prior, plainSessionToken, shortCode)
				return nil
			}
		}
		if err := countScriptActivationInTx(tx, script, activation, now); err != nil {
			return err
		}
		if lease != nil {
			if err := claimScriptLeaseSlot(tx, script.ID, now); err != nil {
				return err
			}
			if script.RunDurationMinutes > 0 {
				configured := time.Duration(script.RunDurationMinutes) * time.Minute
				if configured < ttl {
					ttl = configured
				}
			}
			switch script.BillingMode {
			case entity.ScriptBillingModeEscrow:
				var priorRuns int64
				if err := tx.Model(&entity.ScriptRunSession{}).Where("script_id = ?", script.ID).Count(&priorRuns).Error; err != nil {
					return err
				}
				if priorRuns > 0 {
					if _, err := PrepareScriptEscrowLaunchInTx(tx, script.ID, user.ID, script.AutoTopUp, fmt.Sprint(activation.ID)); err != nil {
						return err
					}
				}
			case entity.ScriptBillingModeActivation:
				if priorID, err := ResolveScriptActivationEntitlementRunInTx(tx, user.ID, script.ID, activation.ID); err != nil {
					return err
				} else if priorID != 0 {
					return ErrScriptTokenInvalid
				}
			case "":
			default:
				return ErrScriptBillingModeInvalid
			}
		}
		if err := consumeScriptExchangeTokenWithDB(tx, activation.ID, now); err != nil {
			return err
		}
		expiresAt := now.Add(ttl)
		if lease != nil {
			// The native client checks that heartbeat never moves the hard
			// deadline. Match the database's existing local-clock convention
			// and its stored precision before sending the first response.
			// Mixing UTC and local timestamps also breaks SQLite ordering.
			expiresAt = expiresAt.Truncate(time.Second)
		}
		effectiveAuxSN := ""
		if lease != nil && lease.auxDeviceSN != "" {
			effectiveAuxSN = lease.auxDeviceSN
		} else if norm, ok := NormalizeAuxDeviceSN(activation.AuxDeviceSN); ok {
			effectiveAuxSN = norm
		}
		session := entity.ScriptRunSession{
			ScriptID:      script.ID,
			UserID:        user.ID,
			AccessTokenID: accessToken.ID,
			TokenHash:     hashScriptSecret(plainSessionToken),
			IdentityHash:  hashScriptSecret(identity),
			LaunchAddress: activation.LaunchAddress,
			AuxDeviceSN:   effectiveAuxSN,
			ActivatedAt:   now,
			ExpiresAt:     expiresAt,
		}
		if lease != nil {
			session.EndOriginHash = activation.EndOriginHash
			session.LeaseSlot = &session.ScriptID
			session.SourceZoneHash = zoneHash
			session.LastHeartbeatAt = &now
		}
		if err := tx.Create(&session).Error; err != nil {
			return err
		}
		if effectiveAuxSN != "" && tx.Migrator().HasTable(entity.TableNameAuxDeviceUsageLog) {
			_ = RecordAuxDeviceUsageWithDB(tx, effectiveAuxSN, user.ID, script.ID, session.ID, nil, "", "script_activate", now)
		}
		if script.BillingMode == entity.ScriptBillingModeActivation {
			if id, err := ConsumeScriptActivationEntitlementRunInTx(tx, user.ID, script.ID, activation.ID, session.ID); err != nil {
				return err
			} else if id != session.ID {
				return ErrScriptTokenInvalid
			}
		}
		result = ScriptRunSessionGrant{Token: plainSessionToken, ExpiresAt: expiresAt, ScriptID: script.ID, AccessTokenID: accessToken.ID}
		if lease != nil {
			result = scriptRunLeaseGrant(session, plainSessionToken, shortCode)
		}
		return nil
	})
	return result, err
}

// ResolveScriptRunSessionWithDB validates the bearer session and identity and
// returns the bound user and dedicated access-token context for search billing.
func ResolveScriptRunSessionWithDB(db *gorm.DB, authorization, identity string, clientIP ...string) (AccessTokenAuthContext, entity.ScriptRunSession, error) {
	return resolveScriptSession(db, authorization, identity, false, clientIP...)
}

// allowEnded is used exclusively to acknowledge a lost /end response. All
// identity, origin-zone, account, script and key checks remain in force.
func resolveScriptSession(db *gorm.DB, authorization, identity string, allowEnded bool, clientIP ...string) (AccessTokenAuthContext, entity.ScriptRunSession, error) {
	return resolveScriptSessionWithLocation(db, authorization, identity, allowEnded, true, clientIP...)
}

func resolveScriptSessionWithLocation(db *gorm.DB, authorization, identity string, allowEnded, mayLookup bool, clientIP ...string) (AccessTokenAuthContext, entity.ScriptRunSession, error) {
	tokenValue, err := parseBasicToken(authorization)
	if err != nil {
		return AccessTokenAuthContext{}, entity.ScriptRunSession{}, invalidScriptSessionAuth("脚本运行会话令牌不能为空")
	}
	identity = strings.TrimSpace(identity)
	if identity == "" || len(identity) > 256 {
		return AccessTokenAuthContext{}, entity.ScriptRunSession{}, invalidScriptSessionAuth(ErrScriptRunIdentityRequired.Error())
	}
	if db == nil {
		return AccessTokenAuthContext{}, entity.ScriptRunSession{}, invalidScriptSessionAuth("数据库不可用")
	}

	freshDB := db.Session(&gorm.Session{NewDB: true})
	var session entity.ScriptRunSession
	if err := freshDB.Where("token_hash = ?", hashScriptSecret(tokenValue)).First(&session).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return AccessTokenAuthContext{}, entity.ScriptRunSession{}, invalidScriptSessionAuth("脚本运行会话不存在")
		}
		return AccessTokenAuthContext{}, entity.ScriptRunSession{}, err
	}
	now := time.Now()
	ended := allowEnded && session.RevokedAt != nil && session.LeaseSlot == nil && session.SourceZoneHash != "" &&
		session.RevokedReason == entity.ScriptRevokeReasonClientEnded && now.Before(session.ExpiresAt)
	if !ended && !ScriptRunSessionUsableAt(session, now) {
		return AccessTokenAuthContext{}, entity.ScriptRunSession{}, invalidScriptSessionAuth("脚本运行会话已过期或撤销")
	}
	identityHash := hashScriptSecret(identity)
	if subtle.ConstantTimeCompare([]byte(session.IdentityHash), []byte(identityHash)) != 1 {
		return AccessTokenAuthContext{}, entity.ScriptRunSession{}, invalidScriptSessionAuth("脚本身份码不匹配")
	}
	if session.SourceZoneHash != "" && (len(clientIP) != 1 || !validScriptLeaseIdentity(identity)) {
		return AccessTokenAuthContext{}, entity.ScriptRunSession{}, invalidScriptSessionAuth("脚本来源无效")
	}
	var script entity.UserScript
	if err := freshDB.Where("id = ? AND user_id = ? AND access_token_id = ? AND enabled = ? AND deleted_at IS NULL", session.ScriptID, session.UserID, session.AccessTokenID, true).First(&script).Error; err != nil {
		return AccessTokenAuthContext{}, entity.ScriptRunSession{}, invalidScriptSessionAuth("脚本已停用或删除")
	}
	if !scriptAgreementSigned(script) || !allowEnded && !scriptAgreementCurrent(freshDB, script) {
		return AccessTokenAuthContext{}, entity.ScriptRunSession{}, invalidScriptSessionAuth("脚本未签收协议，请重新创建")
	}
	if err := validateExistingLeaseDomain(freshDB, script, session); err != nil {
		return AccessTokenAuthContext{}, entity.ScriptRunSession{}, invalidScriptSessionAuth("脚本域名不可用")
	}
	var accessToken entity.AccessToken
	if err := freshDB.Where("id = ? AND script_id = ? AND user_id = ? AND status = ?", session.AccessTokenID, session.ScriptID, session.UserID, "enabled").First(&accessToken).Error; err != nil {
		return AccessTokenAuthContext{}, entity.ScriptRunSession{}, invalidScriptSessionAuth("脚本访问令牌已停用")
	}
	if !AccessTokenQuotaLimitValid(accessToken.TotalQuotaLimit) {
		return AccessTokenAuthContext{}, entity.ScriptRunSession{}, invalidScriptSessionAuth("脚本访问令牌限额无效")
	}
	var user entity.User
	if err := freshDB.Where("id = ? AND status = ?", session.UserID, "enabled").First(&user).Error; err != nil {
		return AccessTokenAuthContext{}, entity.ScriptRunSession{}, invalidScriptSessionAuth("脚本所属用户已停用")
	}
	if banned, err := IsBanned(freshDB, user.ID); err != nil || banned {
		return AccessTokenAuthContext{}, entity.ScriptRunSession{}, invalidScriptSessionAuth("脚本所属账号已封禁")
	}
	if session.SourceZoneHash != "" {
		zone, err := scriptSourceZoneHash(freshDB, clientIP[0])
		if errors.Is(err, ErrScriptSourceUnavailable) && mayLookup && !ended && warmScriptSourceZoneWithDB(freshDB, clientIP[0]) {
			// A lease may expire or be revoked while the provider is answering.
			return resolveScriptSessionWithLocation(db, authorization, identity, allowEnded, false, clientIP...)
		}
		if err != nil || subtle.ConstantTimeCompare([]byte(session.SourceZoneHash), []byte(zone)) != 1 {
			return AccessTokenAuthContext{}, entity.ScriptRunSession{}, invalidScriptSessionAuth("脚本来源不匹配")
		}
	}
	return AccessTokenAuthContext{User: user, AccessToken: accessToken}, session, nil
}

// ResolveLeasedDiagnosticOwner is read-only. Accept only the active native
// lease (not an account key, a legacy unslotted session or an activation
// ticket). This must never call activation, heartbeat, device registration or billing.
func ResolveLeasedDiagnosticOwner(db *gorm.DB, authorization, identity, ip string) (int32, error) {
	auth, session, err := ResolveScriptRunSessionWithDB(db, authorization, identity, ip)
	if err != nil {
		return 0, err
	}
	if session.LeaseSlot == nil || *session.LeaseSlot != session.ScriptID || session.SourceZoneHash == "" || !validScriptLeaseIdentity(identity) {
		return 0, invalidScriptSessionAuth("诊断回传需要有效的原生运行租约")
	}
	return auth.User.ID, nil
}

// ResolveSearchTokenWithScriptIdentity keeps credential selection uniform across
// the sync, task and AI fallback routes. A supplied identity selects the
// script-session credential explicitly; never fall back to a raw Key.
func ResolveSearchTokenWithScriptIdentity(db *gorm.DB, authorization, identity string, clientIP ...string) (AccessTokenAuthContext, entity.ScriptRunSession, error) {
	if strings.TrimSpace(identity) != "" {
		return ResolveScriptRunSessionWithDB(db, authorization, identity, clientIP...)
	}
	auth, err := ResolveAccessTokenFromBasicAuth(db, authorization)
	return auth, entity.ScriptRunSession{}, err
}

func DownloadScriptVersionByRunSessionWithDB(db *gorm.DB, shortCode, authorization, identity string) (entity.ScriptVersion, error) {
	_, session, err := ResolveScriptRunSessionWithDB(db, authorization, identity)
	if err != nil {
		return entity.ScriptVersion{}, err
	}
	var script entity.UserScript
	if err := db.Session(&gorm.Session{NewDB: true}).Where("id = ? AND short_code = ? AND enabled = ? AND deleted_at IS NULL", session.ScriptID, strings.TrimSpace(shortCode), true).First(&script).Error; err != nil {
		return entity.ScriptVersion{}, ErrScriptTokenInvalid
	}
	return DownloadScriptVersionWithDB(db, script.VersionID)
}

// DownloadScriptVersionByActivationTokenWithDB validates a one-time activation
// ticket without consuming it. The executable must redeem the ticket after it
// starts, once it has generated and can present its identity code.
func DownloadScriptVersionByActivationTokenWithDB(db *gorm.DB, shortCode, activationToken string) (entity.ScriptVersion, error) {
	return downloadScriptVersionByActivationTokenWithDB(db, shortCode, activationToken, false, false)
}

func DownloadScriptVersionByActivationTokenWithTransportDB(db *gorm.DB, shortCode, activationToken string, plainPublicHTTP, htaFormat bool) (entity.ScriptVersion, error) {
	return downloadScriptVersionByActivationTokenWithDB(db, shortCode, activationToken, plainPublicHTTP, htaFormat)
}

func downloadScriptVersionByActivationTokenWithDB(db *gorm.DB, shortCode, activationToken string, plainPublicHTTP, htaFormat bool) (entity.ScriptVersion, error) {
	shortCode = strings.TrimSpace(shortCode)
	activationToken = strings.TrimSpace(activationToken)
	if shortCode == "" || activationToken == "" {
		return entity.ScriptVersion{}, ErrScriptTokenInvalid
	}
	if db == nil {
		return entity.ScriptVersion{}, ErrScriptTokenInvalid
	}
	var activation entity.ScriptExchangeToken
	if err := db.Session(&gorm.Session{NewDB: true}).Where("token_hash = ? AND purpose = ?", hashScriptSecret(activationToken), "activation").First(&activation).Error; err != nil {
		return entity.ScriptVersion{}, ErrScriptTokenInvalid
	}
	if activation.UsedAt != nil || !time.Now().Before(activation.ExpiresAt) {
		return entity.ScriptVersion{}, ErrScriptTokenInvalid
	}
	if plainPublicHTTP && (!htaFormat || !activation.HTAHTTP || !AllowHTAHTTPWithDB(db)) {
		return entity.ScriptVersion{}, ErrScriptLauncherHTTPSRequired
	}
	var script entity.UserScript
	if err := db.Session(&gorm.Session{NewDB: true}).Where("id = ? AND short_code = ? AND enabled = ? AND deleted_at IS NULL", activation.ScriptID, shortCode, true).First(&script).Error; err != nil {
		return entity.ScriptVersion{}, ErrScriptTokenInvalid
	}
	if err := validateScriptLaunchActorWithDB(db, script, activation.LaunchAddress); err != nil {
		return entity.ScriptVersion{}, err
	}
	if err := validateIssuedScriptAuthorization(script, activation, time.Now()); err != nil {
		return entity.ScriptVersion{}, err
	}
	versionID := activation.VersionID
	if versionID <= 0 {
		versionID = script.VersionID
	}
	return DownloadScriptVersionWithDB(db, versionID)
}

func invalidScriptSessionAuth(reason string) error {
	return fmt.Errorf("%w: %s", ErrInvalidAccessTokenAuthorization, reason)
}
