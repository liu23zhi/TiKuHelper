package service

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

func newScriptLeaseFixture(t *testing.T) (*gorm.DB, ScriptListItem) {
	t.Helper()
	db := newScriptTestDB(t)
	return db, seedLeaseScript(t, db)
}

func seedLeaseScript(t *testing.T, db *gorm.DB) ScriptListItem {
	t.Helper()
	owner := entity.User{Username: "lease-owner", Role: "user", Balance: 200}
	admin := entity.User{Username: "lease-admin", Role: "admin"}
	bindSyntheticScriptOwner(&owner)
	for _, user := range []*entity.User{&owner, &admin} {
		if err := db.Create(user).Error; err != nil {
			t.Fatal(err)
		}
	}
	version, err := UploadScriptVersionWithDB(db, admin, "native-lease", "fixture.exe", []byte("MZsynthetic"))
	if err != nil {
		t.Fatal(err)
	}
	item, err := createSignedScriptFixture(t, db, owner, CreateUserScriptInput{Name: "lease", VersionID: version.ID, BaseDomain: "lease.example"})
	if err != nil {
		t.Fatal(err)
	}
	return item
}

func TestScriptLeaseConcurrentActivationKeepsSingleSlot(t *testing.T) {
	db, item := newScriptLeaseFixture(t)
	for i := 0; i < 6; i++ {
		insertLeaseTicket(t, db, item, fmt.Sprintf("synthetic-contender-%d", i))
	}
	start := make(chan struct{})
	results := make(chan error, 6)
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode,
				fmt.Sprintf("synthetic-contender-%d", i), fmt.Sprintf("%064x", i+1), "127.0.0.1", 0)
			results <- err
		}(i)
	}
	close(start)
	wg.Wait()
	close(results)
	var successes int
	for err := range results {
		if err == nil {
			successes++
		}
	}
	var leases, consumed int64
	if err := db.Model(&entity.ScriptRunSession{}).Where("lease_slot = ?", item.ID).Count(&leases).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&entity.ScriptExchangeToken{}).Where("script_id = ? AND used_at IS NOT NULL", item.ID).Count(&consumed).Error; err != nil {
		t.Fatal(err)
	}
	if successes != 1 || leases != 1 || consumed != 1 {
		t.Fatalf("expected one committed lease and one consumed ticket: %d/%d/%d", successes, leases, consumed)
	}
}

func insertLeaseTicket(t *testing.T, db *gorm.DB, item ScriptListItem, ticket string) {
	t.Helper()
	if err := db.Create(&entity.ScriptExchangeToken{ScriptID: item.ID, VersionID: item.VersionID,
		Purpose: "activation", TokenHash: hashScriptSecret(ticket), ExpiresAt: time.Now().Add(time.Minute)}).Error; err != nil {
		t.Fatal(err)
	}
}

