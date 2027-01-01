package service

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"testing"
)

func allScriptReleaseCapabilitiesForTest() ScriptReleaseCapabilities {
	return ScriptReleaseCapabilities{Format: 1, SnapshotSchema: ScriptParametersSchemaCurrent, Features: append([]string(nil), scriptOptionFeatureOrder...)}
}

func TestCurrentScriptSnapshotKeepsExplicitEmptyExitShortcut(t *testing.T) {
	normalized, err := NormalizeScriptInteractionParameters(map[string]any{
		scriptOptionAnswerMode:                "auto",
		scriptOptionPanelMode:                 "always",
		scriptOptionDeepThinking:              true,
		"common.settings.windows-panel-width": 560,
	})
	if err != nil {
		t.Fatal(err)
	}
	if value, ok := normalized[scriptOptionExitShortcut]; !ok || value != "" {
		t.Fatalf("explicit empty exit shortcut must be stored, got %#v present=%v", value, ok)
	}
	if normalized["common.settings.windows-panel-width"] != 560 {
		t.Fatal("unknown pass-through setting was not preserved")
	}
}

func TestCurrentScriptSnapshotNormalizesAndRejectsShortcutConflicts(t *testing.T) {
	normalized, err := NormalizeScriptInteractionParameters(map[string]any{
		scriptOptionAnswerMode:    "manual",
		scriptOptionAnswerKey:     "alt+ctrl+k",
		scriptOptionManualCount:   6,
		scriptOptionPanelMode:     "hold",
		scriptOptionPanelShortcut: "F9",
		scriptOptionExitShortcut:  "Shift+Ctrl+x",
		scriptOptionDeepThinking:  false,
	})
	if err != nil {
		t.Fatal(err)
	}
	if normalized[scriptOptionAnswerKey] != "Ctrl+Alt+K" || normalized[scriptOptionExitShortcut] != "Ctrl+Shift+X" {
		t.Fatalf("shortcuts were not canonicalized: %#v", normalized)
	}
	for _, raw := range []map[string]any{
		{scriptOptionAnswerMode: "manual", scriptOptionAnswerKey: "F8", scriptOptionManualCount: 1, scriptOptionPanelMode: "always", scriptOptionExitShortcut: "F8"},
		{scriptOptionAnswerMode: "auto", scriptOptionPanelMode: "hold", scriptOptionPanelShortcut: "F9", scriptOptionExitShortcut: "F9"},
		{scriptOptionAnswerMode: "auto", scriptOptionPanelMode: "always", scriptOptionExitShortcut: "Ctrl+Shift+Q"},
	} {
		if _, err := NormalizeScriptInteractionParameters(raw); err == nil {
			t.Fatalf("expected invalid interaction snapshot to be rejected: %#v", raw)
		}
	}
}

func TestSchemaOneManagedPlanUsesOnlyExplicitSelfDestructKeys(t *testing.T) {
	caps := allScriptReleaseCapabilitiesForTest()
	settings := map[string]any{
		scriptOptionAnswerMode:   "auto",
		scriptOptionPanelMode:    "always",
		scriptOptionExitShortcut: "",
		scriptOptionDeepThinking: true,
	}
	plan, err := PlanManagedScriptConfig(settings, ScriptParametersSchemaCurrent, caps, false)
	if err != nil {
		t.Fatal(err)
	}
	keys, ok := plan.Config["selfDestructKeys"].([]string)
	if !ok || len(keys) != 0 {
		t.Fatalf("explicit empty exit key must disable shortcut list, got %#v", plan.Config["selfDestructKeys"])
	}
	if _, exists := plan.Config["answerKey"]; exists {
		t.Fatal("auto mode must not emit a hidden answer key")
	}
	stored := plan.Config["settings"].(map[string]any)
	if _, exists := stored[scriptOptionExitShortcut]; exists {
		t.Fatal("page settings must not receive the host-only exit shortcut")
	}
	if stored[scriptOptionAnswerKey] != nil {
		t.Fatal("auto mode retained a hidden answer key setting")
	}

	settings[scriptOptionExitShortcut] = "Ctrl+Alt+X"
	settings[scriptOptionAnswerMode] = "manual"
	settings[scriptOptionAnswerKey] = "F8"
	settings[scriptOptionManualCount] = int64(1)
	plan, err = PlanManagedScriptConfig(settings, ScriptParametersSchemaCurrent, caps, false)
	if err != nil {
		t.Fatal(err)
	}
	keys = plan.Config["selfDestructKeys"].([]string)
	if len(keys) != 1 || keys[0] != "Ctrl+Alt+X" {
		t.Fatalf("custom exit key was not mapped to the host list: %#v", keys)
	}
	if plan.Config["answerKey"] != "F8" {
		t.Fatalf("manual answer key F8 must be allowed when the explicit exit key differs: %#v", plan.Config["answerKey"])
	}
}

