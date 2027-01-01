"""只读元数据，不直接执行源数据库提供的 DDL。"""

from __future__ import annotations

import os
import re
from collections import defaultdict
from dataclasses import dataclass, field
from pathlib import Path

from . import Blocked, Connection, Database


# Only shipped indexes may use a nondefault order. Unknown index expressions,
# conditions and sort orders continue to block migration.
INDEX_ORDERS = {
    ("sensitive_word_cache", "idx_sensitive_word_cache_checked_hash"): {"checked_at": "DESC", "text_hash": "ASC"},
}


@dataclass
class Column:
    name: str
    sqltype: str
    required: bool
    default: str | None
    auto: bool = False


@dataclass
class Table:
    columns: dict[str, Column] = field(default_factory=dict)
    key: tuple[str, ...] = ()
    indexes: dict[str, tuple[bool, tuple[str, ...]]] = field(default_factory=dict)


def list_objects(db: Database) -> set[str]:
    if db.kind == "sqlite":
        sql = "SELECT name FROM sqlite_master WHERE type IN ('table','view') AND substr(name,1,7)<>'sqlite_'"
    elif db.kind == "postgres":
        sql = """SELECT relname FROM pg_catalog.pg_class WHERE relnamespace=to_regnamespace(quote_ident(current_schema()))
                 AND relkind IN ('r','p','v','m','f','S')"""
    else:
        sql = "SELECT table_name FROM information_schema.tables WHERE table_schema=DATABASE()"
    return {row[0] for row in db.run(sql)}


def mysql_grants(db: Database, *, direct=False):
    rows = db.run("SHOW GRANTS")
    if not direct and db.kind == "mariadb":
        role = db.scalar("SELECT CURRENT_ROLE()")
        if role:
            # MariaDB includes inherited role grants in this result.
            rows += db.run("SHOW GRANTS FOR " + db.quote(role))
    elif not direct and not db.version.startswith("5."):
        roles = db.run("SELECT ROLE_NAME, ROLE_HOST FROM information_schema.ENABLED_ROLES")
        if roles:
            using = ",".join(f"{db.quote(role)}@{db.quote(host)}" for role, host in roles)
            rows = db.run("SHOW GRANTS FOR CURRENT_USER USING " + using)

    identifier = r"(\*|`(?:[^`]|``)+`)"
    pattern = rf"^(GRANT|REVOKE) (.+?) ON {identifier}\.{identifier} (?:TO|FROM) "

    def unquote(part):
        return None if part == "*" else part[1:-1].replace("``", "`")

    return [
        (
            action.upper(),
            (unquote(schema).replace("\\_", "_").replace("\\%", "%") if schema != "*" else None, unquote(table)),
            {priv.strip().upper() for priv in listed.split(",")},
        )
        for (row,) in rows
        for action, listed, schema, table in re.findall(pattern, row, re.I)
    ]


def mysql_has_privileges(db, grants, required, table=None):
    global_grants, local_grants, revoked = set(), set(), set()
    for action, scope, privileges in grants:
        if action == "GRANT":
            if scope == (None, None):
                global_grants.update(privileges)
            elif scope in {(db.spec.database, None), (db.spec.database, table)}:
                local_grants.update(privileges)
        elif scope == (db.spec.database, None):
            revoked.update(privileges)
    return "ALL PRIVILEGES" in local_grants or required.issubset(
        ((required if "ALL PRIVILEGES" in global_grants else global_grants) - revoked) | local_grants
    )


def require_source_trigger_visibility(db, *, optional_tables=()):
    if db.spec.driver != "mysql":
        return
    grants = mysql_grants(db)
    # MySQL hides trigger metadata for tables without TRIGGER privilege. In
    # that case an empty result cannot distinguish absent from hidden triggers.
    visible = list_objects(db)
    for table in visible:
        if not mysql_has_privileges(db, grants, {"TRIGGER"}, table):
            raise Blocked("源库账号缺少 TRIGGER 权限，无法完整核对触发器。迁移仍使用只读事务。")
    # 仅逐表授权时，未列出的历史表可能只是对当前账号不可见。
    if set(optional_tables) - visible and not any(
        mysql_has_privileges(db, grants, {privilege}) for privilege in ("SELECT", "TRIGGER")
    ):
        raise Blocked("无法确认历史表是否存在，请使用能查看整个源库的账号（库级 SELECT 或 TRIGGER）。")


