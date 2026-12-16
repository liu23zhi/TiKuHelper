const { test, afterEach } = require('node:test')
const assert = require('node:assert/strict')
require('../helpers/vue-dom.cjs')
const { config, mount, flushPromises } = require('@vue/test-utils')
const { createRouter, createMemoryHistory } = require('vue-router')
const axios = require('axios')
const { registerConsoleUI } = require('../../src/registerUI.js')
const { setStoredCurrentUser, clearStoredCurrentUser } = require('../../src/utils/currentUser.js')

// TODO.md §16.1：商店必须以**全名**出现，并且给出「前往 …」入口。
//
// 为什么这三条断言必须写在组件层而不是工具函数层：
// 工具函数只能证明「常量表里写着全名」，证明不了「模板真的用了它」。
// 历史缺陷正是这种形状 —— helper 算对了，模板仍在渲染裸代号。

for (const name of ['ConsolePageHeading', 'ConsolePanel', 'ConsoleSummaryGrid', 'ConsoleTableShell']) delete config.global.components[name]
globalThis.getComputedStyle = window.getComputedStyle

const base = '/api/user/review-rebate'
let stores
let page
let history

axios.defaults.adapter = async config => {
  const operation = `${config.method} ${config.url}`
  let data
  switch (operation) {
    case `get ${base}/program`: {
      const selected = stores.find(store => store.source === config.params?.source) || stores[0]
      data = {
        program: {
          id: 4, enabled: true, name: '商店评价', maxClaimsPerUser: 3, maxAmountPerUser: 2, minAgentConfidence: 0.9,
          ...selected,
        },
        rules: [],
        usage: selected.usage || { approvedCount: 0, approvedAmount: 0, rejectedCount: 0 },
        stores,
        canClaim: selected.canClaim,
        blockedByPending: selected.blockedByPending,
        pendingClaimId: selected.pendingClaimId,
      }
      break
    }
    case `get ${base}/claims`:
      data = { data: [], total: 0, page: 1, pageSize: 20 }
      break
    default:
      throw new Error(`Unexpected fixture operation ${operation}`)
  }
  return { status: 200, data, headers: {}, config, request: { memoryOnly: true } }
}

const ReviewRebate = require('../../src/pages/ReviewRebate/index.vue')

async function open() {
  setStoredCurrentUser({ id: 73, role: 'user', status: 'enabled' })
  history = createMemoryHistory()
  const router = createRouter({ history, routes: [{ path: '/review-rebate', component: ReviewRebate }] })
  await router.push('/review-rebate')
  page = mount(ReviewRebate, { attachTo: document.body, global: { plugins: [router, { install: registerConsoleUI }] } })
  await flushPromises()
  return page
}

afterEach(() => {
  page?.unmount()
  history?.destroy()
  clearStoredCurrentUser()
  document.body.replaceChildren()
  stores = []
})

stores = []

test('单一开放商店也显示商店全名并给出前往入口', async () => {
  stores = [
    { source: 'edge', name: 'Edge 扩展', storeUrl: 'https://example.com/edge', canClaim: true, enabled: true },
  ]
  await open()

  const entry = page.get('[data-store-entry]')
  assert.match(page.get('.console-page-heading').text(), /正式商店链接.*测试模式不影响申请、审核或赠金发放/)
  assert.match(page.get('[data-submit-entry]').text(), /每个商店同时只能有一条待审核申请.*被拒绝后可以重新提交/)
  assert.match(entry.text(), /Microsoft Edge 扩展商店/)
  const link = entry.get('a')
  assert.equal(link.attributes('href'), 'https://example.com/edge')
  assert.match(link.text(), /前往 Microsoft Edge 扩展商店/)
  // 裸代号不允许出现在商店入口里：它是这次要消除的形态。
  assert.doesNotMatch(entry.text(), /^edge$/i)
})

