"""TiKuHelper 数据库迁移、核对、旧配置导入。"""

from __future__ import annotations

import argparse
import getpass
import json
import os
import sys
from contextlib import closing
from dataclasses import asdict
from pathlib import Path

from . import legacy
from .adapters import Blocked, Connection, Difference, connect
from .adapters.catalog import catalog
from .maintenance import maintain
from .mysql_compare_schema import diff_schema_dumps, parse_schema_dump
from .mysql_inspect import dump_schema
from .mysql_migration_common import add_mysql_arguments, require_target
from .schema import source_plan
from .transfer import compare, migrate, padding_stats, preflight

COMMANDS = {
    "preflight": "迁移前检查（只读）",
    "migrate": "迁移数据库（停写后复制至空库）",
    "verify": "校验迁移结果（完整主键和全部数据）",
    "inspect": "查看和比较表结构",
    "import-settings": "导入旧设置（预览后仅补缺失项）",
    "maintenance": "高级维护（清库或字段截断）",
}


class Parser(argparse.ArgumentParser):
    def error(self, message):
        # The argparse message can include a mistyped DSN verbatim.
        raise Blocked("参数无效，请使用 --help 查看命令与连接选项。")


def parser():
    root = Parser(
        description=__doc__,
        allow_abbrev=False,
        epilog="不带参数进入中文向导。推荐用 --source-env 和 --target-env 指定连接串所在的变量名。",
    )
    commands = root.add_subparsers(dest="command", required=True, title="操作")
    for command, caption in {**COMMANDS, "compare-schema": "比较两份结构或两个实时数据库"}.items():
        sub = commands.add_parser(command, help=caption, description=caption, allow_abbrev=False)
        for side, label in [("source", "源库"), ("target", "目标库")]:
            if command in ("import-settings", "maintenance") and side == "source":
                continue
            option = sub.add_mutually_exclusive_group()
            option.add_argument("--" + side + "-env", help=label + "连接串的环境变量名")
            option.add_argument("--" + side, help=label + "连接串（请勿在命令行填写密码）")
            sub.add_argument(
                "--" + side + "-schema", default="", help=label + " PostgreSQL schema，默认 public"
            )
        sub.add_argument("--json", action="store_true", help="标准输出只写 JSON")
        sub.add_argument("--auto-install-deps", action="store_true", help="显式允许安装缺少的驱动")
        if command != "import-settings":
            sub.add_argument("--sqlite-path", help="旧参数，SQLite 源文件路径")
            sub.add_argument("--mysql-url", help="旧参数，MySQL URL")
            sub.add_argument("--mysql-dsn", help="旧参数，Go MySQL DSN")
            add_mysql_arguments(sub)
        if command in {"migrate", "maintenance", "import-settings"}:
            sub.add_argument("--yes", action="store_true", help="跳过本次开始确认，仍执行所有安全检查")
        if command in {"preflight", "migrate", "verify"}:
            sub.add_argument(
                "--strip-billing-nul-padding",
                action="store_true",
                help="仅在迁往 PostgreSQL 时去除旧版账单题干的尾部 NUL 填充，保持源库只读。独立校验需带同一选项。",
            )
            sub.add_argument("--batch-size", type=int, default=500, help="每批 1～10000 行，默认 500")
        if command in {"preflight", "migrate"}:
            sub.add_argument(
                "--trigger-admin-env", help="可选，同一 MySQL/MariaDB 目标库的触发器安装账号连接串环境变量名"
            )
        if command == "migrate":
            sub.add_argument(
                "--keep-staging-on-error", action="store_true", help="失败时保留临时文件或 MySQL 临时表"
            )
        if command == "inspect":
            sub.add_argument("--dump-schema", help="MySQL/MariaDB 表结构 SQL 备份路径")
            sub.add_argument("--exact", action="store_true", help="逐表核对行数")
        if command == "compare-schema":
            sub.add_argument("--before", help="MySQL 结构转储文件")
            sub.add_argument("--after", help="MySQL 目标结构转储文件")
            sub.add_argument("--live", action="store_true", help="以目标库实际结构作为 after")
        if command == "import-settings":
            sub.add_argument("--config", help="旧 config.yaml 文件路径")
            sub.add_argument("--proxies", help="旧 trusted_proxies.txt 路径")
            sub.add_argument("--dry-run", action="store_true", help="只读预览，不写入")
        if command == "maintenance":
            sub.add_argument("action", choices=["clear", "fit-varchar"])
            sub.add_argument("--dry-run", action="store_true", help="预演维护操作（默认）")
            sub.add_argument("--confirm-database", help="确认写入的目标库名，必须与连接一致")
            sub.add_argument(
                "--backup-schema", default="mysql-schema-before-clear.sql", help="清库前的结构备份，不含数据"
            )
            sub.add_argument("--table", help="目标表")
            sub.add_argument("--column", help="目标列")
            sub.add_argument("--limit", type=int, help="字符上限")
            sub.add_argument("--export", help="截断前的敏感原文备份路径")
            sub.add_argument("--alter", action="store_true", help="同步修改字段长度")
    return root


