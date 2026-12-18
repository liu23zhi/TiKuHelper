from __future__ import annotations


def list_objects(cursor) -> list[tuple[str, str]]:
    cursor.execute(
        "SELECT table_name, table_type FROM information_schema.tables "
        "WHERE table_schema = DATABASE() ORDER BY table_name"
    )
    return [(row[0], row[1]) for row in cursor.fetchall()]
