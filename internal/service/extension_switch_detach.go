package service

import (
	"github.com/itihey/tikuAdapter/internal/entity"
	"gorm.io/gorm"
)

// Called inside the transaction that ends the binding. Delete the whole
// current row, including its proof association. Hourly keys are independent.
func detachExtensionSwitch(tx *gorm.DB, filter string, args ...any) error {
	// A generated DAO may have already selected the users table on tx.
	// Check the switch table independently of that statement.
	if !devicePoolSession(tx).Migrator().HasTable("extension_switch_states") {
		return nil // deployments predating switch reporting
	}
	return devicePoolSession(tx).Where(filter, args...).Delete(&entity.ExtensionSwitchState{}).Error
}

// Use binding IDs for account-scoped and bounded batch operations. A device
// may already have moved to another account with a different binding ID.
func detachBindingSwitches(tx *gorm.DB, filter string, args ...any) error {
	ids := devicePoolSession(tx).Model(&entity.AccountDeviceBinding{}).Select("id").Where(filter, args...)
	return detachExtensionSwitch(tx, "binding_id IN (?)", ids)
}
