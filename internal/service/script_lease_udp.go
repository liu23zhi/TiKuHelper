package service

import (
	"context"
	"crypto/subtle"
	"errors"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"gorm.io/gorm"
)

const (
	scriptLeaseEndUDPMagic         = "CXEND1"
	scriptLeaseEndUDPTimeLayout    = "20060102T150405Z"
	scriptLeaseEndUDPMaxPacketSize = 512
	scriptLeaseEndUDPClockSkew     = 2 * time.Minute
	scriptLeaseEndUDPRateWindow    = 10 * time.Second
	scriptLeaseEndUDPRateLimit     = 24
	scriptLeaseEndUDPRateMaxPeers  = 4096
)

var activeScriptLeaseEndUDPPort atomic.Int32

// ScriptLeaseEndUDPPort returns the advertised UDP fast-release port when the
// UDP lease-end listener is active, or 0 when disabled.
func ScriptLeaseEndUDPPort() int {
	port := int(activeScriptLeaseEndUDPPort.Load())
	if port < 1 || port > 65535 {
		return 0
	}
	return port
}

// ScriptLeaseEndUDPPacket carries a zero-plaintext-secret release beacon sent
// by the native EXE immediately before exit or crash. Raw session tokens and
// raw identities never traverse UDP.
type ScriptLeaseEndUDPPacket struct {
	ShortCode string
	Timestamp string
	TokenHash string
	ProofHex  string
}

func scriptLeaseEndUDPProof(shortCode, timestamp, tokenHash, identityHash string) string {
	return hashScriptSecret("tikuhelper/udp-end/v1:" + shortCode + ":" + timestamp + ":" + tokenHash + ":" + identityHash)
}

// BuildScriptLeaseEndUDPPacket builds a canonical authenticated CXEND1 datagram
// from the client's raw session token and identity without placing either
// secret in the wire payload.
func BuildScriptLeaseEndUDPPacket(shortCode, token, identity string, now time.Time) string {
	shortCode = strings.TrimSpace(shortCode)
	ts := now.UTC().Format(scriptLeaseEndUDPTimeLayout)
	tokenHash := hashScriptSecret(token)
	identityHash := hashScriptSecret(identity)
	proof := scriptLeaseEndUDPProof(shortCode, ts, tokenHash, identityHash)
	return scriptLeaseEndUDPMagic + " " + shortCode + " " + ts + " " + tokenHash + " " + proof
}

func validScriptShortCodeASCII(code string) bool {
	if len(code) < 1 || len(code) > 16 {
		return false
	}
	for i := 0; i < len(code); i++ {
		c := code[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return false
		}
	}
	return true
}

// ParseScriptLeaseEndUDPPacket parses and validates the syntax and timestamp
// window of a CXEND1 datagram before any DB lookup.
func ParseScriptLeaseEndUDPPacket(raw []byte, now time.Time) (ScriptLeaseEndUDPPacket, error) {
	if len(raw) == 0 || len(raw) > scriptLeaseEndUDPMaxPacketSize {
		return ScriptLeaseEndUDPPacket{}, ErrScriptTokenInvalid
	}
	text := strings.TrimRight(string(raw), "\r\n")
	parts := strings.Split(text, " ")
	if len(parts) != 5 || parts[0] != scriptLeaseEndUDPMagic {
		return ScriptLeaseEndUDPPacket{}, ErrScriptTokenInvalid
	}
	shortCode, tsStr, tokenHash, proofHex := parts[1], parts[2], parts[3], parts[4]
	if !validScriptShortCodeASCII(shortCode) || len(tsStr) != len(scriptLeaseEndUDPTimeLayout) ||
		!validScriptLeaseIdentity(tokenHash) || !validScriptLeaseIdentity(proofHex) {
		return ScriptLeaseEndUDPPacket{}, ErrScriptTokenInvalid
	}
	ts, err := time.Parse(scriptLeaseEndUDPTimeLayout, tsStr)
	if err != nil {
		return ScriptLeaseEndUDPPacket{}, ErrScriptTokenInvalid
	}
	delta := now.UTC().Sub(ts)
	if delta < -scriptLeaseEndUDPClockSkew || delta > scriptLeaseEndUDPClockSkew {
		return ScriptLeaseEndUDPPacket{}, ErrScriptTokenInvalid
	}
	return ScriptLeaseEndUDPPacket{
		ShortCode: shortCode,
		Timestamp: tsStr,
		TokenHash: tokenHash,
		ProofHex:  proofHex,
	}, nil
}

