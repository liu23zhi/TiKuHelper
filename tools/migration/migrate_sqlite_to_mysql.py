"""旧 SQLite/MySQL 类型转换与配额校验，保留作为兼容边界回归。"""

from __future__ import annotations

import datetime as dt
import re
import sqlite3
from decimal import Decimal
from typing import Any, Iterable

from .mysql_migration_common import quote_mysql, quote_sqlite

ACCESS_TOKEN_QUOTA_LIMIT_MAX_EXCLUSIVE = Decimal("1000000000000")


def sqlite_columns(source: sqlite3.Connection, table_name: str) -> list[dict[str, Any]]:
    rows = source.execute(f"PRAGMA table_info({quote_sqlite(table_name)})").fetchall()
    if not rows:
        raise RuntimeError(f"SQLite 表不存在或没有列：{table_name}")
    return [
        {
            "cid": row[0],
            "name": row[1],
            "type": row[2] or "TEXT",
            "notnull": bool(row[3]),
            "default": row[4],
            "pk": int(row[5]),
        }
        for row in rows
    ]


def normalize_declared_type(declared: str) -> str:
    return re.sub(r"\s+", " ", declared.strip()).upper()


def mysql_type(column: dict[str, Any], primary_key_columns: set[str]) -> str:
    declared = normalize_declared_type(column["type"])
    name = column["name"]
    if name in primary_key_columns and declared.startswith("INTEGER"):
        # BIGINT safely preserves both int32 and int64 IDs used by the service.
        return "BIGINT"
    if declared.startswith("INT") or declared.startswith("INTEGER"):
        return "BIGINT"
    if declared.startswith("BIGINT"):
        return "BIGINT"
    if declared.startswith("TINYINT"):
        return "TINYINT"
    if declared.startswith("SMALLINT"):
        return "SMALLINT"
    if declared.startswith("DECIMAL") or declared.startswith("NUMERIC"):
        if not re.search(r"\(\s*\d+", declared):
            # SQLite NUMERIC without a precision is commonly used for booleans
            # in GORM schemas. DOUBLE preserves both integer and fractional
            # values without inventing a DECIMAL precision that SQLite never
            # declared.
            return "DOUBLE"
        return declared.replace("NUMERIC", "DECIMAL", 1)
    if declared.startswith("DOUBLE") or declared.startswith("REAL") or declared.startswith("FLOAT"):
        return "DOUBLE"
    if declared.startswith("BOOL"):
        return "TINYINT(1)"
    if declared.startswith("CHAR"):
        if re.search(r"\(\s*\d+", declared):
            return declared
        return "LONGTEXT"
    if declared.startswith("VARCHAR"):
        if re.search(r"\(\s*\d+", declared):
            # 保留声明的长度，**不要**因为 >255 就放大成 LONGTEXT。
            #
            # 原实现把 varchar(n>255) 一律改成 LONGTEXT，理由是「SQLite 不强制
            # VARCHAR(n)，放大后历史行才不会在严格写入时失败」。但那个理由只在
            # 「有历史行真的超长」时成立，而放大的真实副作用是**丢掉默认值**：
            # MySQL/MariaDB 的规则里 LONGTEXT 属于大字段，而 sqlite_default_sql()
            # （见下方）对 LONGTEXT 一律拒绝 —— 于是 async_tasks.source_path、
            # review_rebate_programs.store_url 等 7 个 `varchar(512|1024) NOT NULL
            # DEFAULT ''` 的列会让整个迁移在预检阶段直接失败。
            #
            # 实测（MariaDB 11.4.13）：varchar(512)/1024/4096 NOT NULL DEFAULT ''
            # 全部建表成功且默认值生效；varchar(16383) 才因 65535 行宽上限失败。
            # 真实 schema 里最宽的是 varchar(1024)，离上限很远。
            #
            # 因此改成：有长度就照抄。SQLite 不强制长度这件事由「原样保留玩家声明的
            # 长度」处理 —— 如果历史数据真的超长，那是 schema 与实际数据不一致，
            # 应该在校验阶段报出来（见 verify 工具的逐行比对），而不是静默换成
            # 一个大字段类型并因此丢掉默认值。
            return declared
        # 无长度（裸 `varchar`）：SQLite 不限制，MySQL 必须有长度，只能放大。
        return "LONGTEXT"
    if declared.startswith("DATE") and not declared.startswith("DATETIME"):
        return "DATE"
    if declared.startswith("TIMESTAMP") or declared.startswith("DATETIME"):
        return "DATETIME(6)"
    if declared.startswith("TIME"):
        return "TIME(6)"
    if declared.startswith("BLOB"):
        return "LONGBLOB"
    # SQLite TEXT has no length limit; LONGTEXT also keeps JSON and audit bodies intact.
    return "LONGTEXT"


