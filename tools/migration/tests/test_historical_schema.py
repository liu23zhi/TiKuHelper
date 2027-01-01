"""旧库兼容只放宽已核实的源结构，目标结构仍需严格相等。"""

import sqlite3
import sys
import unittest
from contextlib import closing
from pathlib import Path
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[2]))

from migration.adapters import Blocked, Connection, Database, Difference
from migration.adapters.catalog import require_source_trigger_visibility
from migration.schema import create_sqlite, manifest, source_plan, storage_type
from migration.schema.historical import ARCHIVES
from migration.transfer import compare, convert, padding_stats


class HistoricalSchemaTests(unittest.TestCase):
    def setUp(self):
        self.db = Database(Connection("sqlite", ":memory:"), sqlite3.connect(":memory:"))
        self.addCleanup(self.db.raw.close)
        create_sqlite(self.db)

    def test_optional_tables_are_independent_and_do_not_mutate_the_manifest(self):
        for name, statements in ARCHIVES.items():
            for sql in statements:
                self.db.run(sql)
            self.assertEqual(source_plan(self.db).report()["historicalTables"], [name])
            self.assertNotIn(name, manifest())
            self.db.run(f"ALTER TABLE {name} ADD COLUMN unexpected TEXT")
            with self.assertRaisesRegex(Blocked, "未知列"):
                source_plan(self.db)
            self.db.run(f"DROP TABLE {name}")
        self.db.run("CREATE TABLE unknown(id INTEGER PRIMARY KEY)")
        with self.assertRaisesRegex(Blocked, "不在结构清单"):
            source_plan(self.db)

    def test_only_known_missing_indexes_are_added(self):
        index = "idx_billing_records_user_request_type_id"
        self.db.run(f"DROP INDEX {index}")
        plan = source_plan(self.db)
        self.assertEqual(plan.report()["addedIndexes"], [index])
        self.assertIn(index, plan.tables["billing_records"].indexes)
        self.db.run(f"CREATE INDEX {index} ON billing_records(id)")
        with self.assertRaisesRegex(Blocked, index):
            source_plan(self.db)
        self.db.run(f"DROP INDEX {index}")
        self.db.run("DROP INDEX idx_users_phone")
        with self.assertRaisesRegex(Blocked, "idx_users_phone"):
            source_plan(self.db)

    def test_reject_partial_script_upgrade(self):
        self.db.run("ALTER TABLE user_scripts DROP COLUMN short_entry_disabled")
        with self.assertRaisesRegex(Blocked, "short_entry_disabled"):
            source_plan(self.db)

    def test_only_missing_script_contract_columns_are_compatible(self):
        self.db.run("ALTER TABLE user_scripts DROP COLUMN parameters_schema")
        with self.assertRaisesRegex(Blocked, "parameters_schema"):
            source_plan(self.db)
        for col in ("options_schema", "capabilities_json", "capabilities_sha256"):
            self.db.run(f"ALTER TABLE script_versions DROP COLUMN {col}")
        self.assertEqual(
            set(source_plan(self.db).report()["defaultedColumns"]),
            {
                "script_versions.options_schema",
                "script_versions.capabilities_json",
                "script_versions.capabilities_sha256",
                "user_scripts.parameters_schema",
            },
        )
        self.db.run("ALTER TABLE script_versions ADD COLUMN options_schema text NOT NULL DEFAULT '0'")
        with self.assertRaisesRegex(Blocked, "script_versions.options_schema"):
            source_plan(self.db)

    def test_only_missing_run_log_progress_is_compatible(self):
        self.db.run("ALTER TABLE client_run_logs DROP COLUMN in_progress")
        self.assertEqual(source_plan(self.db).report()["defaultedColumns"], ["client_run_logs.in_progress"])
        for definition in ("text NOT NULL DEFAULT false", "numeric DEFAULT false", "numeric NOT NULL DEFAULT true"):
            with self.subTest(definition=definition):
                self.db.run(f"ALTER TABLE client_run_logs ADD COLUMN in_progress {definition}")
                with self.assertRaisesRegex(Blocked, "client_run_logs.in_progress"):
                    source_plan(self.db)
                self.db.run("ALTER TABLE client_run_logs DROP COLUMN in_progress")
        self.db.run("ALTER TABLE client_run_logs DROP COLUMN truncated")
        with self.assertRaisesRegex(Blocked, "client_run_logs.truncated 缺列"):
            source_plan(self.db)

    def test_target_cannot_drop_source_tables_or_skip_indexes(self):
        from migration.adapters.catalog import OUTBOX_TABLE
        from migration.outbox import create_queue, install_outbox

        names = {name: name for name in manifest()}
        with closing(sqlite3.connect(":memory:")) as raw:
            dest = Database(Connection("sqlite", ":memory:"), raw)
            create_sqlite(dest)
            create_queue(dest, OUTBOX_TABLE)
            install_outbox(dest, names, OUTBOX_TABLE)
            dest.run("DROP INDEX idx_billing_records_user_request_type_id")
            with self.assertRaisesRegex(Difference, "idx_billing_records_user_request_type_id"):
                compare(self.db, dest, names, 10)
            for sql in ARCHIVES["location_cache"]:
                self.db.run(sql)
            with self.assertRaisesRegex(Difference, "校验范围"):
                compare(self.db, dest, names, 10)

    def test_invisible_archives_are_not_silently_skipped(self):
        db = Database(Connection("mysql", "db"), None)
        grants = [("GRANT", ("db", "users"), {"TRIGGER", "SELECT"})]
        with (
            patch("migration.adapters.catalog.mysql_grants", return_value=grants),
            patch("migration.adapters.catalog.list_objects", return_value={"users"}),
        ):
            with self.assertRaisesRegex(Blocked, "历史表"):
                require_source_trigger_visibility(db, optional_tables=ARCHIVES)
            grants.append(("GRANT", ("db", None), {"SELECT"}))
            require_source_trigger_visibility(db, optional_tables=ARCHIVES)

    def test_preserve_width_but_reject_unreadable_application_id(self):
        from dataclasses import replace

        pg = Connection("postgres", "target")
        wide = replace(manifest()["users"].columns["id"], sqltype="bigint")
        self.assertEqual(storage_type("users", wide, "postgres"), "bigint")
        self.assertEqual(storage_type("users", wide, "sqlite"), "integer")
        self.assertEqual(storage_type("users", manifest()["users"].columns["id"], "postgres"), "integer")
        for bad in (2**31, -(2**31) - 1):
            with self.assertRaisesRegex(Blocked, "int32"):
                convert("users", wide, bad, self.db.spec, pg)

    def test_nul_option_requires_postgres_destination(self):
        with self.assertRaisesRegex(Blocked, "PostgreSQL"):
            padding_stats(self.db.spec, True)
