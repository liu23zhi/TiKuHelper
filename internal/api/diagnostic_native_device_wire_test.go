package api

import (
	"bufio"
	"bytes"
	"context"
	"debug/pe"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
)

const (
	nativeDeviceWireExe         = "T07_NATIVE_DEVICE_WIRE_EXE"
	nativeDeviceConflictWireExe = "T07_NATIVE_DEVICE_CONFLICT_WIRE_EXE"
	nativeDeviceWireWorkspace   = "T07_NATIVE_DEVICE_WIRE_WORKSPACE"
	nativeDeviceWireConfig      = `{"database":{"path":"t07-native-device-wire.db"},"limit":{"enable":true,"duration":60,"requests":120}}`
	nativeDeviceWireKey         = "tk_t07-owned-native-host-wire"
	nativeDeviceWireAdmission   = "/api/user/device-admission"
	nativeDeviceWireHeartbeat   = "/api/user/device-sessions"
	nativeDeviceWireQuota       = "/api/user/device-quota"
)

// Two Windows PE32 fixture processes use the real native device admission,
// config and heartbeat code. The opt-in child has no network: a private pipe
// carries the exact native POST bodies to this test's verified HTTPS/Gin,
// which returns its real replies. This is not WinHTTP or browser pairing.
func TestWindowsNativeDeviceHostWireFixture(t *testing.T) {
	testWindowsNativeDeviceHostWireFixture(t, nativeDeviceWireExe, false)
}

// Same private device bridge, with one ordinary competing fixture owner.
// The second candidate must not be published before the real matching ACK.
func TestWindowsNativeDeviceHostConflictWireFixture(t *testing.T) {
	testWindowsNativeDeviceHostWireFixture(t, nativeDeviceConflictWireExe, true)
}