def empty_destination(db: Database, staging=()):
    if list_objects(db) != set(staging):
        raise Blocked("目标数据库不是空库，已拒绝迁移以避免覆盖现有数据。")
    if db.kind == "postgres":
        if not db.scalar("SELECT has_schema_privilege(current_schema(),'CREATE')"):
            raise Blocked("目标 PostgreSQL schema 缺少 CREATE 权限。")
        if db.scalar("""SELECT EXISTS(SELECT 1 FROM pg_catalog.pg_proc WHERE pronamespace=to_regnamespace(quote_ident(current_schema())))
                     OR EXISTS(SELECT 1 FROM pg_catalog.pg_type WHERE typnamespace=to_regnamespace(quote_ident(current_schema())))"""):
            raise Blocked("目标数据库不是空库，schema 已含函数或类型。")
    elif db.spec.driver == "mysql":
        version = re.search(
            r"(\d+)\.(\d+)\.(\d+)(?:-MariaDB)?" if db.kind == "mysql" else r"(\d+)\.(\d+)\.(\d+)-MariaDB",
            db.version,
            re.I,
        )
        minimum = (8, 0, 13) if db.kind == "mysql" else (10, 6, 1)
        if not version or tuple(map(int, version.groups())) < minimum:
            raise Blocked("目标需支持 InnoDB 原子改名，请使用 MySQL 8.0.13+ 或 MariaDB 10.6.1+。")
        if db.scalar("SELECT @@innodb_page_size") < 16384:
            raise Blocked("InnoDB 页面过小，无法保证业务复合索引无损。")
        if not db.scalar(
            "SELECT COUNT(*) FROM information_schema.engines WHERE engine='InnoDB' AND support IN ('YES','DEFAULT')"
        ):
            raise Blocked("目标未启用 InnoDB。")
        if db.scalar("SELECT COUNT(*) FROM information_schema.routines WHERE routine_schema=DATABASE()"):
            raise Blocked("目标数据库不是空库，已存在存储过程。")
        if not mysql_has_privileges(db, mysql_grants(db), {"CREATE", "DROP", "INSERT", "ALTER", "SELECT"}):
            raise Blocked("当前账号缺少建表、写入、读取或改名权限，请核对目标库授权。")


def sqlite_destination(spec: Connection):
    if spec.options.get("mode") in ("ro", "rw"):
        raise Blocked("指定的 SQLite file: 模式不允许创建新文件。")
    path = Path(spec.database)
    if any(os.path.lexists(str(path) + suffix) for suffix in ("", "-wal", "-shm", "-journal")):
        raise Blocked("目标 SQLite 文件或关联日志已存在，请指定新的文件名。")
    if not path.parent.is_dir() or not os.access(path.parent, os.W_OK | os.X_OK):
        raise Blocked("目标文件的父目录不存在或不可写。")


# Exact service-owned definitions from internal/tikuindex/outbox.go. Ignore
# formatting only, never comments, extra statements, timing or event changes.
OUTBOX_TABLE = "tiku_index_changes"
OUTBOX_TRIGGERS = {
    "tiku_es_" + kind + "_" + operation.lower(): (table, kind, operation)
    for kind, table in (("tiku", "tiku"), ("evidence", "tiku_answer_evidence"))
    for operation in ("INSERT", "UPDATE", "DELETE")
}
PG_OUTBOX_BODY = """
BEGIN
 IF TG_OP = 'DELETE' THEN
   INSERT INTO tiku_index_changes(kind,row_id) VALUES(TG_ARGV[0], OLD.id);
 ELSE
   INSERT INTO tiku_index_changes(kind,row_id) VALUES(TG_ARGV[0], NEW.id);
 END IF;
 RETURN NULL;
END;
"""


