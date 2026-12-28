import {
  DEFAULT_AI_STAGED_TOKEN_MULTIPLIER_POINTS,
} from './aiSearchModelHelpers.mjs';
import {
  getStagedMultiplierPointsError,
} from './aiStagedMultiplierHelpers.mjs';

export const AI_BILLING_STRATEGY_DISABLED = 'disabled';
export const AI_BILLING_STRATEGY_STAGED = 'staged';
export const AI_BILLING_STRATEGY_PROGRESSIVE = 'progressive';

export const AI_BILLING_STRATEGIES = Object.freeze([
  AI_BILLING_STRATEGY_DISABLED,
  AI_BILLING_STRATEGY_STAGED,
  AI_BILLING_STRATEGY_PROGRESSIVE,
]);

export const DEFAULT_AI_PROGRESSIVE_BILLING_CONFIG = Object.freeze({
  minFee: 0.022,
  tiers: Object.freeze([
    Object.freeze({ baseAmount: 0, marginalMultiplier: 2.15 }),
    Object.freeze({ baseAmount: 0.003, marginalMultiplier: 0.6 }),
    Object.freeze({ baseAmount: 0.012, marginalMultiplier: 0.55 }),
    Object.freeze({ baseAmount: 0.03, marginalMultiplier: 0.5 }),
    Object.freeze({ baseAmount: 0.06, marginalMultiplier: 0.4 }),
    Object.freeze({ baseAmount: 0.12, marginalMultiplier: 0.35 }),
    Object.freeze({ baseAmount: 0.2, marginalMultiplier: 0.3 }),
  ]),
});

const MAX_PROGRESSIVE_VALUE = 1_000_000;

function isFiniteNumberInput(value) {
  if (typeof value === 'number') {
    return Number.isFinite(value);
  }
  if (typeof value === 'string' && value.trim() !== '') {
    return Number.isFinite(Number(value));
  }
  return false;
}

export function roundMoneyValue(value) {
  if (!Number.isFinite(value)) return 0;
  return Math.round(value * 1_000_000) / 1_000_000;
}

export function resolveAIBillingStrategy(data) {
  const raw = String(data?.aiBillingStrategy || '').trim().toLowerCase();
  if (AI_BILLING_STRATEGIES.includes(raw)) {
    return raw;
  }
  return data?.enableAIStagedTokenBilling
    ? AI_BILLING_STRATEGY_STAGED
    : AI_BILLING_STRATEGY_DISABLED;
}

export function cloneProgressiveBillingConfig(config) {
  const sourceTiers = Array.isArray(config?.tiers) && config.tiers.length
    ? config.tiers
    : DEFAULT_AI_PROGRESSIVE_BILLING_CONFIG.tiers;
  const minFee = isFiniteNumberInput(config?.minFee)
    ? roundMoneyValue(Number(config.minFee))
    : DEFAULT_AI_PROGRESSIVE_BILLING_CONFIG.minFee;
  return {
    minFee,
    tiers: sourceTiers.map(tier => ({
      baseAmount: isFiniteNumberInput(tier?.baseAmount) ? roundMoneyValue(Number(tier.baseAmount)) : 0,
      marginalMultiplier: isFiniteNumberInput(tier?.marginalMultiplier) ? roundMoneyValue(Number(tier.marginalMultiplier)) : 1,
    })),
  };
}

