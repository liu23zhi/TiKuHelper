package api

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	f01static "github.com/itihey/tikuAdapter/internal/api/testdata/f01static"
	"github.com/itihey/tikuAdapter/internal/controller"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry/manager"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/util"
)

func TestScriptPathAuthorityKeepsAPIOutsideLauncherRouting(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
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
	if err := service.ConfigureSiteHosts(nil); err != nil {
		t.Fatal(err)
	}
	const shared = "shared-script.fixture.test:10086"
	const wildcard = "*.dedicated-script.fixture.test"
	policy := service.ScriptDomainSettings{Domains: []string{shared + "/*", wildcard}}
	if _, err := service.UpdateScriptDomainSettingsWithDB(db, policy); err != nil {
		t.Fatal(err)
	}
	const ownerID = 201
	const password = "synthetic-shared-api-password-hash"
	seedHostAccount(t, db, ownerID, "synthetic-shared-api-owner", 4)
	owner := entity.User{ID: ownerID}
	if err := db.Model(&owner).Updates(map[string]any{"balance": 100, "password": password}).Error; err != nil {
		t.Fatal(err)
	}
	release, err := service.UploadScriptVersionWithDB(db, entity.User{ID: 1, Role: "admin"}, "fixture", "fixture.exe", []byte("MZfixture"))
	if err != nil {
		t.Fatal(err)
	}
	create := func(format string) service.ScriptListItem {
		t.Helper()
		item, err := createSignedScriptFixture(t, db, owner, service.CreateUserScriptInput{
			Name: format, VersionID: release.ID, DomainFormat: format, SkipOwnerBindingCheck: true,
			LauncherOrigin: &service.ScriptLauncherOrigin{Host: shared, HTTPS: true},
		})
		if err != nil {
			t.Fatal(err)
		}
		return item
	}
	sharedScript, dedicatedScript := create(shared+"/*"), create(wildcard)
	_, dedicated, _ := strings.Cut(dedicatedScript.DownloadURL, "://")
	dedicated = strings.TrimSuffix(dedicated, "/")
	router := gin.New()
	router.Use(controller.ScriptHostBoundary(db))
	SetAPIRouter(router)
	signWebUIForTest(t, router, owner.ID, util.GenerateJwtForUser(owner.ID, password))
	router.GET("/late-fixture-system/status", func(c *gin.Context) { c.Status(204) })
	index, err := f01static.Files.ReadFile("dist/index.html")
	if err != nil {
		t.Fatal(err)
	}
	SetWebRouter(f01static.Files, index, router)
	// A configured path wildcard does not grant any registered prefix, including
	// those registered after main API setup.
	for _, path := range []string{"/api", "/api/nested", "/late-fixture-system/entry"} {
		if _, err := service.ConfigureScriptShortAuthorizationWithDB(db, owner, sharedScript.ID, service.ConfigureScriptShortAuthorizationInput{
			Enabled: true, Address: "https://" + shared + path, DurationMinutes: 5,
		}); !errors.Is(err, service.ErrScriptReservedPrefix) {
			t.Errorf("%s escaped the script reserved paths: %v", path, err)
		}
	}
	short, err := service.ConfigureScriptShortAuthorizationWithDB(db, owner, sharedScript.ID, service.ConfigureScriptShortAuthorizationInput{
		Enabled: true, Address: "https://" + shared + "/ordinary-launch", DurationMinutes: 5,
	})
	if err != nil || short.Address != "https://"+shared+"/ordinary-launch" {
		t.Fatalf("ordinary path rejected: %+v, %v", short, err)
	}
	call := func(method, authority, path string, start bool) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, "https://"+authority+path, nil)
		request.Header.Set(service.ScriptProtocolHeader, service.ScriptProtocolV2)
		if start {
			request.Header.Set(service.ScriptStartHeader, service.ScriptStartHeaderValue)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, request)
		t.Logf("%s %s%s → %d %s", method, authority, path, w.Code, w.Header().Get("Content-Type"))
		return w
	}
	if out := call(http.MethodGet, shared, "/api", false); out.Code != 200 || !strings.Contains(out.Body.String(), `"status":"ok"`) {
		t.Errorf("API root did not return its own JSON response: %d %q", out.Code, out.Body.String())
	}
	if out := call(http.MethodHead, shared, "/api", false); out.Code != 200 || out.Body.Len() != 0 {
		t.Errorf("API HEAD root response was not bodyless 200: %d %q", out.Code, out.Body.String())
	}
	if out := call(http.MethodGet, shared, "/api/script-domain-formats", false); out.Code != 401 {
		t.Errorf("registered API did not retain its normal auth gate: %d", out.Code)
	}
	for _, path := range []string{"/api", "/api/missing"} {
		if out := call(http.MethodPost, shared, path, true); out.Code != 404 || !strings.Contains(out.Body.String(), `"code":"NOT_FOUND"`) {
			t.Errorf("reserved %s fell into launcher fallback: %d %q", path, out.Code, out.Body.String())
		}
	}
	if out := call(http.MethodGet, shared, "/ordinary-launch", false); out.Code != 200 || !strings.HasPrefix(out.Header().Get("Content-Type"), "application/json") || !strings.Contains(out.Body.String(), `"protocol":2`) {
		t.Errorf("ordinary script path did not return v2 JSON discovery: %d, %q", out.Code, out.Header().Get("Content-Type"))
	}
	if out := call(http.MethodGet, dedicated, "/api", false); out.Code != 404 {
		t.Errorf("dedicated launcher host gained the ordinary API root: %d", out.Code)
	}
	// Keep the legacy exception for a previously persisted non-existent
	// static-resource path. Newly allocated paths cannot use that prefix.
	legacyScript := create(shared + "/*")
	if _, err := service.ConfigureScriptShortAuthorizationWithDB(db, owner, legacyScript.ID, service.ConfigureScriptShortAuthorizationInput{
		Enabled: true, Address: "https://" + shared + "/legacy-fixture", DurationMinutes: 5,
	}); err != nil {
		t.Fatal(err)
	}
	const legacyPath = "/css/legacy-launch-fixture"
	legacyKey := fmt.Sprintf("%x", sha256.Sum256([]byte(shared+"\x00"+legacyPath)))
	if err := db.Model(&entity.UserScript{}).Where("id = ?", legacyScript.ID).UpdateColumns(map[string]any{
		"short_entry_address": "https://" + shared + legacyPath, "short_entry_address_key": legacyKey,
	}).Error; err != nil {
		t.Fatal(err)
	}
	if out := call(http.MethodGet, shared, legacyPath, false); out.Code != 200 || !strings.HasPrefix(out.Header().Get("Content-Type"), "application/json") || !strings.Contains(out.Body.String(), `"protocol":2`) {
		t.Errorf("historical missing-resource path lost its existing v2 discovery: %d, %q", out.Code, out.Header().Get("Content-Type"))
	}

	// Use the actual API handler and web-login credential, not a direct
	// service close or a forged principal.
	deleteRequest := httptest.NewRequest(http.MethodDelete, fmt.Sprintf("https://%s/api/scripts/%d", shared, sharedScript.ID), nil)
	deleteRequest.Header.Set("Authorization", "Bearer "+util.GenerateJwtForUser(owner.ID, password))
	deleteResponse := httptest.NewRecorder()
	router.ServeHTTP(deleteResponse, deleteRequest)
	if deleteResponse.Code != http.StatusOK {
		t.Fatalf("real delete request failed: %d %q", deleteResponse.Code, deleteResponse.Body.String())
	}
	t.Logf("DELETE %s/api/scripts/<fixture> → %d", shared, deleteResponse.Code)
	longPath := strings.TrimPrefix(sharedScript.DownloadURL, "https://"+shared)
	replacement := create(shared + "/*")
	for _, path := range []string{longPath, "/ordinary-launch"} {
		if out := call(http.MethodPost, shared, path, true); out.Code != 404 {
			t.Fatalf("retired address still issues a launch: %d %q", out.Code, out.Body.String())
		}
		if _, err := service.ConfigureScriptShortAuthorizationWithDB(db, owner, replacement.ID, service.ConfigureScriptShortAuthorizationInput{
			Enabled: true, Address: "https://" + shared + path, DurationMinutes: 5,
		}); err != nil {
			t.Fatalf("real DELETE did not release address %s: %v", path, err)
		}
	}
	t.Log("real DELETE retired both launch endpoints and released both reservations")
}
