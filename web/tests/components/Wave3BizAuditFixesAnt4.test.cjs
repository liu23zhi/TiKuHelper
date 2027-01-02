/* Wave 3 & Wave 4C regression tests for AISearchConfig, SearchAccountConfig,
 * ReviewRebateAdmin, RechargeOrderList, TicketRefundActions, and TicketImageCache.
 * Real Vue 3 + Ant Design Vue 4 + Vue Router + in-memory Axios adapter; zero real I/O.
 */
const { test, afterEach, after } = require('node:test')
const assert = require('node:assert/strict')
const path = require('node:path')
const Module = require('node:module')

const web = process.env.TIKU_WEB_SOURCE || path.resolve(__dirname, '../..')
process.env.NODE_PATH = [path.join(web, 'node_modules'), process.env.NODE_PATH].filter(Boolean).join(path.delimiter)
Module._initPaths()

const helper = require(path.join(web, 'tests/helpers/vue-dom.cjs'))
helper.setViewport(1440)
require.extensions['.css'] = m => { m.exports = {} }
globalThis.getComputedStyle = window.getComputedStyle
for (const key of ['DOMParser', 'HTMLInputElement', 'HTMLButtonElement', 'HTMLDivElement', 'CustomEvent']) {
  globalThis[key] = window[key]
}
if (!HTMLElement.prototype.scrollIntoView) HTMLElement.prototype.scrollIntoView = function () {}
if (!globalThis.ResizeObserver) {
  globalThis.ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  }
}

const { mount, flushPromises } = require('@vue/test-utils')
const { nextTick, h } = require('vue')
const { createRouter, createMemoryHistory, RouterView } = require('vue-router')
const Antd = require('ant-design-vue')
const zhCN = require('ant-design-vue/lib/locale/zh_CN').default
const axios = require('axios')

const realIO = []
const runtimeErrors = []
const roots = []
let activeHandler = null
let activeCalls = []
const previousAdapter = axios.defaults.adapter

function deny(kind) {
  realIO.push(kind)
  throw new Error('FORBIDDEN_REAL_IO_' + kind)
}

axios.defaults.adapter = config => {
  const method = String(config.method || 'get').toLowerCase()
  const url = String(config.url || '')
  const params = config.params ? JSON.parse(JSON.stringify(config.params)) : undefined
  const data = typeof config.data === 'string'
    ? (() => { try { return JSON.parse(config.data) } catch { return config.data } })()
    : config.data
  const call = { method, url, params, data }
  activeCalls.push(call)
  if (!activeHandler) return Promise.reject(new Error(`NO_ACTIVE_HANDLER ${method} ${url}`))
  const result = activeHandler(call, config)
  if (result && typeof result.then === 'function') return result
  const status = result?.status ?? 200
  const body = result?.data ?? {}
  const headers = result?.headers ?? { 'x-request-id': '00000000000000000000000000000001' }
  return Promise.resolve({ status, data: body, headers, config, request: { memoryOnly: true } })
}

globalThis.fetch = window.fetch = () => deny('fetch')
window.XMLHttpRequest.prototype.open = function () { deny('xhr') }
window.open = () => deny('window-open')
globalThis.WebSocket = window.WebSocket = class { constructor() { deny('websocket') } }
for (const modName of ['node:http', 'node:https']) {
  const mod = require(modName)
  mod.request = () => deny(modName)
  mod.get = () => deny(modName)
}
window.addEventListener('error', e => runtimeErrors.push(String(e.error?.stack || e.message)))
window.addEventListener('unhandledrejection', e => runtimeErrors.push(String(e.reason?.stack || e.reason)))

const currentUserStore = require(path.join(web, 'src/utils/currentUser.js'))
const loadVue = rel => { const m = require(path.join(web, rel)); return m?.default || m }
const AISearchConfig = loadVue('src/pages/AISearchConfig/index.vue')
const SearchAccountConfig = loadVue('src/pages/SearchAccountConfig/index.vue')
const ReviewRebateAdmin = loadVue('src/pages/ReviewRebateAdmin/index.vue')
const RechargeOrderList = loadVue('src/pages/RechargeOrderList/index.vue')
const TicketRefundActions = loadVue('src/pages/Tickets/TicketRefundActions.vue')
const TicketImageCache = loadVue('src/pages/TicketImageCache/index.vue')

