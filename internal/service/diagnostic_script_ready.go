package service

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net/netip"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ScriptReadyGrant contains just the facts needed to record one readiness
// event. The session credentials and the script identity never enter the log.
type ScriptReadyGrant struct {
	Owner                        int32
	ScriptID                     int32
	SessionID                    int64
	ContentHash                  string
	ActivatedAt                  time.Time
	Device, Launch, Batch, Event string
	AuxDeviceSN                  string
	DebugMode                    bool
}

// The per-session token hash is high entropy. Separate domains produce
// stable retries without a persistent device identifier across script runs.
func scriptReadyID(sessionKey, purpose string) string {
	mac := hmac.New(sha256.New, []byte(sessionKey))
	mac.Write([]byte("tikuhelper/script-ready/v1\x00" + purpose))
	var id uuid.UUID
	copy(id[:], mac.Sum(nil))
	id[6] = (id[6] & 0x0f) | 0x40
	id[8] = (id[8] & 0x3f) | 0x80
	return id.String()
}

// ScriptClientEndedLogGrace allows an exiting native client to release its
// exclusive lease slot FIRST (so a quick restart is never blocked even on weak
// networks) and then finish sealing its final diagnostic log within 60 seconds.
const ScriptClientEndedLogGrace = 60 * time.Second

// WithScriptReadyConsent authorizes only the leased session's own startup
// signal. Never renew a lease, grant a device, or create a consent here.
// The callback receives the authorization transaction and must use that handle
// for derived writes: production SQLite has a single connection, so writing
// through the original store handle here would wait for itself until timeout.
func (s AgreementStore) WithScriptReadyConsent(authorization, identity, ip, authority string, use func(ScriptReadyGrant, *gorm.DB) error) error {
	return s.withScriptReadyConsent(authorization, identity, ip, authority, false, use)
}

// WithScriptReadyConsentAllowClientEnded extends WithScriptReadyConsent with a
// bounded 60-second grace window solely for sessions that explicitly ended via
// client_ended (never admin_revoked, remote_destruct, heartbeat_timeout, or
// hard expiry), used only for read-only policy checks and final log sealing.
func (s AgreementStore) WithScriptReadyConsentAllowClientEnded(authorization, identity, ip, authority string, use func(ScriptReadyGrant, *gorm.DB) error) error {
	return s.withScriptReadyConsent(authorization, identity, ip, authority, true, use)
}

func (s AgreementStore) withScriptReadyConsent(authorization, identity, ip, authority string, allowClientEndedGrace bool, use func(ScriptReadyGrant, *gorm.DB) error) error {
	scheme, token, ok := strings.Cut(authorization, " ")
	addr, err := netip.ParseAddr(ip)
	host := normalizeScriptLauncherHost(authority)
	if !ok || !strings.EqualFold(scheme, "Bearer") || !strings.HasPrefix(token, "sr_") ||
		len(token) != 46 || !validScriptLeaseIdentity(identity) || err != nil || addr.Zone() != "" || host == "" {
		return ErrAgreementProof
	}
	if raw, err := base64.RawURLEncoding.Strict().DecodeString(token[3:]); err != nil || len(raw) != sha256.Size {
		return ErrAgreementProof
	}
	var locator entity.ScriptRunSession
	if err := s.DB.Select("id", "script_id").Where("token_hash = ?", hashScriptSecret(token)).Take(&locator).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrAgreementProof
		}
		return err
	}
	err = s.DB.Transaction(func(tx *gorm.DB) error {
		// Lock the script before the lease as in activation. Acquire all locks
		// before the first consistent read on repeatable-read databases.
		lock := clause.Locking{Strength: "SHARE"}
		var script entity.UserScript
		if err := tx.Clauses(lock).Select("id", "user_id", "access_token_id", "agreement_release_id", "parameters").
			Where("id = ? AND enabled = ? AND deleted_at IS NULL", locator.ScriptID, true).Take(&script).Error; err != nil {
			return err
		}
		if !scriptAgreementSigned(script) {
			return ErrDiagnosticConsent
		}
		if err := tx.Clauses(lock).Select("id").First(&entity.User{}, script.UserID).Error; err != nil {
			return err
		}
		if err := tx.Clauses(lock).Select("id").First(&entity.AccessToken{}, script.AccessTokenID).Error; err != nil {
			return err
		}
		if err := tx.Clauses(lock).Select("id").First(&entity.ScriptRunSession{}, locator.ID).Error; err != nil {
			return err
		}
		head, err := agreementDecisionHead(tx, ClientKindExamClient)
		if err != nil {
			return err
		}
		if head.ReleaseID != *script.AgreementReleaseID {
			return ErrDiagnosticConsent
		}
		release, err := agreementDecisionRelease(tx, head)
		if err != nil {
			return err
		}
		digest := AgreementContentHash(release.Body)
		if release.Summary != approvedDiagnosticAgreementSummary || !isAutomaticWindowsAgreement(release.Version, digest) {
			return ErrDiagnosticConsent
		}
		auth, session, err := resolveScriptSession(tx, authorization, identity, allowClientEndedGrace, ip)
		if err != nil {
			return err
		}
		expectedEnd := hashScriptSecret("end-origin:https://" + host)
		if expectedEnd != session.EndOriginHash && IsPrivateScriptHost(host) {
			expectedEnd = hashScriptSecret("end-origin:http://" + host)
		}
		now := time.Now()
		activeLease := session.LeaseSlot != nil && *session.LeaseSlot == script.ID && ScriptRunSessionUsableAt(session, now)
		endedWithinGrace := allowClientEndedGrace && session.LeaseSlot == nil && session.RevokedAt != nil &&
			session.RevokedReason == entity.ScriptRevokeReasonClientEnded && now.Before(session.ExpiresAt) &&
			now.Sub(*session.RevokedAt) >= 0 && now.Sub(*session.RevokedAt) <= ScriptClientEndedLogGrace
		if session.ID != locator.ID || session.ScriptID != script.ID || session.UserID != script.UserID ||
			session.AccessTokenID != script.AccessTokenID || session.SourceZoneHash == "" ||
			subtle.ConstantTimeCompare([]byte(session.EndOriginHash), []byte(expectedEnd)) != 1 ||
			session.ActivatedAt.IsZero() || (!activeLease && !endedWithinGrace) {
			return ErrAgreementProof
		}
		return use(ScriptReadyGrant{
			Owner: auth.User.ID, ScriptID: script.ID, SessionID: session.ID,
			ContentHash: digest, ActivatedAt: session.ActivatedAt,
			Device: scriptReadyID(session.TokenHash, "device"), Launch: scriptReadyID(session.TokenHash, "launch"),
			Batch: scriptReadyID(session.TokenHash, "batch"), Event: scriptReadyID(session.TokenHash, "event"),
			AuxDeviceSN: session.AuxDeviceSN,
			DebugMode:   ScriptParametersDebugMode(script.Parameters),
		}, tx)
	})
	if errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, ErrInvalidAccessTokenAuthorization) {
		return ErrAgreementProof
	}
	return err
}
