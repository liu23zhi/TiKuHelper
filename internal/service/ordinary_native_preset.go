package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	OrdinaryNativePresetSchema    = "ordinary-native-options/v1"
	OrdinaryNativePresetMaxBody   = 32 << 10
	ordinaryNativePresetSchemaV2  = "ordinary-native-options/v2"
	ordinaryNativePresetKey       = "ordinary_native_preset_v1" // Both schemas share the original row.
	ordinaryNativePanelKeyPrefix  = "common.settings.windows-panel-"
	ordinaryNativePanelFieldCount = 6
	ordinaryNativeExtraFieldCount = 7
)

var (
	ErrInvalidOrdinaryNativePreset = errors.New("普通原生预置不符合配置格式")
	windowsDeviceName              = regexp.MustCompile("(?i)^(?:CON|PRN|AUX|NUL|COM[1-9¹²³]|LPT[1-9¹²³])(?:[.]|$)")
)

// OrdinaryNativePreset is an export envelope, never a launch or script setting.
// Only Config can be written to an ordinary T22 options file; Note is inert.
type OrdinaryNativePreset struct {
	Schema string               `json:"schema"`
	Config OrdinaryNativeConfig `json:"config"`
	Note   string               `json:"note"`
}

type OrdinaryNativeConfig struct {
	DataDir  string                 `json:"dataDir"`
	Settings OrdinaryNativeSettings `json:"settings"`
}

type OrdinaryNativeSettings struct {
	Enabled   bool   `json:"common.settings.windows-panel-enabled"`
	Collapsed bool   `json:"common.settings.windows-panel-collapsed"`
	Top       int    `json:"common.settings.windows-panel-top"`
	Right     int    `json:"common.settings.windows-panel-right"`
	Width     int    `json:"common.settings.windows-panel-width"`
	Theme     string `json:"common.settings.windows-panel-theme"`

	// A nil preference keeps the native client's default rather than exporting
	// an override. Explicit false is a valid override, not an omission.
	ExtensionEnabled         *bool   `json:"common.settings.extension-enabled,omitempty"`
	AnswerThreads            *int    `json:"common.settings.windows-answer-threads,omitempty"`
	EnableAnswer             *bool   `json:"cx.new.study.enableAnswer,omitempty"`
	EnableAIFallbackAnswer   *bool   `json:"cx.new.study.enableAIFallbackAnswer,omitempty"`
	UseAsyncTikuSearch       *bool   `json:"cx.new.study.useAsyncTikuSearch,omitempty"`
	AIFallbackFailureAction  *string `json:"cx.new.study.aiFallbackFailureAction,omitempty"`
	EnableLocalQuestionCache *bool   `json:"cx.new.study.enableLocalQuestionCache,omitempty"`
}

func defaultOrdinaryNativePreset() OrdinaryNativePreset {
	return OrdinaryNativePreset{
		Schema: OrdinaryNativePresetSchema,
		Config: OrdinaryNativeConfig{
			DataDir:  "chaoxing_plus_data",
			Settings: OrdinaryNativeSettings{Enabled: true, Collapsed: true, Top: 16, Right: 16, Width: 460, Theme: "pink"},
		},
	}
}

func GetOrdinaryNativePreset(db *gorm.DB) (OrdinaryNativePreset, error) {
	row, exists, err := getSystemSettingByKey(db, ordinaryNativePresetKey)
	if err != nil {
		return OrdinaryNativePreset{}, err
	}
	if !exists {
		return defaultOrdinaryNativePreset(), nil
	}
	preset, err := parseOrdinaryNativePreset([]byte(row.Value))
	if err != nil {
		logger.SysWarn("普通原生配置预置读取解析失败，已回退默认预置：" + err.Error())
		return defaultOrdinaryNativePreset(), nil
	}
	return preset, nil
}

