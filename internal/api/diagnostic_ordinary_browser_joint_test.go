package api

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"io"
	"io/fs"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/itihey/tikuAdapter/internal/controller"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/extensionlogs"
	"github.com/itihey/tikuAdapter/internal/registry/manager"
	"github.com/itihey/tikuAdapter/internal/service"
)

const (
	ordinaryBrowserDriver = "T07_ORDINARY_BROWSER_DRIVER"
	ordinaryBrowserDir    = "T07_ORDINARY_BROWSER_WORKSPACE"
	ordinaryBrowserConfig = `{"database":{"path":"t07-ordinary-browser.db"},"limit":{"enable":true,"duration":60,"requests":120}}`
)

var ordinaryBrowserOrigin = regexp.MustCompile(`^chrome-extension://[a-p]{32}$`)

type browserAdmission struct {
	Device   string `json:"deviceId"`
	Instance string `json:"clientInstance"`
	Status   int    `json:"-"`
}

// TestOrdinaryBrowserGinLoopbackFixture is an opt-in cross-repo test, not a
// launcher or a remote test client. Start it from a Linux private workspace;
// the real unsigned Chrome driver imports only the temporary public CA into
// its own fresh NSS profile and opens only an inert, locally supplied page.
func TestOrdinaryBrowserGinLoopbackFixture(t *testing.T) {
	driver := os.Getenv(ordinaryBrowserDriver)
	if driver == "" {
		t.Skip("ordinary Chrome/Gin fixture not selected")
	}
	if runtime.GOOS != "linux" || !filepath.IsAbs(driver) || filepath.Ext(driver) != ".mjs" {
		t.Fatal("select the local ordinary-browser fixture in Linux/WSL")
	}
	if !t07IsolatedFixtureChild(t, ordinaryBrowserDir, ordinaryBrowserConfig, "T07_ORDINARY_CHROME_STAGE ") {
		return
	}
	const primary, competing = int32(942), int32(943)
	const local, legacyDevice = "127.0.0.1", "42222222-2222-4222-8222-222222222222"
	const admissionPath = "/api/user/device-admission"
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
	if err := service.ConfigureSiteHosts([]string{local}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.ConfigureSiteHosts(nil) })
	newToken := func(owner int32, fixtureLabel string) string {
		var b [32]byte
		if _, err := rand.Read(b[:]); err != nil {
			t.Fatal(err)
		}
		// Match production's case-normalized hex access token and store only
		// its hash, not the token itself as seedHostAccount's display label.
		token := hex.EncodeToString(b[:])
		id := seedHostAccount(t, db, owner, fixtureLabel, 4)
		digest := sha256.Sum256([]byte(token))
		update := db.Model(&entity.AccessToken{}).Where("id = ?", id).Update("token_hash", hex.EncodeToString(digest[:]))
		if update.Error != nil || update.RowsAffected != 1 {
			t.Fatal("could not bind the random synthetic access token")
		}
		return token
	}
	primaryToken := newToken(primary, "ordinary-primary-fixture")
	competingToken := newToken(competing, "ordinary-other-fixture")
	agreement := service.AgreementStore{DB: db}
	draft, err := agreement.SaveDraft(0, 0, service.ApprovedDiagnosticAgreementTemplate())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := agreement.Publish(draft.ID, draft.Revision); err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	router := gin.New()
	if err := router.SetTrustedProxies(nil); err != nil {
		t.Fatal(err)
	}
	router.Use(controller.ScriptHostBoundary(db), controller.AgreementSourcePolicy(nil, false))
	SetAPIRouter(router)
	// Seed the collision through the ordinary admission handler itself, with a
	// different synthetic account. Only primaryToken goes to the browser.
	req := httptest.NewRequest(http.MethodPost, "https://127.0.0.1"+admissionPath,
		strings.NewReader(`{"deviceId":"`+legacyDevice+`","clientInstance":"fixture-other-owner"}`))
	req.RemoteAddr = "127.0.0.1:48872"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+competingToken)
	seed := httptest.NewRecorder()
	router.ServeHTTP(seed, req)
	if seed.Code != http.StatusOK {
		t.Fatalf("could not seed the other owner's device: %d", seed.Code)
	}
	certificate, caFile := ordinaryBrowserTestCertificate(t)
	listener, err := net.Listen("tcp4", local+":0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	const batchPath = "/api/extension-logs/batches"
	allow := map[string]string{
		"/api/agreements/devices":            "POST",
		"/api/agreements/current":            "GET",
		"/api/agreements/status":             "GET",
		"/api/agreements/contacts":           "GET",
		"/api/agreements/decisions":          "GET POST",
		"/api/extension-logs/receipt-policy": "GET",
		batchPath:                            "POST", admissionPath: "POST",
	}
	var mu sync.Mutex
	var admissions []browserAdmission
	var batches, accepted, unexpected int
	authority := listener.Addr().String()
	endpoint := func(w http.ResponseWriter, r *http.Request) {
		methods := allow[r.URL.Path]
		origin := r.Header.Get("Origin")
		if r.TLS == nil || r.Host != authority || methods == "" ||
			(r.Method != http.MethodOptions && !strings.Contains(" "+methods+" ", " "+r.Method+" ")) ||
			(origin != "" && !ordinaryBrowserOrigin.MatchString(origin)) || r.Header.Get("X-Script-Identity") != "" || r.Header.Get("Cookie") != "" {
			mu.Lock()
			unexpected++
			mu.Unlock()
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPost || (r.URL.Path != admissionPath && r.URL.Path != batchPath) {
			router.ServeHTTP(w, r)
			return
		}
		var candidate browserAdmission
		if r.URL.Path == admissionPath {
			input, err := io.ReadAll(io.LimitReader(r.Body, 4097))
			if err != nil || len(input) > 4096 || json.Unmarshal(input, &candidate) != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(input))
		}
		view := httptest.NewRecorder()
		router.ServeHTTP(view, r)
		mu.Lock()
		if r.URL.Path == admissionPath {
			candidate.Status = view.Code
			admissions = append(admissions, candidate)
		} else {
			batches++
			if view.Code == http.StatusOK {
				accepted++
			}
		}
		mu.Unlock()
		for name, values := range view.Header() {
			w.Header()[name] = values
		}
		w.WriteHeader(view.Code)
		_, _ = view.Body.WriteTo(w)
	}
	server := &httptest.Server{Listener: listener,
		TLS:    &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{certificate}},
		Config: &http.Server{Handler: http.HandlerFunc(endpoint), ReadHeaderTimeout: 5 * time.Second}}
	server.StartTLS()
	t.Cleanup(server.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	client := exec.CommandContext(ctx, "node", driver)
	input, err := client.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := client.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var diagnostics bytes.Buffer
	client.Stderr = &diagnostics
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
		// The tracked driver emits only fixed stage/diagnostic labels.
		for _, line := range strings.Split(diagnostics.String(), "\n") {
			if strings.HasPrefix(line, "T07_CHROME_") && len(line) < 150 {
				t.Log(line)
			}
		}
	}()
	if err := json.NewEncoder(input).Encode(map[string]string{"origin": server.URL, "accessToken": primaryToken,
		"legacyDevice": legacyDevice, "caFile": caFile}); err != nil {
		t.Fatal("could not pass fixture bootstrap over the private pipe")
	}
	lines := bufio.NewScanner(output)
	if !lines.Scan() || lines.Text() != "T07_CHROME_BEFORE_TARGET" {
		t.Fatal("browser did not confirm the replacement before opening the owned page")
	}
	mu.Lock()
	beforeTarget := len(admissions) == 2 && admissions[0].Device == legacyDevice && admissions[0].Status == http.StatusConflict &&
		admissions[1].Device != "" && admissions[1].Device != legacyDevice && admissions[1].Status == http.StatusOK &&
		admissions[0].Instance != admissions[1].Instance && batches == 0
	var replacement string
	if beforeTarget {
		replacement = admissions[1].Device
	}
	mu.Unlock()
	if !beforeTarget {
		t.Fatal("real provider did not observe one conflict, one replacement, and zero pre-target batches")
	}
	if _, err := os.Stat("logs/client"); !os.IsNotExist(err) {
		t.Fatalf("diagnostic files appeared before an owned page event: %v", err)
	}
	if _, err := io.WriteString(input, "OPEN_TARGET\n"); err != nil {
		t.Fatal("could not release the owned page fixture")
	}
	if !lines.Scan() || lines.Text() != "T07_CHROME_COMPLETE" {
		t.Fatal("browser did not complete both authenticated receipt lifecycles")
	}
	_ = input.Close()
	if lines.Scan() || lines.Err() != nil {
		t.Fatal("browser fixture emitted unexpected output")
	}
	err = client.Wait()
	waited = true
	mu.Lock()
	complete := len(admissions) == 2 && accepted >= 2 && accepted == batches && unexpected == 0
	mu.Unlock()
	if err != nil || !complete {
		t.Fatalf("browser/provider failed or cold boot attempted another registration: %v", err)
	}
	for owner, device := range map[int32]string{primary: replacement, competing: legacyDevice} {
		var rows []entity.AccountDeviceBinding
		if err := db.Where("user_id = ? AND revoked_at IS NULL", owner).Find(&rows).Error; err != nil ||
			len(rows) != 1 || rows[0].DeviceID != device {
			t.Fatalf("expected exactly the correct live device binding for synthetic owner %d: %d / %v", owner, len(rows), err)
		}
	}
	checkOrdinaryBrowserLogViews(t, ctx, primary, replacement)
	t.Log("T07_ORDINARY_CHROME_STAGE actual Gin 409 then 200; no pre-target file; two cold ordinary launch scopes and no repeated registration")
}

