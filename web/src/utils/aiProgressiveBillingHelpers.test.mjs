import assert from 'node:assert/strict';
import test from 'node:test';
import {
  AI_BILLING_STRATEGY_DISABLED,
  AI_BILLING_STRATEGY_STAGED,
  AI_BILLING_STRATEGY_PROGRESSIVE,
  DEFAULT_AI_PROGRESSIVE_BILLING_CONFIG,
  resolveAIBillingStrategy,
  cloneProgressiveBillingConfig,
  getProgressiveBillingConfigError,
  insertProgressiveBillingTier,
  calculateProgressiveAmount,
  calculateProgressiveTierStartAmounts,
  serializeAIBillingConfigJson,
  parseAIBillingConfigJson,
} from './aiProgressiveBillingHelpers.mjs';

test('resolveAIBillingStrategy prefers explicit strategy and falls back cleanly for legacy payloads', () => {
  assert.equal(resolveAIBillingStrategy({ aiBillingStrategy: 'progressive', enableAIStagedTokenBilling: false }), AI_BILLING_STRATEGY_PROGRESSIVE);
  assert.equal(resolveAIBillingStrategy({ aiBillingStrategy: 'staged', enableAIStagedTokenBilling: false }), AI_BILLING_STRATEGY_STAGED);
  assert.equal(resolveAIBillingStrategy({ aiBillingStrategy: 'disabled', enableAIStagedTokenBilling: true }), AI_BILLING_STRATEGY_DISABLED);
  assert.equal(resolveAIBillingStrategy({ enableAIStagedTokenBilling: true }), AI_BILLING_STRATEGY_STAGED);
  assert.equal(resolveAIBillingStrategy({ enableAIStagedTokenBilling: false }), AI_BILLING_STRATEGY_DISABLED);
});

test('default Scheme B progressive config passes validation and matches historical checkpoints', () => {
  assert.equal(getProgressiveBillingConfigError(DEFAULT_AI_PROGRESSIVE_BILLING_CONFIG), '');
  assert.equal(calculateProgressiveAmount(0.000388, DEFAULT_AI_PROGRESSIVE_BILLING_CONFIG), 0.022834);
  assert.equal(calculateProgressiveAmount(0.003092, DEFAULT_AI_PROGRESSIVE_BILLING_CONFIG), 0.028505);
  assert.equal(calculateProgressiveAmount(0.011536, DEFAULT_AI_PROGRESSIVE_BILLING_CONFIG), 0.033572);
  assert.equal(calculateProgressiveAmount(0.295682, DEFAULT_AI_PROGRESSIVE_BILLING_CONFIG), 0.139455);
  assert.equal(calculateProgressiveAmount(0, DEFAULT_AI_PROGRESSIVE_BILLING_CONFIG), 0);

  const starts = calculateProgressiveTierStartAmounts(DEFAULT_AI_PROGRESSIVE_BILLING_CONFIG);
  assert.deepEqual(starts, [0.022, 0.02845, 0.03385, 0.04375, 0.05875, 0.08275, 0.11075]);
});

test('getProgressiveBillingConfigError rejects invalid floors, thresholds and non-decreasing/non-positive multipliers', () => {
  assert.match(getProgressiveBillingConfigError({ minFee: -0.01, tiers: [{ baseAmount: 0, marginalMultiplier: 1 }] }), /保底起步价/);
  assert.match(getProgressiveBillingConfigError({ minFee: 0.022, tiers: [] }), /至少需要保留/);
  assert.match(getProgressiveBillingConfigError({ minFee: 0.022, tiers: [{ baseAmount: 0.001, marginalMultiplier: 1 }] }), /首个档位/);
  assert.match(getProgressiveBillingConfigError({
    minFee: 0.022,
    tiers: [{ baseAmount: 0, marginalMultiplier: 2 }, { baseAmount: 0.003, marginalMultiplier: 1 }, { baseAmount: 0.003, marginalMultiplier: 0.5 }],
  }), /严格递增/);
  assert.match(getProgressiveBillingConfigError({
    minFee: 0.022,
    tiers: [{ baseAmount: 0, marginalMultiplier: 0 }],
  }), /大于 0/);
  assert.match(getProgressiveBillingConfigError({
    minFee: 0.022,
    tiers: [{ baseAmount: 0, marginalMultiplier: 0.6 }, { baseAmount: 0.003, marginalMultiplier: 0.8 }],
  }), /不能高于上一档/);
});

test('insertProgressiveBillingTier keeps tiers strictly increasing and valid', () => {
  const next = insertProgressiveBillingTier(DEFAULT_AI_PROGRESSIVE_BILLING_CONFIG.tiers);
  assert.equal(next.length, DEFAULT_AI_PROGRESSIVE_BILLING_CONFIG.tiers.length + 1);
  assert.equal(getProgressiveBillingConfigError({ minFee: 0.022, tiers: next }), '');
});

test('JSON serialization and parsing support bidirectional sync and compatible paste formats', () => {
  const formState = {
    aiBillingStrategy: AI_BILLING_STRATEGY_PROGRESSIVE,
    enableAIStagedTokenBilling: false,
    smoothAIStagedTokenMultiplier: true,
    stagedTokenMultiplierPoints: [{ tokens: '0', multiplier: 4 }, { tokens: '3000', multiplier: 2 }],
    progressiveBillingConfig: cloneProgressiveBillingConfig(DEFAULT_AI_PROGRESSIVE_BILLING_CONFIG),
  };

  // Canonical progressive round-trip
  const text = serializeAIBillingConfigJson(formState);
  const parsed = parseAIBillingConfigJson(text, formState);
  assert.equal(parsed.ok, true);
  assert.equal(parsed.patch.aiBillingStrategy, AI_BILLING_STRATEGY_PROGRESSIVE);
  assert.equal(parsed.patch.enableAIStagedTokenBilling, false);
  assert.deepEqual(parsed.patch.progressiveBillingConfig, cloneProgressiveBillingConfig(DEFAULT_AI_PROGRESSIVE_BILLING_CONFIG));

  // Bare progressive object paste
  const bareProg = parseAIBillingConfigJson(JSON.stringify({
    minFee: 0.025,
    tiers: [{ baseAmount: 0, marginalMultiplier: 1.8 }, { baseAmount: 0.005, marginalMultiplier: 0.5 }],
  }));
  assert.equal(bareProg.ok, true);
  assert.equal(bareProg.patch.aiBillingStrategy, AI_BILLING_STRATEGY_PROGRESSIVE);
  assert.equal(bareProg.patch.progressiveBillingConfig.minFee, 0.025);

  // Bare staged array paste
  const bareStaged = parseAIBillingConfigJson(JSON.stringify([
    { tokens: '0', multiplier: 9.45 },
    { tokens: '1450', multiplier: 9.45 },
    { tokens: '3000', multiplier: 5.04 },
  ]));
  assert.equal(bareStaged.ok, true);
  assert.equal(bareStaged.patch.aiBillingStrategy, AI_BILLING_STRATEGY_STAGED);
  assert.equal(bareStaged.patch.enableAIStagedTokenBilling, true);
  assert.equal(bareStaged.patch.stagedTokenMultiplierPoints.length, 3);

  // Invalid JSON syntax and invalid tier values rejected cleanly
  assert.equal(parseAIBillingConfigJson('{bad').ok, false);
  assert.equal(parseAIBillingConfigJson(JSON.stringify({ aiBillingStrategy: 'invalid' })).ok, false);
  assert.equal(parseAIBillingConfigJson(JSON.stringify({ minFee: -1, tiers: [{ baseAmount: 0, marginalMultiplier: 1 }] })).ok, false);
});
