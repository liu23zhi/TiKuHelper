const { test, afterEach } = require('node:test')
const assert = require('node:assert/strict')
const { setViewport } = require('../helpers/vue-dom.cjs')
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
let programReply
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
      if (programReply) data = await programReply(data, config.params?.source)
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

async function selectScreenshot(name = 'review.png') {
  const input = page.get('input[type="file"]')
  const file = new window.File(['screenshot'], name, { type: 'image/png' })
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
  programReply = null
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

const bothStores = () => ['edge', 'chrome'].map(source => ({
  source, name: source + ' 商店活动', storeUrl: 'https://example.invalid/' + source,
  canClaim: true, usage: { approvedCount: 0, pendingCount: 0, rejectedCount: 0 }, blockedByPending: false,
}))
const chooseStore = async source => {
  await page.get(`[data-store=${source}] input`).setValue(true)
  await flushPromises()
}

test('切店后清空截图，上一家文件选择器的迟到回调不能覆盖当前截图', async () => {
  globalThis.FormData = window.FormData
  stores = bothStores()
  await open()
  const earlier = page.vm.selectFile
  const edge = await selectScreenshot('edge.png')
  assert.match(page.text(), /edge\.png.*切换商店会清除/)
  const oldInput = page.get('input[type=file]').element
  await chooseStore('chrome')
  assert.equal(oldInput.isConnected, false)
  assert.doesNotMatch(page.text(), /edge\.png/)
  assert.equal(page.get('[data-submit-button]').element.disabled, true)
  const chrome = await selectScreenshot('chrome.png')
  earlier(edge)
  await flushPromises()
  assert.match(page.get('[data-submit-entry]').text(), /Chrome 网上应用店.*chrome\.png/)
  page.get('[data-submit-button]').element.click()
  await flushPromises()
  const posts = calls.filter(c => c.operation === `post ${base}/claims`)
  assert.equal(posts.length, 1)
  assert.equal(posts[0].data.get('source'), 'chrome')
  assert.equal(posts[0].data.get('file'), chrome)
})

test('切换期间或服务端未确认目标商店时不会沿用上一家资格', async () => {
  stores = bothStores()
  await open()
  await selectScreenshot('previous.png')
  let complete
  programReply = data => new Promise(resolve => {
    complete = () => resolve({ ...data, program: { ...data.program, ...stores[0] } })
  })
  await chooseStore('chrome')
  assert.match(page.text(), /正在确认/)
  assert.equal(page.get('[data-submit-button]').element.disabled, true)
  assert.doesNotMatch(page.text(), /previous\.png/)
  complete()
  await flushPromises()
  assert.match(page.text(), /未能确认当前商店/)
  assert.equal(page.get('[data-submit-button]').element.disabled, true)
  assert.equal(page.findAll('button').find(b => b.text() === '选择截图').element.disabled, true)
  assert.equal(calls.filter(c => c.operation.startsWith('post')).length, 0)
  programReply = null
  await chooseStore('edge')
  assert.doesNotMatch(page.text(), /未能确认当前商店/)
  assert.equal(page.get('[data-submit-entry]').attributes('data-submit-store'), 'edge')
})

test('拒绝后只为可重提的商店开放选择截图，不把分页历史当作本店待审', async () => {
  globalThis.FormData = window.FormData
  stores = bothStores()
  stores[0].usage.rejectedCount = 1
  Object.assign(stores[1], { blockedByPending: true, canClaim: false, usage: { pendingCount: 1 } })
  claims = [{ id: 44, source: 'chrome', status: 'submitted' }, { id: 42, source: 'edge', status: 'rejected' }]
  programReply = data => ({ ...data, usage: data.program.usage })
  await open()
  assert.match(page.get('[data-store=edge]').text(), /可重新提交.*已拒绝 1 条/)
  assert.match(page.get('[data-store=chrome]').text(), /待审核/)
  assert.equal(page.find('[data-remind-button]').exists(), false)
  await selectScreenshot('edge-again.png')
  page.get('[data-submit-button]').element.click()
  await flushPromises()
  assert.equal(calls.find(c => c.operation === `post ${base}/claims`)?.data.get('source'), 'edge')
})

test('刷新后即使商店名称相同，活动条目变更也要重选截图', async () => {
  stores = bothStores()
  await open()
  await selectScreenshot('prior-listing.png')
  stores = [{ ...stores[0], storeUrl: 'https://example.invalid/new-entry' }, stores[1]]
  await page.get('.console-page-heading button').trigger('click')
  await flushPromises()
  assert.equal(page.get('[data-store=edge] a').attributes('href'), stores[0].storeUrl)
  assert.doesNotMatch(page.text(), /prior-listing\.png/)
  assert.equal(page.get('[data-submit-button]').element.disabled, true)
  assert.equal(calls.filter(c => c.operation.startsWith('post')).length, 0)
})

test('窄屏同时显示商店、状态和提交号，恢复宽屏后仍可按列查看', async () => {
  const originalWidth = window.innerWidth
  try {
    setViewport(320)
    stores = bothStores()
    claims = [{ id: 44, source: 'chrome', status: 'submitted', createdAt: '2026-11-21T10:00:00Z' }]
    await open()
    const header = () => page.findAll('thead th').map(cell => cell.text())
    assert.deepEqual(header(), ['商店', '状态'])
    const row = page.get('tr[data-row-key="44"]')
    assert.match(row.text(), /Chrome 网上应用店.*提交号 #44.*2026.*已提交/)
    setViewport(1280)
    await flushPromises()
    assert.deepEqual(header(), ['商店', '状态', '提交号', '提交时间'])
  } finally {
    setViewport(originalWidth)
  }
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
