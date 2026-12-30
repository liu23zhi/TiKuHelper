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
// must never be right-padded to 16 spaces by bpchar, so bare-URL mshta launch,
// exchange-script redemption, executable download, and subsequent launches all
// succeed cleanly without stranding unused exchange tokens.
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
	if shortView.HTACommand != "mshta https://a.pg-hta.test" {
		t.Fatalf("unexpected HTACommand: %q", shortView.HTACommand)
	}

	router := newHTARouter(db)
	mshtaUA := "Mozilla/4.0 (compatible; MSIE 7.0; Windows NT 6.1; WOW64; Trident/7.0)"

	for round := 1; round <= 2; round++ {
		// 1. Bare-URL GET with mshta UA -> 200 application/hta
		getReq := httptest.NewRequest(http.MethodGet, "https://a.pg-hta.test/", nil)
		getReq.RemoteAddr = "127.0.0.1:1234"
		getReq.Header.Set("User-Agent", mshtaUA)
		getRec := httptest.NewRecorder()
		router.ServeHTTP(getRec, getReq)
		if getRec.Code != http.StatusOK || getRec.Header().Get("Content-Type") != "application/hta; charset=utf-8" {
			t.Fatalf("round %d GET bare HTA = %d ct=%q body=%s", round, getRec.Code, getRec.Header().Get("Content-Type"), getRec.Body.String())
		}

		// 2. POST start -> 200 JSON with unpadded exchangeUrl
		startReq := httptest.NewRequest(http.MethodPost, "https://a.pg-hta.test/", nil)
		startReq.RemoteAddr = "127.0.0.1:1234"
		startReq.Header.Set(service.ScriptStartHeader, service.ScriptStartHeaderValue)
		startReq.Header.Set(service.ScriptFormatHeader, service.ScriptFormatHTA)
		startRec := httptest.NewRecorder()
		router.ServeHTTP(startRec, startReq)
		if startRec.Code != http.StatusOK {
			t.Fatalf("round %d POST start = %d: %s", round, startRec.Code, startRec.Body.String())
		}
		var boot struct {
			ExchangeURL string `json:"exchangeUrl"`
			Token       string `json:"token"`
		}
		if err := json.Unmarshal(startRec.Body.Bytes(), &boot); err != nil {
			t.Fatalf("round %d unmarshal boot failed: %v", round, err)
		}
		wantExchangeURL := "https://a.pg-hta.test/api/script-command/" + item.ShortCode + "/exchange-script"
		if boot.ExchangeURL != wantExchangeURL || strings.Contains(boot.ExchangeURL, " ") {
			t.Fatalf("round %d exchangeUrl = %q, want %q", round, boot.ExchangeURL, wantExchangeURL)
		}

		// 3. POST exchangeUrl -> 200 JSON with unpadded downloadUrl (must NOT 404)
		exReq := httptest.NewRequest(http.MethodPost, boot.ExchangeURL, nil)
		exReq.RemoteAddr = "127.0.0.1:1234"
		exReq.Header.Set("X-Script-Token", boot.Token)
		exReq.Header.Set(service.ScriptFormatHeader, service.ScriptFormatHTA)
		exRec := httptest.NewRecorder()
		router.ServeHTTP(exRec, exReq)
		if exRec.Code != http.StatusOK {
			t.Fatalf("round %d POST exchange = %d: %s", round, exRec.Code, exRec.Body.String())
		}
		var manifest struct {
			DownloadURL     string `json:"downloadUrl"`
			ActivationToken string `json:"activationToken"`
			SHA256          string `json:"sha256"`
			BootstrapB64    string `json:"bootstrapB64"`
		}
		if err := json.Unmarshal(exRec.Body.Bytes(), &manifest); err != nil {
			t.Fatalf("round %d unmarshal manifest failed: %v", round, err)
		}
		wantDownloadURL := "https://a.pg-hta.test/api/script-command/" + item.ShortCode + "/file"
		if manifest.DownloadURL != wantDownloadURL || strings.Contains(manifest.DownloadURL, " ") {
			t.Fatalf("round %d downloadUrl = %q, want %q", round, manifest.DownloadURL, wantDownloadURL)
		}
		if manifest.SHA256 != wantSHAHex || manifest.ActivationToken == "" || manifest.BootstrapB64 == "" {
			t.Fatalf("round %d unexpected manifest: %+v", round, manifest)
		}

		// 4. GET downloadUrl -> 200 exact EXE bytes
		dlReq := httptest.NewRequest(http.MethodGet, manifest.DownloadURL, nil)
		dlReq.RemoteAddr = "127.0.0.1:1234"
		dlReq.Header.Set("X-Script-Activation", manifest.ActivationToken)
		dlReq.Header.Set(service.ScriptFormatHeader, service.ScriptFormatHTA)
		dlRec := httptest.NewRecorder()
		router.ServeHTTP(dlRec, dlReq)
		if dlRec.Code != http.StatusOK || !bytes.Equal(dlRec.Body.Bytes(), exeBytes) {
			t.Fatalf("round %d GET file = %d len=%d", round, dlRec.Code, dlRec.Body.Len())
		}
	}
}
