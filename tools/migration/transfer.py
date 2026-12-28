"""流式复制及全量校验。只有通过校验的数据才能发布。"""

from __future__ import annotations

import datetime as dt
import hashlib
import json
import math
import os
import re
import secrets
import sqlite3
import sys
import tempfile
import time
from contextlib import closing, nullcontext
from decimal import Decimal, InvalidOperation, localcontext
from pathlib import Path

from .adapters import Blocked, Connection, Difference, connect
from .adapters.catalog import (
    OUTBOX_TABLE,
    catalog,
    empty_destination,
    list_objects,
    sqlite_destination,
)
from .billing_text import postgres_text
from .outbox import check_queue, check_target_permissions, create_queue, install_outbox, target_trigger_admin
from .schema import (
    create_sqlite,
    ddl,
    manifest,
    mismatches,
    normalize,
    source_plan,
    storage_type,
)
from .schema.historical import WIDE_ID_TABLES

SHANGHAI = dt.timezone(dt.timedelta(hours=8))
UTC = dt.timezone.utc
MONEY = {
    "users": ("balance", "gift_balance"),
    "billing_records": ("amount", "gift_charged", "principal_charged"),
    "access_tokens": ("total_quota_limit", "total_amount_used"),
    "script_escrows": ("available_micros",),
}


def clock(spec):
    return UTC if spec.options.get("clock") == "+00:00" else SHANGHAI


