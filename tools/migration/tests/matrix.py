"""12 个真实迁移方向。只访问测试专用的本机临时数据库，不读取服务 SQL_DSN。"""

from __future__ import annotations

import itertools
import json
import os
import secrets
import subprocess
import sys
import tempfile
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

TOOLS = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(TOOLS))
from migration.adapters import Connection, connect
from migration.schema import validate

KINDS = ("sqlite", "mysql", "mariadb", "postgres")


def invoke(binary, cwd, dsn, *, insert=False):
    env = {
        "SQL_DSN": dsn,
        "TIKU_MIGRATION_FIXTURE": "synthetic-loopback-only",
        "PATH": os.environ["PATH"],
        "TIKU_MIGRATION_INSERT": str(int(insert)),
        "TZ": "Asia/Shanghai",
    }
    out = subprocess.run([binary], cwd=cwd, env=env, capture_output=True, timeout=240)
    if out.returncode or b"migration fixture ready" not in out.stdout:
        raise AssertionError("服务初始化、重启或写入失败，已隐藏含敏感信息的服务日志。")


def cli(cwd, command, source, target, *args, expect=0):
    result = subprocess.run(
        [sys.executable, str(TOOLS / "数据库迁移工具.py"), command, *args, "--json"],
        cwd=cwd,
        text=True,
        capture_output=True,
        timeout=240,
        env={**os.environ, "SOURCE": source, "TARGET": target},
    )
    if "sensitive-fixture" in result.stdout + result.stderr:
        raise AssertionError(command + " 泄露了数据库内容")
    if result.returncode != expect:
        raise AssertionError(f"{command} exit {result.returncode}, 预期 {expect}，{result.stdout[-500:]}")
    return json.loads(result.stdout)


def fresh(kind, work):
    name = "tiku_migration_" + secrets.token_hex(6)
    if kind == "sqlite":
        return "sqlite:" + str(work / (name + ".db"))
    root = os.environ["MATRIX_" + kind.upper() + "_DSN"]
    spec = Connection.parse(root)
    if spec.options.get("host") != "127.0.0.1" or spec.database != "tiku_ci" or root.count("/tiku_ci") != 1:
        raise RuntimeError("只允许连接到专用的回环临时实例。")
    with connect(spec, readonly=False) as db:
        if db.kind != kind:
            raise AssertionError("实际数据库与计划数据库类型不一致")
        db.finish()
        db.run(
            f"CREATE DATABASE {name}"
            + ("" if kind == "postgres" else " CHARACTER SET utf8mb4 COLLATE utf8mb4_bin")
        )
    return root.replace("/tiku_ci", "/" + name)


def seed(dsn):
    with connect(Connection.parse(dsn), readonly=False) as db:
        validate(db)
        db.run("UPDATE users SET balance=-1.250001,gift_balance=2.1,nickname='测试🥭' WHERE id=1")
        db.run(
            "INSERT INTO access_tokens(user_id,name,token_hash,token_prefix,total_quota_limit) "
            "VALUES (1,'测试','hash','token',123.123456),(1,'空','null','null',NULL)"
        )
        db.run(
            "INSERT INTO billing_records(user_id, type, amount, balance_after,request_id) "
            "VALUES(1,'normal_search',0.12345678,-1.250001,'request_i')"
        )
        db.run(
            "INSERT INTO agreement_web_consents(release_id,subject,user_id,content_hash,accepted_at) "
            "VALUES(17,'a',1,'c','2026-03-16 01:02:03.123'),(17,'b',1,'c','2026-03-16 01:02:03.123')"
        )
        db.run(
            "INSERT INTO tiku(question,type,options,answer,hash,course_name,source_name) "
            "VALUES('测试📚',1,'[]','[]','hash','课程',''),('已删除题',1,'[]','[]','hash2','课程',NULL)"
        )
        db.run("DELETE FROM tiku WHERE hash='hash2'")
        if db.scalar("SELECT count(*) FROM tiku_index_changes WHERE kind='tiku'") != 3:
            raise AssertionError("增量队列应记录插入和删除")
        db.run(
            f"INSERT INTO system_settings({db.quote('key')},value) VALUES "
            "('tiku_index_namespace_v1','local-only'),('migration_secret','sensitive-fixture')"
        )
        db.finish(commit=True)


