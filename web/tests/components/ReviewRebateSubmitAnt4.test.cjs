const { test, afterEach } = require('node:test')
const assert = require('node:assert/strict')
require('../helpers/vue-dom.cjs')
const { config, mount, flushPromises } = require('@vue/test-utils')
const { createRouter, createMemoryHistory } = require('vue-router')
const axios = require('axios')
const { registerConsoleUI } = require('../../src/registerUI.js')
const { setStoredCurrentUser, clearStoredCurrentUser } = require('../../src/utils/currentUser.js')

for (const name of ['ConsolePageHeading', 'ConsolePanel', 'ConsoleSummaryGrid', 'ConsoleTableShell']) delete config.global.components[name]
globalThis.getComputedStyle = window.getComputedStyle

const calls = []
let claims
let postStatus
let stores
let blockedByPending
let pendingClaimId
let reminderStatus
let page
let history
const base = '/api/user/review-rebate'
axios.defaults.adapter = async config => {
  const operation = `${config.method} ${config.url}`
  calls.push({ operation, data: config.data, source: config.params?.source })
  let status = 200
  let data
  switch (operation) {
    case `get ${base}/program`:
      data = {
        program: { id: 4, enabled: true, name: '商店评价', storeUrl: 'https://example.com/store', maxClaimsPerUser: 3, maxAmountPerUser: 2, minAgentConfidence: 0.9 },
        rules: [{ id: 10, minStars: 5, maxStars: 5, minContentScore: 8, maxContentScore: 10, priority: 1, amount: 2, remark: 'INTERNAL_RULE' }],
        usage: { approvedCount: 0, approvedAmount: 0, rejectedCount: 0 },
      }
      if (stores.length) {
        const selected = stores.find(store => store.source === config.params?.source) || stores[0]
        Object.assign(data.program, selected)
        data.stores = stores
        data.canClaim = selected.canClaim
      }
      // 后端下发的「同商店已有在途提交」标记（2026-12-06 新增）。
      data.blockedByPending = blockedByPending
      data.pendingClaimId = pendingClaimId
      break
    case `get ${base}/claims`:
      data = { data: claims, total: claims.length, page: 1, pageSize: 20 }
      break
    case `post ${base}/claims`:
      status = postStatus
      data = { id: 41, status: 'submitted', createdAt: '2026-11-21T10:00:00Z', agentConfidence: 0.01, matchedRuleId: 10 }
      claims = [data]
      break
    case `post ${base}/claims/41/reminder`:
      status = reminderStatus
      data = status === 200 ? { ticketId: 210, sent: true } : { message: '催审发送失败' }
      break
    default:
      throw new Error(`Unexpected fixture operation ${operation}`)
  }
  return { status, data, headers: {}, config, request: { memoryOnly: true } }
}

const ReviewRebate = require('../../src/pages/ReviewRebate/index.vue')

async function open() {
  setStoredCurrentUser({ id: 73, role: 'user', status: 'enabled' })
  history = createMemoryHistory()
  const router = createRouter({ history, routes: [{ path: '/review-rebate', component: ReviewRebate }, { path: '/tickets/:id?', name: 'tickets', component: { template: '<div />' } }] })
  await router.push('/review-rebate')
  page = mount(ReviewRebate, { attachTo: document.body, global: { plugins: [router, { install: registerConsoleUI }] } })
  await flushPromises()
  return page
}

async function selectScreenshot() {
  const input = page.get('input[type="file"]')
  const file = new window.File(['screenshot'], 'review.png', { type: 'image/png' })
  Object.defineProperty(input.element, 'files', { configurable: true, value: [file] })
  await input.trigger('change')
  await flushPromises()
  return file
}

const originallyFormData = globalThis.FormData
afterEach(() => {
  page?.unmount()
  history?.destroy()
  clearStoredCurrentUser()
  document.body.replaceChildren()
  globalThis.FormData = originallyFormData
  calls.length = 0
  claims = []
  postStatus = 201
  stores = []
  blockedByPending = false
  pendingClaimId = undefined
  reminderStatus = 200
})
claims = []
postStatus = 201
stores = []
blockedByPending = false
reminderStatus = 200

test('Ant4 submit sends the selected screenshot in multipart and refreshes the activity and claims', async () => {
  globalThis.FormData = window.FormData
  await open()
  const file = await selectScreenshot()
  const submit = page.get('[data-submit-button]')
  assert.equal(submit.element.disabled, false)
  submit.element.click()
  await flushPromises()

  const submitCall = calls.find(call => call.operation === `post ${base}/claims`)
  assert.ok(submitCall, 'the native submit button must reach the claims API through Ant Form')
  assert.equal(submitCall.data.get('file'), file)
  // 2026-12-06 用户定：删除「评价链接（可选）」输入，页面不再发送 claimedReviewUrl。
  assert.equal(submitCall.data.get('claimedReviewUrl'), null)
  assert.deepEqual(calls.map(call => call.operation), [
    `get ${base}/program`, `get ${base}/claims`, `post ${base}/claims`, `get ${base}/program`, `get ${base}/claims`,
  ])
  assert.match(page.text(), /已提交/)
  assert.equal(submit.element.disabled, true)
})

