package api

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/controller"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/internal/registry/manager"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/util"
)

const (
	modeRestartDir   = "T07_MODE_RESTART_WORKSPACE"
	modeRestartPhase = "T07_MODE_RESTART_PHASE"
	modeRestartDB    = "t07-restart-fixture.db"
	modeRestartDSN   = "sqlite:" + modeRestartDB
	modeRestartProof = "t07-restart-observation.json"
	modeAdminList    = "/api/admin/extension-logs/receipts"
	modeAdminExport  = modeAdminList + "/export"
)

type diagnosticModeRestartScope struct {
	Owner int32
	Raw   extensionlogs.Session
	Rows  []extensionlogs.DiagnosticReceiptRow
}

type diagnosticModeRestartProof struct {
	WriterPID              int
	Primary, Other         int32
	Scopes                 []diagnosticModeRestartScope
	Ordered                []extensionlogs.DiagnosticReceiptRow
	OldCursor, OldSnapshot string
}

var diagnosticRestartMask = regexp.MustCompile(`^h:[0-9a-f]{64}$`)

// The writer and reader are distinct, synchronous child processes. Neither
// uses a real client or server. The reader starts the actual manager and Gin
// HTTPS routes on the writer's disposable disk, without reseeding anything.
func TestDiagnosticThreeModeColdHTTPRestart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("receipt journals require a private POSIX filesystem")
	}
	switch phase := os.Getenv(modeRestartPhase); phase {
	case "":
		dir := filepath.Join(t.TempDir(), "private-service")
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 80*time.Second)
		defer cancel()
		for _, stage := range []string{"write", "restart"} {
			command := t07FixtureCommand(ctx, t.Name(), dir, modeRestartDir, modeRestartDSN)
			command.Env = append(command.Env, modeRestartPhase+"="+stage)
			out, err := command.CombinedOutput() // Run and fully reap writer before starting reader.
			if err != nil {
				t.Fatalf("private %s process: %v\n%s", stage, err, out)
			}
			var verified bool
			for _, line := range strings.Split(string(out), "\n") {
				if strings.Contains(line, "T07_MODE_RESTART clock ") {
					t.Log(strings.TrimSpace(line))
				}
				if strings.Contains(line, "T07_MODE_RESTART "+stage+" ") {
					verified = true
					t.Log(strings.TrimSpace(line))
				}
			}
			if !verified {
				t.Fatalf("process exited without proving stage %s", stage)
			}
		}
	case "write":
		checkDiagnosticRestartWorkspace(t, true)
		proof := writeDiagnosticModeFixtures(t, true)
		payload, err := json.Marshal(proof)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(modeRestartProof, payload, 0600); err != nil {
			t.Fatal(err)
		}
		t.Logf("T07_MODE_RESTART write scopes=%d rows=%d; generated original cursor and snapshot", len(proof.Scopes), len(proof.Ordered))
	case "restart":
		checkDiagnosticRestartWorkspace(t, false)
		payload, err := os.ReadFile(modeRestartProof)
		var proof diagnosticModeRestartProof
		if err != nil || json.Unmarshal(payload, &proof) != nil || proof.WriterPID <= 0 || proof.WriterPID == os.Getpid() ||
			proof.Primary <= 0 || proof.Other <= 0 || proof.Primary == proof.Other || len(proof.Scopes) != modeFixtureScopes+1 || len(proof.Ordered) != modeRestartRowCount ||
			proof.OldCursor == "" || proof.OldSnapshot == "" {
			t.Fatal("fresh process did not receive the preceding writer's scope observation")
		}
		for _, scope := range proof.Scopes {
			wantRows := modeFixtureEvents
			if scope.Owner == proof.Other {
				wantRows = 1
			}
			if scope.Owner != proof.Primary && scope.Owner != proof.Other || !extensionlogs.KnownMode(scope.Raw.Mode) ||
				!ordinaryLogUUID.MatchString(scope.Raw.LaunchID) || len(scope.Rows) != wantRows ||
				!diagnosticRestartMask.MatchString(scope.Rows[0].DeviceID) ||
				(scope.Raw.Mode == extensionlogs.ModeBrowser && !diagnosticRestartMask.MatchString(scope.Rows[0].BrowserID)) {
				t.Fatal("invalid recorded scope in isolated restart fixture")
			}
		}
		readDiagnosticModeAfterRestart(t, proof)
	default:
		t.Fatal("unknown private service restart stage")
	}
}

