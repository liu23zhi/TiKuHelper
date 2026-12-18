"""连接描述和只读快照。工具不读取服务的 SQL_DSN，必须分别给出两端。"""

from __future__ import annotations

import importlib
import re
import sqlite3
import subprocess
import sys
from contextlib import closing, contextmanager
from dataclasses import dataclass, field
from pathlib import Path
from urllib.parse import parse_qsl, unquote, urlencode, urlsplit

from ..mysql_migration_common import quote_mysql, quote_sqlite


class Blocked(Exception):
    """参数、连接、只读预检失败。仅使用可公开的信息。"""


class Difference(Exception):
    """复制、校验或发布失败。"""


def dependency(name: str, install: bool = False):
    lines = (Path(__file__).resolve().parents[1] / "requirements.txt").read_text(encoding="utf8").splitlines()
    dependency_name = "pyyaml" if name == "yaml" else name
    package = next(line for line in lines if line.lower().startswith(dependency_name))
    try:
        return importlib.import_module(name)
    except ImportError:
        if install:
            result = subprocess.run([sys.executable, "-m", "pip", "install", package], stdout=sys.stderr)
            if result.returncode == 0:
                importlib.invalidate_caches()
                return importlib.import_module(name)
    raise Blocked(f'缺少依赖，请运行 python -m pip install "{package}" 或使用 --auto-install-deps')


def sqlite_path(raw: str) -> Path:
    if raw.startswith("file:"):
        uri = urlsplit(raw)
        if (
            uri.netloc
            or uri.fragment
            or any(key != "mode" or value not in {"ro", "rw", "rwc"} for key, value in parse_qsl(uri.query))
        ):
            raise Blocked("SQLite 迁移只接受本地文件路径或带文件访问模式的 file: 地址。")
        raw = unquote(uri.path)
    if not raw or raw == ":memory:" or "\0" in raw or raw.startswith("//"):
        raise Blocked("请指定持久化的 SQLite 文件。")
    # Keep the final component so an existing/broken symlink cannot become a new target.
    path = Path(raw).expanduser()
    return path.parent.resolve() / path.name


@dataclass(frozen=True)
class Connection:
    driver: str
    database: str
    options: dict = field(default_factory=dict, repr=False)
    schema: str = ""

    def location(self):
        if self.driver == "sqlite":
            return str(Path(self.database).resolve())
        host = self.options.get("unix_socket") or self.options.get("host") or "本地套接字"
        return f"{host}:{self.options.get('port', '')}/{self.database}" + (
            f" ({self.schema})" if self.schema else ""
        )

    @classmethod
    def parse(cls, raw: str, schema: str = "") -> Connection:
        try:
            raw = raw.strip()
            if raw.startswith(("sqlite:", "file:")):
                value = raw.removeprefix("sqlite:")
                opts = (
                    parse_qsl(urlsplit(value).query, keep_blank_values=True)
                    if value.startswith("file:")
                    else []
                )
                if len(opts) > 1:
                    raise Blocked("SQLite file: 参数重复。")
                spec = cls("sqlite", str(sqlite_path(value)), dict(opts))
            elif raw.startswith(("postgres://", "postgresql://")):
                u = urlsplit(raw)
                database = unquote(u.path.lstrip("/"))
                pairs = parse_qsl(u.query, keep_blank_values=True, strict_parsing=True)
                params = dict(pairs)
                if len(params) != len(pairs):
                    raise Blocked("PostgreSQL 连接参数重复。")
                location = u.hostname or params.get("host", "")
                if not database or u.fragment or not location or (u.hostname and "host" in params):
                    raise Blocked("PostgreSQL 请显式指定一个主机与数据库名。")
                path = params.pop("search_path", "")
                if path and schema and path != schema:
                    raise Blocked("PostgreSQL schema 与连接串的 search_path 不一致。")
                schema = schema or path
                if not re.fullmatch(r"[a-zA-Z_][a-zA-Z0-9_]{0,62}", schema or "public"):
                    raise Blocked("PostgreSQL schema 名称无效。")
                if re.match(r"^(pg_|information_schema$)", schema, re.I):
                    raise Blocked("不能指定 PostgreSQL 系统 schema。")
                allowed = {
                    "host",
                    "user",
                    "sslmode",
                    "sslrootcert",
                    "sslcert",
                    "sslkey",
                    "connect_timeout",
                    "application_name",
                    "target_session_attrs",
                    "channel_binding",
                }
                if params.keys() - allowed:
                    raise Blocked("PostgreSQL 带有不支持的参数，请在 URI 主体填写地址、用户名与库名。")
                # urlunsplit shortens a hostless postgresql:///db URI to postgresql:/db.
                dsn = raw.partition("?")[0] + (("?" + urlencode(params)) if params else "")
                return cls(
                    "postgres",
                    database,
                    {"dsn": dsn, "host": location, "port": u.port or 5432},
                    schema or "public",
                )
            else:
                spec = mysql_spec(raw)
            if schema:
                raise Blocked("只有 PostgreSQL 可以指定 schema。")
            return spec
        except (ValueError, OSError):
            raise Blocked("连接格式无效，请核对路径、地址、端口和库名。") from None