export function getProgressiveBillingConfigError(config) {
  if (!config || typeof config !== 'object' || Array.isArray(config)) {
    return '保底分段累进配置格式无效';
  }
  if (!isFiniteNumberInput(config.minFee)) {
    return '保底起步价必须是大于或等于 0 的有限数值';
  }
  const minFee = Number(config.minFee);
  if (minFee < 0 || minFee > MAX_PROGRESSIVE_VALUE) {
    return '保底起步价必须在 0 至 1000000 元之间';
  }
  if (!Array.isArray(config.tiers) || config.tiers.length < 1) {
    return '分段边际累进配置至少需要保留首个 0 元基础费档位';
  }
  let previousBase = -1;
  let previousMultiplier = null;
  for (let index = 0; index < config.tiers.length; index += 1) {
    const tier = config.tiers[index];
    if (!isFiniteNumberInput(tier?.baseAmount)) {
      return `第 ${index + 1} 档起始基础费必须是大于或等于 0 的有限数值`;
    }
    if (!isFiniteNumberInput(tier?.marginalMultiplier)) {
      return `第 ${index + 1} 档边际倍率必须是大于 0 的有限数值`;
    }
    const rawBase = Number(tier.baseAmount);
    const rawMult = Number(tier.marginalMultiplier);
    if (rawBase < 0 || rawBase > MAX_PROGRESSIVE_VALUE) {
      return `第 ${index + 1} 档起始基础费必须在 0 至 1000000 元之间`;
    }
    if (rawMult <= 0 || rawMult > MAX_PROGRESSIVE_VALUE) {
      return `第 ${index + 1} 档边际倍率必须大于 0 且不超过 1000000`;
    }
    const baseAmount = roundMoneyValue(rawBase);
    const marginalMultiplier = roundMoneyValue(rawMult);
    if (marginalMultiplier <= 0) {
      return `第 ${index + 1} 档边际倍率按 6 位精度舍入后必须大于 0`;
    }
    if (index === 0 && baseAmount !== 0) {
      return '首个档位的起始基础费必须为 0';
    }
    if (index > 0) {
      if (baseAmount <= previousBase) {
        return `第 ${index + 1} 档起始基础费必须严格递增（按 6 位小数计）`;
      }
      if (marginalMultiplier > previousMultiplier) {
        return `第 ${index + 1} 档边际倍率不能高于上一档，以保证大 Token 增速递减`;
      }
    }
    previousBase = baseAmount;
    previousMultiplier = marginalMultiplier;
  }
  return '';
}

export function insertProgressiveBillingTier(tiers) {
  const list = Array.isArray(tiers) && tiers.length
    ? tiers.map(tier => ({ baseAmount: Number(tier.baseAmount), marginalMultiplier: Number(tier.marginalMultiplier) }))
    : cloneProgressiveBillingConfig(DEFAULT_AI_PROGRESSIVE_BILLING_CONFIG).tiers;
  const last = list[list.length - 1];
  const lastBase = isFiniteNumberInput(last?.baseAmount) ? roundMoneyValue(Number(last.baseAmount)) : 0;
  const lastMult = isFiniteNumberInput(last?.marginalMultiplier) && Number(last.marginalMultiplier) > 0
    ? roundMoneyValue(Number(last.marginalMultiplier))
    : 0.3;
  const increment = lastBase <= 0 ? 0.003 : (lastBase < 0.01 ? 0.005 : (lastBase < 0.1 ? 0.03 : 0.1));
  const nextBase = roundMoneyValue(lastBase + increment);
  const nextMult = roundMoneyValue(Math.max(0.05, Math.min(lastMult, lastMult > 0.1 ? lastMult - 0.05 : lastMult)));
  return [...list, { baseAmount: nextBase, marginalMultiplier: nextMult }];
}

export function createProgressiveTierRowKey() {
  const keys = new WeakMap();
  let nextKey = 0;
  return tier => {
    if (!keys.has(tier)) keys.set(tier, `progressive-tier-${nextKey++}`);
    return keys.get(tier);
  };
}

export function calculateProgressiveAmount(baseAmount, config) {
  if (!Number.isFinite(baseAmount) || baseAmount <= 0) return 0;
  const minFee = isFiniteNumberInput(config?.minFee) ? roundMoneyValue(Number(config.minFee)) : 0;
  const tiers = Array.isArray(config?.tiers) && config.tiers.length
    ? config.tiers
    : DEFAULT_AI_PROGRESSIVE_BILLING_CONFIG.tiers;
  let progressiveAmount = 0;
  for (let i = 0; i < tiers.length; i += 1) {
    const start = isFiniteNumberInput(tiers[i]?.baseAmount) ? roundMoneyValue(Number(tiers[i].baseAmount)) : 0;
    const mult = isFiniteNumberInput(tiers[i]?.marginalMultiplier) ? roundMoneyValue(Number(tiers[i].marginalMultiplier)) : 0;
    if (baseAmount <= start) break;
    const upper = i + 1 < tiers.length && isFiniteNumberInput(tiers[i + 1]?.baseAmount)
      ? roundMoneyValue(Number(tiers[i + 1].baseAmount))
      : Infinity;
    const slice = Math.min(baseAmount, upper) - start;
    if (slice > 0) progressiveAmount += slice * mult;
  }
  return roundMoneyValue(minFee + progressiveAmount);
}

