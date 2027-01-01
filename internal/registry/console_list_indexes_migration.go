package registry

import (
	"fmt"
	"strings"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

const consoleListIndexesMigrationKey = "console_list_indexes_v1"

// Install these indexes independently of AutoMigrate so that preserved legacy
// quota schemas and databases already carrying the large-table flag upgrade.
func ensureConsoleListIndexes(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	specs := []tableCompositeIndexSpec{
		{model: &entity.AccessToken{}, table: entity.TableNameAccessToken, name: "idx_access_tokens_script_id_id", columns: []string{"script_id", "id"}},
		{model: &entity.AccessToken{}, table: entity.TableNameAccessToken, name: "idx_access_tokens_user_script_id_id", columns: []string{"user_id", "script_id", "id"}},
		{model: &entity.UserScript{}, table: entity.TableNameUserScript, name: "idx_user_scripts_deleted_id", columns: []string{"deleted_at", "id"}},
		{model: &entity.UserScript{}, table: entity.TableNameUserScript, name: "idx_user_scripts_user_deleted_id", columns: []string{"user_id", "deleted_at", "id"}},
		{model: &entity.UserScript{}, table: entity.TableNameUserScript, name: "idx_user_scripts_agreement_release_id", columns: []string{"agreement_release_id", "id"}},
		{model: &entity.ScriptRunSession{}, table: entity.TableNameScriptRunSession, name: "idx_script_run_sessions_script_id_id", columns: []string{"script_id", "id"}},
	}
	for _, spec := range specs {
		if db.Migrator().HasIndex(spec.model, spec.name) {
			continue
		}
		columns := make([]string, len(spec.columns))
		for i, column := range spec.columns {
			columns[i] = quoteBillingIdentifier(column)
		}
		statement := fmt.Sprintf("CREATE INDEX %s ON %s (%s)", quoteBillingIdentifier(spec.name), quoteBillingIdentifier(spec.table), strings.Join(columns, ", "))
		if err := db.Exec(schemaDDL(db, statement)).Error; err != nil {
			return fmt.Errorf("创建管理列表索引 %s 失败: %w", spec.name, err)
		}
	}
	// The MySQL list uses these index names explicitly. A restored marker alone
	// cannot substitute for verifying that they are available before serving it.
	if systemSettingFlagIsSet(db, consoleListIndexesMigrationKey) {
		return nil
	}
	return setSystemSettingFlag(db, consoleListIndexesMigrationKey)
}
