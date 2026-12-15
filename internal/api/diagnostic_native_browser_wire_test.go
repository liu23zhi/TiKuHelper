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
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/internal/service"
)

const (
	nativeBrowserWireExe       = "T07_NATIVE_BROWSER_WIRE_EXE"
	nativeBrowserWireWorkspace = "T07_NATIVE_BROWSER_WIRE_WORKSPACE"
	nativeBrowserWireHost      = "816f4f9b-4142-4f6a-8efc-666ccdd665b0"
	nativeBrowserWireConfig    = `{"database":{"path":"t07-native-browser-wire.db"},"limit":{"enable":true,"duration":60,"requests":120}}`
)

// The first-party x86 process runs the ordinary production outbox and writes
// exact POST bodies at its test transport boundary. Only this Go relay knows
// the disposable Gin endpoint or its synthetic account. Real Gin replies are
// returned to the native outbox, with the first committed response for each
// browser discarded. This does not use a signed CRX, a browser, or WinHTTP.
func TestWindowsNativeBrowserReceiptWireFixture(t *testing.T) {
	exe := os.Getenv(nativeBrowserWireExe)
	if exe == "" {
		t.Skip("select the owned Windows native browser receipt fixture")
	}
	if runtime.GOOS != "linux" || !filepath.IsAbs(exe) || filepath.Base(exe) != "ordinary-native-batches.exe" {
		t.Fatal("select the absolute first-party Windows x86 fixture path from WSL")
	}
	if info, err := os.Lstat(exe); err != nil || !info.Mode().IsRegular() {
		t.Fatal("owned x86 fixture is not a regular file")
	}
	image, err := pe.Open(exe)
	if err != nil {
		t.Fatal("owned fixture is not a Windows executable")
	}
	_, pe32 := image.OptionalHeader.(*pe.OptionalHeader32)
	machine := image.Machine
	image.Close()
	if !pe32 || machine != pe.IMAGE_FILE_MACHINE_I386 {
		t.Fatal("owned fixture must be Windows PE32 x86")
	}
	if !t07IsolatedFixtureChild(t, nativeBrowserWireWorkspace, nativeBrowserWireConfig, "T07_NATIVE_BROWSER_WIRE ") {
		return
	}
	if err := os.Mkdir("logs", 0700); err != nil {
		t.Fatal(err)
	}
	router, db := newHostAdmissionRouter(t)
	const owner int32 = 945
	const key = "t07-synthetic-native-browser-wire"
	const base = "/api/extension-logs"
	const admission = "/api/user/device-admission"
	const upload = base + "/batches"
	const policy = base + "/receipt-policy"
	seedHostAccount(t, db, owner, key, 4)
	agreements := service.AgreementStore{DB: db, Scope: service.AgreementNativeBrowser}
	release := requireBuiltInAgreementRelease(t, db, service.AgreementNativeBrowser)
	_, proof, err := agreements.Enroll()
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !((r.Method == http.MethodPost && (r.URL.Path == upload || r.URL.Path == admission)) ||
			(r.Method == http.MethodGet && r.URL.Path == policy && r.URL.RawQuery == "mode=native_browser")) {
			http.NotFound(w, r)
			return
		}
		router.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	client := server.Client() // trust only this listener's fixture certificate
	client.Timeout = 5 * time.Second
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	call := func(method, path string, body []byte, want int) []byte {
		t.Helper()
		req, err := http.NewRequest(method, server.URL+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("X-Agreement-Device", proof)
		req.Header.Set("X-Client-Mode", service.AgreementNativeBrowser)
		res, err := client.Do(req)
		if err != nil {
			t.Fatalf("fixture %s %s: %v", method, path, err)
		}
		defer res.Body.Close()
		data, err := io.ReadAll(io.LimitReader(res.Body, (16<<10)+1))
		if err != nil || len(data) > 16<<10 || res.TLS == nil || len(res.TLS.VerifiedChains) == 0 ||
			res.StatusCode != want || (path != admission && res.Header.Get("Cache-Control") != "no-store") {
			t.Fatalf("fixture %s %s status=%d want=%d; verified TLS and bounded private response required", method, path, res.StatusCode, want)
		}
		return data
	}
	admitBody := []byte(fmt.Sprintf(`{"deviceId":%q,"clientInstance":"t07-owned-ordinary-host"}`, nativeBrowserWireHost))
	binding := func() entity.AccountDeviceBinding {
		t.Helper()
		var row entity.AccountDeviceBinding
		var n int64
		if err := db.Model(&entity.AccountDeviceBinding{}).Where("user_id = ?", owner).Count(&n).Error; err != nil || n != 1 {
			t.Fatal("expected exactly the one admitted synthetic host")
		}
		if err := db.Where("user_id = ? AND device_id = ? AND revoked_at IS NULL", owner, nativeBrowserWireHost).Take(&row).Error; err != nil {
			t.Fatal("fixture ordinary binding was not live")
		}
		if used, err := service.CountDevices(db, owner); err != nil || used != 1 {
			t.Fatal("fixture opened more than one ordinary host slot")
		}
		return row
	}
	var initialBinding entity.AccountDeviceBinding
	empty := func() {
		t.Helper()
		if _, err := os.Lstat("logs/client"); !os.IsNotExist(err) {
			t.Fatalf("policy read or denied batch created diagnostic storage: %v", err)
		}
	}
	policyPath := policy + "?mode=native_browser"
	if got := call(http.MethodGet, policyPath, nil, http.StatusOK); string(got) != `{"enabled":false,"transport":"receipt-v1"}` {
		t.Fatal("diagnostic policy enabled before consent")
	}
	empty()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "--bridge-native-browser-batches", nativeBrowserWireHost)
	toNative, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	fromNative, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var nativeErr bytes.Buffer
	cmd.Stderr = &nativeErr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the owned x86 fixture: %v", err)
	}
	var waited bool
	defer func() {
		if !waited {
			cancel()
			_ = cmd.Wait()
		}
	}()
	scan := bufio.NewScanner(fromNative)
	scan.Buffer(make([]byte, 4096), 16<<10)
	var packets [2]ordinaryBrowserPacket
	var requests, responses [2][]byte
	paths := make([]string, 2)
	snapshots := make([]ordinaryLogSnapshot, 2)
	for i := 0; i < 4; i++ {
		if !scan.Scan() {
			t.Fatalf("native fixture stopped before wire batch %d: %v", i+1, scan.Err())
		}
		raw := bytes.Clone(scan.Bytes())
		p := decodeNativeBrowserWireBatch(t, raw)
		slot := i / 2
		// The fixture emits this pending batch before waiting for an ACK.
		// Keep its exact bytes across DROP and the real retransmission.
		if i == 0 {
			if got := call(http.MethodPost, upload, raw, http.StatusForbidden); string(got) != `{"code":"diagnostic_disabled","enabled":false}` {
				t.Fatal("real Gin did not refuse native bytes before consent")
			}
			empty()
			var epoch int64
			decision, err := agreements.ApplyDecision(service.AgreementCredentials{Secret: proof, Authorization: "Bearer " + key, IP: "127.0.0.1"}, service.AgreementDecisionInput{
				Version: release.Version, ContentHash: service.AgreementContentHash(release.Body),
				Action: "accept", Epoch: &epoch, RequestID: "f5211f48-60da-49f8-bda4-93f619ce25bc",
			})
			if err != nil || !decision.Accepted || decision.ContentHash != service.NativeBrowserAgreementHash {
				t.Fatal("native browser did not receive a scoped decision", err)
			}
			call(http.MethodPost, admission, admitBody, http.StatusOK)
			initialBinding = binding()
			if got := call(http.MethodGet, policyPath, nil, http.StatusOK); string(got) != `{"enabled":true,"transport":"receipt-v1"}` {
				t.Fatal("receipt policy did not enable after explicit synthetic consent")
			}
			empty()
		}
		if i%2 == 0 {
			if i == 2 && (p.BrowserID == packets[0].BrowserID || p.LaunchID == packets[0].LaunchID ||
				p.BatchID == packets[0].BatchID || p.Entries[0].EventID == packets[0].Entries[0].EventID) {
				t.Fatal("native browser launches shared identity, event, or batch")
			}
			packets[slot], requests[slot] = p, raw
		} else if !bytes.Equal(raw, requests[slot]) {
			t.Fatal("retry changed the exact native browser POST bytes")
		}
		reply := call(http.MethodPost, upload, raw, http.StatusOK)
		type receipt struct {
			Scope  extensionlogs.Session `json:"scope"`
			Batch  string                `json:"batch_id"`
			Events []string              `json:"accepted_event_ids"`
		}
		var ack receipt
		if err := json.Unmarshal(reply, &ack); err != nil || ack.Scope != p.Session || ack.Batch != p.BatchID ||
			!reflect.DeepEqual(ack.Events, []string{p.Entries[0].EventID}) {
			t.Fatal("actual Gin did not acknowledge the exact native packet")
		}
		snapshot, path := nativeBrowserWireSnapshot(t, owner, p)
		if i%2 == 0 {
			snapshots[slot], paths[slot], responses[slot] = snapshot, path, reply
		} else if !bytes.Equal(reply, responses[slot]) || path != paths[slot] || !snapshots[slot].unchanged(snapshot) {
			t.Fatal("retry rewrote the corresponding native browser JSONL or receipt row")
		}
		if i%2 == 0 {
			// The journal and projection are already verified above. Give
			// the x86 sender no receipt until it offers the original batch.
			reply = []byte("DROP")
		}
		if _, err := toNative.Write(append(bytes.Clone(reply), '\n')); err != nil {
			t.Fatalf("return fixture result for batch %d: %v", i+1, err)
		}
	}
	if err := toNative.Close(); err != nil {
		t.Fatal(err)
	}
	if scan.Scan() || scan.Err() != nil {
		t.Fatal("owned native process produced an extra batch or malformed stdout")
	}
	err = cmd.Wait()
	waited = true
	if err != nil || nativeErr.Len() != 0 {
		t.Fatalf("owned native fixture did not confirm idle and both actual receipts: %v (stderr bytes=%d)", err, nativeErr.Len())
	}
	rows, next, err := extensionlogs.New("logs").ReadReceipts(ctx, extensionlogs.Filter{
		UserID: owner, Mode: extensionlogs.ModeBrowser, DeviceID: nativeBrowserWireHost,
	}, 5, "")
	if err != nil || next != "" || len(rows) != 2 || filepath.Dir(paths[0]) != filepath.Dir(paths[1]) || paths[0] == paths[1] {
		t.Fatal("native logs did not retain two different launch files under one masked ordinary host")
	}
	entries, err := os.ReadDir(filepath.Dir(paths[0]))
	if err != nil || len(entries) != 2 || !reflect.DeepEqual(initialBinding, binding()) {
		t.Fatal("native diagnostics created an extra file, binding, or ordinary device slot")
	}
	t.Log("T07_NATIVE_BROWSER_WIRE owned MSVC x86 → verified Go HTTPS/Gin → actual receipts: 4 accepted POSTs, 2 rows, 2 private files under one host; consent and replay verified")
}