func TestScriptLeaseSingleOwnerHeartbeatAndReplay(t *testing.T) {
	db, item := newScriptLeaseFixture(t)
	a, b := strings.Repeat("12", 32), strings.Repeat("34", 32)
	const ip = "127.0.0.1"
	insertLeaseTicket(t, db, item, "synthetic-a")
	insertLeaseTicket(t, db, item, "synthetic-b")
	if _, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, "synthetic-a", "old-runtime-id", ip, 0); !errors.Is(err, ErrScriptRunIdentityRequired) {
		t.Fatalf("legacy identity gate: %v", err)
	}
	if _, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, "synthetic-a", a, ip, 151); !errors.Is(err, ErrScriptDurationInvalid) {
		t.Fatalf("duration gate: %v", err)
	}
	start := time.Now()
	first, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, "synthetic-a", a, ip, 120)
	if err != nil || first.HeartbeatURL != fmt.Sprintf("/api/script-command/%s/heartbeat", item.ShortCode) ||
		first.ExpiresAt.Before(start.Add(119*time.Minute)) || first.ExpiresAt.After(start.Add(121*time.Minute)) {
		t.Fatalf("activation did not issue a bounded lease: %v", err)
	}
	replay, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, "synthetic-a", a, ip, 0)
	if err != nil || replay.Token != first.Token || !replay.ExpiresAt.Equal(first.ExpiresAt) {
		t.Fatalf("lost-response retry did not retrieve the same lease: %v", err)
	}
	if _, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, "synthetic-a", b, ip, 0); !errors.Is(err, ErrScriptTokenInvalid) {
		t.Fatalf("same ticket with different proof must fail: %v", err)
	}
	if _, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, "synthetic-b", b, ip, 0); !errors.Is(err, ErrScriptDeviceBusy) {
		t.Fatalf("active lease must block a second device: %v", err)
	}
	auth := "Bearer " + first.Token
	if _, _, err := ResolveScriptRunSessionWithDB(db, auth, a, "127.0.0.2"); !errors.Is(err, ErrInvalidAccessTokenAuthorization) {
		t.Fatalf("changed local source must fail: %v", err)
	}
	if _, _, err := ResolveScriptRunSessionWithDB(db, auth, a); !errors.Is(err, ErrInvalidAccessTokenAuthorization) {
		t.Fatalf("missing source must fail: %v", err)
	}
	if _, err := HeartbeatScriptRunSessionWithDB(db, "different-script", auth, a, ip); !errors.Is(err, ErrScriptTokenInvalid) {
		t.Fatalf("heartbeat scoped to wrong script: %v", err)
	}
	state, err := HeartbeatScriptRunSessionWithDB(db, item.ShortCode, auth, a, ip)
	if err != nil || !state.ExpiresAt.Equal(first.ExpiresAt) {
		t.Fatalf("heartbeat failed or extended hard expiry: %v", err)
	}
	if err := db.Model(&entity.ScriptRunSession{}).Where("script_id = ?", item.ID).
		Update("last_heartbeat_at", time.Now().Add(-ScriptHeartbeatTimeout)).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := HeartbeatScriptRunSessionWithDB(db, item.ShortCode, auth, a, ip); !errors.Is(err, ErrInvalidAccessTokenAuthorization) {
		t.Fatalf("stale heartbeat cannot revive lease: %v", err)
	}
	second, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, "synthetic-b", b, ip, 0)
	if err != nil || second.Token == first.Token {
		t.Fatalf("unused ticket did not acquire retired slot: %v", err)
	}
	var live, revoked int64
	if err := db.Model(&entity.ScriptRunSession{}).Where("lease_slot = ?", item.ID).Count(&live).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&entity.ScriptRunSession{}).Where("script_id = ? AND revoked_at IS NOT NULL AND lease_slot IS NULL", item.ID).Count(&revoked).Error; err != nil {
		t.Fatal(err)
	}
	if live != 1 || revoked != 1 {
		t.Fatalf("expected exactly one active lease and one retained revoked record: %d/%d", live, revoked)
	}
}

func TestScriptLeaseSourceIsServerCacheOnly(t *testing.T) {
	db, item := newScriptLeaseFixture(t)
	if err := db.AutoMigrate(&entity.LocationCache{}); err != nil {
		t.Fatal(err)
	}
	identity := strings.Repeat("12", 32)
	insertLeaseTicket(t, db, item, "synthetic-geo")
	if _, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, "synthetic-geo", identity, "203.0.113.1", 0); !errors.Is(err, ErrScriptSourceUnavailable) {
		t.Fatalf("unknown location was admitted: %v", err)
	}
	for ip, region := range map[string]string{"203.0.113.1": "Fixture East", "203.0.113.2": "Fixture East", "203.0.113.3": "Fixture West"} {
		row := entity.LocationCache{Kind: entity.LocationKindIP, LookupKey: ip, Address: region,
			RawJSON: fmt.Sprintf(`{"ip":%q,"region":%q}`, ip, region), FetchedAt: time.Now()}
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	grant, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, "synthetic-geo", identity, "203.0.113.1", 0)
	if err != nil {
		t.Fatalf("cached server geolocation should admit: %v", err)
	}
	if _, _, err := ResolveScriptRunSessionWithDB(db, grant.Token, identity, "203.0.113.2"); err != nil {
		t.Fatalf("same validated region should be compatible: %v", err)
	}
	if _, _, err := ResolveScriptRunSessionWithDB(db, grant.Token, identity, "203.0.113.3"); !errors.Is(err, ErrInvalidAccessTokenAuthorization) {
		t.Fatalf("different region must not be admitted: %v", err)
	}
}

