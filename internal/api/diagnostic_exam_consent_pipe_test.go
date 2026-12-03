package api

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"debug/pe"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"gorm.io/gorm"
)

const (
	nativeExamPipeExe       = "T07_OWNED_EXAM_PIPE_EXE"
	nativeExamPipeWorkspace = "T07_OWNED_EXAM_PIPE_WORKSPACE"
	nativeExamPipePolicy    = "/api/extension-logs/receipt-policy?mode=native_exam"
	nativeExamPipeLimit     = 64 << 10
)

// Only the first-party standalone consent component runs in the x86 child.
// A private pipe replaces its fixture transport; only this WSL relay opens
// verified loopback HTTPS, never the Windows child. Preserve the separate
// WinHTTP negative/positive test, and never count this as Schannel coverage.
func TestExamDiagnosticConsentNativePipeFixture(t *testing.T) {
	runOwnedExamPipeFixture(t, nativeExamPipeExe, false)
}

// Requires the independently opted-in native binary that supports the second
// fixed scenario; older single-run fixture binaries remain supported above.
func TestExamDiagnosticConsentNativePipeColdRestartFixture(t *testing.T) {
	runOwnedExamPipeFixture(t, "T07_OWNED_EXAM_PIPE_COLD_EXE", true)
}

func runOwnedExamPipeFixture(t *testing.T, env string, coldRestart bool) {
	t.Helper()
	exe := os.Getenv(env)
	if exe == "" {
		t.Skip("owned native exam pipe fixture not selected")
	}
	if runtime.GOOS != "linux" || !filepath.IsAbs(exe) || filepath.Base(exe) != "t07-winhttp-client.exe" {
		t.Fatal("select the absolute first-party x86 fixture path from WSL")
	}
	if info, err := os.Lstat(exe); err != nil || !info.Mode().IsRegular() {
		t.Fatal("owned x86 fixture must be a regular Windows executable")
	}
	f, err := pe.Open(exe)
	if err != nil {
		t.Fatal("could not read the owned executable's PE header")
	}
	_, pe32 := f.OptionalHeader.(*pe.OptionalHeader32)
	machine := f.Machine
	f.Close()
	if !pe32 || machine != pe.IMAGE_FILE_MACHINE_I386 {
		t.Fatal("owned fixture must be Windows PE32 x86")
	}
	runExamDiagnosticConsentWindowsFixture(t, exe, true, coldRestart)
}

type nativeExamPipeRelay struct {
	t               *testing.T
	ctx             context.Context
	client          *http.Client
	origin          string
	lines           *bufio.Scanner
	input           io.Writer
	token, identity string
	proof, deviceID string
}

type nativeExamPipeBatch struct {
	extensionlogs.Session
	extensionlogs.ReceiptBatch
}

