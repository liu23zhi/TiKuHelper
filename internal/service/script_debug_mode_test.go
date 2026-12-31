package service

import (
	"net/url"
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
)

func TestScriptDebugModeIsStrictlyAdminControlled(t *testing.T) {
	db, owner, admin, version := newManagedScriptFixture(t, 200)
	if _, err := UpdateScriptDomainSettingsWithDB(db, ScriptDomainSettings{Domains: []string{"fixture.invalid/*"}}); err != nil {
		t.Fatal(err)
	}

	// 1. Non-admin cannot enable script.ui.debugMode during script creation.
	ownerScript, err := createSignedScriptFixture(t, db, owner, CreateUserScriptInput{
		Name:           "owner spoof debug",
		VersionID:      version.ID,
		LauncherOrigin: &ScriptLauncherOrigin{Host: "fixture.invalid", HTTPS: true},
		Parameters: map[string]any{
			"script.ui.panelMode": "always",
			"script.ui.debugMode": true,
		},
	})
	if err != nil {
		t.Fatalf("create owner script: %v", err)
	}
	if ScriptParametersDebugMode(ownerScript.Parameters) {
		t.Fatalf("non-admin create must not persist debugMode: %s", ownerScript.Parameters)
	}
	var stored entity.UserScript
	if err := db.First(&stored, ownerScript.ID).Error; err != nil {
		t.Fatal(err)
	}
	if ScriptParametersDebugMode(stored.Parameters) {
		t.Fatalf("database stored debugMode for non-admin create: %s", stored.Parameters)
	}

	// 2. Non-admin cannot enable script.ui.debugMode during script editing.
	updatedByOwner, err := UpdateUserScriptWithDB(db, owner, ownerScript.ID, UpdateUserScriptInput{
		Name: "owner edit spoof",
		Parameters: map[string]any{
			"script.ui.panelMode": "hold",
			"script.ui.debugMode": true,
		},
	})
	if err != nil {
		t.Fatalf("owner edit: %v", err)
	}
	if ScriptParametersDebugMode(updatedByOwner.Parameters) {
		t.Fatalf("non-admin edit must not expose or enable debugMode: %s", updatedByOwner.Parameters)
	}
	if err := db.First(&stored, ownerScript.ID).Error; err != nil {
		t.Fatal(err)
	}
	if ScriptParametersDebugMode(stored.Parameters) {
		t.Fatalf("database stored debugMode after non-admin edit: %s", stored.Parameters)
	}

	// 3. Admin CAN enable script.ui.debugMode when editing any user's script.
	updatedByAdmin, err := UpdateUserScriptWithDB(db, admin, ownerScript.ID, UpdateUserScriptInput{
		Parameters: map[string]any{
			"script.ui.panelMode": "hold",
			"script.ui.debugMode": true,
		},
	})
	if err != nil {
		t.Fatalf("admin enable debugMode: %v", err)
	}
	if !ScriptParametersDebugMode(updatedByAdmin.Parameters) {
		t.Fatalf("admin update response must include debugMode: %s", updatedByAdmin.Parameters)
	}
	adminRows, err := ListUserScriptsWithDB(db, admin, true)
	if err != nil || len(adminRows) != 1 || !ScriptParametersDebugMode(adminRows[0].Parameters) {
		t.Fatalf("admin list must show debugMode, got rows=%+v err=%v", adminRows, err)
	}

	// 4. Non-admin list and edit responses hide debugMode, and non-admin edits preserve
	//    the administrator-enabled debugMode in the database without clearing it.
	ownerRows, err := ListUserScriptsWithDB(db, owner, false)
	if err != nil || len(ownerRows) != 1 {
		t.Fatalf("owner list failed: rows=%+v err=%v", ownerRows, err)
	}
	if ScriptParametersDebugMode(ownerRows[0].Parameters) {
		t.Fatalf("non-admin list must hide admin-only debugMode: %s", ownerRows[0].Parameters)
	}
	reEditedByOwner, err := UpdateUserScriptWithDB(db, owner, ownerScript.ID, UpdateUserScriptInput{
		Name: "owner renamed",
		Parameters: map[string]any{
			"script.ui.panelMode": "always",
		},
	})
	if err != nil {
		t.Fatalf("owner rename with active admin debugMode: %v", err)
	}
	if ScriptParametersDebugMode(reEditedByOwner.Parameters) {
		t.Fatalf("non-admin update response must still hide debugMode: %s", reEditedByOwner.Parameters)
	}
	if err := db.First(&stored, ownerScript.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !ScriptParametersDebugMode(stored.Parameters) {
		t.Fatalf("non-admin edit cleared admin-enabled debugMode: %s", stored.Parameters)
	}

	// 5. Launch exchange receives persisted debugMode=true even when owned by a normal user.
	longURL, err := url.Parse(updatedByAdmin.DownloadURL)
	if err != nil {
		t.Fatal(err)
	}
	grant, err := IssuePublicScriptExchangeTokenByLocatorWithDB(db, longURL.Host, longURL.Path, 0)
	if err != nil {
		t.Fatal(err)
	}
	exchange, err := ExchangeScriptTokenWithDB(db, grant.ShortCode, grant.Token)
	if err != nil {
		t.Fatal(err)
	}
	if exchange.Parameters[ScriptDebugModeParameterKey] != true {
		t.Fatalf("exchange parameters must include debugMode=true: %#v", exchange.Parameters)
	}

	// 6. Admin can disable script.ui.debugMode cleanly.
	disabledByAdmin, err := UpdateUserScriptWithDB(db, admin, ownerScript.ID, UpdateUserScriptInput{
		Parameters: map[string]any{
			"script.ui.panelMode": "always",
		},
	})
	if err != nil {
		t.Fatalf("admin disable debugMode: %v", err)
	}
	if ScriptParametersDebugMode(disabledByAdmin.Parameters) {
		t.Fatalf("admin disable left debugMode enabled: %s", disabledByAdmin.Parameters)
	}
	if err := db.First(&stored, ownerScript.ID).Error; err != nil {
		t.Fatal(err)
	}
	if ScriptParametersDebugMode(stored.Parameters) {
		t.Fatalf("database still had debugMode after admin disable: %s", stored.Parameters)
	}

	// 7. Admin can also create a new script directly with debugMode enabled.
	if err := db.Model(&admin).Update("balance", 200).Error; err != nil {
		t.Fatal(err)
	}
	adminScript, err := createSignedScriptFixture(t, db, admin, CreateUserScriptInput{
		Name:                  "admin debug script",
		VersionID:             version.ID,
		SkipOwnerBindingCheck: true,
		LauncherOrigin:        &ScriptLauncherOrigin{Host: "fixture.invalid", HTTPS: true},
		Parameters: map[string]any{
			"script.ui.debugMode": true,
		},
	})
	if err != nil {
		t.Fatalf("admin create debug script: %v", err)
	}
	if !ScriptParametersDebugMode(adminScript.Parameters) {
		t.Fatalf("admin create must persist debugMode: %s", adminScript.Parameters)
	}
}
