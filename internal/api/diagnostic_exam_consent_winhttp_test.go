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
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/controller"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/internal/middleware"
	"github.com/itihey/tikuAdapter/internal/registry/manager"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/util"
	"gorm.io/gorm"
)

const (
	winHTTPFixtureExe       = "T07_WINHTTP_FIXTURE_EXE"
	winHTTPFixtureTLS       = "T07_WINHTTP_FIXTURE_TLS_DIR"
	winHTTPFixtureWorkspace = "T07_WINHTTP_FIXTURE_WORKSPACE"
	winHTTPFixtureConfig    = `{"database":{"path":"t07-winhttp-fixture.db"},"limit":{"enable":true,"duration":60,"requests":120}}`
)

func winHTTPFixtureChild(t *testing.T) bool {
	return t07IsolatedFixtureChild(t, winHTTPFixtureWorkspace, winHTTPFixtureConfig, "T07_WINHTTP_STAGE ")
}

func t07IsolatedFixtureChild(t *testing.T, workspaceKey, fixtureConfig, traceMarker string) bool {
	t.Helper()
	if dir := os.Getenv(workspaceKey); dir != "" {
		cwd, err := os.Getwd()
		entries, listErr := os.ReadDir(".")
		if err != nil || !strings.EqualFold(cwd, dir) || !filepath.IsAbs(dir) || listErr != nil ||
			len(entries) != 1 || entries[0].Name() != "config.yaml" || !entries[0].Type().IsRegular() || os.Getenv("SQL_DSN") != "" ||
			os.Getenv("TIKU_TICKET_ATTACHMENT_KEY") != "" || os.Getenv("TIKU_REFUND_PROOF_KEY") != "" {
			t.Fatal("T07 fixture requires a fresh, private SQLite workspace")
		}
		if config, err := os.ReadFile("config.yaml"); err != nil || string(config) != fixtureConfig {
			t.Fatal("T07 fixture requires its fixed SQLite configuration")
		}
		return true
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(fixtureConfig), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 110*time.Second)
	defer cancel()
	child := t07FixtureCommand(ctx, t.Name(), dir, workspaceKey)
	out, err := child.CombinedOutput()
	if err != nil {
		t.Fatalf("private T07 fixture: %v\n%s", err, out)
	}
	for _, line := range strings.Split(string(out), "\n") {
		if strings.Contains(line, traceMarker) {
			t.Log(strings.TrimSpace(line))
		}
	}
	return false
}

func t07FixtureCommand(ctx context.Context, testName, dir, workspaceKey string) *exec.Cmd {
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^"+testName+"$", "-test.timeout=90s", "-test.v")
	child.Dir = dir
	for _, env := range os.Environ() {
		key, _, _ := strings.Cut(env, "=")
		key = strings.ToUpper(key)
		if strings.HasPrefix(key, "TIKU_") || strings.HasPrefix(key, "EXTENSION_") || key == "JWT_SECRET" || key == "SQL_DSN" {
			continue
		}
		child.Env = append(child.Env, env)
	}
	child.Env = append(child.Env, workspaceKey+"="+dir, "SQL_DSN=", "TIKU_APP_MODE=production",
		"TIKU_ADMIN_PASSWORD=T07WinHTTPOwnedFixture246!", "JWT_SECRET=T07WinHTTPOwnedSession246!ABC",
		"EXTENSION_UPDATE_ENABLED=false", "EXTENSION_EDGE_ID=", "EXTENSION_CHROME_ID=")
	return child
}

// TestExamDiagnosticConsentWinHTTPFixture is opt-in. It does not install a CA,
// change host/network settings, start a launcher, or touch a deployed server.
// The client must be built from ChaoXing-Plus/scripts/ci/t07-winhttp. Use Windows
// or WSL interoperability for the rejection control. Trusted mode needs WSL
// (the journal enforces POSIX file permissions), loopback forwarding, and a
// Windows test runner that already trusts the supplied test CA.
func TestExamDiagnosticConsentWinHTTPFixture(t *testing.T) {
	exe := os.Getenv(winHTTPFixtureExe)
	if exe == "" {
		t.Skip("native WinHTTP fixture not selected")
	}
	runExamDiagnosticConsentWindowsFixture(t, exe, false, false)
}

func runExamDiagnosticConsentWindowsFixture(t *testing.T, exe string, ownedPipe, coldRestart bool) {
	runExamDiagnosticConsentFixture(t, exe, ownedPipe, coldRestart, "")
}

