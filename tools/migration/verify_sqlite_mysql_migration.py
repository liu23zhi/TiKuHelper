"""兼容历史 SQLite/MySQL 校验报告的值规范化函数。新迁移和 verify 统一使用全量键集合校验。"""

from __future__ import annotations

import datetime as dt
import decimal
import hashlib
from decimal import Decimal
from typing import Any

from . import mysql_migration_common as common

NULL = "NULL"


def parse_truncation_specs(specs: list[str]) -> dict[tuple[str, str], int]:
    result: dict[tuple[str, str], int] = {}
    for spec in specs:
        target, _, limit_text = spec.partition("=")
        table, _, column = target.partition(".")
        if not table or not column or not limit_text:
            raise SystemExit("--allow-truncation 格式应为 TABLE.COLUMN=LIMIT，收到 %r" % spec)
        result[(table.lower(), column.lower())] = int(limit_text)
    return result


def sample_stride(total: int, target: int) -> int:
    """等距抽样步长；目标行数不小于全表时返回 1（即全取）。"""
    if target <= 0 or total <= target:
        return 1
    return max(1, total // target)


def mysql_datetime_precisions(cursor, table: str) -> dict[str, int]:
    """目标表每个时间列的实际小数位精度（0~6）。

    为什么要读它：GORM 启动 AutoMigrate 会把迁移脚本建的 datetime(6) 收窄成
    实体声明的 datetime(3)，微秒尾数被丢弃。校验必须按「目标实际精度」比较，
    否则正确的迁移也会被判成差异。
    """
    cursor.execute(
        "SELECT column_name, datetime_precision FROM information_schema.columns "
        "WHERE table_schema = DATABASE() AND table_name = %s AND data_type IN ('datetime', 'timestamp')",
        (table,),
    )
    return {row[0]: int(row[1]) for row in cursor.fetchall() if row[1] is not None}


def column_precision(column: dict[str, Any], precisions: dict[str, int], override: int | None) -> int | None:
    """时间列的有效比较精度；非时间列返回 None。"""
    declared = common.parse_declared_type(column["type"])
    if "DATE" not in declared and "TIME" not in declared:
        return None
    if override is not None:
        return override
    precision = precisions.get(column["name"])
    if precision is None:
        return 6
    return min(6, precision)


def canonical_value(value: Any, declared: str, precision: int = 6) -> str:
    """把 SQLite/MySQL 两侧的值归一成可比较字符串。"""
    if value is None:
        return NULL
    normalized = common.parse_declared_type(declared)
    if "DATE" in normalized or "TIME" in normalized:
        parsed = common.parse_sqlite_datetime(value)
        if parsed is None:
            return "RAW:" + str(value).strip()
        text = parsed.strftime("%Y-%m-%d %H:%M:%S.%f")
        if precision >= 6:
            return text
        return text[:19] if precision <= 0 else text[: 20 + precision]
    scale = common.declared_scale(declared)
    if scale is not None:
        try:
            return str(Decimal(str(value)).quantize(Decimal(1).scaleb(-scale), rounding=decimal.ROUND_HALF_UP))
        except Exception:
            return str(value)
    if normalized.startswith("NUMERIC") and isinstance(value, float) and value.is_integer():
        return str(int(value))
    if isinstance(value, (bytes, memoryview)):
        return "sha256:" + hashlib.sha256(bytes(value)).hexdigest()
    return str(value)


def values_equal(column: dict[str, Any], left: str, right: str, precision: int | None) -> bool:
    """先比归一化字符串；时间列允许一个最小刻度的差异（截断与四舍五入的差别）。"""
    if left == right:
        return True
    if precision is None:
        return False
    left_time = common.parse_sqlite_datetime(left)
    right_time = common.parse_sqlite_datetime(right)
    if left_time is None or right_time is None:
        return False
    return abs(left_time - right_time) <= dt.timedelta(seconds=10**-precision)


def row_digest(values: list[str]) -> str:
    digest = hashlib.sha256()
    for item in values:
        digest.update(item.encode("utf-8"))
        digest.update(b"\x1f")
    return digest.hexdigest()


def canonical_row(
    row: Any,
    columns: list[dict[str, Any]],
    truncations: dict[tuple[str, str], int],
    table: str,
    precisions: dict[str, int],
    precision_override: int | None,
) -> list[str]:
    values = [
        canonical_value(value, column["type"], column_precision(column, precisions, precision_override) or 6)
        for value, column in zip(row, columns)
    ]
    for index, column in enumerate(columns):
        limit = truncations.get((table.lower(), column["name"].lower()))
        if limit is not None:
            values[index] = values[index][:limit]
    return values


def compare_rows(
    table: str,
    columns: list[dict[str, Any]],
    source_rows: list[tuple],
    target_rows: list[tuple],
    truncations: dict[tuple[str, str], int],
    report: dict[str, Any],
    precisions: dict[str, int] | None = None,
    precision_override: int | None = None,
) -> int:
    """逐行比对；返回差异行数，并把前几条明细写进 report。"""
    precisions = precisions or {}
    mismatches = 0
    for source_row, target_row in zip(source_rows, target_rows):
        left = canonical_row(source_row, columns, truncations, table, precisions, precision_override)
        right = canonical_row(target_row, columns, truncations, table, precisions, precision_override)
        if row_digest(left) == row_digest(right):
            continue
        column_diffs = [
            (column["name"], source_value, target_value)
            for column, source_value, target_value in zip(columns, left, right)
            if not values_equal(
                column, source_value, target_value, column_precision(column, precisions, precision_override)
            )
        ]
        if not column_diffs:
            # 归一化字符串不同但每个列都在容差内（例如只差微秒/毫秒），视为一致。
            continue
        mismatches += 1
        if len(report.setdefault("differences", [])) < 20:
            report["differences"].append({"table": table, "rows": column_diffs[:6]})
    return mismatches
