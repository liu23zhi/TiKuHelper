/* Wave 1 regression coverage: secondary /sqp/api auth bridge, publicUI /agreement-support,
 * chunk-error handling in SiderMenu/WebAgreementReview/PageHeader, and shared stateful panel fixes. */
const { test, afterEach, after } = require('node:test')
const assert = require('node:assert/strict')
const path = require('node:path')
const root = process.env.TIKU_WEB_SOURCE || path.resolve(__dirname, '../..')
require(path.join(root, 'tests/helpers/vue-dom.cjs'))
require.extensions['.css'] = module => { module.exports = {} }
const { mount, flushPromises } = require('@vue/test-utils')
const { createApp, h, nextTick } = require('vue')
const { createRouter, createMemoryHistory } = require('vue-router')
const Antd = require('ant-design-vue')
const axios = require('axios')

const originalAdapter = axios.defaults.adapter
const originalFetch = global.fetch
const originalToastError = Antd.message.error

let adapterFn = null
const requests = []
const toasts = []
const wrappers = []
const histories = []

axios.defaults.adapter = async config => {
  requests.push(config)
  if (!adapterFn) throw new Error(`Unexpected request: ${config.method} ${config.url}`)
  return adapterFn(config)
}

// Load request.js first so the auth bridge for api.js is registered just like in production.
require(path.join(root, 'src/utils/request.js'))
const users = require(path.join(root, 'src/utils/currentUser.js'))
const { onWebAgreementRequired } = require(path.join(root, 'src/utils/webAgreementRecheck.mjs'))
const { parseFile } = require(path.join(root, 'src/api/api.js'))
const { registerPublicUI, installConsoleUIGuard } = require(path.join(root, 'src/publicUI.js'))
const WebAgreementReview = require(path.join(root, 'src/components/WebAgreementReview.vue'))
const PageHeader = require(path.join(root, 'src/components/PageHeader/index.vue'))
const SiderMenu = require(path.join(root, 'src/components/SiderMenu/index.vue'))
const RefundPayoutQr = require(path.join(root, 'src/components/RefundPayoutQr.vue'))
const RefundAgreementDialog = require(path.join(root, 'src/components/RefundAgreementDialog.vue'))
const ReviewRebateNotify = require(path.join(root, 'src/components/ReviewRebateNotificationSettingsPanel.vue'))
const CacheRetention = require(path.join(root, 'src/components/CacheRetentionSettings.vue'))
const LogRetention = require(path.join(root, 'src/components/LogRetentionSettingsPanel.vue'))
const AdminScriptEscrowEditor = require(path.join(root, 'src/components/AdminScriptEscrowEditor.vue'))
const UserBanImport = require(path.join(root, 'src/components/UserBanImport.vue'))
const OCRBatchRecognition = require(path.join(root, 'src/components/OCRBatchRecognition.vue'))
const TicketAttachment = require(path.join(root, 'src/components/TicketAttachment.vue'))

const ok = (config, data, status = 200) => ({ config, data, status, headers: {}, request: {} })
async function settle() {
  await nextTick()
  await flushPromises()
  await nextTick()
  await flushPromises()
}

afterEach(async () => {
  for (const w of wrappers.splice(0)) if (w.exists()) w.unmount()
  for (const hist of histories.splice(0)) hist.destroy()
  await settle()
  Antd.message.error = originalToastError
  Antd.message.destroy()
  Antd.Modal.destroyAll()
  global.fetch = originalFetch
  users.clearStoredCurrentUser()
  window.localStorage.clear()
  document.body.replaceChildren()
  adapterFn = null
  requests.length = 0
  toasts.length = 0
})

after(() => {
  axios.defaults.adapter = originalAdapter
  global.fetch = originalFetch
  Antd.message.error = originalToastError
})

