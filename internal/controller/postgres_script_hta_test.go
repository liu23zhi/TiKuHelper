package controller

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"gorm.io/gorm"
)

// Regression test against real PostgreSQL: a single-character short_code ("a")
// must never be right-padded to 16 spaces by bpchar, so bare-URL v2 bootstrap
// launch, exchange-bootstrap-v2 redemption, executable download, and subsequent
// launches all succeed cleanly without stranding unused exchange tokens (while
// legacy HTA bare-URL GET stays retired with 410 Gone).
func TestPostgresScriptHTABareURLEndToEnd(t *testing.T) {
	withPostgresController(t, runPGScriptHTABareURL)
}

func runPGScriptHTABareURL(t *testing.T, db *gorm.DB, _ *url.URL) {
	previous := scriptDB
	scriptDB = func() *gorm.DB { return db }
	t.Cleanup(func() { scriptDB = previous })

	var admin entity.User
	if err := db.First(&admin, 1).Error; err != nil {
		t.Fatal(err)
	}
	owner := seedControllerUser(t, db, 0, "pg-hta-owner", "user")
	if err := db.Model(&owner).Updates(map[string]any{
		"balance":   500,
		"phone":     "13800001234",
		"wechat_id": "pg-hta-owner-wx",
	}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := service.UpdateScriptDomainSettingsWithDB(db, service.ScriptDomainSettings{
		Domains: []string{"*.pg-hta.test"},
	}); err != nil {
		t.Fatal(err)
	}
	exeBytes := []byte("MZ-postgres-hta-bare-url-fixture-0123456789")
	wantSHASum := sha256.Sum256(exeBytes)
	wantSHAHex := hex.EncodeToString(wantSHASum[:])
	version, err := service.UploadScriptVersionWithDB(db, admin, "pg-hta-v1", "fixture.exe", exeBytes, true)
	if err != nil {
		t.Fatal(err)
	}
	release, err := (service.AgreementStore{DB: db, Scope: service.ClientKindExamClient}).Current()
	if err != nil {
		t.Fatal(err)
	}
	item, err := service.CreateUserScriptWithDB(db, owner, service.CreateUserScriptInput{
		Agreement: &service.ScriptAgreementAcceptance{
			Accepted:    true,
			Version:     release.Version,
			ContentHash: service.AgreementContentHash(release.Body),
		},
		Name:           "pg-hta-script",
		VersionID:      version.ID,
		BillingMode:    entity.ScriptBillingModeEscrow,
		DomainFormat:   "*.pg-hta.test",
		LauncherOrigin: &service.ScriptLauncherOrigin{Host: "a.pg-hta.test", HTTPS: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(item.ShortCode) == 0 || strings.TrimSpace(item.ShortCode) != item.ShortCode {
		t.Fatalf("expected unpadded short_code from PostgreSQL, got %q (len=%d)", item.ShortCode, len(item.ShortCode))
	}
	shortView, err := service.ConfigureScriptShortAuthorizationWithDB(db, owner, item.ID, service.ConfigureScriptShortAuthorizationInput{
		Enabled: true, Address: "a.pg-hta.test", DurationMinutes: 10, MaxUses: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if shortView.HTACommand != "" || shortView.Commands == nil || shortView.Commands.DefaultFormat != service.ScriptCommandFormatBootstrapHTTP {
		t.Fatalf("unexpected short v2 command set: hta=%q commands=%+v", shortView.HTACommand, shortView.Commands)
	}

	router := newHTARouter(db)
	mshtaUA := "Mozilla/4.0 (compatible; MSIE 7.0; Windows NT 6.1; WOW64; Trident/7.0)"

	for round := 1; round <= 2; round++ {
		// 1a. Legacy bare-URL GET with mshta UA is permanently disabled (410 Gone)
		legacyReq := httptest.NewRequest(http.MethodGet, "https://a.pg-hta.test/", nil)
		legacyReq.RemoteAddr = "127.0.0.1:1234"
		legacyReq.Header.Set("User-Agent", mshtaUA)
		legacyRec := httptest.NewRecorder()
		router.ServeHTTP(legacyRec, legacyReq)
		if legacyRec.Code != http.StatusGone || !strings.Contains(legacyRec.Body.String(), "SCRIPT_LEGACY_PROTOCOL_DISABLED") {
			t.Fatalf("round %d legacy GET bare HTA = %d body=%s", round, legacyRec.Code, legacyRec.Body.String())
		}

		// 1b. Bare-URL GET with v2 protocol -> 200 JSON discovery without minting tokens
		getReq := httptest.NewRequest(http.MethodGet, "https://a.pg-hta.test/", nil)
		getReq.RemoteAddr = "127.0.0.1:1234"
		getReq.Header.Set(service.ScriptProtocolHeader, service.ScriptProtocolV2)
		getRec := httptest.NewRecorder()
		router.ServeHTTP(getRec, getReq)
		if getRec.Code != http.StatusOK || !strings.Contains(getRec.Body.String(), `"protocol":2`) {
			t.Fatalf("round %d GET bare v2 = %d ct=%q body=%s", round, getRec.Code, getRec.Header().Get("Content-Type"), getRec.Body.String())
		}

		// 2. POST start -> 200 JSON with unpadded exchangeUrl (/exchange-bootstrap-v2)
		startReq := httptest.NewRequest(http.MethodPost, "https://a.pg-hta.test/", nil)
		startReq.RemoteAddr = "127.0.0.1:1234"
		startReq.Header.Set(service.ScriptStartHeader, service.ScriptStartHeaderValue)
		startReq.Header.Set(service.ScriptProtocolHeader, service.ScriptProtocolV2)
		startRec := httptest.NewRecorder()
		router.ServeHTTP(startRec, startReq)
		if startRec.Code != http.StatusOK {
			t.Fatalf("round %d POST start = %d: %s", round, startRec.Code, startRec.Body.String())
		}
		var boot struct {
			Protocol    int    `json:"protocol"`
			ExchangeURL string `json:"exchangeUrl"`
			Token       string `json:"token"`
		}
		if err := json.Unmarshal(startRec.Body.Bytes(), &boot); err != nil {
			t.Fatalf("round %d unmarshal boot failed: %v", round, err)
		}
		wantExchangeURL := "https://a.pg-hta.test/api/script-command/" + item.ShortCode + "/exchange-bootstrap-v2"
		if boot.Protocol != 2 || boot.ExchangeURL != wantExchangeURL || strings.Contains(boot.ExchangeURL, " ") {
			t.Fatalf("round %d exchangeUrl = %q (protocol=%d), want %q", round, boot.ExchangeURL, boot.Protocol, wantExchangeURL)
		}

		// 3. POST exchangeUrl -> 200 JSON with unpadded downloadUrl (must NOT 404)
		exReq := httptest.NewRequest(http.MethodPost, boot.ExchangeURL, strings.NewReader(`{"auxDeviceSn":"1A2B3C4D"}`))
		exReq.RemoteAddr = "127.0.0.1:1234"
		exReq.Header.Set("Content-Type", "application/json")
		exReq.Header.Set("X-Script-Token", boot.Token)
		exReq.Header.Set(service.ScriptProtocolHeader, service.ScriptProtocolV2)
		exRec := httptest.NewRecorder()
		router.ServeHTTP(exRec, exReq)
		if exRec.Code != http.StatusOK {
			t.Fatalf("round %d POST exchange = %d: %s", round, exRec.Code, exRec.Body.String())
		}
		var manifest struct {
			Protocol        int    `json:"protocol"`
			DownloadURL     string `json:"downloadUrl"`
			ActivationToken string `json:"activationToken"`
			SHA256          string `json:"sha256"`
			BootstrapB64    string `json:"bootstrapB64"`
			AuxDeviceSN     string `json:"auxDeviceSn"`
		}
		if err := json.Unmarshal(exRec.Body.Bytes(), &manifest); err != nil {
			t.Fatalf("round %d unmarshal manifest failed: %v", round, err)
		}
		wantDownloadURL := "https://a.pg-hta.test/api/script-command/" + item.ShortCode + "/file"
		if manifest.Protocol != 2 || manifest.DownloadURL != wantDownloadURL || strings.Contains(manifest.DownloadURL, " ") {
			t.Fatalf("round %d downloadUrl = %q (protocol=%d), want %q", round, manifest.DownloadURL, manifest.Protocol, wantDownloadURL)
		}
		if manifest.SHA256 != wantSHAHex || manifest.ActivationToken == "" || manifest.BootstrapB64 == "" || manifest.AuxDeviceSN != "1A2B3C4D" {
			t.Fatalf("round %d unexpected manifest: %+v", round, manifest)
		}

		// 4. GET downloadUrl -> 200 exact EXE bytes
		dlReq := httptest.NewRequest(http.MethodGet, manifest.DownloadURL, nil)
		dlReq.RemoteAddr = "127.0.0.1:1234"
		dlReq.Header.Set("X-Script-Activation", manifest.ActivationToken)
		dlRec := httptest.NewRecorder()
		router.ServeHTTP(dlRec, dlReq)
		if dlRec.Code != http.StatusOK || !bytes.Equal(dlRec.Body.Bytes(), exeBytes) {
			t.Fatalf("round %d GET file = %d len=%d", round, dlRec.Code, dlRec.Body.Len())
		}
	}
}
