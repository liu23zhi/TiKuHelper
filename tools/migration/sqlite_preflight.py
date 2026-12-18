"""SQLite 预检的字段长度、空值与历史数值检查。"""

from __future__ import annotations

import json
import sqlite3
from pathlib import Path
from typing import Any

from . import mysql_migration_common as common

TEXT_TYPES = ("VARCHAR", "CHAR", "TEXT", "CLOB", "LONGTEXT")


def list_tables(connection: sqlite3.Connection) -> list[str]:
    rows = connection.execute(
        "SELECT name FROM sqlite_master WHERE type = 'table' AND lower(substr(name, 1, 7)) <> 'sqlite_' "
        "ORDER BY name"
    ).fetchall()
    return [row[0] for row in rows]


def describe_table(connection: sqlite3.Connection, table: str) -> list[dict[str, Any]]:
    rows = connection.execute("PRAGMA table_info(%s)" % common.quote_sqlite(table)).fetchall()
    return [
        {
            "name": row[1],
            "type": row[2] or "",
            "notnull": bool(row[3]),
            "default": row[4],
            "pk": int(row[5]),
        }
        for row in rows
    ]


def blocking_objects(connection: sqlite3.Connection) -> list[str]:
    """视图/触发器会被迁移脚本直接拒绝，这里先查出来。"""
    rows = connection.execute(
        "SELECT type, name FROM sqlite_master WHERE type IN ('view', 'trigger') "
        "AND lower(substr(name, 1, 7)) <> 'sqlite_' ORDER BY type, name"
    ).fetchall()
    return ["%s:%s" % (kind, name) for kind, name in rows]


def notnull_violations(
    connection: sqlite3.Connection, table: str, columns: list[dict[str, Any]]
) -> dict[str, int]:
    """一次聚合查出所有 NOT NULL 列的 NULL 数量，避免逐列扫表。"""
    targets = [column for column in columns if column["notnull"] and column["pk"] == 0]
    if not targets:
        return {}
    select = ", ".join(
        "SUM(CASE WHEN %s IS NULL THEN 1 ELSE 0 END)" % common.quote_sqlite(column["name"])
        for column in targets
    )
    row = connection.execute("SELECT %s FROM %s" % (select, common.quote_sqlite(table))).fetchone()
    return {column["name"]: int(value or 0) for column, value in zip(targets, row) if int(value or 0)}


def max_text_lengths(
    connection: sqlite3.Connection, table: str, columns: list[dict[str, Any]]
) -> dict[str, int]:
    """一次聚合查出所有文本列的最长字符数（SQLite 的 LENGTH 对文本按字符计）。"""
    targets = [
        column
        for column in columns
        if column["type"]
        and any(common.parse_declared_type(column["type"]).startswith(item) for item in TEXT_TYPES)
    ]
    if not targets:
        return {}
    select = ", ".join("MAX(LENGTH(%s))" % common.quote_sqlite(column["name"]) for column in targets)
    row = connection.execute("SELECT %s FROM %s" % (select, common.quote_sqlite(table))).fetchone()
    return {column["name"]: int(value or 0) for column, value in zip(targets, row)}


def numeric_outliers(
    connection: sqlite3.Connection, table: str, columns: list[dict[str, Any]]
) -> dict[str, int]:
    """numeric 无小数位的列：脚本会映射成 DOUBLE，检查是否真的只有 0/1。"""
    targets = [
        column
        for column in columns
        if common.parse_declared_type(column["type"]).startswith(("NUMERIC", "DECIMAL"))
        and common.declared_scale(column["type"]) is None
    ]
    result: dict[str, int] = {}
    for column in targets:
        name = common.quote_sqlite(column["name"])
        count = connection.execute(
            "SELECT COUNT(*) FROM %s WHERE %s IS NOT NULL AND %s NOT IN (0, 1)"
            % (common.quote_sqlite(table), name, name)
        ).fetchone()[0]
        if count:
            result[column["name"]] = int(count)
    return result


def datetime_forms(
    connection: sqlite3.Connection, table: str, columns: list[dict[str, Any]], sample: int = 300
) -> dict[str, Any]:
    """抽样统计时间文本的时区偏移与小数位数。

    只对首尾各 sample 行取样：SQLite 的旧行是 +00:00（容器 TZ=UTC 时期）、
    新行是 +08:00，首尾取样正好覆盖两种形态；这里只出提醒，不需要精确全量。
    不用 SQL 直接量小数位，是因为偏移（+08:00）会被算进小数部分而误报。
    """
    result: dict[str, Any] = {}
    for column in columns:
        declared = common.parse_declared_type(column["type"])
        if "DATE" not in declared and "TIME" not in declared:
            continue
        name = common.quote_sqlite(column["name"])
        table_sql = common.quote_sqlite(table)
        values: list[Any] = []
        for direction in ("ASC", "DESC"):
            values.extend(
                row[0]
                for row in connection.execute(
                    "SELECT %s FROM %s WHERE %s IS NOT NULL AND %s <> '' ORDER BY rowid %s LIMIT ?"
                    % (name, table_sql, name, name, direction),
                    (sample,),
                )
            )
        offsets: set[str] = set()
        digits = 0
        for value in values:
            match = common.SQLITE_DATETIME_RE.match(value.strip()) if isinstance(value, str) else None
            if not match:
                continue
            fraction, offset = match.group(7), match.group(8)
            if offset:
                offsets.add(offset)
            if fraction:
                digits = max(digits, len(fraction))
        result[column["name"]] = {
            "offsets": sorted(offsets),
            "max_fraction_digits": digits,
            "sampled": len(values),
        }
    return result


def export_long_values(
    connection: sqlite3.Connection,
    items: list[dict[str, Any]],
    path: str,
) -> None:
    payload: dict[str, dict[str, list[dict[str, Any]]]] = {}
    for item in items:
        table, column, limit = item["table"], item["column"], item["limit"]
        rows = connection.execute(
            "SELECT rowid, %s FROM %s WHERE LENGTH(%s) > ? ORDER BY rowid"
            % (common.quote_sqlite(column), common.quote_sqlite(table), common.quote_sqlite(column)),
            (limit,),
        ).fetchall()
        payload.setdefault(table, {})[column] = [
            {"rowid": row[0], "chars": len(row[1]), "value": row[1]} for row in rows
        ]
    Path(path).write_text(json.dumps(payload, ensure_ascii=False, indent=1), encoding="utf-8")