def canonical_trigger(sql):
    return re.sub(r"\s*([(),;])\s*", r"\1", " ".join((sql or "").split()))


def outbox_trigger_body(kind, operation):
    row = "OLD" if operation == "DELETE" else "NEW"
    return f"INSERT INTO tiku_index_changes(kind,row_id) VALUES ('{kind}', {row}.id)"


def check_triggers(db, tables=None, *, complete=False):
    tables = tables or {}
    seen = set()
    if db.kind == "sqlite":
        found = db.run("SELECT name,tbl_name,sql FROM sqlite_master WHERE type='trigger'")
    elif db.kind == "postgres":
        # Also validate a capture function whose triggers are all missing.
        capture = db.run("""SELECT p.oid, p.prosrc, p.prokind='f'
                AND p.prorettype='pg_catalog.trigger'::regtype AND NOT p.proretset AND l.lanname='plpgsql'
                AND NOT p.prosecdef AND NOT p.proisstrict AND p.provolatile='v'
                AND p.proparallel='u' AND p.proconfig IS NULL
                FROM pg_proc p JOIN pg_language l ON l.oid=p.prolang
                WHERE p.pronamespace=to_regnamespace(quote_ident(current_schema()))
                AND p.proname='tiku_es_capture' AND p.pronargs=0""")
        if capture and (
            not capture[0][2] or canonical_trigger(capture[0][1]) != canonical_trigger(PG_OUTBOX_BODY)
        ):
            raise Blocked("题库索引触发器函数与内置定义不一致。")
        oid = capture[0][0] if capture else None
        # Inspect the actual function OID, not its unqualified display name.
        # tgtype encodes row-level, timing and the event mask. No qualifiers,
        # column subset, alternate search path or privilege switch are allowed.
        found = db.run("""SELECT g.tgname, c.relname, g.tgtype, g.tgargs,
                g.tgenabled='O' AND g.tgqual IS NULL AND g.tgconstraint=0 AND g.tgnargs=1
                AND g.tgattr::text='' AND g.tgoldtable IS NULL AND g.tgnewtable IS NULL, g.tgfoid
                FROM pg_trigger g JOIN pg_class c ON c.oid=g.tgrelid
                WHERE c.relnamespace=to_regnamespace(quote_ident(current_schema())) AND NOT g.tgisinternal""")
    else:
        found = db.run("""SELECT trigger_name,event_object_table,action_statement,
                                 action_timing,event_manipulation,action_orientation
                          FROM information_schema.triggers WHERE trigger_schema=database()""")
    for name, table, *details in found:
        spec = OUTBOX_TRIGGERS.get(name)
        if not spec or tables.get(spec[0], spec[0]) != table:
            raise Blocked("数据库包含用户自定义触发器，无法等价迁移。")
        _, kind, operation = spec
        body = outbox_trigger_body(kind, operation)
        if db.kind == "sqlite":
            sql, = details
            expected = f"CREATE TRIGGER {name} AFTER {operation} ON {table} FOR EACH ROW BEGIN {body}; END"
        elif db.kind == "postgres":
            mask, args, valid, function = details
            if (
                not valid
                or function != oid
                or mask != {"INSERT": 5, "UPDATE": 17, "DELETE": 9}[operation]
                or bytes(args) != kind.encode() + b"\0"
            ):
                raise Blocked("题库索引触发器属性与内置定义不一致。")
            seen.add(name)
            continue
        else:
            sql, timing, event, orientation = details
            if (timing, event, orientation) != ("AFTER", operation, "ROW"):
                raise Blocked("题库索引触发器属性与内置定义不一致。")
            expected = body
        if canonical_trigger(sql) != canonical_trigger(expected):
            raise Blocked("题库索引触发器或函数内容已修改，无法等价迁移。")
        seen.add(name)
    if complete and seen != OUTBOX_TRIGGERS.keys():
        missing = "、".join(sorted(OUTBOX_TRIGGERS.keys() - seen))
        raise Blocked(f"目标题库索引触发器缺失，需补齐 {missing}。")