def ask(prompt):
    print(prompt, file=sys.stderr, end="", flush=True)
    return input().strip()


def choose(items):
    for i, label in enumerate(items, 1):
        print(f"  {i}. {label}", file=sys.stderr)
    result = ask("请选择编号（0 取消）> ")
    if result == "0":
        raise KeyboardInterrupt
    if result not in [str(i) for i in range(1, len(items) + 1)]:
        raise Blocked("编号无效。")
    return list(items)[int(result) - 1]


def ask_connection(label):
    print(f"\n请选择{label}连接方式", file=sys.stderr)
    kind = choose(["SQLite", "MySQL / MariaDB", "PostgreSQL", "粘贴完整 SQL_DSN（隐藏输入）"])
    if kind == "SQLite":
        return Connection.parse("sqlite:" + ask("SQLite 文件路径> "))
    if kind.startswith("粘贴"):
        return Connection.parse(getpass.getpass("连接串> "))
    host = ask("主机名或 IP> ")
    port = ask("端口（回车使用默认值）> ")
    user = ask("用户名> ")
    database = ask("数据库名> ")
    if not all([host, user, database]):
        raise Blocked("主机、用户名和数据库名不能为空。")
    password = getpass.getpass("密码（输入不回显）> ")
    if kind == "PostgreSQL":
        from urllib.parse import quote

        host = f"[{host}]" if ":" in host and not host.startswith("[") else host
        mode = choose(["verify-full", "require", "disable"])
        schema = ask("schema（默认 public）> ")
        return Connection.parse(
            f"postgresql://{quote(user, safe='')}:{quote(password, safe='')}@{host}:"
            f"{int(port or '5432')}/{quote(database, safe='')}?sslmode={mode}",
            schema,
        )
    return Connection(
        "mysql", database, dict(user=user, password=password, host=host, port=int(port or "3306"))
    )


def wizard():
    print(
        "\nTiKuHelper 数据库迁移工具\n支持 SQLite、MySQL、MariaDB、PostgreSQL。先备份并停止写入。",
        file=sys.stderr,
    )
    captions = {caption: name for name, caption in COMMANDS.items()}
    command = captions[choose(captions)]
    if command == "inspect":
        command = "inspect" if choose(["查看单库", "比较两个库"]) == "查看单库" else "compare-schema"
    argv = [command]
    if command == "maintenance":
        action = choose(["清空目标库", "截断超长字段"])
        argv.append("clear" if action == "清空目标库" else "fit-varchar")
    args = parser().parse_args(argv)
    if command not in ("maintenance", "import-settings"):
        args.source = ask_connection("源库")
    if command != "inspect":
        args.target = ask_connection("目标库")
    if command == "import-settings":
        args.config = ask("旧 YAML 文件（回车跳过）> ")
        args.proxies = ask("代理名单文件（回车跳过）> ")
    if command == "maintenance":
        if args.action == "fit-varchar":
            args.table, args.column = ask("表名> "), ask("列名> ")
            args.limit = int(ask("字符上限> "))
            args.export = ask("原文备份路径> ")
        preview = maintain(args.target, args)
        print(json.dumps(preview, ensure_ascii=False, indent=2), file=sys.stderr)
        if ask("操作不可撤销。确认已完整备份后输入目标库名执行，回车仅预演> ") == args.target.database:
            args.yes, args.confirm_database = True, args.target.database
    return args


