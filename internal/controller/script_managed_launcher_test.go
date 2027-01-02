package controller

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/itihey/tikuAdapter/internal/service"
)

func TestManagedScriptProfileKeepsSilentDefaultsAndInjectedInteraction(t *testing.T) {
	settings := map[string]any{
		"common.settings.tiku-adapter.script-activation-token": "synthetic-activation-ticket",
		"common.settings.windows-answer-mode":                  "manual",
		"common.settings.windows-answer-key":                   "Ctrl+Alt+A",
		"common.settings.windows-manual-answer-count":          6,
		"common.settings.windows-panel-enabled":                true,
	}
	config, err := json.Marshal(buildManagedScriptConfig(settings))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(config, &got); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]any{
		"silentScenario":   true,
		"scanMode":         "fallback-all",
		"clientFirst":      true,
		"executionMode":    "memory",
		"noDiskWrite":      true,
		"quiet":            true,
		"panel":            false,
		"answerMode":       "manual",
		"answerKey":        "Ctrl+Alt+Shift+S",
		"answerThreads":    float64(1),
		"showAnswerDialog": false,
	} {
		if got[key] != want {
			t.Errorf("config[%q] = %#v, want %#v", key, got[key], want)
		}
	}
	if _, ok := got["debugMode"]; ok {
		t.Fatal("the default managed profile must omit the additive debug option for older uploaded EXEs")
	}
	injected := got["settings"].(map[string]any)
	if injected["common.settings.tiku-adapter.script-activation-token"] != "synthetic-activation-ticket" ||
		injected["common.settings.windows-answer-mode"] != "manual" ||
		injected["common.settings.windows-answer-key"] != "Ctrl+Alt+A" ||
		injected["common.settings.windows-manual-answer-count"] != float64(6) ||
		injected["common.settings.windows-panel-enabled"] != true {
		t.Fatalf("script settings were not preserved in the managed bootstrap: %#v", injected)
	}
	if _, ok := got["stageRequest"]; ok {
		t.Fatal("managed bootstrap must not request a staged child that cannot inherit its one-time configuration")
	}
}

// 面板显示模式为 hold（按键切换）时客户端仍要先挂上面板，否则面板切换按键永远没有对象可显示。
func TestManagedScriptPanelModeControlsMounting(t *testing.T) {
	for _, tc := range []struct {
		mode string
		want bool
	}{
		{"never", false},
		{"hold", true},
		{"always", true},
		{"", false},
	} {
		settings := map[string]any{"common.settings.tiku-adapter.script-activation-token": "synthetic-activation-ticket"}
		if tc.mode != "" {
			settings["script.ui.panelMode"] = tc.mode
		}
		if tc.mode == "hold" {
			settings["script.ui.panelShortcut"] = "Ctrl+Shift+A"
			settings["common.settings.windows-panel-enabled"] = false
		}
		config := buildManagedScriptConfig(settings)
		if config["panel"] != tc.want {
			t.Fatalf("panelMode=%q produced panel=%#v, want %#v", tc.mode, config["panel"], tc.want)
		}
		// 存量的 windows-panel-enabled 必须跟随面板模式，否则它会在下层设置里把 panel 顶掉。
		if tc.mode != "" {
			if got := config["settings"].(map[string]any)["common.settings.windows-panel-enabled"]; got != tc.want {
				t.Fatalf("panelMode=%q left windows-panel-enabled=%#v, want %#v", tc.mode, got, tc.want)
			}
		}
		if tc.mode == "hold" && config["settings"].(map[string]any)["script.ui.panelShortcut"] != "Ctrl+Shift+A" {
			t.Fatal("managed launch settings lost the panel key combination")
		}
	}
}

func TestManagedScriptDropsShortcutsReservedByOriginalExamClient(t *testing.T) {
	settings := map[string]any{
		"common.settings.windows-answer-mode":    "manual",
		"common.settings.windows-answer-key":     "Ctrl+Shift+Q",
		"script.ui.panelMode":                    "hold",
		"script.ui.panelShortcut":                "ctrl+alt+shift+q",
		"script.ui.exitShortcut":                 "Ctrl+Shift+Q",
		"common.settings.windows-panel-enabled":  true,
		"common.settings.windows-safe-extra-key": "keep-me",
	}
	config := buildManagedScriptConfig(settings)
	injected := config["settings"].(map[string]any)
	for _, key := range []string{
		"common.settings.windows-answer-key",
		"script.ui.panelShortcut",
		"script.ui.exitShortcut",
	} {
		if _, exists := injected[key]; exists {
			t.Fatalf("unsafe stored shortcut %s was emitted to the native client: %#v", key, injected)
		}
	}
	if injected["common.settings.windows-safe-extra-key"] != "keep-me" ||
		injected["common.settings.windows-answer-mode"] != "manual" ||
		injected["script.ui.panelMode"] != "hold" || config["panel"] != true {
		t.Fatalf("sanitizing shortcuts changed unrelated interaction settings: %#v", injected)
	}

	safe := buildManagedScriptConfig(map[string]any{
		"script.ui.panelMode":     "hold",
		"script.ui.panelShortcut": "Ctrl+Shift+A",
	})
	if safe["settings"].(map[string]any)["script.ui.panelShortcut"] != "Ctrl+Shift+A" {
		t.Fatal("safe panel shortcut must remain available after sanitization")
	}
}