func testWindowsNativeDeviceHostWireFixture(t *testing.T, key string, conflict bool) {
	t.Helper()
	exe := os.Getenv(key)
	if exe == "" {
		t.Skip("select the owned Windows device-host wire fixture")
	}
	if runtime.GOOS != "linux" || !filepath.IsAbs(exe) || filepath.Clean(exe) != exe ||
		filepath.Base(exe) != "owned-device-host-wire.exe" || len(exe) < 8 || !strings.HasPrefix(exe, "/mnt/") ||
		exe[5] < 'a' || exe[5] > 'z' || exe[6] != '/' {
		t.Fatal("select the absolute owned Windows x86 fixture under a mounted Windows drive from WSL")
	}
	canonical, err := filepath.EvalSymlinks(exe)
	if err != nil || canonical != exe {
		t.Fatal("owned x86 fixture path must not use symlinks")
	}
	if info, err := os.Lstat(exe); err != nil || !info.Mode().IsRegular() {
		t.Fatal("owned fixture must be a regular x86 executable")
	}
	image, err := pe.Open(exe)
	if err != nil {
		t.Fatal("could not read the owned executable's PE header")
	}
	_, pe32 := image.OptionalHeader.(*pe.OptionalHeader32)
	machine := image.Machine
	image.Close()
	if !pe32 || machine != pe.IMAGE_FILE_MACHINE_I386 {
		t.Fatal("owned fixture must be Windows PE32 x86")
	}
	if !t07IsolatedFixtureChild(t, nativeDeviceWireWorkspace, nativeDeviceWireConfig, "T07_NATIVE_DEVICE_WIRE ") {
		return
	}
	work, err := os.MkdirTemp(filepath.Dir(exe), "t07-device-host-wire-")
	if err != nil {
		t.Fatal("could not create a new temporary directory beside the owned Windows fixture")
	}
	state := filepath.Join(work, "owned-device-host-wire")
	config := filepath.Join(state, "fixture-config.json")
	t.Cleanup(func() {
		// Do not recursively remove unexpected files. Each planned path
		// was created under this one unique owned directory.
		for _, p := range []string{config, state, work} {
			if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
				t.Errorf("could not clean owned fixture path %s: %v", filepath.Base(p), err)
			}
		}
	})
	if err := os.Mkdir(state, 0700); err != nil {
		t.Fatal("could not create a dedicated Windows native state directory")
	}

	router, db := newHostAdmissionRouter(t)
	const owner, competitor int32 = 950, 951
	const competingKey = "tk_t07-owned-native-host-competitor"
	tokenID := seedHostAccount(t, db, owner, nativeDeviceWireKey, 3)
	if conflict {
		seedHostAccount(t, db, competitor, competingKey, 2)
	}
	var admissions, heartbeats atomic.Int64
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" {
			http.NotFound(w, r)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "POST " + nativeDeviceWireAdmission:
			admissions.Add(1)
		case "POST " + nativeDeviceWireHeartbeat:
			heartbeats.Add(1)
		case "GET " + nativeDeviceWireQuota:
		default:
			http.NotFound(w, r)
			return
		}
		router.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	client := server.Client() // the Go relay trusts only this fixture's test certificate
	client.Timeout = 5 * time.Second
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	call := func(key, method, path string, body []byte, status int) []byte {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, server.URL+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		res, err := client.Do(req)
		if err != nil {
			t.Fatalf("fixture %s %s: %v", method, path, err)
		}
		defer res.Body.Close()
		out, err := io.ReadAll(io.LimitReader(res.Body, 8193))
		if err != nil || len(out) > 8192 || res.StatusCode != status || res.TLS == nil || len(res.TLS.VerifiedChains) == 0 {
			t.Fatalf("fixture %s %s status=%d, want %d with a bounded verified TLS response", method, path, res.StatusCode, status)
		}
		return out
	}
	binding := func(account int32, count int) []entity.AccountDeviceBinding {
		t.Helper()
		var rows []entity.AccountDeviceBinding
		if err := db.Where("user_id = ?", account).Find(&rows).Error; err != nil || len(rows) != count {
			t.Fatalf("expected %d ordinary host rows, got %d: %v", count, len(rows), err)
		}
		return rows
	}
	quota := func(key string, used, sessions, devices int, id string) {
		t.Helper()
		data := call(key, http.MethodGet, nativeDeviceWireQuota, nil, http.StatusOK)
		var q struct {
			Used    int
			Devices []struct {
				DeviceID     string
				SessionCount int
			}
		}
		if err := json.Unmarshal(data, &q); err != nil || q.Used != used || len(q.Devices) != devices ||
			devices != 0 && (q.Devices[0].SessionCount != sessions || q.Devices[0].DeviceID != id) {
			t.Fatalf("fixture quota did not report %d used slots, %d sessions and %d devices", used, sessions, devices)
		}
	}
	report := func(raw []byte, host string, count int) []byte {
		t.Helper()
		var req struct {
			DeviceID string `json:"deviceId"`
			Count    *int   `json:"count"`
		}
		if !decodeNativeHostWireJSON(raw, &req) || req.DeviceID != host || req.Count == nil || *req.Count != count {
			t.Fatalf("native process did not send the expected explicit session count %d for the persisted host", count)
		}
		ack := call(nativeDeviceWireKey, http.MethodPost, nativeDeviceWireHeartbeat, raw, http.StatusNoContent)
		if len(ack) != 0 {
			t.Fatal("session acknowledgement must be empty 204")
		}
		return ack
	}

	quota(nativeDeviceWireKey, 0, 0, 0, "")
	binding(owner, 0)
	binding(competitor, 0)
	var host, instance string
	mode, expectedAdmissions := "--seed", int64(1)
	var occupied entity.AccountDeviceBinding
	if conflict {
		mode, expectedAdmissions = "--seed-conflict", 3 // one competing admission plus two native attempts
	}
	readCandidate := func(child *nativeDeviceWireChild, retried bool) (nativeDeviceWireCandidate, []byte) {
		t.Helper()
		raw := child.request("ADMISSION")
		var req nativeDeviceWireCandidate
		if !decodeNativeHostWireJSON(raw, &req) || !ordinaryLogUUID.MatchString(req.DeviceID) ||
			!ordinaryLogUUID.MatchString(req.ClientInstance) || req.ClientInstance == req.DeviceID {
			t.Fatal("native host admission did not generate distinct UUIDv4 for host and instance")
		}
		// The writer is parked at its transport seam. Read the exact
		// pending state before giving it a real acknowledgement.
		assertNativeHostWirePending(t, config, req, retried)
		return req, raw
	}
	checkAdmission := func(key, device string, raw []byte) []byte {
		t.Helper()
		ack := call(key, http.MethodPost, nativeDeviceWireAdmission, raw, http.StatusOK)
		var accepted struct {
			Admitted bool
			DeviceID string
		}
		if err := json.Unmarshal(ack, &accepted); err != nil || !accepted.Admitted || accepted.DeviceID != device {
			t.Fatal("real Gin did not confirm the designated fixture candidate")
		}
		return ack
	}
	firstPID := runNativeDeviceWireChild(t, ctx, exe, state, mode, "T07_HOST_SEED_OK", func(child *nativeDeviceWireChild) {
		req, raw := readCandidate(child, false)
		if conflict {
			// The candidate is not confirmed yet. Preoccupy its ID through
			// the actual ordinary admission API on the second synthetic
			// owner, then let Gin decide the original request normally.
			seed, err := json.Marshal(nativeDeviceWireCandidate{DeviceID: req.DeviceID, ClientInstance: "synthetic-competing-instance"})
			if err != nil {
				t.Fatal(err)
			}
			checkAdmission(competingKey, req.DeviceID, seed)
			occupied = binding(competitor, 1)[0]
			conflictBody := call(nativeDeviceWireKey, http.MethodPost, nativeDeviceWireAdmission, raw, http.StatusConflict)
			var denied struct{ Code string }
			if err := json.Unmarshal(conflictBody, &denied); err != nil || denied.Code != "DEVICE_ID_CONFLICT" ||
				!reflect.DeepEqual(occupied, binding(competitor, 1)[0]) {
				t.Fatal("real Gin did not return the exact competing-ownership refusal without changing its binding")
			}
			binding(owner, 0)
			child.reply(http.StatusConflict, conflictBody)
			second, secondRaw := readCandidate(child, true)
			if second.DeviceID == req.DeviceID || second.ClientInstance == req.ClientInstance {
				t.Fatal("native conflict did not rotate the device and instance exactly once")
			}
			req, raw = second, secondRaw
		}
		host, instance = req.DeviceID, req.ClientInstance
		child.reply(http.StatusOK, checkAdmission(nativeDeviceWireKey, host, raw))
		child.reply(http.StatusNoContent, report(child.request("HEARTBEAT"), host, 3))
	})
	quota(nativeDeviceWireKey, 3, 3, 1, host)
	seeded := binding(owner, 1)[0]
	if seeded.UserID != owner || seeded.TokenID != tokenID || seeded.DeviceID != host || seeded.ClientInstance != instance ||
		seeded.SessionCount != 3 || seeded.SessionReportedAt == nil || seeded.RevokedAt != nil {
		t.Fatal("native admission and heartbeat did not leave one live, durable fixture binding")
	}
	info, saved := readNativeHostWireState(t, state, config)
	assertNativeHostWireConfirmed(t, saved, host)
	secondPID := runNativeDeviceWireChild(t, ctx, exe, state, "--cold-close", "T07_HOST_COLD_OK", func(child *nativeDeviceWireChild) {
		// Read the existing confirmation in a different Windows process:
		// another admission frame is a regression, not recoverable here.
		child.reply(http.StatusNoContent, report(child.request("HEARTBEAT"), host, 0))
	})
	newInfo, kept := readNativeHostWireState(t, state, config)
	quota(nativeDeviceWireKey, 1, 0, 1, host)
	after := binding(owner, 1)[0]
	if conflict {
		quota(competingKey, 1, 0, 1, occupied.DeviceID)
		if occupied.DeviceID == host || !reflect.DeepEqual(occupied, binding(competitor, 1)[0]) {
			t.Fatal("native retry or cold close changed the competing owner's separate binding")
		}
	} else {
		binding(competitor, 0)
	}
	var total int64
	if err := db.Model(&entity.AccountDeviceBinding{}).Count(&total).Error; err != nil ||
		(conflict && total != 2) || (!conflict && total != 1) {
		t.Fatal("native lifecycle created an unexpected number of host rows")
	}
	if firstPID == secondPID || !os.SameFile(info, newInfo) || !info.ModTime().Equal(newInfo.ModTime()) ||
		!bytes.Equal(saved, kept) || admissions.Load() != expectedAdmissions || heartbeats.Load() != 2 ||
		after.ID != seeded.ID || after.TokenID != seeded.TokenID || after.DeviceID != host ||
		after.ClientInstance != instance || after.RevokedAt != nil || after.SessionCount != 0 ||
		after.SessionReportedAt == nil || after.SessionReportedAt.Before(*seeded.SessionReportedAt) {
		t.Fatal("cold closure changed the persisted host or issued an extra admission, or did not durably report zero")
	}
	// Fail here, before PASS, on anything that requires recursive cleanup.
	if err := os.Remove(config); err != nil {
		t.Fatalf("remove owned fixture config: %v", err)
	}
	if err := os.Remove(state); err != nil {
		t.Fatalf("remove empty owned state: %v", err)
	}
	if err := os.Remove(work); err != nil {
		t.Fatalf("remove empty owned fixture workdir: %v", err)
	}
	if conflict {
		t.Log("T07_NATIVE_DEVICE_WIRE MSVC x86 actual Gin 409→200; first unconfirmed, one replacement persisted, competing binding unchanged; cold close no admission, two empty 204, slots 3→1")
	} else {
		t.Log("T07_NATIVE_DEVICE_WIRE two MSVC x86 processes → verified Go HTTPS/Gin; one matching 200 admission, two empty 204 replies (3→0); config unchanged, slots 3→1, private scratch removed")
	}
}

