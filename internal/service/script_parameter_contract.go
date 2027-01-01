package service

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
)

const (
	// ScriptParametersSchemaCurrent is the canonical interaction snapshot
	// written only by clients that understand explicit empty exit shortcuts.
	ScriptParametersSchemaCurrent = 1

	scriptOptionAnswerMode        = "common.settings.windows-answer-mode"
	scriptOptionAnswerKey         = "common.settings.windows-answer-key"
	scriptOptionManualCount       = "common.settings.windows-manual-answer-count"
	scriptOptionPanelEnabled      = "common.settings.windows-panel-enabled"
	scriptOptionPanelMode         = "script.ui.panelMode"
	scriptOptionPanelShortcut     = "script.ui.panelShortcut"
	scriptOptionExitShortcut      = "script.ui.exitShortcut"
	scriptOptionDeepThinking      = "cx.new.study.deepThinking"
	scriptOptionDebugMode         = "script.ui.debugMode"
	scriptOptionPanelModeAlways   = "always"
	scriptOptionPanelModeHold     = "hold"
	scriptOptionPanelModeNever    = "never"
	scriptOptionAnswerModeAuto    = "auto"
	scriptOptionAnswerModeManual  = "manual"
	scriptOptionDefaultAnswerKey  = "Ctrl+Alt+Shift+S"
	scriptOptionLegacyExitKeyOne  = "Ctrl+Alt+Shift+E"
	scriptOptionLegacyExitKeyTwo  = "F8"
	scriptReleaseManifestMaxBytes = 64 << 10
)

const (
	ScriptFeatureAnswerMode    = "interaction.answerMode"
	ScriptFeatureAnswerKey     = "interaction.answerKey"
	ScriptFeatureManualCount   = "interaction.manualAnswerCount"
	ScriptFeaturePanelMode     = "interaction.panelMode"
	ScriptFeaturePanelShortcut = "interaction.panelShortcut"
	ScriptFeatureDeepThinking  = "interaction.deepThinking"
	ScriptFeatureDebugMode     = "interaction.debugMode"
	ScriptFeatureExitShortcut  = "interaction.exitShortcut"
)

var scriptOptionFeatureOrder = []string{
	ScriptFeatureAnswerMode,
	ScriptFeatureAnswerKey,
	ScriptFeatureManualCount,
	ScriptFeaturePanelMode,
	ScriptFeaturePanelShortcut,
	ScriptFeatureDeepThinking,
	ScriptFeatureDebugMode,
	ScriptFeatureExitShortcut,
}

func knownScriptOptionFeature(name string) bool {
	for _, known := range scriptOptionFeatureOrder {
		if name == known {
			return true
		}
	}
	return false
}

var (
	// ErrScriptManifestInvalid marks an upload manifest that is malformed,
	// mismatched with the executable digest, or describes an unknown contract.
	ErrScriptManifestInvalid = errors.New("脚本 EXE 能力清单无效")
	// ErrScriptParameterCapability means the selected interaction fields need
	// features the bound executable release did not declare.
	ErrScriptParameterCapability = errors.New("当前 EXE 版本不支持所选脚本交互设置，请联系管理员上传新版 EXE")
	// ErrScriptParametersIncompatible is returned at exchange before a token is
	// consumed when the pinned executable cannot represent the saved snapshot.
	ErrScriptParametersIncompatible = errors.New("脚本配置与绑定的 EXE 版本不兼容，请重新生成脚本命令")
)

// ScriptParameterError carries only messages that are safe to show to a user
// editing the script form. Raw native parser output never reaches this type.
type ScriptParameterError struct{ Message string }

func (e *ScriptParameterError) Error() string { return e.Message }

func scriptParameterError(message string) error { return &ScriptParameterError{Message: message} }

// ScriptReleaseCapabilities is the normalized build-time contract of one
// immutable executable release. Version labels are deliberately absent.
type ScriptReleaseCapabilities struct {
	Format         int      `json:"format"`
	SnapshotSchema int      `json:"snapshotSchema"`
	Features       []string `json:"features"`
}

func (c ScriptReleaseCapabilities) Has(feature string) bool {
	for _, item := range c.Features {
		if item == feature {
			return true
		}
	}
	return false
}