test('两家商店都开放时各自有全名与前往入口', async () => {
  stores = [
    { source: 'edge', name: 'Edge 扩展', storeUrl: 'https://example.com/edge', canClaim: true, enabled: true },
    { source: 'chrome', name: 'Chrome 扩展', storeUrl: 'https://example.com/chrome', canClaim: true, enabled: true },
  ]
  await open()

  const links = page.get('[data-store-entry]').findAll('a')
  assert.equal(links.length, 2)
  assert.deepEqual(links.map(link => link.text()), [
    '前往 Microsoft Edge 扩展商店',
    '前往 Chrome 网上应用店',
  ])
  assert.deepEqual(links.map(link => link.attributes('href')), [
    'https://example.com/edge',
    'https://example.com/chrome',
  ])
  // 商店切换器上的文案同样必须是全名，不能是裸代号。
  const radios = page.findAll('input[type="radio"]').map(input => input.element.value)
  assert.deepEqual(radios, ['edge', 'chrome'])
  assert.match(page.text(), /Microsoft Edge 扩展商店/)
  assert.match(page.text(), /Chrome 网上应用店/)
  assert.match(page.text(), /Edge 和 Chrome 各可领取 1 次/)
  assert.equal(page.get('[data-store=edge] input').element.checked, true)
  assert.equal(page.get('[data-store=chrome] input').element.checked, false)
  assert.match(page.get('[data-submit-entry] h2').text(), /Microsoft Edge 扩展商店/)
  const target = page.get('[data-store=chrome] a')
  target.element.addEventListener('click', event => event.preventDefault(), { once: true })
  await target.trigger('click')
  await flushPromises()
  assert.equal(page.get('[data-store=chrome] input').element.checked, true)
  assert.match(page.get('[data-submit-entry] h2').text(), /Chrome 网上应用店/)
})

test('两店独立显示已领与待审，催审只对已选商店开放', async () => {
  stores = [
    { source: 'edge', storeUrl: 'https://example.invalid/edge', canClaim: false, blockedByPending: false, usage: { approvedCount: 1 } },
    { source: 'chrome', storeUrl: 'https://example.invalid/chrome', canClaim: false, blockedByPending: true, pendingClaimId: 33, usage: { approvedCount: 0, pendingCount: 1 } },
  ]
  await open()
  assert.match(page.get('[data-store=edge]').text(), /已领取.*已领 1 \/ 1 次/)
  assert.match(page.get('[data-store=chrome]').text(), /待审核.*已领 0 \/ 1 次/)
  assert.equal(page.find('[data-remind-button]').exists(), false)
  assert.equal(page.get('[data-submit-button]').element.disabled, true)
  await page.get('[data-store=chrome] input').setValue(true)
  await flushPromises()
  assert.equal(page.get('[data-remind-button]').element.disabled, false)
  assert.match(page.get('[data-submit-entry]').text(), /该商店已有一条提交正在审核/)
  assert.doesNotMatch(page.get('[data-submit-entry]').text(), /领取上限/)
})

test('旧响应仅说明另一商店不能申请，不能推断为已领或待审', async () => {
  stores = [
    { source: 'edge', storeUrl: 'https://example.invalid/edge', canClaim: true },
    { source: 'chrome', storeUrl: 'https://example.invalid/chrome', canClaim: false },
  ]
  await open()
  const status = page.get('[data-store=chrome] [data-store-progress]')
  assert.match(status.text(), /进度待确认/)
  assert.doesNotMatch(status.text(), /已领|待审核|可重新提交/)
})

test('未开放的商店不提供入口', async () => {
  // 后端只回开放商店；chrome 未开放时不出现在 stores 里。
  stores = [
    { source: 'edge', name: 'Edge 扩展', storeUrl: 'https://example.com/edge', canClaim: true, enabled: true },
  ]
  await open()

  assert.doesNotMatch(page.text(), /Chrome 网上应用店/)
  assert.equal(page.get('[data-store-entry]').findAll('a').length, 1)
})
