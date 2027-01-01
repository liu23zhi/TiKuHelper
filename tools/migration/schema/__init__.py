"""从版本化的服务结构构造空表，不启动服务，不复制 SQLite 内部表或执行来源 SQL。"""

from __future__ import annotations

import json
import re
import sqlite3
from contextlib import closing
from decimal import Decimal, InvalidOperation
from functools import lru_cache
from pathlib import Path

from ..adapters import Blocked, Connection, Database
from ..adapters.catalog import INDEX_ORDERS, OUTBOX_TABLE, Column, Table, catalog, require_source_trigger_visibility
from .generate import MANIFEST
from .historical import ARCHIVES, WIDE_ID_TABLES, layouts

OVERRIDES = Path(__file__).with_name("v1-types.json")
# 队列只关联本实例的 ES 索引，迁移工具会为目标重新创建空表。
DERIVED = {OUTBOX_TABLE}


@lru_cache
def manifest() -> dict[str, Table]:
    return _read_schema(MANIFEST.read_text(encoding="utf8"))


@lru_cache
def archives():
    return _read_schema(";".join(sql for statements in ARCHIVES.values() for sql in statements))


def _read_schema(sql):
    with closing(sqlite3.connect(":memory:")) as raw:
        raw.executescript(sql)
        return catalog(Database(Connection("sqlite", ":memory:"), raw))


@lru_cache
def overrides():
    return json.loads(OVERRIDES.read_text(encoding="utf8"))


@lru_cache
def normalize(kind: str) -> str:
    kind = kind.lower().replace("character varying", "varchar").replace("character(", "char(")
    kind = kind.replace("timestamp with time zone", "timestamptz").replace("double precision", "double")
    kind = kind.replace("numeric(", "decimal(")
    if kind != "tinyint(1)":
        kind = re.sub(r"^(bigint|int|tinyint|smallint)\(\d+\)", r"\1", kind)
    return kind


def storage_type(t: str, col: Column, driver: str, mapping=None) -> str:
    mapping = overrides() if mapping is None else mapping
    typ = normalize(col.sqltype)
    # 旧服务的自增 BIGINT 用原宽度建表，SQLite AUTOINCREMENT 只能声明为 INTEGER。
    if col.auto and typ == "bigint" and t in WIDE_ID_TABLES:
        return "integer" if driver == "sqlite" else "bigint"
    if driver == "sqlite":
        return col.sqltype
    mysql = {
        "integer": "bigint",
        "numeric": "tinyint(1)",
        "boolean": "tinyint(1)",
        "real": "double",
        "datetime": "datetime(6)",
    }.get(typ, typ)
    mysql = mapping["mysql"].get(t + "." + col.name, mysql)
    if driver != "postgres":
        return mysql
    pg = {
        "tinyint(1)": "boolean",
        "tinyint": "smallint",
        "int": "integer",
        "double": "double precision",
        "datetime(6)": "timestamptz",
        "bigint unsigned": "bigint",
        "int unsigned": "bigint",
        "blob": "bytea",
        "longblob": "bytea",
        "longtext": "text",
        "mediumtext": "text",
    }.get(mysql, mysql)
    if pg.startswith("char("):
        pg = "var" + pg
    elif pg == "char":
        pg = "varchar(1)"
    return mapping["postgres"].get(t + "." + col.name, pg)


def default_value(col: Column):
    raw = col.default
    if raw is None or raw == "NULL":
        return None
    raw = re.sub(r"::[a-zA-Z_ ]+(?:\(\d+\))?$", "", str(raw))
    if len(raw) >= 2 and raw[0] == raw[-1] and raw[0] in {'"', "'"}:
        raw = raw[1:-1].replace(raw[0] * 2, raw[0])
    if col.sqltype.startswith(("varchar", "text", "char")):
        return raw
    if raw.lower() in ("true", "false"):
        return int(raw.lower() == "true")
    try:
        return Decimal(raw)
    except InvalidOperation:
        return raw


def create_sqlite(db: Database, tables=()):
    for line in MANIFEST.read_text(encoding="utf8").splitlines():
        if line and not line.startswith("--"):
            db.run(line)
    for name in tables:
        for statement in ARCHIVES.get(name, ()):
            db.run(statement)


