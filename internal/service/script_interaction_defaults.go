package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	ScriptInteractionDefaultsMaxBody = 1024
	scriptInteractionDefaultsKey     = "script_interaction_defaults_v1"
)

var ErrInvalidScriptInteractionDefaults = errors.New("答题模式只能是 auto 或 manual")

// ScriptInteractionDefaults is a starting value for new forms, not a launch setting.
type ScriptInteractionDefaults struct {
	AnswerMode string `json:"answerMode"`
}

func (defaults ScriptInteractionDefaults) valid() bool {
	return defaults.AnswerMode == "auto" || defaults.AnswerMode == "manual"
}

func GetScriptInteractionDefaults(db *gorm.DB) (ScriptInteractionDefaults, error) {
	row, exists, err := getSystemSettingByKey(db, scriptInteractionDefaultsKey)
	if err != nil {
		return ScriptInteractionDefaults{}, err
	}
	if !exists {
		return ScriptInteractionDefaults{AnswerMode: "auto"}, nil
	}
	defaults := ScriptInteractionDefaults{AnswerMode: row.Value}
	if !defaults.valid() {
		return ScriptInteractionDefaults{}, ErrInvalidScriptInteractionDefaults
	}
	return defaults, nil
}

func SaveScriptInteractionDefaults(db *gorm.DB, raw []byte) (ScriptInteractionDefaults, error) {
	defaults, err := parseScriptInteractionDefaults(raw)
	if err != nil {
		return ScriptInteractionDefaults{}, err
	}
	row := entity.SystemSetting{Key: scriptInteractionDefaultsKey, Value: defaults.AnswerMode, Remark: "新建脚本的答题模式初始值"}
	err = db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "key"}},
		DoUpdates: clause.AssignmentColumns([]string{"value", "updated_at"}),
	}).Create(&row).Error
	return defaults, err
}

func parseScriptInteractionDefaults(raw []byte) (ScriptInteractionDefaults, error) {
	// Decode the exact one-member shape so unknown and duplicate keys cannot be silently accepted.
	var defaults ScriptInteractionDefaults
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if start, err := decoder.Token(); err != nil || start != json.Delim('{') {
		return defaults, ErrInvalidScriptInteractionDefaults
	}
	if key, err := decoder.Token(); err != nil || key != "answerMode" {
		return defaults, ErrInvalidScriptInteractionDefaults
	}
	if err := decoder.Decode(&defaults.AnswerMode); err != nil || !defaults.valid() {
		return defaults, ErrInvalidScriptInteractionDefaults
	}
	if end, err := decoder.Token(); err != nil || end != json.Delim('}') {
		return defaults, ErrInvalidScriptInteractionDefaults
	}
	if _, err := decoder.Token(); err != io.EOF {
		return defaults, ErrInvalidScriptInteractionDefaults
	}
	return defaults, nil
}