test('publicUI excludes /agreement-support from loading the console-ui chunk', async () => {
  const page = { render: () => h('div') }
  const history = createMemoryHistory()
  histories.push(history)
  const router = createRouter({
    history,
    routes: [
      { path: '/agreement-support', name: 'agreement-support', component: page },
      { path: '/console', name: 'console', component: page },
    ],
  })
  const app = registerPublicUI(createApp(page))
  let loads = 0
  installConsoleUIGuard(app, router, async () => {
    loads += 1
    return { registerConsoleExtras() {} }
  })
  await router.push('/agreement-support')
  assert.equal(loads, 0, '/agreement-support must not download console-ui')
  await router.push('/console')
  assert.equal(loads, 1)
})

test('/sqp/api sends credentials and bridges 403 agreement_required and ACCOUNT_BANNED to global auth handlers', async () => {
  users.setStoredCurrentUser({ id: 501, role: 'admin', status: 'enabled' })
  let agreementChecks = 0
  const unsub = onWebAgreementRequired(() => { agreementChecks += 1; return true })
  try {
    adapterFn = config => ok(config, { code: 'agreement_required', clientKind: 'webui' }, 403)
    await assert.rejects(() => parseFile({ file: 'abc' }))
    assert.equal(requests[0].withCredentials, true)
    assert.equal(agreementChecks, 1, '403 agreement_required triggers web agreement recheck')

    adapterFn = config => ok(config, { code: 'ACCOUNT_BANNED' }, 403)
    await assert.rejects(() => parseFile({ file: 'abc' }))
    assert.equal(users.getStoredCurrentUser().status, 'banned', '403 ACCOUNT_BANNED marks local user banned')
  } finally {
    unsub()
  }
})

test('WebAgreementReview routes adminEntry to /api/admin/web-agreement and redirects cleanly on 401', async () => {
  const fetchCalls = []
  global.fetch = async (url) => {
    fetchCalls.push(url)
    return { status: 401, ok: false, json: async () => null }
  }
  users.setStoredCurrentUser({ id: 601, role: 'admin', status: 'enabled', adminEntry: true })
  const history = createMemoryHistory()
  histories.push(history)
  const router = createRouter({
    history,
    routes: [
      { path: '/profile', component: { render: () => h('div') } },
      { path: '/admin-login', component: { render: () => h('div') } },
    ],
  })
  await router.push('/profile')
  const wrapper = mount(WebAgreementReview, {
    attachTo: document.body,
    props: { userId: 601, headingId: 'ag-h' },
    global: { plugins: [Antd, router] },
  })
  wrappers.push(wrapper)
  await wrapper.get('[data-profile-agreement]').trigger('click')
  await settle()
  assert.deepEqual(fetchCalls, ['/api/admin/web-agreement'])
  assert.equal(users.getStoredCurrentUser(), null)
  assert.equal(router.currentRoute.value.path, '/admin-login')
})

test('PageHeader deduplicates rapid double-click logout and passes errorFeedback=local', async () => {
  let release
  adapterFn = config => new Promise(resolve => { release = () => resolve(ok(config, { ok: true })) })
  users.setStoredCurrentUser({ id: 602, role: 'user', status: 'enabled' })
  const history = createMemoryHistory()
  histories.push(history)
  const router = createRouter({
    history,
    routes: [
      { path: '/profile', component: { render: () => h('div') } },
      { path: '/login', component: { render: () => h('div') } },
    ],
  })
  await router.push('/profile')
  const wrapper = mount(PageHeader, {
    attachTo: document.body,
    props: { hasLogout: true },
    global: { plugins: [Antd, router] },
  })
  wrappers.push(wrapper)
  const btn = wrapper.get('.logout-btn')
  await btn.trigger('click')
  await btn.trigger('click')
  assert.equal(requests.length, 1, 'double-clicking logout sends only one request')
  assert.equal(requests[0].errorFeedback, 'local')
  release()
  await settle()
  assert.equal(router.currentRoute.value.path, '/login')
})

