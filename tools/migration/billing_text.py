"""迁往 PostgreSQL 时识别旧版账单题干回填留下的尾部 NUL。"""

import re
from urllib.parse import unquote_plus

from .adapters import Blocked


def matches_snapshot(text: str, snapshot: str | None) -> bool:
    # 对齐 ExtractBillingSnapshotField 的单次 QueryUnescape。
    # 遇到字段不明确、非法百分号或无效编码时不做有损猜测。
    if not snapshot or snapshot.count("question=") != 1:
        return False
    field = re.search(r"(?:^|[ \t\r\n])question=([^ \t\r\n]+)", snapshot)
    if not field or re.search(r"%(?![0-9a-fA-F]{2})", field[1]):
        return False
    try:
        return unquote_plus(field[1], errors="strict").strip() == text
    except UnicodeDecodeError:
        return False


def postgres_text(
    table: str, column: str, value: str, *, strip_padding: bool, snapshot: str | None = None
) -> str:
    if "\x00" not in value:
        return value

    error = f"{table}.{column} 含 NUL 字符，PostgreSQL 文本列无法存储。"
    # 旧回填按 UTF-8 字节数判断是否超长，却将 rune 切片截到 512 个字符。
    if table == "billing_records" and column == "question_text" and len(value) == 512:
        text = value.rstrip("\x00")
        if text and "\x00" not in text and len(text.encode("utf-8")) > 512:
            if not matches_snapshot(text, snapshot):
                raise Blocked(error + "无法通过原始计费快照确认填充范围，请在隔离副本中核对。")
            if strip_padding:
                return text
            raise Blocked(
                error
                + "疑似旧版回填产生的尾部填充。确认后可用 --strip-billing-nul-padding 仅去除目标副本的填充。"
            )
    raise Blocked(error + "请先在隔离副本中核对数据。")
