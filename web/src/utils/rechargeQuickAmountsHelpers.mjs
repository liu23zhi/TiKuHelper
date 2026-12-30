/**
 * 账户余额与充值 —— 快捷金额配置与「充值阶梯赠送档位」联动工具。
 *
 * 与后端 internal/service/recharge_quick_amounts.go 共用同一选档、舍入与文案口径：
 *   - 选档：取不高于实付金额的最高启用门槛，整笔按该档比例计算赠金（6 位小数舍入）。
 *   - 文案：
 *       percent → 「赠送 50%」（至多 4 位小数，去尾零）
 *       amount  → 「赠送 10元」（常规至多 2 位小数，极小赠金回退至 6 位，去尾零）
 *   - 显隐：仅当全局开关开启、单项开关开启且命中有效赠送档位（赠金 > 0）时，
 *           才在快捷按钮右上角显示爆炸 HOT 赠送标签。
 */

export const DEFAULT_RECHARGE_QUICK_AMOUNTS = Object.freeze([10, 20, 50, 100, 200, 500])
export const MAX_RECHARGE_QUICK_AMOUNTS = 20
export const MAX_RECHARGE_QUICK_AMOUNT_VALUE = 1000000
export const MAX_RECHARGE_QUICK_BADGE_TEXT_LENGTH = 24

export const BADGE_DISPLAY_MODE_PERCENT = 'percent'
export const BADGE_DISPLAY_MODE_AMOUNT = 'amount'
export const BADGE_DISPLAY_MODE_CUSTOM = 'custom'
export const BADGE_DISPLAY_MODE_INHERIT = 'inherit'

export function roundToDecimals(value, decimals = 2) {
  const num = Number(value)
  if (!Number.isFinite(num)) return 0
  const factor = 10 ** Math.max(0, decimals)
  const rounded = Math.round((num + Number.EPSILON) * factor) / factor
  return Object.is(rounded, -0) ? 0 : rounded
}

export function formatCompactNumber(value, maxDecimals = 2) {
  const num = Number(value)
  if (!Number.isFinite(num)) return '0'
  const decimals = Math.max(0, Math.floor(Number(maxDecimals) || 0))
  const rounded = roundToDecimals(num, decimals)
  if (rounded === 0) return '0'
  let text = rounded.toFixed(decimals)
  if (text.includes('.')) {
    text = text.replace(/0+$/, '').replace(/\.$/, '')
  }
  return text === '' || text === '-0' ? '0' : text
}

export function defaultRechargeQuickAmountsConfig() {
  return {
    showBonusBadge: true,
    badgeDisplayMode: BADGE_DISPLAY_MODE_PERCENT,
    items: DEFAULT_RECHARGE_QUICK_AMOUNTS.map(amount => ({
      amount,
      showBonusBadge: true,
      badgeDisplayMode: BADGE_DISPLAY_MODE_INHERIT,
      customBadgeText: '',
    })),
  }
}

export function normalizeBadgeDisplayMode(mode, fallback = BADGE_DISPLAY_MODE_PERCENT) {
  const value = String(mode ?? '').trim().toLowerCase()
  if (value === BADGE_DISPLAY_MODE_PERCENT || value === BADGE_DISPLAY_MODE_AMOUNT) return value
  return fallback
}

export function normalizeItemBadgeDisplayMode(mode) {
  const value = String(mode ?? '').trim().toLowerCase()
  if (
    value === BADGE_DISPLAY_MODE_INHERIT
    || value === BADGE_DISPLAY_MODE_PERCENT
    || value === BADGE_DISPLAY_MODE_AMOUNT
    || value === BADGE_DISPLAY_MODE_CUSTOM
  ) {
    return value
  }
  return BADGE_DISPLAY_MODE_INHERIT
}

export function normalizeOptionBadgeDisplayMode(mode, fallback = BADGE_DISPLAY_MODE_PERCENT) {
  const value = String(mode ?? '').trim().toLowerCase()
  if (
    value === BADGE_DISPLAY_MODE_PERCENT
    || value === BADGE_DISPLAY_MODE_AMOUNT
    || value === BADGE_DISPLAY_MODE_CUSTOM
  ) {
    return value
  }
  return fallback
}

function normalizeCustomBadgeText(value) {
  return typeof value === 'string' ? value.trim() : ''
}

/**
 * 归一化后端或草稿中的快捷金额配置。
 * 区分「未提供配置 → 回退默认六档」与「显式提供空数组 items: [] → 保留空列表」。
 */
