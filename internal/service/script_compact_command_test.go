package service

import (
	"net/url"
	"strings"
	"testing"

	"github.com/itihey/tikuAdapter/internal/entity"
)

func TestLongScriptCommandIsBearerLocatorAndLegacyCompatibilityRemainsAvailable(t *testing.T) {
	locator := "11111111-2222-4333-8444-555555555555"
	script := entity.UserScript{ShortCode: "fixture", AccessKey: "synthetic-private-key", Scheme: "https", BaseDomain: "fixture.invalid", LauncherLocator: &locator, UseWildcardDomain: true}
	if !strings.HasPrefix(BuildScriptCommand(script), "powershell -EncodedCommand ") {
		t.Fatal("previously public UUID locators must not become bearer credentials on upgrade")
	}
	script.LauncherBearerEnabled = true
	command := BuildScriptCommand(script)
	wantEntry := "--entry 'https://" + locator + ".fixture.invalid'"
	if !strings.HasPrefix(command, `powershell -NoProfile -ExecutionPolicy Bypass -Command "`) || !strings.Contains(command, wantEntry) {
		t.Fatalf("new launcher must use v2 TikuBootstrap command: got %s", command)
	}
	if strings.Contains(command, "iex(irm") || strings.Contains(command, "-WindowStyle Hidden") || strings.Contains(command, "-EncodedCommand") {
		t.Fatalf("v2 launcher must not use retired iex/hidden/encoded patterns: %s", command)
	}
	if strings.Contains(command, script.AccessKey) || strings.Contains(command, "X-Script-Launcher") {
		t.Fatal("v2 launcher exposed runtime key or legacy header capability")
	}
	if !strings.Contains(command, "VID_1209&PID_C55D") || !strings.Contains(command, "ShowWindow($h,6)") {
		t.Fatalf("v2 launcher must capture CH552 SN first and minimize on download start: %s", command)
	}
	start := strings.Index(command, "--entry '") + len("--entry '")
	end := strings.Index(command[start:], "'")
	parsed, err := url.Parse(command[start : start+end])
	if err != nil || parsed.RawQuery != "" || parsed.Scheme != "https" {
		t.Fatalf("new long command must rely on the UUID HTTPS address only: %v", err)
	}
	if strings.Contains(BuildScriptCommandURL(script), "?") {
		t.Fatal("public locator must not reveal full command authorization")
	}
	script.LauncherLocator = nil
	if !strings.HasPrefix(BuildScriptCommand(script), "powershell -EncodedCommand ") {
		t.Fatal("low entropy legacy short codes must retain header authorization")
	}
	legacy := BuildScriptCompatibilityCommand(script)
	if !strings.HasPrefix(legacy, "powershell -EncodedCommand ") {
		t.Fatal("PowerShell 2 header compatibility must remain available")
	}
}