func checkOrdinaryBrowserLogViews(t *testing.T, ctx context.Context, owner int32, replacement string) {
	t.Helper()
	cold := extensionlogs.New("logs")
	filter := extensionlogs.Filter{UserID: owner, Mode: extensionlogs.ModeExtension}
	all, _, err := cold.ReadReceipts(ctx, filter, 50, "")
	if err != nil || len(all) < 2 || len(all) >= 50 {
		t.Fatalf("unexpected cold receipt count: %d / %v", len(all), err)
	}
	filter.DeviceID = replacement
	rows, _, err := cold.ReadReceipts(ctx, filter, 50, "")
	if err != nil || len(rows) != len(all) {
		t.Fatalf("ordinary receipts did not all belong to the confirmed replacement: %d / %v", len(rows), err)
	}
	launches := map[string]bool{}
	for _, row := range rows {
		if row.BrowserID != "" || !strings.HasPrefix(row.DeviceID, "h:") || row.Time == "" || row.ReceivedAt == "" {
			t.Fatal("cold ordinary scope is missing clocks or exposed a raw identity")
		}
		launches[row.LaunchID] = launches[row.LaunchID] || row.Event == "extension.ready"
	}
	if len(launches) != 2 {
		t.Fatalf("expected distinct scopes for two real browser launches, got %d", len(launches))
	}
	got := map[string]bool{}
	err = filepath.WalkDir("logs/client/Browser_extensions", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !entry.Type().IsRegular() || !strings.HasPrefix(entry.Name(), "receipt_") {
			return nil
		}
		for launch := range launches {
			if strings.Contains(entry.Name(), "_s"+launch+"_") {
				info, err := entry.Info()
				if err != nil {
					return err
				}
				got[launch] = info.Size() > 0 && info.Mode().Perm()&0077 == 0
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for launch, ready := range launches {
		if !ready || !got[launch] {
			t.Fatal("cold browser launch did not yield its own nonempty private diagnostic file")
		}
	}
}

func ordinaryBrowserTestCertificate(t *testing.T) (tls.Certificate, string) {
	t.Helper()
	newKey := func() *ecdsa.PrivateKey {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	now := time.Now()
	caKey := newKey()
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Ephemeral T07 ordinary-browser test CA"},
		NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour), BasicConstraintsValid: true, IsCA: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
	rootDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	leafKey := newKey()
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
		NotBefore: ca.NotBefore, NotAfter: ca.NotAfter, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, ca, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caFile := filepath.Join(t.TempDir(), "owned-loopback-ca.pem")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rootDER}), 0600); err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{leafDER, rootDER}, PrivateKey: leafKey}, caFile
}
