"""历史库中可明确识别的结构。所有目标定义和缺列的读值均来自仓库。"""

from dataclasses import dataclass, field, replace

from ..adapters.catalog import Table

# 两张表已退出 AutoMigrate。仅在源库有该表时保留，并校验完整定义。
ARCHIVES = {
    "ai_model_architectures": (
        """CREATE TABLE ai_model_architectures (
            id INTEGER PRIMARY KEY AUTOINCREMENT, name varchar(128) NOT NULL, model_name varchar(128),
            input_token_price decimal(18,8) NOT NULL DEFAULT 0, output_token_price decimal(18,8) NOT NULL DEFAULT 0,
            billing_multiplier decimal(18,4) NOT NULL DEFAULT 1, enabled real NOT NULL, sort bigint NOT NULL DEFAULT 0,
            remark varchar(255), created_at datetime, updated_at datetime)""",
        "CREATE INDEX idx_ai_model_architectures_model_name ON ai_model_architectures(model_name)",
    ),
    "location_cache": (
        """CREATE TABLE location_cache (
            kind varchar(16) NOT NULL, lookup_key varchar(255) NOT NULL, address varchar(255), raw_json longtext,
            fetched_at datetime NOT NULL, updated_at datetime, PRIMARY KEY(kind, lookup_key))""",
        "CREATE INDEX idx_location_cache_fetched_at ON location_cache(fetched_at)",
    ),
}

WIDE_ID_TABLES = {
    "access_tokens",
    "ai_model_prices",
    "ai_search_configs",
    "billing_records",
    "captcha_challenges",
    "captcha_tokens",
    "logs",
    "payment_methods",
    "price_rules",
    "recharge_orders",
    "search_account_configs",
    "sms_verification_codes",
    "system_settings",
    "tiku",
    "users",
}

# 脚本续用上线前，这三个字段和关联索引均不存在。拒绝不完整的升级。
SCRIPT_DEFAULTS = {
    "user_scripts": {"short_entry_disabled": "FALSE"},
    "script_activation_entitlements": {"archived_script_id": "NULL", "archived_script_name": "''"},
}

# T24 脚本参数契约与内嵌能力清单上线前，这四个字段均不存在。拒绝不完整的升级。
SCRIPT_CONTRACT_DEFAULTS = {
    "script_versions": {
        "options_schema": "0",
        "capabilities_json": "NULL",
        "capabilities_sha256": "''",
    },
    "user_scripts": {"parameters_schema": "0"},
}

# 仅允许源缺少这些已知的普通索引，目标必须完整。同名错误定义仍由 mismatches 拒绝。
READ_INDEXES = {
    "idx_billing_records_user_request_type_id",
    "idx_billing_records_created_id",
    "idx_billing_records_user_hidden_id",
    "idx_logs_action_id",
    "idx_logs_module_id",
    "idx_logs_user_id_id",
    "idx_location_cache_kind_fetched",
    "idx_tiku_deleted_id",
    "idx_access_tokens_script_id_id",
    "idx_access_tokens_user_script_id_id",
    "idx_script_run_sessions_script_id_id",
    "idx_sensitive_word_cache_checked_hash",
    "idx_user_scripts_agreement_release_id",
    "idx_user_scripts_deleted_id",
    "idx_user_scripts_user_deleted_id",
}


@dataclass
class SourcePlan:
    tables: dict[str, Table]
    defaults: dict[str, dict[str, str]] = field(default_factory=dict)
    wide_ids: set[str] = field(default_factory=set)
    missing_indexes: list[str] = field(default_factory=list)

    def report(self):
        return {
            "historicalTables": sorted(self.tables.keys() & ARCHIVES.keys()),
            "wideIds": sorted(self.wide_ids),
            "defaultedColumns": [f"{t}.{c}" for t, cols in self.defaults.items() for c in cols],
            "addedIndexes": sorted(self.missing_indexes),
        }


def layouts(actual, baseline, archives, wide_ids):
    """从固定清单派生本次目标和源端校验清单，不修改缓存，也不采用源端 DDL。"""
    tables = baseline.copy()
    tables.update({t: spec for t, spec in archives.items() if t in actual})
    plan = SourcePlan(tables, wide_ids=wide_ids)
    for name in wide_ids:
        spec = tables[name]
        columns = {**spec.columns, "id": replace(spec.columns["id"], sqltype="bigint")}
        tables[name] = replace(spec, columns=columns)

    if all(
        t in actual and not (cols.keys() & actual[t].columns.keys()) for t, cols in SCRIPT_DEFAULTS.items()
    ):
        for t, cols in SCRIPT_DEFAULTS.items():
            plan.defaults[t] = {**plan.defaults.get(t, {}), **cols}

    if all(
        t in actual and not (cols.keys() & actual[t].columns.keys())
        for t, cols in SCRIPT_CONTRACT_DEFAULTS.items()
    ):
        for t, cols in SCRIPT_CONTRACT_DEFAULTS.items():
            plan.defaults[t] = {**plan.defaults.get(t, {}), **cols}

    # 流式上传之前只有一次性提交的完整日志。仅在旧源缺列时投影已定稿状态。
    if "client_run_logs" in actual and "in_progress" not in actual["client_run_logs"].columns:
        plan.defaults["client_run_logs"] = {**plan.defaults.get("client_run_logs", {}), "in_progress": "FALSE"}

    expected = tables.copy()
    for t in tables.keys() & actual.keys():
        spec = tables[t]
        missing = plan.defaults.get(t, {})
        indexes = spec.indexes.copy()
        for idx, (unique, columns) in spec.indexes.items():
            if (
                not unique
                and idx not in actual[t].indexes
                and (idx in READ_INDEXES or missing.keys() & set(columns))
            ):
                del indexes[idx]
                plan.missing_indexes.append(idx)
        expected[t] = replace(
            spec, columns={k: c for k, c in spec.columns.items() if k not in missing}, indexes=indexes
        )
    return plan, expected
