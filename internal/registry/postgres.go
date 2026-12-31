package registry

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/itihey/tikuAdapter/pkg/logger"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

// A few shared entities have explicit MySQL storage types (large blobs,
// DATETIME, display widths, and fixed CHAR columns). Resolve those tags at the
// dialect boundary. PostgreSQL character(n)/bpchar right-pads shorter strings
// with spaces on read, whereas MySQL/MariaDB strips trailing spaces and SQLite
// stores unpadded text; mapping char(n) to varchar(n) keeps semantics identical.
type postgresDialect struct{ *postgres.Dialector }

var postgresCharTypePattern = regexp.MustCompile(`^(?:(?:bp)?char|character)\s*\(\s*(\d+)\s*\)$`)

func newPostgresDialector(dsn string) gorm.Dialector {
	return postgresDialect{postgres.Open(dsn).(*postgres.Dialector)}
}
func (p postgresDialect) Migrator(db *gorm.DB) gorm.Migrator {
	m := p.Dialector.Migrator(db).(postgres.Migrator)
	m.Dialector = p
	return m
}
func (p postgresDialect) DataTypeOf(field *schema.Field) string {
	typ := strings.TrimSpace(strings.ToLower(string(field.DataType)))
	if !field.AutoIncrement {
		if match := postgresCharTypePattern.FindStringSubmatch(typ); len(match) == 2 {
			return "varchar(" + match[1] + ")"
		}
		switch typ {
		case "char", "character", "bpchar":
			return "varchar(1)"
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

func quotePostgresIdent(ident string) string {
	return `"` + strings.ReplaceAll(ident, `"`, `""`) + `"`
}

func normalizePostgresBPCharDefault(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasSuffix(strings.ToLower(trimmed), "::bpchar") {
		return "", false
	}
	lit := strings.TrimSpace(trimmed[:len(trimmed)-len("::bpchar")])
	if len(lit) < 2 || lit[0] != '\'' || lit[len(lit)-1] != '\'' {
		return "", false
	}
	inner := lit[1 : len(lit)-1]
	for i := 0; i < len(inner); i++ {
		if inner[i] == '\'' {
			if i+1 >= len(inner) || inner[i+1] != '\'' {
				return "", false
			}
			i++
		}
	}
	return lit, true
}

// migratePostgresCharColumnsToVarchar converts legacy PostgreSQL character(n)
// (bpchar) columns in the current schema to varchar(n) while trimming trailing
// blank padding and normalizing leftover bpchar defaults. This repairs
// existing deployments where short_code or default-empty hash columns came back
// space-padded from pgx. On already-migrated schemas the metadata query returns
// zero rows and completes as a fast no-op.
func migratePostgresCharColumnsToVarchar(db *gorm.DB) error {
	if db == nil || db.Dialector.Name() != "postgres" {
		return nil
	}
	type columnSpec struct {
		TableName     string  `gorm:"column:table_name"`
		ColumnName    string  `gorm:"column:column_name"`
		DataType      string  `gorm:"column:data_type"`
		MaxLength     *int    `gorm:"column:character_maximum_length"`
		ColumnDefault *string `gorm:"column:column_default"`
	}
	var cols []columnSpec
	if err := db.Raw(`
		SELECT c.table_name, c.column_name, c.data_type, c.character_maximum_length, c.column_default
		FROM information_schema.columns c
		JOIN information_schema.tables t
		  ON t.table_schema = c.table_schema AND t.table_name = c.table_name
		WHERE c.table_schema = current_schema()
		  AND t.table_type = 'BASE TABLE'
		  AND (c.data_type = 'character' OR (c.data_type = 'character varying' AND c.column_default ILIKE '%::bpchar'))
		ORDER BY c.table_name, c.column_name
	`).Scan(&cols).Error; err != nil {
		return fmt.Errorf("inspect postgres char columns: %w", err)
	}
	if len(cols) == 0 {
		return nil
	}
	converted := 0
	for _, col := range cols {
		if col.TableName == "" || col.ColumnName == "" {
			continue
		}
		qTable := quotePostgresIdent(col.TableName)
		qCol := quotePostgresIdent(col.ColumnName)
		var actions []string
		if col.DataType == "character" {
			targetType := "varchar"
			if col.MaxLength != nil && *col.MaxLength > 0 {
				targetType = fmt.Sprintf("varchar(%d)", *col.MaxLength)
			}
			actions = append(actions, fmt.Sprintf("ALTER COLUMN %s TYPE %s USING rtrim(%s)", qCol, targetType, qCol))
		}
		if col.ColumnDefault != nil {
			if lit, ok := normalizePostgresBPCharDefault(*col.ColumnDefault); ok {
				actions = append(actions, fmt.Sprintf("ALTER COLUMN %s SET DEFAULT %s", qCol, lit))
			}
		}
		if len(actions) == 0 {
			continue
		}
		stmt := fmt.Sprintf("ALTER TABLE %s %s", qTable, strings.Join(actions, ", "))
		if err := db.Exec(stmt).Error; err != nil {
			return fmt.Errorf("convert postgres char column %s.%s: %w", col.TableName, col.ColumnName, err)
		}
		converted++
	}
	if converted > 0 {
		logger.SysLog(fmt.Sprintf("已将 PostgreSQL 当前 schema 中 %d 个 char(n) 列规范化为 varchar(n) 并清除尾部空格填充", converted))
	}
	return nil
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