func TestSchemaOneManagedPlanRequiresReleaseFeature(t *testing.T) {
	settings := map[string]any{
		scriptOptionAnswerMode: "auto", scriptOptionPanelMode: "always",
		scriptOptionExitShortcut: "", scriptOptionDeepThinking: true,
	}
	caps := ScriptReleaseCapabilities{Format: 1, SnapshotSchema: 1}
	_, err := PlanManagedScriptConfig(settings, ScriptParametersSchemaCurrent, caps, false)
	if !errors.Is(err, ErrScriptParameterCapability) {
		t.Fatalf("expected capability error, got %v", err)
	}
}

func TestLegacyManagedPlanPreservesDefaultsAndDropsImplicitCollisions(t *testing.T) {
	settings := map[string]any{
		scriptOptionAnswerMode:                   "manual",
		scriptOptionAnswerKey:                    "F8",
		scriptOptionPanelMode:                    "hold",
		scriptOptionPanelShortcut:                "F9",
		scriptOptionPanelEnabled:                 true,
		"common.settings.windows-safe-extra-key": "keep-me",
	}
	plan, err := PlanManagedScriptConfig(settings, 0, ScriptReleaseCapabilities{}, false)
	if err != nil {
		t.Fatal(err)
	}
	keys := plan.Config["selfDestructKeys"].([]string)
	if len(keys) != 1 || keys[0] != scriptOptionLegacyExitKeyOne {
		t.Fatalf("legacy implicit defaults must drop F8 when it is the answer key: %#v", keys)
	}
	if plan.Config["answerKey"] != scriptOptionDefaultAnswerKey {
		t.Fatal("legacy top-level sentinel answer key changed")
	}
	stored := plan.Config["settings"].(map[string]any)
	if stored["common.settings.windows-safe-extra-key"] != "keep-me" {
		t.Fatal("legacy unknown setting was not preserved")
	}

	caps := ScriptReleaseCapabilities{Features: []string{ScriptFeatureExitShortcut}}
	plan, err = PlanManagedScriptConfig(map[string]any{
		scriptOptionExitShortcut: "Ctrl+Alt+X",
		scriptOptionPanelMode:    "never",
	}, 0, caps, false)
	if err != nil {
		t.Fatal(err)
	}
	keys = plan.Config["selfDestructKeys"].([]string)
	if len(keys) != 1 || keys[0] != "Ctrl+Alt+X" {
		t.Fatalf("legacy recorded safe key was not honored by a capable release: %#v", keys)
	}
}

func TestParseScriptOptionsManifestNormalizesCapabilities(t *testing.T) {
	sum := sha256.Sum256([]byte("fixture-exe"))
	exeSHA := hex.EncodeToString(sum[:])
	manifest, err := json.Marshal(map[string]any{
		"format": 1, "snapshotSchema": 1,
		"features": scriptOptionFeatureOrder,
	})
	if err != nil {
		t.Fatal(err)
	}
	capabilities, digest, err := ParseScriptOptionsManifest(manifest, exeSHA)
	if err != nil {
		t.Fatal(err)
	}
	if len(digest) != 64 || capabilities.SnapshotSchema != 1 || !capabilities.Has(ScriptFeatureExitShortcut) {
		t.Fatalf("manifest was not normalized: %#v digest=%q", capabilities, digest)
	}
	bad, _ := json.Marshal(map[string]any{
		"format": 1, "snapshotSchema": 1, "features": []string{"interaction.unknown"},
	})
	if _, _, err := ParseScriptOptionsManifest(bad, exeSHA); !errors.Is(err, ErrScriptManifestInvalid) {
		t.Fatalf("unknown feature must invalidate manifest, got %v", err)
	}
}

func TestEmbeddedScriptOptionsManifestCanBeReadFromBuiltExecutable(t *testing.T) {
	exe := os.Getenv("CX_NATIVE_MANIFEST_EXE")
	if exe == "" {
		t.Skip("set CX_NATIVE_MANIFEST_EXE to a manifest-enabled native build to verify PE extraction")
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	embedded, found, err := extractEmbeddedScriptOptionsManifest(data)
	if err != nil || !found {
		t.Fatalf("embedded manifest missing: found=%v err=%v", found, err)
	}
	capabilities, _, err := ParseScriptOptionsManifest(embedded, "")
	if err != nil {
		t.Fatal(err)
	}
	if !capabilities.Has(ScriptFeatureExitShortcut) || capabilities.SnapshotSchema != ScriptParametersSchemaCurrent {
		t.Fatalf("unexpected embedded capabilities: %#v", capabilities)
	}
}
