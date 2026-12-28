import test from 'node:test'
import assert from 'node:assert/strict'

import {
  BADGE_DISPLAY_MODE_AMOUNT,
  BADGE_DISPLAY_MODE_INHERIT,
  BADGE_DISPLAY_MODE_PERCENT,
  DEFAULT_RECHARGE_QUICK_AMOUNTS,
  buildQuickAmountItemsFromTiers,
  buildQuickAmountTooltip,
  buildRechargeQuickAmountOptions,
  defaultRechargeQuickAmountsConfig,
  formatCompactNumber,
  formatQuickBonusBadgeText,
  normalizeRechargeQuickAmountsConfig,
  normalizeServerRechargeQuickAmountOptions,
  selectMatchedPromotionTier,
  validateRechargeQuickAmountsConfig,
} from './rechargeQuickAmountsHelpers.mjs'

test('formatCompactNumber and formatQuickBonusBadgeText produce clean percent and amount labels', () => {
  assert.equal(formatCompactNumber(50, 2), '50')
  assert.equal(formatCompactNumber(12.5, 2), '12.5')
  assert.equal(formatCompactNumber(8.80, 2), '8.8')
  assert.equal(formatQuickBonusBadgeText(BADGE_DISPLAY_MODE_PERCENT, 0.5, 50), '赠送 50%')
  assert.equal(formatQuickBonusBadgeText(BADGE_DISPLAY_MODE_PERCENT, 0.125, 12.5), '赠送 12.5%')
  assert.equal(formatQuickBonusBadgeText(BADGE_DISPLAY_MODE_AMOUNT, 0.5, 10), '赠送 10元')
  assert.equal(formatQuickBonusBadgeText(BADGE_DISPLAY_MODE_AMOUNT, 0.1, 8.8), '赠送 8.8元')
  assert.equal(formatQuickBonusBadgeText(BADGE_DISPLAY_MODE_AMOUNT, 0.0001, 0.001), '赠送 0.001元')
  assert.equal(formatQuickBonusBadgeText(BADGE_DISPLAY_MODE_PERCENT, 0, 0), '')
})

test('buildRechargeQuickAmountOptions links with promotion tiers and honors global & item toggles', () => {
  const tiers = [
    { threshold: 20, ratePercent: 50, enabled: true },
    { threshold: 100, ratePercent: 20, enabled: true },
    { threshold: 500, ratePercent: 80, enabled: false },
  ]
  const cfg = {
    showBonusBadge: true,
    badgeDisplayMode: BADGE_DISPLAY_MODE_PERCENT,
    items: [
      { amount: 10, showBonusBadge: true, badgeDisplayMode: BADGE_DISPLAY_MODE_INHERIT },
      { amount: 20, showBonusBadge: true, badgeDisplayMode: BADGE_DISPLAY_MODE_AMOUNT },
      { amount: 50, showBonusBadge: false, badgeDisplayMode: BADGE_DISPLAY_MODE_INHERIT },
      { amount: 500, showBonusBadge: true, badgeDisplayMode: BADGE_DISPLAY_MODE_INHERIT },
    ],
  }
  const options = buildRechargeQuickAmountOptions(cfg, tiers)
  assert.equal(options.length, 4)
  // 10 未命中档位
  assert.equal(options[0].matchedTier, false)
  assert.equal(options[0].showBonusBadge, false)
  assert.equal(options[0].badgeText, '')
  // 20 命中 20 档（50%，送 10 元），覆盖为按金额显示
  assert.equal(options[1].matchedTier, true)
  assert.equal(options[1].showBonusBadge, true)
  assert.equal(options[1].badgeText, '赠送 10元')
  assert.equal(options[1].giftAmount, 10)
  // 50 单项关闭标签，仍保留命中信息
  assert.equal(options[2].matchedTier, true)
  assert.equal(options[2].showBonusBadge, false)
  assert.equal(options[2].badgeText, '')
  assert.equal(options[2].giftAmount, 25)
  // 500 不应命中停用的 500 档，而是命中 100 档（20%）
  assert.equal(options[3].matchedTier, true)
  assert.equal(options[3].tierThreshold, 100)
  assert.equal(options[3].badgeText, '赠送 20%')

  // 关闭全局开关隐藏所有角标
  const hidden = buildRechargeQuickAmountOptions({ ...cfg, showBonusBadge: false }, tiers)
  assert.equal(hidden.every(item => item.showBonusBadge === false && item.badgeText === ''), true)
})