// 脚本没有本地 config.json，深度思考只能由下发设置决定：缺键补 true，显式 false 保持关闭。
func TestScriptSettingsEnableDeepThinkingByDefault(t *testing.T) {
	settings := map[string]any{"common.settings.tiku-adapter.script-activation-token": "synthetic-activation-ticket"}
	applyScriptDeepThinkingDefault(settings)
	if settings["cx.new.study.deepThinking"] != true {
		t.Fatalf("scripts must enable deep thinking when the parameter is absent, got %#v", settings["cx.new.study.deepThinking"])
	}
	// 显式关闭必须被保住，不能被默认值覆盖。
	off := map[string]any{"cx.new.study.deepThinking": false}
	applyScriptDeepThinkingDefault(off)
	if off["cx.new.study.deepThinking"] != false {
		t.Fatalf("an explicit false must keep deep thinking off, got %#v", off["cx.new.study.deepThinking"])
	}
	// 托管下发配置要原样带上这个键。
	managed := buildManagedScriptConfig(settings)["settings"].(map[string]any)
	if managed["cx.new.study.deepThinking"] != true {
		t.Fatalf("managed bootstrap must carry deep thinking, got %#v", managed["cx.new.study.deepThinking"])
	}
}

func TestScriptDeepThinkingLegacyAliasesRespectCanonicalSetting(t *testing.T) {
	for _, test := range []struct {
		name     string
		settings map[string]any
		want     bool
	}{
		{"hyphenated alias", map[string]any{"deep-thinking": false}, false},
		{"underscored alias", map[string]any{"DEEP_THINKING": "false"}, false},
		{"prefixed alias", map[string]any{"common.settings.windows-deep_thinking": false}, false},
		{"canonical wins", map[string]any{"deep-thinking": false, "cx.new.study.deepThinking": true}, true},
		{"legacy conflict conservatively stays off", map[string]any{"deepThinking": true, "deep-thinking": false}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			applyScriptDeepThinkingDefault(test.settings)
			if got := test.settings["cx.new.study.deepThinking"]; got != test.want {
				t.Fatalf("bootstrap deepThinking=%#v want %t", got, test.want)
			}
		})
	}
}

