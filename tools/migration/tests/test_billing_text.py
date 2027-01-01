"""验证 PostgreSQL 文本转换的允许范围和脱敏诊断。"""

import sys
import unittest
from pathlib import Path
from urllib.parse import quote_plus

sys.path.insert(0, str(Path(__file__).resolve().parents[2]))

from migration.adapters import Blocked
from migration.billing_text import postgres_text


class BillingTextTests(unittest.TestCase):
    def test_legacy_padding_requires_explicit_opt_in(self):
        for text, byte_count, padding in (
            ("题" * 47 + "a" * 419, 560, 46),
            ("题" * 45 + "𠮷" + "b" * 415 + "+", 555, 50),
        ):
            with self.subTest(padding=padding):
                self.assertEqual(len(text.encode("utf-8")), byte_count)
                snapshot = "price=1 question=" + quote_plus(text) + " amount=1"
                value = text + "\x00" * padding
                self.assertEqual(len(value), 512)
                with self.assertRaises(Blocked) as caught:
                    postgres_text(
                        "billing_records", "question_text", value, strip_padding=False, snapshot=snapshot
                    )
                message = str(caught.exception)
                self.assertIn("billing_records.question_text", message)
                self.assertIn("NUL", message)
                self.assertIn("--strip-billing-nul-padding", message)
                self.assertNotIn("题题", message)
                self.assertNotIn("\x00", message)
                self.assertEqual(
                    postgres_text(
                        "billing_records", "question_text", value, strip_padding=True, snapshot=snapshot
                    ),
                    text,
                )

    def test_snapshot_must_confirm_padding(self):
        text = "题" * 463 + " %00"
        field = "question=" + quote_plus(text)
        value = text.ljust(512, "\0")
        for snapshot in (
            None,
            "",
            field + "%00",
            field + "x",
            field + " " + field,
            "other_" + field,
            "question=%FF",
            "question=%XX",
        ):
            with self.subTest(snapshot=snapshot), self.assertRaisesRegex(Blocked, "快照"):
                postgres_text(
                    "billing_records", "question_text", value, strip_padding=True, snapshot=snapshot
                )
        self.assertEqual(
            postgres_text("billing_records", "question_text", value, strip_padding=True, snapshot=field), text
        )

    def test_other_nuls_are_always_blocked(self):
        valid_shape = "题" * 466 + "\x00" * 46
        for table, column, value in (
            ("billing_records", "unit_price_snapshot", valid_shape),
            ("other", "question_text", valid_shape),
            ("billing_records", "question_text", "\x00" * 512),
            ("billing_records", "question_text", valid_shape[:-1]),
            ("billing_records", "question_text", valid_shape + "\x00"),
            ("billing_records", "question_text", "题" + "a" * 509 + "\x00" * 2),  # 正好 512 字节
            ("billing_records", "question_text", "a" * 511 + "\x00"),
            ("billing_records", "question_text", "题" * 465 + "\x00" + "a" + "\x00" * 45),
            ("billing_records", "question_text", "题" * 510 + "\x00a"),
        ):
            for enabled in (False, True):
                with self.subTest(table=table, column=column, length=len(value), enabled=enabled):
                    with self.assertRaises(Blocked) as caught:
                        postgres_text(table, column, value, strip_padding=enabled)
                    message = str(caught.exception)
                    self.assertIn(f"{table}.{column}", message)
                    self.assertIn("NUL", message)
                    self.assertNotIn("--strip-billing-nul-padding", message)
                    self.assertNotIn("题题", message)
                    self.assertNotIn("\x00", message)

    def test_text_without_nuls_is_unchanged(self):
        for value in ("", "题" * 512, r" %00 \0 \x00 \u0000 "):
            for enabled in (False, True):
                result = postgres_text("billing_records", "question_text", value, strip_padding=enabled)
                self.assertEqual(result, value)