test('normalizeRechargeQuickAmountsConfig distinguishes missing config from explicit empty items', () => {
  const fallback = normalizeRechargeQuickAmountsConfig(null)
  assert.deepEqual(fallback.items.map(item => item.amount), [...DEFAULT_RECHARGE_QUICK_AMOUNTS])

  const explicitEmpty = normalizeRechargeQuickAmountsConfig({
    showBonusBadge: true,
    badgeDisplayMode: BADGE_DISPLAY_MODE_AMOUNT,
    items: [],
  })
  assert.deepEqual(explicitEmpty.items, [])
  assert.equal(explicitEmpty.badgeDisplayMode, BADGE_DISPLAY_MODE_AMOUNT)

  const serverFallback = normalizeServerRechargeQuickAmountOptions(undefined, [])
  assert.deepEqual(serverFallback.map(item => item.amount), [...DEFAULT_RECHARGE_QUICK_AMOUNTS])
  assert.equal(serverFallback.every(item => !item.showBonusBadge), true)

  const serverExplicitEmpty = normalizeServerRechargeQuickAmountOptions([], [])
  assert.deepEqual(serverExplicitEmpty, [])
})

test('validateRechargeQuickAmountsConfig rejects invalid or duplicate items', () => {
  assert.equal(validateRechargeQuickAmountsConfig(defaultRechargeQuickAmountsConfig()).valid, true)
  assert.equal(
    validateRechargeQuickAmountsConfig({ showBonusBadge: true, badgeDisplayMode: BADGE_DISPLAY_MODE_PERCENT, items: [] }).valid,
    true,
  )
  const dup = validateRechargeQuickAmountsConfig({
    showBonusBadge: true,
    badgeDisplayMode: BADGE_DISPLAY_MODE_PERCENT,
    items: [
      { amount: 20, showBonusBadge: true, badgeDisplayMode: BADGE_DISPLAY_MODE_INHERIT },
      { amount: 20.00, showBonusBadge: false, badgeDisplayMode: BADGE_DISPLAY_MODE_INHERIT },
    ],
  })
  assert.equal(dup.valid, false)
  assert.match(dup.message, /重复/)

  const zero = validateRechargeQuickAmountsConfig({
    showBonusBadge: true,
    badgeDisplayMode: BADGE_DISPLAY_MODE_PERCENT,
    items: [{ amount: 0, showBonusBadge: true, badgeDisplayMode: BADGE_DISPLAY_MODE_INHERIT }],
  })
  assert.equal(zero.valid, false)
  assert.match(zero.message, /大于 0/)
})

test('buildQuickAmountItemsFromTiers extracts enabled thresholds sorted ascending and preserves preferences', () => {
  const tiers = [
    { threshold: 100, ratePercent: 50, enabled: true },
    { threshold: 20, ratePercent: 10, enabled: true },
    { threshold: 50, ratePercent: 20, enabled: false },
    { threshold: 0, ratePercent: 10, enabled: true },
  ]
  const existing = [
    { amount: 100, showBonusBadge: false, badgeDisplayMode: BADGE_DISPLAY_MODE_AMOUNT },
  ]
  const synced = buildQuickAmountItemsFromTiers(tiers, existing)
  assert.deepEqual(synced, [
    { amount: 20, showBonusBadge: true, badgeDisplayMode: BADGE_DISPLAY_MODE_INHERIT },
    { amount: 100, showBonusBadge: false, badgeDisplayMode: BADGE_DISPLAY_MODE_AMOUNT },
  ])
})

test('selectMatchedPromotionTier and buildQuickAmountTooltip reflect real matched tier details', () => {
  const match = selectMatchedPromotionTier([{ threshold: 50, rate: 0.2 }], 60)
  assert.deepEqual(match, { matched: true, threshold: 50, rate: 0.2, gift: 12 })

  const tip = buildQuickAmountTooltip({
    amount: 60,
    matchedTier: true,
    tierThreshold: 50,
    tierRate: 0.2,
    giftAmount: 12,
  })
  assert.match(tip, /充 ¥60.*满 ¥50.*20%.*赠送 ¥12/)
  assert.equal(buildQuickAmountTooltip({ amount: 10, matchedTier: false }), '快捷填入 ¥10')
})
