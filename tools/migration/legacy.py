"""只读预览选定的旧配置。仅写入新服务支持的缺失项，不读取环境变量中的旧设置。"""

from __future__ import annotations

import datetime as dt
import hashlib
import ipaddress
import json
import re
from pathlib import Path
from urllib.parse import urlsplit

from .adapters import Blocked, connect, dependency
from .transfer import clock

# Only the two complete, unmodified templates shipped in both old config.yaml
# files may be omitted. Never infer that a credential-bearing entry is a sample
# from its label and endpoint alone.
SAMPLES = (
    {
        "name": "样例接口 json 请求",
        "enable": False,
        "url": "http://lyck6.cn/scriptService/api/autoFreeAnswer",
        "method": "POST",
        "headers": [{"key": "Content-Type", "value": "application/json"}],
        "body": '{"question":"${question}"}',
        "answer": "result.answers.0.0",
    },
    {
        "name": "样例接口 表单请求",
        "enable": False,
        "url": "https://cx.icodef.com/wyn-nb?v=4",
        "method": "POST",
        "headers": [{"key": "Content-Type", "value": "application/x-www-form-urlencoded"}],
        "body": "question=${question}",
        "answer": "data",
    },
)


def read(path):
    if Path(path).stat().st_size > 4 * 1024 * 1024:
        raise Blocked("旧设置文件超过 4 MiB，请检查路径。")
    return Path(path).read_text(encoding="utf-8-sig")


def sites(entries):
    if not isinstance(entries, list):
        raise Blocked("siteHosts 应为精确主机列表。")
    result = {}
    for item in entries:
        if not isinstance(item, str) or re.search(r"""['"%/?#@\\\s]""", item.strip()):
            raise Blocked("siteHosts 仅接受精确主机名或 IP。")
        raw = item.strip().lower()
        if not raw:
            continue
        try:
            host = str(ipaddress.ip_address(raw))
        except ValueError:
            uri = urlsplit("https://" + raw)
            if not uri.hostname or uri.port == 0 or raw.endswith(":"):
                raise Blocked("siteHosts 主机名或端口无效。")
            host = uri.hostname.rstrip(".")
            try:
                host = str(ipaddress.ip_address(host))
            except ValueError:
                if len(host) > 253 or not all(
                    re.fullmatch(r"[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?", label) for label in host.split(".")
                ):
                    raise Blocked("siteHosts 不允许通配符或无效域名。")
        result[host] = None
    return list(result)


def proxies(text):
    addresses = {}
    for line in text.splitlines():
        line = line.partition("#")[0].partition("//")[0].strip()
        line = re.sub(r"^[-*]\s+", "", line)
        line = re.sub(
            r"^(?:trusted_?prox(?:ies|y)|proxies|proxy|ips?|set_real_ip_from|real_ip_from|allow|deny|from)(?:[:=]\s*|\s+)",
            "",
            line,
            flags=re.I,
        )
        if line.lower() == "none" and not addresses:
            continue
        for piece in re.split(r"[,;]", line):
            piece = piece.strip(" \t[]'\"")
            if not piece:
                continue
            value = piece.split()[0]
            try:
                if "%" in value:
                    raise ValueError
                if "-" in value:
                    start, end = map(ipaddress.IPv4Address, value.split("-"))
                    for block in ipaddress.summarize_address_range(start, end):
                        addresses[str(block)] = block
                else:
                    block = ipaddress.ip_network(value, strict=False)
                    if block.version == 6 and block.network_address.ipv4_mapped:
                        if block.prefixlen < 96:
                            raise ValueError
                        block = ipaddress.ip_network((block.network_address.ipv4_mapped, block.prefixlen - 96))
                    addresses[str(block) if "/" in value else str(block.network_address)] = block
            except (ValueError, TypeError):
                raise Blocked("代理名单中存在无效的 IP、CIDR 或地址段。") from None
    for family in (4, 6):
        if any(
            net.prefixlen == 0
            for net in ipaddress.collapse_addresses(b for b in addresses.values() if b.version == family)
        ):
            raise Blocked("代理名单不允许覆盖整个地址族。")
    return list(addresses)