def resolve(args, side):
    value = getattr(args, side, None)
    if isinstance(value, Connection):
        return value
    key = getattr(args, side + "_env", "")
    schema = getattr(args, side + "_schema", "")
    if key:
        value = os.environ.get(key, "")
        if not value:
            raise Blocked(f"--{side}-env 指定的环境变量为空。")
    if value:
        return Connection.parse(value, schema)
    if side == "source" and args.sqlite_path:
        return Connection.parse("sqlite:" + args.sqlite_path)
    if side == "target" and args.command != "import-settings":
        if args.mysql_dsn or args.mysql_url:
            spec = Connection.parse(args.mysql_dsn or args.mysql_url)
            if spec.driver != "mysql":
                raise Blocked("MySQL 参数只能指定 MySQL/MariaDB。")
            if args.mysql_url and not spec.options["password"]:
                spec.options["password"] = os.environ.get("MYSQL_PASSWORD") or getpass.getpass("MySQL 密码> ")
            return spec
        if args.mysql_user and args.mysql_database and args.mysql_explicit:
            opts = require_target(args)
            return Connection("mysql", opts.pop("database"), opts)
    raise Blocked(f"请明确指定 --{side}-env，未选择任何默认数据库。")


def inspect_db(db, exact):
    tables = catalog(db)
    result = {"database": db.info(), "tables": {t: asdict(s) for t, s in tables.items()}}
    for table in result["tables"].values():
        for column in table["columns"].values():
            column["hasDefault"] = column.pop("default") is not None
    if exact:
        result["rows"] = {t: db.scalar(f"SELECT COUNT(*) FROM {db.quote(t)}") for t in tables}
    return result


def resolve_trigger_admin(args):
    key = getattr(args, "trigger_admin_env", None)
    if not key:
        return None
    value = os.environ.get(key, "")
    if not value:
        raise Blocked("--trigger-admin-env 指定的环境变量为空。")
    return Connection.parse(value)


def dispatch(args):
    action, install = args.command, args.auto_install_deps
    if hasattr(args, "batch_size") and not 1 <= args.batch_size <= 10000:
        raise Blocked("每批行数必须在 1 和 10000 之间。")
    if action == "inspect":
        side = "source" if args.source or args.source_env or args.sqlite_path else "target"
        with connect(resolve(args, side), install=install) as source:
            report = inspect_db(source, args.exact)
            if args.dump_schema:
                if source.spec.driver != "mysql":
                    raise Blocked("SQL 结构转储仅限 MySQL 与 MariaDB。")
                with closing(source.raw.cursor()) as cur:
                    dump_schema(cur, args.dump_schema)
            return report
    if action == "compare-schema" and args.before:
        before = parse_schema_dump(Path(args.before).read_text(encoding="utf8"))
        if args.after:
            after = Path(args.after).read_text(encoding="utf8")
        elif args.live:
            with connect(resolve(args, "target"), install=install) as db:
                if db.spec.driver != "mysql":
                    raise Blocked("实时 MySQL 结构对比需要 MySQL 或 MariaDB。")
                after = "\n".join(db.run("SHOW CREATE TABLE " + db.quote(t))[0][1] + ";" for t in catalog(db))
        else:
            raise Blocked("请指定 --after 或 --live。")
        changes = diff_schema_dumps(before, parse_schema_dump(after))
        return {"differences": [{"table": d["table"], "kind": d["kind"]} for d in changes]}
    target = resolve(args, "target")
    if action == "maintenance":
        return maintain(target, args)
    if action == "import-settings":
        entries = legacy.load_rows(args.config, args.proxies, install)
        preview = legacy.apply(target, entries, install=install)
        print(
            "旧设置预览（仅补缺失项，不导入 SQL_DSN、JWT、管理员密码和限流）",
            json.dumps(preview, ensure_ascii=False),
            file=sys.stderr,
        )
        if args.dry_run or not preview["add"] or (not args.yes and ask("输入 yes 导入，回车取消> ") != "yes"):
            return preview
        return legacy.apply(target, entries, write=True)
    source_spec = resolve(args, "source")
    trigger_admin = resolve_trigger_admin(args)
    with connect(source_spec, install=install) as source:
        if action == "compare-schema":
            with connect(target, install=install) as dest:
                a, b = catalog(source), catalog(dest)
                return {
                    "differences": [
                        name for name in sorted(a.keys() | b.keys()) if a.get(name) != b.get(name)
                    ]
                }
        plan = source_plan(source)
        if action == "verify":
            padding = padding_stats(target, args.strip_billing_nul_padding)
            with connect(target, install=install) as dest:
                if source.kind == dest.kind:
                    raise Blocked("校验应使用跨类型迁移的源库与目标库。")
                tables = compare(
                    source, dest, {t: t for t in plan.tables}, args.batch_size, plan=plan, padding=padding
                )
            result = {
                "result": "全量校验通过",
                "tables": tables,
                "compatibility": plan.report(),
                "billingNulPadding": padding or {"rows": 0, "characters": 0},
            }
            print_compatibility(result)
            return result
        preview = preflight(
            source, target, args.batch_size, install, trigger_admin, args.strip_billing_nul_padding, plan
        )
        print(
            f"源库 {preview['source']}\n目标库 {preview['target']}\n"
            f"共 {len(preview['tables'])} 张业务表、{preview['rows']} 行。{preview['rules']}",
            file=sys.stderr,
        )
        print_compatibility(preview)
        if action == "preflight":
            return {**preview, "result": "只读检查通过，未创建目标对象"}
        if args.yes:
            return publish(source, target, args, preview, plan, trigger_admin)

    # Close the preview transaction before waiting. The final writes made while
    # the operator stops the service must be included in BOTH copy and verify.
    if ask("请确认已停止源库写入。输入 yes 开始迁移，回车取消> ") != "yes":
        return {"result": "已取消，未创建目标对象"}
    with connect(source_spec, install=install) as source:
        plan = source_plan(source)
        final = preflight(
            source, target, args.batch_size, install, trigger_admin, args.strip_billing_nul_padding, plan
        )
        print(f"停写后已重新检查，共 {len(final['tables'])} 张业务表、{final['rows']} 行。", file=sys.stderr)
        print_compatibility(final)
        return publish(source, target, args, final, plan, trigger_admin)