func checkDiagnosticRestartWorkspace(t *testing.T, fresh bool) {
	t.Helper()
	cwd, err := os.Getwd()
	root, statErr := os.Lstat(".")
	entries, listErr := os.ReadDir(".")
	if err != nil || !filepath.IsAbs(cwd) || cwd != os.Getenv(modeRestartDir) || statErr != nil || !root.IsDir() ||
		root.Mode().Perm() != 0700 || listErr != nil || os.Getenv("SQL_DSN") != modeRestartDSN ||
		os.Getenv("TIKU_TICKET_ATTACHMENT_KEY") != "" || os.Getenv("TIKU_REFUND_PROOF_KEY") != "" {
		t.Fatal("three-mode restart requires a private SQLite fixture workspace")
	}
	if fresh && len(entries) != 0 {
		t.Fatal("restart writer requires an empty private workspace")
	}
	for _, entry := range entries {
		if entry.Type()&os.ModeSymlink != 0 || strings.HasPrefix(strings.ToLower(entry.Name()), "config.") {
			t.Fatal("unexpected file in private restart fixture")
		}
	}
	if !fresh {
		for _, name := range []string{modeRestartDB, modeRestartProof} {
			st, err := os.Lstat(name)
			if err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
				t.Fatal("writer did not leave a regular, nonempty private fixture file")
			}
		}
		st, err := os.Lstat(modeRestartProof)
		if err != nil || st.Mode().Perm() != 0600 || st.Size() > 64<<10 {
			t.Fatal("invalid restart scope observation")
		}
	}
}