type nativeDeviceWireCandidate struct {
	DeviceID       string `json:"deviceId"`
	ClientInstance string `json:"clientInstance"`
}

type nativeHostWireConfig struct {
	Settings map[string]json.RawMessage
	Pending  *struct {
		DeviceID       string
		ClientInstance string
		Retried        *bool
	} `json:"nativeDeviceAdmissionPending"`
	Confirmed *struct{ DeviceID string } `json:"nativeDeviceAdmissionConfirmed"`
}

func assertNativeHostWirePending(t *testing.T, config string, req nativeDeviceWireCandidate, retried bool) {
	t.Helper()
	_, raw := readNativeHostWireConfig(t, config)
	var cfg nativeHostWireConfig
	if json.Unmarshal(raw, &cfg) != nil || cfg.Confirmed != nil || cfg.Pending == nil ||
		cfg.Pending.DeviceID != req.DeviceID || cfg.Pending.ClientInstance != req.ClientInstance ||
		cfg.Pending.Retried == nil || *cfg.Pending.Retried != retried ||
		len(cfg.Settings["common.settings.device-id"]) != 0 || string(cfg.Settings["common.settings.fixture-keep"]) != "true" {
		t.Fatal("native candidate must remain pending until the matching service receipt")
	}
}

func assertNativeHostWireConfirmed(t *testing.T, raw []byte, host string) {
	t.Helper()
	var cfg nativeHostWireConfig
	var published string
	if json.Unmarshal(raw, &cfg) != nil || cfg.Pending != nil || cfg.Confirmed == nil || cfg.Confirmed.DeviceID != host ||
		json.Unmarshal(cfg.Settings["common.settings.device-id"], &published) != nil || published != host ||
		string(cfg.Settings["common.settings.fixture-keep"]) != "true" {
		t.Fatal("only the confirmed final native candidate may become the shared host setting")
	}
}

