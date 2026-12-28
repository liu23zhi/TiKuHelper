"""12 个真实迁移方向。只访问测试专用的本机临时数据库，不读取服务 SQL_DSN。"""

from __future__ import annotations

import datetime as dt
import hashlib
import itertools
import json
import os
import secrets
import subprocess
import sys
import tempfile
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from unittest.mock import patch

TOOLS = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(TOOLS))
from migration import cli as entrypoint
from migration.adapters import Blocked, Connection, connect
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


WORK_TIME = dt.datetime(2026, 3, 16, 1, 2, 3, 123000, tzinfo=dt.timezone.utc)
LOCAL_ZONE = dt.timezone(dt.timedelta(hours=8))


def fixture_time(db, instant):
    # PostgreSQL's test session uses UTC, MySQL and naive SQLite use UTC+8.
    zone = dt.timezone.utc if db.kind == "postgres" else LOCAL_ZONE
    return instant.astimezone(zone).replace(tzinfo=None).isoformat(sep=" ", timespec="milliseconds")


def read_time(value):
    if isinstance(value, str):
        value = dt.datetime.fromisoformat(value)
    if value is None or value.tzinfo:
        return value
    return value.replace(tzinfo=LOCAL_ZONE)


def seed_legacy_work(dsn):
    # Reproduce the old composite-key table before the server adds retry
    # metadata. Only the isolated server fixture may upgrade this source.
    spec = Connection.parse(dsn)
    if spec.driver == "sqlite":
        Path(spec.database).touch(exist_ok=False)
    with connect(spec, readonly=False) as db:
        stamp = {"sqlite": "datetime", "postgres": "timestamptz"}.get(db.kind, "datetime(3)")
        session_type = "integer" if db.kind == "sqlite" else "bigint"
        db.run(
            "CREATE TABLE script_escrow_work (script_id integer, request_id varchar(64),"
            f"session_id {session_type} NOT NULL, created_at {stamp}, done_at {stamp},"
            "PRIMARY KEY (script_id,request_id))"
        )
        db.run("CREATE INDEX idx_script_escrow_pending ON script_escrow_work(script_id,done_at)")
        started = fixture_time(db, WORK_TIME)
        db.run(
            "INSERT INTO script_escrow_work(script_id,request_id,session_id,created_at,done_at) VALUES "
            f"(17,'old-open',29,{db.param},NULL),"
            f"(17,'old-closed',29,{db.param},{db.param})",
            (started, started, fixture_time(db, WORK_TIME + dt.timedelta(seconds=1))),
        )
        db.finish(commit=True)


def retry_batch():
    # v1 stores the SHA-256 of the raw UTF-8 JSON. Cross 64 KiB to catch a
    # longtext downgrade and include ordered Unicode snapshots.
    batch = {
        "ScriptID": 17,
        "RequestID": "retry",
        "SessionID": 29,
        "UserID": 1,
        "AccessTokenID": 1,
        "MultiplierMicros": 1000000,
        "Lines": [
            {"Provider": "local", "Amount": 0.123456, "Snapshot": f"测试🥭 sensitive-fixture {n}"}
            for n in range(1024)
        ],
    }
    body = json.dumps(batch, ensure_ascii=False, separators=(",", ":"))
    return "v1:" + hashlib.sha256(body.encode()).hexdigest() + ":" + body


def check_escrow_work(db):
    old = db.run(
        "SELECT request_id,session_id,state,retry_count,retry_payload,next_attempt_at,created_at,done_at "
        "FROM script_escrow_work WHERE script_id=17 AND request_id LIKE 'old-%' ORDER BY request_id"
    )
    if [(*row[:6], read_time(row[6]), read_time(row[7])) for row in old] != [
        ("old-closed", 29, "", 0, None, None, WORK_TIME, WORK_TIME + dt.timedelta(seconds=1)),
        ("old-open", 29, "", 0, None, None, WORK_TIME, None),
    ]:
        raise AssertionError(f"{db.kind} 升级或迁移丢失了旧托管任务或结算状态")
    rows = db.run(
        "SELECT session_id,state,retry_count,retry_payload,next_attempt_at,done_at "
        "FROM script_escrow_work WHERE script_id=17 AND request_id='retry'"
    )
    if len(rows) != 1 or rows[0][:4] != (29, "retry", 3, retry_batch()) or rows[0][5] is not None:
        raise AssertionError(f"{db.kind} 托管重试批次或状态改变")
    if read_time(rows[0][4]) != WORK_TIME:
        raise AssertionError(f"{db.kind} 重试时间改变")