def sqlite_catalog(db):
    tables = {}
    for name, sql in db.run("""SELECT name,sql FROM sqlite_master WHERE type='table'
                               AND substr(name,1,7)<>'sqlite_' ORDER BY name"""):
        if re.search(r"\b(CHECK\s*\(|COLLATE\s+(?!binary\b)|ON\s+CONFLICT\b|VIRTUAL\s+TABLE\b)", sql, re.I):
            raise Blocked(f"表 {name} 存在无法等价迁移的约束。")
        name_sql = db.quote(name)
        if db.run(f"PRAGMA foreign_key_list({name_sql})"):
            raise Blocked(f"表 {name} 含外键，无法等价迁移。")
        t = tables[name] = Table()
        primary = {}
        for _, col, declared, required, default, position, hidden in db.run(f"PRAGMA table_xinfo({name_sql})"):
            if hidden:
                raise Blocked(f"表 {name} 含生成列或隐藏列。")
            t.columns[col] = Column(
                col,
                declared.lower(),
                bool(required or position),
                default,
                bool(position and re.search(r"\bAUTOINCREMENT\b", sql, re.I)),
            )
            if position:
                primary[position] = col
        t.key = tuple(primary[k] for k in sorted(primary))
        for _, key, unique, origin, partial in db.run(f"PRAGMA index_list({name_sql})"):
            if origin == "pk":
                continue
            fields = [r for r in db.run(f"PRAGMA index_xinfo({db.quote(key)})") if r[5]]
            order = INDEX_ORDERS.get((name, key), {})
            if partial or any(
                r[1] < 0 or bool(r[3]) != (order.get(r[2]) == "DESC") or r[4].upper() != "BINARY"
                for r in fields
            ):
                raise Blocked(f"表 {name} 的索引 {key} 含表达式、降序、排序规则或条件。")
            t.indexes[key] = (bool(unique), tuple(r[2] for r in fields))
    if db.scalar("SELECT COUNT(*) FROM sqlite_master WHERE type='view'"):
        raise Blocked("源库包含视图或触发器。")
    return tables


