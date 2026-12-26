package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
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
	// Create the private receipt root before the application's logger also opens
	// the same relative logs directory in this isolated test subprocess.
	const root = "logs" // same working-directory-relative store as the Gin reader
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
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
	admin := entity.User{ID: 926, Username: "t07-owned-host-admin", Role: "admin", Status: "enabled",
		Password: "synthetic-admin-fixture", LoginSessionID: "owned-admin-session"}
	if err := db.Create(&admin).Error; err != nil {
		t.Fatal(err)
	}
	adminAuth := util.GenerateJwtForUserSession(admin.ID, admin.Password, admin.LoginSessionID)
	signWebUIForTest(t, r, account.ID, webAuth)
	signWebUIForTest(t, r, admin.ID, adminAuth)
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
	store := extensionlogs.New(root)
	now := time.Now().UTC()
	scopes := []struct{ host, browser string }{
		{shared, edge}, {shared, chrome}, {manual, edge}, {idle, chrome},
	}
	launch := func(i int) string { return fmt.Sprintf("11111111-1111-4111-8111-%012d", i+1) }
	for i, candidate := range scopes {
		meta := extensionlogs.Session{
			Mode: extensionlogs.ModeBrowser, BrowserID: candidate.browser, Version: "1.2.3", DeviceID: candidate.host,
			LaunchID: launch(i),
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
	// Read the same retained scopes through the actual admin HTTP surface
	// and from the owner-private JSONL views, not just the receipt journal.
	type retainedView struct {
		row   extensionlogs.DiagnosticReceiptRow
		jsonl string
	}
	const listPath = "/api/admin/extension-logs/receipts"
	query := func(raw url.Values) []extensionlogs.DiagnosticReceiptRow {
		t.Helper()
		w := request(http.MethodGet, listPath+"?"+raw.Encode(), adminAuth, "", "", "", http.StatusOK)
		var page extensionlogs.UnifiedDiagnosticPage
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil || page.Next != "" ||
			page.Snapshot == "" || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("invalid private admin diagnostic page: %s / %v", w.Body, err)
		}
		return page.Entries
	}
	views := func() []retainedView {
		t.Helper()
		result := make([]retainedView, 0, len(scopes))
		for i, candidate := range scopes {
			params := url.Values{"user_id": {fmt.Sprint(owner)}, "mode": {extensionlogs.ModeBrowser},
				"device_id": {candidate.host}, "browser_id": {candidate.browser}, "launch_id": {launch(i)}}
			rows := query(params)
			if len(rows) != 1 || rows[0].UserID != owner || rows[0].Mode != extensionlogs.ModeBrowser ||
				rows[0].LaunchID != launch(i) || !strings.HasPrefix(rows[0].DeviceID, "h:") || !strings.HasPrefix(rows[0].BrowserID, "h:") {
				t.Fatalf("scope %d did not find its redacted original row: %+v", i, rows)
			}
			row := rows[0]
			params.Set("device_id", row.DeviceID)
			params.Set("browser_id", row.BrowserID)
			if byPseudonym := query(params); !reflect.DeepEqual(byPseudonym, rows) {
				t.Fatalf("scope %d pseudonym query did not match raw fixture query", i)
			}
			params.Set("user_id", fmt.Sprint(admin.ID))
			if other := query(params); len(other) != 0 {
				t.Fatalf("scope %d is visible under the wrong account filter", i)
			}
			dh, bh := strings.TrimPrefix(row.DeviceID, "h:"), strings.TrimPrefix(row.BrowserID, "h:")
			path := filepath.Join(root, "client", "Browser_extensions", "Multi-browser_mode", "h"+dh,
				fmt.Sprintf("receipt_u%d_m%s_dh%s_bh%s_s%s_p00000001.jsonl", owner, row.Mode, dh, bh, row.LaunchID))
			_, raw, err := readPrivateOrdinaryLogFile(path)
			var fromFile extensionlogs.DiagnosticReceiptRow
			if err != nil || !strings.HasSuffix(string(raw), "\n") ||
				json.Unmarshal(raw, &fromFile) != nil || fromFile.Username != "" {
				t.Fatalf("scope %d expected a complete private JSONL row without username: %v", i, err)
			}
			// Only the administrator response joins the current username.
			fromFile.Username = account.Username
			if account.Username == "" || !reflect.DeepEqual(fromFile, row) {
				t.Fatalf("scope %d administrator row did not match the named receipt", i)
			}
			result = append(result, retainedView{row, string(raw)})
		}
		return result
	}
	request(http.MethodGet, listPath, webAuth, "", "", "", http.StatusForbidden)
	retainedViews := views()

	const banPath = "/api/admin/device-bans"
	payload := fmt.Sprintf(`{"deviceId":%q,"reason":"synthetic host-boundary acceptance"}`, shared)
	request(http.MethodPost, banPath, webAuth, "", "", payload, http.StatusForbidden)
	w := request(http.MethodPost, banPath, adminAuth, "", "", payload, http.StatusCreated)
	var ban service.DeviceBanResult
	if err := json.Unmarshal(w.Body.Bytes(), &ban); err != nil || !ban.RevocationApplied || ban.RevokedBindings != 1 {
		t.Fatalf("expected one committed shared-host revocation: %s / %v", w.Body, err)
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
	health(shared, edge, http.StatusForbidden)
	health(shared, chrome, http.StatusForbidden)
	if !reflect.DeepEqual(diagnostics(), retainedDiagnostics) || !reflect.DeepEqual(views(), retainedViews) {
		t.Fatal("ban or unbind changed historical diagnostic receipts or their JSONL views")
	}
	t.Log("admin ban=201; shared browsers=200/200→403/403→403/403; unrelated browser=200; manual remove=200; idle revoked=1; slots=5→1; 4 filtered Gin rows and private JSONL bytes unchanged")
}