const ADMIN = { id: 92001, username: 'SYNTHETIC_W3_ADMIN', role: 'admin', status: 'enabled', balance: 100 }
const compact = v => String(v ?? '').replace(/\s+/g, ' ').trim()

async function settle() {
  await nextTick()
  await flushPromises()
  await new Promise(r => setTimeout(r, 15))
  await nextTick()
  await flushPromises()
}

async function until(predicate, label, timeoutMs = 8000) {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    if (predicate()) return
    await settle()
  }
  assert.fail(`timed out waiting for: ${label}`)
}

function visible(el) {
  if (!el?.isConnected) return false
  for (let p = el; p && p.nodeType === 1; p = p.parentElement) {
    const s = window.getComputedStyle(p)
    if (p.hidden || p.getAttribute('aria-hidden') === 'true' || s.display === 'none' || s.visibility === 'hidden') {
      return false
    }
  }
  return true
}

function findButtonsByText(root, label) {
  const target = compact(label).replace(/\s+/g, '')
  return [...root.querySelectorAll('button')].filter(btn => visible(btn) && compact(btn.textContent).replace(/\s+/g, '') === target)
}

async function mountWithRouter(Component, { routes, initialPath, props = {} }) {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: routes || [
      { path: initialPath.split('?')[0], name: 'page', component: Component, props: () => props },
      { path: '/search-account-config', name: 'search-account-config', component: { render: () => h('div', 'SEARCH_ACCOUNT_DEST') } },
      { path: '/ai-search-config', name: 'ai-search-config', component: { render: () => h('div', 'AI_CONFIG_DEST') } },
    ],
  })
  await router.push(initialPath)
  await router.isReady()
  const Shell = { render: () => h(Antd.ConfigProvider, { locale: zhCN }, { default: () => h(RouterView) }) }
  const app = mount(Shell, {
    attachTo: document.body,
    global: {
      plugins: [Antd, router],
      config: { errorHandler: err => runtimeErrors.push(String(err?.stack || err)) },
    },
  })
  roots.push({ app, router })
  await settle()
  return { app, router, wrapper: app.findComponent(Component) }
}

afterEach(async () => {
  for (const item of roots.splice(0)) {
    item.app.unmount()
    item.router?.options?.history?.destroy?.()
  }
  Antd.Modal.destroyAll()
  Antd.message.destroy()
  await settle()
  currentUserStore.clearStoredCurrentUser()
  window.localStorage.clear()
  window.sessionStorage.clear()
  document.body.replaceChildren()
  activeHandler = null
  activeCalls = []
  assert.deepEqual(realIO, [], 'no real network IO allowed')
  assert.deepEqual(runtimeErrors, [], 'no uncaught runtime errors allowed')
})

after(() => {
  axios.defaults.adapter = previousAdapter
})

