// Command fixture exercises the service's real migrations in isolated test databases.
// It is invoked by tests/matrix.py, never by the migration CLI.
package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/itihey/tikuAdapter/internal/entity"
	"github.com/itihey/tikuAdapter/internal/registry"
	"github.com/itihey/tikuAdapter/internal/tikuindex"
)

func main() {
	if os.Getenv("TIKU_MIGRATION_FIXTURE") != "synthetic-loopback-only" {
		panic("only run via the isolated migration test harness")
	}
	config, err := registry.ConfigWithError()
	if err != nil {
		panic("invalid test configuration")
	}
	if config.Database.Driver == "sqlite" {
		if !strings.Contains(config.Database.Path, "tiku_migration_") {
			panic("expected an isolated SQLite fixture")
		}
	} else if !strings.Contains(config.Database.DSN, "127.0.0.1:") || !strings.Contains(config.Database.DSN, "/tiku_migration_") {
		panic("expected loopback test database")
	}
	database, err := registry.RegisterDBWithError(config)
	if err != nil {
		panic("cannot initialize fixture")
	}
	defer registry.CloseDB()
	if err := registry.InitializeSigningKeys(database); err != nil {
		panic("signing key migration failed")
	}
	if _, err := tikuindex.InstallOutbox(database); err != nil {
		panic("projection queue unavailable")
	}
	var admin entity.User
	if err := database.First(&admin, 1).Error; err != nil || admin.Username != "admin" {
		panic("admin not initialized")
	}
	if os.Getenv("TIKU_MIGRATION_INSERT") == "1" {
		test := entity.SystemSetting{Key: "migration_insert_test", Value: "checked"}
		if database.Create(&test).Error != nil || test.ID <= 1 {
			panic("sequence test failed")
		}
	}
	fmt.Println("migration fixture ready", database.Dialector.Name())
}