func decodeNativeBrowserWireBatch(t *testing.T, raw []byte) ordinaryBrowserPacket {
	t.Helper()
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	var packet ordinaryBrowserPacket
	if err := d.Decode(&packet); err != nil || d.Decode(new(any)) != io.EOF ||
		packet.Mode != extensionlogs.ModeBrowser || packet.DeviceID != nativeBrowserWireHost || packet.Version != "6.3.0" ||
		!ordinaryLogUUID.MatchString(packet.BrowserID) || !ordinaryLogUUID.MatchString(packet.LaunchID) ||
		!ordinaryLogUUID.MatchString(packet.BatchID) || len(packet.Entries) != 1 {
		t.Fatal("owned x86 process did not emit one ordinary native browser batch")
	}
	entry := packet.Entries[0]
	if _, err := time.Parse("2006-01-02T15:04:05.000Z", entry.Time); err != nil || entry.EventSeq != 1 ||
		entry.Event != "extension.ready" || entry.Level != "info" || !ordinaryLogUUID.MatchString(entry.EventID) {
		t.Fatal("native browser-ready event lost its timestamp or identity")
	}
	return packet
}

func nativeBrowserWireSnapshot(t *testing.T, owner int32, p ordinaryBrowserPacket) (ordinaryLogSnapshot, string) {
	t.Helper()
	rows, next, err := extensionlogs.New("logs").ReadReceipts(context.Background(), extensionlogs.Filter{
		UserID: owner, Mode: p.Mode, DeviceID: p.DeviceID, BrowserID: p.BrowserID, LaunchID: p.LaunchID,
	}, 5, "")
	if err != nil || next != "" || len(rows) != 1 {
		t.Fatal("each native launch must persist exactly one event")
	}
	row := rows[0]
	if row.Mode != p.Mode || row.UserID != owner || row.LaunchID != p.LaunchID || row.Version != p.Version ||
		row.Time != p.Entries[0].Time || row.Event != p.Entries[0].Event || !diagnosticRestartMask.MatchString(row.DeviceID) ||
		!diagnosticRestartMask.MatchString(row.BrowserID) {
		t.Fatal("native launch timestamps or pseudonymized scope did not survive the journal")
	}
	if _, err := time.Parse(time.RFC3339Nano, row.ReceivedAt); err != nil {
		t.Fatal("native launch did not preserve the server receive clock")
	}
	dh, bh := strings.TrimPrefix(row.DeviceID, "h:"), strings.TrimPrefix(row.BrowserID, "h:")
	name := filepath.Join(ordinaryBrowserViewDir, "Multi-browser_mode", "h"+dh,
		fmt.Sprintf("receipt_u%d_m%s_dh%s_bh%s_s%s_p00000001.jsonl", owner, row.Mode, dh, bh, row.LaunchID))
	info, data, err := readPrivateOrdinaryLogFile(name)
	if err != nil || !bytes.HasSuffix(data, []byte("\n")) || !reflect.DeepEqual(parseRestartDiagnosticRows(t, data), rows) {
		t.Fatal("native projected JSONL did not match the cold receipt scope")
	}
	return ordinaryLogSnapshot{rows, data, info}, name
}