test('W3-01 AISearchConfig preserves and displays model sort on edit and warns when providerCallEnabled=false', async () => {
  currentUserStore.setStoredCurrentUser(ADMIN)
  const priceUpdates = []
  activeHandler = ({ method, url, data }) => {
    if (url === '/api/ai-search-config' && method === 'get') {
      return {
        status: 200,
        data: {
          enabled: true,
          providerCallEnabled: false,
          baseUrl: 'https://fixture.invalid/v1',
          apiKey: 'SYNTHETIC',
          model: 'MODEL-SORT',
          manualModels: ['MODEL-SORT'],
          prompt: 'SYNTHETIC',
          temperature: 0,
          topP: 0,
          maxAISearchModelCalls: 4,
          maxAISearches: 3,
          maxAISearchRetries: 3,
          maxAIWebReads: 5,
        },
      }
    }
    if (url === '/api/ai-model-prices' && method === 'get') {
      return {
        status: 200,
        data: [{
          id: 701,
          modelName: 'MODEL-SORT',
          displayName: 'Model Sort',
          contextWindowTokens: 128000,
          inputPrice: 1,
          cachedPrice: 0.2,
          cacheWritePrice: 0,
          outputPrice: 4,
          multiplier: 1,
          sort: 40,
          remark: 'preserve sort',
        }],
      }
    }
    if (url === '/api/ai-model-prices/701' && method === 'put') {
      priceUpdates.push(data)
      return { status: 200, data: { id: 701, ...data } }
    }
    if (url === '/api/ai-ocr-cache/status') {
      return { status: 200, data: { configured: false, entries: 0 } }
    }
    return { status: 200, data: {} }
  }

  const { router, wrapper } = await mountWithRouter(AISearchConfig, { initialPath: '/ai-search-config?tab=pricing' })
  await until(() => !wrapper.vm.tabLoading && !wrapper.vm.priceLoading && wrapper.vm.priceRows.length === 1, 'ai config loaded')

  // Cross-visibility warning banner shown when providerCallEnabled=false
  const banner = wrapper.element.querySelector('[data-ai-provider-call-disabled]')
  assert.ok(banner && visible(banner), 'providerCallEnabled=false warning banner rendered')
  assert.match(banner.textContent, /默认账号配置/)

  // Open price editor modal: sort=40 is rendered and preserved on save
  const row = wrapper.element.querySelector('tr[data-row-key="701"]')
  assert.ok(row, 'price row rendered')
  findButtonsByText(row, '编辑')[0].click()
  await settle()

  const modal = [...document.querySelectorAll('.ant-modal')].find(el => visible(el) && el.textContent.includes('编辑模型价格'))
  assert.ok(modal, 'price edit modal opened')
  const sortItem = [...modal.querySelectorAll('.ant-form-item')].find(item => compact(item.querySelector('.ant-form-item-label')?.textContent) === '排序')
  assert.ok(sortItem, 'sort form item rendered when row includes sort')
  assert.equal(sortItem.querySelector('input').value, '40')

  findButtonsByText(modal, '确定')[0].click()
  await until(() => priceUpdates.length === 1, 'model price updated')
  assert.equal(priceUpdates[0].sort, 40, 'existing sort=40 preserved in PUT payload')

  // Clicking jump button navigates to /search-account-config
  findButtonsByText(banner, '前往默认账号配置')[0].click()
  await until(() => router.currentRoute.value.path === '/search-account-config', 'navigated to search-account-config')
})

test('W3-02 SearchAccountConfig displays interlock warning when aiConfigEnabled=false without marking dirty', async () => {
  currentUserStore.setStoredCurrentUser(ADMIN)
  activeHandler = ({ method, url }) => {
    if (url === '/api/search-account-configs' && method === 'get') {
      return {
        status: 200,
        data: [
          { provider: 'local', providerLabel: '本地题库', callEnabled: true, flatPrice: 0, aiCallEnabled: true, aiFlatPrice: 0, aiMaxCallsPerQuestion: 0 },
          { provider: 'ai', providerLabel: 'AI 搜索', callEnabled: true, aiConfigEnabled: false, flatPrice: 0, remark: '' },
        ],
      }
    }
    return { status: 200, data: {} }
  }

  const { router, wrapper } = await mountWithRouter(SearchAccountConfig, { initialPath: '/search-account-config' })
  await until(() => wrapper.vm.configsLoaded && !wrapper.vm.tabLoading, 'search account configs loaded')

  assert.equal(wrapper.vm.hasUnsavedChanges, false, 'read-only aiConfigEnabled does not dirty form')
  const alert = wrapper.element.querySelector('[data-ai-config-disabled-alert]')
  const inline = wrapper.element.querySelector('[data-ai-config-disabled-inline]')
  assert.ok(alert && visible(alert), 'top aiConfigEnabled=false warning rendered')
  assert.ok(inline && visible(inline), 'inline aiConfigEnabled=false note rendered on AI row')

  findButtonsByText(alert, '去开启 AI 搜索')[0].click()
  await until(() => router.currentRoute.value.path === '/ai-search-config', 'navigated to ai-search-config')
})