// EndScriptRunSessionByUDPProofWithDB verifies an authenticated CXEND1 beacon
// and releases only that exact leased session row. It never affects replacement
// leases, billing, or entitlements, and sends no UDP response (0x amplification).
func EndScriptRunSessionByUDPProofWithDB(db *gorm.DB, packet ScriptLeaseEndUDPPacket, remoteIP string, now time.Time) error {
	if db == nil {
		return ErrScriptTokenInvalid
	}
	if !validScriptShortCodeASCII(packet.ShortCode) || !validScriptLeaseIdentity(packet.TokenHash) || !validScriptLeaseIdentity(packet.ProofHex) {
		return ErrScriptTokenInvalid
	}
	ts, err := time.Parse(scriptLeaseEndUDPTimeLayout, packet.Timestamp)
	if err != nil {
		return ErrScriptTokenInvalid
	}
	delta := now.UTC().Sub(ts)
	if delta < -scriptLeaseEndUDPClockSkew || delta > scriptLeaseEndUDPClockSkew {
		return ErrScriptTokenInvalid
	}
	fresh := db.Session(&gorm.Session{NewDB: true})
	var session entity.ScriptRunSession
	if err := fresh.Where("token_hash = ?", packet.TokenHash).First(&session).Error; err != nil {
		return ErrScriptTokenInvalid
	}
	if session.SourceZoneHash == "" || session.LastHeartbeatAt == nil || !now.Before(session.ExpiresAt) {
		return ErrScriptTokenInvalid
	}
	expected := scriptLeaseEndUDPProof(packet.ShortCode, packet.Timestamp, session.TokenHash, session.IdentityHash)
	if subtle.ConstantTimeCompare([]byte(expected), []byte(packet.ProofHex)) != 1 {
		return ErrScriptTokenInvalid
	}
	var count int64
	if err := fresh.Model(&entity.UserScript{}).
		Where("id = ? AND short_code = ? AND enabled = ? AND deleted_at IS NULL", session.ScriptID, packet.ShortCode, true).
		Count(&count).Error; err != nil {
		return err
	}
	if count != 1 {
		return ErrScriptTokenInvalid
	}
	zone, zoneErr := scriptSourceZoneHash(fresh, remoteIP)
	if errors.Is(zoneErr, ErrScriptSourceUnavailable) && warmScriptSourceZoneWithDB(fresh, remoteIP) {
		zone, zoneErr = scriptSourceZoneHash(fresh, remoteIP)
	}
	if zoneErr != nil || subtle.ConstantTimeCompare([]byte(session.SourceZoneHash), []byte(zone)) != 1 {
		return ErrScriptTokenInvalid
	}
	if session.RevokedAt != nil {
		if session.LeaseSlot == nil && session.RevokedReason == entity.ScriptRevokeReasonClientEnded {
			return nil
		}
		return ErrScriptTokenInvalid
	}
	if !ScriptRunSessionUsableAt(session, now) {
		return ErrScriptTokenInvalid
	}
	change := fresh.Model(&entity.ScriptRunSession{}).Where(
		"id = ? AND lease_slot = ? AND revoked_at IS NULL AND expires_at > ? AND last_heartbeat_at > ?",
		session.ID, session.ScriptID, now, now.Add(-ScriptHeartbeatTimeout),
	).Updates(map[string]any{
		"lease_slot":     nil,
		"revoked_at":     now,
		"revoked_reason": entity.ScriptRevokeReasonClientEnded,
	})
	if change.Error != nil {
		return change.Error
	}
	if change.RowsAffected == 1 {
		return nil
	}
	err = fresh.Model(&entity.ScriptRunSession{}).Where(
		"id = ? AND lease_slot IS NULL AND revoked_at IS NOT NULL AND revoked_reason = ? AND expires_at > ?",
		session.ID, entity.ScriptRevokeReasonClientEnded, now).Count(&count).Error
	if err != nil {
		return err
	}
	if count != 1 {
		return ErrScriptTokenInvalid
	}
	return nil
}