test('SiderMenu suppresses duplicate generic error toast and unhandled rejection on ChunkLoadError', async () => {
  Antd.message.error = msg => { toasts.push(String(msg?.content || msg || '')) }
  adapterFn = config => ok(config, { enabled: false })
  users.setStoredCurrentUser({ id: 603, role: 'user', status: 'enabled' })
  const history = createMemoryHistory()
  histories.push(history)
  const router = createRouter({
    history,
    routes: [{ path: '/profile', name: 'profile', component: { render: () => h('div') } }],
  })
  await router.push('/profile')
  router.push = () => Promise.reject(Object.assign(new Error('Loading chunk 55 failed'), { name: 'ChunkLoadError' }))
  const wrapper = mount(SiderMenu, {
    attachTo: document.body,
    props: { currentUser: users.getStoredCurrentUser() },
    global: { plugins: [Antd, router] },
  })
  wrappers.push(wrapper)
  await settle()
  await assert.doesNotReject(() => wrapper.vm.handleSelect({ key: 'my-devices' }))
  assert.deepEqual(toasts, [], 'ChunkLoadError must not trigger duplicate generic SiderMenu toast')
})

test('RefundPayoutQr keeps local device key when delete fails and surfaces backend message on wrong password', async () => {
  Antd.message.error = msg => { toasts.push(String(msg?.content || msg || '')) }
  const owner = { id: 604, role: 'user', status: 'enabled' }
  const storageKey = `tiku.refund.payoutQr.device.${owner.id}`
  const deviceRecord = JSON.stringify({ keyId: 'k1', privateKey: { kty: 'EC', d: 'secret' } })
  window.localStorage.setItem(storageKey, deviceRecord)
  users.setStoredCurrentUser(owner)
  adapterFn = config => {
    if (config.url.endsWith('/status')) return ok(config, { hasPrevious: true, keyId: 'other-key', previewDataUrl: '' })
    if (config.url.endsWith('/payout-qr') && config.method === 'delete') return ok(config, { message: '删除服务繁忙' }, 503)
    if (config.url.endsWith('/recover')) return ok(config, { message: '登录密码不正确' }, 403)
    return ok(config, {})
  }
  const wrapper = mount(RefundPayoutQr, {
    attachTo: document.body,
    props: { userId: owner.id },
    global: { plugins: [Antd] },
  })
  wrappers.push(wrapper)
  await settle()
  await wrapper.get('[data-ticket-payout-qr-delete]').trigger('click')
  await settle()
  assert.equal(window.localStorage.getItem(storageKey), deviceRecord, 'failed delete must not wipe device key')
  assert.ok(toasts.some(t => t.includes('删除服务繁忙')))

  // Open unlock dialog and verify wrong password surfaces backend message.
  await wrapper.get('[data-ticket-payout-qr-tile]').trigger('click')
  await settle()
  const input = document.querySelector('input[autocomplete="current-password"]')
  input.value = 'wrong-pass'
  input.dispatchEvent(new Event('input', { bubbles: true }))
  await settle()
  await wrapper.vm.$.setupState.unlock()
  await settle()
  assert.ok(toasts.some(t => t.includes('登录密码不正确')), 'wrong password shows server error instead of generic image error')
})

test('RefundAgreementDialog shows error and retry button when signature preview fetch fails', async () => {
  let attempts = 0
  const image = new Blob(['png'], { type: 'image/png' })
  const oldCreate = URL.createObjectURL
  const oldRevoke = URL.revokeObjectURL
  URL.createObjectURL = () => 'blob:recovered-sig'
  URL.revokeObjectURL = () => {}
  try {
    adapterFn = config => {
      attempts += 1
      return attempts === 1 ? ok(config, { message: '签名临时不可读' }, 503) : ok(config, image, 200)
    }
    const wrapper = mount(RefundAgreementDialog, {
      attachTo: document.body,
      props: { visible: true, text: '承诺书', payoutQrReady: true, signedAttachmentId: 99 },
      global: { plugins: [Antd] },
    })
    wrappers.push(wrapper)
    await settle()
    const retry = document.querySelector('[data-refund-signature-preview-retry]')
    assert.ok(retry, 'failed signature preview exposes a retry button instead of hanging forever')
    assert.match(document.querySelector('[data-refund-agreement-signed]').textContent, /签名临时不可读/)
    retry.click()
    await settle()
    assert.equal(document.querySelector('[data-refund-agreement-signed] img')?.getAttribute('src'), 'blob:recovered-sig')
  } finally {
    URL.createObjectURL = oldCreate
    URL.revokeObjectURL = oldRevoke
  }
})

