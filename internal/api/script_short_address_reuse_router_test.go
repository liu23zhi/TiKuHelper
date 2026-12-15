package api

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
	"github.com/itihey/tikuAdapter/pkg/util"
)

func TestScriptShortAddressRouteReclaimsDeletedOwner(t *testing.T) {
	if !hostAdmissionChild(t) {
		return
	}
	router, db := newHostAdmissionRouter(t)
	if db.Dialector.Name() != "sqlite" {
		t.Fatal("refusing to run fixture against a non-SQLite database")
	}
	const host, path = "script-reuse.fixture.test", "/old-path"
	const address = "https://" + host + path
	owner := entity.User{ID: 411, Role: "user", Status: "enabled", Balance: 100, Username: "fixture-script-reuse", Password: "fixture-script-reuse-password-hash", RegisterSource: "system"}
	if err := db.Create(&owner).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := service.UpdateScriptDomainSettingsWithDB(db, service.ScriptDomainSettings{Domains: []string{host + "/*"}}); err != nil {
		t.Fatal(err)
	}
	version, err := service.UploadScriptVersionWithDB(db, entity.User{ID: 1, Role: "admin"}, "short-address-reuse", "fixture.exe", []byte("MZfixture"))
	if err != nil {
		t.Fatal(err)
	}
	create := func(name string) service.ScriptListItem {
		t.Helper()
		item, err := createSignedScriptFixture(t, db, owner, service.CreateUserScriptInput{Name: name,
			VersionID: version.ID, DomainFormat: host + "/*", SkipOwnerBindingCheck: true,
			LauncherOrigin: &service.ScriptLauncherOrigin{Host: host, HTTPS: true},
		})
		if err != nil {
			t.Fatal(err)
		}
		return item
	}
	old, replacement := create("old"), create("replacement")
	signWebUIForTest(t, router, owner.ID, util.GenerateJwtForUser(owner.ID, owner.Password))
	authorize := func(id int32, want int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPut, fmt.Sprintf("https://%s/api/scripts/%d/short-authorization", host, id),
			strings.NewReader(`{"enabled":true,"address":"`+address+`","durationMinutes":5}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.AddCookie(&http.Cookie{Name: "tiku_token", Value: util.GenerateJwtForUser(owner.ID, owner.Password)})
		out := httptest.NewRecorder()
		router.ServeHTTP(out, req)
		if out.Code != want {
			t.Fatalf("short authorization got HTTP %d, want %d: %s", out.Code, want, out.Body)
		}
	}
	authorize(old.ID, http.StatusOK)
	authorize(replacement.ID, http.StatusConflict)
	// Simulate a soft deletion from an older writer after this process's
	// startup repair, with the old address/key/reservation still present.
	if err := db.Model(&entity.UserScript{}).Where("id = ?", old.ID).UpdateColumn("deleted_at", time.Now().UTC()).Error; err != nil {
		t.Fatal(err)
	}
	authorize(replacement.ID, http.StatusOK)
	authorize(old.ID, http.StatusNotFound)
	if current, _, err := service.IssueScriptShortExchangeTokenWithDB(db, host, path); err != nil || current.ID != replacement.ID {
		t.Fatalf("reassigned entry resolved to script %d: %v", current.ID, err)
	}
}
