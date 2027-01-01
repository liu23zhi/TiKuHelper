/* Wave 2B regression tests for Frontend Pages R–W.
 * Exercises actual Vue SFCs + Antd + Router with an inert in-memory Axios adapter. */
const { test, afterEach, after } = require('node:test')
const assert = require('node:assert/strict')
const fs = require('node:fs')
const path = require('node:path')
const Module = require('node:module')

const web = process.env.TIKU_WEB_SOURCE || path.resolve(__dirname, '../..')
assert.ok(web && path.isAbsolute(web), 'explicit source web path required')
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
const { defineResilientAsyncComponent } = require(path.join(web, 'src/utils/chunkLoadRecovery.js'))
const loadVue = rel => { const m = require(path.join(web, rel)); return m?.default || m }
const ScriptManagement = loadVue('src/pages/ScriptManagement/index.vue')
const SystemSettings = loadVue('src/pages/SystemSettings/index.vue')
const ReviewRebateAdmin = loadVue('src/pages/ReviewRebateAdmin/index.vue')
const TicketImageCache = loadVue('src/pages/TicketImageCache/index.vue')
const TicketRefundActions = loadVue('src/pages/Tickets/TicketRefundActions.vue')
const UserList = loadVue('src/pages/UserList/index.vue')
const UserPortrait = loadVue('src/pages/UserPortrait/index.vue')
const Whitelist = loadVue('src/pages/Whitelist/index.vue')
const UserLevel = loadVue('src/pages/UserLevel/index.vue')

const ADMIN = { id: 91001, username: 'SYNTHETIC_WAVE2_ADMIN', role: 'admin', status: 'enabled', balance: 100 }
const BANNED_USER = { id: 91002, username: 'SYNTHETIC_BANNED_USER', role: 'user', status: 'banned', balance: 10 }
const DISABLED_USER = { id: 91003, username: 'SYNTHETIC_DISABLED_USER', role: 'user', status: 'disabled', balance: 10 }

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
    routes: routes || [{ path: initialPath.split('?')[0], name: 'page', component: Component, props: () => props }],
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

