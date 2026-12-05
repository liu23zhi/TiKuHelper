import { formatMoneyYuanWithSpace, MONEY_DECIMALS } from './moneyFormat.mjs'

const decimal = /^(-?)(\d{1,30})(?:\.(\d{1,6}))?$/
const fixedEscrow = /^\d{1,30}\.\d{6}$/

function micros(value, allowDebt = false) {
  if (typeof value === 'number' && Number.isFinite(value)) {
    value = decimal.test(String(value)) ? String(value) : value.toFixed(MONEY_DECIMALS)
  }
  const parts = typeof value === 'string' && decimal.exec(value)
  if (!parts || (!allowDebt && parts[1])) return null
  return BigInt(parts[1] + parts[2] + (parts[3] || '').padEnd(MONEY_DECIMALS, '0'))
}

function display(value) {
  if (value === null) return '—'
  const sign = value < 0n ? '-' : ''
  const digits = (value < 0n ? -value : value).toString().padStart(MONEY_DECIMALS + 1, '0')
  return formatMoneyYuanWithSpace(sign + digits.slice(0, -MONEY_DECIMALS) + '.' + digits.slice(-MONEY_DECIMALS))
}

export function buildAdminUserBalance(account) {
  const ordinary = micros(account?.balance, true)
  const gift = micros(account?.giftBalance)
  const rawFrozen = account?.scriptEscrowBalance
  const frozen = typeof rawFrozen === 'string' && fixedEscrow.test(rawFrozen) ? micros(rawFrozen) : null
  const total = ordinary === null || gift === null || frozen === null ? null : ordinary + gift + frozen
  return { ordinary: display(ordinary), gift: display(gift), frozen: display(frozen), total: display(total) }
}