export function normalizeRechargeQuickAmountsConfig(raw) {
  if (!raw || typeof raw !== 'object' || Array.isArray(raw)) {
    return defaultRechargeQuickAmountsConfig()
  }
  const showBonusBadge = typeof raw.showBonusBadge === 'boolean' ? raw.showBonusBadge : true
  const badgeDisplayMode = normalizeBadgeDisplayMode(raw.badgeDisplayMode, BADGE_DISPLAY_MODE_PERCENT)
  if (!Array.isArray(raw.items)) {
    return {
      showBonusBadge,
      badgeDisplayMode,
      items: defaultRechargeQuickAmountsConfig().items,
    }
  }
  const items = raw.items.map(item => {
    if (typeof item === 'number' || typeof item === 'string') {
      return {
        amount: roundToDecimals(Number(item), 2),
        showBonusBadge: true,
        badgeDisplayMode: BADGE_DISPLAY_MODE_INHERIT,
        customBadgeText: '',
      }
    }
    return {
      amount: roundToDecimals(Number(item?.amount ?? 0), 2),
      showBonusBadge: item?.showBonusBadge !== false,
      badgeDisplayMode: normalizeItemBadgeDisplayMode(item?.badgeDisplayMode),
      customBadgeText: normalizeCustomBadgeText(item?.customBadgeText),
    }
  })
  return { showBonusBadge, badgeDisplayMode, items }
}

/**
 * 校验管理员提交的快捷金额配置（与后端 NormalizeRechargeQuickAmountsConfig 同口径）。
 */
export function validateRechargeQuickAmountsConfig(raw) {
  const showBonusBadge = raw?.showBonusBadge !== false
  const rawDefaultMode = String(raw?.badgeDisplayMode ?? '').trim().toLowerCase() || BADGE_DISPLAY_MODE_PERCENT
  if (rawDefaultMode !== BADGE_DISPLAY_MODE_PERCENT && rawDefaultMode !== BADGE_DISPLAY_MODE_AMOUNT) {
    return { valid: false, message: '默认赠送标签格式仅支持按比例或按金额。', payload: null }
  }
  const rawItems = Array.isArray(raw?.items) ? raw.items : []
  if (rawItems.length > MAX_RECHARGE_QUICK_AMOUNTS) {
    return { valid: false, message: `快捷金额最多配置 ${MAX_RECHARGE_QUICK_AMOUNTS} 项。`, payload: null }
  }
  const seen = new Set()
  const items = []
  for (let index = 0; index < rawItems.length; index += 1) {
    const item = rawItems[index]
    const amount = Number(item?.amount)
    if (!Number.isFinite(amount) || amount <= 0) {
      return { valid: false, message: `第 ${index + 1} 项快捷金额必须是大于 0 的有效金额。`, payload: null }
    }
    if (amount > MAX_RECHARGE_QUICK_AMOUNT_VALUE) {
      return { valid: false, message: `第 ${index + 1} 项快捷金额不能超过 ${MAX_RECHARGE_QUICK_AMOUNT_VALUE} 元。`, payload: null }
    }
    const rounded = roundToDecimals(amount, 2)
    if (rounded <= 0) {
      return { valid: false, message: `第 ${index + 1} 项快捷金额按两位小数舍入后必须大于 0。`, payload: null }
    }
    const key = rounded.toFixed(2)
    if (seen.has(key)) {
      return { valid: false, message: `快捷金额 ¥${formatCompactNumber(rounded, 2)} 重复，请去除重复项。`, payload: null }
    }
    seen.add(key)

    const itemMode = String(item?.badgeDisplayMode ?? '').trim().toLowerCase() || BADGE_DISPLAY_MODE_INHERIT
    if (
      itemMode !== BADGE_DISPLAY_MODE_INHERIT
      && itemMode !== BADGE_DISPLAY_MODE_PERCENT
      && itemMode !== BADGE_DISPLAY_MODE_AMOUNT
      && itemMode !== BADGE_DISPLAY_MODE_CUSTOM
    ) {
      return { valid: false, message: `第 ${index + 1} 项标签格式无效。`, payload: null }
    }
    const customBadgeText = normalizeCustomBadgeText(item?.customBadgeText)
    if (/[\r\n\0]/.test(customBadgeText)) {
      return { valid: false, message: `第 ${index + 1} 项自定义标签不能包含换行或控制字符。`, payload: null }
    }
    if ([...customBadgeText].length > MAX_RECHARGE_QUICK_BADGE_TEXT_LENGTH) {
      return { valid: false, message: `第 ${index + 1} 项自定义标签不能超过 ${MAX_RECHARGE_QUICK_BADGE_TEXT_LENGTH} 个字符。`, payload: null }
    }
    const itemShowBadge = item?.showBonusBadge !== false
    if (itemMode === BADGE_DISPLAY_MODE_CUSTOM && itemShowBadge && !customBadgeText) {
      return { valid: false, message: `第 ${index + 1} 项已开启自定义标签，请填写自定义文本。`, payload: null }
    }
    items.push({
      amount: rounded,
      showBonusBadge: itemShowBadge,
      badgeDisplayMode: itemMode,
      customBadgeText,
    })
  }
  return {
    valid: true,
    message: '',
    payload: {
      showBonusBadge,
      badgeDisplayMode: rawDefaultMode,
      items,
    },
  }
}