type scriptReleaseManifest struct {
	Format         int      `json:"format"`
	SnapshotSchema int      `json:"snapshotSchema"`
	Features       []string `json:"features"`
}

// ParseScriptOptionsManifest validates the capability JSON embedded in the
// uploaded executable itself. The returned digest covers the canonical stored
// capabilities, while the owning script_versions row already binds the exact
// executable SHA-256 and immutable release ID.
func ParseScriptOptionsManifest(data []byte, _ string) (ScriptReleaseCapabilities, string, error) {
	var empty ScriptReleaseCapabilities
	if len(data) == 0 || len(data) > scriptReleaseManifestMaxBytes {
		return empty, "", fmt.Errorf("%w：清单为空或过大", ErrScriptManifestInvalid)
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var manifest scriptReleaseManifest
	if err := decoder.Decode(&manifest); err != nil {
		return empty, "", fmt.Errorf("%w：JSON 格式错误", ErrScriptManifestInvalid)
	}
	if err := ensureJSONDecoderEOF(decoder); err != nil {
		return empty, "", fmt.Errorf("%w：JSON 末尾包含多余内容", ErrScriptManifestInvalid)
	}
	if manifest.Format != 1 || manifest.SnapshotSchema != ScriptParametersSchemaCurrent {
		return empty, "", fmt.Errorf("%w：不支持的清单版本", ErrScriptManifestInvalid)
	}
	seen := map[string]bool{}
	for _, feature := range manifest.Features {
		if !knownScriptOptionFeature(feature) || seen[feature] {
			return empty, "", fmt.Errorf("%w：包含未知或重复的特性", ErrScriptManifestInvalid)
		}
		seen[feature] = true
	}
	// Normalize ordering so storage and digest do not depend on formatter
	// whitespace or feature order chosen by a release pipeline.
	features := make([]string, 0, len(manifest.Features))
	for _, feature := range scriptOptionFeatureOrder {
		if seen[feature] {
			features = append(features, feature)
		}
	}
	if len(features) == 0 {
		return empty, "", fmt.Errorf("%w：未声明任何脚本参数能力", ErrScriptManifestInvalid)
	}
	capabilities := ScriptReleaseCapabilities{Format: manifest.Format, SnapshotSchema: manifest.SnapshotSchema, Features: features}
	raw, err := json.Marshal(capabilities)
	if err != nil {
		return empty, "", err
	}
	sum := sha256.Sum256(raw)
	return capabilities, hex.EncodeToString(sum[:]), nil
}

func ensureJSONDecoderEOF(decoder *json.Decoder) error {
	var extra any
	if err := decoder.Decode(&extra); errors.Is(err, io.EOF) {
		return nil
	} else if err != nil {
		return err
	}
	return errors.New("unexpected trailing JSON")
}

func cloneScriptParameters(raw map[string]any) map[string]any {
	copyMap := make(map[string]any, len(raw))
	for key, value := range raw {
		copyMap[key] = value
	}
	return copyMap
}

func normalizedScriptOptionName(name string) string {
	lower := strings.ToLower(name)
	lower = strings.TrimPrefix(lower, "common.settings.windows-")
	lower = strings.ReplaceAll(strings.ReplaceAll(lower, "-", ""), "_", "")
	return lower
}

func isScriptExitShortcutAlias(name string) bool {
	switch normalizedScriptOptionName(name) {
	case "selfdestructkeys", "selfdestructkey", "selfdestructshortcut", "destroykeys", "destroykey":
		return true
	}
	return false
}

func isOwnedScriptOptionAlias(name string) bool {
	switch normalizedScriptOptionName(name) {
	case "answermode", "answerkey", "manualanswercount", "panelenabled", "panelmode", "panelkey", "panelshortcut", "deepthinking", "nopanel":
		return true
	}
	return isScriptExitShortcutAlias(name)
}

func scriptOptionValue(raw map[string]any, canonical string, aliases ...string) (any, bool) {
	if value, ok := raw[canonical]; ok {
		return value, true
	}
	wanted := map[string]bool{}
	for _, alias := range aliases {
		wanted[normalizedScriptOptionName(alias)] = true
	}
	for name, value := range raw {
		if wanted[normalizedScriptOptionName(name)] {
			return value, true
		}
	}
	return nil, false
}

func scriptShortcutDisplayValue(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	if list, ok := value.([]any); ok {
		for _, item := range list {
			if text, ok := item.(string); ok {
				return text
			}
		}
	}
	if list, ok := value.([]string); ok && len(list) > 0 {
		return list[0]
	}
	return ""
}

func scriptBoolLike(value any, fallback bool) (bool, bool) {
	switch typed := value.(type) {
	case bool:
		return typed, true
	case string:
		switch strings.ToLower(strings.TrimSpace(typed)) {
		case "true":
			return true, true
		case "false":
			return false, true
		}
	}
	return fallback, false
}

func scriptPositiveInteger(value any) (int64, bool) {
	switch typed := value.(type) {
	case int:
		return int64(typed), typed > 0
	case int32:
		return int64(typed), typed > 0
	case int64:
		return typed, typed > 0
	case float64:
		if typed > 0 && typed <= float64(uint64(1)<<53-1) && math.Trunc(typed) == typed {
			return int64(typed), true
		}
	case json.Number:
		if parsed, err := typed.Int64(); err == nil && parsed > 0 && parsed <= int64(1)<<53-1 {
			return parsed, true
		}
	}
	return 0, false
}

// NormalizeScriptInteractionParameters turns the Web editor submission into
// the canonical schema-1 snapshot. Unknown settings are preserved; only the
// interaction fields owned by the form are normalized or conditionally removed.
func NormalizeScriptInteractionParameters(raw map[string]any) (map[string]any, error) {
	if raw == nil {
		return nil, scriptParameterError("脚本交互设置不能为空，请刷新后重试。")
	}
	clean := cloneScriptParameters(raw)
	for name := range clean {
		if _, owned := map[string]bool{
			scriptOptionAnswerMode: true, scriptOptionAnswerKey: true, scriptOptionManualCount: true,
			scriptOptionPanelEnabled: true, scriptOptionPanelMode: true, scriptOptionPanelShortcut: true,
			scriptOptionExitShortcut: true, scriptOptionDeepThinking: true,
		}[name]; owned || isOwnedScriptOptionAlias(name) {
			delete(clean, name)
		}
	}

	modeValue, _ := scriptOptionValue(raw, scriptOptionAnswerMode, "answermode")
	mode, _ := modeValue.(string)
	if mode != scriptOptionAnswerModeAuto && mode != scriptOptionAnswerModeManual {
		return nil, scriptParameterError("请选择自动答题或手动答题。")
	}
	panelValue, _ := scriptOptionValue(raw, scriptOptionPanelMode, "panelmode")
	panelMode, _ := panelValue.(string)
	if panelMode != scriptOptionPanelModeAlways && panelMode != scriptOptionPanelModeHold && panelMode != scriptOptionPanelModeNever {
		return nil, scriptParameterError("请选择有效的面板显示模式。")
	}
	deepValue, deepPresent := scriptOptionValue(raw, scriptOptionDeepThinking, "deepthinking")
	deepThinking := true
	if deepPresent {
		parsed, ok := scriptBoolLike(deepValue, true)
		if !ok {
			return nil, scriptParameterError("深度思考设置格式不正确。")
		}
		deepThinking = parsed
	}

	answerKey := ""
	if mode == scriptOptionAnswerModeManual {
		answerValue, _ := scriptOptionValue(raw, scriptOptionAnswerKey, "answerkey")
		rawAnswer, _ := answerValue.(string)
		answerKey = NormalizeScriptInteractionShortcut(rawAnswer)
		if answerKey == "" {
			return nil, scriptParameterError("请录制可用的答题按键，不能使用会触发或干扰考试客户端的组合。")
		}
		countValue, _ := raw[scriptOptionManualCount]
		count, ok := scriptPositiveInteger(countValue)
		if !ok || count > scriptManualAnswerCountMax {
			return nil, scriptParameterError("一次答几题必须填写正整数。")
		}
		clean[scriptOptionManualCount] = count
		clean[scriptOptionAnswerKey] = answerKey
	}

	panelKey := ""
	if panelMode == scriptOptionPanelModeHold {
		panelValue, _ := scriptOptionValue(raw, scriptOptionPanelShortcut, "panelshortcut", "panelkey")
		rawPanel, _ := panelValue.(string)
		panelKey = NormalizeScriptInteractionShortcut(rawPanel)
		if panelKey == "" {
			return nil, scriptParameterError("请录制可用的显示面板按键，不能使用会触发或干扰考试客户端的组合。")
		}
		clean[scriptOptionPanelShortcut] = panelKey
	}

	exitValue, _ := scriptOptionValue(raw, scriptOptionExitShortcut)
	exitKey := ""
	if exitValue != nil {
		rawExit := scriptShortcutDisplayValue(exitValue)
		if text, ok := exitValue.(string); ok {
			rawExit = text
		} else if _, ok := exitValue.([]any); !ok {
			if _, ok := exitValue.([]string); !ok {
				return nil, scriptParameterError("自毁按键格式不正确，请重新录制或清空。")
			}
		}
		if strings.TrimSpace(rawExit) != "" {
			exitKey = NormalizeScriptInteractionShortcut(rawExit)
			if exitKey == "" {
				return nil, scriptParameterError("自毁按键不受支持，或会触发/干扰考试客户端，请换一个组合重新录制。")
			}
		}
	}

	used := map[string]string{}
	if mode == scriptOptionAnswerModeManual {
		used[answerKey] = "答题按键"
	}
	if exitKey != "" {
		if other, exists := used[exitKey]; exists {
			return nil, scriptParameterError("自毁按键不能与" + other + "相同。")
		}
		used[exitKey] = "自毁按键"
	}
	if panelMode == scriptOptionPanelModeHold {
		if other, exists := used[panelKey]; exists {
			return nil, scriptParameterError("显示面板按键不能与" + other + "相同。")
		}
	}

	clean[scriptOptionAnswerMode] = mode
	clean[scriptOptionPanelMode] = panelMode
	clean[scriptOptionPanelEnabled] = panelMode != scriptOptionPanelModeNever
	// Schema 1 always records the field, including an explicit empty string.
	// Its presence is what distinguishes "no shortcut" from a legacy snapshot
	// that never stored the field and therefore keeps the historical defaults.
	clean[scriptOptionExitShortcut] = exitKey
	clean[scriptOptionDeepThinking] = deepThinking
	return clean, nil
}

// RequiredScriptOptionFeatures lists release features a stored snapshot needs.
func RequiredScriptOptionFeatures(raw map[string]any, schema int) []string {
	if schema != ScriptParametersSchemaCurrent {
		return nil
	}
	features := []string{ScriptFeatureAnswerMode, ScriptFeaturePanelMode, ScriptFeatureDeepThinking, ScriptFeatureExitShortcut}
	mode, _ := raw[scriptOptionAnswerMode].(string)
	if mode == scriptOptionAnswerModeManual {
		features = append(features, ScriptFeatureAnswerKey, ScriptFeatureManualCount)
	}
	panelMode, _ := raw[scriptOptionPanelMode].(string)
	if panelMode == scriptOptionPanelModeHold {
		features = append(features, ScriptFeaturePanelShortcut)
	}
	if raw[scriptOptionDebugMode] == true {
		features = append(features, ScriptFeatureDebugMode)
	}
	return features
}

// ValidateScriptParametersForRelease gates schema-1 snapshots by the
// capabilities declared for the executable release that will actually run.
func ValidateScriptParametersForRelease(raw map[string]any, schema int, capabilities ScriptReleaseCapabilities) error {
	if schema != ScriptParametersSchemaCurrent {
		return nil
	}
	for _, feature := range RequiredScriptOptionFeatures(raw, schema) {
		if !capabilities.Has(feature) {
			return fmt.Errorf("%w：%s", ErrScriptParameterCapability, feature)
		}
	}
	return nil
}

type ManagedScriptConfigPlan struct {
	Config   map[string]any
	Warnings []string
}

// PlanManagedScriptConfig builds the final managed bootstrap for the actual
// release. It never mutates the stored snapshot. Schema 1 uses only explicit
// values; schema 0 preserves historic defaults with collision cleanup.
func PlanManagedScriptConfig(settings map[string]any, schema int, capabilities ScriptReleaseCapabilities, debugMode bool) (ManagedScriptConfigPlan, error) {
	if settings == nil {
		settings = map[string]any{}
	}
	if schema == ScriptParametersSchemaCurrent {
		if debugMode {
			settings = cloneScriptParameters(settings)
			settings[scriptOptionDebugMode] = true
		}
		normalized, err := NormalizeScriptInteractionParameters(settings)
		if err != nil {
			return ManagedScriptConfigPlan{}, fmt.Errorf("%w：%v", ErrScriptParametersIncompatible, err)
		}
		settings = normalized
		if err := ValidateScriptParametersForRelease(settings, schema, capabilities); err != nil {
			return ManagedScriptConfigPlan{}, err
		}
		config := planCurrentManagedConfig(settings, debugMode)
		return ManagedScriptConfigPlan{Config: config}, nil
	}
	config, warnings := planLegacyManagedConfig(settings, capabilities, debugMode)
	return ManagedScriptConfigPlan{Config: config, Warnings: warnings}, nil
}

func managedScriptBase(settings map[string]any, panelEnabled bool) map[string]any {
	return map[string]any{
		"settings":            settings,
		"silentScenario":      true,
		"scanMode":            "fallback-all",
		"clientFirst":         true,
		"executionMode":       "memory",
		"noDiskWrite":         true,
		"retainData":          false,
		"logFileEnabled":      false,
		"quiet":               true,
		"panel":               panelEnabled,
		"selfDestructConfirm": false,
		"answerThreads":       1,
		"showAnswerDialog":    false,
		"noDiagnose":          true,
		"noScanCache":         true,
	}
}

func planCurrentManagedConfig(settings map[string]any, debugMode bool) map[string]any {
	out := cloneScriptParameters(settings)
	mode, _ := out[scriptOptionAnswerMode].(string)
	panelMode, _ := out[scriptOptionPanelMode].(string)
	panelEnabled := panelMode != scriptOptionPanelModeNever

	// The exit shortcut is a host-level list, never a page/shared setting.
	exitValue, _ := out[scriptOptionExitShortcut].(string)
	exitKey := NormalizeScriptInteractionShortcut(exitValue)
	delete(out, scriptOptionExitShortcut)
	for name := range out {
		if isScriptExitShortcutAlias(name) {
			delete(out, name)
		}
	}
	selfDestructKeys := []string{}
	if exitKey != "" {
		selfDestructKeys = append(selfDestructKeys, exitKey)
	}

	answerKey := ""
	if mode == scriptOptionAnswerModeManual {
		value, _ := out[scriptOptionAnswerKey].(string)
		answerKey = NormalizeScriptInteractionShortcut(value)
		if answerKey != "" {
			out[scriptOptionAnswerKey] = answerKey
		} else {
			delete(out, scriptOptionAnswerKey)
		}
	} else {
		delete(out, scriptOptionAnswerKey)
		delete(out, scriptOptionManualCount)
	}
	if panelMode == scriptOptionPanelModeHold {
		if value, ok := out[scriptOptionPanelShortcut].(string); ok {
			if normalized := NormalizeScriptInteractionShortcut(value); normalized != "" {
				out[scriptOptionPanelShortcut] = normalized
			} else {
				delete(out, scriptOptionPanelShortcut)
			}
		}
	} else {
		delete(out, scriptOptionPanelShortcut)
	}
	out[scriptOptionPanelEnabled] = panelEnabled
	out[scriptOptionAnswerMode] = mode
	out[scriptOptionPanelMode] = panelMode

	config := managedScriptBase(out, panelEnabled)
	config["selfDestructKeys"] = selfDestructKeys
	config["answerMode"] = mode
	if mode == scriptOptionAnswerModeManual && answerKey != "" {
		config["answerKey"] = answerKey
	}
	if debugMode {
		config["debugMode"] = true
		config["quiet"] = false
		config["captureConsole"] = true
	}
	return config
}

func planLegacyManagedConfig(settings map[string]any, capabilities ScriptReleaseCapabilities, debugMode bool) (map[string]any, []string) {
	out := cloneScriptParameters(settings)
	warnings := make([]string, 0, 2)
	stripUnsafe := func(key string) string {
		value, ok := out[key].(string)
		if !ok || strings.TrimSpace(value) == "" {
			return ""
		}
		normalized := NormalizeScriptInteractionShortcut(value)
		if normalized == "" {
			delete(out, key)
			warnings = append(warnings, "托管脚本交互配置包含客户端保留或无效快捷键，已忽略该绑定: "+key)
			return ""
		}
		out[key] = normalized
		return normalized
	}

	mode, _ := out[scriptOptionAnswerMode].(string)
	if mode != scriptOptionAnswerModeAuto && mode != scriptOptionAnswerModeManual {
		mode = scriptOptionAnswerModeManual
	}
	answerKey := ""
	if mode == scriptOptionAnswerModeManual {
		answerKey = stripUnsafe(scriptOptionAnswerKey)
		if answerKey == "" {
			answerKey = scriptOptionDefaultAnswerKey
		}
	} else {
		delete(out, scriptOptionAnswerKey)
		delete(out, scriptOptionManualCount)
	}

	panelEnabled := false
	panelHoldKey := ""
	if panelValue, ok := out[scriptOptionPanelMode].(string); ok {
		panelEnabled = panelValue == scriptOptionPanelModeHold || panelValue == scriptOptionPanelModeAlways
		out[scriptOptionPanelEnabled] = panelEnabled
		if panelValue == scriptOptionPanelModeHold {
			panelHoldKey = stripUnsafe(scriptOptionPanelShortcut)
		} else {
			delete(out, scriptOptionPanelShortcut)
		}
	}
	for name := range out {
		if isScriptExitShortcutAlias(name) {
			delete(out, name)
		}
	}

	recordedExit := ""
	if value, ok := settings[scriptOptionExitShortcut]; ok {
		raw := scriptShortcutDisplayValue(value)
		if text, ok := value.(string); ok {
			raw = text
		}
		if strings.TrimSpace(raw) != "" {
			if normalized := NormalizeScriptInteractionShortcut(raw); normalized != "" &&
				normalized != answerKey && (panelHoldKey == "" || normalized != panelHoldKey) {
				recordedExit = normalized
			} else {
				warnings = append(warnings, "历史自毁按键无效或与生效的答题/面板按键冲突，已按旧默认策略处理")
			}
		}
	}
	delete(out, scriptOptionExitShortcut)
	for name := range out {
		if isOwnedScriptOptionAlias(name) && isScriptExitShortcutAlias(name) {
			delete(out, name)
		}
	}

	selfDestructKeys := []string{}
	if recordedExit != "" && capabilities.Has(ScriptFeatureExitShortcut) {
		selfDestructKeys = append(selfDestructKeys, recordedExit)
	} else {
		// Legacy snapshots keep the two historical defaults, but never keep an
		// implicit key that collides with the effective manual answer key or
		// the active hold-to-show panel key. Explicit schema-1 collisions are
		// rejected at save time instead of being silently rewritten.
		for _, candidate := range []string{scriptOptionLegacyExitKeyOne, scriptOptionLegacyExitKeyTwo} {
			if mode == scriptOptionAnswerModeManual && candidate == answerKey {
				continue
			}
			if panelHoldKey != "" && candidate == panelHoldKey {
				continue
			}
			selfDestructKeys = append(selfDestructKeys, candidate)
		}
	}

	config := managedScriptBase(out, panelEnabled)
	config["selfDestructKeys"] = selfDestructKeys
	config["answerMode"] = mode
	// Legacy native finalizers compare even in auto mode. Keep the historical
	// top-level sentinel so the old default F8 never conflicts with a legacy
	// self-destruct list on older uploaded EXEs; the effective manual key is
	// still carried by the settings layer as before.
	config["answerKey"] = scriptOptionDefaultAnswerKey
	if debugMode {
		config["debugMode"] = true
		config["quiet"] = false
		config["captureConsole"] = true
	}
	return config, warnings
}