func newNativeExamPipeRelay(t *testing.T, ctx context.Context, origin string, roots *x509.CertPool,
	lines *bufio.Scanner, input io.Writer, token, identity string,
) *nativeExamPipeRelay {
	t.Helper()
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}
	t.Cleanup(transport.CloseIdleConnections)
	lines.Buffer(make([]byte, 4096), nativeExamPipeLimit)
	return &nativeExamPipeRelay{
		t: t, ctx: ctx, origin: origin, lines: lines, input: input, token: token, identity: identity,
		client: &http.Client{Transport: transport, Timeout: 5 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
}

func (r *nativeExamPipeRelay) call(method, path string, body []byte, want int, identified bool) []byte {
	r.t.Helper()
	req, err := http.NewRequestWithContext(r.ctx, method, r.origin+path, bytes.NewReader(body))
	if err != nil {
		r.t.Fatal("could not construct the fixed loopback request")
	}
	if identified {
		req.Header.Set("Authorization", "Bearer "+r.token)
		req.Header.Set("X-Script-Identity", r.identity)
		req.Header.Set("X-Agreement-Device", r.proof)
	}
	if len(body) != 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := r.client.Do(req)
	if err != nil {
		r.t.Fatalf("isolated relay %s %s failed verified HTTPS: %v", method, path, err)
	}
	defer res.Body.Close()
	out, err := io.ReadAll(io.LimitReader(res.Body, nativeExamPipeLimit+1))
	if err != nil || len(out) > nativeExamPipeLimit || res.TLS == nil || len(res.TLS.VerifiedChains) == 0 ||
		res.StatusCode != want || res.Header.Get("Cache-Control") != "no-store" || !json.Valid(out) || bytes.ContainsAny(out, "\r\n") {
		r.t.Fatalf("isolated relay %s %s status=%d, want=%d and a private single-line JSON HTTPS response", method, path, res.StatusCode, want)
	}
	return out
}

func (r *nativeExamPipeRelay) request(op string, bodyExpected bool) []byte {
	r.t.Helper()
	if !r.lines.Scan() {
		r.t.Fatalf("owned x86 process stopped before the expected %s request", op)
	}
	got, body, has := bytes.Cut(r.lines.Bytes(), []byte(" "))
	name, payload, hasPayload := bytes.Cut(body, []byte(" "))
	if !has || string(got) != "T07_PIPE_REQUEST" || string(name) != op ||
		hasPayload != bodyExpected || bodyExpected && (!json.Valid(payload) || len(payload) > 1024) {
		r.t.Fatalf("unexpected owned x86 frame at fixed %s step (contents intentionally omitted)", op)
	}
	return payload
}

func (r *nativeExamPipeRelay) respond(code int, body []byte) {
	r.t.Helper()
	if _, err := fmt.Fprintf(r.input, "HTTP %d %s\n", code, body); err != nil {
		r.t.Fatal("could not return the actual bounded Gin response over the private pipe")
	}
}

func (r *nativeExamPipeRelay) marker(want string) {
	r.t.Helper()
	if !r.lines.Scan() || r.lines.Text() != want {
		r.t.Fatalf("owned native exam test did not reach %s (contents intentionally omitted)", want)
	}
}

func (r *nativeExamPipeRelay) signal(value string) {
	r.t.Helper()
	if _, err := fmt.Fprintln(r.input, value); err != nil {
		r.t.Fatal("could not continue the fixed native fixture stage")
	}
}

func (r *nativeExamPipeRelay) policy(want bool) []byte {
	r.t.Helper()
	body := r.call(http.MethodGet, nativeExamPipePolicy, nil, http.StatusOK, true)
	var response struct {
		Enabled   *bool  `json:"enabled"`
		Transport string `json:"transport"`
	}
	if err := json.Unmarshal(body, &response); err != nil || response.Enabled == nil ||
		*response.Enabled != want || response.Transport != "receipt-v1" {
		r.t.Fatalf("actual native exam provider policy did not equal enabled=%t", want)
	}
	return body
}

type ownedExamWireIDs struct{ launch, batch, event string }

var firstOwnedExamWireIDs = ownedExamWireIDs{
	"81111111-1111-4111-8111-111111111111", "82222222-2222-4222-8222-222222222222", "83333333-3333-4333-8333-333333333333",
}

var secondOwnedExamWireIDs = ownedExamWireIDs{
	"91111111-1111-4111-8111-111111111111", "92222222-2222-4222-8222-222222222222", "93333333-3333-4333-8333-333333333333",
}

func (r *nativeExamPipeRelay) run(ids ownedExamWireIDs, beforeAccept, ownerWithdraw func()) nativeExamPipeBatch {
	r.t.Helper()
	r.request("ENROLL", false)
	enroll := r.call(http.MethodPost, "/api/agreements/devices", nil, http.StatusCreated, false)
	var enrollment struct {
		DeviceID string `json:"deviceId"`
		Proof    string `json:"deviceCredential"`
	}
	if err := json.Unmarshal(enroll, &enrollment); err != nil || !ordinaryLogUUID.MatchString(enrollment.DeviceID) ||
		!strings.HasPrefix(enrollment.Proof, "agd_") || len(enrollment.Proof) != 47 {
		r.t.Fatal("native fixture enrollment did not receive one separate installation")
	}
	r.deviceID, r.proof = enrollment.DeviceID, enrollment.Proof
	r.respond(http.StatusCreated, enroll)
	r.request("STATUS", false)
	r.respond(http.StatusOK, r.call(http.MethodGet, "/api/agreements/decisions", nil, http.StatusOK, true))
	r.request("NOTICE", false)
	r.respond(http.StatusOK, r.call(http.MethodGet, "/api/agreements/current?version=v1.0", nil, http.StatusOK, true))
	r.marker("T07_NOTICE_REVIEWED")
	r.policy(false) // real provider independently confirms reading has not conferred consent
	beforeAccept()
	r.signal("ACCEPT")
	decision := r.request("DECISION", true)
	var accept struct {
		Version     string `json:"version"`
		ContentHash string `json:"content_hash"`
		Epoch       int64  `json:"epoch"`
		RequestID   string `json:"request_id"`
		Action      string `json:"action"`
	}
	if err := json.Unmarshal(decision, &accept); err != nil || accept.Action != "accept" || accept.Version != "v1.0" ||
		accept.Epoch != 0 || len(accept.ContentHash) != 64 || accept.RequestID != "86666666-6666-4666-8666-666666666666" {
		r.t.Fatal("native decision did not represent the separate fixed accept action")
	}
	r.respond(http.StatusOK, r.call(http.MethodPost, "/api/agreements/decisions", decision, http.StatusOK, true))
	r.request("POLICY", false)
	r.respond(http.StatusOK, r.policy(true))
	raw := r.request("BATCH", true)
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	var packet nativeExamPipeBatch
	if err := d.Decode(&packet); err != nil || d.Decode(new(any)) != io.EOF ||
		packet.Mode != extensionlogs.ModeExam || packet.Version != "6.3.0" ||
		packet.DeviceID != r.deviceID || packet.BrowserID != "" ||
		packet.LaunchID != ids.launch || packet.BatchID != ids.batch ||
		len(packet.Entries) != 1 || packet.Entries[0].EventID != ids.event ||
		packet.Entries[0].EventSeq != 1 || packet.Entries[0].Event != "sync.success" || packet.Entries[0].Level != "info" {
		r.t.Fatal("native component did not issue only the fixed diagnostic event for its own installation")
	}
	if _, err := time.Parse("2006-01-02T15:04:05.000Z", packet.Entries[0].Time); err != nil {
		r.t.Fatal("native diagnostic packet lost its event clock")
	}
	r.respond(http.StatusOK, r.call(http.MethodPost, "/api/extension-logs/batches", raw, http.StatusOK, true))
	r.marker("T07_READY_FOR_OWNER_WITHDRAWAL") // the native component validated the actual receipt
	ownerWithdraw()
	r.signal("OWNER_WITHDRAWN")
	for range 2 {
		r.request("POLICY", false)
		r.respond(http.StatusOK, r.policy(false))
	}
	r.marker("T07_OWNER_WITHDRAWAL_OK")
	return packet
}

type nativeExamPipeBusiness struct {
	bindings, billing int64
	balance           float64
}

func readNativeExamPipeBusiness(t *testing.T, db *gorm.DB, id int32) nativeExamPipeBusiness {
	t.Helper()
	var before nativeExamPipeBusiness
	if err := db.Model(&entity.AccountDeviceBinding{}).Count(&before.bindings).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&entity.BillingRecord{}).Count(&before.billing).Error; err != nil {
		t.Fatal(err)
	}
	var user entity.User
	if err := db.First(&user, id).Error; err != nil {
		t.Fatal(err)
	}
	before.balance = user.Balance
	return before
}

