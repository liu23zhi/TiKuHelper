package registry

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"

	mysql "github.com/go-sql-driver/mysql"
	"github.com/itihey/tikuAdapter/configs"
	"github.com/jackc/pgx/v5"
	"gorm.io/gorm"
)

// ParseDatabase accepts only explicitly identified SQLite files, Postgres
// URLs or valid native MySQL DSNs. A bad network DSN must never create a DB.
func ParseDatabase(raw string, def configs.DatabaseConfig) (configs.DatabaseConfig, error) {
	raw = strings.TrimSpace(raw)
	d := configs.DatabaseConfig{MySQLPool: def.MySQLPool}
	invalid := errors.New("SQL_DSN 无效，请填写 sqlite:文件路径、MySQL DSN 或 PostgreSQL 连接地址")
	if raw == "" {
		if def.Driver != "" {
			return def, nil
		}
		d.Driver, d.Path = "sqlite", def.Path
		if d.Path == "" {
			d.Path = "tiku.db"
			if os.Getenv("TIKU_BUNDLED") == "1" {
				d.Path = "data/tiku.db"
			}
		}
		return d, nil
	}
	switch {
	case strings.HasPrefix(raw, "sqlite:"), strings.HasPrefix(raw, "file:"), raw == ":memory:":
		d.Driver, d.Path = "sqlite", strings.TrimPrefix(raw, "sqlite:")
		if strings.TrimSpace(d.Path) == "" || strings.HasPrefix(d.Path, "//") || strings.IndexByte(d.Path, 0) >= 0 {
			return configs.DatabaseConfig{}, invalid
		}
		if _, _, err := sqliteFilesystemPath(d.Path); err != nil {
			return configs.DatabaseConfig{}, err
		}
	case strings.HasPrefix(raw, "postgresql://"), strings.HasPrefix(raw, "postgres://"):
		u, err := url.Parse(raw)
		if err != nil || u.Fragment != "" || strings.Trim(u.Path, "/") == "" || (u.Hostname() == "" && u.Query().Get("host") == "") {
			return configs.DatabaseConfig{}, invalid
		}
		if _, err := pgx.ParseConfig(raw); err != nil {
			return configs.DatabaseConfig{}, invalid
		}
		d.Driver, d.DSN = "postgres", raw
	default:
		if strings.Contains(raw, "://") || !strings.Contains(raw, "/") {
			return configs.DatabaseConfig{}, invalid
		}
		cfg, err := mysql.ParseDSN(raw)
		if err != nil || cfg.DBName == "" || (cfg.Net != "tcp" && cfg.Net != "unix" && cfg.Net != "tcp4" && cfg.Net != "tcp6") || (!strings.Contains(raw, "@") && !strings.Contains(raw, "(")) {
			return configs.DatabaseConfig{}, invalid
		}
		d.Driver = "mysql"
		d.DSN, _ = normalizeMySQLDSN(raw)
	}
	return d, nil
}

func ServerDialector(d configs.DatabaseConfig) gorm.Dialector {
	if d.Driver == "postgres" {
		return newPostgresDialector(d.DSN)
	}
	return openMySQLDialector(d.DSN)
}

func ConfigWithError() (configs.Config, error) {
	var c configs.Config
	db, err := ParseDatabase(os.Getenv("SQL_DSN"), c.Database)
	if err != nil {
		return c, err
	}
	c.Database = db
	c.OSS = configs.OSSConfig{EndPoint: os.Getenv("TIKU_OSS_ENDPOINT"), AccessKeyID: os.Getenv("TIKU_OSS_ACCESS_KEY_ID"), AccessKeySecret: os.Getenv("TIKU_OSS_ACCESS_KEY_SECRET"), BucketName: os.Getenv("TIKU_OSS_BUCKET_NAME")}
	if v := strings.TrimSpace(os.Getenv("TIKU_SQP_ENABLED")); v != "" {
		b, e := strconv.ParseBool(v)
		if e != nil {
			return configs.Config{}, errors.New("TIKU_SQP_ENABLED 须为布尔值")
		}
		c.SQPProxy.Enabled = &b
	}
	pool := &c.Database.MySQLPool
	for k, dst := range map[string]*int{
		"TIKU_DB_MAX_OPEN": &pool.MaxOpenConns, "TIKU_DB_MAX_IDLE": &pool.MaxIdleConns,
		"TIKU_DB_LIFETIME_SECONDS": &pool.ConnMaxLifetimeSeconds, "TIKU_DB_IDLE_SECONDS": &pool.ConnMaxIdleTimeSeconds,
		"TIKU_SQP_TIMEOUT_SECONDS": &c.SQPProxy.TimeoutSeconds, "TIKU_SQP_MAX_CONCURRENT": &c.SQPProxy.MaxConcurrent,
	} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			n, e := strconv.Atoi(v)
			if e != nil || n <= 0 {
				return configs.Config{}, fmt.Errorf("%s 须为正整数", k)
			}
			*dst = n
		}
	}
	return c, nil
}
