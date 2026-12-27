const { test, afterEach } = require('node:test')
const assert = require('node:assert/strict')
require('../helpers/vue-dom.cjs')
const { mount, flushPromises, config } = require('@vue/test-utils')
for (const name of ['ConsolePageHeading', 'ConsolePanel', 'ConsoleSummaryGrid', 'ConsoleTableShell']) delete config.global.components[name]
const { h, nextTick } = require('vue')
const { createRouter, createMemoryHistory, RouterView } = require('vue-router')
const { Table } = require('ant-design-vue')
const axios = require('axios')
const user = require('../../src/utils/currentUser.js')
const { registerConsoleUI } = require('../../src/registerUI.js')
const calls = [], wrappers = []
const deviceId = 'exe:' + '1234567890abcdef'.repeat(4)
const orphanId = 'ext:' + 'f'.repeat(187)
const remark = '工单-' + 'a'.repeat(252)
const originalAdapter = axios.defaults.adapter
axios.defaults.adapter = async config => {
  calls.push(config)
  let data = {}
  if (config.url.endsWith('/script-activation-codes')) data = { items: [{ id: 1, codeMask: '****e35a', status: 'unused', remark }], total: 1 }
  else if (config.url.endsWith('/script-activation-codes/1')) data = { code: { id: 1, code: 'TKA-' + 'a'.repeat(32), status: 'unused' }, usages: [] }
  else if (config.url === '/api/admin/devices') data = {
    data: [
      { id: 1, userId: 3, deviceId, status: 'revoked', revokedAt: '2026-11-21T00:00:00Z',
        deletable: true, lastIp: '192.168.31.10', lastSeenAt: '2026-11-21T01:02:03Z' },
      { id: 2, userId: 3, deviceId: 'banned-fixture', status: 'banned', accountBlocked: true, revokedAt: '2026-11-20T00:00:00Z' },
    ],
    orphanBans: config.params.userId ? [] : [{ entryId: 7, deviceId: orphanId, reason: '测试封禁' }],
    total: 2, active: 0, removed: 1, blocked: 1,
  }
  else if (config.url.endsWith('/uapi/ipinfo')) data = { data: { '192.168.31.10': { address: '私有地址' } } }
  else if (config.url.endsWith('/portrait')) data = { scope: 'user', targetUserId: 3, totals: {}, base: { userId: 3, username: 'fixture-user' }, insights: [{ key: 'devices', title: '设备绑定状态', total: 0, items: [] }] }
  return { config, data, status: 200, headers: {} }
}
const Codes = require('../../src/pages/ScriptActivationCode/index.vue')
const Devices = require('../../src/pages/DeviceAdmin/index.vue')
const Portrait = require('../../src/pages/UserPortrait/index.vue')
async function settle() { await flushPromises(); await nextTick() }
async function open(Component, props, name) {
  user.setStoredCurrentUser({ id: 1, role: 'admin', status: 'enabled' })
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/fixture', name, component: { render: () => h(Component, props) } }] })
  await router.push('/fixture'); await router.isReady()
  const wrapper = mount(RouterView, { attachTo: document.body, global: { plugins: [router, { install: registerConsoleUI }], stubs: { PortraitChart: true } } })
  wrappers.push({ wrapper, router }); await settle(); return wrapper
}
afterEach(async () => {
  wrappers.splice(0).forEach(({ wrapper, router }) => { wrapper.unmount(); router.options.history.destroy() })
  user.clearStoredCurrentUser(); calls.length = 0; await settle(); document.body.replaceChildren()
})
function assertScrollableTable(table) {
  assert.equal(table.props('tableLayout'), 'fixed')
  const columns = table.props('columns')
  assert.ok(columns.every(column => column.width > 0))
  assert.equal(table.props('scroll').x, columns.reduce((sum, column) => sum + column.width, 0))
}
test('activation code list keeps long remarks inside a bounded, scrollable table and the actions reachable', async () => {
  const wrapper = await open(Codes, {}, 'script-activation-codes')
  const filters = wrapper.get('.filter-bar')
  assert.doesNotMatch(filters.element.style.marginBottom, /^-/, 'negative Ant Space margin would overlap the table header')
  const table = wrapper.get('[role="region"][aria-label="激活码列表"]').findComponent(Table)
  assertScrollableTable(table)
  const cells = table.findAll('tr.ant-table-row td')
  assert.equal(cells.length, 7)
  assert.match(cells[0].text(), /\*\*\*\*e35a/)
  assert.equal(cells[2].text(), remark)
  assert.equal(cells[2].get('[title]').attributes('title'), remark)
  assert.deepEqual(cells[6].findAll('button').map(button => button.text().replace(/\s/g, '')), ['详情', '禁用'])
})
test('device management renders the full identifiers for both bindings and unbound bans', async () => {
  const wrapper = await open(Devices, {}, 'device-admin')
  const tables = wrapper.findAllComponents(Table)
  assert.equal(tables.length, 2)
  for (const [index, id] of [deviceId, orphanId].entries()) {
    assertScrollableTable(tables[index])
    assert.equal(tables[index].get('tr.ant-table-row td').text(), id)
  }
})
test('device search submits the complete ID once and keeps the selected user scope', async () => {
  const wrapper = await open(Devices, { userId: 3, embedded: true }, 'user-list')
  const reads = () => calls.filter(call => call.url === '/api/admin/devices')
  assert.equal(reads().length, 1)
  await wrapper.get('.filter-form input.ant-input').setValue(deviceId)
  wrapper.get('.filter-form button[type="submit"]').element.click()
  await settle()
  assert.equal(reads().length, 2)
  assert.equal(reads()[1].params.keyword, deviceId)
  assert.equal(reads()[1].params.userId, '3')
})
test('activation code detail opens a real modal with registered labeled content', async () => {
  const wrapper = await open(Codes, {}, 'script-activation-codes')
  const button = wrapper.findAll('button').find(b => b.text().replace(/\s/g, '') === '详情'); assert.ok(button)
  button.element.click(); await settle()
  const dialog = document.querySelector('.ant-modal')
  assert.ok(dialog); assert.match(dialog.textContent, /激活码详情/)
  assert.match(dialog.textContent, /备注/); assert.match(dialog.textContent, /TKA-/)
  assert.equal(document.querySelector('.ant-drawer'), null)
})
test('embedded device management keeps target scope and all administrator actions', async () => {
  const wrapper = await open(Devices, { userId: 3, embedded: true }, 'user-list')
  const query = calls.find(c => c.url === '/api/admin/devices')
  assert.equal(query.params.userId, '3')
  const removed = wrapper.findAll('tbody tr').find(row => row.text().includes(deviceId))
  const blocked = wrapper.findAll('tbody tr').find(row => row.text().includes('banned-fixture'))
  assert.match(wrapper.text(), /使用中 0 · 已移除 1 · 已拉黑 1/)
  assert.match(removed.text(), /已移除/)
  assert.match(removed.text(), /未记录/)
  assert.match(removed.text(), /192.168.31.10\s*（私有地址）/)
  assert.match(removed.text(), /2026-11-21 09:02:03/)
  assert.match(blocked.text(), /已拉黑/)
  const action = (row, name) => row.findAll('button').find(button => button.text().replace(/\s/g, '') === name)
  assert.ok(action(removed, '删除记录'))
  assert.equal(action(blocked, '删除记录'), undefined)
  assert.ok(action(removed, '全局拉黑'))
  await action(removed, '全局拉黑').trigger('click'); await settle()
  const modal = document.querySelector('.ant-modal')
  assert.match(modal.textContent, /影响使用这台设备的所有账号/)
  assert.match(modal.textContent, /2026-11-21 09:02:03/)
  assert.equal(modal.querySelector('output').textContent, deviceId)
  assert.deepEqual(calls.find(c => c.url.endsWith('/uapi/ipinfo')).params, { ips: '192.168.31.10' })
  assert.doesNotMatch(wrapper.text(), /数据导入导出/)
})
test('the shared portrait view loads the requested user and displays the same inventory charts', async () => {
  const wrapper = await open(Portrait, { userId: 3, embedded: true }, 'user-list')
  assert.equal(calls.filter(c => c.url === '/api/admin/users/3/portrait').length, 1)
  assert.equal(calls.filter(c => c.url.endsWith('/overview')).length, 0)
  assert.match(wrapper.text(), /fixture-user/)
  assert.ok(wrapper.findAllComponents({ name: 'PortraitChart' }).some(chart => chart.props('title') === '设备绑定状态'))
})
test('a same-account ban removes an already loaded portrait and stops reads until access is restored', async () => {
  const wrapper = await open(Portrait, { userId: 3, embedded: true }, 'user-list')
  assert.match(wrapper.text(), /fixture-user/)
  const count = calls.length
  user.setStoredCurrentUser({ id: 1, role: 'admin', status: 'banned' }); await settle()
  assert.doesNotMatch(wrapper.text(), /fixture-user|设备绑定状态/)
  assert.equal(calls.length, count)
  user.setStoredCurrentUser({ id: 1, role: 'admin', status: 'enabled' }); await settle()
  assert.match(wrapper.text(), /fixture-user/)
  assert.equal(calls.filter(c => c.url === '/api/admin/users/3/portrait').length, 2)
})
process.on('exit', () => { axios.defaults.adapter = originalAdapter })
