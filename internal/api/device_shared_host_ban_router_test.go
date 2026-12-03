package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/internal/middleware"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/util"
)

// This exercises the real ordinary router with one shared host and two browser
// instances. The health probe does not search or call a provider; incoming
// requests, the account, and retained diagnostic data are all synthetic.
func TestSharedOrdinaryHostBanStopsBothBrowserInstancesAndKeepsHistory(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	r, db := newHostAdmissionRouter(t)
	const (
		owner       = int32(925)
		key         = "tk_synthetic_shared_host"
		shared      = "exe:t07-shared-host"
		unaffected  = "exe:t07-other-host"
		manual      = "exe:t07-manual-unbind"
		idle        = "exe:t07-idle-unbind"
		sessionID   = "t07-isolated-login-session"
		edge        = "fixture-edge-instance"
		chrome      = "fixture-chrome-instance"
		hostRuntime = "fixture-host-runtime"
	)
	seedHostAccount(t, db, owner, key, 8)
	if err := db.Model(&entity.User{}).Where("id = ?", owner).Update("login_session_id", sessionID).Error; err != nil {
		t.Fatal(err)
	}
	var account entity.User
	if err := db.First(&account, owner).Error; err != nil {
		t.Fatal(err)
	}
	webAuth := util.GenerateJwtForUserSession(account.ID, account.Password, account.LoginSessionID)
	request := func(method, path, auth, device, instance, body string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.RemoteAddr = "127.0.0.1:42735"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+auth)
		if device != "" {
			req.Header.Set(middleware.DeviceIDHeader, device)
			req.Header.Set(middleware.DeviceInstanceHeader, instance)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s with synthetic %s/%s: got %d want %d: %s", method, path, device, instance, w.Code, want, w.Body)
		}
		return w
	}
	admission := func(device string, want int) {
		t.Helper()
		request(http.MethodPost, "/api/user/device-admission", key, "", "",
			fmt.Sprintf(`{"deviceId":%q,"clientInstance":%q}`, device, hostRuntime), want)
	}
	sessions := func(device string, count, want int) {
		t.Helper()
		request(http.MethodPost, "/api/user/device-sessions", key, "", "",
			fmt.Sprintf(`{"deviceId":%q,"count":%d}`, device, count), want)
	}
	health := func(device, instance string, want int) {
		t.Helper()
		w := request(http.MethodGet, "/api/search/health", key, device, instance, "", want)
		if want == http.StatusForbidden {
			var reply struct{ Code, Reason string }
			if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil ||
				reply.Code != "DEVICE_LIMIT_EXCEEDED" || reply.Reason != service.DevicePoolReasonDeviceBlacklisted {
				t.Fatalf("expected host blacklist rejection, not instance/capacity conflict: %s", w.Body)
			}
		}
	}
	for _, host := range []string{shared, unaffected, manual, idle} {
		admission(host, http.StatusOK)
	}
	sessions(shared, 2, http.StatusNoContent)
	health(shared, edge, http.StatusOK)
	health(shared, chrome, http.StatusOK)
	health(unaffected, chrome, http.StatusOK)
	if used, err := service.CountDevices(db, owner); err != nil || used != 5 {
		t.Fatalf("one shared two-browser host and three zero-browser hosts: used=%d err=%v", used, err)
	}

	// Persist controlled fixture rows directly; this only verifies storage
	// retention, not diagnostic-upload permission or any new payload join.
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "private-diagnostic-store")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	store := extensionlogs.New(root)
	now := time.Now().UTC()
	for i, candidate := range []struct{ host, browser string }{
		{shared, edge}, {shared, chrome}, {manual, edge}, {idle, chrome},
	} {
		meta := extensionlogs.Session{
			Mode: extensionlogs.ModeBrowser, BrowserID: candidate.browser, Version: "1.2.3", DeviceID: candidate.host,
			LaunchID: fmt.Sprintf("11111111-1111-4111-8111-%012d", i+1),
		}
		event := extensionlogs.ReceiptEvent{
			EventID:  fmt.Sprintf("22222222-2222-4222-8222-%012d", i+1),
			EventSeq: 1, Time: now.Format("2006-01-02T15:04:05.000Z"), Event: "runtime.error", Level: "error",
		}
		if _, err := store.AppendReceipt(ctx, owner, meta, extensionlogs.ReceiptBatch{
			BatchID: fmt.Sprintf("33333333-3333-4333-8333-%012d", i+1), Entries: []extensionlogs.ReceiptEvent{event},
		}); err != nil {
			t.Fatal(err)
		}
	}
	diagnostics := func() []extensionlogs.DiagnosticReceiptRow {
		t.Helper()
		rows, _, err := extensionlogs.New(root).ReadReceipts(ctx, extensionlogs.Filter{UserID: owner, Mode: extensionlogs.ModeBrowser}, 10, "")
		if err != nil || len(rows) != 4 {
			t.Fatalf("cold read did not preserve four synthetic diagnostic rows: %d / %v", len(rows), err)
		}
		return rows
	}
	retainedDiagnostics := diagnostics()

	ban, err := service.BanDevice(db, service.DeviceBanRequest{
		DeviceID: shared, Reason: "synthetic host-boundary acceptance", CreatedBy: 1,
		AuditActor: &service.DeviceHistoryActor{UserID: 1, Username: "fixture-admin"},
	})
	if err != nil || !ban.RevocationApplied || ban.RevokedBindings != 1 {
		t.Fatalf("expected one committed shared-host revocation: %+v / %v", ban, err)
	}
	var audits []entity.Log
	if err := db.Where("module = ?", "device").Find(&audits).Error; err != nil || len(audits) != 1 {
		t.Fatalf("expected one persisted ban audit: %d / %v", len(audits), err)
	}
	health(shared, edge, http.StatusForbidden)
	health(shared, chrome, http.StatusForbidden)
	admission(shared, http.StatusForbidden)
	sessions(shared, 2, http.StatusNotFound)
	health(unaffected, chrome, http.StatusOK)
	sessions(unaffected, 1, http.StatusNoContent)

	binding := func(host string) entity.AccountDeviceBinding {
		t.Helper()
		var row entity.AccountDeviceBinding
		if err := db.Where("user_id = ? AND device_id = ?", owner, host).Take(&row).Error; err != nil {
			t.Fatal(err)
		}
		return row
	}
	manualRow := binding(manual)
	request(http.MethodPost, fmt.Sprintf("/api/user/devices/%d/remove", manualRow.ID), webAuth, "", "", "", http.StatusOK)
	idleRow := binding(idle)
	if err := db.Model(&idleRow).UpdateColumn("last_seen_at", now.Add(-365*24*time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	if count, err := service.RunDeviceIdleRevokeOnce(db, now); err != nil || count != 1 {
		t.Fatalf("only the intentionally idle host should be unbound: %d / %v", count, err)
	}
	for host, reason := range map[string]string{
		shared: service.DeviceBindingRevokedReasonBanned,
		manual: entity.DeviceBindingRevokeReasonUserRemoved,
		idle:   entity.DeviceBindingRevokeReasonIdleTimeout,
	} {
		if row := binding(host); row.RevokedAt == nil || row.RevokedReason != reason {
			t.Fatalf("unbind destroyed or mislabelled binding history: %s/%v/%s", host, row.RevokedAt, row.RevokedReason)
		}
	}
	if used, err := service.CountDevices(db, owner); err != nil || used != 1 {
		t.Fatalf("only unaffected host may still occupy a slot: %d / %v", used, err)
	}
	health(unaffected, chrome, http.StatusOK)
	var retainedAudit entity.Log
	if err := db.First(&retainedAudit, audits[0].ID).Error; err != nil || !reflect.DeepEqual(retainedAudit, audits[0]) {
		t.Fatalf("manual or idle unbind changed the ban audit: %v", err)
	}
	if !reflect.DeepEqual(diagnostics(), retainedDiagnostics) {
		t.Fatal("ban or unbind changed historical diagnostic receipts")
	}
}