// The explicit runner is a private Wine wrapper for this test only. The PE32
// child uses its existing relay stubs; it never makes a network connection.
func TestD16OwnedLauncherPrivateRelayFixture(t *testing.T) {
	exe, runner := os.Getenv("T07_D16_VISIBLE_EXE"), os.Getenv("T07_D16_WINE_RUNNER")
	if exe == "" && runner == "" {
		t.Skip("D16 isolated Wine relay not selected")
	}
	if runtime.GOOS != "linux" || !filepath.IsAbs(exe) || filepath.Base(exe) != "t07-winhttp-client.exe" ||
		!filepath.IsAbs(runner) {
		t.Fatal("select an absolute PE32 fixture and an absolute private Linux Wine runner")
	}
	if info, err := os.Lstat(exe); err != nil || !info.Mode().IsRegular() {
		t.Fatal("D16 native fixture must be a regular file")
	}
	if info, err := os.Lstat(runner); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0100 == 0 {
		t.Fatal("D16 private Wine runner must be a regular owner-executable file")
	}
	f, err := pe.Open(exe)
	if err != nil {
		t.Fatal("could not open D16 native fixture PE header")
	}
	_, pe32 := f.OptionalHeader.(*pe.OptionalHeader32)
	machine := f.Machine
	_ = f.Close()
	if !pe32 || machine != pe.IMAGE_FILE_MACHINE_I386 {
		t.Fatal("D16 native fixture must be Windows PE32 x86")
	}
	runExamDiagnosticConsentFixture(t, exe, true, false, runner)
}

// seedD16EnrollmentCollision instruments only this child process's private SQLite
// store. Substitute the occupied ID on the first INSERT, not its error; SQLite
// must report the actual constraint. Leave the second random candidate untouched.
func seedD16EnrollmentCollision(t *testing.T, db *gorm.DB, ownerID int32) func(nativeExamPipeBatch) {
	t.Helper()
	const occupied = "d1600000-0000-4000-8000-000000000001"
	const host = "d1600000-0000-4000-8000-000000000002"
	existing := entity.AgreementDevice{ID: occupied, SecretHash: strings.Repeat("b", 64),
		UserID: &ownerID, ClientKind: service.ClientKindExamClient}
	if err := db.Create(&existing).Error; err != nil {
		t.Fatal("could not seed the occupied diagnostic installation")
	}
	now := time.Now().UTC().Truncate(time.Second)
	ordinary := []entity.AccountDeviceBinding{
		{UserID: ownerID, DeviceID: occupied, DeviceLabel: "D16 ordinary extension", LastSeenAt: now},
		{UserID: ownerID, DeviceID: host, DeviceLabel: "D16 ordinary EXE host", LastSeenAt: now,
			SessionCount: 2, SessionReportedAt: &now},
	}
	if err := db.Create(&ordinary).Error; err != nil {
		t.Fatal("could not seed the ordinary extension and EXE controls")
	}
	readBindings := func() []entity.AccountDeviceBinding {
		t.Helper()
		var rows []entity.AccountDeviceBinding
		if err := db.Order("id").Find(&rows).Error; err != nil || len(rows) != 2 {
			t.Fatal("D16 must keep exactly its two ordinary control bindings")
		}
		if slots, err := service.CountDevices(db, ownerID); err != nil || slots != 3 {
			t.Fatal("D16 must keep one extension and two EXE slots")
		}
		return rows
	}
	baseline := readBindings()
	var mu sync.Mutex
	var candidates []entity.AgreementDevice
	const callback = "test:d16-enrollment-collision"
	if err := db.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		row, ok := tx.Statement.Dest.(*entity.AgreementDevice)
		if !ok {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		candidates = append(candidates, *row)
		if len(candidates) == 1 {
			row.ID = occupied
		}
	}); err != nil {
		t.Fatal("could not instrument the first private SQLite enrollment insert")
	}
	t.Cleanup(func() {
		if err := db.Callback().Create().Remove(callback); err != nil {
			t.Error("could not remove the private D16 enrollment callback")
		}
	})
	return func(batch nativeExamPipeBatch) {
		t.Helper()
		mu.Lock()
		attempts := slices.Clone(candidates)
		mu.Unlock()
		if len(attempts) != 2 {
			t.Fatalf("expected exactly two private SQLite inserts after one unissued ID collision, got %d", len(attempts))
		}
		first, final := attempts[0], attempts[1]
		for _, candidate := range attempts {
			if !ordinaryLogUUID.MatchString(candidate.ID) || candidate.UserID != nil || candidate.ClientKind != service.ClientKindUnknown {
				t.Fatal("provider did not allocate a fresh unbound UUIDv4 candidate")
			}
		}
		if first.ID == final.ID || first.SecretHash == final.SecretHash || final.ID != batch.DeviceID ||
			final.ID == occupied || final.ID == host || batch.LaunchID == occupied || batch.LaunchID == host ||
			batch.LaunchID == first.ID || batch.LaunchID == final.ID {
			t.Fatal("diagnostic installation, launch, or ordinary identity was reused across scopes")
		}
		var stored []entity.AgreementDevice
		if err := db.Find(&stored).Error; err != nil || len(stored) != 2 || !slices.ContainsFunc(stored, func(d entity.AgreementDevice) bool {
			return reflect.DeepEqual(d, existing)
		}) || !slices.ContainsFunc(stored, func(d entity.AgreementDevice) bool {
			return d.ID == final.ID && d.SecretHash == final.SecretHash &&
				d.ClientKind == service.ClientKindExamClient && d.UserID != nil && *d.UserID == ownerID
		}) {
			t.Fatal("only the final installation may be published; the existing installation must remain intact")
		}
		if !reflect.DeepEqual(baseline, readBindings()) {
			t.Fatal("ordinary extension or EXE binding changed during diagnostic enrollment")
		}
		if _, err := os.Lstat(filepath.Join("logs", "client", "Browser_extensions")); !os.IsNotExist(err) {
			t.Fatal("exam diagnostic created an ordinary browser log directory")
		}
		warning, err := os.ReadFile(filepath.Join("logs", "Tiku-warning.txt"))
		const reason = "agreement enrollment: unissued installation ID collision; retry once"
		if err != nil || bytes.Count(warning, []byte(reason)) != 1 || bytes.Contains(warning, []byte("retry exhausted")) {
			t.Fatal("provider did not record the single retry reason")
		}
		for _, value := range []string{occupied, first.ID, final.ID, first.SecretHash, final.SecretHash, "agd_"} {
			if bytes.Contains(warning, []byte(value)) {
				t.Fatal("private warning disclosed enrollment identifiers or proofs")
			}
		}
		t.Log("T07_D16_VISIBLE_PIPE identity: one HTTPS enrollment, two real SQLite INSERT attempts, only the new UUIDv4 issued; retry reason recorded; ordinary extension and EXE bindings and three slots unchanged")
	}
}

