const { test, afterEach } = require('node:test')
const assert = require('node:assert/strict')
const path = require('node:path'), Module = require('node:module')
const web = process.env.TIKU_WEB_SOURCE || path.resolve(__dirname, '../..')
require(path.join(web, 'tests/helpers/vue-dom.cjs'))
globalThis.getComputedStyle = window.getComputedStyle
const { mount, flushPromises } = require('@vue/test-utils')
const { nextTick, defineComponent, h, toRaw } = require('vue')
const Antd = require('ant-design-vue')
const zhCN = require('ant-design-vue/lib/locale/zh_CN').default
const user = require(path.join(web, 'src/utils/currentUser.js'))
const { buildAISearchConfigSavePayload } = require(path.join(web, 'src/utils/aiSearchModelHelpers.mjs'))

const ADMIN_A = { id: 8801, role: 'admin', status: 'enabled', balance: 10 }
const ADMIN_B = { id: 8802, role: 'admin', status: 'enabled', balance: 20 }
const CONFIG = {
  enabled: true,
  baseUrl: 'https://fixture.invalid/v1',
  apiKey: 'SYNTHETIC_PROGRESSIVE_KEY',
  model: 'gpt-6.1-sol',
  manualModels: ['gpt-6.1-sol'],
  prompt: 'SYNTHETIC_PROMPT',
  remark: '',
  temperature: 0,
  topP: 0,
  maxAISearchModelCalls: 4,
  maxAISearches: 3,
  maxAISearchRetries: 3,
  searchPricePerCall: 0.01,
  maxAIWebReads: 5,
  webReadPricePerCall: 0.01,
  imageOCRPricePerCall: 0.01,
  aiBillingStrategy: 'staged',
  enableAIStagedTokenBilling: true,
  smoothAIStagedTokenMultiplier: true,
  stagedTokenMultiplierPoints: [{ tokens: '0', multiplier: 10 }, { tokens: '1200', multiplier: 8 }],
  progressiveBillingConfig: {
    minFee: 0.022,
    tiers: [
      { baseAmount: 0, marginalMultiplier: 2.15 },
      { baseAmount: 0.003, marginalMultiplier: 0.6 },
      { baseAmount: 0.012, marginalMultiplier: 0.55 },
    ],
  },
}

const wrappers = [], notices = [], copiedPayloads = []
const apiPath = path.join(web, 'src/api/TikuComponentApi.js'), api = new Module(apiPath)
api.loaded = true
api.exports = {
  getAIOCRCacheStatus: () => Promise.resolve({ status: 200, data: { configured: false, entries: 0 } }),
  getAISearchConfig: () => Promise.resolve({ status: 200, data: structuredClone(CONFIG) }),
  getAIModelPrices: () => Promise.resolve({ status: 200, data: [] }),
  updateAISearchConfig: () => Promise.resolve({ status: 200, data: structuredClone(CONFIG) }),
}
require.cache[apiPath] = api

Object.defineProperty(navigator, 'clipboard', {
  configurable: true,
  value: {
    writeText: async text => { copiedPayloads.push(text) },
  },
})

for (const level of ['success', 'error', 'warning', 'info']) {
  const original = Antd.message[level]
  Antd.message[level] = (...args) => { notices.push({ level, content: args[0] }); return original(...args) }
}

const Page = require(path.join(web, 'src/pages/AISearchConfig/index.vue'))
async function settle() { await nextTick(); await flushPromises(); await nextTick(); await flushPromises(); await nextTick() }
async function start() {
  user.setStoredCurrentUser(ADMIN_A)
  const Host = defineComponent({ setup: () => () => h(Antd.ConfigProvider, { locale: zhCN }, { default: () => h(Page) }) })
  const root = mount(Host, { attachTo: document.body, global: { plugins: [Antd] } })
  wrappers.push(root)
  await settle()
  return root.findComponent(Page)
}

afterEach(async () => {
  for (const wrapper of wrappers.splice(0)) wrapper.unmount()
  Antd.Modal.destroyAll(); Antd.message.destroy(); await settle(); document.body.replaceChildren()
  user.clearStoredCurrentUser()
  notices.length = copiedPayloads.length = 0
})

test('staged switches share the main form, have separate descriptions and retain the smoothing preference', async () => {
  const w = await start()
  w.vm.setActiveTab('billing')
  await settle()
  const form = w.get('form.ai-config-form')
  assert.equal(form.find('form').exists(), false)
  const switches = form.findAll('.staged-billing-settings [role="switch"]')
  assert.equal(switches.length, 2)
  for (const [i, toggle] of switches.entries()) {
    const item = toggle.element.closest('.ant-form-item')
    assert.equal(item.querySelector('label').control, toggle.element)
    const hint = document.getElementById(toggle.attributes('aria-describedby'))
    assert.ok(hint?.textContent.includes(i ? '线性变化' : '总 token 数'))
    assert.equal(hint.parentElement, item.parentElement)
  }
  await switches[0].trigger('click')
  await settle()
  assert.equal(w.vm.formState.aiBillingStrategy, 'disabled')
  assert.ok(switches[1].element.disabled)
  await switches[0].trigger('click')
  await settle()
  assert.equal(w.vm.formState.aiBillingStrategy, 'staged')
  assert.equal(switches[1].attributes('aria-checked'), 'true')
  assert.equal(switches[1].element.disabled, false)
})

