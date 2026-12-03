package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/util"
)

const (
	nativeDeviceMariaStage = "T07_NATIVE_MARIADB_DEVICE_STAGE"
	nativeDeviceMariaDB    = "t07_native_mariadb_device_fixture"
	nativeDeviceMariaDSN   = "root@unix(/run/mysqld/mysqld.sock)/" + nativeDeviceMariaDB + "?parseTime=true&loc=UTC"
	nativeDeviceMariaWork  = "/tmp/t07-native-mariadb-device"
	nativeDeviceMariaProof = "writer-proof.json"
)

type nativeDeviceMariaWriter struct {
	PID     int
	Binding entity.AccountDeviceBinding
}

// The script executes the same Go test binary twice, to completion, inside
// one disposable socket-only MariaDB container. Neither process talks to any
// service outside that container; Gin handles real registered routes using
// httptest requests. The second manager must load persisted state, not cache.
func TestOrdinaryHostMariaDBColdRestartFixture(t *testing.T) {
	stage := os.Getenv(nativeDeviceMariaStage)
	if stage == "" {
		t.Skip("run the opt-in socket-only MariaDB device fixture from scripts/ci")
	}
	cwd, err := os.Getwd()
	socket, socketErr := os.Stat("/run/mysqld/mysqld.sock")
	container, containerErr := os.Stat("/.dockerenv")
	if (stage != "write" && stage != "restart") || runtime.GOOS != "linux" || err != nil || cwd != nativeDeviceMariaWork ||
		socketErr != nil || socket.Mode()&os.ModeSocket == 0 || containerErr != nil || !container.Mode().IsRegular() ||
		os.Getenv("SQL_DSN") != nativeDeviceMariaDSN {
		t.Fatal("use only the fixture's owned Linux container and exact local MariaDB socket")
	}
	work, err := os.Lstat(".")
	if err != nil || !work.IsDir() || work.Mode().Perm() != 0700 {
		t.Fatal("expected private fixture workspace")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	conn, err := sql.Open("mysql", nativeDeviceMariaDSN)
	if err != nil {
		cancel()
		t.Fatal("could not open fixture MariaDB")
	}
	var dbName, version string
	var skipNetwork, tables int
	err = conn.QueryRowContext(ctx, "SELECT DATABASE(), VERSION(), @@skip_networking, (SELECT count(*) FROM information_schema.tables WHERE table_schema=DATABASE())").
		Scan(&dbName, &version, &skipNetwork, &tables)
	cancel()
	conn.Close()
	if err != nil || dbName != nativeDeviceMariaDB || !strings.Contains(version, "MariaDB") || skipNetwork != 1 ||
		(stage == "write" && tables != 0) || (stage == "restart" && tables == 0) {
		t.Fatal("fixture requires a fresh writable MariaDB followed by a cold restart on the same isolated data")
	}

	var proof nativeDeviceMariaWriter
	if stage == "write" {
		if _, err := os.Lstat(nativeDeviceMariaProof); !os.IsNotExist(err) {
			t.Fatal("fresh writer must have no proof file")
		}
	} else {
		st, err := os.Lstat(nativeDeviceMariaProof)
		if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || st.Size() > 8192 {
			t.Fatal("cold process must have a private proof file")
		}
		raw, err := os.ReadFile(nativeDeviceMariaProof)
		if err != nil || json.Unmarshal(raw, &proof) != nil || proof.PID == os.Getpid() ||
			proof.PID == 0 || proof.Binding.SessionCount != 3 || proof.Binding.SessionReportedAt == nil {
			t.Fatal("cold process did not receive the first process's private MariaDB proof")
		}
	}

	router, db := newHostAdmissionRouter(t)
	if db.Dialector.Name() != "mysql" {
		t.Fatal("manager must use the actual MariaDB, not the SQLite test fallback")
	}
	const owner int32 = 946
	const token, device, instance = "t07-mariadb-native-synthetic", "96eb497e-cbb1-4fad-95ca-81736ae68702", "owned-native-t07-host"
	const auth = "Bearer " + token
	const admission = "/api/user/device-admission"
	const quota = "/api/user/device-quota"
	const heartbeat = "/api/user/device-sessions"

	read := func() entity.AccountDeviceBinding {
		t.Helper()
		var rows []entity.AccountDeviceBinding
		if err := db.Find(&rows).Error; err != nil || len(rows) != 1 || rows[0].UserID != owner || rows[0].DeviceID != device {
			t.Fatalf("expected one persisted ordinary host, rows=%d, err=%v", len(rows), err)
		}
		return rows[0]
	}
	admit := func() {
		t.Helper()
		out := hostFixtureRequest(router, http.MethodPost, admission, auth, "", fmt.Sprintf(`{"deviceId":%q,"clientInstance":%q}`, device, instance))
		var got struct {
			DeviceID string
			Admitted bool
		}
		if out.Code != http.StatusOK || json.Unmarshal(out.Body.Bytes(), &got) != nil || !got.Admitted || got.DeviceID != device {
			t.Fatalf("native host admission status=%d, want matching durable 200", out.Code)
		}
	}
	checkQuota := func(used, sessions, count int) {
		t.Helper()
		out := hostFixtureRequest(router, http.MethodGet, quota, auth, "", "")
		var got struct {
			Used    int
			Devices []struct{ SessionCount int }
		}
		if out.Code != http.StatusOK || json.Unmarshal(out.Body.Bytes(), &got) != nil || got.Used != used ||
			len(got.Devices) != count || (count != 0 && got.Devices[0].SessionCount != sessions) {
			t.Fatalf("quota did not keep %d used slots for %d devices and %d sessions: %s", used, count, sessions, out.Body)
		}
	}
	report := func(id string, count int) (int, []byte) {
		t.Helper()
		out := hostFixtureRequest(router, http.MethodPost, heartbeat, auth, "", fmt.Sprintf(`{"deviceId":%q,"count":%d}`, id, count))
		return out.Code, out.Body.Bytes()
	}
	requireAccepted := func(n int) {
		t.Helper()
		if status, body := report(device, n); status != http.StatusNoContent || len(body) != 0 {
			t.Fatalf("active session count %d returned %d/%d bytes instead of empty 204", n, status, len(body))
		}
	}
	if stage == "write" {
		seedHostAccount(t, db, owner, token, 3)
		if err := db.Model(&entity.User{}).Where("id = ?", owner).Update("login_session_id", "t07-mariadb-owned-session").Error; err != nil {
			t.Fatal(err)
		}
		checkQuota(0, 0, 0)
		admit()
		checkQuota(1, 0, 1)
		requireAccepted(3)
		checkQuota(3, 3, 1)
		saved := read()
		if saved.RevokedAt != nil || saved.SessionReportedAt == nil || saved.SessionCount != 3 {
			t.Fatal("writer did not persist live browser count and receive time")
		}
		raw, err := json.Marshal(nativeDeviceMariaWriter{PID: os.Getpid(), Binding: saved})
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(nativeDeviceMariaProof, raw, 0600); err != nil {
			t.Fatal(err)
		}
		t.Logf("T07_NATIVE_MARIADB_DEVICE writer pid=%d %s: one admitted host, empty 204 for 3 browsers; quota 3", os.Getpid(), version)
		return
	}

	checkQuota(3, 3, 1)
	if got := read(); !reflect.DeepEqual(proof.Binding, got) {
		t.Fatal("cold provider did not recover the original binding and receive time")
	}
	admit()
	if got := read(); got.ID != proof.Binding.ID || got.TokenID != proof.Binding.TokenID ||
		got.SessionCount != 3 || got.SessionReportedAt == nil || !got.SessionReportedAt.Equal(*proof.Binding.SessionReportedAt) {
		t.Fatal("retry after provider restart changed ordinary binding identity or reset the live heartbeat")
	}
	requireAccepted(0)
	checkQuota(1, 0, 1)
	zero := read()
	if zero.SessionCount != 0 || zero.SessionReportedAt == nil || zero.SessionReportedAt.Before(*proof.Binding.SessionReportedAt) ||
		!zero.LastSeenAt.Equal(*zero.SessionReportedAt) || zero.RevokedAt != nil {
		t.Fatal("accepted zero heartbeat was not durably applied to the same live host")
	}
	// MariaDB reports changed rows, not matched rows, for this DSN. Repeat
	// the same stored DATETIME values to exercise the no-change case without
	// relying on two HTTP calls happening to fall in the same clock tick.
	noChange := db.Model(&entity.AccountDeviceBinding{}).Where("id = ?", zero.ID).UpdateColumns(map[string]any{
		"last_seen_at": zero.LastSeenAt, "session_reported_at": *zero.SessionReportedAt, "session_count": 0,
	})
	if noChange.Error != nil || noChange.RowsAffected != 0 {
		t.Fatal("fixture did not exercise native MariaDB unchanged-row semantics")
	}
	if err := service.ReportDeviceSessionCount(db, owner, device, 0, *zero.SessionReportedAt); err != nil ||
		!reflect.DeepEqual(zero, read()) {
		t.Fatalf("no-change heartbeat was not idempotent on the same valid binding: %v", err)
	}
	var user entity.User
	if err := db.First(&user, owner).Error; err != nil {
		t.Fatal(err)
	}
	ownerSession := util.GenerateJwtForUserSession(user.ID, user.Password, user.LoginSessionID)
	remove := hostFixtureRequest(router, http.MethodPost, fmt.Sprintf("/api/user/devices/%d/remove", zero.ID), "Bearer "+ownerSession, "", "")
	if remove.Code != http.StatusOK {
		t.Fatalf("ordinary host removal did not return 200: %d", remove.Code)
	}
	unbound := read()
	if unbound.RevokedAt == nil || unbound.RevokedReason != entity.DeviceBindingRevokeReasonUserRemoved ||
		unbound.SessionReportedAt == nil || !unbound.SessionReportedAt.Equal(*zero.SessionReportedAt) ||
		!unbound.LastSeenAt.Equal(zero.LastSeenAt) {
		t.Fatal("unbind did not preserve the host heartbeat history")
	}
	code, rejected := report(device, 3)
	unknownCode, unknown := report("c1b36b2e-974d-4fcc-96d9-64e1a277ed78", 3)
	if code != http.StatusNotFound || unknownCode != code || !bytes.Equal(rejected, unknown) ||
		!reflect.DeepEqual(unbound, read()) {
		t.Fatal("revoked and unknown hosts must return the same 404 without creating or updating any binding")
	}
	checkQuota(0, 0, 0)
	t.Logf("T07_NATIVE_MARIADB_DEVICE restart pid=%d writer=%d: same host, explicit 3→0 empty 204, quota 3→1, unchanged SQL update accepted; revoked and unknown both 404, no new row, quota 0", os.Getpid(), proof.PID)
}
