import assert from 'node:assert/strict'
import test from 'node:test'
import { buildAdminUserBalance } from './adminUserBalance.mjs'

test('admin wallet total includes each bucket exactly once, retaining large frozen decimals and debt', () => {
  assert.deepEqual(buildAdminUserBalance({
    balance: '-1.000001', giftBalance: 0.5, scriptEscrowBalance: '9999999999999.999999',
  }), {
    ordinary: '¥ -1.000001', gift: '¥ 0.5', frozen: '¥ 9999999999999.999999', total: '¥ 9999999999999.499998',
  })
})

test('admin wallet distinguishes confirmed zero from unavailable or invalid amounts', () => {
  const account = { balance: 0, giftBalance: 0, scriptEscrowBalance: '0.000000' }
  assert.equal(buildAdminUserBalance(account).total, '¥ 0')
  for (const scriptEscrowBalance of [undefined, '0', 0, '-0.000001', 'invalid']) {
    const display = buildAdminUserBalance({ ...account, scriptEscrowBalance })
    assert.deepEqual(display, { ordinary: '¥ 0', gift: '¥ 0', frozen: '—', total: '—' })
  }
})
