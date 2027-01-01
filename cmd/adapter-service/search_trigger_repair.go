package main

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/itihey/tikuAdapter/internal/tikuindex"
	"golang.org/x/term"
	gormmysql "gorm.io/driver/mysql"
	"gorm.io/gorm"
	gormlog "gorm.io/gorm/logger"
)

func searchTriggerDSN(raw string) (*mysqldriver.Config, error) {
	cfg, err := mysqldriver.ParseDSN(strings.TrimSpace(raw))
	if err != nil || cfg.DBName == "" {
		return nil, errors.New("需要指定库名的 MySQL 或 MariaDB 连接串")
	}
	switch cfg.Net {
	case "tcp", "tcp4", "tcp6", "unix":
	default:
		return nil, errors.New("连接串需要指定 TCP 地址或本地套接字")
	}
	// The one-shot connection issues fixed DDL. Do not execute extra SQL or
	// downgrade a requested TLS connection through DSN session parameters.
	cfg.Params = nil
	cfg.MultiStatements = false
	cfg.AllowAllFiles = false
	cfg.AllowCleartextPasswords = false
	if cfg.TLSConfig == "preferred" {
		cfg.TLSConfig = "skip-verify"
	}
	cfg.AllowFallbackToPlaintext = false
	if cfg.Timeout <= 0 {
		cfg.Timeout = 10 * time.Second
	}
	return cfg, nil
}

func checkSearchTriggerTarget(app, admin *mysqldriver.Config) error {
	if app.Net != admin.Net || app.Addr != admin.Addr || app.DBName != admin.DBName {
		return errors.New("DBA 连接必须使用与 SQL_DSN 相同的地址和库名")
	}
	return nil
}

func readSearchTriggerDSN(input *os.File, prompts io.Writer) (string, error) {
	const maxSize = 8192
	if term.IsTerminal(int(input.Fd())) {
		fmt.Fprint(prompts, "输入 DBA 数据库连接串（不回显） ")
		raw, err := term.ReadPassword(int(input.Fd()))
		fmt.Fprintln(prompts)
		if err == nil && len(raw) > 0 && len(raw) <= maxSize {
			return string(raw), nil
		}
	} else {
		scanner := bufio.NewScanner(input)
		scanner.Buffer(make([]byte, 256), maxSize+1)
		if scanner.Scan() && scanner.Text() != "" {
			return scanner.Text(), nil
		}
	}
	return "", errors.New("请从终端或标准输入提供一行 DBA 数据库连接串")
}

func openSearchTriggerDB(ctx context.Context, cfg *mysqldriver.Config) (*gorm.DB, func(), error) {
	connector, err := mysqldriver.NewConnector(cfg)
	if err != nil {
		return nil, nil, errors.New("无法初始化数据库连接，请核对连接串和 TLS 设置")
	}
	pool := sql.OpenDB(connector)
	pool.SetMaxOpenConns(1)
	pool.SetMaxIdleConns(1)
	if err := pool.PingContext(ctx); err != nil {
		pool.Close()
		return nil, nil, errors.New("无法连接数据库，请核对账号、地址和 TLS 设置")
	}
	db, err := gorm.Open(gormmysql.New(gormmysql.Config{
		Conn: pool, SkipInitializeWithVersion: true, DisableWithReturning: true,
	}), &gorm.Config{DisableAutomaticPing: true, Logger: gormlog.Default.LogMode(gormlog.Silent)})
	if err != nil {
		pool.Close()
		return nil, nil, errors.New("无法初始化数据库会话")
	}
	return db.WithContext(ctx), func() { _ = pool.Close() }, nil
}

func runSearchTriggerRepair(parent context.Context, applicationDSN string, input *os.File, output, prompts io.Writer) error {
	appConfig, err := searchTriggerDSN(applicationDSN)
	if err != nil {
		return fmt.Errorf("SQL_DSN 无法用于触发器维护（%w）", err)
	}
	adminDSN, err := readSearchTriggerDSN(input, prompts)
	if err != nil {
		return err
	}
	adminConfig, err := searchTriggerDSN(adminDSN)
	if err != nil {
		return fmt.Errorf("DBA 连接无效（%w）", err)
	}
	if err = checkSearchTriggerTarget(appConfig, adminConfig); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(parent, 90*time.Second)
	defer cancel()
	appDB, closeApp, err := openSearchTriggerDB(ctx, appConfig)
	if err != nil {
		return fmt.Errorf("应用连接失败（%w）", err)
	}
	defer closeApp()
	adminDB, closeAdmin, err := openSearchTriggerDB(ctx, adminConfig)
	if err != nil {
		return fmt.Errorf("DBA 连接失败（%w）", err)
	}
	defer closeAdmin()
	changed, err := tikuindex.ProvisionMySQLTriggers(appDB, adminDB)
	if err != nil {
		return err
	}
	if changed {
		fmt.Fprintln(output, "搜索索引触发器已补齐。服务将根据重建标记恢复索引。")
	} else {
		fmt.Fprintln(output, "六个搜索索引触发器已齐全。")
	}
	return nil
}
