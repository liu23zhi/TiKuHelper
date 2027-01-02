const { test, afterEach } = require('node:test')
const assert = require('node:assert/strict')
const path = require('node:path')
const Module = require('node:module')
require('../helpers/vue-dom.cjs')
const { mount, flushPromises } = require('@vue/test-utils')
const { nextTick } = require('vue')
const { createRouter, createMemoryHistory, RouterView } = require('vue-router')
const Antd = require('ant-design-vue')
const user = require('../../src/utils/currentUser.js')

const ok = data => ({ status: 200, data })
const updates = []
const mounts = []
let listItems = []
let detailById = {}

const apiPath = path.resolve(__dirname, '../../src/api/ScriptActivationCodeApi.js')
const api = new Module(apiPath)
api.loaded = true
api.exports = {
  getScriptActivationCodes: async () => ok({ items: listItems, total: listItems.length }),
  createScriptActivationCodes: async () => ok({ items: [] }),
  getScriptActivationCodeDetail: async id => ok(detailById[id]),
  updateScriptActivationCode: async (id, data) => {
    updates.push({ id, data })
    return ok({ code: { id, ...data } })
  },
}
require.cache[apiPath] = api

const ScriptActivationCode = require('../../src/pages/ScriptActivationCode/index.vue')

async function settle() {
  await nextTick()
  await flushPromises()
  await nextTick()
  await flushPromises()
}

async function openPage() {
  user.setStoredCurrentUser({ id: 1, username: 'admin', role: 'admin', status: 'enabled' })
  const history = createMemoryHistory()
  const router = createRouter({
    history,
    routes: [{ path: '/script-activation-codes', name: 'script-activation-codes', component: ScriptActivationCode }],
  })
  await router.push('/script-activation-codes')
  await router.isReady()
  const wrapper = mount(RouterView, { attachTo: document.body, global: { plugins: [router, Antd] } })
  mounts.push({ wrapper, history })
  await settle()
  return { wrapper, page: wrapper.findComponent(ScriptActivationCode) }
}

afterEach(async () => {
  for (const { wrapper, history } of mounts.splice(0)) {
    wrapper.unmount()
    history.destroy()
  }
  Antd.Modal.destroyAll()
  Antd.message.destroy()
  user.clearStoredCurrentUser()
  document.body.replaceChildren()
  updates.length = 0
  listItems = []
  detailById = {}
  await settle()
})

test('ScriptActivationCode disables toggle actions for used, frozen and expired rows with reasons while keeping unused and disabled actionable', async () => {
  listItems = [
    { id: 1, codeMask: '****0001', status: 'unused', remark: '未使用' },
    { id: 2, codeMask: '****0002', status: 'disabled', remark: '已禁用' },
    { id: 3, codeMask: '****0003', status: 'used', remark: '已使用' },
    { id: 4, codeMask: '****0004', status: 'frozen', remark: '冻结中' },
    { id: 5, codeMask: '****0005', status: 'expired', remark: '已过期' },
  ]
  const { page } = await openPage()

  const rowToggle = id => {
    const tr = page.get(`tr[data-row-key="${id}"]`)
    const button = tr.get('[data-activation-toggle-status]')
    const wrap = tr.get('.action-tooltip-wrap')
    return { button, wrap }
  }

  for (const id of [1, 2]) {
    const { button, wrap } = rowToggle(id)
    assert.equal(button.element.disabled, false, `row ${id} should allow toggling`)
    assert.equal(wrap.attributes('title'), undefined)
  }
  for (const [id, pattern] of [
    [3, /已使用/],
    [4, /冻结中|自动释放/],
    [5, /已过期/],
  ]) {
    const { button, wrap } = rowToggle(id)
    assert.equal(button.element.disabled, true, `row ${id} must disable toggle`)
    assert.match(wrap.attributes('title') || '', pattern)
    await page.vm.toggleDisabled(listItems.find(item => item.id === id))
  }
  assert.equal(updates.length, 0, 'disabled statuses must never invoke updateScriptActivationCode')

  // Unused -> disabled works.
  await rowToggle(1).button.trigger('click')
  await settle()
  assert.deepEqual(updates, [{ id: 1, data: { status: 'disabled' } }])
})

test('ScriptActivationCode detail modal alert tone and copy match frozen, disabled, expired, unused and used statuses', async () => {
  listItems = [
    { id: 11, codeMask: '****0011', status: 'frozen' },
    { id: 12, codeMask: '****0012', status: 'disabled' },
    { id: 13, codeMask: '****0013', status: 'expired' },
    { id: 14, codeMask: '****0014', status: 'unused' },
    { id: 15, codeMask: '****0015', status: 'used' },
  ]
  detailById = {
    11: {
      code: { id: 11, code: 'TKA-' + '1'.repeat(32), status: 'frozen', usedBy: 7 },
      hasUsage: true,
      usages: [{ kind: 'redeem', at: '2026-12-01T00:00:00Z', userId: 7, username: 'alice' }],
    },
    12: { code: { id: 12, code: 'TKA-' + '2'.repeat(32), status: 'disabled' }, hasUsage: false, usages: [] },
    13: { code: { id: 13, code: 'TKA-' + '3'.repeat(32), status: 'expired' }, hasUsage: false, usages: [] },
    14: { code: { id: 14, code: 'TKA-' + '4'.repeat(32), status: 'unused' }, hasUsage: false, usages: [] },
    15: {
      code: { id: 15, code: 'TKA-' + '5'.repeat(32), status: 'used', usedBy: 8 },
      hasUsage: true,
      usages: [
        { kind: 'redeem', at: '2026-12-01T00:00:00Z', userId: 8, username: 'bob' },
        { kind: 'bind', at: '2026-12-01T00:05:00Z', userId: 8, username: 'bob', scriptName: '高数脚本' },
      ],
    },
  }
  const { page } = await openPage()

  for (const [id, alertClass, expectedText] of [
    [11, 'ant-alert-warning', /已被用户 alice 兑换，尚未绑定脚本（30 分钟内未绑定将自动释放）/],
    [12, 'ant-alert-warning', /该激活码已禁用，无法兑换使用/],
    [13, 'ant-alert-warning', /该激活码已过期，无法兑换使用/],
    [14, 'ant-alert-success', /该激活码尚未被使用/],
    [15, 'ant-alert-info', /已被用户 bob兑换，绑定脚本「高数脚本」，另有 1 条后续记录/],
  ]) {
    await page.vm.openDetail({ id })
    await settle()
    const alert = document.querySelector('[data-activation-summary-alert]')
    assert.ok(alert, `summary alert should render for id=${id}`)
    assert.ok(alert.classList.contains(alertClass), `id=${id} expected ${alertClass}, got ${alert.className}`)
    assert.match(alert.textContent, expectedText)
    page.vm.closeDetail()
    await settle()
  }
})