func TestManagedScriptDebugModeKeepsPowerShellConsoleOpen(t *testing.T) {
	settings := map[string]any{
		"common.settings.tiku-adapter.script-activation-token": "synthetic-activation-ticket",
		"script.ui.debugMode": true,
	}
	config := buildManagedScriptConfig(settings)
	if config["debugMode"] != true || config["quiet"] != false || config["captureConsole"] != true {
		t.Fatalf("debug profile must enable native output and console capture: debugMode=%#v quiet=%#v captureConsole=%#v",
			config["debugMode"], config["quiet"], config["captureConsole"])
	}
	encodedConfig, err := json.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := buildManagedScriptPayload("https://fixture.invalid", "/api/script-command/fixture/file",
		strings.Repeat("a1", 32), "synthetic-ticket", base64.StdEncoding.EncodeToString(encodedConfig), true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(payload, "& $e --staged-boot --console") || strings.Contains(payload, "Start-Process -FilePath $e") {
		t.Fatal("debug mode must run synchronously in the original PowerShell console")
	}
	if !strings.Contains(payload, "Remove-Item Env:CXPLUS_SCRIPT_BOOTSTRAP_B64") {
		t.Fatal("debug mode must clear the one-time bootstrap after the native process exits")
	}
	if wait := strings.Index(payload, "{pause}"); wait < 0 || wait < strings.LastIndex(payload, "Remove-Item") ||
		strings.Count(payload, "{pause}") != 1 {
		t.Fatal("debug mode must pause once after the original output has finished")
	}
	t.Log("MANAGED_DEBUG_PAYLOAD_B64", base64.StdEncoding.EncodeToString([]byte(payload)))
}

func TestManagedDebugPauseGuardsAndPreservesFailures(t *testing.T) {
	// Inspect plain text only. Neither the real launcher nor its inputs are
	// needed to exercise the console footer.
	for _, output := range []string{"Write-Output 'sample'", "throw 'sample failure'"} {
		text := withManagedDebugPause(output)
		for _, want := range []string{
			"try{" + output + "}catch{$cxDebugFailed=$true;throw}finally{",
			"$Host.Name -eq 'ConsoleHost'", "[Environment]::UserInteractive", "!$env:CI",
			"IsInputRedirected -eq $false", "IsOutputRedirected -eq $false", "IsErrorRedirected -eq $false",
			"GetCommandLineArgs() -match '^[-/]noni[a-z]*$'", "if(Test-Path Function:\\pause){pause}",
			"else{$null=Read-Host", "}}catch{}}",
		} {
			if !strings.Contains(text, want) {
				t.Fatalf("missing terminal guard or error handling %q", want)
			}
		}
		if strings.Index(text, "WriteErrorLine(") < 0 || strings.Index(text, "WriteErrorLine(") >= strings.Index(text, "{pause}") ||
			strings.Contains(text, "$_") || strings.Contains(text, "$Error[") || strings.Contains(text, "InvocationInfo") {
			t.Fatal("only a fixed failure notice may precede the pause")
		}
	}
}

func TestManagedScriptLauncherLimitsCredentialsAndVerifiesEXE(t *testing.T) {
	const origin = "https://fixture.invalid"
	const path = "/api/script-command/fixture/file"
	ticket := "synthetic-ticket"
	hash := strings.Repeat("a1", 32)
	payload, err := buildManagedScriptPayload(origin, path, hash, ticket, "fixture-config", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"AllowAutoRedirect=$false", "X-Script-Activation", hash, "67108864", "CreateNew", "finally", "Start-Process -FilePath $e -ArgumentList '--staged-boot' -PassThru"} {
		if !strings.Contains(payload, want) {
			t.Fatalf("missing launcher guard %q", want)
		}
	}
	if strings.Contains(payload, "Start-Process -FilePath $e -Wait") {
		t.Fatal("managed launch must return the PowerShell window immediately")
	}
	for _, blocked := range []string{"pause", "Read-Host", "cxDebugFailed", "WriteErrorLine"} {
		if strings.Contains(payload, blocked) {
			t.Fatalf("non-debug output has an interactive footer: %s", blocked)
		}
	}
	if strings.Contains(payload, "finally{Remove-Item -LiteralPath $e -Force -ErrorAction SilentlyContinue}") {
		t.Fatal("the parent must leave a successfully started staged EXE for its own exit cleanup")
	}
	if !strings.Contains(payload, "if(!$p){Remove-Item -LiteralPath $e -Force -ErrorAction SilentlyContinue}") {
		t.Fatal("the launcher must remove its temporary EXE when starting the child fails")
	}
	if !strings.Contains(payload, "try{$p=Start-Process -FilePath $e -ArgumentList '--staged-boot' -PassThru}catch{}") {
		t.Fatal("a quiet launch failure must clean up the temporary EXE without writing a PowerShell error")
	}
	if strings.Contains(payload, origin+path+"?") || strings.Contains(payload, "wipe") {
		t.Fatal("managed launcher must not put a ticket in its URL or wipe unrelated data")
	}
	if _, err := buildManagedScriptPayload("http://fixture.invalid", path, hash, ticket, "fixture-config", false); err == nil {
		t.Fatal("cleartext EXE transport should be rejected")
	}
	if _, err := buildManagedScriptPayload(origin, path, "invalid-digest", ticket, "fixture-config", false); err == nil {
		t.Fatal("unknown EXE digest should be rejected")
	}
	bootstrap := service.BuildManagedScriptTextLoader(origin, service.ScriptLauncherHeader, "synthetic-owner-capability")
	if !strings.Contains(bootstrap, "AllowAutoRedirect=$false") {
		t.Fatal("bootstrap must reject redirect before carrying the owner capability")
	}
	for _, want := range []string{"$_.Exception.Response", "$e.InnerException", `if($body -match '"message":"([^"]+)"'){throw $Matches[1]}`, "throw 'Script response rejected'"} {
		if !strings.Contains(bootstrap, want) {
			t.Fatalf("bootstrap must surface the server denial message without starting the downloaded executable: missing %q", want)
		}
	}
	tokenLoader := service.BuildManagedScriptTextLoader(origin+"/api/script-command/fixture/exchange-script", "X-Script-Token", "synthetic-exchange-token")
	for _, want := range []string{"$q.Method='POST'", "$q.ContentLength=0", "$e.InnerException", "SecurityProtocol -bor 3072"} {
		if !strings.Contains(tokenLoader, want) {
			t.Fatalf("exchange-script loader must use POST and unwrap InnerException: missing %q", want)
		}
	}
	// These are synthetic scripts only. An external fixture can parse their
	// PowerShell syntax without executing any downloads or child programs.
	t.Log("MANAGED_PAYLOAD_B64", base64.StdEncoding.EncodeToString([]byte(payload)))
	t.Log("MANAGED_BOOTSTRAP_B64", base64.StdEncoding.EncodeToString([]byte(bootstrap)))
}