def timestamp(value, source, target, precision):
    # 带偏移的时间按绝对时刻转换。历史无时区的业务时间按连接声明时区解释。
    if isinstance(value, str):
        text = value.strip().replace("Z", "+00:00")
        text = re.sub(r"\.(\d+)", lambda m: "." + m[1].ljust(6, "0")[:6], text, count=1)
        value = dt.datetime.fromisoformat(text)
    if not isinstance(value, dt.datetime):
        raise ValueError
    if not value.tzinfo:
        value = value.replace(tzinfo=clock(source))
    tick = 10 ** (6 - precision)
    value = value.replace(microsecond=value.microsecond // tick * tick)
    if target.driver == "postgres":
        return value.astimezone(UTC)
    local = value.astimezone(clock(target))
    if target.driver == "mysql":
        if local.year < 1000:
            raise ValueError
        return local.replace(tzinfo=None)
    return local.isoformat(sep=" ", timespec="microseconds")


def convert(table, col, value, source, target, precision=6, *, padding=None, snapshot=None):
    """使用业务列声明做双向转换。错误只含定位，不输出行值或原始例外。"""
    if value is None:
        if col.required:
            raise Blocked(f"{table}.{col.name} 非空列出现 NULL")
        return None
    kind = normalize(col.sqltype)
    typ = storage_type(table, col, target.driver)
    try:
        if kind.startswith("datetime"):
            return timestamp(value, source, target, precision)
        if kind in {"numeric", "boolean"}:
            if value not in (0, 1, True, False):
                raise ValueError
            return bool(value)
        if kind.startswith("decimal"):
            number = Decimal(str(value))
            width, scale = map(int, re.findall(r"\d+", kind))
            with localcontext() as context:
                context.prec = max(40, width)
                if (
                    not number.is_finite()
                    or number.adjusted() >= width - scale
                    or number.quantize(Decimal(1).scaleb(-scale)) != number
                ):
                    raise ValueError
                if table == "access_tokens" and col.name == "total_quota_limit" and number < 0:
                    raise ValueError
                if target.driver == "sqlite":
                    # SQLite NUMERIC may choose IEEE double. Reject values that would round.
                    integer = number.to_integral_value()
                    if (number != integer or not -(2**63) <= integer < 2**63) and Decimal(
                        str(float(number))
                    ) != number:
                        raise ValueError
                    return normalized(number)
                return number
        if kind in {"tinyint", "integer", "bigint", "int"}:
            n = int(value)
            if n != value:
                raise ValueError
            if col.auto and table in WIDE_ID_TABLES and not -(2**31) <= n < 2**31:
                raise Blocked(f"{table}.{col.name} 超出应用 int32 范围，不能安全迁移。")
            unsigned = typ.endswith("unsigned")
            bits = {"tinyint": 8, "smallint": 16, "int": 32, "integer": 32}.get(typ.split()[0], 64)
            if target.driver == "sqlite":
                bits = 64
            if not ((0 <= n < 2**bits) if unsigned else (-(2 ** (bits - 1)) <= n < 2 ** (bits - 1))):
                raise ValueError
            return n
        if "blob" in kind:
            if not isinstance(value, (bytes, memoryview, bytearray)):
                raise ValueError
            if target.driver == "mysql" and typ == "blob" and len(value) > 65535:
                raise ValueError
            return bytes(value)
        if kind in {"real", "double"}:
            if not math.isfinite(float(value)) or (
                isinstance(value, Decimal) and Decimal(str(float(value))) != value
            ):
                raise ValueError
            return float(value)
        if not isinstance(value, str):
            raise ValueError
        if target.driver == "postgres" and "\x00" in value:
            text = postgres_text(table, col.name, value, strip_padding=padding is not None, snapshot=snapshot)
            if padding is not None:
                padding["rows"] += 1
                padding["characters"] += len(value) - len(text)
            value = text
        bound = re.fullmatch(r"(?:var)?char\((\d+)\)", typ)
        if bound and len(value) > int(bound[1]):
            raise ValueError
        if typ.startswith("char("):
            if source.driver == "postgres":
                # PostgreSQL bpchar is blank padded, unlike SQLite and MySQL.
                value = value.rstrip(" ")
            elif target.driver != "sqlite" and value.endswith(" "):
                raise ValueError
        if target.driver == "mysql":
            if len(value.encode()) > {"text": 65535, "mediumtext": 16777215}.get(typ, 2**32 - 1):
                raise ValueError
        return value
    except (ValueError, OverflowError, TypeError, InvalidOperation):
        raise Blocked(f"{table}.{col.name} 不能无损迁移，请核对类型、范围、长度及精度。") from None


def normalized(value):
    if isinstance(value, bytes):
        return {"binary": hashlib.sha256(value).hexdigest()}
    if isinstance(value, Decimal):
        if not value:
            return "0"
        raw = format(value, "f")
        return raw.rstrip("0").rstrip(".") if "." in raw else raw
    if isinstance(value, dt.datetime):
        return value.isoformat()
    if isinstance(value, float) and value == 0:
        return 0.0
    return value


def digest(values) -> bytes:
    # Length-safe and typed, notably SQL NULL never equals the string "NULL".
    return hashlib.sha256(
        json.dumps(values, ensure_ascii=False, separators=(",", ":"), allow_nan=False).encode()
    ).digest()


def padding_stats(target, enabled):
    if not enabled:
        return None
    if target.driver != "postgres":
        raise Blocked("--strip-billing-nul-padding 仅适用于 PostgreSQL 目标库。")
    return {"rows": 0, "characters": 0}


def rows(db, table, name, target, size, precision=None, *, spec=None, defaults=None, padding=None):
    cols = tuple((spec or manifest()[table]).columns.values())
    # 仅在读旧源时投影仓库内固定的常量。核对目标时总是读取真实列值。
    defaults = defaults or {}
    fields = ",".join(defaults.get(c.name, db.quote(c.name)) for c in cols)
    query = f"SELECT {fields} FROM {db.quote(name)}"
    if table == "system_settings":
        query += f" WHERE substr({db.quote('key')},1,11)<>'tiku_index_'"
    precision = precision or {}
    snapshot = (
        next((i for i, c in enumerate(cols) if c.name == "unit_price_snapshot"), None)
        if table == "billing_records"
        else None
    )
    with db.stream(query) as cur:
        while batch := cur.fetchmany(size):
            yield [
                tuple(
                    convert(
                        table,
                        c,
                        x,
                        db.spec,
                        target,
                        precision.get(c.name, 6),
                        padding=padding,
                        snapshot=row[snapshot] if snapshot is not None else None,
                    )
                    for c, x in zip(cols, row, strict=True)
                )
                for row in batch
            ]


def next_id(db, table, spec, *, published=False):
    col = next((c.name for c in spec.columns.values() if c.auto), None)
    if not col:
        return None
    q = db.quote
    maximum = db.scalar(f"SELECT MAX({q(col)}) FROM {q(table)}") or 0
    if db.kind == "sqlite":
        recorded = db.scalar("SELECT seq FROM sqlite_sequence WHERE name=?", (table,)) or 0
    elif db.kind == "postgres":
        seq = db.scalar("SELECT pg_get_serial_sequence(%s,%s)", (q(table), col))
        if not seq:
            raise Blocked(f"{table} 缺失自增序列。")
        # Resolve via catalog and quote each identifier. Never concatenate a returned SQL expression.
        schema, name, step = db.run(
            """SELECT n.nspname,c.relname,s.seqincrement FROM pg_sequence s
            JOIN pg_class c ON c.oid=s.seqrelid JOIN pg_namespace n ON n.oid=c.relnamespace
            WHERE c.oid=%s::regclass""",
            (seq,),
        )[0]
        if step != 1:
            raise Blocked(f"{table} 序列步长无法等价转换。")
        last, used = db.run(f"SELECT last_value,is_called FROM {q(schema)}.{q(name)}")[0]
        recorded = last if used else last - 1
        # 目标序列必须真正能发出预期的下一号。用 MAX(id) 兜底会掩盖序列回退。
        if published:
            return recorded + 1
    else:
        increment = db.scalar(
            "SELECT auto_increment FROM information_schema.tables "
            "WHERE table_schema=DATABASE() AND table_name=%s",
            (table,),
        )
        if increment is None:
            raise Blocked(f"{table} 无法确认自增值。")
        recorded = increment - 1
    desired = max(0, recorded, maximum) + 1
    if table in WIDE_ID_TABLES and desired >= 2**31:
        raise Blocked(f"{table}.{col} 下一自增值超出应用 int32 范围，不能安全迁移。")
    return desired


def reset_sequence(db, name, spec, desired):
    if desired is None:
        return
    q = db.quote
    col = next(c.name for c in spec.columns.values() if c.auto)
    if db.kind == "postgres":
        # Only freshly created staging sequences may be advanced.
        db.run("SELECT setval(pg_get_serial_sequence(%s,%s),%s,false)", (q(name), col, desired))
    elif db.kind == "sqlite":
        db.run("DELETE FROM sqlite_sequence WHERE name=?", (name,))
        db.run("INSERT INTO sqlite_sequence(name,seq) VALUES(?,?)", (name, desired - 1))
    else:
        db.run(f"ALTER TABLE {q(name)} AUTO_INCREMENT={int(desired)}")


def references(db, names):
    report = {}
    q = db.quote
    for child, key, parent in (
        ("billing_records", "user_id", "users"),
        ("access_tokens", "user_id", "users"),
        ("billing_records", "access_token_id", "access_tokens"),
        ("script_escrows", "script_id", "user_scripts"),
        ("script_run_sessions", "script_id", "user_scripts"),
    ):
        if child in names and parent in names:
            report[child + "." + key] = db.scalar(
                f"SELECT count(*) FROM {q(names[child])} c LEFT JOIN {q(names[parent])} p "
                f"ON c.{q(key)}=p.id WHERE c.{q(key)}>0 AND p.id IS NULL"
            )
    return report


def check_table(source, dest, table, physical, size, actual, *, plan=None, padding=None):
    spec = plan.tables[table] if plan else manifest()[table]
    fields = list(spec.columns)
    keys = [fields.index(k) for k in spec.key]
    metrics = [fields.index(k) for k in MONEY.get(table, ()) if k in fields]
    precision = {}
    for name, col in actual.columns.items():
        if col.sqltype.startswith("datetime") and dest.spec.driver == "mysql":
            precision[name] = int(next(iter(re.findall(r"\d+", col.sqltype)), "0"))
    # Temporary disk-backed multiset of digests. Handles composite keys and no-PK duplicate rows,
    # does not depend on string collation, and never writes row contents to verification scratch.
    with closing(sqlite3.connect("")) as scratch:
        scratch.execute("CREATE TABLE hashes(k BLOB, v BLOB, n INTEGER, PRIMARY KEY(k,v)) WITHOUT ROWID")
        summary = []
        for db, name, delta in ((source, table, 1), (dest, physical, -1)):
            count = 0
            sums = {fields[i]: Decimal(0) for i in metrics}
            for batch in rows(
                db,
                table,
                name,
                dest.spec,
                size,
                precision,
                spec=spec,
                defaults=plan.defaults.get(table) if plan and db is source else None,
                padding=padding if db is source else None,
            ):
                hashes = []
                for row in batch:
                    values = [normalized(x) for x in row]
                    for i in metrics:
                        if row[i] is not None:
                            with localcontext() as context:
                                context.prec = 64
                                sums[fields[i]] += Decimal(str(row[i]))
                            values[i] = normalized(Decimal(str(row[i])))
                    hashes.append((digest([values[i] for i in keys]), digest(values), delta))
                scratch.executemany(
                    "INSERT INTO hashes VALUES(?,?,?) ON CONFLICT(k,v) DO UPDATE SET n=n+excluded.n", hashes
                )
                count += len(batch)
            summary.append((count, sums))
        invalid = scratch.execute("SELECT COUNT(*) FROM hashes WHERE n<>0").fetchone()[0]
        if invalid or summary[0] != summary[1]:
            raise Difference(
                f"表 {table} 数据不一致，源 {summary[0][0]} 行，目标 {summary[1][0]} 行，键或内容差异 {invalid} 组。"
            )
    if next_id(source, table, spec) != next_id(dest, physical, spec, published=True):
        raise Difference(f"表 {table} 自增高水位不一致。")
    return {"rows": summary[0][0], "mode": "full", "reconciled": list(summary[0][1])}


def compare(source, dest, names, size, *, queue=OUTBOX_TABLE, empty_queue=False, plan=None, padding=None):
    # Source and connection validation are separate. Once comparison starts,
    # an unrepresentable value is a failed comparison, not a connection error.
    try:
        return _compare(source, dest, names, size, queue, empty_queue, plan, padding)
    except Blocked as exc:
        raise Difference(f"校验失败：{exc}") from None


def _compare(source, dest, names, size, queue, empty_queue, plan, padding):
    plan = plan or source_plan(source)
    if names.keys() != plan.tables.keys():
        raise Difference("校验范围与源库业务表不一致。")
    actual = catalog(dest, trigger_tables=names, complete_outbox=True)
    check_queue(dest, actual, queue, empty=empty_queue)
    rename = {queue: OUTBOX_TABLE, **{physical: table for table, physical in names.items()}}
    differences = mismatches(dest.kind, {rename.get(k, k): v for k, v in actual.items()}, plan.tables)
    if differences:
        raise Difference("目标结构不一致，" + "、".join(differences))
    report = {}
    for t, n in names.items():
        report[t] = check_table(source, dest, t, n, size, actual[n], plan=plan, padding=padding)
    if references(source, {t: t for t in names}) != references(dest, names):
        raise Difference("账户、令牌、账单或冻结金关联不一致。")
    return report


def preflight(source, target, size, install=False, trigger_admin=None, strip_padding=False, plan=None):
    padding = padding_stats(target, strip_padding)
    admin = target_trigger_admin(target, trigger_admin)
    if source.spec.driver == target.driver:
        if target.driver == "sqlite":
            path = Path(target.database)
            if path.exists() and path.samefile(source.spec.database):
                raise Blocked("源和目标是同一 SQLite 文件。")
        elif source.spec.location() == target.location():
            raise Blocked("源和目标是同一个数据库。")
    if target.driver == "sqlite":
        sqlite_destination(target)
        destination = {"driver": "sqlite", "location": target.location()}
    else:
        with connect(target, install=install) as check:
            destination = check.info()
            if source.kind == check.kind:
                raise Blocked("请指定不同数据库类型，同引擎备份请使用原生工具。")
            empty_destination(check)
            check_target_permissions(check, admin, install)
    if source.kind == destination["driver"]:
        raise Blocked("请指定不同数据库类型，同引擎备份请使用原生工具。")
    plan = plan or source_plan(source)
    counts = {}
    for name, table in plan.tables.items():
        sequence = next_id(source, name, table)
        if sequence:
            auto = next(c for c in table.columns.values() if c.auto)
            convert(name, auto, sequence, source.spec, target)
        counts[name] = sum(
            len(batch)
            for batch in rows(
                source,
                name,
                name,
                target,
                size,
                spec=table,
                defaults=plan.defaults.get(name),
                padding=padding,
            )
        )
    return {
        "compatibility": plan.report(),
        "billingNulPadding": padding or {"rows": 0, "characters": 0},
        "source": source.info(),
        "target": destination,
        "schemaVersion": 1,
        "tables": counts,
        "rows": sum(counts.values()),
        "rules": "保留主键、自增高水位、定点金额、凭据和归档数据。时间按连接时区转换，精度最多微秒。目标 MySQL/MariaDB 使用 utf8mb4_bin。重建空索引队列和六个内置触发器，旧队列内容和本地 ES 状态不复制。",
    }


def write_table(source, dest, table, physical, size, started, plan, padding):
    q = dest.quote
    spec = plan.tables[table]
    columns = ",".join(q(c) for c in spec.columns)
    marks = ",".join([dest.param] * len(spec.columns))
    sql = f"INSERT INTO {q(physical)} ({columns}) VALUES ({marks})"
    count = 0
    with closing(dest.raw.cursor()) as cur:
        # psycopg 负责文本转义、NULL 和 bytea 编码，COPY 仍在原发布事务内。
        stream = (
            cur.copy(f"COPY {q(physical)} ({columns}) FROM STDIN")
            if dest.kind == "postgres"
            else nullcontext()
        )
        with stream as writer:
            for batch in rows(
                source,
                table,
                table,
                dest.spec,
                size,
                spec=spec,
                defaults=plan.defaults.get(table),
                padding=padding,
            ):
                if writer is not None:
                    for row in batch:
                        writer.write_row(row)
                else:
                    cur.executemany(sql, batch)
                    if dest.spec.driver == "mysql" and dest.run("SHOW WARNINGS LIMIT 1"):
                        raise Difference(f"{table} 批量写入产生警告，拒绝发布。")
                count += len(batch)
                print(
                    f"  {table}  已迁移 {count} 行  用时 {time.monotonic() - started:.1f} 秒", file=sys.stderr
                )
    reset_sequence(dest, physical, spec, next_id(source, table, spec))


def analyze_postgres_tables(target, table_names):
    """迁移发布并通过核对后，逐表执行 PostgreSQL ANALYZE 刷新优化器统计信息。"""
    if target.driver != "postgres":
        return 0
    ordered = sorted(set(table_names))
    if not ordered:
        return 0
    started = time.monotonic()
    with connect(target, readonly=False) as db:
        # 结束 init() 开启的事务，回到 autocommit 模式逐表 ANALYZE，
        # 避免单事务长时间占用快照，并确保每张表统计信息立即对新查询生效。
        db.finish(commit=True)
        for name in ordered:
            db.run("ANALYZE " + db.quote(name))
    print(
        f"  已刷新 PostgreSQL 优化器统计信息（{len(ordered)} 张表，用时 {time.monotonic() - started:.1f} 秒）",
        file=sys.stderr,
    )
    return len(ordered)


def migrate(source, target, size, keep=False, trigger_admin=None, strip_padding=False, plan=None):
    plan = plan or source_plan(source)
    padding = padding_stats(target, strip_padding)
    admin = target_trigger_admin(target, trigger_admin)
    started = time.monotonic()
    prefix = "__tiku_" + secrets.token_hex(6) + "_"
    published = False
    publishing = False
    tmp = None
    if target.driver == "sqlite":
        sqlite_destination(target)
        fd, tmp = tempfile.mkstemp(prefix=prefix, dir=Path(target.database).parent)
        os.close(fd)
        staging = Connection("sqlite", tmp)
    else:
        staging = target
    try:
        with connect(staging, readonly=False) as dest:
            names = {}
            queue = ""
            try:
                empty_destination(dest)
                if dest.kind == "sqlite":
                    create_sqlite(dest, plan.tables)
                for index, (name, table) in enumerate(plan.tables.items()):
                    physical = name if tmp else prefix + str(index)
                    if not tmp:
                        for sql in ddl(dest, name, physical, table):
                            dest.run(sql)
                    names[name] = physical
                    write_table(source, dest, name, physical, size, started, plan, padding)
                if dest.kind == "postgres":
                    # Only the objects in this transaction are visible before commit.
                    owned = set(names.values())
                    for t, n in names.items():
                        for col in plan.tables[t].columns.values():
                            if col.auto:
                                owned.add(n + "_" + col.name + "_seq")
                    if list_objects(dest) != owned:
                        raise Difference("发布前发现非本次创建的对象。")
                    for t, n in names.items():
                        dest.run(f"ALTER TABLE {dest.quote(n)} RENAME TO {dest.quote(t)}")
                        if plan.tables[t].key:
                            dest.run(
                                f"ALTER TABLE {dest.quote(t)} RENAME CONSTRAINT {dest.quote(n + '_pkey')} TO {dest.quote(t + '_pkey')}"
                            )
                        for col in plan.tables[t].columns.values():
                            if col.auto:
                                suffix = "_" + col.name + "_seq"
                                dest.run(
                                    f"ALTER SEQUENCE {dest.quote(n + suffix)} RENAME TO {dest.quote(t + suffix)}"
                                )
                    names = {t: t for t in names}
                queue_name = prefix + "outbox" if dest.spec.driver == "mysql" else OUTBOX_TABLE
                create_queue(dest, queue_name)
                queue = queue_name
                # Install after the copy, so the derived queue starts empty.
                # MySQL-family triggers follow the staging tables through the
                # in-schema rename. Their bodies reference the final queue name.
                install_outbox(dest, names, queue, admin)
                compare(
                    source,
                    dest,
                    names,
                    size,
                    queue=queue,
                    empty_queue=True,
                    plan=plan,
                    padding=padding_stats(target, strip_padding),
                )
                if tmp or dest.kind == "postgres":
                    publishing = dest.kind == "postgres"
                    dest.finish(commit=True)
                    published = publishing
                else:
                    staged = {**names, OUTBOX_TABLE: queue}
                    empty_destination(dest, staged.values())
                    rename = ", ".join(f"{dest.quote(n)} TO {dest.quote(t)}" for t, n in staged.items())
                    publishing = True
                    dest.run("RENAME TABLE " + rename)
                    published = True
            finally:
                if not tmp and not publishing and not keep and dest.spec.driver == "mysql":
                    # MySQL DDL commits independently. Never drop existing or published tables.
                    for name in (*names.values(), queue):
                        if not name:
                            continue
                        try:
                            dest.run(f"DROP TABLE IF EXISTS {dest.quote(name)}")
                        except Exception:
                            print("暂存表清理失败，请在目标库检查 " + name, file=sys.stderr)
        if tmp:
            sqlite_destination(target)
            # Hard linking a closed file is atomic, and cannot overwrite a raced destination.
            os.link(tmp, target.database)
            published = True
    except Exception as exc:
        if not publishing:
            if keep:
                print("暂存位置：" + str(tmp or prefix), file=sys.stderr)
            if isinstance(exc, (Blocked, Difference)):
                raise
            raise Difference(f"复制或发布失败（{type(exc).__name__}），未切换服务。") from None
        # A lost acknowledgement may hide a successful atomic publish. Never retry a write.
        print("发布回执未知，正重新只读核对目标库。", file=sys.stderr)
    finally:
        if tmp and (published or not keep):
            Path(tmp).unlink(missing_ok=True)
    try:
        with connect(target) as final:
            report = compare(
                source,
                final,
                {t: t for t in plan.tables},
                size,
                plan=plan,
                padding=padding_stats(target, strip_padding),
            )
    except Exception as exc:
        if published and isinstance(exc, Difference):
            raise
        raise Difference("无法确认发布结果。请先运行 verify 核对目标库，勿重试写入或清库。") from None
    if target.driver == "postgres":
        try:
            analyze_postgres_tables(target, (*plan.tables, OUTBOX_TABLE))
        except Exception as exc:
            # 数据已原子发布并通过全量核对，统计信息刷新失败不得误报迁移失败或诱导重试写入。
            print(
                f"目标库数据已发布并通过核对，但刷新 PostgreSQL 统计信息失败（{type(exc).__name__}），请手动执行 ANALYZE。",
                file=sys.stderr,
            )
    return report