def mysql_spec(raw: str) -> Connection:
    if raw.startswith(("mysql://", "mysql+pymysql://", "mariadb://")):
        uri = urlsplit(raw)
        options = {
            "user": unquote(uri.username or ""),
            "password": unquote(uri.password or ""),
            "host": uri.hostname,
            "port": uri.port or 3306,
        }
        query, database = uri.query, unquote(uri.path.lstrip("/"))
    else:
        matched = re.fullmatch(r"([^:@]+)(?::(.*))?@(unix|tcp|tcp4|tcp6)\(([^)]+)\)/([^?]+)(?:\?(.*))?", raw)
        if not matched:
            raise Blocked("连接串应使用 sqlite:、Go MySQL DSN 或 postgresql:// 格式。")
        user, password, protocol, address, db, query = matched.groups()
        database = unquote(db)
        options = {"user": user, "password": password or ""}
        if protocol == "unix":
            options["unix_socket"] = address
        else:
            server = urlsplit("//" + address)
            if server.path or server.username or server.query or server.fragment:
                raise Blocked("MySQL 地址无效。")
            options.update(host=server.hostname, port=server.port or 3306)
    if not database or not options["user"] or not (options.get("host") or options.get("unix_socket")):
        raise Blocked("MySQL 连接缺少用户、服务器或库名。")
    for name, value in parse_qsl(query or "", keep_blank_values=True, strict_parsing=True):
        if name.lower() == "tls" and value.lower() == "true":
            options.update(ssl_verify_cert=True, ssl_verify_identity=True)
        elif value.lower() not in {
            "charset": {"utf8mb4", "utf-8"},
            "parsetime": {"true"},
            "loc": {"local", "utc", "asia/shanghai"},
            "tls": {"false"},
        }.get(name.lower(), set()):
            raise Blocked("MySQL 连接包含不支持的参数，未降级 TLS 或忽略设置。")
        elif name.lower() == "loc" and value.lower() == "utc":
            options["clock"] = "+00:00"
    return Connection("mysql", database, options)