def check_script_renewal(db):
    current = db.scalar("SELECT id FROM user_scripts WHERE short_entry_disabled AND name='续用脚本'")
    rows = db.run(
        "SELECT script_id,archived_script_id,archived_script_name,run_consumed_at "
        "FROM script_activation_entitlements WHERE user_id=1 ORDER BY id"
    )
    if not current or len(rows) != 2 or rows[0][:3] != (None, current, "原脚本") or read_time(rows[0][3]) != WORK_TIME:
        raise AssertionError(f"{db.kind} 已用激活码归档或短命令撤销标记丢失")
    if rows[1] != (current, None, "", None):
        raise AssertionError(f"{db.kind} 当前激活资格发生变化")


def seed(dsn):
    with connect(Connection.parse(dsn), readonly=False) as db:
        validate(db)
        db.run(
            "INSERT INTO script_escrow_work(script_id,request_id,session_id,state,retry_count,"
            f"retry_payload,next_attempt_at) VALUES (17,'retry',29,'retry',3,{db.param},{db.param})",
            (retry_batch(), fixture_time(db, WORK_TIME)),
        )
        check_escrow_work(db)
        # Force a difference between MAX(id) and the actual allocation boundary.
        db.run("INSERT INTO users(username,password) VALUES('deleted_user','test-only')")
        if db.scalar("SELECT id FROM users WHERE username='deleted_user'") != 2:
            raise AssertionError("首次注册自增值应为 2")
        db.run("DELETE FROM users WHERE username='deleted_user'")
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
        long_browser_id = "browser-" + ("a1b2c3d4" * 12)  # 104 chars (>64, <=128)
        run_stamp = fixture_time(db, WORK_TIME)
        db.run(
            "INSERT INTO user_scripts(user_id,version_id,name,instruction,parameters,enabled,billing_mode,"
            "billing_enabled,use_tiku_price,short_code,access_token_id,access_key,short_entry_disabled) "
            "VALUES (1,1,'续用脚本','','{}',true,'activation_code',false,false,'0000000000000001',1,'fixture',true)"
        )
        script_id = db.scalar("SELECT id FROM user_scripts WHERE name='续用脚本'")
        db.run(
            "INSERT INTO script_activation_entitlements(user_id,purchase_key_hash,purchase_nonce,code_hash,"
            "purchase_price,script_id,archived_script_id,archived_script_name,run_consumed_at,activation_ticket_id,run_session_id) "
            f"VALUES (1,'old','first','spent',1,NULL,{db.param},'原脚本',{db.param},1,1),"
            f"(1,'new','second','current',1,{db.param},NULL,'',NULL,NULL,NULL)",
            (script_id, run_stamp, script_id),
        )
        check_script_renewal(db)
        db.run(
            "INSERT INTO client_run_logs(user_id,mode,launch_id,device_key,browser_id,version,text,"
            "content_hash,byte_count,line_count,truncated,started_at,received_at,updated_at) "
            f"VALUES(1,'native_browser','launch-matrix-1','dev-key-1',{db.param},'1.0.0','run log line',"
            f"'{hashlib.sha256(b'run log line').hexdigest()}',12,1,false,{db.param},{db.param},{db.param})",
            (long_browser_id, run_stamp, run_stamp, run_stamp),
        )
        db.run(
            "INSERT INTO script_exchange_tokens(script_id,version_id,purpose,launch_address,"
            "end_origin_hash,authorization_kind,authorization_generation,hta_http,token_hash,expires_at,created_at) "
            "VALUES(17,1,'exchange','http://127.0.0.1:8060/matrix','',"
            f"'full',1,true,'{hashlib.sha256(b'hta-token-1').hexdigest()}',{db.param},{db.param})",
            (run_stamp, run_stamp),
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


def interactive_handoff(source, target, work):
    # Use a separate target. The source is this test's SQLite WAL fixture.
    # Commit an update between the preview and the stop confirmation.
    def stop_writes(prompt):
        if "停止源库写入" not in prompt:
            raise AssertionError("未进入停写确认")
        with connect(Connection.parse(source), readonly=False) as writer:
            if writer.scalar("PRAGMA journal_mode").lower() != "wal":
                raise AssertionError("停写测试需使用 WAL 数据库")
            writer.run("UPDATE users SET nickname='已停写' WHERE id=1")
            writer.finish(commit=True)
        return "yes"

    with patch.dict(os.environ, SOURCE=source, TARGET=target), patch.object(entrypoint, "ask", stop_writes):
        args = entrypoint.parser().parse_args(["migrate", "--source-env", "SOURCE", "--target-env", "TARGET"])
        report = entrypoint.dispatch(args)
    with connect(Connection.parse(target)) as db:
        if db.scalar("SELECT nickname FROM users WHERE id=1") != "已停写":
            raise AssertionError("确认停写前的最后更新丢失")
    cli(work, "verify", source, target, "--source-env", "SOURCE", "--target-env", "TARGET")
    print(f"交互预览后提交更新、确认停写、独立复验 {len(report['tables'])} 表通过", flush=True)


def check_modified_triggers(sources):
    # Mutate only the matrix's disposable source databases after all copies.
    for kind, dsn in sources.items():
        with connect(Connection.parse(dsn), readonly=False) as db:
            if kind == "postgres":
                db.run("""CREATE OR REPLACE FUNCTION tiku_es_capture() RETURNS trigger LANGUAGE plpgsql AS $$
                    BEGIN
                    INSERT INTO tiku_index_changes(kind,row_id) VALUES(TG_ARGV[0], NEW.id);
                    UPDATE users SET nickname='modified' WHERE id=1;
                    RETURN NULL; END; $$""")
            else:
                db.run("DROP TRIGGER tiku_es_tiku_insert")
                db.run("""CREATE TRIGGER tiku_es_tiku_insert AFTER INSERT ON tiku FOR EACH ROW BEGIN
                    INSERT INTO tiku_index_changes(kind,row_id) VALUES ('tiku', NEW.id);
                    UPDATE users SET nickname='modified' WHERE id=1; END""")
            try:
                validate(db)
            except Blocked as exc:
                if "触发器" not in str(exc):
                    raise
            else:
                raise AssertionError(f"{kind} 未拒绝同名自定义触发器或函数")
    print("四种数据库均拒绝同名且带额外写入的触发器或函数", flush=True)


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
 - name: 样例接口 表单请求
   enable: false
   url: https://cx.icodef.com/wyn-nb?v=4
   method: POST
   headers: [{key: Authorization, value: sensitive-fixture}]
   body: 'question=${question}'
   answer: data
""",
        encoding="utf8",
    )
    sources = {}
    for kind in KINDS:
        sources[kind] = fresh(kind, work)
        seed_legacy_work(sources[kind])
        invoke(binary, work, sources[kind])
        seed(sources[kind])

    # ALTER TABLE appends columns in a different order from a new installation.
    pristine = fresh("sqlite", work)
    invoke(binary, work, pristine)
    subprocess.run(
        [
            sys.executable,
            str(TOOLS / "migration" / "schema" / "generate.py"),
            Connection.parse(pristine).database,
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

    interactive_handoff(sources["sqlite"], fresh("postgres", work), work)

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
            check_escrow_work(db)
            if db.scalar(
                f"SELECT COUNT(*) FROM system_settings WHERE {db.quote('key')}='tiku_index_namespace_v1'"
            ):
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

        if src == "sqlite" and tgt == "postgres":
            with connect(Connection.parse(target), readonly=False) as db:
                db.run(
                    "UPDATE script_escrow_work SET retry_payload=%s WHERE request_id='retry'",
                    (retry_batch().replace("sensitive-fixture", "sensitive-fixturE", 1),),
                )
                db.finish(commit=True)
            changed = cli(work, "verify", source, target, *options, expect=1)
            if "script_escrow_work" not in changed.get("error", ""):
                raise AssertionError("未发现同长度托管重试批次被篡改")
            with connect(Connection.parse(target), readonly=False) as db:
                db.run(
                    "UPDATE script_escrow_work SET retry_payload=%s WHERE request_id='retry'", (retry_batch(),)
                )
                db.finish(commit=True)

        def key_state(dsn):
            with connect(Connection.parse(dsn)) as db:
                check_escrow_work(db)
                check_script_renewal(db)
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
        with connect(Connection.parse(target), readonly=False) as db:
            db.run("INSERT INTO users(username,password) VALUES('after_restart','test-only')")
            if db.scalar("SELECT id FROM users WHERE username='after_restart'") != 3:
                raise AssertionError("重启后复用了已经删除的用户 ID")
            db.finish(commit=True)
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
            templates = db.run(
                "SELECT custom_template FROM search_account_configs "
                "WHERE NOT direct_enabled AND NOT ai_call_enabled AND provider_label='样例接口 表单请求'"
            )
            if len(templates) != 1 or json.loads(templates[0][0])["headers"] != [
                {"key": "Authorization", "value": "sensitive-fixture"}
            ]:
                raise AssertionError("修改过的出厂模板或自定义凭据未被保留")
        print(
            f"{src} → {tgt}，{len(report['tables'])} 表全量复制、校验、拒绝重复迁移、双重启写入和配置导入通过",
            flush=True,
        )
        return pair

    with ThreadPoolExecutor(max_workers=3) as workers:
        outcomes = set(workers.map(exercise, itertools.permutations(KINDS, 2)))
        if len(outcomes) != 12:
            raise AssertionError("迁移方向覆盖不足。")
    check_modified_triggers(sources)
    print("四库旧托管任务升级、12 个方向重试批次校验和双重启通过", flush=True)


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="迁移测试 ") as tmp:
        directory = Path(tmp)
        binary = directory / "fixture"
        subprocess.run(
            ["go", "build", "-o", binary, "./tools/migration/tests/fixture"], check=True, cwd=TOOLS.parent
        )
        run(binary, directory)
