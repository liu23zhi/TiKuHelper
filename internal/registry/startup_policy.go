package registry

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/glebarez/sqlite"
	"github.com/itihey/tikuAdapter/configs"
	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/pkg/logger"
	"github.com/itihey/tikuAdapter/pkg/util"

	"gorm.io/gorm"
)

// ResolveApplicationMode is deliberately independent of GIN_MODE.
func ResolveApplicationMode(configured string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(configured)) {
	case "", "production":
		return "production", nil
	case "development":
		return "development", nil
	default:
		return "", errors.New("TIKU_APP_MODE must be production or development")
	}
}

type adminBootstrapPlan struct {
	exists, initial    bool
	original, password string
	// A stored default credential triggers a startup warning only.
	defaultCredential bool
}

const adminDefaultCredentialWarning = "内置管理员使用公共初始口令，可直接网页登录；请登录后及时修改密码。"

// resolveAdminBootstrap reads the existing credential before any schema writes.
func resolveAdminBootstrap(database *gorm.DB) (adminBootstrapPlan, error) {
	var plan adminBootstrapPlan
	if database != nil && database.Migrator().HasTable(entity.TableNameUser) {
		var row struct{ Password string }
		err := database.Table(entity.TableNameUser).Select("password").Where("id = ?", 1).Take(&row).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return plan, fmt.Errorf("read admin credential: %w", err)
		}
		plan.exists = err == nil
		plan.original = row.Password
	}
	if plan.exists && plan.original != "" {
		if matched, _ := util.VerifyPassword(plan.original, util.FactoryAdminPassword); matched {
			plan.defaultCredential = true
		}
		if strings.HasPrefix(plan.original, "$2a$") || strings.HasPrefix(plan.original, "$2b$") || strings.HasPrefix(plan.original, "$2y$") {
			return plan, nil
		}
		hashed, err := util.HashPassword(plan.original)
		if err != nil {
			return plan, fmt.Errorf("upgrade existing admin credential: %w", err)
		}
		plan.password = hashed
		return plan, nil
	}
	plan.initial = true
	logger.SysWarn(adminDefaultCredentialWarning)
	hashed, err := util.HashPassword(util.FactoryAdminPassword)
	if err != nil {
		return plan, fmt.Errorf("hash admin bootstrap credential: %w", err)
	}
	plan.password = hashed
	return plan, nil
}

func applyAdminBootstrap(database *gorm.DB, plan adminBootstrapPlan) error {
	if database.DryRun {
		return nil
	}
	if plan.initial {
		return applyInitialAdminCredential(database, plan)
	}
	if plan.defaultCredential {
		logger.SysWarn(adminDefaultCredentialWarning)
	}
	if plan.exists && plan.password == "" {
		return nil
	}
	return writeAdminBootstrap(database, plan)
}

func writeAdminBootstrap(database *gorm.DB, plan adminBootstrapPlan) error {
	if plan.exists {
		// Credential versions are byte identities, not text values under the
		// database's potentially case-insensitive collation.
		var predicate string
		switch database.Dialector.Name() {
		case "sqlite":
			predicate = "CAST(password AS BLOB) = CAST(? AS BLOB)"
		case "postgres":
			predicate = "password = ?"
		case "mysql":
			predicate = "CAST(password AS BINARY) = CAST(? AS BINARY)"
		default:
			return errors.New("unsupported driver for admin credential compare-and-swap")
		}
		result := database.Model(&entity.User{}).Where("id = ?", 1).
			Where("("+predicate+" OR (password IS NULL AND ? = ''))", plan.original, plan.original).
			Update("password", plan.password)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errors.New("admin credential changed during bootstrap; refusing overwrite")
		}
		return nil
	}
	return database.Create(initialAdministrator(plan.password)).Error
}

func initialAdministrator(password string) *entity.User {
	return &entity.User{ID: 1, Username: "admin", Password: password, Nickname: "管理员", Role: "admin", Status: "enabled", Balance: 0, RegisterSource: "system"}
}

// SQLite file URI paths are decoded exactly once. url.Parse already decodes
// Path; only Opaque (file:relative) requires unescaping. The same identity feeds
// read-only preflight and directory creation before the original DSN is opened.
func sqliteFilesystemPath(configured string) (string, bool, error) {
	if configured == ":memory:" {
		return "", true, nil
	}
	if !strings.HasPrefix(configured, "file:") {
		return configured, false, nil
	}
	u, err := url.Parse(configured)
	if err != nil || u.Host != "" || u.Fragment != "" {
		return "", false, errors.New("invalid SQLite database URI")
	}
	if u.Query().Get("mode") == "memory" || u.Opaque == ":memory:" {
		return "", true, nil
	}
	path := u.Path
	if u.Opaque != "" {
		path, err = url.PathUnescape(u.Opaque)
		if err != nil {
			return "", false, errors.New("invalid SQLite database URI")
		}
	}
	if path == "" {
		return "", false, errors.New("invalid SQLite database URI")
	}
	return path, false, nil
}