test('W2RW-01 ScriptManagement: tab query change keeps unsaved edits without re-firing admin GETs & reserves firmware prefix', async () => {
  currentUserStore.setStoredCurrentUser(ADMIN)
  activeHandler = ({ url }) => {
    if (url === '/api/scripts') return { status: 200, data: { data: [], total: 0, page: 1, pageSize: 10 } }
    if (url === '/api/scripts/summary') return { status: 200, data: { total: 0, enabled: 0, reserved: 0, escrowBalance: 0 } }
    if (url === '/api/script-versions') return { status: 200, data: { data: [] } }
    if (url === '/api/script-domain-settings') {
      return { status: 200, data: { domains: ['example.com'], deniedDomains: [], serverAddress: 'https://example.com', allowFullNeverExpire: true, allowShortNeverExpire: false, allowHtaHttp: false } }
    }
    if (url === '/api/script-domain-formats') return { status: 200, data: { formats: ['https://example.com/{code}'], fallbackAllowed: false, reservedHosts: [] } }
    if (url === '/api/script-escrow-policy') return { status: 200, data: { targetMicros: 5000000, minimumMicros: 1000000, multiplierMicros: 1000000 } }
    if (url === '/api/script-activation-code-price') return { status: 200, data: { price: '1.00' } }
    if (url === '/api/script-interaction-defaults') return { status: 200, data: {} }
    return { status: 200, data: {} }
  }

  const { router, wrapper } = await mountWithRouter(ScriptManagement, {
    routes: [
      { path: '/script-admin', name: 'script-admin', component: ScriptManagement },
      { path: '/scripts', name: 'scripts', component: ScriptManagement },
    ],
    initialPath: '/script-admin?tab=domains',
  })

  await until(() => activeCalls.some(c => c.url === '/api/script-domain-settings'), 'initial domain settings load')
  await until(() => !wrapper.vm.domainLoading && !wrapper.vm.billingLoading, 'admin reads settle')

  const domainCountBefore = activeCalls.filter(c => c.url === '/api/script-domain-settings').length
  const scriptsCountBefore = activeCalls.filter(c => c.url === '/api/scripts').length
  assert.ok(domainCountBefore >= 1 && scriptsCountBefore >= 1)

  // Verify firmware is in DEFAULT_RESERVED_SHORT_PREFIXES in source and runtime
  const scriptSrc = fs.readFileSync(path.join(web, 'src/pages/ScriptManagement/index.vue'), 'utf8')
  assert.match(scriptSrc, /DEFAULT_RESERVED_SHORT_PREFIXES\s*=\s*Object\.freeze\(\[[^\]]*'firmware'/)

  // Edit domainText before switching ?tab=
  const domainTextarea = wrapper.element.querySelector('textarea')
  assert.ok(domainTextarea, 'domain textarea rendered on domains tab')
  domainTextarea.value = 'edited-unsaved.example.com'
  domainTextarea.dispatchEvent(new Event('input', { bubbles: true }))
  await settle()

  // Switch tab via query (?tab=billing -> ?tab=domains) — must NOT trigger retireScope or re-fire admin GETs
  await router.replace({ path: '/script-admin', query: { tab: 'billing' } })
  await settle()
  await router.replace({ path: '/script-admin', query: { tab: 'domains' } })
  await settle()

  assert.equal(activeCalls.filter(c => c.url === '/api/script-domain-settings').length, domainCountBefore, 'tab switch must not re-fire domain settings GET')
  assert.equal(activeCalls.filter(c => c.url === '/api/scripts').length, scriptsCountBefore, 'tab switch must not re-fire scripts GET')
  const domainTextareaAfter = wrapper.element.querySelector('textarea')
  assert.equal(domainTextareaAfter.value, 'edited-unsaved.example.com', 'unsaved domain edit must survive ?tab= switch')

  // Switching actual route path (/script-admin -> /scripts) MUST still retire scope and reload
  await router.push('/scripts')
  await settle()
  await until(() => activeCalls.filter(c => c.url === '/api/scripts').length > scriptsCountBefore, 'route path switch still retires and reloads')
})

test('W2RW-02 SystemSettings / PaymentMethodPanel: refresh stays enabled on initial read failure and recovers list', async () => {
  currentUserStore.setStoredCurrentUser(ADMIN)
  let paymentStatus = 503
  activeHandler = ({ method, url }) => {
    if (url === '/api/system-settings') return { status: 200, data: { siteName: 'Wave2 Test', registerEnabled: true } }
    if (url === '/api/payment-methods' && method === 'get') {
      if (paymentStatus !== 200) return { status: paymentStatus, data: { message: 'payment read failed' } }
      return { status: 200, data: [{ id: 1, name: '微信支付', epayType: 'wxpay', enabled: true, sort: 1, iconSvg: '', remark: '' }] }
    }
    if (url.includes('proxy-status')) return { status: 200, data: { running: false } }
    if (url.includes('refund-agreement')) return { status: 200, data: { content: '', version: 'v1.0' } }
    if (url.includes('certificate-password')) return { status: 200, data: { configured: false } }
    return { status: 200, data: {} }
  }

  const { wrapper } = await mountWithRouter(SystemSettings, {
    initialPath: '/system-settings?tab=payment',
  })

  await until(() => !wrapper.vm.paymentMethodLoading && !!wrapper.vm.paymentListFailure, 'initial payment read fails')
  assert.equal(wrapper.vm.paymentMethodsLoaded, false)

  // Locate PaymentMethodPanel's 刷新 and 新增支付方式 buttons
  const paymentPanel = [...wrapper.element.querySelectorAll('.console-panel')].find(el => el.textContent.includes('支付方式管理'))
  assert.ok(paymentPanel, 'PaymentMethodPanel rendered')
  const refreshButtons = findButtonsByText(paymentPanel, '刷新')
  const createButtons = findButtonsByText(paymentPanel, '新增支付方式')
  assert.equal(refreshButtons.length, 1, 'one Refresh button in PaymentMethodPanel')
  assert.equal(createButtons.length, 1, 'one Create button in PaymentMethodPanel')
  assert.equal(refreshButtons[0].disabled, false, 'PaymentMethodPanel 刷新 button must stay enabled on initial read failure')
  assert.equal(createButtons[0].disabled, true, '新增支付方式 stays disabled when list failed to load')

  // Failure alert inside payment feedback section must have retry CTA
  const failureSection = wrapper.element.querySelector('[data-payment-method-list-feedback]')
  assert.ok(failureSection, 'payment failure alert rendered')
  const retryBtn = failureSection.querySelector('[data-action="retry-request"]')
  assert.ok(retryBtn && visible(retryBtn), 'paymentListFailure exposes retry button (重试读取)')

  // Clicking 刷新 recovers the list
  paymentStatus = 200
  refreshButtons[0].click()
  await until(() => !wrapper.vm.paymentMethodLoading && wrapper.vm.paymentMethodsLoaded, 'refresh recovers payment methods')
  assert.equal(wrapper.vm.paymentMethods.length, 1)
  assert.equal(createButtons[0].disabled, false, '新增支付方式 re-enables after successful load')
})

test('W2RW-03 ReviewRebateAdmin: !programLoaded blocks accidental POST create, and legacy storeUrl does not block PUT save', async () => {
  currentUserStore.setStoredCurrentUser(ADMIN)
  let programFail = true
  let savedPayloads = []
  activeHandler = ({ method, url, data }) => {
    if (url === '/api/admin/review-rebate/programs' && method === 'get') {
      if (programFail) return { status: 503, data: { message: 'program unavailable' } }
      return {
        status: 200,
        data: {
          data: [{
            id: 42,
            source: 'edge',
            name: '好评返现',
            storeUrl: 'chrome-extension://legacy-non-http-url',
            extensionId: 'ext-1',
            enabled: true,
            maxClaimsPerUser: 1,
            maxAmountPerUser: 5.04,
            minAgentConfidence: 0.6,
            policyVersion: 'v1',
          }],
        },
      }
    }
    if (url === '/api/admin/review-rebate/programs' && method === 'post') {
      return { status: 201, data: { id: 99 } }
    }
    if (url === '/api/admin/review-rebate/programs/42' && method === 'put') {
      savedPayloads.push(data)
      return { status: 200, data: { id: 42, source: 'edge', ...data } }
    }
    if (url === '/api/admin/review-rebate/rules') return { status: 200, data: { data: [] } }
    if (url === '/api/admin/review-rebate/claims') return { status: 200, data: { data: [], total: 0, page: 1, pageSize: 10 } }
    return { status: 200, data: {} }
  }

  const { wrapper } = await mountWithRouter(ReviewRebateAdmin, {
    initialPath: '/review-rebate-admin?tab=config',
  })

  await until(() => !wrapper.vm.loading && !!wrapper.vm.programFailure, 'initial program read fails')
  assert.equal(wrapper.vm.programLoaded, false)

  const saveBtn = findButtonsByText(wrapper.element, '保存活动配置')[0]
  assert.ok(saveBtn, '保存活动配置 button exists')
  assert.equal(saveBtn.disabled, true, '保存活动配置 must be disabled when !programLoaded')

  // Even calling saveProgram directly must never POST create while !programLoaded
  await wrapper.vm.saveProgram()
  await settle()
  assert.equal(activeCalls.filter(c => c.method === 'post' && c.url === '/api/admin/review-rebate/programs').length, 0, 'must never POST create on read failure')

  // Now recover loadProgram with legacy non-http(s) storeUrl
  programFail = false
  await wrapper.vm.loadProgram()
  await settle()
  assert.equal(wrapper.vm.programLoaded, true)
  assert.equal(wrapper.vm.programValidation, '', 'legacy non-http(s) storeUrl must not produce validation error')
  assert.equal(saveBtn.disabled, false, '保存活动配置 enabled once loaded despite legacy storeUrl')

  saveBtn.click()
  await until(() => savedPayloads.length === 1, 'PUT update succeeds')
  assert.equal(activeCalls.filter(c => c.method === 'post' && c.url === '/api/admin/review-rebate/programs').length, 0)
  assert.equal(Object.hasOwn(savedPayloads[0], 'storeUrl'), false, 'PUT payload omits legacy storeUrl')
})

test('W2RW-04 TicketImageCache: runCleanNow resets cleaning before load() so table refreshes', async () => {
  currentUserStore.setStoredCurrentUser(ADMIN)
  let listCount = 0
  activeHandler = ({ method, url }) => {
    if (url === '/api/admin/ticket-image-cache' && method === 'get') {
      listCount += 1
      return {
        status: 200,
        data: {
          items: [],
          total: 0,
          page: 1,
          pageSize: 20,
          summary: {
            totalCount: listCount === 1 ? 5 : 2,
            totalBytes: listCount === 1 ? 5000 : 2000,
            zeroRefCount: listCount === 1 ? 3 : 0,
            scanStates: {},
            retention: { maxAgeDays: 30, maxTotalGiB: 1, cleanupIntervalMinutes: 60 },
          },
        },
      }
    }
    if (url === '/api/admin/ticket-image-cache/clean' && method === 'post') {
      return { status: 200, data: { available: true, agePurged: 2, sizePurged: 1 } }
    }
    return { status: 200, data: {} }
  }

  const { wrapper } = await mountWithRouter(TicketImageCache, {
    initialPath: '/ticket-image-cache',
  })

  await until(() => listCount === 1 && !wrapper.vm.loading, 'initial cache list loaded')
  assert.equal(wrapper.vm.summary.zeroRefCount, 3)

  const cleanBtn = findButtonsByText(wrapper.element, '立即清理一次')[0]
  assert.ok(cleanBtn && !cleanBtn.disabled, 'clean button enabled')
  cleanBtn.click()

  await until(() => listCount === 2 && !wrapper.vm.loading && !wrapper.vm.cleaning, 'runCleanNow reloads cache table after clean')
  assert.equal(wrapper.vm.summary.zeroRefCount, 0, 'refreshed summary reflects cleaned state')
})

test('W2RW-05 Tickets: resilient async components render alert+refresh on chunk error & TicketRefundActions allows banned users', async () => {
  // Part A: verify Tickets/index.vue wraps all 5 async components via defineResilientAsyncComponent
  const ticketsSrc = fs.readFileSync(path.join(web, 'src/pages/Tickets/index.vue'), 'utf8')
  assert.match(ticketsSrc, /import\s*\{[^}]*defineResilientAsyncComponent[^}]*\}\s*from\s*['"]@\/utils\/chunkLoadRecovery['"]/)
  for (const name of ['TicketRefundActions', 'AccountAppealVerification', 'UserAccountSummary', 'TicketAccountActions', 'ClosureGuide']) {
    assert.match(ticketsSrc, new RegExp(`const\\s+${name}\\s*=\\s*createResilientAsyncComponent\\(`), `${name} uses resilient async loader`)
  }
  assert.doesNotMatch(ticketsSrc, /=\s*defineAsyncComponent\(/, 'no bare defineAsyncComponent calls remain in Tickets/index.vue')

  // Verify defineResilientAsyncComponent renders role="alert" + 刷新页面 button when chunk fails
  const FailingAsync = defineResilientAsyncComponent(() => Promise.reject(Object.assign(new Error('Failed to fetch dynamically imported module'), { name: 'ChunkLoadError' })))
  const asyncWrapper = mount({ render: () => h('div', [h(FailingAsync)]) }, { attachTo: document.body })
  roots.push({ app: asyncWrapper })
  await until(() => Boolean(asyncWrapper.element.querySelector('[role="alert"]')), 'resilient error fallback renders')
  const refreshBtn = asyncWrapper.element.querySelector('button[aria-label="刷新页面"]')
  assert.ok(refreshBtn, 'resilient fallback renders accessible 刷新页面 button')

  // Part B: TicketRefundActions allows status === 'banned' user to load refund detail, blocks 'disabled'
  currentUserStore.setStoredCurrentUser(BANNED_USER)
  activeHandler = ({ method, url }) => {
    if (method === 'get' && url === '/api/ticket-refunds/88') {
      return {
        status: 200,
        data: {
          id: 88,
          kind: 'manual',
          status: 'pending_review',
          requestedCents: 1000,
          approvedCents: 0,
          orderLines: [],
        },
      }
    }
    return { status: 200, data: {} }
  }

  const bannedMount = mount(TicketRefundActions, {
    attachTo: document.body,
    props: { refund: { refundId: 88, status: 'pending_review', kind: 'manual', requestedCents: 1000 }, isAdmin: false },
    global: { plugins: [Antd] },
  })
  roots.push({ app: bannedMount })
  await until(() => activeCalls.some(c => c.url === '/api/ticket-refunds/88'), 'banned user loads own refund detail')
  await settle()
  assert.ok(bannedMount.text().includes('审核中') || bannedMount.text().includes('10.00'), 'banned user views refund details')

  // Disabled user must NOT load refund detail
  activeCalls = []
  currentUserStore.setStoredCurrentUser(DISABLED_USER)
  const disabledMount = mount(TicketRefundActions, {
    attachTo: document.body,
    props: { refund: { refundId: 89, status: 'pending_review', kind: 'manual', requestedCents: 1000 }, isAdmin: false },
    global: { plugins: [Antd] },
  })
  roots.push({ app: disabledMount })
  await settle()
  assert.equal(activeCalls.filter(c => c.url === '/api/ticket-refunds/89').length, 0, 'disabled user remains blocked')
})

test('W2RW-06 UserList: applyBan refreshes list via lazy proxy handleUserList & pollWechatScanID cuts off after 3 failures', async () => {
  currentUserStore.setStoredCurrentUser(ADMIN)
  let userListGets = 0
  let wechatPollGets = 0
  activeHandler = ({ method, url }) => {
    if (method === 'get' && url.includes('/api/user') && !url.includes('wechat') && !url.includes('bans')) {
      userListGets += 1
      return {
        status: 200,
        data: {
          data: [{ id: 55, username: 'target_user', role: 'user', status: 'enabled', balance: 5, giftBalance: 0 }],
          total: 1,
          page: 1,
          pageSize: 10,
        },
      }
    }
    if (method === 'get' && url === '/api/system-settings') return { status: 200, data: { newUserBonusAmount: 0 } }
    if (method === 'get' && url.includes('/transfer-tasks')) return { status: 200, data: { data: [] } }
    if (method === 'get' && url === '/api/admin/user-bans') return { status: 200, data: { data: [], total: 0 } }
    if (method === 'post' && url === '/api/admin/user-bans') return { status: 201, data: { id: 701, userId: 55, active: true } }
    if (method === 'post' && url === '/api/public/wechat-login/qrcode') {
      return { status: 200, data: { qrcodeImageData: 'data:image/png;base64,AA==', loginToken: 'tok-wave2' } }
    }
    if (method === 'get' && url === '/api/user/wechat/scan-id') {
      wechatPollGets += 1
      return { status: 500, data: { message: 'scan backend error' } }
    }
    return { status: 200, data: {} }
  }

  const { wrapper } = await mountWithRouter(UserList, { initialPath: '/users' })
  await until(() => userListGets >= 1 && !wrapper.vm.tableLoading, 'initial user list loaded')

  // Part A: applyBan triggers lazy requestListRefresh -> handleUserList
  const ctx = wrapper.vm.userListContext
  ctx.isEditing.value = true
  ctx.visible.value = true
  ctx.formState.value = { ...ctx.formState.value, id: 55, username: 'target_user', banMode: 'permanent', banReason: '违规测试', banDurationPreset: 'permanent' }
  const beforeBanGets = userListGets
  await wrapper.vm.applyBan()
  await until(() => userListGets > beforeBanGets, 'applyBan triggers handleUserList via lazy requestListRefresh')
  assert.ok(userListGets > beforeBanGets, 'user list reloaded after ban')

  // Part B: pollWechatScanID stops after 3 consecutive failures
  await wrapper.vm.startWechatScan()
  await settle()
  // startWechatScan already triggers the 1st poll; invoke 2 more polls to hit cutoff = 3
  await wrapper.vm.pollWechatScanID()
  await settle()
  await wrapper.vm.pollWechatScanID()
  await settle()
  assert.equal(wechatPollGets, 3, '3 failed poll attempts reached')
  assert.equal(ctx.wechatScanState.failures, 3, 'failure counter reached cutoff of 3')
  assert.equal(ctx.wechatScanState.polling, false, 'polling lock released after cutoff')
  assert.equal(ctx.wechatScanLoading.value, false, 'wechatScanLoading released after cutoff')
  assert.match(ctx.wechatScanStatusText.value, /已停止轮询/, 'clear cutoff status shown to admin')
})

test('W2RW-07 UserPortrait: /user-portrait?userId=123 loads target user portrait and tolerates omitted scope', async () => {
  currentUserStore.setStoredCurrentUser(ADMIN)
  activeHandler = ({ method, url }) => {
    if (method === 'get' && url === '/api/admin/users/123/portrait') {
      return {
        status: 200,
        data: {
          // Intentionally omit `scope` to verify tolerant check when targetUserId matches
          targetUserId: 123,
          base: { userId: 123, username: 'portrait_target', role: 'user', status: 'enabled', balance: 8.5, registerSource: 'web' },
          generatedAt: '2026-11-01T00:00:00Z',
          notes: ['测试口径'],
        },
      }
    }
    return { status: 200, data: {} }
  }

  const { wrapper } = await mountWithRouter(UserPortrait, {
    initialPath: '/user-portrait?userId=123',
  })

  await until(() => activeCalls.some(c => c.url === '/api/admin/users/123/portrait') && !wrapper.vm.loading, 'user 123 portrait loaded')
  assert.equal(activeCalls.some(c => c.url === '/api/admin/portrait/overview'), false, 'must not call overview endpoint when ?userId=123 is present')
  assert.equal(wrapper.vm.failure, null, 'omitted scope with matching targetUserId must not fail validation')
  assert.ok(wrapper.text().includes('portrait_target'), 'rendered target user portrait')
})

test('W2RW-08 Whitelist: retire on logout/account switch clears exempt & delete state and resets busy flags', async () => {
  currentUserStore.setStoredCurrentUser(ADMIN)
  let resolveSlowExempt = null
  let exemptCallCount = 0
  activeHandler = ({ method, url }) => {
    if (method === 'get' && url === '/api/whitelist') {
      return { status: 200, data: { data: [{ id: 10, kind: 'ip', valueMasked: '203.0.113.*', matchType: 'exact', reason: '机房', enabled: true }], total: 1, page: 1, pageSize: 20 } }
    }
    if (method === 'get' && url === '/api/whitelist/exempt-ips') {
      exemptCallCount += 1
      if (exemptCallCount === 1) {
        return { status: 200, data: { value: '203.0.113.7\n198.51.100.0/24', items: ['203.0.113.7', '198.51.100.0/24'], count: 2 } }
      }
      return new Promise(resolve => {
        resolveSlowExempt = () => resolve({ status: 200, data: { value: '10.0.0.1', items: ['10.0.0.1'], count: 1 }, headers: {}, config: {} })
      })
    }
    return { status: 200, data: {} }
  }

  const { wrapper } = await mountWithRouter(Whitelist, { initialPath: '/whitelist?tab=exempt' })
  await until(() => wrapper.vm.hasLoadedEntries && wrapper.vm.hasLoadedExempt, 'whitelist loaded')
  assert.equal(wrapper.vm.exemptCount, 2)
  assert.equal(wrapper.vm.exemptItems.length, 2)

  // Dirty exempt input, open delete target, and start a slow exempt reload
  wrapper.vm.setExemptInput('203.0.113.99')
  wrapper.vm.confirmDelete({ id: 10, valueMasked: '203.0.113.*', reason: '机房' })
  wrapper.vm.setDeleteReason('测试删除')
  const slowLoad = wrapper.vm.loadExemptIPs()
  await settle()
  assert.equal(wrapper.vm.loadingExempt, true)

  // Logout mid-request -> retire() must clear all exempt/delete state and unlock busy flags
  currentUserStore.clearStoredCurrentUser()
  await settle()

  assert.equal(wrapper.vm.exemptInput, '')
  assert.equal(wrapper.vm.exemptSaved, '')
  assert.deepEqual(wrapper.vm.exemptItems, [])
  assert.equal(wrapper.vm.exemptCount, 0)
  assert.equal(wrapper.vm.hasLoadedExempt, false)
  assert.equal(wrapper.vm.deleteTarget, null)
  assert.equal(wrapper.vm.deleteReason, '')
  assert.equal(wrapper.vm.loadingExempt, false, 'loadingExempt must reset on retire')
  assert.equal(wrapper.vm.savingExempt, false, 'savingExempt must reset on retire')
  assert.equal(wrapper.vm.writing, false, 'writing must reset on retire')

  // Late response after logout must be ignored cleanly
  resolveSlowExempt?.()
  await slowLoad
  await settle()
  assert.equal(wrapper.vm.hasLoadedExempt, false)
  assert.equal(wrapper.vm.exemptCount, 0)
})

test('W2RW-09 UserLevel: Promise.allSettled isolates levels vs tiers failures cleanly', async () => {
  currentUserStore.setStoredCurrentUser(ADMIN)
  let levelsStatus = 200
  let tiersStatus = 503
  activeHandler = ({ method, url }) => {
    if (method === 'get' && url === '/api/admin/user-levels') {
      if (levelsStatus !== 200) return { status: levelsStatus, data: { message: 'levels down' } }
      return {
        status: 200,
        data: {
          data: [{ id: 1, name: 'VIP1', rank: 1, minRechargeTotal: 10, minConsumptionTotal: 5, deviceLimit: 2, description: '', enabled: true }],
        },
      }
    }
    if (method === 'get' && url === '/api/admin/recharge-promotion-tiers') {
      if (tiersStatus !== 200) return { status: tiersStatus, data: { message: 'tiers down' } }
      return {
        status: 200,
        data: {
          source: 'table',
          rows: [{ threshold: 50, rate: 0.1, enabled: true }],
          quickAmounts: { showBonusBadge: true, badgeDisplayMode: 'percent', rows: [{ amount: 50, showBonusBadge: true, badgeDisplayMode: 'auto', customBadgeText: '' }] },
        },
      }
    }
    return { status: 200, data: {} }
  }

  // Case 1: tiers fail, levels succeed -> levels panel still loads and stays editable
  const { wrapper } = await mountWithRouter(UserLevel, { initialPath: '/user-levels' })
  await until(() => !wrapper.vm.loading, 'initial UserLevel settled')
  assert.equal(wrapper.vm.levelsLoaded, true, 'levelsLoaded is true despite tiers 503')
  assert.equal(wrapper.vm.tiersLoaded, false, 'tiersLoaded is false on tiers 503')
  assert.equal(wrapper.vm.levels.length, 1, 'levels rendered')
  const addLevelBtn = findButtonsByText(wrapper.element, '新增等级')[0]
  assert.ok(addLevelBtn && !addLevelBtn.disabled, '新增等级 remains editable when only tiers failed')

  // Case 2: fresh mount where levels fail (503) and tiers succeed (200) -> tiers panel still loads and stays editable
  levelsStatus = 503
  tiersStatus = 200
  const { wrapper: wrapper2 } = await mountWithRouter(UserLevel, { initialPath: '/user-levels' })
  await until(() => !wrapper2.vm.loading, 'second UserLevel load settled')
  assert.equal(wrapper2.vm.levelsLoaded, false, 'levelsLoaded false on initial levels 503')
  assert.equal(wrapper2.vm.tiersLoaded, true, 'tiersLoaded true despite levels 503')
  const saveTiersBtn = findButtonsByText(wrapper2.element, '保存档位')[0]
  assert.ok(saveTiersBtn && !saveTiersBtn.disabled, '保存档位 remains editable when only levels failed')
})
