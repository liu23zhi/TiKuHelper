package registry

import (
	"fmt"

	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

// The old unique GORM index must go before MySQL can widen the label to
// LONGTEXT. SQLite already accepts long values in VARCHAR(64), so the quiet
// SQLite dialector intentionally leaves that column alone and avoids copying
// the executable blobs. AutoMigrate creates the table or adds the history marker.
func migrateScriptVersionSchema(db *gorm.DB) error {
	const legacyLabelIndex = "idx_script_versions_version"
	version := &entity.ScriptVersion{}
	migrator := db.Migrator()
	if migrator.HasIndex(version, legacyLabelIndex) {
		if err := migrator.DropIndex(version, legacyLabelIndex); err != nil {
			return fmt.Errorf("drop legacy script version label index: %w", err)
		}
	}
	if err := db.AutoMigrate(version); err != nil {
		return fmt.Errorf("migrate script version labels and upload history: %w", err)
	}
	return nil
}

// Add the multiplier only. Existing fixed prices and explicit zero multipliers
// are financial data, not an invitation to rewrite an account's tariff at boot.
func ensureScriptPriceMultiplierSchema(db *gorm.DB) error {
	if db == nil || !db.Migrator().HasTable(entity.TableNameUserScript) {
		return nil
	}
	if !db.Migrator().HasColumn(&entity.UserScript{}, "AnswerPriceMultiplier") {
		if err := db.Migrator().AddColumn(&entity.UserScript{}, "AnswerPriceMultiplier"); err != nil {
			return fmt.Errorf("add script answer price multiplier: %w", err)
		}
	}
	return nil
}