func TestScriptLeaseSourceFallsBackToIPSegmentCache(t *testing.T) {
	db, item := newScriptLeaseFixture(t)
	if err := db.AutoMigrate(&entity.LocationCache{}, &entity.IPSegment{}); err != nil {
		t.Fatal(err)
	}
	begin, ok1 := ipv4ToUint32("198.51.100.0")
	end, ok2 := ipv4ToUint32("198.51.100.255")
	if !ok1 || !ok2 {
		t.Fatal("failed to convert test CIDR bounds")
	}
	seg := entity.IPSegment{
		BeginIP:   begin,
		EndIP:     end,
		BeginText: "198.51.100.0",
		EndText:   "198.51.100.255",
		SampleIP:  "198.51.100.1",
		Region:    "中国 广东 东莞",
		Source:    "",
		FetchedAt: time.Now(),
	}
	if err := db.Create(&seg).Error; err != nil {
		t.Fatal(err)
	}
	identity := strings.Repeat("34", 32)
	insertLeaseTicket(t, db, item, "segment-ticket")
	grant, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, "segment-ticket", identity, "198.51.100.42", 0)
	if err != nil {
		t.Fatalf("expected IP covered by ip_segments to activate without exact cache row: %v", err)
	}
	if _, _, err := ResolveScriptRunSessionWithDB(db, grant.Token, identity, "198.51.100.99"); err != nil {
		t.Fatalf("expected sibling IP in same segment to match session region: %v", err)
	}
}

