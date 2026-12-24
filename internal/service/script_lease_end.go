package service

import (
	"crypto/subtle"
	"net/url"
	"strings"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

func scriptEndOriginHash(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.User != nil || u.Host == "" {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "https" && !(scheme == "http" && IsPrivateScriptHost(u.Host)) {
		return ""
	}
	host := normalizeScriptLauncherHost(u.Host)
	if host == "" {
		return ""
	}
	return hashScriptSecret("end-origin:" + scheme + "://" + host)
}

// EndScriptRunSessionWithDB never retires a slot by script ID alone. The
// authenticated row's immutable ID fences both a late /end and a late
// heartbeat from changing a replacement lease. Tickets and funding are
// unaffected. An old lease without a pinned origin must time out normally.
func EndScriptRunSessionWithDB(db *gorm.DB, shortCode, authorization, identity, clientIP, authority string, requestSchemes ...string) error {
	scheme, token, ok := strings.Cut(authorization, " ")
	host := normalizeScriptLauncherHost(authority)
	if !ok || !strings.EqualFold(scheme, "Bearer") || !strings.HasPrefix(token, "sr_") ||
		strings.ContainsAny(token, " \t\r\n") || !validScriptLeaseIdentity(identity) || host == "" {
		return ErrScriptTokenInvalid
	}
	requestScheme := "https"
	if len(requestSchemes) > 0 {
		requestScheme = strings.ToLower(strings.TrimSpace(requestSchemes[0]))
	}
	if requestScheme != "https" && !(requestScheme == "http" && IsPrivateScriptHost(host)) {
		return ErrScriptTokenInvalid
	}
	_, session, err := resolveScriptSession(db, authorization, identity, true, clientIP)
	if err != nil {
		return err
	}
	if session.LastHeartbeatAt == nil || session.SourceZoneHash == "" ||
		subtle.ConstantTimeCompare([]byte(session.EndOriginHash), []byte(hashScriptSecret("end-origin:"+requestScheme+"://"+host))) != 1 {
		return ErrScriptTokenInvalid
	}
	var count int64
	if err := db.Model(&entity.UserScript{}).Where("id = ? AND short_code = ? AND enabled = ? AND deleted_at IS NULL", session.ScriptID, shortCode, true).Count(&count).Error; err != nil {
		return err
	}
	if count != 1 {
		return ErrScriptTokenInvalid
	}
	// resolveScriptSession admitted only a prior client end.
	if session.RevokedAt != nil {
		return nil
	}
	now := time.Now()
	change := db.Model(&entity.ScriptRunSession{}).Where(
		"id = ? AND lease_slot = ? AND revoked_at IS NULL AND expires_at > ? AND last_heartbeat_at > ?",
		session.ID, session.ScriptID, now, now.Add(-ScriptHeartbeatTimeout),
	).Updates(map[string]any{"lease_slot": nil, "revoked_at": now, "revoked_reason": entity.ScriptRevokeReasonClientEnded})
	if change.Error != nil {
		return change.Error
	}
	if change.RowsAffected == 1 {
		return nil
	}
	// Concurrent legitimate ends may cross after authentication. Only the
	// very same row, still within the original validity period, counts.
	err = db.Model(&entity.ScriptRunSession{}).Where(
		"id = ? AND lease_slot IS NULL AND revoked_at IS NOT NULL AND revoked_reason = ? AND expires_at > ?",
		session.ID, entity.ScriptRevokeReasonClientEnded, time.Now()).Count(&count).Error
	if err != nil {
		return err
	}
	if count != 1 {
		return ErrScriptTokenInvalid
	}
	return nil
}