test('a pending JSON edit cannot be overwritten by the strategy selector', async () => {
  const w = await start()
  w.vm.switchBillingEditorMode('json')
  await settle()
  assert.equal(w.find('.staged-billing-settings').exists(), false)
  const draft = '{"aiBillingStrategy":"disabled"}'
  await w.get('.billing-json-editor textarea').setValue(draft)
  await settle()
  assert.equal(w.vm.hasUnsavedChanges, true)
  const radios = w.findAll('.billing-strategy-panel__selector input[type="radio"]')
  assert.equal(radios.length, 3)
  assert.ok(radios.every(radio => radio.element.disabled))
  w.vm.selectBillingStrategy('progressive')
  assert.equal(w.vm.billingConfigJsonText, draft)
  assert.equal(w.vm.formState.aiBillingStrategy, 'staged')
  w.vm.switchBillingEditorMode('form')
  await settle()
  assert.equal(w.vm.formState.aiBillingStrategy, 'disabled')
  assert.ok(radios.every(radio => !radio.element.disabled))
})

test('refresh discards only the confirmed JSON draft after a successful read', async () => {
  const w = await start()
  w.vm.switchBillingEditorMode('json')
  const saved = w.vm.billingConfigJsonText
  w.vm.handleBillingJsonInput('{"unfinished"')
  const first = w.vm.loadConfig(w.vm.currentConfigSnapshot, w.vm.billingConfigJsonText)
  w.vm.handleBillingJsonInput('{"newer"')
  await first
  assert.equal(w.vm.billingConfigJsonText, '{"newer"')
  assert.equal(w.vm.hasUnsavedChanges, true)
  await w.vm.loadConfig(w.vm.currentConfigSnapshot, w.vm.billingConfigJsonText)
  assert.equal(w.vm.billingConfigJsonText, saved)
  assert.equal(w.vm.billingConfigJsonError, '')
  assert.equal(w.vm.hasUnsavedChanges, false)
})

test('switches to progressive strategy, syncs with JSON mode, supports copy & paste import, and blocks invalid JSON', async () => {
  const w = await start()
  assert.equal(w.vm.formState.aiBillingStrategy, 'staged')
  assert.equal(w.vm.formState.enableAIStagedTokenBilling, true)

  // Switch to Scheme B via component method (matching radio selection)
  w.vm.selectBillingStrategy('progressive')
  await settle()
  assert.equal(w.vm.formState.aiBillingStrategy, 'progressive')
  assert.equal(w.vm.formState.enableAIStagedTokenBilling, false)
  assert.ok(w.element.querySelector('.progressive-billing-editor'), 'progressive table is visible')
  assert.equal(w.find('.staged-billing-settings').exists(), false)
  assert.ok(w.find('input[aria-label="第 2 档边际倍率"]').exists())
  assert.equal(w.element.querySelector('.staged-points-editor'), null, 'staged table hides in progressive form mode')

  // Copy JSON exports canonical Scheme B payload
  await w.vm.copyBillingConfigJson()
  assert.equal(copiedPayloads.length, 1)
  const copied = JSON.parse(copiedPayloads[0])
  assert.equal(copied.aiBillingStrategy, 'progressive')
  assert.equal(copied.progressiveBillingConfig.minFee, 0.022)
  assert.equal(copied.progressiveBillingConfig.tiers.length, 3)

  // Switch to JSON mode and paste custom Scheme B config
  w.vm.switchBillingEditorMode('json')
  await settle()
  assert.equal(w.vm.billingEditorMode, 'json')
  const pasted = JSON.stringify({
    minFee: 0.024,
    tiers: [
      { baseAmount: 0, marginalMultiplier: 2.0 },
      { baseAmount: 0.004, marginalMultiplier: 0.5 },
      { baseAmount: 0.05, marginalMultiplier: 0.35 },
    ],
  }, null, 2)
  w.vm.handleBillingJsonInput(pasted)
  await settle()
  assert.equal(w.vm.billingConfigJsonError, '')
  assert.equal(w.vm.applyBillingConfigJson(), true)
  await settle()

  // Switch back to visual form and verify exact sync + save payload
  w.vm.switchBillingEditorMode('form')
  await settle()
  assert.equal(w.vm.formState.progressiveBillingConfig.minFee, 0.024)
  assert.equal(w.vm.formState.progressiveBillingConfig.tiers.length, 3)
  const payload = buildAISearchConfigSavePayload(toRaw(w.vm.formState), CONFIG.baseUrl)
  assert.equal(payload.aiBillingStrategy, 'progressive')
  assert.equal(payload.enableAIStagedTokenBilling, false)
  assert.deepEqual(payload.progressiveBillingConfig, {
    minFee: 0.024,
    tiers: [
      { baseAmount: 0, marginalMultiplier: 2 },
      { baseAmount: 0.004, marginalMultiplier: 0.5 },
      { baseAmount: 0.05, marginalMultiplier: 0.35 },
    ],
  })

  // Invalid JSON is rejected without mutating formState
  w.vm.switchBillingEditorMode('json')
  await settle()
  w.vm.handleBillingJsonInput('{"minFee": -0.5, "tiers": []}')
  await settle()
  assert.match(w.vm.billingConfigJsonError, /保底起步价/)
  assert.equal(w.vm.applyBillingConfigJson(), false)
  assert.equal(w.vm.formState.progressiveBillingConfig.minFee, 0.024)
})

test('principal switch retires JSON editor draft cleanly', async () => {
  const w = await start()
  w.vm.switchBillingEditorMode('json')
  w.vm.handleBillingJsonInput('{"broken"')
  await settle()
  assert.equal(w.vm.billingEditorMode, 'json')
  user.setStoredCurrentUser(ADMIN_B)
  await settle()
  assert.equal(w.vm.billingEditorMode, 'form')
  assert.equal(w.vm.billingConfigJsonText, '')
  assert.equal(w.vm.billingConfigJsonError, '')
})
