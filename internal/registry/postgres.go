package registry

import (
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
	"strings"
)

// A few shared entities have explicit MySQL storage types (large blobs,
// DATETIME and display widths). Resolve those tags at the dialect boundary.
type postgresDialect struct{ *postgres.Dialector }

func newPostgresDialector(dsn string) gorm.Dialector {
	return postgresDialect{postgres.Open(dsn).(*postgres.Dialector)}
}
func (p postgresDialect) Migrator(db *gorm.DB) gorm.Migrator {
	m := p.Dialector.Migrator(db).(postgres.Migrator)
	m.Dialector = p
	return m
}
func (p postgresDialect) DataTypeOf(field *schema.Field) string {
	typ := strings.ToLower(string(field.DataType))
	if !field.AutoIncrement {
		switch typ {
		case "blob", "longblob", "mediumblob", "binary", "varbinary":
			return "bytea"
		case "longtext", "mediumtext", "tinytext":
			return "text"
		case "datetime", "datetime(3)", "datetime(6)":
			return "timestamptz"
		case "tinyint", "tinyint(1)", "tinyint(4)":
			if field.GORMDataType == schema.Bool {
				return "boolean"
			}
			return "smallint"
		case "int(11)", "int(10)", "int unsigned":
			return "integer"
		case "double", "double precision":
			return "double precision"
		}
	}
	return p.Dialector.DataTypeOf(field)
}

// schemaDDL adapts the legacy schema-only statements built from fixed
// constants. Never pass user data or runtime queries through this function.
func schemaDDL(db *gorm.DB, query string) string {
	if db.Dialector.Name() != "postgres" {
		return query
	}
	return strings.NewReplacer("`", `"`, "DATETIME", "TIMESTAMPTZ", "datetime", "timestamptz", "LONGTEXT", "text", "longtext", "text").Replace(query)
}