test('W3-03 ReviewRebateAdmin: delete rule requires >=2-char reason, negative priority preserved, per-store saved minConfidence, and maxClaimsPerUser=0 retained', async () => {
  currentUserStore.setStoredCurrentUser(ADMIN)
  const deletedCalls = []
  const updatedRules = []
  const updatedPrograms = []
  activeHandler = ({ method, url, params, data }) => {
    if (url === '/api/admin/review-rebate/programs' && method === 'get') {
      return {
        status: 200,
        data: {
          data: [
            { id: 1, source: 'edge', name: 'Edge 活动', enabled: true, maxClaimsPerUser: 0, maxAmountPerUser: 5, minAgentConfidence: 0.8, policyVersion: 'v1' },
            { id: 2, source: 'chrome', name: 'Chrome 活动', enabled: true, maxClaimsPerUser: 1, maxAmountPerUser: 5, minAgentConfidence: 0.5, policyVersion: 'v1' },
          ],
        },
      }
    }
    if (url === '/api/admin/review-rebate/programs/1' && method === 'put') {
      updatedPrograms.push(data)
      return { status: 200, data: { id: 1, source: 'edge', ...data } }
    }
    if (url === '/api/admin/review-rebate/rules' && method === 'get') {
      return {
        status: 200,
        data: {
          data: [{
            id: 55, programId: 1, minStars: 4, maxStars: 5, minContentScore: 5, maxContentScore: 10,
            amount: 1.5, priority: -5, enabled: true, action: 'manual', rejectReason: '', remark: '负优先级规则',
          }],
        },
      }
    }
    if (url === '/api/admin/review-rebate/rules/55' && method === 'put') {
      updatedRules.push(data)
      return { status: 200, data: { id: 55, ...data } }
    }
    if (url === '/api/admin/review-rebate/rules/55' && method === 'delete') {
      deletedCalls.push({ params })
      return { status: 200, data: { message: 'ok' } }
    }
    if (url === '/api/admin/review-rebate/claims' && method === 'get') {
      return {
        status: 200,
        data: {
          data: [
            { id: 101, programId: 1, source: 'edge', userId: 10, username: 'u-edge', status: 'pending_review', agentScoreState: 'scored', agentScorer: 'agent', agentStars: 5, agentContentScore: 9, agentConfidence: 0.7 },
            { id: 102, programId: 2, source: 'chrome', userId: 11, username: 'u-chrome', status: 'pending_review', agentScoreState: 'scored', agentScorer: 'agent', agentStars: 5, agentContentScore: 9, agentConfidence: 0.6 },
          ],
          total: 2,
          page: 1,
          pageSize: 20,
        },
      }
    }
    return { status: 200, data: {} }
  }

  const { wrapper } = await mountWithRouter(ReviewRebateAdmin, { initialPath: '/review-rebate-admin?tab=claims' })
  await until(() => wrapper.vm.programLoaded && wrapper.vm.rulesLoaded && wrapper.vm.claimsLoaded, 'review rebate admin loaded')

  // 1. Per-store saved minConfidence (Edge 0.8 vs Chrome 0.5), unaffected by unsaved form edit (0.95)
  wrapper.vm.setProgramField('minAgentConfidence', 0.95)
  await settle()
  const edgeClaim = wrapper.vm.claims.find(c => c.id === 101)
  const chromeClaim = wrapper.vm.claims.find(c => c.id === 102)
  assert.equal(wrapper.vm.isLowConfidence(edgeClaim), true, 'Edge claim 0.7 < Edge saved 0.8')
  assert.equal(wrapper.vm.isLowConfidence(chromeClaim), false, 'Chrome claim 0.6 >= Chrome saved 0.5 even while Edge form has unsaved 0.95')

  // Switch to config tab
  wrapper.vm.setActiveTab('config')
  await settle()

  // 2. maxClaimsPerUser=0 is faithfully preserved on load and save
  assert.equal(wrapper.vm.programForm.maxClaimsPerUser, 0)
  wrapper.vm.setProgramField('minAgentConfidence', 0.8)
  await settle()
  findButtonsByText(wrapper.element, '保存活动配置')[0].click()
  await until(() => updatedPrograms.length === 1 && !wrapper.vm.savingProgram, 'program saved')
  assert.equal(updatedPrograms[0].maxClaimsPerUser, 0, 'maxClaimsPerUser=0 preserved on save')

  // 3. Negative priority (-5) is preserved when opening edit rule modal and saving
  const ruleRow = wrapper.element.querySelector('tr[data-row-key="55"]')
  assert.ok(ruleRow, 'rule row rendered')
  findButtonsByText(ruleRow, '编辑')[0].click()
  await settle()
  assert.equal(wrapper.vm.ruleForm.priority, -5, 'negative priority retained in rule modal')
  const ruleModal = [...document.querySelectorAll('.ant-modal')].find(el => visible(el) && el.textContent.includes('编辑规则'))
  findButtonsByText(ruleModal, '保存')[0].click()
  await until(() => updatedRules.length === 1 && !wrapper.vm.savingRule && !wrapper.vm.ruleDialogOpen, 'rule saved')
  assert.equal(updatedRules[0].priority, -5, 'negative priority submitted intact')

  // 4. Delete rule modal enforces >=2-char reason and forwards ?reason= query param
  findButtonsByText(ruleRow, '删除')[0].click()
  await settle()
  assert.equal(deletedCalls.length, 0, 'clicking delete opens modal without firing bare DELETE')
  const delModal = [...document.querySelectorAll('.ant-modal')].find(el => visible(el) && el.textContent.includes('删除返现规则'))
  assert.ok(delModal, 'delete rule modal opened')
  const confirmBtn = findButtonsByText(delModal, '确认删除')[0]
  assert.equal(confirmBtn.disabled, true, 'confirm button disabled when reason empty')

  const reasonInput = delModal.querySelector('[data-rule-delete-reason]')
  reasonInput.value = '删'
  reasonInput.dispatchEvent(new Event('input', { bubbles: true }))
  await settle()
  assert.equal(confirmBtn.disabled, true, 'confirm button disabled for 1-char reason')

  reasonInput.value = '  活动规则已调整  '
  reasonInput.dispatchEvent(new Event('input', { bubbles: true }))
  await settle()
  assert.equal(confirmBtn.disabled, false, 'confirm button enabled for >=2-char reason')

  confirmBtn.click()
  await until(() => deletedCalls.length === 1, 'DELETE rule issued with reason')
  assert.deepEqual(deletedCalls[0].params, { reason: '活动规则已调整' })
})

