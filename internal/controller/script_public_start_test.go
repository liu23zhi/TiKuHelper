package controller

import (
	"strings"
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/service"
)

func TestPublicScriptStartBridgePostsWithoutIssuingOrSerializingCredentials(t *testing.T) {
	const address = "https://fixture.invalid/launch"
	bridge := buildPublicScriptStart(address, "")
	for _, part := range []string{
		"::Create('" + address + "')", "$q.Method='POST'", "$q.ContentLength=0",
		"Headers.Add('X-Script-Start','1')", "AllowAutoRedirect=$false",
		"$q.Timeout=15000", "$q.ReadWriteTimeout=15000", "iex $body",
	} {
		if !strings.Contains(bridge, part) {
			t.Errorf("missing required fragment %q", part)
		}
	}
	if strings.Contains(bridge, "X-Script-Launcher") || strings.Contains(bridge, "X-Script-Token") {
		t.Fatal("an uncredentialed preview must not return an owner capability or exchange token")
	}
	ownerBridge := buildPublicScriptStart(address, "synthetic-owner-capability")
	if !strings.Contains(ownerBridge, "Headers.Add('X-Script-Launcher','synthetic-owner-capability')") {
		t.Fatal("legacy owner capability must be preserved in its POST header")
	}
	if buildPublicScriptStart("http://fixture.invalid/launch", "") != "" {
		t.Fatal("the compatibility bridge must not start over cleartext")
	}
	// Test output lets the launcher's language-level contract be exercised with
	// a synthetic HTTP peer using a real Windows PowerShell process.
	locator := "11111111-2222-4333-8444-555555555555"
	item := entity.UserScript{ShortCode: "a", AccessKey: "synthetic-private-key", Scheme: "https",
		BaseDomain: "fixture.invalid", LauncherLocator: &locator, LauncherBearerEnabled: true}
	t.Log("GENERATED_COMMAND", service.BuildScriptCommand(item))
	t.Log("COMPATIBILITY_BRIDGE", bridge)
	t.Log("OWNER_COMPATIBILITY_BRIDGE", ownerBridge)
}