test('duplicate submission retains its warning and refreshes the prior claim', async () => {
  globalThis.FormData = window.FormData
  postStatus = 409
  await open()
  await selectScreenshot()
  page.get('[data-submit-button]').element.click()
  await flushPromises()
  assert.match(page.text(), /该商店已有一条提交在审核中/)
  assert.match(page.text(), /41/)
  assert.equal(calls.filter(call => call.operation === `get ${base}/claims`).length, 2)
})

test('the page no longer renders the optional review link field', async () => {
  await open()
  assert.equal(page.find('input[type="url"]').exists(), false)
  assert.doesNotMatch(page.text(), /评价链接/)
})

test('the screenshot picker uses a visible button and a hidden file input', async () => {
  await open()
  const picker = page.findAll('button').find(button => /选择截图/.test(button.text()))
  assert.ok(picker)
  assert.equal(picker.element.disabled, false)
  assert.equal(window.getComputedStyle(page.get('input[type="file"]').element).display, 'none')
})

test('the user page shows claim progress without rule, scoring or internal amounts', async () => {
  claims = [{ id: 41, status: 'submitted', agentConfidence: 0.01, matchedRuleId: 10 }]
  await open()
  assert.match(page.text(), /已提交/)
  assert.doesNotMatch(page.text(), /当前规则|INTERNAL_RULE|置信度|命中规则|内容分|每账号可领金额|0\.01/)
})

test('switching stores uses the selected store eligibility and sends its source', async () => {
  globalThis.FormData = window.FormData
  stores = [
    { source: 'edge', name: 'Edge 扩展', storeUrl: 'https://example.com/edge', canClaim: false },
    { source: 'chrome', name: 'Chrome 扩展', storeUrl: 'https://example.com/chrome', canClaim: true },
  ]
  await open()
  assert.ok(page.get('[data-submit-button]').element.disabled)
  assert.match(page.text(), /领取上限/)
  const chrome = page.findAll('input[type="radio"]').find(input => input.element.value === 'chrome')
  assert.ok(chrome)
  await chrome.setValue(true)
  await flushPromises()
  assert.match(page.text(), /Chrome 扩展/)
  await selectScreenshot()
  page.get('[data-submit-button]').element.click()
  await flushPromises()
  assert.equal(calls.find(call => call.operation === `post ${base}/claims`)?.data.get('source'), 'chrome')
  assert.deepEqual(calls.filter(call => call.operation === `get ${base}/program`).map(call => call.source), ['active', 'chrome', 'chrome'])
})

// 2026-12-06 用户定：同一应用商店提交后若仍在待审核，不允许再次提交；
// 必须等到明确的拒绝状态。后端用 blockedByPending 下发这个结论，
// 前端要把入口禁用并说明原因（而不是让用户点了才拿 409）。
test('a pending submission in the same store disables the entry and explains why', async () => {
  globalThis.FormData = window.FormData
  blockedByPending = true
  await open()
  await selectScreenshot()
  const submit = page.get('[data-submit-button]')
  assert.equal(submit.element.disabled, true)
  assert.match(page.text(), /该商店已有一条提交正在审核/)
  assert.doesNotMatch(page.text(), /已达到每账号的领取上限/)
})


test('the pending store reminder posts the authoritative claim once and links to its ticket', async () => {
  blockedByPending = true
  pendingClaimId = 41
  await open()
  const remind = page.get('[data-remind-button]')
  assert.match(remind.text(), /催\s*审/)
  assert.equal(remind.element.disabled, false)
  remind.element.click()
  remind.element.click()
  await flushPromises()
  assert.equal(calls.filter(call => call.operation === `post ${base}/claims/41/reminder`).length, 1)
  assert.match(page.text(), /已在工单发送催审/)
  assert.equal(page.get('[data-reminder-ticket]').attributes('href'), '/tickets/210')
  assert.equal(remind.element.disabled, true)
  assert.equal(page.get('[data-submit-button]').element.disabled, true)
})

test('a failed reminder is visible without enabling resubmission and can be retried', async () => {
  blockedByPending = true
  pendingClaimId = 41
  reminderStatus = 500
  await open()
  const remind = page.get('[data-remind-button]')
  remind.element.click()
  await flushPromises()
  assert.match(page.text(), /催审发送失败/)
  assert.equal(remind.element.disabled, false)
  assert.equal(page.get('[data-submit-button]').element.disabled, true)
  reminderStatus = 200
  remind.element.click()
  await flushPromises()
  assert.match(page.text(), /已在工单发送催审/)
})

test('a store without a pending claim does not offer a reminder', async () => {
  await open()
  assert.equal(page.find('[data-remind-button]').exists(), false)
})