test('W3-04 RechargeOrderList disables review on terminal statuses, filters options per current status, and TicketRefundActions localizes awaiting_callback', async () => {
  currentUserStore.setStoredCurrentUser(ADMIN)
  activeHandler = ({ method, url }) => {
    if (url === '/api/recharge-orders' && method === 'get') {
      return {
        status: 200,
        data: {
          data: [
            { id: 1, userId: 2, username: 'u1', orderNo: 'ORD_PAID', paymentProvider: 'epay', paymentMethodNameSnapshot: '微信', amount: 10, status: 'paid', thirdPartyOrderNo: 'T1', createdAt: '2026-10-01T00:00:00Z' },
            { id: 2, userId: 2, username: 'u1', orderNo: 'ORD_REFUNDED', paymentProvider: 'epay', paymentMethodNameSnapshot: '微信', amount: 10, status: 'refunded', thirdPartyOrderNo: 'T2', createdAt: '2026-10-01T00:00:00Z' },
            { id: 3, userId: 2, username: 'u1', orderNo: 'ORD_CLOSED', paymentProvider: 'epay', paymentMethodNameSnapshot: '微信', amount: 10, status: 'closed', thirdPartyOrderNo: 'T3', createdAt: '2026-10-01T00:00:00Z' },
            { id: 4, userId: 2, username: 'u1', orderNo: 'ORD_WAIT', paymentProvider: 'epay', paymentMethodNameSnapshot: '微信', amount: 10, status: 'awaiting_callback', thirdPartyOrderNo: 'T4', createdAt: '2026-10-01T00:00:00Z' },
          ],
          total: 4, page: 1, pageSize: 10,
          summary: { totalAmount: 40, currentPageAmount: 40 },
        },
      }
    }
    if (url === '/api/admin/data-tasks') return { status: 200, data: { data: [], total: 0 } }
    return { status: 200, data: {} }
  }

  const { wrapper } = await mountWithRouter(RechargeOrderList, { initialPath: '/recharge-orders' })
  await until(() => wrapper.vm.dataSource.length === 4 && !wrapper.vm.tableLoading, 'recharge orders loaded')

  const rowBtn = id => findButtonsByText(wrapper.element.querySelector(`tr[data-row-key="${id}"]`), '核对状态')[0]
  assert.equal(rowBtn(1).disabled, false, 'paid row can transition to refunded')
  assert.equal(rowBtn(2).disabled, true, 'refunded terminal row disabled')
  assert.equal(rowBtn(3).disabled, true, 'closed terminal row disabled')
  assert.equal(rowBtn(4).disabled, false, 'awaiting_callback row enabled')

  // Open modal on paid row -> only refunded offered
  rowBtn(1).click()
  await settle()
  assert.deepEqual(wrapper.vm.reviewOptions.map(o => o.value), ['refunded'])

  // Close & open on awaiting_callback row -> pending & refunded offered
  findButtonsByText(document.body, '取消')[0].click()
  await settle()
  rowBtn(4).click()
  await settle()
  assert.deepEqual(wrapper.vm.reviewOptions.map(o => o.value), ['pending', 'refunded'])
})

