package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	ScriptInteractionDefaultsMaxBody = 1024
	scriptInteractionDefaultsKey     = "script_interaction_defaults_v1"
	scriptManualAnswerCountMax       = 1<<53 - 1 // JavaScript Number.MAX_SAFE_INTEGER.
)

var (
	ErrInvalidScriptInteractionDefaults = errors.New("脚本交互默认值不符合配置格式")
	interactionShortcutBase             = regexp.MustCompile(`^(?:[A-Z0-9]|F(?:[1-9]|1[0-9]|2[0-4]))$`)
)

// ScriptInteractionDefaults is a set of initial form values, not launch settings.
type ScriptInteractionDefaults struct {
	AnswerMode        string `json:"answerMode"`
	AnswerKey         string `json:"answerKey"`
	ExitKey           string `json:"exitKey"`
	PanelMode         string `json:"panelMode"`
	PanelKey          string `json:"panelKey"`
	ManualAnswerCount int64  `json:"manualAnswerCount"`
	DeepThinking      bool   `json:"deepThinking"`
}

func scriptInteractionDefaultsForMode(mode string) ScriptInteractionDefaults {
	return ScriptInteractionDefaults{AnswerMode: mode, PanelMode: "always", ManualAnswerCount: 1, DeepThinking: true}
}

func GetScriptInteractionDefaults(db *gorm.DB) (ScriptInteractionDefaults, error) {
	row, exists, err := getSystemSettingByKey(db, scriptInteractionDefaultsKey)
	if err != nil {
		return ScriptInteractionDefaults{}, err
	}
	if !exists {
		return scriptInteractionDefaultsForMode("auto"), nil
	}
	if row.Value == "auto" || row.Value == "manual" {
		return scriptInteractionDefaultsForMode(row.Value), nil
	}
	defaults, _, err := parseScriptInteractionDefaults([]byte(row.Value))
	if err != nil {
		logger.SysWarn("脚本交互默认值配置存在无效或已保留项，读取时已降级兼容：" + err.Error())
		return recoverScriptInteractionDefaults([]byte(row.Value)), nil
	}
	return defaults, nil
}

func recoverScriptInteractionDefaults(raw []byte) ScriptInteractionDefaults {
	defaults := scriptInteractionDefaultsForMode("auto")
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return defaults
	}
	if v, ok := obj["answerMode"]; ok {
		var mode string
		if json.Unmarshal(v, &mode) == nil && (mode == "auto" || mode == "manual") {
			defaults.AnswerMode = mode
		}
	}
	if v, ok := obj["panelMode"]; ok {
		var mode string
		if json.Unmarshal(v, &mode) == nil && (mode == "always" || mode == "hold" || mode == "never") {
			defaults.PanelMode = mode
		}
	}
	if v, ok := obj["manualAnswerCount"]; ok {
		dec := json.NewDecoder(bytes.NewReader(v))
		dec.UseNumber()
		if tok, err := dec.Token(); err == nil {
			if num, ok := tok.(json.Number); ok {
				if count, err := num.Int64(); err == nil && count > 0 && count <= scriptManualAnswerCountMax {
					defaults.ManualAnswerCount = count
				}
			}
		}
	}
	if v, ok := obj["deepThinking"]; ok {
		var deep bool
		if json.Unmarshal(v, &deep) == nil {
			defaults.DeepThinking = deep
		}
	}
	salvageShortcut := func(field string) string {
		v, ok := obj[field]
		if !ok {
			return ""
		}
		var rawKey string
		if json.Unmarshal(v, &rawKey) != nil || rawKey == "" {
			return ""
		}
		return NormalizeScriptInteractionShortcut(rawKey)
	}
	defaults.AnswerKey = salvageShortcut("answerKey")
	defaults.ExitKey = salvageShortcut("exitKey")
	defaults.PanelKey = salvageShortcut("panelKey")

	used := make(map[string]bool, 3)
	for _, slot := range []struct {
		key    *string
		active bool
	}{
		{&defaults.AnswerKey, defaults.AnswerMode == "manual"},
		{&defaults.ExitKey, true},
		{&defaults.PanelKey, defaults.PanelMode == "hold"},
	} {
		if *slot.key == "" || !slot.active {
			continue
		}
		if used[*slot.key] {
			*slot.key = ""
			continue
		}
		used[*slot.key] = true
	}
	if defaults.AnswerMode == "manual" && defaults.AnswerKey == "" {
		defaults.AnswerMode = "auto"
	}
	if defaults.PanelMode == "hold" && defaults.PanelKey == "" {
		defaults.PanelMode = "always"
	}
	return defaults
}