def channel(row):
    label, url = row["name"].strip(), row["url"].strip()
    enabled = row.get("enable", False)
    if not isinstance(enabled, bool) or not label or len(label) > 128 or re.search(r"[\x00-\x1f]", label):
        raise Blocked("旧渠道名称或启用状态无效。")
    if not enabled and row in SAMPLES:
        return None
    u = urlsplit(url)
    if (
        u.scheme not in ("http", "https")
        or not u.hostname
        or u.username is not None
        or u.fragment
        or u.port == 0
        or len(u.netloc) > 480
        or re.search(r"[\s\\{}$%]", u.netloc)
    ):
        raise Blocked("旧渠道必须使用固定的 HTTP/HTTPS 地址。")
    try:
        ip = ipaddress.ip_address(u.hostname)
        private = not ip.is_global
    except ValueError:
        host = u.hostname.lower().rstrip(".")
        private = "." not in host or host.endswith((".internal", ".local", ".localhost", ".lan", ".home"))
    method = row.get("method", "GET").upper()
    answer = row["answer"].strip()
    headers = row.get("headers") or []
    if method not in {"GET", "POST"} or not answer or len(answer.encode()) > 512 or "@" in answer:
        raise Blocked("旧渠道的请求方法或答案路径无效。")
    for header in headers:
        key = header["key"]
        if (
            not re.fullmatch(r"[a-zA-Z0-9_-]+", key)
            or re.search(r"[\r\n\x00]", header["value"])
            or key.lower()
            in {
                "host",
                "content-length",
                "connection",
                "upgrade",
                "transfer-encoding",
                "proxy-authorization",
                "proxy-connection",
            }
        ):
            raise Blocked("旧渠道包含非法请求头。")
    body = row.get("body") or ""
    if not isinstance(body, str):
        raise Blocked("旧渠道正文必须是字符串。")
    template = {
        "url": url,
        "method": method,
        "headers": [{"key": h["key"], "value": h["value"]} for h in headers],
        "body": body,
        "answer": answer,
        "separator": "#",
    }
    encoded = json.dumps(template, ensure_ascii=False, separators=(",", ":"))
    if len(encoded.encode()) > 60000:
        raise Blocked("旧渠道请求模板超过 60000 字节。")
    provider = "custom_" + hashlib.sha256(label.encode()).hexdigest()[:32]
    return dict(
        provider=provider,
        token_key="",
        enabled=False,
        direct_enabled=enabled and not private,
        ai_call_enabled=False,
        flat_price=0,
        ai_flat_price=0,
        ai_max_calls_per_question=0,
        provider_label=label,
        custom_template=encoded,
        confirmed_origin="",
    )


def load_rows(yaml_path=None, proxy_path=None, install=False):
    if not yaml_path and not proxy_path:
        raise Blocked("请明确指定 --config 旧 YAML 或 --proxies 代理名单。")
    entries = []
    settings = {}
    channels = {}
    if yaml_path:
        yaml = dependency("yaml", install)
        try:
            config = yaml.safe_load(read(yaml_path)) or {}
            if not isinstance(config, dict):
                raise ValueError
            if "siteHosts" in config:
                settings["site_hosts"] = sites(config["siteHosts"])
            if "recordEmptyAnswer" in config:
                value = config["recordEmptyAnswer"]
                if not isinstance(value, bool):
                    raise Blocked("recordEmptyAnswer 应为 true 或 false。")
                settings["record_empty_answer"] = value
            for item in config.get("api") or []:
                row = channel(item)
                if row is None:
                    continue
                if row["provider"] in channels:
                    raise Blocked("旧配置中有同名自定义渠道，请核对后再导入。")
                channels[row["provider"]] = row
        except (KeyError, ValueError, TypeError, AttributeError, yaml.YAMLError):
            raise Blocked("旧 YAML 格式或渠道配置无效。") from None
    if proxy_path:
        settings["trusted_proxies"] = proxies(read(proxy_path))
    for name, value in settings.items():
        serialized = json.dumps(value, ensure_ascii=False)
        if len(serialized.encode()) > 65535:
            raise Blocked(f"{name} 内容过长。")
        entries.append(("system_settings", "key", {"key": name, "value": serialized, "remark": "从旧设置导入"}))
    entries.extend(("search_account_configs", "provider", row) for row in channels.values())
    return entries


def apply(target, entries, write=False, install=False):
    with connect(target, readonly=not write, install=install) as db:
        now = dt.datetime.now(clock(target))
        if target.driver == "mysql":
            now = now.replace(tzinfo=None)
        elif target.driver == "sqlite":
            now = now.isoformat(sep=" ")
        report = {"target": db.info(), "applied": write, "add": [], "skipped": [], "disabledChannels": 0}
        for table, column, values in entries:
            key = values[column]
            fields = {**values, "created_at": now, "updated_at": now}
            columns = ",".join(map(db.quote, fields))
            # Preview also checks the new columns exist, so a pre-upgrade DB cannot be partially updated.
            predicate, params = f"{db.quote(column)}={db.param}", (key,)
            if table == "search_account_configs":
                predicate += f" OR provider_label={db.param}"
                params += (values["provider_label"],)
            found = db.run(f"SELECT {columns} FROM {table} WHERE {predicate} LIMIT 1", params)
            if found:
                report["skipped"].append(key)
                continue
            if not values.get("direct_enabled", True):
                report["disabledChannels"] += 1
            report["add"].append(key)
            if write:
                marks = ",".join([db.param] * len(fields))
                db.run(f"INSERT INTO {table} ({columns}) VALUES ({marks})", tuple(fields.values()))
        if write:
            db.finish(commit=True)
        return report