func readDiagnosticModeAfterRestart(t *testing.T, proof diagnosticModeRestartProof) {
	t.Helper()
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
	var admin, owner entity.User
	if err := db.First(&admin, 1).Error; err != nil || admin.Role != "admin" {
		t.Fatal("reader did not find the persisted fixture administrator")
	}
	if err := db.First(&owner, proof.Primary).Error; err != nil || owner.Role != "user" {
		t.Fatal("reader did not find the persisted non-admin fixture user")
	}
	adminToken := util.GenerateJwtForUserSession(admin.ID, admin.Password, admin.LoginSessionID)
	ownerToken := util.GenerateJwtForUserSession(owner.ID, owner.Password, owner.LoginSessionID)
	if err := service.ConfigureSiteHosts([]string{"127.0.0.1"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.ConfigureSiteHosts(nil) })
	gin.SetMode(gin.TestMode)
	router := gin.New()
	if err := router.SetTrustedProxies(nil); err != nil {
		t.Fatal(err)
	}
	router.Use(controller.ScriptHostBoundary(db), controller.AgreementSourcePolicy(nil, false))
	SetAPIRouter(router)
	signWebUIForTest(t, router, admin.ID, adminToken)
	signWebUIForTest(t, router, owner.ID, ownerToken)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	endpoint := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || r.Host != listener.Addr().String() || r.Method != http.MethodGet ||
			(r.URL.Path != modeAdminList && r.URL.Path != modeAdminExport) {
			http.NotFound(w, r)
			return
		}
		router.ServeHTTP(w, r)
	})
	server := &httptest.Server{Listener: listener, Config: &http.Server{Handler: endpoint, ReadHeaderTimeout: 5 * time.Second}}
	server.StartTLS()
	t.Cleanup(server.Close)
	origin, err := url.Parse(server.URL)
	if err != nil || origin.Scheme != "https" || origin.Hostname() != "127.0.0.1" {
		t.Fatal("fresh read service did not bind on IPv4 loopback HTTPS")
	}
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}
	t.Cleanup(transport.CloseIdleConnections)
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	get := func(path string, params url.Values, token string, want int) ([]byte, http.Header) {
		t.Helper()
		endpoint := *origin
		endpoint.Path, endpoint.RawQuery = path, params.Encode()
		req, err := http.NewRequest(http.MethodGet, endpoint.String(), nil)
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, err := io.ReadAll(io.LimitReader(res.Body, (64<<10)+1))
		if err != nil || len(body) > 64<<10 || res.StatusCode != want || res.TLS == nil || len(res.TLS.VerifiedChains) == 0 ||
			res.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("cold admin route %s returned %d, want %d (verified TLS and no-store required)", path, res.StatusCode, want)
		}
		for _, s := range proof.Scopes {
			if bytes.Contains(body, []byte(s.Raw.DeviceID)) || (s.Raw.BrowserID != "" && bytes.Contains(body, []byte(s.Raw.BrowserID))) {
				t.Fatal("cold receipt read exposed a raw device or browser key")
			}
		}
		for _, key := range []string{`"event_id"`, `"batch_id"`, `"deviceCredential"`, `"authorization"`} {
			if bytes.Contains(body, []byte(key)) {
				t.Fatal("cold receipt read exposed a wire identifier or credential field")
			}
		}
		return body, res.Header
	}
	for _, path := range []string{modeAdminList, modeAdminExport} {
		get(path, nil, "", http.StatusUnauthorized)
		get(path, nil, ownerToken, http.StatusForbidden)
	}
	reject := func(path, param, value, code string, status int) {
		t.Helper()
		body, _ := get(path, url.Values{param: {value}}, adminToken, status)
		var response struct{ Code string }
		if json.Unmarshal(body, &response) != nil || response.Code != code {
			t.Fatalf("cold admin API did not return the expected %s decision", code)
		}
	}
	reject(modeAdminList, "cursor", proof.OldCursor, "diagnostic_cursor_expired", http.StatusGone)
	reject(modeAdminExport, "snapshot", proof.OldSnapshot, "diagnostic_cursor_expired", http.StatusGone)
	list := func(params url.Values) extensionlogs.UnifiedDiagnosticPage {
		t.Helper()
		body, _ := get(modeAdminList, params, adminToken, http.StatusOK)
		var page extensionlogs.UnifiedDiagnosticPage
		if err := json.Unmarshal(body, &page); err != nil || page.Snapshot == "" {
			t.Fatal("cold admin list did not issue a fresh snapshot")
		}
		return page
	}
	var pageRows []extensionlogs.DiagnosticReceiptRow
	var cursor, snapshot string
	const pageSize = 3
	for i := 0; i < (modeRestartRowCount+pageSize-1)/pageSize; i++ {
		query := url.Values{"limit": {strconv.Itoa(pageSize)}}
		if cursor != "" {
			query.Set("cursor", cursor)
		}
		page := list(query)
		if i == 0 {
			snapshot = page.Snapshot
		}
		pageRows = append(pageRows, page.Entries...)
		cursor = page.Next
		if cursor == "" {
			break
		}
	}
	if cursor != "" || !reflect.DeepEqual(pageRows, proof.Ordered) {
		t.Fatal("cold admin pagination did not recover the original order and all events")
	}
	for i, row := range pageRows {
		if _, err := time.Parse(time.RFC3339Nano, row.ReceivedAt); err != nil || (i > 0 && row.Time < pageRows[i-1].Time) {
			t.Fatal("cold admin read lost a server clock or event-time order")
		}
	}
	export, headers := get(modeAdminExport, url.Values{"snapshot": {snapshot}}, adminToken, http.StatusOK)
	if !strings.Contains(headers.Get("Content-Type"), "application/x-ndjson") || !bytes.HasSuffix(export, []byte("\n")) {
		t.Fatal("cold export has an invalid NDJSON content type or framing")
	}
	if !reflect.DeepEqual(parseRestartDiagnosticRows(t, export), pageRows) {
		t.Fatal("fresh admin NDJSON export does not match all cold pages in order")
	}
	var other entity.User
	if err := db.First(&other, proof.Other).Error; err != nil || other.Username == "" || owner.Username == "" {
		t.Fatal("missing persisted diagnostic fixture usernames")
	}
	assertDiagnosticModeRestartFilters(t, proof, list, map[int32]string{owner.ID: owner.Username, other.ID: other.Username})
	for _, mode := range []string{extensionlogs.ModeExtension, extensionlogs.ModeExam} {
		body, _ := get(modeAdminList, url.Values{"mode": {mode}, "browser_id": {proof.Scopes[1].Raw.BrowserID}}, adminToken, http.StatusBadRequest)
		var response struct{ Code string }
		if json.Unmarshal(body, &response) != nil || response.Code != "invalid_filter" {
			t.Fatal("cold admin accepted a browser filter for a mode without browsers")
		}
	}
	assertDiagnosticModeRestartFiles(t, proof)
	t.Logf("T07_MODE_RESTART restart new manager and verified HTTPS; all 3 modes, %d scopes, %d rows; clocks, paging, export and JSONL agree; old tokens expired", len(proof.Scopes), len(pageRows))
}