test('W3-05 TicketRefundActions localizes awaiting_callback and TicketImageCache omits usagePercent in time mode', async () => {
  currentUserStore.setStoredCurrentUser(ADMIN)
  activeHandler = ({ method, url }) => {
    if (url === '/api/ticket-refunds/99' && method === 'get') {
      return { status: 200, data: { id: 99, kind: 'manual', status: 'pending_review', requestedCents: 500, approvedCents: 0, orderLines: [] } }
    }
    if (url === '/api/ticket-refunds/99/recharge-orders' && method === 'get') {
      return {
        status: 200,
        data: [{ id: 10, orderNo: 'ORD_CB_1', paidCents: 500, status: 'awaiting_callback', paymentMethodNameSnapshot: '支付宝', createdAt: '2026-10-01T00:00:00Z' }],
      }
    }
    if (url === '/api/admin/ticket-image-cache' && method === 'get') {
      return {
        status: 200,
        data: {
          items: [], total: 0, page: 1, pageSize: 20,
          summary: {
            totalCount: 3, totalBytes: 5 * 1024 ** 3, zeroRefCount: 0, scanStates: {},
            retention: { mode: 'time', maxAgeDays: 30, maxTotalGiB: 10, maxTotalBytes: 10 * 1024 ** 3, cleanupIntervalMinutes: 60 },
          },
        },
      }
    }
    return { status: 200, data: {} }
  }

  const refundMount = await mountWithRouter(TicketRefundActions, {
    initialPath: '/tickets',
    props: { refund: { id: 99, kind: 'manual', status: 'pending_review', requestedCents: 500 }, isAdmin: true },
  })
  await until(() => findButtonsByText(refundMount.wrapper.element, '查看充值记录').length === 1, 'refund detail ready')
  findButtonsByText(refundMount.wrapper.element, '查看充值记录')[0].click()
  await until(() => document.body.textContent.includes('ORD_CB_1'), 'refund recharge order list loaded')
  assert.match(document.body.textContent, /等待回调/)
  assert.doesNotMatch(document.body.textContent, /awaiting_callback/)

  const cacheMount = await mountWithRouter(TicketImageCache, { initialPath: '/ticket-image-cache' })
  await until(() => cacheMount.wrapper.vm.hasLoaded && !cacheMount.wrapper.vm.loading, 'ticket image cache loaded')
  assert.match(cacheMount.wrapper.text(), /未启用按大小清理/)
  assert.doesNotMatch(cacheMount.wrapper.text(), /占上限/)
})