export function formatQuickBonusBadgeText(mode, rate, gift) {
  const numericRate = Number(rate)
  const numericGift = Number(gift)
  if (!Number.isFinite(numericRate) || numericRate <= 0 || !Number.isFinite(numericGift) || numericGift <= 0) {
    return ''
  }
  if (mode === BADGE_DISPLAY_MODE_AMOUNT) {
    const rounded2 = roundToDecimals(numericGift, 2)
    if (rounded2 > 0) {
      return `赠送 ${formatCompactNumber(rounded2, 2)}元`
    }
    return `赠送 ${formatCompactNumber(numericGift, 6)}元`
  }
  return `赠送 ${formatCompactNumber(numericRate * 100, 4)}%`
}

function readTierRate(tier) {
  if (Number.isFinite(Number(tier?.rate))) return Number(tier.rate)
  if (Number.isFinite(Number(tier?.ratePercent))) return roundToDecimals(Number(tier.ratePercent) / 100, 6)
  return 0
}

/**
 * 按「充值阶梯赠送档位」规则为单笔实付金额选档（支持后端档位或管理端草稿行）。
 */
export function selectMatchedPromotionTier(tiers, paidAmount) {
  const paid = roundToDecimals(Number(paidAmount), 2)
  if (!Number.isFinite(paid) || paid <= 0 || !Array.isArray(tiers) || tiers.length === 0) {
    return { matched: false, threshold: 0, rate: 0, gift: 0 }
  }
  let selected = null
  for (const tier of tiers) {
    if (tier?.enabled === false) continue
    const threshold = roundToDecimals(Number(tier?.threshold), 2)
    const rate = roundToDecimals(readTierRate(tier), 6)
    if (!Number.isFinite(threshold) || threshold <= 0 || !Number.isFinite(rate) || rate <= 0) continue
    if (paid >= threshold && (!selected || threshold > selected.threshold)) {
      selected = { threshold, rate }
    }
  }
  if (!selected) {
    return { matched: false, threshold: 0, rate: 0, gift: 0 }
  }
  const gift = roundToDecimals(paid * selected.rate, 6)
  if (gift <= 0) {
    return { matched: false, threshold: 0, rate: 0, gift: 0 }
  }
  return {
    matched: true,
    threshold: selected.threshold,
    rate: selected.rate,
    gift,
  }
}

/**
 * 将快捷金额配置与赠送档位列表联动，生成供页面渲染的选项数组。
 */
export function buildRechargeQuickAmountOptions(config, tiers = []) {
  const normalized = normalizeRechargeQuickAmountsConfig(config)
  const options = []
  for (const item of normalized.items) {
    const amount = roundToDecimals(item.amount, 2)
    if (!Number.isFinite(amount) || amount <= 0) continue
    const effectiveMode = item.badgeDisplayMode === BADGE_DISPLAY_MODE_INHERIT
      ? normalized.badgeDisplayMode
      : item.badgeDisplayMode
    const match = selectMatchedPromotionTier(tiers, amount)
    let showBonusBadge = false
    let badgeText = ''
    if (normalized.showBonusBadge && item.showBonusBadge) {
      if (effectiveMode === BADGE_DISPLAY_MODE_CUSTOM) {
        const customText = normalizeCustomBadgeText(item.customBadgeText)
        if (customText) {
          showBonusBadge = true
          badgeText = customText
        }
      } else if (match.matched) {
        badgeText = formatQuickBonusBadgeText(effectiveMode, match.rate, match.gift)
        showBonusBadge = Boolean(badgeText)
      }
    }
    options.push({
      amount,
      showBonusBadge,
      badgeDisplayMode: effectiveMode,
      badgeText,
      matchedTier: match.matched,
      tierThreshold: match.threshold,
      tierRate: match.rate,
      giftAmount: match.gift,
    })
  }
  return options
}

/**
 * 解析 /api/user/info 返回的 rechargeQuickAmounts，同时兼容旧版缺省响应。
 */