func parseRestartDiagnosticRows(t *testing.T, data []byte) []extensionlogs.DiagnosticReceiptRow {
	t.Helper()
	var rows []extensionlogs.DiagnosticReceiptRow
	scan := bufio.NewScanner(bytes.NewReader(data))
	for scan.Scan() {
		var row extensionlogs.DiagnosticReceiptRow
		d := json.NewDecoder(bytes.NewReader(scan.Bytes()))
		d.DisallowUnknownFields()
		if err := d.Decode(&row); err != nil {
			t.Fatal("private diagnostic NDJSON record did not match the public shape")
		}
		if err := d.Decode(new(any)); err != io.EOF {
			t.Fatal("private diagnostic NDJSON row has trailing content")
		}
		rows = append(rows, row)
	}
	if err := scan.Err(); err != nil {
		t.Fatal(err)
	}
	return rows
}

func restartOwnerQuery(owner int32) url.Values {
	return url.Values{"user_id": {strconv.Itoa(int(owner))}}
}

func assertDiagnosticModeRestartFilters(t *testing.T, proof diagnosticModeRestartProof, list func(url.Values) extensionlogs.UnifiedDiagnosticPage, names map[int32]string) {
	t.Helper()
	for _, scope := range proof.Scopes {
		// Preserve the writer's original rows for the private-file check below.
		want := slices.Clone(scope.Rows)
		for i := range want {
			if want[i].UserID != scope.Owner || want[i].Username != "" {
				t.Fatal("unexpected owner or username in the persisted receipt")
			}
			want[i].Username = names[scope.Owner]
		}
		raw := restartOwnerQuery(scope.Owner)
		raw.Set("mode", scope.Raw.Mode)
		raw.Set("device_id", scope.Raw.DeviceID)
		if scope.Raw.BrowserID != "" {
			raw.Set("browser_id", scope.Raw.BrowserID)
		}
		raw.Set("launch_id", strings.ToUpper(scope.Raw.LaunchID))
		if got := list(raw); !reflect.DeepEqual(got.Entries, want) || got.Next != "" {
			t.Fatalf("raw filters did not recover their exact writer scope for %s", scope.Raw.Mode)
		}
		raw.Set("device_id", scope.Rows[0].DeviceID)
		if scope.Raw.BrowserID != "" {
			raw.Set("browser_id", scope.Rows[0].BrowserID)
		}
		raw.Set("launch_id", scope.Raw.LaunchID)
		if got := list(raw); !reflect.DeepEqual(got.Entries, want) || got.Next != "" {
			t.Fatalf("masked filters did not recover their exact writer scope for %s", scope.Raw.Mode)
		}
	}
	primary := strconv.Itoa(int(proof.Primary))
	other := strconv.Itoa(int(proof.Other))
	ordinary, browserA, browserBCold, exam := proof.Scopes[0].Raw, proof.Scopes[1].Raw, proof.Scopes[3].Raw, proof.Scopes[4].Raw
	for _, fx := range []struct {
		label string
		query url.Values
		count int
	}{
		{"primary", url.Values{"user_id": {primary}}, modeFixtureScopes * modeFixtureEvents},
		{"ordinary", url.Values{"user_id": {primary}, "mode": {extensionlogs.ModeExtension}}, modeFixtureEvents},
		{"browser", url.Values{"user_id": {primary}, "mode": {extensionlogs.ModeBrowser}}, 3 * modeFixtureEvents},
		{"exam", url.Values{"user_id": {primary}, "mode": {extensionlogs.ModeExam}}, modeFixtureEvents},
		{"shared device", url.Values{"user_id": {primary}, "device_id": {ordinary.DeviceID}}, 4 * modeFixtureEvents},
		{"shared launch", url.Values{"user_id": {primary}, "launch_id": {ordinary.LaunchID}}, 4 * modeFixtureEvents},
		{"browser across launches", url.Values{"user_id": {primary}, "mode": {extensionlogs.ModeBrowser}, "browser_id": {browserBCold.BrowserID}}, 2 * modeFixtureEvents},
		{"another account same keys", url.Values{"user_id": {other}, "mode": {extensionlogs.ModeExtension}, "device_id": {ordinary.DeviceID}, "launch_id": {ordinary.LaunchID}}, 1},
		{"wrong browser/launch pair", url.Values{"user_id": {primary}, "mode": {extensionlogs.ModeBrowser}, "browser_id": {browserA.BrowserID}, "launch_id": {browserBCold.LaunchID}}, 0},
		{"ordinary device not exam", url.Values{"user_id": {primary}, "mode": {extensionlogs.ModeExam}, "device_id": {ordinary.DeviceID}}, 0},
		{"another account not exam", url.Values{"user_id": {other}, "mode": {extensionlogs.ModeExam}, "device_id": {exam.DeviceID}}, 0},
	} {
		page := list(fx.query)
		if len(page.Entries) != fx.count || page.Next != "" {
			t.Fatalf("cold admin %s filter returned %d rows, want %d", fx.label, len(page.Entries), fx.count)
		}
	}
}

