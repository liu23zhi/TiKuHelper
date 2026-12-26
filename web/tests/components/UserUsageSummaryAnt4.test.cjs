const { test, afterEach, after } = require('node:test')
const assert = require('node:assert/strict')
require('../helpers/vue-dom.cjs')
const { mount, flushPromises } = require('@vue/test-utils')
const { nextTick } = require('vue')
const Antd = require('ant-design-vue')
const axios = require('axios')
const user = require('../../src/utils/currentUser.js')
const member = { id: 17, role: 'user', status: 'enabled', balance: 10 }
const admin = { ...member, id: 18, role: 'admin' }
const levels = [{ id: 1, name: '基础', rank: 1, enabled: true, deviceLimit: 2, minConsumptionTotal: 0, minRechargeTotal: 0 }]
const calls = []
const original = axios.defaults.adapter
let wrapper, summary, readLevel
axios.defaults.adapter = async config => {
  const actor = user.getStoredCurrentUser()
  const ok = data => ({ config, data, status: 200, headers: {}, request: { memoryOnly: true } })
  calls.push([actor.id, config.url])
  if (config.method !== 'get') throw new Error('只应读取数据')
  switch (config.url) {
    case '/api/user/info': return ok(actor)
    case '/api/payment-methods': return ok([])
    case '/api/billing-records':
      return ok({ total: 23, page: 1, pageSize: 10, summary, data: [
        { id: 71, type: 'review_rebate_clawback', amount: 2, direction: 'expense' },
        { id: 72, type: 'normal_search', amount: 0.5, direction: 'expense' },
      ] })
    case '/api/user/level': return ok({ data: await readLevel(actor) })
    case '/api/admin/user-levels': return ok({ data: levels })
    default: throw new Error('意外接口 ' + config.url)
  }
}
const Page = require('../../src/pages/UserUsage/index.vue')
async function settle() {
  await flushPromises()
  await nextTick()
  await flushPromises()
}
async function open(actor) {
  user.setStoredCurrentUser(actor)
  wrapper = mount(Page, { attachTo: document.body, global: { plugins: [Antd] } })
  await settle()
  return wrapper
}
afterEach(() => {
  wrapper.unmount()
  user.clearStoredCurrentUser()
  calls.length = 0
  summary = readLevel = undefined
  document.body.replaceChildren()
})
after(() => { axios.defaults.adapter = original })

test('当前页消费只取后端本页汇总，区分追缴、全部页、零值和汇总缺失', async () => {
  summary = { totalAmount: 10, currentPageAmount: 0.5 }
  const w = await open(member)
  const displayed = () => w.findAll('.ant-statistic').find(el => el.text().includes('当前页消费金额')).text()
  assert.deepEqual(w.vm.summary, { total: 23, currentPageCount: 2, currentPageAmount: 0.5 })
  assert.match(displayed(), /0\.500000/)
  for (const amount of [0, null, undefined, 'invalid', -1]) {
    summary = amount === undefined ? undefined : { totalAmount: 10, currentPageAmount: amount }
    await w.vm.handleLoadBillingRecords()
    await settle()
    assert.equal(w.vm.summary.currentPageAmount, amount === 0 ? 0 : '--')
    assert.match(displayed(), amount === 0 ? /0\.000000/ : /--/)
  }
  summary = { currentPageAmount: 1 }
  await w.vm.handleLoadBillingRecords()
  user.clearStoredCurrentUser()
  await settle()
  assert.equal(w.vm.summary.currentPageAmount, '--')
  assert.equal(w.vm.summary.total, '--')
})

test('个人等级按需加载，切换账号时清空档位并拒绝旧响应，普通用户仅请求自己的摘要', async () => {
  const personal = actor => ({
    levelId: 1, name: actor.id === admin.id ? '管理员本人' : '普通用户本人', rank: 1,
    rechargeTotal: 10, consumptionTotal: 2, deviceLimit: 2,
  })
  readLevel = personal
  const w = await open(admin)
  assert.equal(calls.some(([, url]) => url.includes('level')), false)
  w.vm.activeUsageTab = 'level'
  await settle()
  assert.equal(w.vm.levelOverviewRows.length, 1)
  assert.match(w.get('[data-user-usage-current-level]').text(), /管理员本人/)
  let resolveAdmin
  readLevel = actor => actor.id === admin.id ? new Promise(resolve => { resolveAdmin = resolve }) : personal(actor)
  const old = w.vm.handleLoadUserLevel()
  await settle()
  user.setStoredCurrentUser(member)
  assert.equal(w.vm.userLevelSummary, null)
  assert.equal(w.vm.levelOverviewRows.length, 0)
  await settle()
  resolveAdmin({ levelId: 2, name: '过期响应', rank: 2, rechargeTotal: 100 })
  await old
  await settle()
  assert.match(w.get('[data-user-usage-current-level]').text(), /普通用户本人/)
  assert.match(w.text(), /服务器未下发等级档位/)
  assert.deepEqual(calls.filter(([id, url]) => id === member.id && url.includes('level')), [[member.id, '/api/user/level']])
})