export function calculateProgressiveTierStartAmounts(config) {
  const tiers = Array.isArray(config?.tiers) ? config.tiers : [];
  const minFee = isFiniteNumberInput(config?.minFee) ? roundMoneyValue(Number(config.minFee)) : 0;
  return tiers.map((tier, index) => {
    if (index === 0) return minFee;
    const base = isFiniteNumberInput(tier?.baseAmount) ? roundMoneyValue(Number(tier.baseAmount)) : 0;
    return base <= 0 ? minFee : calculateProgressiveAmount(base, config);
  });
}

export function formatProgressivePreviewAmount(amount) {
  const value = Number(amount);
  if (!Number.isFinite(value)) return '-';
  return String(roundMoneyValue(value));
}

export function serializeAIBillingConfigJson(formState) {
  const strategy = resolveAIBillingStrategy(formState);
  if (strategy === AI_BILLING_STRATEGY_PROGRESSIVE) {
    const progressive = cloneProgressiveBillingConfig(formState?.progressiveBillingConfig);
    return JSON.stringify({
      aiBillingStrategy: AI_BILLING_STRATEGY_PROGRESSIVE,
      progressiveBillingConfig: progressive,
    }, null, 2);
  }
  if (strategy === AI_BILLING_STRATEGY_STAGED) {
    const points = Array.isArray(formState?.stagedTokenMultiplierPoints) && formState.stagedTokenMultiplierPoints.length
      ? formState.stagedTokenMultiplierPoints
      : DEFAULT_AI_STAGED_TOKEN_MULTIPLIER_POINTS;
    return JSON.stringify({
      aiBillingStrategy: AI_BILLING_STRATEGY_STAGED,
      smoothAIStagedTokenMultiplier: !!formState?.smoothAIStagedTokenMultiplier,
      stagedTokenMultiplierPoints: points.map(point => ({
        tokens: String(point?.tokens ?? 0),
        multiplier: Number(point?.multiplier ?? 1),
      })),
    }, null, 2);
  }
  return JSON.stringify({
    aiBillingStrategy: AI_BILLING_STRATEGY_DISABLED,
  }, null, 2);
}

