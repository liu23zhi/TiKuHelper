from __future__ import annotations

from typing import Any

from .. import mysql_migration_common as common
from ..adapters import Blocked


def normalize_limit(limit: int | None) -> int | None:
    """截断长度必须为正整数；None 表示由调用方从 information_schema 取。"""
    if limit is None:
        return None
    if limit < 1:
        raise ValueError("截断长度必须 ≥ 1")
    return limit


def build_modify_type(column_type: str, limit: int) -> str | None:
    """text 系列不做类型收窄（保留大字段能力）；varchar/char 按声明长度重建类型。"""
    normalized = common.parse_declared_type(column_type)
    if normalized.startswith("VARCHAR"):
        return "varchar(%d)" % limit
    if normalized.startswith("CHAR"):
        return "char(%d)" % limit
    return None


def primary_key_columns(cursor, table: str) -> list[str]:
    cursor.execute(
        "SELECT column_name FROM information_schema.key_column_usage "
        "WHERE table_schema = DATABASE() AND table_name = %s AND constraint_name = 'PRIMARY' "
        "ORDER BY ordinal_position",
        (table,),
    )
    return [row[0] for row in cursor.fetchall()]


def column_meta(cursor, table: str, column: str) -> dict[str, Any]:
    cursor.execute(
        "SELECT column_type, data_type, character_maximum_length, is_nullable "
        "FROM information_schema.columns WHERE table_schema = DATABASE() "
        "AND table_name = %s AND column_name = %s",
        (table, column),
    )
    row = cursor.fetchone()
    if not row:
        raise Blocked("列不存在：%s.%s" % (table, column))
    return {
        "column_type": row[0],
        "data_type": row[1],
        "max_length": int(row[2]) if row[2] is not None else None,
        "nullable": str(row[3]).upper() == "YES",
    }