func SaveScriptInteractionDefaults(db *gorm.DB, raw []byte) (ScriptInteractionDefaults, error) {
	defaults, legacy, err := parseScriptInteractionDefaults(raw)
	if err != nil {
		return ScriptInteractionDefaults{}, err
	}
	// Keep the previous representation for mode-only requests. They set a mode
	// without any shortcut or panel override; a legacy manual mode needs no key.
	value := defaults.AnswerMode
	if !legacy {
		encoded, err := json.Marshal(defaults)
		if err != nil {
			return ScriptInteractionDefaults{}, err
		}
		value = string(encoded)
	}
	row := entity.SystemSetting{Key: scriptInteractionDefaultsKey, Value: value, Remark: "新建脚本的交互初始值"}
	err = db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "key"}},
		DoUpdates: clause.AssignmentColumns([]string{"value", "remark", "updated_at"}),
	}).Create(&row).Error
	return defaults, err
}

func parseScriptInteractionDefaults(raw []byte) (ScriptInteractionDefaults, bool, error) {
	// Decode exact member types; do not accept duplicates, unknown fields,
	// nulls, case variants of field names, partial bundles, or trailing JSON.
	defaults := scriptInteractionDefaultsForMode("")
	fields := map[string]any{
		"answerMode":        &defaults.AnswerMode,
		"answerKey":         &defaults.AnswerKey,
		"exitKey":           &defaults.ExitKey,
		"panelMode":         &defaults.PanelMode,
		"panelKey":          &defaults.PanelKey,
		"manualAnswerCount": &defaults.ManualAnswerCount,
		"deepThinking":      &defaults.DeepThinking,
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if start, err := decoder.Token(); err != nil || start != json.Delim('{') {
		return defaults, false, ErrInvalidScriptInteractionDefaults
	}
	for decoder.More() {
		key, err := decoder.Token()
		name, _ := key.(string)
		dest, ok := fields[name]
		if err != nil || !ok {
			return defaults, false, ErrInvalidScriptInteractionDefaults
		}
		value, err := decoder.Token()
		if err != nil || !setScriptInteractionDefaultField(dest, value) {
			return defaults, false, ErrInvalidScriptInteractionDefaults
		}
		delete(fields, name)
	}
	if end, err := decoder.Token(); err != nil || end != json.Delim('}') {
		return defaults, false, ErrInvalidScriptInteractionDefaults
	}
	if _, err := decoder.Token(); err != io.EOF {
		return defaults, false, ErrInvalidScriptInteractionDefaults
	}
	if defaults.AnswerMode != "auto" && defaults.AnswerMode != "manual" {
		return defaults, false, fmt.Errorf("%w：答题模式只能是 auto 或 manual", ErrInvalidScriptInteractionDefaults)
	}
	if len(fields) == 6 {
		return defaults, true, nil
	}
	_, missingCount := fields["manualAnswerCount"]
	_, missingThinking := fields["deepThinking"]
	legacyBundle := len(fields) == 2 && missingCount && missingThinking
	if (len(fields) != 0 && !legacyBundle) ||
		(defaults.PanelMode != "always" && defaults.PanelMode != "hold" && defaults.PanelMode != "never") {
		return defaults, false, ErrInvalidScriptInteractionDefaults
	}
	used := make(map[string]string, 3)
	for _, shortcut := range []struct {
		label    string
		key      *string
		active   bool
		required bool
	}{
		{"答题按键", &defaults.AnswerKey, defaults.AnswerMode == "manual", defaults.AnswerMode == "manual"},
		{"自毁按键", &defaults.ExitKey, true, false},
		{"面板切换按键", &defaults.PanelKey, defaults.PanelMode == "hold", defaults.PanelMode == "hold"},
	} {
		if *shortcut.key == "" {
			if shortcut.required {
				return defaults, false, fmt.Errorf("%w：请录制%s", ErrInvalidScriptInteractionDefaults, shortcut.label)
			}
			continue
		}
		key := NormalizeScriptInteractionShortcut(*shortcut.key)
		if key == "" {
			return defaults, false, fmt.Errorf("%w：%s不受支持，或会触发/干扰考试客户端，请换一个组合", ErrInvalidScriptInteractionDefaults, shortcut.label)
		}
		*shortcut.key = key
		if shortcut.active {
			if other, exists := used[key]; exists {
				return defaults, false, fmt.Errorf("%w：%s不能与%s相同", ErrInvalidScriptInteractionDefaults, shortcut.label, other)
			}
			used[key] = shortcut.label
		}
	}
	return defaults, false, nil
}

func setScriptInteractionDefaultField(dst, value any) bool {
	switch dest := dst.(type) {
	case *string:
		if v, ok := value.(string); ok {
			*dest = v
			return true
		}
	case *bool:
		if v, ok := value.(bool); ok {
			*dest = v
			return true
		}
	case *int64:
		if v, ok := value.(json.Number); ok {
			if count, err := v.Int64(); err == nil && count > 0 && count <= scriptManualAnswerCountMax {
				*dest = count
				return true
			}
		}
	}
	return false
}

// Keep the accepted keys and modifier order aligned with the web recorder
// (web/src/utils/scriptInteraction.mjs). OS-reserved combinations stay invalid.
// NormalizeScriptInteractionShortcut canonicalizes a script hotkey, returning
// empty for malformed values or combinations reserved by the exam client.
func NormalizeScriptInteractionShortcut(value string) string {
	modifiers := [...]string{"Ctrl", "Alt", "Shift"}
	var used [3]bool
	base := ""
	for _, part := range strings.Split(value, "+") {
		modifier := -1
		for i, name := range modifiers {
			if strings.EqualFold(name, part) {
				modifier = i
				break
			}
		}
		if modifier >= 0 {
			if used[modifier] {
				return ""
			}
			used[modifier] = true
			continue
		}
		if base != "" {
			return ""
		}
		switch strings.ToLower(part) {
		case " ":
			base = "Space"
		case "up", "down", "left", "right":
			part = "arrow" + part
			fallthrough
		default:
			if upper := strings.ToUpper(part); interactionShortcutBase.MatchString(upper) {
				base = upper
			} else {
				for _, name := range [...]string{"Space", "Enter", "Insert", "Delete", "Home", "End", "PageUp", "PageDown", "ArrowUp", "ArrowDown", "ArrowLeft", "ArrowRight"} {
					if strings.ToLower(part) == strings.ToLower(name) {
						base = name
						break
					}
				}
			}
		}
		if base == "" {
			return ""
		}
	}
	if base == "" || (used[0] && (base == "W" || base == "Q" || base == "R" || base == "F4")) ||
		(used[0] && used[2] && (base == "I" || base == "J")) ||
		base == "F5" || base == "F11" || base == "F12" ||
		(used[1] && (base == "Space" || base == "ArrowLeft" || base == "ArrowRight" || (len(base) > 1 && base[0] == 'F'))) {
		return ""
	}
	keys := make([]string, 0, 4)
	for i, name := range modifiers {
		if used[i] {
			keys = append(keys, name)
		}
	}
	return strings.Join(append(keys, base), "+")
}