export function normalizeServerRechargeQuickAmountOptions(rawOptions, promotionTiers = []) {
  if (!Array.isArray(rawOptions)) {
    return buildRechargeQuickAmountOptions(defaultRechargeQuickAmountsConfig(), promotionTiers)
  }
  const options = []
  for (const entry of rawOptions) {
    if (typeof entry === 'number' || typeof entry === 'string') {
      const amount = roundToDecimals(Number(entry), 2)
      if (amount > 0) {
        const [computed] = buildRechargeQuickAmountOptions(
          { showBonusBadge: true, badgeDisplayMode: BADGE_DISPLAY_MODE_PERCENT, items: [{ amount, showBonusBadge: true, badgeDisplayMode: BADGE_DISPLAY_MODE_INHERIT, customBadgeText: '' }] },
          promotionTiers,
        )
        if (computed) options.push(computed)
      }
      continue
    }
    const amount = roundToDecimals(Number(entry?.amount), 2)
    if (!Number.isFinite(amount) || amount <= 0) continue
    const matchedTier = Boolean(entry?.matchedTier)
    const tierThreshold = Number.isFinite(Number(entry?.tierThreshold)) ? Number(entry.tierThreshold) : 0
    const tierRate = Number.isFinite(Number(entry?.tierRate)) ? Number(entry.tierRate) : 0
    const giftAmount = Number.isFinite(Number(entry?.giftAmount)) ? Number(entry.giftAmount) : 0
    const badgeDisplayMode = normalizeOptionBadgeDisplayMode(entry?.badgeDisplayMode, BADGE_DISPLAY_MODE_PERCENT)
    const rawBadgeText = normalizeCustomBadgeText(entry?.badgeText)
    let showBonusBadge = false
    let badgeText = ''
    if (entry?.showBonusBadge) {
      if (badgeDisplayMode === BADGE_DISPLAY_MODE_CUSTOM) {
        if (rawBadgeText) {
          showBonusBadge = true
          badgeText = rawBadgeText
        }
      } else if (matchedTier && (rawBadgeText || (tierRate > 0 && giftAmount > 0))) {
        badgeText = rawBadgeText || formatQuickBonusBadgeText(badgeDisplayMode, tierRate, giftAmount)
        showBonusBadge = Boolean(badgeText)
      }
    }
    options.push({
      amount,
      showBonusBadge,
      badgeDisplayMode,
      badgeText,
      matchedTier,
      tierThreshold,
      tierRate,
      giftAmount,
    })
  }
  return options
}

/**
 * 从当前启用的「充值阶梯赠送档位」一键生成快捷金额列表，保留已有同金额项的标签偏好。
 */
export function buildQuickAmountItemsFromTiers(tierRows, existingItems = []) {
  const existingByKey = new Map()
  if (Array.isArray(existingItems)) {
    for (const item of existingItems) {
      const rounded = roundToDecimals(Number(item?.amount), 2)
      if (rounded > 0) existingByKey.set(rounded.toFixed(2), item)
    }
  }
  const seen = new Set()
  const thresholds = []
  if (Array.isArray(tierRows)) {
    for (const tier of tierRows) {
      if (tier?.enabled === false) continue
      const threshold = roundToDecimals(Number(tier?.threshold), 2)
      const rate = readTierRate(tier)
      if (!Number.isFinite(threshold) || threshold <= 0 || !Number.isFinite(rate) || rate <= 0) continue
      const key = threshold.toFixed(2)
      if (seen.has(key)) continue
      seen.add(key)
      thresholds.push(threshold)
    }
  }
  thresholds.sort((a, b) => a - b)
  return thresholds.slice(0, MAX_RECHARGE_QUICK_AMOUNTS).map(amount => {
    const prev = existingByKey.get(amount.toFixed(2))
    return {
      amount,
      showBonusBadge: prev ? prev.showBonusBadge !== false : true,
      badgeDisplayMode: prev ? normalizeItemBadgeDisplayMode(prev.badgeDisplayMode) : BADGE_DISPLAY_MODE_INHERIT,
      customBadgeText: prev ? normalizeCustomBadgeText(prev.customBadgeText) : '',
    }
  })
}

export function buildQuickAmountTooltip(option) {
  const amountText = formatCompactNumber(option?.amount ?? 0, 2)
  if (option?.matchedTier && Number(option?.giftAmount) > 0) {
    const thresholdText = formatCompactNumber(option.tierThreshold, 2)
    const rateText = formatCompactNumber(Number(option.tierRate) * 100, 4)
    const giftText = formatCompactNumber(option.giftAmount, 2)
    return `充 ¥${amountText}，命中满 ¥${thresholdText}（${rateText}%）档位，预计赠送 ¥${giftText}`
  }
  return `快捷填入 ¥${amountText}`
}