func runExamDiagnosticConsentFixture(t *testing.T, exe string, ownedPipe, coldRestart bool, wineRunner string) {
	t.Helper()
	d16Visible := wineRunner != ""
	if (runtime.GOOS != "windows" && runtime.GOOS != "linux") || !filepath.IsAbs(exe) ||
		!strings.EqualFold(filepath.Ext(exe), ".exe") || runtime.GOOS == "windows" && len(filepath.VolumeName(exe)) != 2 {
		t.Fatal("set the fixture to an absolute, local Windows client path accessible from Windows or WSL")
	}
	if ownedPipe {
		workspace, marker := nativeExamPipeWorkspace, "T07_EXAM_PIPE_STAGE "
		if d16Visible {
			workspace, marker = "T07_D16_VISIBLE_PIPE_WORKSPACE", "T07_D16_VISIBLE_PIPE "
		}
		if !t07IsolatedFixtureChild(t, workspace, winHTTPFixtureConfig, marker) {
			return
		}
		// The receipt journal and cold JSONL views need an owner-only root.
		// Create it before the ordinary logger also initializes this path.
		if err := os.Mkdir("logs", 0700); err != nil {
			t.Fatal(err)
		}
	} else if !winHTTPFixtureChild(t) {
		return
	}
	const loopback, fixtureDomain, ownerID = "127.0.0.1", "t07-owned-winhttp.example.com", int32(941)
	const decisionPath, enrollPath, noticePath = "/api/agreements/decisions", "/api/agreements/devices", "/api/agreements/current"
	const policyPath, batchPath, ownerPath = "/api/extension-logs/receipt-policy", "/api/extension-logs/batches", "/api/user/diagnostic-agreements"
	launchID := firstOwnedExamWireIDs.launch
	mode := "--expect-untrusted"
	var clientHellos atomic.Int64
	serverTLS := &tls.Config{MinVersion: tls.VersionTLS12, GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
		clientHellos.Add(1)
		return nil, nil
	}}
	roots := x509.NewCertPool()
	if ownedPipe {
		mode = "--consent-pipe"
		if d16Visible {
			mode = "--d16-visible-pipe"
		}
	} else if dir := os.Getenv(winHTTPFixtureTLS); dir != "" {
		if runtime.GOOS != "linux" {
			t.Fatal("trusted fixture needs the provider on WSL with a private POSIX journal directory")
		}
		if !filepath.IsAbs(dir) {
			t.Fatal("trusted TLS fixture directory must be absolute")
		}
		pair, err := tls.LoadX509KeyPair(filepath.Join(dir, "server.pem"), filepath.Join(dir, "server-key.pem"))
		if err != nil {
			t.Fatal("trusted fixture requires a matching server certificate and key")
		}
		leaf, err := x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			t.Fatal("trusted fixture requires a valid server leaf certificate")
		}
		ca, err := os.ReadFile(filepath.Join(dir, "ca.pem"))
		if err != nil || !roots.AppendCertsFromPEM(ca) {
			t.Fatal("trusted fixture requires its isolated test CA")
		}
		// Validate the same chain that the private Go owner client will see
		// before starting the provider or sending a lease to WinHTTP.
		intermediates := x509.NewCertPool()
		for _, der := range pair.Certificate[1:] {
			cert, err := x509.ParseCertificate(der)
			if err != nil {
				t.Fatal("trusted fixture supplied an invalid server intermediate")
			}
			intermediates.AddCert(cert)
		}
		if _, err := leaf.Verify(x509.VerifyOptions{
			Roots: roots, Intermediates: intermediates, DNSName: loopback,
			KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		}); err != nil {
			t.Fatal("trusted fixture could not verify the loopback TLS chain under its isolated test CA")
		}
		pair.Leaf = leaf
		serverTLS.Certificates = []tls.Certificate{pair}
		mode = "--trusted"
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
	if err := service.ConfigureSiteHosts([]string{loopback}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.ConfigureSiteHosts(nil) })
	seedHostAccount(t, db, ownerID, "synthetic-t07-winhttp-only", 4)
	owner := entity.User{ID: ownerID}
	if err := db.Model(&owner).Update("balance", 100).Error; err != nil {
		t.Fatal(err)
	}
	version, err := service.UploadScriptVersionWithDB(db, entity.User{ID: 1, Role: "admin"},
		"synthetic-t07-winhttp", "fixture.exe", []byte("MZfixture"), true)
	if err != nil {
		t.Fatal(err)
	}
	script, err := service.CreateUserScriptWithDB(db, owner, service.CreateUserScriptInput{
		Name: "synthetic WinHTTP consent", BaseDomain: fixtureDomain, VersionID: version.ID, SkipOwnerBindingCheck: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	exchange, err := service.IssueScriptExchangeTokenWithDB(db, owner, script.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	ticket, err := service.ExchangeScriptTokenWithDB(db, exchange.ShortCode, exchange.Token)
	if err != nil {
		t.Fatal(err)
	}
	identity := strings.Repeat("81", 32)
	lease, err := service.ActivateLeasedScriptRunSessionWithDB(db, script.ShortCode, ticket.ActivationToken, identity, loopback, 5)
	if err != nil {
		t.Fatal(err)
	}
	agreement := service.AgreementStore{DB: db}
	draft, err := agreement.SaveDraft(0, 0, service.ApprovedDiagnosticAgreementTemplate())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := agreement.Publish(draft.ID, draft.Revision); err != nil {
		t.Fatal(err)
	}
	var before entity.ScriptRunSession
	if err := db.Where("script_id = ?", script.ID).Take(&before).Error; err != nil {
		t.Fatal(err)
	}
	var verifyD16Identity func(nativeExamPipeBatch)
	if d16Visible {
		verifyD16Identity = seedD16EnrollmentCollision(t, db, ownerID)
	}
	var beforeBusiness nativeExamPipeBusiness
	if ownedPipe {
		beforeBusiness = readNativeExamPipeBusiness(t, db, ownerID)
	}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(controller.ScriptHostBoundary(db), controller.AgreementSourcePolicy(nil, false))
	SetAPIRouter(router)
	var d16BatchRouter *gin.Engine
	if d16Visible {
		// Separate private route binding; SetAPIRouter and its generic
		// handler are not modified by the visible diagnostic fixture.
		d16BatchRouter = gin.New()
		d16BatchRouter.Use(controller.ScriptHostBoundary(db), controller.AgreementSourcePolicy(nil, false))
		d16BatchRouter.POST(batchPath, middleware.BodyLimit(nativeExamPipeLimit), controller.DiagnosticOwnedReadinessBatchHandler)
	}
	listener, err := net.Listen("tcp4", loopback+":0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	var requests, unexpected, enrollments, batches, enabledPolicy, disabledPolicy atomic.Int64
	authority := listener.Addr().String()
	endpoint := func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Host != authority {
			unexpected.Add(1)
			http.NotFound(w, r)
			return
		}
		key := r.Method + " " + r.URL.Path
		switch key {
		case "POST " + enrollPath:
			enrollments.Add(1)
		case "GET " + noticePath, "GET " + decisionPath, "POST " + decisionPath,
			"GET " + ownerPath, "POST " + ownerPath + "/withdraw":
		case "GET " + policyPath:
			// Confirm denial is from the real policy route, not from a broken
			// response or a native transport/parse error after withdrawal.
			result := httptest.NewRecorder()
			router.ServeHTTP(result, r)
			var response struct {
				Enabled   *bool  `json:"enabled"`
				Transport string `json:"transport"`
			}
			if result.Code != http.StatusOK || result.Header().Get("Cache-Control") != "no-store" ||
				json.Unmarshal(result.Body.Bytes(), &response) != nil || response.Enabled == nil || response.Transport != "receipt-v1" {
				unexpected.Add(1)
			} else if *response.Enabled {
				enabledPolicy.Add(1)
			} else {
				disabledPolicy.Add(1)
			}
			for name, values := range result.Header() {
				w.Header()[name] = slices.Clone(values)
			}
			w.WriteHeader(result.Code)
			_, _ = result.Body.WriteTo(w)
			return
		case "POST " + batchPath:
			batches.Add(1)
			if d16BatchRouter != nil {
				d16BatchRouter.ServeHTTP(w, r)
				return
			}
		default:
			unexpected.Add(1)
			http.NotFound(w, r)
			return
		}
		router.ServeHTTP(w, r)
	}
	server := &httptest.Server{Listener: listener, TLS: serverTLS,
		Config: &http.Server{Handler: http.HandlerFunc(endpoint), ReadHeaderTimeout: 5 * time.Second}}
	server.StartTLS()
	t.Cleanup(server.Close)
	if ownedPipe {
		// Only the relay and its HTTP clients trust this loopback cert.
		// The Windows child uses pipes, not Schannel or WinHTTP.
		roots.AddCert(server.Certificate())
	}
	if _, err := os.Stat("logs/client"); !os.IsNotExist(err) {
		t.Fatalf("fresh fixture already has diagnostic files: %v", err)
	}
	timeout := 50 * time.Second
	if d16Visible {
		timeout = 70 * time.Second // allow startup in a fresh private Wine prefix
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var client *exec.Cmd
	if d16Visible {
		client = exec.CommandContext(ctx, wineRunner, exe, mode)
		// The runner owns its fresh prefix and private display; it never
		// inherits the host HOME, system proxy or service configuration.
		client.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8"}
	} else {
		client = exec.CommandContext(ctx, exe, mode)
	}
	var nativeStderr bytes.Buffer
	client.Stderr = &nativeStderr
	input, err := client.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := client.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Start(); err != nil {
		t.Fatal(err)
	}
	waited := false
	defer func() {
		_ = input.Close()
		if !waited {
			cancel()
			_ = client.Wait()
		}
		for _, line := range strings.Fields(nativeStderr.String()) {
			if strings.HasPrefix(line, "T07_FIXTURE_") && len(line) <= 80 &&
				strings.IndexFunc(line, func(c rune) bool { return !(c == '_' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') }) < 0 {
				t.Log(line)
			}
		}
	}()
	if _, err := fmt.Fprintf(input, "%d %s %s %s\n", listener.Addr().(*net.TCPAddr).Port,
		lease.Token, identity, lease.ExpiresAt.UTC().Format(time.RFC3339)); err != nil {
		t.Fatal("could not pass the fixture lease over its private pipe")
	}
	lines := bufio.NewScanner(stdout)
	expect := func(marker string) {
		t.Helper()
		if !lines.Scan() || lines.Text() != marker {
			t.Fatalf("native fixture did not reach stage %s (no client payloads logged)", marker)
		}
	}
	readD16Projection := func(batch nativeExamPipeBatch) ordinaryLogSnapshot {
		t.Helper()
		cold := extensionlogs.New("logs")
		rows, next, err := cold.ReadReceipts(ctx, extensionlogs.Filter{Mode: extensionlogs.ModeExam}, 5, "")
		if err != nil || next != "" || len(rows) != 1 || rows[0].LaunchID != batch.LaunchID || rows[0].UserID != ownerID ||
			rows[0].Event != batch.Entries[0].Event || rows[0].Level != batch.Entries[0].Level {
			t.Fatalf("private D16 journal must keep exactly its one accepted readiness event: %d, %v", len(rows), err)
		}
		byInstallation, next, err := cold.ReadReceipts(ctx, extensionlogs.Filter{
			UserID: ownerID, Mode: extensionlogs.ModeExam, DeviceID: batch.DeviceID, LaunchID: batch.LaunchID,
		}, 5, "")
		if err != nil || next != "" || !reflect.DeepEqual(rows, byInstallation) {
			t.Fatal("D16 cold receipt was not isolated to the released installation and launch")
		}
		return assertNativeExamPipeProjection(t, batch, rows, 1)
	}
	var nativeBatch nativeExamPipeBatch
	var d16First ordinaryLogSnapshot
	if mode == "--expect-untrusted" {
		expect("T07_UNTRUSTED_OK")
	} else if d16Visible {
		relay := newNativeExamPipeRelay(t, ctx, server.URL, roots, lines, input, lease.Token, identity)
		nativeBatch = relay.runD16Visible(func() {
			if _, err := os.Lstat("logs/client"); !os.IsNotExist(err) {
				t.Fatal("reviewing the first-party notice produced diagnostic storage")
			}
		}, func(first nativeExamPipeBatch) {
			d16First = readD16Projection(first)
		})
	} else if ownedPipe {
		relay := newNativeExamPipeRelay(t, ctx, server.URL, roots, lines, input, lease.Token, identity)
		nativeBatch = relay.run(firstOwnedExamWireIDs, func() {
			if _, err := os.Lstat("logs/client"); !os.IsNotExist(err) {
				t.Fatal("reading the first notice produced diagnostic storage")
			}
		}, func() {
			if batches.Load() != 1 || enabledPolicy.Load() != 1 || disabledPolicy.Load() != 1 {
				t.Fatal("actual consent and native submission did not precede the owner withdrawal")
			}
			withdrawWinHTTPFixtureAsOwner(t, server.URL, roots, db, ownerID, ownerPath)
		})
	} else {
		expect("T07_READY_FOR_OWNER_WITHDRAWAL")
		if batches.Load() != 1 || enabledPolicy.Load() != 1 || disabledPolicy.Load() != 0 {
			t.Fatal("review or explicit accept did not yield exactly one diagnostic upload")
		}
		withdrawWinHTTPFixtureAsOwner(t, server.URL, roots, db, ownerID, ownerPath)
		if _, err := io.WriteString(input, "OWNER_WITHDRAWN\n"); err != nil {
			t.Fatal("native fixture did not receive owner withdrawal notification")
		}
		expect("T07_OWNER_WITHDRAWAL_OK")
	}
	_ = input.Close()
	if lines.Scan() || lines.Err() != nil {
		t.Fatal("native fixture emitted unexpected output")
	}
	err = client.Wait()
	waited = true
	if err != nil || unexpected.Load() != 0 {
		t.Fatalf("native fixture failed or contacted a non-fixture route: %v", err)
	}
	var firstFile ordinaryLogSnapshot
	if mode == "--expect-untrusted" {
		if clientHellos.Load() != 1 || requests.Load() != 0 {
			t.Fatalf("untrusted fixture requires one observed handshake and zero Gin requests (got %d / %d)", clientHellos.Load(), requests.Load())
		}
		if _, err := os.Stat("logs/client"); !os.IsNotExist(err) {
			t.Fatalf("the failed TLS handshake created diagnostic files: %v", err)
		}
		t.Log("T07_WINHTTP_STAGE INVALID_CA; TLS ClientHello=1; Gin requests=0; diagnostic files=0")
	} else if d16Visible {
		if requests.Load() != 12 || batches.Load() != 3 || enabledPolicy.Load() != 2 || disabledPolicy.Load() != 2 {
			t.Fatalf("expected two byte-identical submissions and one denied replay, got requests=%d batches=%d policy=%d/%d",
				requests.Load(), batches.Load(), enabledPolicy.Load(), disabledPolicy.Load())
		}
		if !d16First.unchanged(readD16Projection(nativeBatch)) {
			t.Fatal("D16 replay or withdrawal changed the first committed receipt or projection")
		}
		if enrollments.Load() != 1 {
			t.Fatal("the native window must enroll once; only the provider may retry the unissued candidate")
		}
		verifyD16Identity(nativeBatch)
		if beforeBusiness != readNativeExamPipeBusiness(t, db, ownerID) || beforeBusiness.bindings != 2 {
			t.Fatal("D16 visible diagnostic relay changed ordinary bindings, balances or billing")
		}
		t.Log("T07_D16_VISIBLE_PIPE Wine HWND review/accept/send/withdraw; real strict Gin HTTPS; two exact submissions, one private JSONL, withdrawn replay denied; ordinary business and lease unchanged")
	} else {
		wantDisabled := int64(2)
		if ownedPipe {
			wantDisabled++ // the relay independently checked the reviewed-but-not-accepted state
		}
		if batches.Load() != 1 || enabledPolicy.Load() != 1 || disabledPolicy.Load() != wantDisabled {
			t.Fatal("owner withdrawal did not block both subsequent upload attempts")
		}
		cold := extensionlogs.New("logs")
		rows, _, err := cold.ReadReceipts(ctx, extensionlogs.Filter{UserID: ownerID, Mode: extensionlogs.ModeExam, LaunchID: launchID}, 5, "")
		if err != nil || len(rows) != 1 || rows[0].Event != "sync.success" {
			t.Fatalf("cold diagnostic store did not contain exactly the fixed pre-withdrawal event: %d, %v", len(rows), err)
		}
		if ownedPipe {
			firstFile = assertNativeExamPipeProjection(t, nativeBatch, rows, 1)
			if requests.Load() != 12 || beforeBusiness != readNativeExamPipeBusiness(t, db, ownerID) || beforeBusiness.bindings != 0 {
				t.Fatal("owned relay changed business state or made unexpected requests")
			}
			t.Log("T07_EXAM_PIPE_STAGE reviewed and not accepted: zero batches; explicit accept: one native batch and one private JSONL; owner withdrawal: two disabled policies, zero further batches")
		} else {
			t.Log("T07_WINHTTP_STAGE trusted; one durable fixed event; account withdrawal stopped later native attempts")
		}
	}
	var after entity.ScriptRunSession
	if err := db.Where("script_id = ?", script.ID).Take(&after).Error; err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("the diagnostic test changed the underlying runtime lease")
	}
	if coldRestart {
		second := openOwnedExamNextFixtureLease(t, db, owner, script, ticket.LaunchOrigin, lease.Token, identity, loopback, before.ID)
		secondBusiness := readNativeExamPipeBusiness(t, db, ownerID)
		checkCount := func(want int) []extensionlogs.DiagnosticReceiptRow {
			t.Helper()
			rows, next, err := extensionlogs.New("logs").ReadReceipts(ctx,
				extensionlogs.Filter{UserID: ownerID, Mode: extensionlogs.ModeExam}, 5, "")
			if err != nil || next != "" || len(rows) != want {
				t.Fatalf("owned exam journal did not contain %d distinct accepted records: %v", want, err)
			}
			return rows
		}
		one := func(packet nativeExamPipeBatch) []extensionlogs.DiagnosticReceiptRow {
			t.Helper()
			rows, next, err := extensionlogs.New("logs").ReadReceipts(ctx, extensionlogs.Filter{
				UserID: ownerID, Mode: extensionlogs.ModeExam, DeviceID: packet.DeviceID, LaunchID: packet.LaunchID,
			}, 5, "")
			if err != nil || next != "" || len(rows) != 1 {
				t.Fatal("private native installation and launch did not recover their own receipt")
			}
			return rows
		}
		secondBatch, pid := runOwnedExamPipeColdChild(t, ctx, exe, listener.Addr().(*net.TCPAddr).Port,
			server.URL, roots, second, func() {
				checkCount(1)
				same := assertNativeExamPipeProjection(t, nativeBatch, one(nativeBatch), 1)
				if !firstFile.unchanged(same) || batches.Load() != 1 || enabledPolicy.Load() != 1 || disabledPolicy.Load() != 4 {
					t.Fatal("second native review created or changed the first accepted log before explicit consent")
				}
			}, func() {
				if batches.Load() != 2 || enabledPolicy.Load() != 2 || disabledPolicy.Load() != 4 {
					t.Fatal("second native acceptance did not produce exactly one independent batch")
				}
				withdrawWinHTTPFixtureAsOwner(t, server.URL, roots, db, ownerID, ownerPath)
			})
		if pid == client.Process.Pid || nativeBatch.DeviceID == secondBatch.DeviceID ||
			nativeBatch.LaunchID == secondBatch.LaunchID || nativeBatch.BatchID == secondBatch.BatchID {
			t.Fatal("independent owned processes did not get distinct installation and launch identities")
		}
		checkCount(2)
		reopenedFirst := assertNativeExamPipeProjection(t, nativeBatch, one(nativeBatch), 2)
		assertNativeExamPipeProjection(t, secondBatch, one(secondBatch), 2)
		cross, _, err := extensionlogs.New("logs").ReadReceipts(ctx, extensionlogs.Filter{
			UserID: ownerID, Mode: extensionlogs.ModeExam, DeviceID: nativeBatch.DeviceID, LaunchID: secondBatch.LaunchID,
		}, 5, "")
		var stillSecond entity.ScriptRunSession
		leaseErr := db.First(&stillSecond, second.row.ID).Error
		if !firstFile.unchanged(reopenedFirst) || err != nil || len(cross) != 0 ||
			leaseErr != nil || !reflect.DeepEqual(stillSecond, second.row) ||
			requests.Load() != 24 || unexpected.Load() != 0 || batches.Load() != 2 ||
			enabledPolicy.Load() != 2 || disabledPolicy.Load() != 6 ||
			secondBusiness != readNativeExamPipeBusiness(t, db, ownerID) || secondBusiness.bindings != 0 {
			t.Fatal("second native cycle rewrote the first log, changed the lease or ordinary business state, or crossed scope")
		}
		t.Log("T07_EXAM_PIPE_STAGE cold restart: two sequential PE32 processes, fresh lease on same script after return, two owner-private files, first unchanged, both withdrawals stopped subsequent batches")
	}
}

func withdrawWinHTTPFixtureAsOwner(t *testing.T, origin string, roots *x509.CertPool, db *gorm.DB, ownerID int32, path string) {
	t.Helper()
	var owner entity.User
	if err := db.First(&owner, ownerID).Error; err != nil {
		t.Fatal(err)
	}
	session := util.GenerateJwtForUserSession(owner.ID, owner.Password, owner.LoginSessionID)
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	call := func(method, relative string, payload []byte, want int) []byte {
		t.Helper()
		req, err := http.NewRequest(method, origin+relative, bytes.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(&http.Cookie{Name: "tiku_token", Value: session})
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
		if err != nil || res.StatusCode != want || res.TLS == nil || len(res.TLS.VerifiedChains) == 0 {
			t.Fatalf("independently authenticated owner route returned %d, want %d", res.StatusCode, want)
		}
		return body
	}
	var list service.OwnerExamConsentList
	if err := json.Unmarshal(call(http.MethodGet, path, nil, http.StatusOK), &list); err != nil ||
		list.More || len(list.Items) != 1 || list.Items[0].Epoch != 1 || list.Items[0].ConsentRef == "" {
		t.Fatal("account did not see the single accepted native installation")
	}
	payload, err := json.Marshal(map[string]any{"consentRef": list.Items[0].ConsentRef, "epoch": list.Items[0].Epoch})
	if err != nil {
		t.Fatal(err)
	}
	if body := call(http.MethodPost, path+"/withdraw", payload, http.StatusNoContent); len(body) != 0 {
		t.Fatal("account withdrawal must return the empty acknowledgement")
	}
	list = service.OwnerExamConsentList{}
	if err := json.Unmarshal(call(http.MethodGet, path, nil, http.StatusOK), &list); err != nil || list.More || len(list.Items) != 0 {
		t.Fatal("withdrawn native installation must no longer appear in the account list")
	}
}
