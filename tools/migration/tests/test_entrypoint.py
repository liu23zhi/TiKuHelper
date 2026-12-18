import json
import os
import sqlite3
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

TOOLS = Path(__file__).resolve().parents[2]
ENTRY = TOOLS / "数据库迁移工具.py"


class EntrypointTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory(prefix="题库 带空格 ")
        self.addCleanup(tmp.cleanup)
        self.work = Path(tmp.name)

    def run_tool(self, *args, stdin="", code=0):
        env = {k: v for k, v in os.environ.items() if not k.startswith(("MYSQL_", "TIKU_", "PG"))}
        env.update(PYTHONUTF8="1", SQL_DSN="sqlite:should-not-be-selected.db")
        proc = subprocess.run(
            [sys.executable, str(ENTRY), *args],
            cwd=self.work,
            env=env,
            encoding="utf8",
            input=stdin,
            capture_output=True,
            timeout=30,
        )
        self.assertEqual(proc.returncode, code, proc.stderr)
        self.assertNotIn("private-marker", proc.stdout + proc.stderr)
        self.assertFalse((self.work / "should-not-be-selected.db").exists())
        return proc

    def test_single_public_entrypoint(self):
        self.assertEqual([p for p in TOOLS.glob("*.py")], [ENTRY])
        self.assertIn("preflight", self.run_tool("--help").stdout)
        wizard = self.run_tool(stdin="0\n", code=130)
        for text in ["迁移前检查", "迁移数据库", "校验迁移结果", "查看和比较表结构", "导入旧设置", "高级维护"]:
            self.assertIn(text, wizard.stderr)

    def test_wizard_relative_path_and_json(self):
        path = self.work / "中文 源库.db"
        db = sqlite3.connect(path)
        db.execute("CREATE TABLE sample(id integer primary key, name text default 'private-marker')")
        db.close()
        for proc in [
            self.run_tool("inspect", "--source", "sqlite:" + path.name, "--json", "--exact"),
            self.run_tool(stdin="4\n1\n1\n" + path.name + "\n"),
        ]:
            report = json.loads(proc.stdout)
            self.assertEqual(Path(report["database"]["location"]), path.resolve())
            self.assertIn("sample", report["tables"])

    def test_missing_source_and_destination_never_created(self):
        response = self.run_tool(
            "preflight", "--source", "sqlite:a.db", "--target", "sqlite:b.db", "--json", code=2
        )
        self.assertIn("error", json.loads(response.stdout))
        self.assertEqual(list(self.work.iterdir()), [])

    def test_errors_do_not_echo_credentials(self):
        result = self.run_tool(
            "migrate", "--target", "unsupported://me:private-marker@host/db", "--json", code=2
        )
        self.assertIn("error", json.loads(result.stdout))
        self.run_tool("inspect", "--source-env", "NONEXISTENT_FIXTURE_INPUT", "--json", code=2)
        self.run_tool("verify", "--private-marker", "--json", code=2)
        self.run_tool(
            "maintenance", "clear", "--target", "root:private-marker@tcp(localhost)/db", "--yes", code=2
        )
