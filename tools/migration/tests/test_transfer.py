"""单元和独立文件验证。服务数据库方向在 matrix.py 用真实驱动验证。"""

import datetime as dt
import json
import sqlite3
import sys
import tempfile
import unittest
from contextlib import closing, nullcontext, redirect_stderr
from decimal import Decimal
from io import StringIO
from pathlib import Path
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[2]))

from migration import cli, legacy
from migration.adapters import Blocked, Connection, Database, Difference, connect
from migration.adapters.catalog import (
    OUTBOX_TABLE,
    OUTBOX_TRIGGERS,
    Column,
    catalog,
    mysql_grants,
    mysql_has_privileges,
    sqlite_destination,
)
from migration.outbox import check_target_permissions, create_queue, install_outbox, target_trigger_admin
from migration.schema import MANIFEST, manifest, source_plan, storage_type, validate
from migration.transfer import analyze_postgres_tables, check_table, compare, convert, migrate, next_id, preflight, rows


class TransferTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.dir = Path(temp.name)
        self.source = self.database("source.db")
        self.target = self.database("target.db")

    def database(self, name):
        path = self.dir / name
        with closing(sqlite3.connect(path)) as db:
            db.executescript("BEGIN;" + MANIFEST.read_text(encoding="utf8") + "COMMIT;")
        return Connection("sqlite", str(path))

    def test_dsn_dialects_and_no_password_display(self):
        for raw, kind in [
            ("sqlite:data/tiku.db", "sqlite"),
            ("file:data/tiku.db?mode=ro", "sqlite"),
            ("user:password@tcp([::1]:3306)/tiku?parseTime=true&charset=utf8mb4", "mysql"),
            ("user:password@unix(/tmp/sock)/tiku", "mysql"),
            ("postgresql://user:password@localhost/tiku?search_path=business", "postgres"),
            ("postgres://user:password@localhost/tiku?sslmode=verify-full", "postgres"),
        ]:
            with self.subTest(raw=kind):
                cfg = Connection.parse(raw)
                self.assertEqual(cfg.driver, kind)
                self.assertNotIn("password", repr(cfg) + cfg.location())
        for bad in [
            "sqlite:",
            "sqlite::memory:",
            "sqlite://unexpected",
            "file:x?mode=memory",
            "user:password@tcp(a:3)/db?tls=skip-verify",
            "postgres://u:p@localhost/db?search_path=a,b",
            "",
        ]:
            with self.assertRaises(Blocked):
                Connection.parse(bad)

    def test_private_old_settings_only_fill_missing_once(self):
        config = self.dir / "legacy.yaml"
        config.write_text(
            """siteHosts: [Example.Org, example.org, "::1"]
recordEmptyAnswer: true
jwtSecret: private-marker
mysql: private-marker
api:
 - name: 样例接口 表单请求
   enable: false
   url: https://cx.icodef.com/wyn-nb?v=4
   method: POST
   headers: [{key: Content-Type, value: application/x-www-form-urlencoded}]
   body: 'question=${question}'
   answer: data
 - {name: 内网, enable: true, url: 'http://192.168.8.2/q', answer: result.answers.0}
 - {name: 联网, enable: true, url: 'https://qa.example.org/search', answer: data}
""",
            encoding="utf8",
        )
        proxy = self.dir / "proxies.txt"
        proxy.write_text("# 说明\n127.0.0.1,::1\n192.168.1.0-192.168.1.3", encoding="utf8")
        entries = legacy.load_rows(config, proxy)
        with connect(self.target, readonly=False) as db:
            db.run("INSERT INTO system_settings(key,value) VALUES('record_empty_answer','false')")
            db.finish(True)
        before = Path(self.target.database).read_bytes()
        preview = legacy.apply(self.target, entries)
        self.assertEqual(before, Path(self.target.database).read_bytes())
        self.assertEqual(len(preview["add"]), 4)
        self.assertNotIn("private-marker", json.dumps(preview))
        legacy.apply(self.target, entries, write=True)
        self.assertEqual(legacy.apply(self.target, entries, write=True)["add"], [])
        with connect(self.target) as db:
            result = dict(db.run("SELECT key,value FROM system_settings"))
            self.assertEqual(json.loads(result["site_hosts"]), ["example.org", "::1"])
            self.assertEqual(json.loads(result["trusted_proxies"]), ["127.0.0.1", "::1", "192.168.1.0/30"])
            self.assertEqual(result["record_empty_answer"], "false")
            self.assertEqual(len(result), 3)
            self.assertEqual(
                dict(db.run("SELECT provider_label,direct_enabled FROM search_account_configs")),
                {"内网": 0, "联网": 1},
            )
            self.assertEqual(db.scalar("SELECT count(*) FROM search_account_configs WHERE ai_call_enabled"), 0)

    def test_only_unchanged_disabled_examples_are_skipped(self):
        config = self.dir / "edited.yaml"
        for sample in legacy.SAMPLES:
            self.assertIsNone(legacy.channel(sample))
            for change in [
                {"headers": [{"key": "Authorization", "value": "private-marker"}]},
                {"body": "text=${question}"},
                {"answer": "answer.0"},
                {"method": "GET"},
                {"enable": True},
            ]:
                with self.subTest(sample=sample["name"], field=list(change)):
                    changed = legacy.channel({**sample, **change})
                    self.assertIsNotNone(changed)
                    self.assertEqual(changed["direct_enabled"], change.get("enable", False))
        edited = [
            {**sample, "headers": [{"key": "Authorization", "value": "private-marker"}]}
            for sample in legacy.SAMPLES
        ]
        config.write_text(json.dumps({"api": edited}), encoding="utf8")
        entries = legacy.load_rows(config)
        report = legacy.apply(self.target, entries, write=True)
        self.assertEqual(report["disabledChannels"], 2)
        self.assertNotIn("private-marker", json.dumps(report))
        self.assertFalse(legacy.apply(self.target, entries, write=True)["add"])
        with connect(self.target) as db:
            saved = db.run(
                "SELECT custom_template, direct_enabled, ai_call_enabled FROM search_account_configs"
            )
            self.assertEqual(len(saved), 2)
            for template, direct, ai in saved:
                self.assertEqual(json.loads(template)["headers"], edited[0]["headers"])
                self.assertFalse(direct or ai)

    def test_interactive_confirmation_rechecks_source_before_copy(self):
        # Keep the real SQLite snapshot lifecycle; stub only the other engine.
        options = cli.parser().parse_args(
            [
                "migrate",
                "--source",
                "sqlite:" + self.source.database,
                "--target",
                "postgresql://localhost/unused",
            ]
        )
        with closing(sqlite3.connect(self.source.database)) as db:
            db.execute("PRAGMA journal_mode=WAL")
            db.execute("INSERT INTO system_settings(key,value) VALUES('handoff','before')")
            db.commit()
        snapshots = []

        def preflight_read(source, *_):
            checked = validate(source)
            snapshots.append(source.scalar("SELECT value FROM system_settings WHERE key='handoff'"))
            return {"source": "sqlite", "target": "fixture", "tables": checked, "rows": 1, "rules": ""}

        def stop_writes(_):
            with connect(self.source, readonly=False) as db:
                db.run("UPDATE system_settings SET value='after' WHERE key='handoff'")
                db.finish(commit=True)
            return "yes"

        def copy(source, *_):
            self.assertEqual(source.scalar("SELECT value FROM system_settings WHERE key='handoff'"), "after")
            return {}

        with (
            patch.object(cli, "preflight", preflight_read),
            patch.object(cli, "ask", stop_writes),
            patch.object(cli, "migrate", copy),
            redirect_stderr(StringIO()),
        ):
            cli.dispatch(options)
        self.assertEqual(snapshots, ["before", "after"])

    def test_interactive_recheck_blocks_unexpected_schema(self):
        options = cli.parser().parse_args(
            [
                "migrate",
                "--source",
                "sqlite:" + self.source.database,
                "--target",
                "postgresql://localhost/unused",
            ]
        )
        preview = {"source": "sqlite", "target": "fixture", "tables": {}, "rows": 0, "rules": ""}
        with (
            patch.object(cli, "preflight", side_effect=[preview, Blocked("结构变化")]),
            patch.object(cli, "ask", return_value="yes"),
            patch.object(cli, "migrate") as copy,
            redirect_stderr(StringIO()),
            self.assertRaisesRegex(Blocked, "结构变化"),
        ):
            cli.dispatch(options)
        copy.assert_not_called()

    def test_invalid_old_settings_rejected(self):
        for raw in ("0.0.0.0/0", "garbage", "127.0.0.1, bad", "0.0.0.0/1,128.0.0.0/1"):
            with self.assertRaises(Blocked):
                legacy.proxies(raw)
        for raw in ("*.example.org", "https://host", "user@host", "host/path"):
            with self.assertRaises(Blocked):
                legacy.sites([raw])

    def test_reject_lossy_amount_before_writing(self):
        quota = manifest()["access_tokens"].columns["total_quota_limit"]
        for bad in ("-1", "NaN", "1.1234567", "1000000000000", "999999999999.999999"):
            with self.assertRaisesRegex(Blocked, "不能无损迁移"):
                convert("access_tokens", quota, bad, self.source, self.target)
        self.assertIsNone(convert("access_tokens", quota, None, self.source, self.target))
        self.assertEqual(
            convert(
                "users", manifest()["users"].columns["balance"], Decimal("-1.250001"), self.source, self.target
            ),
            "-1.250001",
        )

    def test_time_offset_and_wall_clock(self):
        col = Column("created_at", "datetime", True, None)
        pg = Connection("postgres", "test")
        self.assertEqual(
            convert("users", col, "2026-12-03 01:02:03.123456789+08:00", self.source, pg),
            dt.datetime(2026, 12, 2, 17, 2, 3, 123456, tzinfo=dt.timezone.utc),
        )
        self.assertEqual(
            convert("users", col, "2026-12-03 01:02:03", self.source, pg),
            dt.datetime(2026, 12, 2, 17, 2, 3, tzinfo=dt.timezone.utc),
        )

    def test_explicit_readonly_never_writes(self):
        spec = Connection.parse(Path(self.source.database).as_uri() + "?mode=ro")
        with self.assertRaises(Blocked), connect(spec, readonly=False):
            self.fail("opened for writing")
        with self.assertRaises(Blocked):
            sqlite_destination(Connection.parse((self.dir / "new.db").as_uri() + "?mode=rw"))

    def test_nonempty_same_file_and_sidecar(self):
        with connect(self.source) as db:
            with self.assertRaisesRegex(Blocked, "同一"):
                preflight(db, self.source, 500)
        with self.assertRaises(Blocked):
            sqlite_destination(self.target)
        new = self.dir / "new.db"
        Path(str(new) + "-wal").touch()
        with self.assertRaises(Blocked):
            sqlite_destination(Connection("sqlite", str(new)))

    def test_full_keys_and_unchanged_record_counts(self):
        for spec in [self.source, self.target]:
            with connect(spec, readonly=False) as db:
                db.run(
                    "INSERT INTO extension_switch_hours(device_key,hour,last_day) VALUES ('k',1,1),('k',2,2)"
                )
                db.finish(True)
        with connect(self.source) as src, connect(self.target, readonly=False) as dest:
            table = "extension_switch_hours"
            check_table(src, dest, table, table, 1, manifest()[table])
            dest.run("UPDATE extension_switch_hours SET hour=3 WHERE hour=2")
            with self.assertRaises(Difference):
                check_table(src, dest, table, table, 1, manifest()[table])

    def test_sensitive_cache_index_keeps_the_shipped_order(self):
        with connect(self.source, readonly=False) as db:
            indexes = validate(db)["sensitive_word_cache"].indexes
            self.assertEqual(indexes["idx_sensitive_word_cache_checked_hash"], (False, ("checked_at", "text_hash")))
            db.run("DROP INDEX idx_sensitive_word_cache_checked_hash")
            db.run("CREATE INDEX idx_sensitive_word_cache_checked_hash ON sensitive_word_cache (checked_at, text_hash DESC)")
            with self.assertRaisesRegex(Blocked, "idx_sensitive_word_cache_checked_hash"):
                validate(db)

    def test_index_state_excluded_and_user_triggers_refused(self):
        with connect(self.source, readonly=False) as db:
            db.run("CREATE TABLE tiku_index_changes(kind text,row_id int)")
            db.run(
                "CREATE TRIGGER tiku_es_tiku_insert AFTER INSERT ON tiku FOR EACH ROW "
                "BEGIN INSERT INTO tiku_index_changes(kind,row_id) VALUES('tiku',NEW.id); END"
            )
            self.assertNotIn("tiku_index_changes", validate(db))
            db.run(
                "INSERT INTO system_settings(key,value) VALUES('tiku_index_instance','abc'),('jwt_secret','xyz')"
            )
            fetched = list(rows(db, "system_settings", "system_settings", self.target, 500))
            self.assertEqual([row[1] for row in fetched[0]], ["jwt_secret"])
            db.run("CREATE TRIGGER custom AFTER INSERT ON tiku BEGIN SELECT 1; END")
            with self.assertRaises(Blocked):
                catalog(db)

    def test_outbox_names_do_not_exempt_custom_logic(self):
        for timing, extra in [
            ("AFTER INSERT", "UPDATE system_settings SET value='modified' WHERE key='handoff';"),
            ("BEFORE INSERT", ""),
            ("AFTER UPDATE", ""),
        ]:
            with self.subTest(timing=timing), connect(self.source, readonly=False) as db:
                db.run("CREATE TABLE tiku_index_changes(kind text,row_id int)")
                db.run(
                    f"CREATE TRIGGER tiku_es_tiku_insert {timing} ON tiku FOR EACH ROW "
                    f"BEGIN INSERT INTO tiku_index_changes(kind,row_id) VALUES('tiku',NEW.id); {extra} END"
                )
                with self.assertRaisesRegex(Blocked, "触发器"):
                    validate(db)

    def test_target_outbox_is_recreated_from_missing_partial_or_complete_source(self):
        names = {t: t for t in manifest()}
        for count in (None, 0, 1, 6):
            with self.subTest(source_triggers=count):
                source = self.database(f"source-{count}.db")
                target = Connection("sqlite", str(self.dir / f"out-{count}.db"))
                with connect(source, readonly=False) as db:
                    if count is not None:
                        create_queue(db, OUTBOX_TABLE)
                        install_outbox(db, names, OUTBOX_TABLE)
                        for name in list(OUTBOX_TRIGGERS)[count:]:
                            db.run(f"DROP TRIGGER {name}")
                        db.run("INSERT INTO tiku_index_changes(id,kind,row_id) VALUES(18000,'tiku',777)")
                    db.run(
                        "INSERT INTO system_settings(key,value) VALUES('tiku_index_namespace_v1','old'),"
                        "('tiku_index_checkpoint_v1','old'),('tiku_index_rebuild_v1','old'),('jwt_secret','keep')"
                    )
                    db.run("INSERT INTO tiku(question,type,options,answer,hash) VALUES('existing',1,'[]','[]','q')")
                    db.finish(commit=True)
                before = Path(source.database).read_bytes()
                with connect(source) as db, redirect_stderr(StringIO()):
                    self.assertEqual(migrate(db, target, 500)["tiku"]["rows"], 1)
                self.assertEqual(Path(source.database).read_bytes(), before)
                with connect(target, readonly=False) as db:
                    self.assertEqual(db.scalar("SELECT COUNT(*) FROM tiku_index_changes"), 0)
                    self.assertEqual(db.run("SELECT key,value FROM system_settings"), [("jwt_secret", "keep")])
                    db.run("UPDATE tiku SET question='write after migration' WHERE id=1")
                    self.assertEqual(db.run("SELECT id,kind,row_id FROM tiku_index_changes"), [(1, "tiku", 1)])

    def test_compare_checks_queue_structure_and_all_triggers(self):
        target = Connection("sqlite", str(self.dir / "out.db"))
        names = {t: t for t in manifest()}
        with connect(self.source) as source, redirect_stderr(StringIO()):
            migrate(source, target, 500)
            with connect(target, readonly=False) as dest:
                dest.run("INSERT INTO tiku_index_changes(kind,row_id) VALUES('tiku',123)")
                # Ordinary verification is read-only and permits subsequent derived events.
                compare(source, dest, names, 500)
                with self.assertRaisesRegex(Difference, "发布前应为空"):
                    compare(source, dest, names, 500, empty_queue=True)
                dest.run("DROP TABLE tiku_index_changes")
                with self.assertRaisesRegex(Difference, "缺少题库索引队列表"):
                    compare(source, dest, names, 500)
                dest.run("CREATE TABLE tiku_index_changes(id INTEGER PRIMARY KEY,kind text,row_id int)")
                with self.assertRaisesRegex(Difference, "队列结构不一致"):
                    compare(source, dest, names, 500)
                dest.run("DROP TRIGGER tiku_es_evidence_delete")
                with self.assertRaisesRegex(Difference, "tiku_es_evidence_delete"):
                    compare(source, dest, names, 500)

    def test_outbox_installation_failure_prevents_sqlite_publication(self):
        target = Connection("sqlite", str(self.dir / "out.db"))
        with (
            connect(self.source) as source,
            patch("migration.transfer.install_outbox", side_effect=Difference("权限不足")),
            redirect_stderr(StringIO()),
            self.assertRaisesRegex(Difference, "权限不足"),
        ):
            migrate(source, target, 500)
        self.assertFalse(Path(target.database).exists())
        self.assertEqual(list(self.dir.glob("__tiku_*")), [])

    def test_trigger_admin_connection_must_match_target(self):
        target = Connection.parse("mysql://app:app-secret@target/db?tls=true&loc=UTC")
        admin = Connection.parse("mariadb://admin:admin-secret@target:3306/db?tls=true")
        profile = target_trigger_admin(target, admin)
        self.assertEqual(profile.options["user"], "admin")
        self.assertEqual(profile.options["clock"], "+00:00")
        self.assertNotIn("admin-secret", repr(profile))
        for extra in (
            "mariadb://admin:admin-secret@target/db",
            "mariadb://admin:admin-secret@target/other?tls=true",
            "mariadb://admin:admin-secret@target:13306/db?tls=true",
            "mariadb://admin:admin-secret@other/db?tls=true",
            "postgresql://admin:admin-secret@target/db",
        ):
            with self.subTest(driver=extra.split(":")[0]), self.assertRaisesRegex(Blocked, "连接位置"):
                target_trigger_admin(target, Connection.parse(extra))

    def test_mysql_trigger_visibility_respects_table_grants_and_schema_revocation(self):
        spec = Connection.parse("mysql://reader@target/reader_db")
        db = Database(spec, None)
        db.version = "8.4.13"
        with patch.object(
            db, "run", side_effect=[
                (
                    ("GRANT ALL PRIVILEGES ON *.* TO `reader`@`%`",),
                    ("REVOKE TRIGGER ON `reader_db`.* FROM `reader`@`%`",),
                    ("GRANT TRIGGER ON `reader\\_db`.`visible` TO `reader`@`%`",),
                    ("GRANT TRIGGER ON `reader``_db`.* TO `reader`@`%`",),
                ),
                (),
            ],
        ):
            grants = mysql_grants(db)
        self.assertTrue(mysql_has_privileges(db, grants, {"TRIGGER"}, "visible"))
        self.assertFalse(mysql_has_privileges(db, grants, {"TRIGGER"}, "hidden"))

    def test_mysql_binlog_preflight_accepts_set_user_id_on_8_0(self):
        spec = Connection.parse("mysql://installer@target/fixture_db")
        db = Database(spec, None)
        db.version = "8.0.46"
        grants = [("GRANT", ("fixture_db", None), {"ALL PRIVILEGES"}), ("GRANT", (None, None), {"SET_USER_ID"})]
        with (
            patch("migration.outbox.mysql_grants", return_value=grants),
            patch.object(db, "run", return_value=((1, 0),)),
        ):
            check_target_permissions(db, None)
            db.version = "8.4.13"
            with self.assertRaisesRegex(Blocked, "trigger-admin-env"):
                check_target_permissions(db, None)

    def test_mariadb_target_needs_direct_trigger_execution_grants(self):
        db = Database(Connection.parse("mariadb://app@target/fixture_db"), None)
        db.kind = "mariadb"
        grants = [("GRANT", ("fixture_db", None), {"ALL PRIVILEGES"})]
        with (
            patch("migration.outbox.mysql_grants", side_effect=lambda db, direct=False: [] if direct else grants),
            self.assertRaisesRegex(Blocked, "TRIGGER、SELECT、INSERT"),
        ):
            check_target_permissions(db, None)

    def test_sqlite_publication_and_interrupt(self):
        target = Connection("sqlite", str(self.dir / "new.db"))
        with connect(self.source) as source:
            with patch("migration.transfer.write_table", side_effect=KeyboardInterrupt):
                with self.assertRaises(KeyboardInterrupt):
                    migrate(source, target, 500)
            self.assertFalse(Path(target.database).exists())
            self.assertEqual(list(self.dir.glob("__tiku_*")), [])
            with patch("migration.transfer.os.link", side_effect=FileExistsError):
                with self.assertRaises(Difference):
                    migrate(source, target, 500)
            self.assertFalse(Path(target.database).exists())

    def test_sequence_high_water_after_delete(self):
        with connect(self.source, readonly=False) as db:
            db.run("INSERT INTO system_settings(id,key) VALUES(523,'new')")
            db.run("DELETE FROM system_settings")
            self.assertEqual(next_id(db, "system_settings", manifest()["system_settings"]), 524)

    def test_manifest_includes_client_run_logs_hta_and_auth_security_columns(self):
        tables = manifest()
        self.assertEqual(len(tables), 99)
        self.assertIn("client_run_logs", tables)
        for tbl in ("aux_devices", "aux_firmware_versions", "aux_device_usage_logs"):
            self.assertIn(tbl, tables)

        run_logs = tables["client_run_logs"]
        self.assertIn("aux_device_sn", run_logs.columns)
        self.assertEqual(run_logs.columns["browser_id"].sqltype.lower(), "varchar(128)")
        self.assertEqual(storage_type("client_run_logs", run_logs.columns["user_id"], "mysql"), "int")
        self.assertEqual(storage_type("client_run_logs", run_logs.columns["user_id"], "postgres"), "integer")
        self.assertEqual(storage_type("client_run_logs", run_logs.columns["text"], "postgres"), "text")
        self.assertEqual(storage_type("client_run_logs", run_logs.columns["truncated"], "mysql"), "tinyint(1)")
        self.assertEqual(storage_type("client_run_logs", run_logs.columns["truncated"], "postgres"), "boolean")
        progress = run_logs.columns["in_progress"]
        self.assertTrue(progress.required)
        for driver, expected in (("mysql", "tinyint(1)"), ("mariadb", "tinyint(1)"), ("postgres", "boolean")):
            self.assertEqual(storage_type("client_run_logs", progress, driver), expected)

        ex_tokens = tables["script_exchange_tokens"]
        self.assertIn("hta_http", ex_tokens.columns)
        self.assertEqual(storage_type("script_exchange_tokens", ex_tokens.columns["hta_http"], "mysql"), "tinyint(1)")
        self.assertEqual(storage_type("script_exchange_tokens", ex_tokens.columns["hta_http"], "postgres"), "boolean")
        self.assertEqual(storage_type("script_exchange_tokens", ex_tokens.columns["end_origin_hash"], "mysql"), "char(64)")
        self.assertEqual(storage_type("script_exchange_tokens", ex_tokens.columns["end_origin_hash"], "postgres"), "varchar(64)")

        user_scripts = tables["user_scripts"]
        self.assertEqual(storage_type("user_scripts", user_scripts.columns["short_code"], "mysql"), "char(16)")
        self.assertEqual(storage_type("user_scripts", user_scripts.columns["short_code"], "postgres"), "varchar(16)")
        self.assertEqual(
            storage_type("recharge_orders", tables["recharge_orders"].columns["refund_channel_fingerprint"], "postgres"),
            "varchar(64)",
        )

        captcha_tokens = tables["captcha_tokens"]
        self.assertEqual(captcha_tokens.columns["challenge_id"].sqltype.lower(), "varchar(128)")
        self.assertEqual(captcha_tokens.columns["provider"].sqltype.lower(), "varchar(16)")
        self.assertEqual(captcha_tokens.indexes["idx_captcha_tokens_challenge_id"], (True, ("challenge_id",)))
        self.assertIn("fail_count", tables["captcha_challenges"].columns)
        self.assertIn("fail_count", tables["sms_verification_codes"].columns)

    def test_legacy_run_logs_are_final_and_target_is_strict(self):
        with connect(self.source, readonly=False) as db:
            db.run("ALTER TABLE client_run_logs DROP COLUMN in_progress")
            db.run(
                "INSERT INTO client_run_logs(user_id,mode,launch_id,device_key,version,text,"
                "content_hash,byte_count,line_count,truncated,started_at,received_at) "
                "VALUES(1,'native_browser','legacy','dev-1','1.0','log',?,3,1,0,"
                "'2026-12-27 00:00:00','2026-12-27 00:00:01')", ("a" * 64,)
            )
            db.finish(True)
        dest = Connection("sqlite", str(self.dir / "legacy-out.db"))
        names = {name: name for name in manifest()}
        with connect(self.source) as src:
            migrate(src, dest, 500)
            self.assertNotIn("in_progress", catalog(src)["client_run_logs"].columns)
            with connect(dest, readonly=False) as out:
                self.assertEqual(out.scalar("SELECT in_progress FROM client_run_logs"), 0)
                compare(src, out, names, 500)
                out.run("UPDATE client_run_logs SET in_progress=1")
                with self.assertRaisesRegex(Difference, "client_run_logs 数据不一致"):
                    compare(src, out, names, 500)
                out.run("ALTER TABLE client_run_logs DROP COLUMN in_progress")
                with self.assertRaisesRegex(Difference, "client_run_logs.in_progress 缺列"):
                    compare(src, out, names, 500)

    def test_sqlite_roundtrip_migrates_client_run_logs_and_hta_http(self):
        long_browser_id = "browser-" + ("0123456789abcdef" * 6)  # 104 chars (>64, <=128)
        with connect(self.source, readonly=False) as db:
            db.run(
                "INSERT INTO client_run_logs(user_id,mode,launch_id,device_key,browser_id,version,text,"
                "content_hash,byte_count,line_count,truncated,started_at,received_at,updated_at) "
                "VALUES(1,'native_browser','launch-1','dev-1',?,'1.0.0','full log payload',"
                "'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',16,1,1,"
                "'2026-12-27 00:00:00','2026-12-27 00:00:01','2026-12-27 00:00:01')",
                (long_browser_id,),
            )
            self.assertEqual(db.scalar("SELECT in_progress FROM client_run_logs"), 0)
            db.run("UPDATE client_run_logs SET in_progress=1")
            db.run(
                "INSERT INTO script_exchange_tokens(script_id,version_id,purpose,launch_address,"
                "end_origin_hash,authorization_kind,authorization_generation,hta_http,token_hash,expires_at,created_at) "
                "VALUES(1,1,'exchange','http://127.0.0.1:8060/x','','full',1,1,"
                "'bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb',"
                "'2026-12-27 01:00:00','2026-12-27 00:00:00')"
            )
            db.finish(True)
        dest = Connection("sqlite", str(self.dir / "roundtrip.db"))
        with connect(self.source) as src:
            self.assertEqual(source_plan(src).report()["defaultedColumns"], [])
            migrated = migrate(src, dest, 500)
        self.assertEqual(migrated["client_run_logs"]["rows"], 1)
        self.assertEqual(migrated["script_exchange_tokens"]["rows"], 1)
        with connect(dest) as out:
            self.assertEqual(out.scalar("SELECT browser_id FROM client_run_logs WHERE launch_id='launch-1'"), long_browser_id)
            self.assertEqual(out.scalar("SELECT in_progress FROM client_run_logs WHERE launch_id='launch-1'"), 1)
            self.assertEqual(out.scalar("SELECT hta_http FROM script_exchange_tokens WHERE script_id=1"), 1)

    def test_analyze_postgres_tables_runs_autocommit_per_table_and_skips_other_drivers(self):
        executed = []

        class FakePG:
            def __init__(self):
                self.committed = 0

            def finish(self, commit=False):
                if commit:
                    self.committed += 1

            def quote(self, name):
                return f'"{name}"'

            def run(self, sql):
                executed.append(sql)
                return []

        fake_pg = FakePG()
        pg_target = Connection.parse("postgresql://app:secret@127.0.0.1:5432/tiku")
        with (
            patch("migration.transfer.connect", return_value=nullcontext(fake_pg)) as mock_connect,
            redirect_stderr(StringIO()) as err,
        ):
            count = analyze_postgres_tables(pg_target, ["users", "billing_records", "users", "tiku_index_changes"])

        self.assertEqual(count, 3)
        self.assertEqual(fake_pg.committed, 1)
        mock_connect.assert_called_once_with(pg_target, readonly=False)
        self.assertEqual(
            executed,
            ['ANALYZE "billing_records"', 'ANALYZE "tiku_index_changes"', 'ANALYZE "users"'],
        )
        self.assertIn("已刷新 PostgreSQL 优化器统计信息（3 张表", err.getvalue())

        for other in (
            Connection("sqlite", str(self.dir / "noop.db")),
            Connection.parse("mysql://app:secret@127.0.0.1:3306/tiku"),
        ):
            with patch("migration.transfer.connect") as mock_connect:
                self.assertEqual(analyze_postgres_tables(other, ["users"]), 0)
                mock_connect.assert_not_called()

    def test_migrate_triggers_postgres_analyze_after_verify_and_tolerates_analyze_error(self):
        events = []
        owned_seen = []

        class FakePGDest:
            kind = "postgres"
            param = "%s"

            def __init__(self, spec):
                self.spec = spec
                self.raw = self

            def quote(self, name):
                return f'"{name}"'

            def run(self, sql, values=()):
                events.append(("sql", sql))
                return []

            def finish(self, commit=False):
                events.append(("finish", commit))

        pg_target = Connection.parse("postgresql://app:secret@127.0.0.1:5432/tiku")
        mini_table = manifest()["users"]

        class MiniPlan:
            tables = {"users": mini_table}
            defaults = {}

        def fake_connect(spec, readonly=True, install=False):
            return nullcontext(FakePGDest(spec))

        def fake_write(source, dest, table, physical, size, started, plan, padding):
            owned_seen.append(physical)
            owned_seen.append(physical + "_id_seq")

        def fake_compare(source, dest, names, size, **kwargs):
            events.append(("compare", sorted(names.keys())))
            return {"users": {"rows": 1, "mode": "full", "reconciled": ["balance", "gift_balance"]}}

        def fake_analyze(target, table_names):
            events.append(("analyze", target.driver, sorted(table_names)))
            return len(table_names)

        with (
            connect(self.source) as src,
            patch("migration.transfer.connect", side_effect=fake_connect),
            patch("migration.transfer.empty_destination"),
            patch("migration.transfer.ddl", return_value=[]),
            patch("migration.transfer.write_table", side_effect=fake_write),
            patch("migration.transfer.list_objects", side_effect=lambda dest: set(owned_seen)),
            patch("migration.transfer.create_queue"),
            patch("migration.transfer.install_outbox"),
            patch("migration.transfer.compare", side_effect=fake_compare),
            patch("migration.transfer.analyze_postgres_tables", side_effect=fake_analyze),
        ):
            report = migrate(src, pg_target, 500, plan=MiniPlan())

        self.assertEqual(report["users"]["rows"], 1)
        milestones = [e[0] for e in events if e[0] in ("compare", "finish", "analyze")]
        self.assertEqual(milestones, ["compare", "finish", "compare", "analyze"])
        self.assertEqual(events[-1], ("analyze", "postgres", ["tiku_index_changes", "users"]))

        owned_seen.clear()
        with (
            connect(self.source) as src,
            patch("migration.transfer.connect", side_effect=fake_connect),
            patch("migration.transfer.empty_destination"),
            patch("migration.transfer.ddl", return_value=[]),
            patch("migration.transfer.write_table", side_effect=fake_write),
            patch("migration.transfer.list_objects", side_effect=lambda dest: set(owned_seen)),
            patch("migration.transfer.create_queue"),
            patch("migration.transfer.install_outbox"),
            patch("migration.transfer.compare", side_effect=fake_compare),
            patch("migration.transfer.analyze_postgres_tables", side_effect=RuntimeError("boom")),
            redirect_stderr(StringIO()) as err,
        ):
            report_after_warn = migrate(src, pg_target, 500, plan=MiniPlan())

        self.assertEqual(report_after_warn["users"]["rows"], 1)
        self.assertIn("刷新 PostgreSQL 统计信息失败", err.getvalue())