func readNativeHostWireState(t *testing.T, dir, config string) (os.FileInfo, []byte) {
	t.Helper()
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 || files[0].Name() != filepath.Base(config) {
		t.Fatal("expected only the one admitted host config in the private Windows fixture directory")
	}
	return readNativeHostWireConfig(t, config)
}

func readNativeHostWireConfig(t *testing.T, config string) (os.FileInfo, []byte) {
	t.Helper()
	info, err := os.Lstat(config)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > 65536 {
		t.Fatal("owned native host config was not a regular bounded file")
	}
	content, err := os.ReadFile(config)
	if err != nil || len(content) == 0 {
		t.Fatal("could not verify the durable native host config")
	}
	return info, content
}

func decodeNativeHostWireJSON(raw []byte, dest any) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	return d.Decode(dest) == nil && d.Decode(new(any)) == io.EOF
}

type nativeDeviceWireChild struct {
	t     *testing.T
	lines *bufio.Scanner
	in    io.Writer
}

func (c *nativeDeviceWireChild) request(op string) []byte {
	c.t.Helper()
	if !c.lines.Scan() {
		c.t.Fatalf("native process stopped before the expected %s request", op)
	}
	raw, ok := bytes.CutPrefix(c.lines.Bytes(), []byte("T07_HOST_REQUEST "+op+" "))
	if !ok || !json.Valid(raw) {
		c.t.Fatalf("unexpected native frame at the fixed %s step (contents intentionally omitted)", op)
	}
	return raw
}

func (c *nativeDeviceWireChild) reply(status int, body []byte) {
	c.t.Helper()
	if bytes.ContainsAny(body, "\r\n") || len(body) != 0 && !json.Valid(body) {
		c.t.Fatal("actual Gin fixture response did not fit the private pipe framing")
	}
	head := fmt.Sprintf("HTTP %d", status)
	if len(body) != 0 {
		head += " " + string(body)
	}
	if _, err := io.WriteString(c.in, head+"\n"); err != nil {
		c.t.Fatal("could not return the actual fixture response over the private pipe")
	}
}

func runNativeDeviceWireChild(t *testing.T, ctx context.Context, exe, work, mode, marker string, f func(*nativeDeviceWireChild)) int {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, mode)
	cmd.Dir = work
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waited := false
	defer func() {
		_ = in.Close()
		if !waited {
			cancel()
			_ = cmd.Wait()
		}
	}()
	if _, err := fmt.Fprintln(in, "TOKEN "+nativeDeviceWireKey); err != nil {
		t.Fatal("could not supply the synthetic account via the private pipe")
	}
	lines := bufio.NewScanner(out)
	lines.Buffer(make([]byte, 4096), 16<<10)
	f(&nativeDeviceWireChild{t: t, lines: lines, in: in})
	if !lines.Scan() || lines.Text() != marker {
		t.Fatalf("native process did not reach expected owned marker %s (no payloads logged)", marker)
	}
	_ = in.Close()
	if lines.Scan() || lines.Err() != nil {
		t.Fatal("native process emitted an unexpected frame")
	}
	err = cmd.Wait()
	waited = true
	if err != nil || stderr.Len() != 0 {
		t.Fatalf("native device fixture failed its own state checks (%v, diagnostic bytes=%d)", err, stderr.Len())
	}
	return cmd.Process.Pid
}