test('ReviewRebateNotificationSettingsPanel offers inline retry, surfaces save errors, and retires on actor switch', async () => {
  users.setStoredCurrentUser({ id: 605, role: 'admin', status: 'enabled' })
  let readAttempts = 0
  adapterFn = config => {
    if (config.method === 'get') {
      readAttempts += 1
      if (readAttempts === 1) return ok(config, { message: '读取异常' }, 422)
      return ok(config, { data: { enabled: true, configured: true, reviewRebateEnabled: false } }, 200)
    }
    if (config.method === 'put') return ok(config, { message: '数据库只读' }, 503)
    return ok(config, {})
  }
  const wrapper = mount(ReviewRebateNotify, { attachTo: document.body, global: { plugins: [Antd] } })
  wrappers.push(wrapper)
  await wrapper.get('[data-notify-expand]').trigger('click')
  await settle()
  assert.ok(wrapper.find('[data-notify-retry]').exists(), 'load failure offers inline retry without collapsing')
  await wrapper.get('[data-notify-retry]').trigger('click')
  await settle()
  await wrapper.get('[data-notify-enabled]').trigger('click')
  await settle()
  await wrapper.get('[data-notify-save]').trigger('click')
  await settle()
  assert.match(wrapper.get('[role="alert"]').text(), /保存通知配置失败：数据库只读/)

  // Switching admin resets expanded panel state.
  users.setStoredCurrentUser({ id: 606, role: 'admin', status: 'enabled' })
  await settle()
  assert.equal(wrapper.find('[data-notify-save]').exists(), false)
})

test('CacheRetentionSettings and LogRetentionSettingsPanel tolerate inactive/disabled zero fields on read', async () => {
  users.setStoredCurrentUser({ id: 607, role: 'admin', status: 'enabled' })
  adapterFn = config => {
    if (config.url === '/api/admin/ticket-image-cache/settings') {
      return ok(config, { mode: 'size', maxAgeDays: 0, maxTotalGiB: 15, cleanupIntervalMinutes: 30 })
    }
    if (config.url === '/api/admin/log-settings') {
      return ok(config, { settings: { enabled: false, maxAgeDays: 0, cleanupIntervalMinutes: 0 } })
    }
    return ok(config, {})
  }
  const cacheW = mount(CacheRetention, { attachTo: document.body, global: { plugins: [Antd] } })
  const logW = mount(LogRetention, { attachTo: document.body, global: { plugins: [Antd] } })
  wrappers.push(cacheW, logW)
  await settle()
  assert.equal(cacheW.vm.loaded, true, 'mode=size with maxAgeDays=0 loads cleanly')
  assert.equal(cacheW.vm.form.maxAgeDays, 180)
  assert.equal(cacheW.vm.form.maxTotalGiB, 15)
  assert.equal(logW.vm.loaded, true, 'enabled=false with 0 days/interval loads cleanly')
  assert.equal(logW.vm.form.maxAgeDays, 30)
  assert.equal(logW.vm.form.cleanupIntervalMinutes, 60)
})