class Database:
    def __init__(self, spec: Connection, raw):
        self.spec = spec
        self.raw = raw
        self.kind = spec.driver
        self.version = ""
        self.charset = "UTF-8"
        self.collation = ""
        self.param = "?" if spec.driver == "sqlite" else "%s"
        self.quote = quote_mysql if spec.driver == "mysql" else quote_sqlite

    def info(self):
        return {
            "driver": self.kind,
            "location": self.spec.location(),
            "version": self.version,
            "charset": self.charset,
            "collation": self.collation,
        }

    def run(self, sql, values=()):
        with closing(self.raw.cursor()) as cur:
            cur.execute(sql, values) if values else cur.execute(sql)
            return cur.fetchall() if cur.description else []

    def scalar(self, sql, values=()):
        rows = self.run(sql, values)
        return rows[0][0] if rows else None

    @contextmanager
    def stream(self, sql):
        if self.spec.driver == "mysql":
            cur = self.raw.cursor(dependency("pymysql").cursors.SSCursor)
        elif self.spec.driver == "postgres":
            cur = self.raw.cursor(name="tiku_stream")
        else:
            cur = self.raw.cursor()
        with closing(cur):
            cur.execute(sql)
            yield cur

    def init(self, readonly):
        if self.kind == "sqlite":
            self.version = sqlite3.sqlite_version
            if readonly:
                self.run("PRAGMA query_only=ON")
            self.run("BEGIN" if readonly else "BEGIN IMMEDIATE")
        elif self.kind == "postgres":
            self.version = self.scalar("SHOW server_version")
            self.charset, self.collation = self.run(
                "SELECT pg_encoding_to_char(encoding), datcollate FROM pg_database WHERE datname=current_database()"
            )[0]
            if self.charset != "UTF8":
                raise Blocked("PostgreSQL 业务库需要 UTF8 编码。")
            self.run("SET TIME ZONE 'UTC'")
            if self.scalar("SELECT current_database()") != self.spec.database:
                raise Blocked("PostgreSQL 当前库与连接串不一致。")
            if not self.scalar("SELECT has_schema_privilege(%s, 'USAGE')", (self.spec.schema,)):
                raise Blocked("指定的 PostgreSQL schema 不存在或没有访问权限。")
            self.run("SET search_path TO " + self.quote(self.spec.schema))
            if self.scalar("SELECT current_schema()") != self.spec.schema:
                raise Blocked("PostgreSQL schema 核对失败。")
            self.run("BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY" if readonly else "BEGIN")
        else:
            self.version, self.charset, self.collation = self.run(
                "SELECT VERSION(), @@character_set_database, @@collation_database"
            )[0]
            if self.scalar("SELECT DATABASE()") != self.spec.database:
                raise Blocked("MySQL 当前库与连接串不一致。")
            if self.charset != "utf8mb4":
                raise Blocked("MySQL / MariaDB 业务库需要 utf8mb4 字符集。")
            if "mariadb" in self.version.lower():
                self.kind = "mariadb"
            self.run("SET SESSION time_zone = %s", (self.spec.options.get("clock", "+08:00"),))
            if readonly:
                self.run("SET SESSION TRANSACTION ISOLATION LEVEL REPEATABLE READ")
                self.run("START TRANSACTION WITH CONSISTENT SNAPSHOT, READ ONLY")
            else:
                modes = set(self.scalar("SELECT @@SESSION.sql_mode").split(","))
                modes -= {"", "NO_BACKSLASH_ESCAPES", "ALLOW_INVALID_DATES"}
                modes.update({"STRICT_ALL_TABLES", "NO_AUTO_VALUE_ON_ZERO"})
                self.run("SET SESSION sql_mode = %s", (",".join(sorted(modes)),))
                if not modes.issubset(self.scalar("SELECT @@SESSION.sql_mode").split(",")):
                    raise Blocked("MySQL 无法启用严格写入或保留零主键。")
                self.run("START TRANSACTION")

    def finish(self, commit=False):
        if self.kind == "postgres":
            self.run("COMMIT" if commit else "ROLLBACK")
        else:
            self.raw.commit() if commit else self.raw.rollback()


@contextmanager
def connect(spec: Connection, *, readonly=True, install=False):
    try:
        if spec.driver == "sqlite":
            if not readonly and spec.options.get("mode") == "ro":
                raise Blocked("只读 SQLite 连接禁止写入。")
            path = Path(spec.database)
            if not path.is_file():
                raise Blocked("SQLite 文件不存在，未创建新数据库。")
            raw = sqlite3.connect(path.resolve().as_uri() + ("?mode=ro" if readonly else "?mode=rw"), uri=True)
        elif spec.driver == "mysql":
            opts = {k: v for k, v in spec.options.items() if k != "clock"}
            raw = dependency("pymysql", install).connect(
                **opts, database=spec.database, charset="utf8mb4", autocommit=True, connect_timeout=10
            )
        else:
            raw = dependency("psycopg", install).connect(
                spec.options["dsn"], autocommit=True, connect_timeout=10
            )
    except Blocked:
        raise
    except Exception as exc:
        raise Blocked(f"{spec.driver} 连接失败，请核对主机、库名、账号和证书。({type(exc).__name__})") from None
    with closing(raw):
        db = Database(spec, raw)
        try:
            db.init(readonly)
        except Blocked:
            raise
        except Exception as exc:
            raise Blocked(f"无法建立数据库会话，请核对数据库权限和 schema。({type(exc).__name__})") from None
        yield db
