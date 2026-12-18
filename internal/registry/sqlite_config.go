package registry

import (
	"github.com/itihey/tikuAdapter/pkg/util"
	"gorm.io/gorm"
)

// sqliteProductionDSN adds connection-local pragmas supported by glebarez's
// SQLite driver. In-memory databases cannot use WAL, so test DSNs are kept
// untouched apart from the driver's own defaults.
//
// 参数定义已下沉到 pkg/util（SQLiteConcurrentDSN / SQLiteProductionDSN）：
// 并发测试与生产必须共用同一份定义，否则会悄悄漂移 —— 手写 DSN 的测试
// 在被锁挡下时断言照样是绿的，覆盖的却是错误分支（见
// task_doc/47-并发测试SQLite-DSN必须与生产一致.md）。这里只做委托，
// 保留函数名与既有调用点不变。
func sqliteProductionDSN(path string) string {
	return util.SQLiteProductionDSN(path)
}

func isSQLiteMemoryPath(path string) bool {
	return util.IsSQLiteMemoryDSN(path)
}

func configureSQLiteConnection(db *gorm.DB, path string) error {
	if db == nil {
		return nil
	}
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)
	if err := db.Exec("PRAGMA busy_timeout = 5000").Error; err != nil {
		return err
	}
	if isSQLiteMemoryPath(path) {
		return nil
	}
	if err := db.Exec("PRAGMA journal_mode = WAL").Error; err != nil {
		return err
	}
	return db.Exec("PRAGMA synchronous = NORMAL").Error
}
