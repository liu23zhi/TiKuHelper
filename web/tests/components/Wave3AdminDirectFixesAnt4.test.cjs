const { test, afterEach } = require('node:test')
const assert = require('node:assert/strict')
const path = require('node:path')
const Module = require('node:module')

const web = process.env.TIKU_WEB_SOURCE || path.resolve(__dirname, '../..')
process.env.NODE_PATH = [path.join(web, 'node_modules'), process.env.NODE_PATH].filter(Boolean).join(path.delimiter)
Module._initPaths()
require(path.join(web, 'tests/helpers/vue-dom.cjs'))
globalThis.getComputedStyle = window.getComputedStyle

const { mount, flushPromises } = require('@vue/test-utils')
const { nextTick } = require('vue')
const { createRouter, createMemoryHistory } = require('vue-router')
const Antd = require('ant-design-vue')
const axios = require('axios')
const user = require(path.join(web, 'src/utils/currentUser.js'))

const ADMIN = { id: 81001, username: 'SYNTHETIC_W3_ADMIN', role: 'admin', status: 'enabled' }
const siblingRead = require('../helpers/settings-panel-reads.cjs').settingsPanelRead

const origAdapter = axios.defaults.adapter
const putPayloads = []
let settingsDetail = null
let putReply = null
let bindingResponses = []
let tokenRows = []
const wrappers = []
const toastErrors = []
const origMessageError = Antd.message.error

Antd.message.error = function (...args) {
  toastErrors.push(String(args[0]?.content || args[0] || ''))
  return Reflect.apply(origMessageError, this, args)
}

axios.defaults.adapter = async config => {
  const method = String(config.method || 'get').toLowerCase()
  const url = String(config.url || '')
  const aux = siblingRead(config)
  if (aux) return aux
  const ok = data => ({ status: 200, data, headers: {}, config, request: { memoryOnly: true } })
  if (method === 'get' && url === '/api/system-settings') return ok({ ...settingsDetail })
  if (method === 'put' && url === '/api/system-settings') {
    const payload = typeof config.data === 'string' ? JSON.parse(config.data) : config.data
    putPayloads.push(payload)
    const reply = typeof putReply === 'function' ? putReply(payload) : (putReply || {})
    return ok(reply)
  }
  if (method === 'get' && url === '/api/payment-methods') return ok([])
  if (method === 'get' && url === '/api/refund-agreement') return ok({ text: 'ok', defaultText: 'ok', isDefault: true })
  if (method === 'get' && url === '/api/admin/bindings') {
    const next = bindingResponses.shift() || { items: [], total: 0 }
    return ok(next)
  }
  if (method === 'get' && url === '/api/access-tokens') return ok({ data: tokenRows })
  if (method === 'get' && url === '/api/user/level') return ok({ data: { deviceLimit: 5 } })
  throw new Error(`unexpected ${method} ${url}`)
}

const SystemSettings = require(path.join(web, 'src/pages/SystemSettings/index.vue'))
const AccessTokenManagement = require(path.join(web, 'src/pages/AccessTokenManagement/index.vue'))
const BindingHistory = require(path.join(web, 'src/pages/BindingHistory/index.vue'))

async function settle(times = 3) {
  for (let i = 0; i < times; i += 1) {
    await nextTick()
    await flushPromises()
  }
}

afterEach(async () => {
  for (const item of wrappers.splice(0)) {
    item.w.unmount()
    item.router?.options?.history?.destroy?.()
  }
  Antd.Modal.destroyAll()
  Antd.message.destroy()
  await settle()
  user.clearStoredCurrentUser()
  document.body.replaceChildren()
  putPayloads.length = 0
  toastErrors.length = 0
  settingsDetail = null
  putReply = null
  bindingResponses = []
  tokenRows = []
})

test.after(() => {
  axios.defaults.adapter = origAdapter
  Antd.message.error = origMessageError
})