def print_compatibility(report):
    for key, caption in [
        ("historicalTables", "保留历史表"),
        ("wideIds", "保留 BIGINT 主键"),
        ("defaultedColumns", "按新版默认值补列"),
        ("addedIndexes", "目标补建索引"),
    ]:
        names = report.get("compatibility", {}).get(key)
        if names:
            print(caption, "、".join(names), file=sys.stderr)
    padding = report.get("billingNulPadding")
    if padding and padding["rows"]:
        print(
            f"已核对 {padding['rows']} 行账单题干末尾的 {padding['characters']} 个 NUL，仅目标副本去除填充。",
            file=sys.stderr,
        )


def publish(source, target, args, preview, plan, trigger_admin=None):
    tables = migrate(
        source,
        target,
        args.batch_size,
        args.keep_staging_on_error,
        trigger_admin,
        args.strip_billing_nul_padding,
        plan,
    )
    return {
        "result": "迁移及发布后全量核对通过。请另行更新 SQL_DSN 后重建容器，上传文件、证书和诊断卷另行备份。",
        "tables": tables,
        "target": preview["target"],
        "compatibility": preview.get("compatibility", {}),
        "billingNulPadding": preview.get("billingNulPadding", {"rows": 0, "characters": 0}),
    }


def main(argv=None):
    argv = sys.argv[1:] if argv is None else argv
    as_json = "--json" in argv
    try:
        if argv and argv[0].startswith("--") and "--sqlite-path" in argv:
            argv = ["migrate", *argv]
        args = parser().parse_args(argv) if argv else wizard()
        args.mysql_explicit = any(arg.startswith("--mysql-") for arg in argv)
        result = dispatch(args)
        code = 1 if result.get("differences") else 0
    except KeyboardInterrupt:
        code, result = 130, {"error": "操作已中断，请核对暂存对象及发布状态。"}
    except EOFError:
        code, result = 2, {"error": "未收到交互输入，未执行未确认的操作。"}
    except (Difference, Blocked) as exc:
        code, result = (1 if isinstance(exc, Difference) else 2), {"error": str(exc)}
    except SystemExit as exc:
        if exc.code == 0:
            return 0
        code, result = 2, {"error": "参数无效，请查看 --help。"}
    except Exception as exc:
        code, result = 2, {"error": f"无法完成检查，请核对文件、驱动和数据库权限。({type(exc).__name__})"}
    if as_json:
        print(json.dumps(result, ensure_ascii=False, default=str))
    elif "error" in result:
        print(result["error"], file=sys.stderr)
    elif "result" in result:
        print(result["result"])
    else:
        print(json.dumps(result, ensure_ascii=False, indent=2, default=str))
    return code