func assertDiagnosticModeRestartFiles(t *testing.T, proof diagnosticModeRestartProof) {
	t.Helper()
	const plain = "logs/client/Browser_extensions"
	for _, scope := range proof.Scopes {
		first := scope.Rows[0]
		dh, bh := strings.TrimPrefix(first.DeviceID, "h:"), strings.TrimPrefix(first.BrowserID, "h:")
		dir, browser := plain, ""
		if scope.Raw.Mode == extensionlogs.ModeBrowser {
			dir, browser = filepath.Join(plain, "Multi-browser_mode", "h"+dh), "_bh"+bh
		} else if scope.Raw.Mode == extensionlogs.ModeExam {
			dir = "logs/client/Exam_Client_Injection"
		}
		name := fmt.Sprintf("receipt_u%d_m%s_dh%s%s_s%s_p00000001.jsonl", scope.Owner, scope.Raw.Mode, dh, browser, scope.Raw.LaunchID)
		info, raw, err := readPrivateOrdinaryLogFile(filepath.Join(dir, name))
		if err != nil || info.Size() == 0 || !bytes.HasSuffix(raw, []byte("\n")) || !reflect.DeepEqual(parseRestartDiagnosticRows(t, raw), scope.Rows) {
			t.Fatalf("cold private file for %s differed from the original scope, order and clocks", scope.Raw.Mode)
		}
	}
}