func TestScriptLeaseSourceWarmsLocationCacheForValidTicketAndSession(t *testing.T) {
	db, item := newScriptLeaseFixture(t)
	if err := db.AutoMigrate(&entity.LocationCache{}, &entity.IPSegment{}, &entity.SystemSetting{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&entity.SystemSetting{Key: UAPIAPIKeySettingKey, Value: "test-uapi-key"}).Error; err != nil {
		t.Fatal(err)
	}

	var upstreamCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamCalls.Add(1)
		ip := r.URL.Query().Get("ip")
		w.Header().Set("Content-Type", "application/json")
		switch ip {
		case "203.0.113.10":
			_, _ = w.Write([]byte(`{"ip":"203.0.113.10","beginip":"203.0.113.0","endip":"203.0.113.63","region":"中国 广东 中山","llc":"移动","isp":"China Mobile"}`))
		case "2001:db8:abcd::1":
			_, _ = w.Write([]byte(`{"ip":"2001:db8:abcd::1","region":"中国 广东 中山","llc":"移动","isp":"China Mobile"}`))
		case "198.51.100.77":
			_, _ = w.Write([]byte(`{"ip":"198.51.100.77","beginip":"198.51.100.0","endip":"198.51.100.255","region":"中国 浙江 杭州","llc":"电信","isp":"Chinanet"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	prevURL := locationIPInfoURL
	locationIPInfoURL = server.URL
	t.Cleanup(func() { locationIPInfoURL = prevURL })

	identity := strings.Repeat("56", 32)
	// Invalid ticket must never trigger upstream geolocation lookups.
	if _, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, "bogus-ticket", identity, "203.0.113.10", 0); !errors.Is(err, ErrScriptTokenInvalid) {
		t.Fatalf("expected invalid ticket error, got %v", err)
	}
	if upstreamCalls.Load() != 0 {
		t.Fatalf("invalid ticket triggered %d upstream calls, want 0", upstreamCalls.Load())
	}

	insertLeaseTicket(t, db, item, "warm-ticket")
	if err := PreflightLeasedScriptRunSessionWithDB(db, item.ShortCode, "warm-ticket", "invalid", "203.0.113.10", 0); !errors.Is(err, ErrScriptRunIdentityRequired) {
		t.Fatalf("invalid identity: %v", err)
	}
	if err := PreflightLeasedScriptRunSessionWithDB(db, item.ShortCode, "warm-ticket", identity, "203.0.113.10", 151); !errors.Is(err, ErrScriptDurationInvalid) {
		t.Fatalf("invalid duration: %v", err)
	}
	if upstreamCalls.Load() != 0 {
		t.Fatal("invalid preflight parameters must not consume location credits")
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		_, err := ActivateLeasedScriptRunSessionWithDB(tx, item.ShortCode, "warm-ticket", identity, "203.0.113.10", 0)
		return err
	}); !errors.Is(err, ErrScriptSourceUnavailable) || upstreamCalls.Load() != 0 {
		t.Fatalf("transactional activation must use local sources only: %v, calls=%d", err, upstreamCalls.Load())
	}
	// Preflight warms outside the rolled-back transaction so cache persists for actual activation.
	if err := PreflightLeasedScriptRunSessionWithDB(db, item.ShortCode, "warm-ticket", identity, "203.0.113.10", 0); err != nil {
		t.Fatalf("preflight with valid ticket should warm location cache and succeed: %v", err)
	}
	if upstreamCalls.Load() != 1 {
		t.Fatalf("expected exactly 1 upstream lookup during preflight, got %d", upstreamCalls.Load())
	}
	grant, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, "warm-ticket", identity, "203.0.113.10", 0)
	if err != nil {
		t.Fatalf("activation after preflight warm failed: %v", err)
	}
	if upstreamCalls.Load() != 1 {
		t.Fatalf("activation should reuse warmed cache without extra upstream calls, got %d", upstreamCalls.Load())
	}
	if _, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, "warm-ticket", strings.Repeat("aa", 32), "2001:db8:abcd::1", 0); err == nil || upstreamCalls.Load() != 1 {
		t.Fatalf("a consumed ticket with a different identity must not trigger a lookup: %v", err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		_, _, err := ResolveScriptRunSessionWithDB(tx, grant.Token, identity, "2001:db8:abcd::1")
		return err
	}); !errors.Is(err, ErrInvalidAccessTokenAuthorization) || upstreamCalls.Load() != 1 {
		t.Fatalf("transactional validation must not trigger an upstream request: %v", err)
	}

	// Sibling IPv4 in the persisted ip_segments range resolves with 0 extra upstream calls.
	if _, _, err := ResolveScriptRunSessionWithDB(db, grant.Token, identity, "203.0.113.25"); err != nil {
		t.Fatalf("sibling IPv4 in warmed segment failed: %v", err)
	}
	if upstreamCalls.Load() != 1 {
		t.Fatalf("sibling IPv4 should hit ip_segments with 0 extra upstream calls, got %d", upstreamCalls.Load())
	}

	// Unauthenticated token must never trigger upstream lookup.
	if _, _, err := ResolveScriptRunSessionWithDB(db, "sr_invalid", identity, "2001:db8:abcd::1"); !errors.Is(err, ErrInvalidAccessTokenAuthorization) {
		t.Fatalf("expected auth error for invalid session, got %v", err)
	}
	if upstreamCalls.Load() != 1 {
		t.Fatalf("invalid session triggered upstream lookup: %d", upstreamCalls.Load())
	}

	// Authenticated session switching to an uncached IPv6 in the SAME region warms once and succeeds.
	if _, _, err := ResolveScriptRunSessionWithDB(db, grant.Token, identity, "2001:db8:abcd::1"); err != nil {
		t.Fatalf("authenticated session same-region IPv6 should warm and succeed: %v", err)
	}
	if upstreamCalls.Load() != 2 {
		t.Fatalf("expected 1 warm call for same-region IPv6, got total %d", upstreamCalls.Load())
	}

	// Authenticated session from a DIFFERENT region warms and is still rejected.
	if _, _, err := ResolveScriptRunSessionWithDB(db, grant.Token, identity, "198.51.100.77"); !errors.Is(err, ErrInvalidAccessTokenAuthorization) {
		t.Fatalf("different region must be rejected even after warm, got %v", err)
	}
}

func TestUnsignedLegacyScriptCannotStartEvenWithPriorTicket(t *testing.T) {
	db, item := newScriptLeaseFixture(t)
	insertLeaseTicket(t, db, item, "prior-ticket")
	if err := db.Model(&entity.UserScript{}).Where("id=?", item.ID).UpdateColumn("agreement_release_id", nil).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, "prior-ticket", strings.Repeat("ab", 32), "127.0.0.1", 10); !errors.Is(err, ErrScriptAgreementRequired) {
		t.Fatalf("activation of unsigned script: %v", err)
	}
	if _, err := IssueScriptExchangeTokenWithDB(db, entity.User{ID: item.UserID}, item.ID, 0); !errors.Is(err, ErrScriptAgreementRequired) {
		t.Fatalf("exchange of unsigned script: %v", err)
	}
	var n int64
	if err := db.Model(&entity.ScriptRunSession{}).Count(&n).Error; err != nil || n != 0 {
		t.Fatalf("issued sessions %d, %v", n, err)
	}
}