// Inspect existing SQLite credentials through mode=ro. Absent databases are not
// created (nor their directories) until bootstrap validation succeeds.
func preflightAdminBootstrap(config configs.Config) (adminBootstrapPlan, error) {
	if db != nil {
		return resolveAdminBootstrap(db)
	}

	var conn gorm.Dialector
	if config.Database.Driver != "sqlite" {
		conn = ServerDialector(config.Database)
	} else {
		path := config.Database.Path
		if path == "" {
			path = "tiku.db"
		}
		if path == ":memory:" {
			return resolveAdminBootstrap(nil)
		}
		filename, memory, err := sqliteFilesystemPath(path)
		if err != nil {
			return adminBootstrapPlan{}, err
		}
		if memory {
			return resolveAdminBootstrap(nil)
		}
		path = filename
		_, err = os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			return resolveAdminBootstrap(nil)
		}
		if err != nil {
			return adminBootstrapPlan{}, errors.New("cannot inspect SQLite database path")
		}
		absolute, err := filepath.Abs(path)
		if err != nil {
			return adminBootstrapPlan{}, errors.New("invalid SQLite database path")
		}
		readonly := sqliteReadOnlyFileURI(absolute)
		conn = sqlite.Open(readonly)
	}
	inspection, err := gorm.Open(conn, &gorm.Config{Logger: newDatabaseLogger()})
	if err != nil {
		return adminBootstrapPlan{}, errors.New("cannot open database for admin credential preflight")
	}
	sqlDB, err := inspection.DB()
	if err != nil {
		return adminBootstrapPlan{}, errors.New("cannot access admin credential preflight")
	}
	defer sqlDB.Close()
	return resolveAdminBootstrap(inspection)
}

// RegisterDBWithError returns policy failures before the legacy migration path.
func RegisterDBWithError(config configs.Config) (*gorm.DB, error) {
	_, err := ResolveApplicationMode(os.Getenv("TIKU_APP_MODE"))
	if err != nil {
		return nil, err
	}
	config.Database, err = ParseDatabase(os.Getenv("SQL_DSN"), config.Database)
	if err != nil {
		return nil, err
	}
	plan, err := preflightAdminBootstrap(config)
	if err != nil {
		return nil, err
	}
	return registerPreparedDB(config, plan), nil
}

// sqliteReadOnlyFileURI 把绝对文件路径转成 SQLite 能打开的只读 file: URI。
//
// 为什么不能用 `(&url.URL{Scheme:"file", Path: absolute}).String()`：
// 那个写法在 **Windows 上产出非法 URI**。实测（2026-11-11）：
//
//	absolute = `C:\Users\me\run\data\tiku.db`
//	url.URL{...}.String() = `file://C:%5CUsers%5Cme%5Crun%5Cdata%5Ctiku.db`
//
// 两个问题叠加：
//
//	① 反斜杠被转义成 %5C，而 SQLite 只认 `/`
//	② 盘符写成 `file://C:` —— 正确形式是 `file:///C:/...`（三个斜杠：authority 为空 + 绝对路径）
//
// 后果不是「降级」而是**硬失败**：SQLite 报 `invalid SQLite database URI`
// 或 `out of memory`，`preflightAdminBootstrap` 拿不到 inspection ⇒ 生产跑 Windows
// 时启动直接 FATAL。CI 全是 Linux，所以这个 bug 从未在 CI 暴露，
// 只在 Windows 开发者本机表现为「一堆与代码无关的测试假红」。
//
// 正确形式（SQLite 官方要求的 file URI 形态）：
//
//	Linux/macOS:  file:///home/u/data/tiku.db?mode=ro
//	Windows:      file:///C:/Users/u/data/tiku.db?mode=ro
//
// 实现要点：先把路径的分隔符统一成 `/`，再按需补前导 `/` 到「绝对路径」形态，
// 最后一次性交给 url.URL{Scheme:"file", Path: ...} 做百分号转义
// （此时 Path 已是 `/C:/...` 形式，转义后不会出现 %5C）。
func sqliteReadOnlyFileURI(absolute string) string {
	return sqliteFileURI(absolute).String() + "?mode=ro"
}

// sqliteFileURI 返回不带 query 的 file: URI 对象，供需要自行追加参数的调用方复用。
func sqliteFileURI(absolute string) *url.URL {
	slashed := filepath.ToSlash(absolute)
	// Windows 盘符形态 `C:/...`：url.URL 会把它当成相对路径（Path 不以 / 开头），
	// 于是 String() 产出 `file:C:/...` —— 少了 authority 分隔的斜杠。
	// 补成 `/C:/...` 才会得到 `file:///C:/...`。
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	return &url.URL{Scheme: "file", Path: slashed}
}

func SQLiteReadOnlyPath(path string) (string, error) {
	filename, memory, err := sqliteFilesystemPath(path)
	if err != nil || memory {
		return "", errors.New("需要持久化 SQLite 数据库")
	}
	return filepath.Abs(filename)
}
func SQLiteReadOnlyURI(path string) string { return sqliteReadOnlyFileURI(path) }
