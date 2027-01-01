package registry

import (
	"fmt"
	"time"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ensureAuxDeviceAndBootstrapV2Schema adds additive columns for auxiliary CH552
// device tracking and Windows bootstrap v2 protocol versioning across all 4
// database engines (SQLite, MySQL, MariaDB, PostgreSQL).
func ensureAuxDeviceAndBootstrapV2Schema(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	if err := db.AutoMigrate(
		&entity.AuxDevice{},
		&entity.AuxFirmwareVersion{},
		&entity.AuxDeviceUsageLog{},
	); err != nil {
		return fmt.Errorf("auto migrate aux device tables: %w", err)
	}
	m := db.Migrator()
	if m.HasTable(entity.TableNameUserScript) {
		for _, col := range []string{"LauncherProtocolVersion", "ShortEntryProtocolVersion"} {
			if !m.HasColumn(&entity.UserScript{}, col) {
				if err := m.AddColumn(&entity.UserScript{}, col); err != nil {
					return fmt.Errorf("add user_scripts.%s: %w", col, err)
				}
			}
		}
	}
	if m.HasTable(entity.TableNameScriptExchangeToken) {
		for _, col := range []string{"ProtocolVersion", "AuxDeviceSN"} {
			if !m.HasColumn(&entity.ScriptExchangeToken{}, col) {
				if err := m.AddColumn(&entity.ScriptExchangeToken{}, col); err != nil {
					return fmt.Errorf("add script_exchange_tokens.%s: %w", col, err)
				}
			}
		}
	}
	if m.HasTable(entity.TableNameScriptRunSession) {
		if !m.HasColumn(&entity.ScriptRunSession{}, "AuxDeviceSN") {
			if err := m.AddColumn(&entity.ScriptRunSession{}, "AuxDeviceSN"); err != nil {
				return fmt.Errorf("add script_run_sessions.AuxDeviceSN: %w", err)
			}
		}
	}
	if m.HasTable((entity.ClientRunLog{}).TableName()) {
		if !m.HasColumn(&entity.ClientRunLog{}, "AuxDeviceSN") {
			if err := m.AddColumn(&entity.ClientRunLog{}, "AuxDeviceSN"); err != nil {
				return fmt.Errorf("add client_run_logs.AuxDeviceSN: %w", err)
			}
		}
	}
	return retireLegacyBootstrapV1Scripts(db)
}

// retireLegacyBootstrapV1Scripts marks existing v1 (HTA / PowerShell iex) scripts
// as requiring replacement exactly once while preserving remaining uses, schedules,
// and escrow balances.
func retireLegacyBootstrapV1Scripts(db *gorm.DB) error {
	if db == nil || !db.Migrator().HasTable(entity.TableNameUserScript) || !db.Migrator().HasTable(&entity.SystemSetting{}) {
		return nil
	}
	return db.Transaction(func(tx *gorm.DB) error {
		marker := entity.SystemSetting{Key: "script_protocol_v2_retired", Value: "0", Remark: "旧版 HTA/PowerShell 脚本入口已停用"}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&marker).Error; err != nil {
			return err
		}
		claim := tx.Model(&entity.SystemSetting{}).
			Where(map[string]any{"key": marker.Key, "value": "0"}).
			Update("value", "1")
		if claim.Error != nil || claim.RowsAffected == 0 {
			return claim.Error
		}
		if err := tx.Model(&entity.UserScript{}).
			Where("deleted_at IS NULL AND launcher_protocol_version < ?", 2).
			Updates(map[string]any{
				"launcher_needs_replacement": true,
				"launcher_generation":        gorm.Expr("launcher_generation + 1"),
			}).Error; err != nil {
			return err
		}
		if err := tx.Model(&entity.UserScript{}).
			Where("deleted_at IS NULL AND short_entry_address <> '' AND short_entry_protocol_version < ?", 2).
			Updates(map[string]any{
				"short_entry_needs_replacement": true,
				"short_entry_generation":        gorm.Expr("short_entry_generation + 1"),
			}).Error; err != nil {
			return err
		}
		now := time.Now()
		return tx.Model(&entity.ScriptExchangeToken{}).
			Where("used_at IS NULL AND expires_at > ? AND protocol_version < ?", now, 2).
			Update("expires_at", now).Error
	})
}
