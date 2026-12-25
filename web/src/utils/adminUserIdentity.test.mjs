import test from 'node:test'
import assert from 'node:assert/strict'
import { formatAdminUserIdentity } from './adminUserIdentity.mjs'

test('admin identity label keeps username and numeric user id together', () => {
  assert.equal(formatAdminUserIdentity('admin', 1), 'admin（用户id：1）')
  assert.equal(formatAdminUserIdentity('  member  ', '42'), 'member（用户id：42）')
  assert.equal(formatAdminUserIdentity('admin', '1x'), 'admin')
  assert.equal(formatAdminUserIdentity('', 7), '未知用户（用户id：7）')
  assert.equal(formatAdminUserIdentity('admin', 0), 'admin')
  assert.equal(formatAdminUserIdentity('', undefined), '—')
})
