"""单元和独立文件验证。服务数据库方向在 matrix.py 用真实驱动验证。"""

import datetime as dt
import json
import sqlite3
import sys
import tempfile
import unittest
from contextlib import closing, redirect_stderr
from decimal import Decimal
from io import StringIO
from pathlib import Path
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[2]))

from migration import cli, legacy
from migration.adapters import Blocked, Connection, Difference, connect
from migration.adapters.catalog import Column, catalog, sqlite_destination
from migration.schema import MANIFEST, manifest, storage_type, validate
from migration.transfer import check_table, convert, migrate, next_id, preflight, rows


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
        self.assertEqual(len(tables), 96)
        self.assertIn("client_run_logs", tables)

        run_logs = tables["client_run_logs"]
        self.assertEqual(run_logs.columns["browser_id"].sqltype.lower(), "varchar(128)")
        self.assertEqual(storage_type("client_run_logs", run_logs.columns["user_id"], "mysql"), "int")
        self.assertEqual(storage_type("client_run_logs", run_logs.columns["user_id"], "postgres"), "integer")
        self.assertEqual(storage_type("client_run_logs", run_logs.columns["text"], "postgres"), "text")
        self.assertEqual(storage_type("client_run_logs", run_logs.columns["truncated"], "mysql"), "tinyint(1)")
        self.assertEqual(storage_type("client_run_logs", run_logs.columns["truncated"], "postgres"), "boolean")

        ex_tokens = tables["script_exchange_tokens"]
        self.assertIn("hta_http", ex_tokens.columns)
        self.assertEqual(storage_type("script_exchange_tokens", ex_tokens.columns["hta_http"], "mysql"), "tinyint(1)")
        self.assertEqual(storage_type("script_exchange_tokens", ex_tokens.columns["hta_http"], "postgres"), "boolean")

        captcha_tokens = tables["captcha_tokens"]
        self.assertEqual(captcha_tokens.columns["challenge_id"].sqltype.lower(), "varchar(128)")
        self.assertEqual(captcha_tokens.columns["provider"].sqltype.lower(), "varchar(16)")
        self.assertEqual(captcha_tokens.indexes["idx_captcha_tokens_challenge_id"], (True, ("challenge_id",)))
        self.assertIn("fail_count", tables["captcha_challenges"].columns)
        self.assertIn("fail_count", tables["sms_verification_codes"].columns)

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
            migrated = migrate(src, dest, 500)
        self.assertEqual(migrated["client_run_logs"]["rows"], 1)
        self.assertEqual(migrated["script_exchange_tokens"]["rows"], 1)
        with connect(dest) as out:
            self.assertEqual(out.scalar("SELECT browser_id FROM client_run_logs WHERE launch_id='launch-1'"), long_browser_id)
            self.assertEqual(out.scalar("SELECT hta_http FROM script_exchange_tokens WHERE script_id=1"), 1)
