"""仅由独立 maintenance 命令使用。普通迁移不调用这些操作。"""

from __future__ import annotations

import json
import os
from contextlib import closing

from ..adapters import Blocked, connect
from ..mysql_inspect import dump_schema
from .mysql_clear import list_objects
from .mysql_fit_varchar import (
    build_modify_type,
    column_meta,
    normalize_limit,
    primary_key_columns,
)


def maintain(spec, args):
    if spec.driver != "mysql":
        raise Blocked("高级维护仅支持 MySQL 和 MariaDB。")
    write = args.yes and not args.dry_run
    if write and args.confirm_database != spec.database:
        raise Blocked("写操作需要 --yes 和 --confirm-database 明确指定目标库名。")
    with (
        connect(spec, readonly=not write, install=args.auto_install_deps) as db,
        closing(db.raw.cursor()) as cur,
    ):
        if db.scalar("SELECT DATABASE()") != spec.database:
            raise Blocked("当前连接的目标库名不符。")
        report = {"target": db.info(), "dryRun": not write, "operation": args.action}
        if args.action == "clear":
            objects = list_objects(cur)
            report["objects"] = [obj[0] for obj in objects]
            if write and objects:
                if not args.backup_schema:
                    raise Blocked("请使用 --backup-schema 指定新的结构备份路径。结构备份不含业务数据。")
                dump_schema(cur, args.backup_schema)
                db.run("SET FOREIGN_KEY_CHECKS=0")
                for name, kind in objects:
                    db.run("DROP " + ("TABLE" if kind == "BASE TABLE" else "VIEW") + " " + db.quote(name))
                if list_objects(cur):
                    raise Blocked("清空后仍有对象残留。")
        else:
            if not args.table or not args.column:
                raise Blocked("字段修整需要 --table 和 --column。")
            meta = column_meta(cur, args.table, args.column)
            limit = normalize_limit(args.limit) or meta["max_length"]
            if not limit:
                raise Blocked("请输入目标长度 --limit。")
            table, column = db.quote(args.table), db.quote(args.column)
            typ = build_modify_type(meta["column_type"], limit)
            if not typ and "text" not in meta["column_type"].lower():
                raise Blocked("只允许修整文本列。")
            report.update(table=args.table, column=args.column, limit=limit)
            predicate = f"CHAR_LENGTH({column})>%s"
            report["affected"] = db.scalar(f"SELECT COUNT(*) FROM {table} WHERE {predicate}", (limit,))
            if write and report["affected"]:
                if not args.export:
                    raise Blocked("请用 --export 指定原文备份路径。备份包含敏感数据，请妥善保管。")
                keys = primary_key_columns(cur, args.table)
                cols = ",".join(db.quote(c) for c in [*keys, args.column])
                cur.execute(f"SELECT {cols} FROM {table} WHERE {predicate} FOR UPDATE", (limit,))
                with os.fdopen(
                    os.open(args.export, os.O_EXCL | os.O_WRONLY | os.O_CREAT, 0o600), "w", encoding="utf8"
                ) as f:
                    json.dump(
                        [{"keys": dict(zip(keys, row)), "value": row[-1]} for row in cur],
                        f,
                        ensure_ascii=False,
                        default=str,
                    )
                db.run(f"UPDATE {table} SET {column}=LEFT({column}, %s) WHERE {predicate}", (limit, limit))
            if args.alter and typ and write:
                nullable = "NULL" if meta["nullable"] else "NOT NULL"
                db.run(f"ALTER TABLE {table} MODIFY COLUMN {column} {typ} {nullable}")
        if write:
            db.finish(commit=True)
        return report