func assertNativeExamPipeProjection(t *testing.T, batch nativeExamPipeBatch, rows []extensionlogs.DiagnosticReceiptRow, total int) ordinaryLogSnapshot {
	t.Helper()
	row := rows[0]
	if row.Mode != batch.Mode || row.LaunchID != batch.LaunchID || row.BrowserID != "" ||
		row.Time != batch.Entries[0].Time || !diagnosticRestartMask.MatchString(row.DeviceID) {
		t.Fatal("native exam JSONL lost its isolated launch, installation or event clock")
	}
	if _, err := time.Parse(time.RFC3339Nano, row.ReceivedAt); err != nil {
		t.Fatal("native exam receipt did not expose the server receive clock")
	}
	dir := "logs/client/Exam_Client_Injection"
	files, err := os.ReadDir(dir)
	dh := strings.TrimPrefix(row.DeviceID, "h:")
	want := fmt.Sprintf("receipt_u%d_m%s_dh%s_s%s_p00000001.jsonl", row.UserID, row.Mode, dh, row.LaunchID)
	if err != nil || len(files) != total {
		t.Fatalf("expected %d owner-private native exam projections", total)
	}
	info, contents, err := readPrivateOrdinaryLogFile(filepath.Join(dir, want))
	if err != nil || !bytes.HasSuffix(contents, []byte("\n")) || !reflect.DeepEqual(parseRestartDiagnosticRows(t, contents), rows) {
		t.Fatal("exam JSONL and cold SQLite read differed after account withdrawal")
	}
	return ordinaryLogSnapshot{rows: rows, data: contents, info: info}
}