test('SystemSettings: sensitiveWordKeyConfigured suppresses false warning, clearing legacy secrets emits __CLEAR__, handleSave writes back res.data, and 200MB floor enforced', async () => {
  user.setStoredCurrentUser(ADMIN)
  settingsDetail = {
    siteName: '题库',
    maxLogSizeBytes: 5 * 1024 * 1024 * 1024,
    minRechargeAmount: 1,
    wechatLoginEnabled: true,
    wechatScanLoginEnabled: true,
    wechatCodeLoginEnabled: true,
    wechatDefaultLoginMode: 'scan',
    smsbaoSecret: 'loaded-sms-secret',
    epayMerchantPrivateKey: 'loaded-epay-key',
    wechatApiBearerToken: 'loaded-bearer',
    captchaApiKey: 'loaded-captcha-key',
    uapiApiKey: 'uapi-valid-test-key',
    sensitiveWordCheckEnabled: false,
    sensitiveWordCheckConfigured: false,
    sensitiveWordKeyConfigured: true,
  }
  putReply = payload => ({
    ...settingsDetail,
    ...payload,
    smsbaoSecret: payload.smsbaoSecret === '__CLEAR__' ? '' : payload.smsbaoSecret,
    epayMerchantPrivateKey: payload.epayMerchantPrivateKey === '__CLEAR__' ? '' : payload.epayMerchantPrivateKey,
    wechatLoginEnabled: false,
    wechatScanLoginEnabled: false,
    wechatCodeLoginEnabled: false,
    sensitiveWordCheckEnabled: true,
    sensitiveWordCheckConfigured: true,
    sensitiveWordKeyConfigured: true,
  })

  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/system-settings', component: SystemSettings }] })
  await router.push('/system-settings'); await router.isReady()
  const w = mount(SystemSettings, { attachTo: document.body, global: { plugins: [Antd, router] } })
  wrappers.push({ w, router })
  await settle(5)

  assert.equal(w.vm.settingsLoaded, true)

  // 1. Toggling sensitiveWordCheckEnabled ON with valid key must NOT trigger missing-key alert.
  w.vm.updateSetting('sensitiveWordCheckEnabled', true)
  await settle()
  assert.equal(w.vm.effectiveSensitiveWordKeyConfigured, true)
  assert.equal(w.text().includes('已启用但未配置 UApiPro 密钥'), false)

  // 2. Clearing uapiApiKey live triggers the missing-key alert immediately, restoring hides it.
  w.vm.updateSetting('uapiApiKey', '')
  await settle()
  assert.equal(w.vm.effectiveSensitiveWordKeyConfigured, false)
  assert.equal(w.text().includes('已启用但未配置 UApiPro 密钥'), true)
  w.vm.updateSetting('uapiApiKey', 'uapi-valid-test-key')
  await settle()
  assert.equal(w.vm.effectiveSensitiveWordKeyConfigured, true)

  // 3. Reject maxLogSizeBytes < 200 MiB locally without PUT.
  w.vm.updateSetting('maxLogSizeUnit', 'MB')
  w.vm.updateSetting('maxLogSizeValue', 100)
  await settle()
  w.vm.handleSave()
  await settle()
  assert.equal(putPayloads.length, 0)
  assert.ok(toastErrors.some(msg => msg.includes('200MB')))

  // Restore valid 200 MB.
  w.vm.updateSetting('maxLogSizeValue', 200)

  // 4. Turning master wechatLoginEnabled OFF turns both child switches OFF.
  w.vm.updateSetting('wechatLoginEnabled', false)
  await settle()
  assert.equal(w.vm.formState.wechatScanLoginEnabled, false)
  assert.equal(w.vm.formState.wechatCodeLoginEnabled, false)

  // 5. Clearing loaded legacy secrets emits "__CLEAR__" on PUT, and response writes back "".
  w.vm.updateSetting('smsbaoSecret', '')
  w.vm.updateSetting('epayMerchantPrivateKey', '')
  await settle()
  await w.vm.handleSave()
  await settle(4)

  assert.equal(putPayloads.length, 1)
  assert.equal(putPayloads[0].smsbaoSecret, '__CLEAR__')
  assert.equal(putPayloads[0].epayMerchantPrivateKey, '__CLEAR__')
  assert.equal(putPayloads[0].wechatApiBearerToken, 'loaded-bearer')
  assert.equal(putPayloads[0].wechatLoginEnabled, false)
  assert.equal(w.vm.formState.smsbaoSecret, '')
  assert.equal(w.vm.formState.epayMerchantPrivateKey, '')
  assert.equal(w.vm.hasUnsavedChanges, false)
})

test('AccessTokenManagement: openEditModal normalizes uppercase DISABLED status to disabled', async () => {
  user.setStoredCurrentUser(ADMIN)
  tokenRows = [{ id: 9, name: 'legacy-token', tokenValue: 'tok_1234567890', status: 'DISABLED', totalQuotaLimit: 10, usedQuota: 0, remark: '' }]
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/adapter/token-admin', name: 'token-admin', meta: { viewMode: 'admin' }, component: AccessTokenManagement }],
  })
  await router.push('/adapter/token-admin'); await router.isReady()
  const w = mount(AccessTokenManagement, { attachTo: document.body, global: { plugins: [Antd, router] } })
  wrappers.push({ w, router })
  await settle(4)

  w.vm.openEditModal(tokenRows[0])
  await settle()
  assert.equal(w.vm.formState.status, 'disabled')

  w.vm.openEditModal({ ...tokenRows[0], status: 'ENABLED' })
  await settle()
  assert.equal(w.vm.formState.status, 'enabled')
})

test('BindingHistory: summary cards reflect exact total for filtered state and render -- for excluded state instead of 0', async () => {
  user.setStoredCurrentUser(ADMIN)
  bindingResponses = [
    { items: [{ id: 1, state: 'active', valueMasked: 'wx***1' }, { id: 2, state: 'voided', valueMasked: 'wx***2' }], total: 2 },
    { items: [{ id: 1, state: 'active', valueMasked: 'wx***1' }], total: 12 },
    { items: [{ id: 2, state: 'voided', valueMasked: 'wx***2' }], total: 7 },
  ]
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/binding-history', name: 'binding-history', component: BindingHistory }],
  })
  await router.push('/binding-history'); await router.isReady()
  const w = mount(BindingHistory, { attachTo: document.body, global: { plugins: [Antd, router] } })
  wrappers.push({ w, router })
  await settle(4)

  assert.equal(w.vm.stateCount.active, 1)
  assert.equal(w.vm.stateCount.voided, 1)

  w.vm.setFilter('state', 'active')
  w.vm.reload()
  await settle(4)
  assert.equal(w.vm.stateCount.active, 12)
  assert.equal(w.vm.stateCount.voided, null)

  w.vm.setFilter('state', 'voided')
  w.vm.reload()
  await settle(4)
  assert.equal(w.vm.stateCount.active, null)
  assert.equal(w.vm.stateCount.voided, 7)
})