def ddl(db: Database, table: str, staged: str, spec: Table) -> list[str]:
    # Names and definitions come only from the shipped manifest.
    pg = db.kind == "postgres"
    q = db.quote
    fields = []
    for col in spec.columns.values():
        typ = storage_type(table, col, db.kind)
        if col.auto:
            if pg:
                typ = "serial" if typ == "integer" else "bigserial"
            else:
                typ += " AUTO_INCREMENT"
        expr = f"{q(col.name)} {typ}"
        if col.required:
            expr += " NOT NULL"
        value = default_value(col)
        if value is not None:
            if isinstance(value, str):
                literal = "'" + value.replace("'", "''") + "'"
            elif typ == "boolean":
                literal = "TRUE" if value else "FALSE"
            else:
                literal = str(value)
            expr += " DEFAULT " + literal
        fields.append(expr)
    if spec.key:
        fields.append("PRIMARY KEY (" + ",".join(map(q, spec.key)) + ")")
    after = []
    for name, (unique, cols) in spec.indexes.items():
        order = INDEX_ORDERS.get((table, name), {})
        keys = ",".join(q(col) + (" " + order[col] if col in order else "") for col in cols)
        prefix = "UNIQUE " if unique else ""
        if pg:
            after.append(f"CREATE {prefix}INDEX {q(name)} ON {q(staged)} ({keys})")
        else:
            fields.append(f"{prefix}KEY {q(name)} ({keys})")
    suffix = "" if pg else " ENGINE=InnoDB ROW_FORMAT=DYNAMIC DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_bin"
    return [f"CREATE TABLE {q(staged)} ({','.join(fields)}){suffix}", *after]


def mismatches(driver: str, actual: dict[str, Table], expected: dict[str, Table]) -> list[str]:
    errors = []
    for t in sorted((actual.keys() ^ expected.keys()) - DERIVED):
        errors.append(f"{t} 表" + ("缺失" if t not in actual else "不在结构清单内"))
    for t in sorted(expected.keys() & actual.keys()):
        a, e = actual[t], expected[t]
        if a.key != e.key:
            errors.append(f"{t} 主键不匹配")
        for name in sorted(a.columns.keys() ^ e.columns.keys()):
            errors.append(f"{t}.{name} " + ("缺列" if name not in a.columns else "未知列"))
        for name in sorted(a.columns.keys() & e.columns.keys()):
            src, ref = a.columns[name], e.columns[name]
            required = normalize(storage_type(t, ref, driver))
            dtype = normalize(src.sqltype)
            if driver in ("mysql", "mariadb") and required.startswith("datetime"):
                valid = re.fullmatch(r"datetime(?:\([0-6]\))?", dtype)
            else:
                valid = dtype == required
            if not valid:
                errors.append(f"{t}.{name} 类型不匹配（预期 {required}）")
            if src.required != ref.required or src.auto != ref.auto or default_value(src) != default_value(ref):
                errors.append(f"{t}.{name} 可空性、自增或默认值不匹配")
        for idx in a.indexes.keys() | e.indexes.keys():
            if a.indexes.get(idx) == e.indexes.get(idx):
                continue
            errors.append(f"{t}.{idx} 索引或唯一约束不匹配")
    return errors


def source_plan(db: Database):
    require_source_trigger_visibility(db, optional_tables=ARCHIVES)
    actual = catalog(db)
    wide = {
        t for t in WIDE_ID_TABLES & actual.keys()
        if db.kind != "sqlite" and "id" in actual[t].columns and normalize(actual[t].columns["id"].sqltype) == "bigint"
    }
    plan, expected = layouts(actual, manifest(), archives(), wide)
    _check_schema(db, actual, expected)
    return plan


def validate(db: Database, expected=None) -> dict[str, Table]:
    require_source_trigger_visibility(db)
    actual = catalog(db)
    _check_schema(db, actual, expected or manifest())
    return {name: spec for name, spec in actual.items() if name not in DERIVED}


def _check_schema(db, actual, expected):
    errors = mismatches(db.kind, actual, expected)
    if errors:
        raise Blocked("结构不匹配，请先在隔离副本上升级。 " + "、".join(errors))
