package tikuindex

import (
	"errors"

	"gorm.io/gorm"
)

var errQueueConflict = errors.New("索引变更队列表结构与内置定义不一致，请检查数据库对象")

// inspectQueue checks the columns and generated key used by the capture DDL.
// A missing table may be recreated. An existing, incompatible table is left
// untouched because altering it could destroy unprocessed events or data.
func inspectQueue(db *gorm.DB) (bool, error) {
	var query string
	switch db.Dialector.Name() {
	case "sqlite":
		query = `SELECT count(*) AS columns_found, count(CASE WHEN
			(name='id' AND upper(type)='INTEGER' AND pk=1 AND EXISTS (
				SELECT 1 FROM sqlite_master WHERE type='table' AND name='tiku_index_changes'
				AND instr(upper(sql),'AUTOINCREMENT')>0))
			OR (name='kind' AND upper(type)='VARCHAR(12)' AND "notnull"=1 AND pk=0)
			OR (name='row_id' AND upper(type)='INTEGER' AND "notnull"=1 AND pk=0)
			THEN 1 END) AS matches FROM pragma_table_xinfo('tiku_index_changes','main')`
	case "mysql":
		query = `SELECT count(*) AS columns_found, count(CASE WHEN
			(column_name='id' AND data_type='bigint' AND column_type NOT LIKE '%unsigned'
				AND column_key='PRI' AND extra='auto_increment' AND EXISTS (
					SELECT 1 FROM information_schema.tables WHERE table_schema=database()
					AND table_name='tiku_index_changes' AND engine='InnoDB'))
			OR (column_name='kind' AND data_type='varchar' AND character_maximum_length=12
				AND is_nullable='NO' AND column_key<>'PRI' AND extra='')
			OR (column_name='row_id' AND data_type='bigint' AND column_type NOT LIKE '%unsigned'
				AND is_nullable='NO' AND column_key<>'PRI' AND extra='')
			THEN 1 END) AS matches FROM information_schema.columns
			WHERE table_schema=database() AND table_name='tiku_index_changes'`
	case "postgres":
		query = `SELECT count(*) AS columns_found, count(CASE WHEN
			(column_name='id' AND data_type='bigint' AND
				(is_identity='YES' OR column_default LIKE 'nextval(%') AND EXISTS (
					SELECT 1 FROM pg_class t JOIN pg_index i ON i.indrelid=t.oid
					WHERE t.relnamespace=to_regnamespace(quote_ident(current_schema()))
					AND t.relname='tiku_index_changes' AND t.relpersistence='p'
					AND i.indisprimary AND i.indnkeyatts=1 AND i.indkey[0]=c.ordinal_position))
			OR (column_name='kind' AND data_type='character varying' AND character_maximum_length=12
				AND is_nullable='NO' AND is_generated='NEVER' AND is_identity='NO')
			OR (column_name='row_id' AND data_type='bigint' AND is_nullable='NO'
				AND is_generated='NEVER' AND is_identity='NO')
			THEN 1 END) AS matches FROM information_schema.columns c
			WHERE table_schema=current_schema() AND table_name='tiku_index_changes'`
	default:
		return false, errors.New("数据库类型不支持索引变更队列")
	}
	var state struct{ ColumnsFound, Matches int }
	if err := db.Raw(query).Scan(&state).Error; err != nil {
		return false, captureError("检查索引变更队列", err)
	}
	if state.ColumnsFound == 0 {
		return false, nil
	}
	if state.ColumnsFound != 3 || state.Matches != 3 {
		return true, errQueueConflict
	}
	return true, nil
}