def parse_datetime(value: Any) -> Any:
    if not isinstance(value, str):
        return value
    text = value.strip()
    if not text:
        return value
    candidate = text.replace("Z", "+00:00")
    try:
        parsed = dt.datetime.fromisoformat(candidate)
    except ValueError:
        return value
    # MySQL DATETIME has no timezone. Preserve the stored wall-clock value.
    return parsed.replace(tzinfo=None) if parsed.tzinfo else parsed


def convert_value(value: Any, declared_type: str) -> Any:
    if value is None:
        return None
    normalized = normalize_declared_type(declared_type)
    if "DATE" in normalized or "TIME" in normalized:
        return parse_datetime(value)
    if "DECIMAL" in normalized or "NUMERIC" in normalized:
        try:
            return Decimal(str(value))
        except Exception:
            return value
    if isinstance(value, memoryview):
        return value.tobytes()
    return value


def access_token_quota_is_representable(value: Any) -> bool:
    """Only allow values MySQL DECIMAL(18,6) can store without altering quota."""
    if value is None:
        return True  # Legacy SQL NULL remains NULL, not an implicit zero.
    try:
        quota = Decimal(str(value))
        return (
            quota.is_finite()
            and 0 <= quota < ACCESS_TOKEN_QUOTA_LIMIT_MAX_EXCLUSIVE
            and quota == quota.quantize(Decimal("0.000001"))
        )
    except (ArithmeticError, ValueError):
        return False


def validate_access_token_quotas(source: sqlite3.Connection, tables: Iterable[str]) -> None:
    for table in tables:
        if table.lower() != "access_tokens":
            continue
        for column in sqlite_columns(source, table):
            if column["name"].lower() != "total_quota_limit":
                continue
            query = f"SELECT {quote_sqlite(column['name'])} FROM {quote_sqlite(table)}"
            invalid = sum(not access_token_quota_is_representable(row[0]) for row in source.execute(query))
            if invalid:
                raise RuntimeError(
                    f"access_tokens.total_quota_limit 有 {invalid} 个值不能无损迁移；"
                    "保留源值和状态，拒绝将其归零为不限额，请人工修正后重试"
                )


def copy_table(source: sqlite3.Connection, target, table_name: str, staging_name: str, batch_size: int) -> int:
    columns = sqlite_columns(source, table_name)
    names = [column["name"] for column in columns]
    source_sql = f"SELECT {', '.join(quote_sqlite(name) for name in names)} FROM {quote_sqlite(table_name)}"
    insert_sql = (
        f"INSERT INTO {quote_mysql(staging_name)} ({', '.join(quote_mysql(name) for name in names)}) "
        f"VALUES ({', '.join(['%s'] * len(names))})"
    )
    count = 0
    cursor = source.execute(source_sql)
    while True:
        rows = cursor.fetchmany(batch_size)
        if not rows:
            break
        converted = []
        for row in rows:
            converted_row = []
            for value, column in zip(row, columns):
                if table_name.lower() == "access_tokens" and column["name"].lower() == "total_quota_limit":
                    if not access_token_quota_is_representable(value):
                        raise RuntimeError("access_tokens.total_quota_limit 不能无损迁移；已拒绝发布")
                converted_row.append(convert_value(value, column["type"]))
            converted.append(tuple(converted_row))
        with target.cursor() as target_cursor:
            target_cursor.executemany(insert_sql, converted)
            target_cursor.execute("SHOW WARNINGS LIMIT 1")
            warning = target_cursor.fetchone()
            if warning:
                raise RuntimeError(f"{table_name} 批量写入产生 MySQL 警告，已拒绝发布：{warning}")
        target.commit()
        count += len(rows)
        print(f"  {table_name}: {count} 行")
    return count