def catalog(db: Database, *, trigger_tables=None, complete_outbox=False) -> dict[str, Table]:
    check_triggers(db, trigger_tables, complete=complete_outbox)
    if db.kind == "sqlite":
        return sqlite_catalog(db)
    pg = db.kind == "postgres"
    cond = "table_schema=current_schema()" if pg else "table_schema=database()"
    if db.scalar(f"SELECT COUNT(*) FROM information_schema.tables WHERE {cond} AND table_type <> 'BASE TABLE'"):
        raise Blocked("源库包含视图或非业务表。")
    constraints = (
        "SELECT count(*) FROM pg_constraint WHERE connamespace=to_regnamespace(quote_ident(current_schema())) AND contype IN ('c','f')"
        if pg
        else f"SELECT COUNT(*) FROM information_schema.table_constraints WHERE {cond} AND constraint_type IN ('CHECK','FOREIGN KEY')"
    )
    if db.scalar(constraints):
        raise Blocked("源库含不支持的 CHECK 约束或外键。")
    if pg:
        if db.scalar("""SELECT count(*) FROM pg_class WHERE relnamespace=to_regnamespace(quote_ident(current_schema()))
                  AND (relkind IN ('m','p','f') OR relrowsecurity)"""):
            raise Blocked("源库含物化视图、分区、外部表或行级权限。")
        columns = db.run("""SELECT t.relname, a.attname, format_type(a.atttypid,a.atttypmod), a.attnotnull,
            pg_get_expr(d.adbin, d.adrelid), a.attgenerated <> '', pg_get_serial_sequence(
                format('%I.%I', current_schema(), t.relname), a.attname) IS NOT NULL
            FROM pg_class t JOIN pg_attribute a ON t.oid=a.attrelid
            LEFT JOIN pg_attrdef d ON (a.attrelid=d.adrelid AND a.attnum=d.adnum)
            WHERE t.relnamespace=to_regnamespace(quote_ident(current_schema())) AND t.relkind='r'
            AND a.attnum>0 AND NOT a.attisdropped ORDER BY t.relname,a.attnum""")
        keys = db.run("""SELECT t.relname, k.relname, i.indisprimary, i.indisunique, a.attname,
                i.indpred IS NOT NULL OR i.indexprs IS NOT NULL OR NOT i.indisvalid, i.indoption[n::int-1]
            FROM pg_index i JOIN pg_class t ON i.indrelid=t.oid JOIN pg_class k ON i.indexrelid=k.oid
            CROSS JOIN LATERAL unnest(i.indkey) WITH ORDINALITY AS u(attnum,n)
            LEFT JOIN pg_attribute a ON t.oid=a.attrelid AND a.attnum=u.attnum
            WHERE t.relnamespace=to_regnamespace(quote_ident(current_schema())) ORDER BY t.relname,k.relname,n""")
    else:
        if db.scalar(
            "SELECT count(*) FROM information_schema.columns WHERE table_schema=database() "
            "AND character_set_name IS NOT NULL AND character_set_name<>'utf8mb4'"
        ):
            raise Blocked("MySQL 源库中有文本列未使用 utf8mb4，请先在隔离副本转换。")
        if db.scalar(
            "SELECT count(*) FROM information_schema.tables WHERE table_schema=database() AND engine <> 'InnoDB'"
        ):
            raise Blocked("源数据库含非 InnoDB 表，无法保证一致快照。")
        columns = db.run("""SELECT table_name,column_name,column_type,is_nullable='NO',column_default,
              generation_expression IS NOT NULL AND generation_expression <> '',extra LIKE '%auto_increment%'
              FROM information_schema.columns WHERE table_schema=database() ORDER BY table_name,ordinal_position""")
        keys = db.run("""SELECT table_name,index_name,index_name='PRIMARY',NOT non_unique,column_name,
              (non_unique=0 AND sub_part IS NOT NULL) OR index_type <> 'BTREE',collation
              FROM information_schema.statistics WHERE table_schema=database() ORDER BY table_name,index_name,seq_in_index""")
    tables = defaultdict(Table)
    for table, name, dtype, required, default, generated, auto in columns:
        if generated:
            raise Blocked(f"表 {table} 含生成列 {name}。")
        tables[table].columns[name] = Column(
            name, dtype.lower(), bool(required), None if auto else default, bool(auto)
        )
    logical_names = {physical: logical for logical, physical in (trigger_tables or {}).items()}
    maria_version = re.search(r"(\d+)\.(\d+)\.\d+-MariaDB", db.version, re.I) if db.kind == "mariadb" else None
    legacy_maria_order = bool(maria_version and tuple(map(int, maria_version.groups())) < (10, 8))
    for table, idx, primary, unique, name, unsafe, actual_order in keys:
        t = tables[table]
        order = INDEX_ORDERS.get((logical_names.get(table, table), idx), {})
        descending = order.get(name) == "DESC"
        if pg:
            valid_order = (actual_order or 0) == (3 if descending else 0)
        else:
            valid_order = actual_order == "D" if descending and not legacy_maria_order else actual_order != "D"
        if unsafe or name is None or not valid_order:
            raise Blocked(f"表 {table} 的索引 {idx} 无法无损迁移。")
        if primary:
            t.key += (name,)
        else:
            previous = t.indexes.get(idx, (False, ()))[1]
            t.indexes[idx] = (bool(unique), previous + (name,))
    visible = db.scalar(f"SELECT count(*) FROM information_schema.tables WHERE {cond}")
    if visible != len(tables):
        raise Blocked("当前账号无法完整读取数据库结构。")
    return dict(tables)
