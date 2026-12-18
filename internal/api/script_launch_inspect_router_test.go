package api

import (
	"bytes"
	"context"
	"debug/pe"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/controller"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry/manager"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/logger"
)

const (
	scriptInspectWireExe       = "T07_SCRIPT_INSPECT_WIRE_EXE"
	scriptInspectWireWorkspace = "T07_SCRIPT_INSPECT_WIRE_WORKSPACE"
	scriptInspectWireConfig    = `{"database":{"path":"t07-script-inspect-wire.db"},"limit":{"enable":true,"duration":60,"requests":120}}`
	scriptInspectWirePass      = "T07 SCRIPT INSPECT MATRIX PASS"
)

func TestScriptLaunchInspectRealRoute(t *testing.T) {
	wireExe := os.Getenv(scriptInspectWireExe)
	if wireExe != "" {
		if !t07IsolatedFixtureChild(t, scriptInspectWireWorkspace, scriptInspectWireConfig, scriptInspectWirePass) {
			return
		}
	} else if !hostAdmissionChild(t) {
		return
	}
	mgr, err := manager.CreateManager()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := mgr.CloseManager(); err != nil {
			t.Error(err)
		}
	})
	db := mgr.GetDB()
	const platform = "https://platform.inspect.test"
	const path = "/api/script-launch/inspect"
	if err := service.ConfigureSiteHosts([]string{"platform.inspect.test"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.ConfigureSiteHosts(nil) })
	gin.SetMode(gin.TestMode)
	var accessLog bytes.Buffer
	previousWriter := gin.DefaultWriter
	gin.DefaultWriter = &accessLog
	t.Cleanup(func() { gin.DefaultWriter = previousWriter })
	router := gin.New()
	router.Use(logger.AccessLogger(), controller.ScriptProxyHTTPS([]string{"127.0.0.1"}), controller.ScriptHostBoundary(db))
	SetAPIRouter(router)

	const ownerID, otherID = 661, 662
	const ownerKey, otherKey, scriptKey = "synthetic-inspect-owner", "synthetic-inspect-other", "synthetic-inspect-script"
	seedHostAccount(t, db, ownerID, ownerKey, 4)
	seedHostAccount(t, db, otherID, otherKey, 4)
	owner := entity.User{ID: ownerID}
	if err := db.Model(&owner).Update("balance", 100).Error; err != nil {
		t.Fatal(err)
	}
	policy := service.ScriptDomainSettings{Domains: []string{"*.inspect.test", "shared.inspect.test/*"}}
	if _, err := service.UpdateScriptDomainSettingsWithDB(db, policy); err != nil {
		t.Fatal(err)
	}
	version, err := service.UploadScriptVersionWithDB(db, entity.User{ID: 1, Role: "admin"}, "inspect-fixture", "fixture.exe", []byte("MZfixture"))
	if err != nil {
		t.Fatal(err)
	}
	item, err := createSignedScriptFixture(t, db, owner, service.CreateUserScriptInput{
		Name: "synthetic private name", VersionID: version.ID, DomainFormat: "*.inspect.test",
		LauncherOrigin: &service.ScriptLauncherOrigin{Host: "site.inspect.test", HTTPS: true}, SkipOwnerBindingCheck: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	seedHostToken(t, db, ownerID, scriptKey, item.ID)
	long, err := service.ConfigureScriptLauncherAuthorizationWithDB(db, owner, item.ID, service.ConfigureScriptShortAuthorizationInput{Enabled: true, DurationMinutes: 5, MaxUses: 1})
	if err != nil {
		t.Fatal(err)
	}
	short, err := service.ConfigureScriptShortAuthorizationWithDB(db, owner, item.ID, service.ConfigureScriptShortAuthorizationInput{Enabled: true, Address: "shared.inspect.test/can-inspect", DurationMinutes: 5, MaxUses: 1})
	if err != nil {
		t.Fatal(err)
	}
	if wireExe != "" && short.Address != "https://shared.inspect.test/can-inspect" {
		t.Fatal("Gin did not inspect the same synthetic address as the Windows fixture")
	}

	call := func(origin, peer, proto, token, identity, raw string, expected int) *httptest.ResponseRecorder {
		t.Helper()
		q := httptest.NewRequest(http.MethodPost, origin+path, strings.NewReader(raw))
		q.RemoteAddr = peer + ":4098"
		q.Header.Set("Content-Type", "application/json")
		if token != "" {
			q.Header.Set("Authorization", "Bearer "+token)
		}
		if identity != "" {
			q.Header.Set("X-Script-Identity", identity)
		}
		if proto != "" {
			q.Header.Set("X-Forwarded-Proto", proto)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, q)
		if w.Code != expected {
			t.Fatalf("inspect through %s got %d, want %d (body: %s)", origin, w.Code, expected, w.Body.String())
		}
		if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Set-Cookie") != "" {
			t.Fatalf("unsafe response headers: %v", w.Header())
		}
		return w
	}
	post := func(address, token string, desired int) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(map[string]string{"address": address})
		if err != nil {
			t.Fatal(err)
		}
		return call(platform, "192.0.2.21", "", token, "", string(body), desired)
	}
	check := func(w *httptest.ResponseRecorder, state, occupancy string, expectedExpiry *time.Time) {
		t.Helper()
		var reply map[string]json.RawMessage
		if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
			t.Fatal(err)
		}
		var masked string
		if len(reply) != 4 || json.Unmarshal(reply["maskedIdentity"], &masked) != nil ||
			!strings.HasPrefix(masked, "****") || len(masked) != 7 ||
			string(reply["status"]) != `"`+state+`"` || string(reply["occupancy"]) != `"`+occupancy+`"` {
			t.Fatalf("bad minimized status view: %s", w.Body.String())
		}
		for _, digit := range masked[4:] {
			if digit < '0' || digit > '9' {
				t.Fatal("masked identity suffix is not decimal")
			}
		}
		if expectedExpiry != nil {
			want := `"` + expectedExpiry.UTC().Format(time.RFC3339) + `"`
			if got := string(reply["expiresAt"]); got != want {
				t.Fatalf("expiry: %s, want %s", got, want)
			}
		}
	}

	const peer = "192.0.2.21"
	shortBody, _ := json.Marshal(map[string]string{"address": short.Address})
	missing := post(short.Address, "", http.StatusUnauthorized)
	post(short.Address, scriptKey, http.StatusUnauthorized)
	call(platform, peer, "", ownerKey, strings.Repeat("ab", 32), string(shortBody), http.StatusUnauthorized)
	call("http://platform.inspect.test", peer, "https", ownerKey, "", string(shortBody), http.StatusNotFound)
	call("https://localhost", peer, "", ownerKey, "", string(shortBody), http.StatusNotFound)
	call("https://shared.inspect.test", peer, "", ownerKey, "", string(shortBody), http.StatusNotFound)
	check(call("http://platform.inspect.test", "127.0.0.1", "https", ownerKey, "", string(shortBody), http.StatusOK), "active", "free", short.ExpiresAt)
	active := post(short.Address, ownerKey, http.StatusOK)
	check(active, "active", "free", short.ExpiresAt)
	check(post(strings.TrimSuffix(long.Address, "/"), ownerKey, http.StatusOK), "active", "free", long.ExpiresAt)
	check(post(strings.TrimSuffix(long.Address, "/")+"/", ownerKey, http.StatusOK), "active", "free", long.ExpiresAt)
	// The local address check passes the pasted API path as data to the
	// configured service. The host can be another site alias or an IP.
	for _, alias := range []string{"https://other.fixture.invalid", "https://192.0.2.8:8443", "https://[2001:db8::10]"} {
		apiAddress := alias + service.ScriptLongAddressPath(item.ID, item.LongAddressID)
		check(post(apiAddress, ownerKey, http.StatusOK), "active", "free", long.ExpiresAt)
		post(apiAddress, otherKey, http.StatusNotFound)
		post(apiAddress, scriptKey, http.StatusUnauthorized)
		post(apiAddress+"/more", ownerKey, http.StatusNotFound)
	}
	foreign := post(short.Address, otherKey, http.StatusNotFound).Body.String()
	unlisted := post("https://different.inspect.test/not-the-address", ownerKey, http.StatusNotFound).Body.String()
	if foreign != unlisted || strings.Contains(foreign, "can-inspect") {
		t.Fatal("foreign address was distinguishable from an unknown address")
	}
	for _, address := range []string{
		"http://shared.inspect.test/can-inspect", short.Address + "?unused=1", short.Address + "#",
		"https://user@shared.inspect.test/can-inspect", "https://shared.inspect.test/%63an-inspect",
		"https://shared.inspect.test/same/../can-inspect",
	} {
		post(address, ownerKey, http.StatusBadRequest)
	}
	for _, body := range []string{`{}`, `{"address":123}`, `{"address":"a","address":"b"}`, `{"address":"a","extra":true}`, string(shortBody) + "{}"} {
		call(platform, peer, "", ownerKey, "", body, http.StatusBadRequest)
	}

	// Changing fixture state demonstrates that read-only status reflects
	// expiry and exhaustion without consuming another use or creating a lease.
	set := func(values map[string]any) {
		t.Helper()
		if err := db.Model(&entity.UserScript{}).Where("id = ?", item.ID).Updates(values).Error; err != nil {
			t.Fatal(err)
		}
	}
	expired := time.Now().Add(-time.Minute)
	set(map[string]any{"short_entry_expires_at": expired})
	expiredReply := post(short.Address, ownerKey, http.StatusOK)
	check(expiredReply, "expired", "free", &expired)
	set(map[string]any{"short_entry_expires_at": short.ExpiresAt, "short_entry_used_count": 1})
	check(post(short.Address, ownerKey, http.StatusOK), "exhausted", "free", short.ExpiresAt)
	set(map[string]any{"short_entry_used_count": 0})
	starts := time.Now().Add(time.Minute)
	set(map[string]any{"short_entry_starts_at": starts})
	check(post(short.Address, ownerKey, http.StatusOK), "scheduled", "free", short.ExpiresAt)
	set(map[string]any{"short_entry_starts_at": nil})
	if err := db.Model(&entity.AccessToken{}).Where("id = ?", item.AccessTokenID).Update("status", "disabled").Error; err != nil {
		t.Fatal(err)
	}
	check(post(short.Address, ownerKey, http.StatusOK), "unavailable", "free", short.ExpiresAt)
	if err := db.Model(&entity.AccessToken{}).Where("id = ?", item.AccessTokenID).Update("status", "enabled").Error; err != nil {
		t.Fatal(err)
	}

	// Put an owned, unused address between three independently configured
	// windows. The reply must display the next window's UTC expiry, not the
	// preceding expiry or the final deadline copied to the SQL envelope.
	paused, err := createSignedScriptFixture(t, db, owner, service.CreateUserScriptInput{
		Name: "synthetic paused inspection", VersionID: version.ID, DomainFormat: "*.inspect.test",
		LauncherOrigin: &service.ScriptLauncherOrigin{Host: "paused.inspect.test", HTTPS: true}, SkipOwnerBindingCheck: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Now().Truncate(time.Second).In(time.FixedZone("fixture-offset", 5*3600+30*60))
	windows := []service.ScriptAuthorizationWindow{
		{StartsAt: clock.Add(-2 * time.Hour), ExpiresAt: clock.Add(-time.Hour)},
		{StartsAt: clock.Add(time.Hour), ExpiresAt: clock.Add(2 * time.Hour)},
		{StartsAt: clock.Add(3 * time.Hour), ExpiresAt: clock.Add(4 * time.Hour)},
	}
	pausedShort, err := service.ConfigureScriptShortAuthorizationWithDB(db, owner, paused.ID,
		service.ConfigureScriptShortAuthorizationInput{
			Enabled: true, Address: "shared.inspect.test/paused-inspection", MaxUses: 1, Windows: windows,
		})
	if err != nil || pausedShort.Status != "paused" || pausedShort.ExpiresAt == nil || !pausedShort.ExpiresAt.Equal(windows[2].ExpiresAt) {
		t.Fatalf("private fixture did not configure a paused authorization with the final window as its outer expiry: %v", err)
	}

	type pausedInspectionState struct {
		script  entity.UserScript
		user    entity.User
		token   entity.AccessToken
		escrows []entity.ScriptEscrow
		counts  [7]int64
	}
	pausedSnapshot := func() pausedInspectionState {
		t.Helper()
		var state pausedInspectionState
		if err := db.First(&state.script, paused.ID).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.First(&state.user, ownerID).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.First(&state.token, paused.AccessTokenID).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Where("script_id = ?", paused.ID).Find(&state.escrows).Error; err != nil {
			t.Fatal(err)
		}
		for i, model := range []any{&entity.ScriptExchangeToken{}, &entity.ScriptRunSession{}, &entity.AccessToken{},
			&entity.AccountDeviceBinding{}, &entity.BillingRecord{}, &entity.ScriptEscrow{}, &entity.ScriptEscrowEntry{}} {
			if err := db.Model(model).Count(&state.counts[i]).Error; err != nil {
				t.Fatal(err)
			}
		}
		return state
	}
	beforePause := pausedSnapshot()
	pausedReply := post(pausedShort.Address, ownerKey, http.StatusOK)
	check(pausedReply, "paused", "free", &windows[1].ExpiresAt)
	if afterPause := pausedSnapshot(); !reflect.DeepEqual(beforePause, afterPause) {
		t.Fatal("paused inspection changed ownership, usage, credentials, grants, leases, devices or funds")
	}
	if wireExe == "" {
		t.Logf("INSPECT_PAUSED_ROUTE exact_wire=%s", pausedReply.Body.String())
	}

	// An activation ticket issued via an alternate short address contributes
	// to pending only while that host is still allowed. An unused exchange
	// ticket differs: it really blocks a new issuance until its own expiry,
	// so keep showing that reservation even if its host is now denied.
	alternate, err := createSignedScriptFixture(t, db, owner, service.CreateUserScriptInput{
		Name: "synthetic alternate ticket", VersionID: version.ID, DomainFormat: "*.inspect.test",
		LauncherOrigin: &service.ScriptLauncherOrigin{Host: "alternate.inspect.test", HTTPS: true}, SkipOwnerBindingCheck: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	altFull, err := service.ConfigureScriptLauncherAuthorizationWithDB(db, owner, alternate.ID,
		service.ConfigureScriptShortAuthorizationInput{Enabled: true, DurationMinutes: 5, MaxUses: 1})
	if err != nil {
		t.Fatal(err)
	}
	altShort, err := service.ConfigureScriptShortAuthorizationWithDB(db, owner, alternate.ID,
		service.ConfigureScriptShortAuthorizationInput{Enabled: true, Address: "shared.inspect.test/alternate-ticket", DurationMinutes: 5, MaxUses: 3})
	if err != nil {
		t.Fatal(err)
	}
	shortURL, err := url.Parse(altShort.Address)
	if err != nil {
		t.Fatal(err)
	}
	_, altExchange, err := service.IssueScriptShortExchangeTokenWithDB(db, shortURL.Host, shortURL.Path)
	if err != nil {
		t.Fatal(err)
	}
	allowedPolicy := policy
	allowedPolicy.DeniedDomains = []string{} // nil preserves the existing deny rules.
	blockedPolicy := policy
	blockedPolicy.DeniedDomains = []string{shortURL.Hostname()}
	changePolicy := func(settings service.ScriptDomainSettings) {
		t.Helper()
		if _, err := service.UpdateScriptDomainSettingsWithDB(db, settings); err != nil {
			t.Fatal(err)
		}
	}
	assertAlternate := func(purpose string, shortAllowed bool, want string) {
		t.Helper()
		var before, after entity.UserScript
		var beforeTokens, afterTokens []entity.ScriptExchangeToken
		if err := db.First(&before, alternate.ID).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Where("script_id = ?", alternate.ID).Order("id").Find(&beforeTokens).Error; err != nil || len(beforeTokens) == 0 {
			t.Fatalf("missing alternate ticket fixture: %v", err)
		}
		ticket := beforeTokens[len(beforeTokens)-1]
		if ticket.Purpose != purpose || ticket.UsedAt != nil || !time.Now().Before(ticket.ExpiresAt) ||
			ticket.LaunchAddress != altShort.Address || ticket.AuthorizationGeneration != before.ShortEntryGeneration {
			t.Fatal("fixture is not an otherwise live alternate ticket in the current generation")
		}
		check(post(altFull.Address, ownerKey, http.StatusOK), "active", want, altFull.ExpiresAt)
		if shortAllowed {
			check(post(altShort.Address, ownerKey, http.StatusOK), "active", want, altShort.ExpiresAt)
		} else {
			post(altShort.Address, ownerKey, http.StatusNotFound)
		}
		var leases int64
		if err := db.First(&after, alternate.ID).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Where("script_id = ?", alternate.ID).Order("id").Find(&afterTokens).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Model(&entity.ScriptRunSession{}).Where("script_id = ?", alternate.ID).Count(&leases).Error; err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(before, after) || !reflect.DeepEqual(beforeTokens, afterTokens) || leases != 0 {
			t.Fatal("inspecting an alternate ticket mutated its script, ticket or lease")
		}
	}
	assertAlternate("exchange", true, "pending")
	changePolicy(blockedPolicy)
	assertAlternate("exchange", false, "pending")
	changePolicy(allowedPolicy)
	if _, err := service.ExchangeScriptTokenWithDB(db, alternate.ShortCode, altExchange.Token); err != nil {
		t.Fatal(err)
	}
	assertAlternate("activation", true, "pending")
	changePolicy(blockedPolicy)
	assertAlternate("activation", false, "free")
	changePolicy(allowedPolicy)

	longURL, err := url.Parse(long.Address)
	if err != nil {
		t.Fatal(err)
	}
	issued, err := service.IssuePublicScriptExchangeTokenByLocatorWithDB(db, longURL.Host, longURL.Path, 0)
	if err != nil {
		t.Fatal(err)
	}
	check(post(short.Address, ownerKey, http.StatusOK), "active", "pending", short.ExpiresAt)
	exchanged, err := service.ExchangeScriptTokenWithDB(db, item.ShortCode, issued.Token)
	if err != nil {
		t.Fatal(err)
	}
	// The exchange has been used, but its activation ticket is still live.
	// Inspection must not show the script as free or change any state; the
	// anonymous HEAD probe deliberately keeps its narrower legacy semantics.
	readTickets := func() []entity.ScriptExchangeToken {
		t.Helper()
		var rows []entity.ScriptExchangeToken
		if err := db.Where("script_id = ?", item.ID).Order("id").Find(&rows).Error; err != nil {
			t.Fatal(err)
		}
		return rows
	}
	launched := readTickets()
	if len(launched) != 2 || launched[0].Purpose != "exchange" || launched[0].UsedAt == nil ||
		launched[1].Purpose != "activation" || launched[1].UsedAt != nil || launched[1].AuthorizationKind != "full_v2" {
		t.Fatal("fixture has no pending activation after exchange")
	}
	activation := launched[1]
	assertPendingInspection := func(want string) *httptest.ResponseRecorder {
		t.Helper()
		before := readTickets()
		var beforeScript, afterScript entity.UserScript
		if err := db.First(&beforeScript, item.ID).Error; err != nil {
			t.Fatal(err)
		}
		reply := post(short.Address, ownerKey, http.StatusOK)
		check(reply, "active", want, short.ExpiresAt)
		if err := db.First(&afterScript, item.ID).Error; err != nil {
			t.Fatal(err)
		}
		var leases int64
		if err := db.Model(&entity.ScriptRunSession{}).Where("script_id = ?", item.ID).Count(&leases).Error; err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(before, readTickets()) || !reflect.DeepEqual(beforeScript, afterScript) || leases != 0 {
			t.Fatal("inspection changed tickets, authorization or leases")
		}
		return reply
	}
	pending := assertPendingInspection("pending")
	head := httptest.NewRecorder()
	router.ServeHTTP(head, httptest.NewRequest(http.MethodHead, short.Address, nil))
	if head.Code != http.StatusNoContent || head.Header().Get("X-Tiku-Script-Address") != "available" || head.Body.Len() != 0 {
		t.Fatalf("legacy anonymous availability changed: HTTP %d", head.Code)
	}
	setActivation := func(values map[string]any) {
		t.Helper()
		if err := db.Model(&entity.ScriptExchangeToken{}).Where("id = ?", activation.ID).Updates(values).Error; err != nil {
			t.Fatal(err)
		}
	}
	setActivation(map[string]any{"expires_at": expired})
	assertPendingInspection("free")
	setActivation(map[string]any{"expires_at": activation.ExpiresAt, "authorization_generation": activation.AuthorizationGeneration + 1})
	assertPendingInspection("free")
	setActivation(map[string]any{"authorization_generation": activation.AuthorizationGeneration})
	assertPendingInspection("pending")
	scriptIdentity := strings.Repeat("ab", 32)
	lease, err := service.ActivateLeasedScriptRunSessionWithDB(db, item.ShortCode, exchanged.ActivationToken, scriptIdentity, "127.0.0.1", 0)
	if err != nil {
		t.Fatal(err)
	}
	var before, after entity.ScriptRunSession
	if err := db.Where("script_id = ?", item.ID).Take(&before).Error; err != nil {
		t.Fatal(err)
	}
	var beforeScript, afterScript entity.UserScript
	if err := db.First(&beforeScript, item.ID).Error; err != nil {
		t.Fatal(err)
	}
	safeSnapshot := func() [3]int64 {
		t.Helper()
		var counts [3]int64
		for i, row := range []any{&entity.ScriptExchangeToken{}, &entity.AccountDeviceBinding{}, &entity.BillingRecord{}} {
			if err := db.Model(row).Count(&counts[i]).Error; err != nil {
				t.Fatal(err)
			}
		}
		return counts
	}
	counts := safeSnapshot()
	occupied := post(short.Address, ownerKey, http.StatusOK)
	check(occupied, "active", "occupied", short.ExpiresAt)
	post(short.Address, lease.Token, http.StatusUnauthorized)
	if err := db.Where("script_id = ?", item.ID).Take(&after).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.First(&afterScript, item.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) || !reflect.DeepEqual(beforeScript, afterScript) || safeSnapshot() != counts {
		t.Fatal("read-only diagnostics modified authorization or billing state")
	}
	stale := time.Now().Add(-service.ScriptHeartbeatTimeout - time.Minute)
	if err := db.Model(&entity.ScriptRunSession{}).Where("script_id = ?", item.ID).Update("last_heartbeat_at", stale).Error; err != nil {
		t.Fatal(err)
	}
	var staleLease entity.ScriptRunSession
	if err := db.Where("script_id = ?", item.ID).Take(&staleLease).Error; err != nil {
		t.Fatal(err)
	}
	// Compare stored values before and after inspection; MariaDB's DATETIME
	// precision need not preserve the fixture's in-memory nanoseconds.
	check(post(short.Address, ownerKey, http.StatusOK), "active", "free", short.ExpiresAt)
	if err := db.Where("script_id = ?", item.ID).Take(&after).Error; err != nil ||
		!reflect.DeepEqual(staleLease, after) || safeSnapshot() != counts {
		t.Fatal("read-only inspection refreshed or deleted a stale lease")
	}
	policy.DeniedDomains = []string{"shared.inspect.test"}
	if _, err := service.UpdateScriptDomainSettingsWithDB(db, policy); err != nil {
		t.Fatal(err)
	}
	denied := post(short.Address, ownerKey, http.StatusNotFound)
	if log := accessLog.String(); !strings.Contains(log, path) ||
		strings.Contains(log, ownerKey) || strings.Contains(log, short.Address) ||
		strings.Contains(log, long.Address) || strings.Contains(log, lease.Token) ||
		strings.Contains(log, scriptIdentity) {
		t.Fatal("inspect request leaked input or authorization to access logs")
	}
	if wireExe != "" {
		runScriptInspectWire(t, wireExe, [6]*httptest.ResponseRecorder{active, expiredReply, pending, occupied, denied, missing})
	}
}

// The independent Win32 view fixture receives only the six minimized results
// of our synthetic account via stdin. httptest supplies them without a socket;
// this is not a WinHTTP or actual launch test.
func runScriptInspectWire(t *testing.T, exe string, replies [6]*httptest.ResponseRecorder) {
	t.Helper()
	var input bytes.Buffer
	for i, reply := range replies {
		body := bytes.TrimSuffix(reply.Body.Bytes(), []byte("\n"))
		if !json.Valid(body) || bytes.ContainsAny(body, "\t\r\n") || len(body) > 1024 {
			t.Fatalf("inspection response %d does not fit the private pipe framing", i+1)
		}
		if i == 4 && string(body) != `{"message":"脚本地址不可用"}` || i == 5 && string(body) != `{"message":"请提供普通账号访问令牌"}` {
			t.Fatalf("inspection rejection %d was not a fixed message", i+1)
		}
		fmt.Fprintf(&input, "%d\t%s\n", reply.Code, body)
	}

	if (runtime.GOOS != "linux" && runtime.GOOS != "windows") || !filepath.IsAbs(exe) ||
		filepath.Base(exe) != "owned-script-inspect-wire.exe" || runtime.GOOS == "windows" && len(filepath.VolumeName(exe)) != 2 {
		t.Fatal("select the absolute, local Windows x86 owned-script-inspect-wire.exe fixture path")
	}
	if info, err := os.Lstat(exe); err != nil || !info.Mode().IsRegular() {
		t.Fatal("owned Windows inspection fixture must be a regular file")
	}
	image, err := pe.Open(exe)
	if err != nil {
		t.Fatal("could not read the owned inspection fixture PE header")
	}
	_, pe32 := image.OptionalHeader.(*pe.OptionalHeader32)
	x86 := image.Machine == pe.IMAGE_FILE_MACHINE_I386
	_ = image.Close()
	if !pe32 || !x86 {
		t.Fatal("owned inspection fixture must be Windows PE32 x86")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe)
	cmd.Dir = t.TempDir()
	cmd.Env = []string{}
	if interop := os.Getenv("WSL_INTEROP"); runtime.GOOS == "linux" && interop != "" {
		cmd.Env = append(cmd.Env, "WSL_INTEROP="+interop)
	}
	cmd.Stdin = &input
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("owned Windows inspection fixture failed (%v; child output withheld)", err)
	}
	last := bytes.TrimSuffix(out, []byte("\n"))
	last = last[bytes.LastIndexByte(last, '\n')+1:]
	if string(bytes.TrimSuffix(last, []byte("\r"))) != scriptInspectWirePass {
		t.Fatal("owned Windows inspection fixture did not emit the expected final marker")
	}
	t.Log(scriptInspectWirePass)
}
