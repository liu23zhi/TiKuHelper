"""用服务内置定义重建目标题库变更队列。"""

from __future__ import annotations

from contextlib import nullcontext
from dataclasses import replace

from .adapters import Blocked, Difference, connect
from .adapters.catalog import (
    OUTBOX_TABLE,
    OUTBOX_TRIGGERS,
    PG_OUTBOX_BODY,
    Column,
    Table,
    list_objects,
    mysql_grants,
    mysql_has_privileges,
    outbox_trigger_body,
)
from .schema import ddl, mismatches

QUEUE = Table(
    columns={
        "id": Column("id", "integer", True, None, True),
        "kind": Column("kind", "varchar(12)", True, None),
        "row_id": Column("row_id", "integer", True, None),
    },
    key=("id",),
)
BINLOG_PRIVILEGE = (
    "目标已启用二进制日志且未启用 log_bin_trust_function_creators。"
    "业务账号无法创建题库索引触发器，请通过 --trigger-admin-env 提供同一目标库的授权安装账号。"
)


def target_trigger_admin(target, admin):
    if admin is None:
        return None
    keys = ("host", "port", "unix_socket", "ssl_verify_cert", "ssl_verify_identity")
    if target.driver != "mysql" or admin.driver != "mysql" or target.database != admin.database or any(
        target.options.get(key) != admin.options.get(key) for key in keys
    ):
        raise Blocked("--trigger-admin-env 只适用于连接位置、库名及 TLS 设置一致的 MySQL/MariaDB 目标库。")
    return replace(target, options={**target.options, **{k: admin.options[k] for k in ("user", "password")}})


def check_target_permissions(db, admin, install=False):
    if db.spec.driver != "mysql":
        return
    # The trigger runs as the target application account even if an administrator
    # installs it. Require its database grant to cover temporary and final names.
    grants = mysql_grants(db)
    # MariaDB can use the app's active role for changes issued by the app, but
    # another writer cannot rely on that role. Use direct definer grants there.
    definer_grants = mysql_grants(db, direct=True) if db.kind == "mariadb" else grants
    if not mysql_has_privileges(db, definer_grants, {"TRIGGER", "SELECT", "INSERT"}):
        raise Blocked("目标业务账号缺少运行题库索引触发器所需的库级 TRIGGER、SELECT、INSERT 权限。")
    if admin:
        with connect(admin, install=install) as creator:
            if creator.kind != db.kind or list_objects(creator):
                raise Blocked("触发器安装账号未连接到同一个空目标库。")
    else:
        log_bin, trust = db.run("SELECT @@GLOBAL.log_bin, @@GLOBAL.log_bin_trust_function_creators")[0]
        elevated = {"SUPER", "ALL PRIVILEGES"}
        if db.kind == "mysql" and db.version.startswith("8.0."):
            elevated.add("SET_USER_ID")
        if log_bin and not trust and not any(
            action == "GRANT" and scope == (None, None) and elevated & privileges
            for action, scope, privileges in grants
        ):
            raise Blocked(BINLOG_PRIVILEGE)


def create_queue(db, physical):
    if db.kind == "sqlite":
        db.run(
            f"CREATE TABLE {db.quote(physical)} ("
            "id INTEGER PRIMARY KEY AUTOINCREMENT,kind varchar(12) NOT NULL,row_id INTEGER NOT NULL)"
        )
    else:
        for sql in ddl(db, OUTBOX_TABLE, physical, QUEUE):
            db.run(sql)


def check_queue(db, actual, physical, *, empty=False):
    if physical not in actual:
        raise Difference("目标缺少题库索引队列表。")
    errors = mismatches(db.kind, {OUTBOX_TABLE: actual[physical]}, {OUTBOX_TABLE: QUEUE})
    if errors:
        raise Difference("目标题库索引队列结构不一致，" + "、".join(errors))
    if empty and db.scalar(f"SELECT COUNT(*) FROM {db.quote(physical)}"):
        raise Difference("目标题库索引队列在发布前应为空。")


def install_outbox(db, tables, queue, admin=None):
    definer = ""
    if admin:
        identity = db.scalar("SELECT CURRENT_USER()") or ""
        user, sep, host = identity.rpartition("@")
        if not (user and sep and host):
            raise Blocked("无法确认目标业务账号的实际授权身份。")
        definer = f" DEFINER={db.quote(user)}@{db.quote(host)}"
        # The second connection must see this run's uniquely named staging
        # tables. Matching connection strings alone is insufficient with proxies.
        db.finish(commit=True)
    with (connect(admin, readonly=False) if admin else nullcontext(db)) as creator:
        if admin and (creator.kind != db.kind or list_objects(creator) != set(tables.values()) | {queue}):
            raise Blocked("触发器安装账号未看到本次目标暂存表，已拒绝执行。")
        if db.kind == "postgres":
            function = f"{db.quote(db.spec.schema)}.tiku_es_capture"
            db.run(f"CREATE FUNCTION {function}() RETURNS trigger LANGUAGE plpgsql AS $${PG_OUTBOX_BODY}$$")
        for name, (table, kind, event) in OUTBOX_TRIGGERS.items():
            physical = tables[table]
            body = outbox_trigger_body(kind, event)
            if db.kind == "sqlite":
                subject = physical  # The two SQLite table identifiers come from OUTBOX_TRIGGERS.
                body = "BEGIN " + body + "; END"
            else:
                subject = db.quote(physical)
                if db.kind == "postgres":
                    body = f"EXECUTE FUNCTION {function}('{kind}')"
            try:
                creator.run(f"CREATE{definer} TRIGGER {name} AFTER {event} ON {subject} FOR EACH ROW {body}")
            except Exception as exc:
                if db.spec.driver == "mysql":
                    code = exc.args[0] if exc.args else None
                    if code == 1419 and not admin:
                        raise Difference(BINLOG_PRIVILEGE) from None
                    if code in (1044, 1142, 1227, 1419):
                        raise Difference("目标题库索引触发器安装权限不足，未发布迁移。") from None
                raise
    if admin:
        for name, definer in db.run(
            "SELECT trigger_name,definer FROM information_schema.triggers WHERE trigger_schema=database()"
        ):
            if name in OUTBOX_TRIGGERS and definer != identity:
                raise Difference("目标题库索引触发器的 DEFINER 与业务账号不一致。")