export function parseAIBillingConfigJson(rawText, currentState = {}) {
  const trimmed = String(rawText || '').trim();
  if (!trimmed) {
    return { ok: false, error: 'JSON 配置不能为空' };
  }
  let parsed;
  try {
    parsed = JSON.parse(trimmed);
  } catch (error) {
    return { ok: false, error: `JSON 语法错误：${error?.message || '请检查引号、逗号或括号'}` };
  }

  // 兼容直接粘贴阶段倍率节点数组 [{"tokens":"0","multiplier":...}]
  if (Array.isArray(parsed)) {
    const stagedError = getStagedMultiplierPointsError(parsed);
    if (stagedError) {
      return { ok: false, error: stagedError };
    }
    return {
      ok: true,
      patch: {
        aiBillingStrategy: AI_BILLING_STRATEGY_STAGED,
        enableAIStagedTokenBilling: true,
        stagedTokenMultiplierPoints: parsed.map(point => ({
          tokens: String(point.tokens ?? 0).trim(),
          multiplier: Number(point.multiplier),
        })),
      },
    };
  }

  if (!parsed || typeof parsed !== 'object') {
    return { ok: false, error: 'JSON 顶层必须是对象或阶段倍率节点数组' };
  }

  // 兼容直接粘贴纯方案 B 对象 {"minFee": 0.022, "tiers": [...]}
  if (
    !Object.prototype.hasOwnProperty.call(parsed, 'aiBillingStrategy')
    && (Object.prototype.hasOwnProperty.call(parsed, 'minFee') || Object.prototype.hasOwnProperty.call(parsed, 'tiers'))
  ) {
    const progError = getProgressiveBillingConfigError(parsed);
    if (progError) {
      return { ok: false, error: progError };
    }
    return {
      ok: true,
      patch: {
        aiBillingStrategy: AI_BILLING_STRATEGY_PROGRESSIVE,
        enableAIStagedTokenBilling: false,
        progressiveBillingConfig: cloneProgressiveBillingConfig(parsed),
      },
    };
  }

  let strategy;
  if (Object.prototype.hasOwnProperty.call(parsed, 'aiBillingStrategy')) {
    const normalized = String(parsed.aiBillingStrategy || '').trim().toLowerCase();
    if (!AI_BILLING_STRATEGIES.includes(normalized)) {
      return { ok: false, error: 'aiBillingStrategy 必须为 disabled、staged 或 progressive' };
    }
    strategy = normalized;
  } else if (Object.prototype.hasOwnProperty.call(parsed, 'progressiveBillingConfig')) {
    strategy = AI_BILLING_STRATEGY_PROGRESSIVE;
  } else if (
    Object.prototype.hasOwnProperty.call(parsed, 'stagedTokenMultiplierPoints')
    || Object.prototype.hasOwnProperty.call(parsed, 'enableAIStagedTokenBilling')
  ) {
    strategy = parsed.enableAIStagedTokenBilling === false
      ? AI_BILLING_STRATEGY_DISABLED
      : AI_BILLING_STRATEGY_STAGED;
  } else {
    return { ok: false, error: 'JSON 中未包含可识别的计费策略字段（需提供 aiBillingStrategy、progressiveBillingConfig 或 stagedTokenMultiplierPoints）' };
  }

  const patch = {
    aiBillingStrategy: strategy,
    enableAIStagedTokenBilling: strategy === AI_BILLING_STRATEGY_STAGED,
  };

  if (Object.prototype.hasOwnProperty.call(parsed, 'progressiveBillingConfig')) {
    const progError = getProgressiveBillingConfigError(parsed.progressiveBillingConfig);
    if (progError) {
      return { ok: false, error: progError };
    }
    patch.progressiveBillingConfig = cloneProgressiveBillingConfig(parsed.progressiveBillingConfig);
  } else if (strategy === AI_BILLING_STRATEGY_PROGRESSIVE) {
    const fallbackProg = currentState?.progressiveBillingConfig || DEFAULT_AI_PROGRESSIVE_BILLING_CONFIG;
    const progError = getProgressiveBillingConfigError(fallbackProg);
    if (progError) {
      return { ok: false, error: progError };
    }
    patch.progressiveBillingConfig = cloneProgressiveBillingConfig(fallbackProg);
  }

  if (Object.prototype.hasOwnProperty.call(parsed, 'smoothAIStagedTokenMultiplier')) {
    if (typeof parsed.smoothAIStagedTokenMultiplier !== 'boolean') {
      return { ok: false, error: 'smoothAIStagedTokenMultiplier 必须是布尔值' };
    }
    patch.smoothAIStagedTokenMultiplier = parsed.smoothAIStagedTokenMultiplier;
  }

  if (Object.prototype.hasOwnProperty.call(parsed, 'stagedTokenMultiplierPoints')) {
    const stagedError = getStagedMultiplierPointsError(parsed.stagedTokenMultiplierPoints);
    if (stagedError) {
      return { ok: false, error: stagedError };
    }
    patch.stagedTokenMultiplierPoints = parsed.stagedTokenMultiplierPoints.map(point => ({
      tokens: String(point.tokens ?? 0).trim(),
      multiplier: Number(point.multiplier),
    }));
  }

  return { ok: true, patch };
}
