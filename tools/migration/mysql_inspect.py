"""导出 MySQL/MariaDB 表结构，不含业务数据。"""

import datetime as dt
from pathlib import Path

from . import mysql_migration_common as common


def dump_schema(cursor, path: str) -> int:
    """导出结构备份：只含 CREATE TABLE，供清库后回滚/比对，不含任何数据。"""
    cursor.execute(
        "SELECT table_name FROM information_schema.tables "
        "WHERE table_schema = DATABASE() AND table_type = 'BASE TABLE' ORDER BY table_name"
    )
    names = [row[0] for row in cursor.fetchall()]
    lines = [
        "-- tikuAdapter 目标库结构备份（仅结构，不含数据）",
        "-- 生成时间 %s，表数 %d" % (dt.datetime.now().strftime("%Y-%m-%d %H:%M:%S"), len(names)),
        "SET NAMES utf8mb4;",
        "",
    ]
    for name in names:
        cursor.execute("SHOW CREATE TABLE %s" % common.quote_mysql(name))
        lines.append("DROP TABLE IF EXISTS %s;" % common.quote_mysql(name))
        lines.append(cursor.fetchone()[1] + ";")
        lines.append("")
    with Path(path).open("x", encoding="utf-8") as f:
        f.write("\n".join(lines))
    return len(names)