type udpLeaseRateBucket struct {
	windowStart time.Time
	count       int
}

type udpLeaseRateLimiter struct {
	mu      sync.Mutex
	buckets map[string]udpLeaseRateBucket
}

func newUDPLeaseRateLimiter() *udpLeaseRateLimiter {
	return &udpLeaseRateLimiter{buckets: make(map[string]udpLeaseRateBucket)}
}

func (l *udpLeaseRateLimiter) Allow(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.buckets) >= scriptLeaseEndUDPRateMaxPeers {
		for k, b := range l.buckets {
			if now.Sub(b.windowStart) >= scriptLeaseEndUDPRateWindow {
				delete(l.buckets, k)
			}
		}
		if len(l.buckets) >= scriptLeaseEndUDPRateMaxPeers {
			clear(l.buckets)
		}
	}
	b := l.buckets[ip]
	if b.windowStart.IsZero() || now.Sub(b.windowStart) >= scriptLeaseEndUDPRateWindow {
		l.buckets[ip] = udpLeaseRateBucket{windowStart: now, count: 1}
		return true
	}
	if b.count >= scriptLeaseEndUDPRateLimit {
		return false
	}
	b.count++
	l.buckets[ip] = b
	return true
}

// StartScriptLeaseEndUDPListener binds a lightweight UDP listener that accepts
// authenticated CXEND1 fast-release beacons so native EXEs can release their
// exclusive slot immediately on exit or crash without waiting on TCP/TLS.
// advertisedPort < 0 defaults to the actual bound UDP port; 0 disables advertising.
func StartScriptLeaseEndUDPListener(ctx context.Context, db *gorm.DB, listenAddr string, advertisedPort int) (<-chan struct{}, int, error) {
	conn, err := net.ListenPacket("udp", listenAddr)
	if err != nil {
		return nil, 0, err
	}
	boundPort := 0
	if udpAddr, ok := conn.LocalAddr().(*net.UDPAddr); ok {
		boundPort = udpAddr.Port
	}
	portToAdvertise := advertisedPort
	if portToAdvertise < 0 {
		portToAdvertise = boundPort
	}
	if portToAdvertise > 65535 {
		_ = conn.Close()
		return nil, 0, errors.New("invalid advertised UDP port")
	}
	if portToAdvertise > 0 {
		activeScriptLeaseEndUDPPort.Store(int32(portToAdvertise))
	}
	done := make(chan struct{})
	limiter := newUDPLeaseRateLimiter()
	go func() {
		<-ctx.Done()
		_ = conn.Close()
	}()
	go func() {
		defer close(done)
		defer func() {
			if portToAdvertise > 0 {
				activeScriptLeaseEndUDPPort.CompareAndSwap(int32(portToAdvertise), 0)
			}
			_ = conn.Close()
		}()
		buf := make([]byte, scriptLeaseEndUDPMaxPacketSize+64)
		for {
			n, addr, readErr := conn.ReadFrom(buf)
			if readErr != nil {
				if ctx.Err() != nil || errors.Is(readErr, net.ErrClosed) {
					return
				}
				continue
			}
			if n <= 0 || n > scriptLeaseEndUDPMaxPacketSize {
				continue
			}
			udpPeer, ok := addr.(*net.UDPAddr)
			if !ok || udpPeer.IP == nil {
				continue
			}
			remoteIP := udpPeer.IP.String()
			now := time.Now()
			if !limiter.Allow(remoteIP, now) {
				continue
			}
			packet, parseErr := ParseScriptLeaseEndUDPPacket(buf[:n], now)
			if parseErr != nil {
				continue
			}
			if endErr := EndScriptRunSessionByUDPProofWithDB(db, packet, remoteIP, now); endErr == nil {
				logger.SysLog("UDP 快速释放脚本运行租约成功 shortCode=" + packet.ShortCode)
			}
		}
	}()
	return done, portToAdvertise, nil
}