def run(binary, work):
    settings = work / "旧设置.yaml"
    settings.write_text(
        """siteHosts: [tiku.example.test]
recordEmptyAnswer: true
jwtSecret: sensitive-fixture
api:
 - name: 示例
   url: http://192.168.1.3/api
   enable: true
   method: GET
   answer: data
""",
        encoding="utf8",
    )
    sources = {}
    for kind in KINDS:
        sources[kind] = fresh(kind, work)
        invoke(binary, work, sources[kind])
        seed(sources[kind])

    subprocess.run(
        [
            sys.executable,
            str(TOOLS / "migration" / "schema" / "generate.py"),
            Connection.parse(sources["sqlite"]).database,
            "--check",
            "--mysql-env",
            "MYSQL_FIXTURE",
            "--postgres-env",
            "POSTGRES_FIXTURE",
        ],
        env={**os.environ, "MYSQL_FIXTURE": sources["mysql"], "POSTGRES_FIXTURE": sources["postgres"]},
        cwd=work,
        check=True,
    )

    def exercise(pair):
        src, tgt = pair
        source = sources[src]
        target = fresh(tgt, work)
        options = ("--source-env", "SOURCE", "--target-env", "TARGET", "--batch-size", "7")
        cli(work, "preflight", source, target, *options)
        if tgt == "sqlite" and Path(target.removeprefix("sqlite:")).exists():
            raise AssertionError("只读检查创建了目标文件")
        cli(work, "migrate", source, target, *options, "--yes")
        report = cli(work, "verify", source, target, *options)
        duplicate = cli(work, "migrate", source, target, *options, "--yes", expect=2)
        if not any(w in duplicate["error"] for w in ["不是空库", "已存在"]):
            raise AssertionError("目标非空应被拒绝。")
        with connect(Connection.parse(target)) as db:
            if db.scalar(f"SELECT COUNT(*) FROM system_settings WHERE {db.quote('key')}='tiku_index_namespace_v1'"):
                raise AssertionError("不能复制旧 ES 实例状态")
        with connect(Connection.parse(target), readonly=False) as db:
            db.run("UPDATE users SET balance = balance + 1 WHERE id = 1")
            db.finish(commit=True)
        bad = cli(work, "verify", source, target, *options, expect=1)
        if "users" not in bad.get("error", ""):
            raise AssertionError("同样行数下未发现余额变化。")
        with connect(Connection.parse(target), readonly=False) as db:
            db.run("UPDATE users SET balance = -1.250001 WHERE id = 1")
            db.finish(commit=True)
        def key_state(dsn):
            with connect(Connection.parse(dsn)) as db:
                keys = db.run(
                    f"SELECT value FROM system_settings WHERE {db.quote('key')} IN "
                    "('jwt_secret','activation_signing_key','web_browser_key','registration_browser_key') "
                    f"ORDER BY {db.quote('key')}"
                )
                return tuple(row[0] for row in keys)

        expected_keys = key_state(source)
        if len(expected_keys) != 4:
            raise AssertionError("缺少签名密钥")
        for i in range(2):
            invoke(binary, work, target, insert=i == 1)
            if expected_keys != key_state(target):
                raise AssertionError("同版本迁移或重启更改了密钥")
        imp = ("--target-env", "TARGET", "--config", str(settings))
        dry = cli(work, "import-settings", source, target, *imp, "--dry-run")
        added = cli(work, "import-settings", source, target, *imp, "--yes")
        again = cli(work, "import-settings", source, target, *imp, "--yes")
        if not added["applied"] or dry["add"] != added["add"] or again["add"]:
            raise AssertionError("旧配置预览、写入和重跑结果不匹配")
        with connect(Connection.parse(target)) as db:
            if (
                db.scalar(
                    "SELECT COUNT(*) FROM search_account_configs WHERE NOT direct_enabled AND provider_label='示例'"
                )
                != 1
            ):
                raise AssertionError("未确认内网渠道必须导入且保持关闭")
        print(
            f"{src} → {tgt}，{len(report['tables'])} 表全量复制、校验、拒绝重复迁移、双重启写入和配置导入通过",
            flush=True,
        )
        return pair

    with ThreadPoolExecutor(max_workers=3) as workers:
        outcomes = set(workers.map(exercise, itertools.permutations(KINDS, 2)))
        if len(outcomes) != 12:
            raise AssertionError("迁移方向覆盖不足。")


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="迁移测试 ") as tmp:
        directory = Path(tmp)
        binary = directory / "fixture"
        subprocess.run(
            ["go", "build", "-o", binary, "./tools/migration/tests/fixture"], check=True, cwd=TOOLS.parent
        )
        run(binary, directory)
