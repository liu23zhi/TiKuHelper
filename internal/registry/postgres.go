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

// The bootstrap administrator uses an explicit ID. A migrated sequence can
// already point past MAX(id) even though pg_sequence_last_value returns NULL:
// setval(nextID, false) reserves that exact value for the first nextval.
// Serialize the comparison with inserts and other bootstrap attempts. Never
// call nextval to inspect the sequence, or consume an ID on every restart.
func advancePostgresUserSequence(db *gorm.DB) error {
	return db.Exec(`DO $bootstrap$
DECLARE
    seq regclass := pg_get_serial_sequence('users', 'id');
    stored bigint;
    called boolean;
    largest bigint;
BEGIN
    LOCK TABLE users IN SHARE ROW EXCLUSIVE MODE;
    SELECT MAX(id) INTO largest FROM users;
    IF seq IS NULL THEN
        RAISE EXCEPTION 'users.id has no owned sequence';
    END IF;
    EXECUTE format('SELECT last_value, is_called FROM %s', seq) INTO stored, called;
    IF stored < largest OR (stored = largest AND NOT called) THEN
        PERFORM setval(seq, largest, true);
    END IF;
END;
$bootstrap$`).Error
}