func SaveOrdinaryNativePreset(db *gorm.DB, raw []byte) (OrdinaryNativePreset, error) {
	preset, err := parseOrdinaryNativePreset(raw)
	if err != nil {
		return OrdinaryNativePreset{}, err
	}
	// Keep stored UNC presets readable so an administrator can correct them.
	if strings.HasPrefix(strings.ReplaceAll(preset.Config.DataDir, "/", `\`), `\\`) {
		return OrdinaryNativePreset{}, fmt.Errorf("%w：请使用本机数据目录", ErrInvalidOrdinaryNativePreset)
	}
	encoded, err := json.Marshal(preset)
	if err != nil {
		return OrdinaryNativePreset{}, err
	}
	row := entity.SystemSetting{Key: ordinaryNativePresetKey, Value: string(encoded), Remark: "普通原生配置预置（只读导出）"}
	err = db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "key"}},
		DoUpdates: clause.AssignmentColumns([]string{"value", "updated_at"}),
	}).Create(&row).Error
	return preset, err
}

func parseOrdinaryNativePreset(raw []byte) (OrdinaryNativePreset, error) {
	var preset OrdinaryNativePreset
	if !validPresetUnicode(raw) {
		return preset, ErrInvalidOrdinaryNativePreset
	}
	root, ok := presetObject(raw, 3, 3)
	if !ok || !presetValue(root["schema"], &preset.Schema) ||
		(preset.Schema != OrdinaryNativePresetSchema && preset.Schema != ordinaryNativePresetSchemaV2) {
		return preset, ErrInvalidOrdinaryNativePreset
	}
	if !presetValue(root["note"], &preset.Note) || utf16Units(preset.Note) > 2048 || strings.ContainsRune(preset.Note, 0) {
		return preset, fmt.Errorf("%w：说明最多 2048 个 UTF-16 单元，不能含 NUL", ErrInvalidOrdinaryNativePreset)
	}
	config, ok := presetObject(root["config"], 2, 2)
	if !ok || !presetValue(config["dataDir"], &preset.Config.DataDir) || !validOrdinaryNativeDataDir(preset.Config.DataDir) {
		return preset, fmt.Errorf("%w：请输入有效的普通 Windows 数据目录", ErrInvalidOrdinaryNativePreset)
	}
	minFields, maxFields := ordinaryNativePanelFieldCount, ordinaryNativePanelFieldCount
	if preset.Schema == ordinaryNativePresetSchemaV2 {
		minFields++
		maxFields += ordinaryNativeExtraFieldCount
	}
	settings, ok := presetObject(config["settings"], minFields, maxFields)
	panel := &preset.Config.Settings
	if !ok ||
		!presetValue(settings[ordinaryNativePanelKeyPrefix+"enabled"], &panel.Enabled) ||
		!presetValue(settings[ordinaryNativePanelKeyPrefix+"collapsed"], &panel.Collapsed) ||
		!presetValue(settings[ordinaryNativePanelKeyPrefix+"top"], &panel.Top) ||
		!presetValue(settings[ordinaryNativePanelKeyPrefix+"right"], &panel.Right) ||
		!presetValue(settings[ordinaryNativePanelKeyPrefix+"width"], &panel.Width) ||
		!presetValue(settings[ordinaryNativePanelKeyPrefix+"theme"], &panel.Theme) ||
		panel.Top < 0 || panel.Top > 10000 || panel.Right < 0 || panel.Right > 10000 ||
		panel.Width < 320 || panel.Width > 800 ||
		(panel.Theme != "pink" && panel.Theme != "blue" && panel.Theme != "green") {
		return preset, fmt.Errorf("%w：面板开关、位置、宽度或主题无效", ErrInvalidOrdinaryNativePreset)
	}
	if preset.Schema == ordinaryNativePresetSchemaV2 && !parseOrdinaryNativePreferences(settings, panel) {
		return preset, fmt.Errorf("%w：普通会话参数无效", ErrInvalidOrdinaryNativePreset)
	}
	return preset, nil
}

func parseOrdinaryNativePreferences(settings map[string]json.RawMessage, dest *OrdinaryNativeSettings) bool {
	return takeOptionalPresetValue(settings, "common.settings.extension-enabled", &dest.ExtensionEnabled) &&
		takeOptionalPresetValue(settings, "common.settings.windows-answer-threads", &dest.AnswerThreads) &&
		(dest.AnswerThreads == nil || (*dest.AnswerThreads >= 1 && *dest.AnswerThreads <= 4)) &&
		takeOptionalPresetValue(settings, "cx.new.study.enableAnswer", &dest.EnableAnswer) &&
		takeOptionalPresetValue(settings, "cx.new.study.enableAIFallbackAnswer", &dest.EnableAIFallbackAnswer) &&
		takeOptionalPresetValue(settings, "cx.new.study.useAsyncTikuSearch", &dest.UseAsyncTikuSearch) &&
		takeOptionalPresetValue(settings, "cx.new.study.aiFallbackFailureAction", &dest.AIFallbackFailureAction) &&
		(dest.AIFallbackFailureAction == nil || *dest.AIFallbackFailureAction == "pause" || *dest.AIFallbackFailureAction == "skip") &&
		takeOptionalPresetValue(settings, "cx.new.study.enableLocalQuestionCache", &dest.EnableLocalQuestionCache) &&
		len(settings) == ordinaryNativePanelFieldCount // Only the previously checked panel keys may remain.
}

func takeOptionalPresetValue[T bool | int | string](settings map[string]json.RawMessage, key string, dest **T) bool {
	raw, exists := settings[key]
	if !exists {
		return true
	}
	var value T
	if !presetValue(raw, &value) {
		return false
	}
	*dest = &value
	delete(settings, key)
	return true
}

// Bounded member counts plus exact name lookups separate unknown or missing
// keys from legitimate zero values. Reject duplicate keys before decoding.
func presetObject(raw []byte, minCount, maxCount int) (map[string]json.RawMessage, bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if start, err := decoder.Token(); err != nil || start != json.Delim('{') {
		return nil, false
	}
	fields := make(map[string]json.RawMessage, maxCount)
	for decoder.More() {
		token, err := decoder.Token()
		name, ok := token.(string)
		if err != nil || !ok || fields[name] != nil || len(fields) == maxCount {
			return nil, false
		}
		var value json.RawMessage
		if decoder.Decode(&value) != nil {
			return nil, false
		}
		fields[name] = value
	}
	if end, err := decoder.Token(); err != nil || end != json.Delim('}') || len(fields) < minCount {
		return nil, false
	}
	_, err := decoder.Token()
	return fields, err == io.EOF
}

func presetValue[T bool | int | string](raw json.RawMessage, dest *T) bool {
	return len(raw) != 0 && !bytes.Equal(raw, []byte("null")) && json.Unmarshal(raw, dest) == nil
}

// encoding/json otherwise replaces malformed UTF-8 and lone escaped
// surrogates instead of preserving/rejecting them.
func validPresetUnicode(raw []byte) bool {
	if !utf8.Valid(raw) {
		return false
	}
	for i := 0; i+1 < len(raw); i++ {
		if raw[i] != '\\' {
			continue
		}
		i++
		if raw[i] != 'u' || i+4 >= len(raw) {
			continue
		}
		unit, err := strconv.ParseUint(string(raw[i+1:i+5]), 16, 16)
		if err != nil || (unit >= 0xdc00 && unit <= 0xdfff) {
			return false
		}
		i += 4
		if unit < 0xd800 || unit > 0xdbff {
			continue
		}
		if i+6 >= len(raw) || raw[i+1] != '\\' || raw[i+2] != 'u' {
			return false
		}
		low, err := strconv.ParseUint(string(raw[i+3:i+7]), 16, 16)
		if err != nil || low < 0xdc00 || low > 0xdfff {
			return false
		}
		i += 6
	}
	return true
}

func utf16Units(value string) int {
	count := 0
	for _, c := range value {
		count++
		if c > 0xffff {
			count++
		}
	}
	return count
}

// Validate path syntax without opening it. Reading a legacy preset still
// accepts standard UNC syntax. New saves require local storage.
func validOrdinaryNativeDataDir(value string) bool {
	if value == "" || utf16Units(value) > 1023 || strings.HasPrefix(value, "-") ||
		strings.Trim(value, "\t\n\v\f\r \u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000\ufeff") != value {
		return false
	}
	for _, c := range value {
		if c < 32 || c == 127 || strings.ContainsRune("\"<>|?*!%^&;$", c) {
			return false
		}
	}
	path := strings.ReplaceAll(value, "/", "\\")
	dos := len(path) >= 3 && ((path[0] >= 'a' && path[0] <= 'z') || (path[0] >= 'A' && path[0] <= 'Z')) && path[1:3] == ":\\"
	switch {
	case dos:
		path = path[3:]
	case strings.HasPrefix(path, "\\\\"):
		if strings.Contains(path, ":") {
			return false
		}
		parts := strings.SplitN(path[2:], "\\", 3)
		if len(parts) < 2 || parts[0] == "" || parts[0] == "." || parts[0] == ".." {
			return false
		}
		switch strings.ToLower(parts[1]) {
		case "", ".", "..", "pipe", "mailslot":
			return false
		}
		if len(parts) == 2 {
			return true
		}
		path = parts[2]

		// T22's standard-UNC tail uses a JavaScript dot without dotAll.
		if strings.ContainsAny(path, "\u2028\u2029") {
			return false
		}
	case strings.HasPrefix(path, "\\"):
		return false
	}
	if strings.Contains(path, ":") {
		return false
	}
	for _, part := range strings.Split(path, "\\") {
		if part == "" || part == "." || part == ".." {
			continue
		}
		if strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") || windowsDeviceName.MatchString(part) {
			return false
		}
	}
	return true
}