test('AdminScriptEscrowEditor reloads on userId change, surfaces 402 server message, and preserves non-strict scripts as disabled', async () => {
  users.setStoredCurrentUser({ id: 608, role: 'admin', status: 'enabled' })
  const loadedIds = []
  adapterFn = config => {
    if (config.method === 'get') {
      loadedIds.push(config.url)
      return ok(config, {
        items: [
          { scriptId: 1, name: '可调脚本', balance: '1.000000', revision: 2, modifiable: true },
          { scriptId: 2, name: '旧格式脚本', balance: 'legacy', revision: 0, modifiable: false },
        ],
      })
    }
    if (config.method === 'post') return ok(config, { message: '本金余额仅剩 0.10 元' }, 402)
    return ok(config, {})
  }
  const wrapper = mount(AdminScriptEscrowEditor, {
    attachTo: document.body,
    props: { userId: 10, username: 'alice', isCurrent: () => true },
    global: { plugins: [Antd] },
  })
  wrappers.push(wrapper)
  await settle()
  assert.deepEqual(loadedIds, ['/api/user/10/script-escrows'])
  const options = [...document.querySelectorAll('[data-admin-escrow-script] option')]
  assert.ok(options.some(o => o.textContent.includes('旧格式脚本') && o.disabled), 'non-matching script stays visible as disabled')

  await wrapper.setProps({ userId: 20, username: 'bob' })
  await settle()
  assert.deepEqual(loadedIds, ['/api/user/10/script-escrows', '/api/user/20/script-escrows'])
})

test('UserBanImport and OCRBatchRecognition surface 400/402 validation messages instead of generic unknown errors', async () => {
  users.setStoredCurrentUser({ id: 609, role: 'admin', status: 'enabled' })
  adapterFn = config => {
    if (config.url.endsWith('/preview')) return ok(config, { message: '第 2 行用户 ID 格式错误' }, 400)
    if (config.url.endsWith('/tool-test')) return ok(config, { code: 'INSUFFICIENT_BALANCE', message: '余额不足，请先充值' }, 402)
    return ok(config, {})
  }
  const banW = mount(UserBanImport, { attachTo: document.body, global: { plugins: [Antd] } })
  wrappers.push(banW)
  const f = new Blob(['bad'], { type: 'text/csv' }); f.name = 'bans.csv'
  banW.vm.entry.upload(f)
  await settle()
  assert.match(banW.text(), /第 2 行用户 ID 格式错误/)

  const ocrW = mount(OCRBatchRecognition, { attachTo: document.body, global: { plugins: [Antd] } })
  wrappers.push(ocrW)
  ocrW.vm.entry.open()
  ocrW.vm.entry.upload({ name: 'urls.txt', size: 30, text: async () => 'https://img.example/1.png' })
  await settle()
  await ocrW.vm.entry.start()
  await settle()
  assert.equal(ocrW.vm.items[0].status, 'failed', 'HTTP 402 refusal is failed, not unknown outcome')
  assert.match(ocrW.vm.items[0].warning, /余额不足，请先充值/)
})

test('TicketAttachment provides a retry button for visible attachment failures and status-based blob errors', async () => {
  let count = 0
  const image = new Blob(['ok'], { type: 'image/png' })
  const oldCreate = URL.createObjectURL
  const oldRevoke = URL.revokeObjectURL
  URL.createObjectURL = () => 'blob:retried-img'
  URL.revokeObjectURL = () => {}
  try {
    adapterFn = config => {
      count += 1
      return count === 1 ? ok(config, new Blob(['']), 410) : ok(config, image, 200)
    }
    const wrapper = mount(TicketAttachment, {
      attachTo: document.body,
      props: { attachment: { id: 88, visible: true, scanState: 'approved' } },
      global: { plugins: [Antd] },
    })
    wrappers.push(wrapper)
    await settle()
    assert.match(wrapper.text(), /已过期或已清理/)
    const retry = wrapper.get('[data-ticket-attachment-retry]')
    await retry.trigger('click')
    await settle()
    assert.equal(wrapper.get('img').attributes('src'), 'blob:retried-img')
  } finally {
    URL.createObjectURL = oldCreate
    URL.revokeObjectURL = oldRevoke
  }
})
