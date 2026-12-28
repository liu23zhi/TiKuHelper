/* Actual Vue 3/Antd 4/router/current-user ownership; read-only synthetic GETs.
 * The immutable one-shot DOM RED under external probe/ is reused, never replayed.
 * Identical fixture in B/M/R; no real IO, settings save, payment or provider calls.
 * jsdom names/focus are not screen-reader, contrast, geometry or WCAG certification. */
const { test, afterEach } = require('node:test')
const assert = require('node:assert/strict'), path = require('node:path'), Module = require('node:module')
const web = process.env.TIKU_WEB_SOURCE || path.resolve(__dirname, '../..')
process.env.NODE_PATH = [path.join(web, 'node_modules'), process.env.NODE_PATH].filter(Boolean).join(path.delimiter)
Module._initPaths()
require(process.env.UI_TEST_HELPER || path.join(web, 'tests/helpers/vue-dom.cjs'))
require.extensions['.css'] = module => { module.exports = {} }
globalThis.getComputedStyle = window.getComputedStyle
for (const key of ['DOMParser', 'HTMLInputElement', 'HTMLButtonElement', 'HTMLDivElement', 'HTMLVideoElement', 'HTMLAudioElement', 'CustomEvent']) globalThis[key] = window[key]
window.scrollTo = () => {}
const { mount, flushPromises } = require('@vue/test-utils')
const { nextTick, defineComponent, h } = require('vue')
const { createRouter, createMemoryHistory } = require('vue-router')
const Antd = require('ant-design-vue')
const user = require(path.join(web, 'src/utils/currentUser.js'))
const ADMIN = { id: 77941, role: 'admin', username: 'SYNTHETIC_SETTINGS_ACCESSIBILITY_ADMIN', balance: 3.234567 }
const detail = {
  siteName: '合成只读站点', maxLogSizeBytes: 2 * 1024 * 1024 * 1024, registerEnabled: true, newUserBonusAmount: 0.123456, minRechargeAmount: 1.25,
  epayVersion: 'v2', epayGatewayUrl: 'https://synthetic-pay.invalid/submit.php', epayPartnerId: 'SYNTHETIC_PID', epayPlatformPublicKey: 'SYNTHETIC_PLATFORM', epayMerchantPrivateKey: 'SYNTHETIC_PRIVATE',
  epayNotifyUrl: 'https://synthetic-site.invalid/api/payment/notify', epayReturnUrl: 'https://synthetic-site.invalid/adapter/recharge/result',
  smsProvider: 'smsbao', smsbaoUsername: 'SYNTHETIC_SMS_USER', smsbaoSecret: 'SYNTHETIC_SMS_SECRET', smsCodeSignName: '合成签名', smsCodeTemplate: 'SYNTHETIC {sign} {code}', smsLoginEnabled: true,
  wechatLoginEnabled: true, wechatScanLoginEnabled: true, wechatCodeLoginEnabled: true, wechatDefaultLoginMode: 'code', wechatCodeStaticQrcodeUrl: 'https://synthetic-static.invalid/qr.png',
  wechatApiBaseUrl: 'https://synthetic-wechat.invalid', wechatApiBearerToken: 'SYNTHETIC_BEARER', captchaProvider: 'remote', captchaApiBaseUrl: 'https://synthetic-captcha.invalid', captchaApiKey: 'SYNTHETIC_CAPTCHA', captchaType: 'ROTATE',
  smsbaoCredentialType: 'password', smsbaoRegionMode: 'domestic', uapiApiKey: 'SYNTHETIC_UAPI',
}
const zero = { hits: 0, misses: 0, shared: 0 }
const metrics = { schemaVersion: 1, startedAt: '2026-10-29T00:00:00Z', uptimeSeconds: 1, http: { total: 7, inFlight: 0, failed: 0, latencyCount: 0, latencyTotalMillis: 0, latencyMaxMillis: 0, buckets: [] }, cache: { search: zero, fallback: zero }, billing: { attempts: 0, successes: 0, failures: 0 } }
const LABELS = ["网站名称", "保留站点 Host", "可信代理 IP", "记录无答案的问题", "搜索索引", "JWT 签名密钥", "最大日志大小", "允许公开注册", "新用户赠送金额", "充值最低金额", "闲置设备自动移除", "允许用户关闭自动移除", "设备管理入口", "开启短信登录", "开启微信登录", "启用黑名单", "启用敏感词检测", "微信扫描", "微信验证码", "默认微信方式", "微信 API 地址", "Bearer Token", "验证码二维码", "验证码提供方", "远程服务地址", "远程服务 Key", "验证码类型", "UApiPro API 密钥", "接口版本", "网关地址", "商户编号", "平台公钥", "商户私钥", "网站 Base 地址", "异步通知地址", "同步跳转地址", "短信提供方", "短信宝用户名", "短信宝密钥", "凭证类型", "发送区域", "短信签名", "验证码模板"]
const SECRET_LABELS = ['Bearer Token', '远程服务 Key', 'UApiPro API 密钥', '平台公钥', '商户私钥', '短信宝密钥']
const wrappers = [], reads = [], mutations = [], network = [], runtimeErrors = []
const clone = value => JSON.parse(JSON.stringify(value))
const compact = value => String(value || '').replace(/\s+/g, ' ').trim()
function denyIO(kind) { network.push(kind); throw new Error('FORBIDDEN_SETTINGS_FORM_IO_' + kind) }
function denyMutation(name) { mutations.push(name); throw new Error('FORBIDDEN_SETTINGS_FORM_MUTATION_' + name) }
function read(name, data) { reads.push({ name, actorId: user.getStoredCurrentUser()?.id }); return Promise.resolve({ status: 200, data: clone(data) }) }
const apiPath = path.join(web, 'src/api/TikuComponentApi.js'), api = new Module(apiPath); api.loaded = true
const getters = { getGatewayCertificatePasswordState: feedback => {
  assert.deepEqual(feedback, {errorFeedback:'local'})
  return read('getGatewayCertificatePasswordState', {count:0,updatedAt:''})
}, getRefundAgreement: () => Promise.resolve({status:200,data:{text:'fixture',defaultText:'fixture',isDefault:true}}), getSystemSettings: () => read('getSystemSettings', detail), getPaymentMethods: () => read('getPaymentMethods', []), getSystemMetrics: () => read('getSystemMetrics', metrics) }
api.exports = new Proxy(getters, { get(target, key) { if (key === '__esModule' || key === 'then') return undefined; return key in target ? target[key] : () => denyMutation(String(key)) } })
require.cache[apiPath] = api
window.XMLHttpRequest.prototype.open = function () { return denyIO('XHR') }
globalThis.fetch = window.fetch = () => denyIO('FETCH')
globalThis.WebSocket = window.WebSocket = class { constructor() { denyIO('WEBSOCKET') } }
for (const name of ['node:http', 'node:https']) { const transport = require(name); transport.request = () => denyIO(name); transport.get = () => denyIO(name) }
for (const name of ['node:net', 'node:tls']) { const transport = require(name); transport.connect = () => denyIO(name); if ('createConnection' in transport) transport.createConnection = () => denyIO(name) }
window.addEventListener('error', event => runtimeErrors.push(String(event.error?.stack || event.message)))
window.addEventListener('unhandledrejection', event => runtimeErrors.push(String(event.reason?.stack || event.reason)))
// The page mounts adjacent real panels; permit only their known synthetic GETs.
const siblingRead = require('../helpers/settings-panel-reads.cjs').settingsPanelRead
const siblingAxios = require('axios'), originalSiblingAdapter = siblingAxios.defaults.adapter, unplannedSiblingReads = []
siblingAxios.defaults.adapter = async config => {
  const reply = siblingRead(config)
  if (!reply) { unplannedSiblingReads.push([config.method,config.url]); throw new Error('Unplanned settings-panel request') }
  return reply
}
require('node:test').afterEach(() => assert.deepEqual(unplannedSiblingReads.splice(0), []))
require('node:test').after(() => { siblingAxios.defaults.adapter = originalSiblingAdapter })
const Page = require(path.join(web, 'src/pages/SystemSettings/index.vue'))
async function settle() { await nextTick(); await flushPromises(); await nextTick(); await flushPromises() }
function visible(node) {
  if (!node?.isConnected) return false
  for (let item = node; item && item.nodeType === 1; item = item.parentElement) {
    const style = window.getComputedStyle(item)
    if (item.hidden || item.inert || item.getAttribute('aria-hidden') === 'true' || style.display === 'none' || style.visibility === 'hidden') return false
  }
  return true
}
const controlSelector = 'input:not([type="hidden"]), textarea, select, [role="combobox"], [role="spinbutton"], button[role="switch"]'
function form(w) { const node = w.element.querySelector('form.settings-form'); assert.ok(node, 'actual main form mounted'); return node }
function fields(w) {
  return [...form(w).querySelectorAll('.ant-form-item')].map(item => {
    const label = item.querySelector('.ant-form-item-label > label')
    const controls = [...item.querySelectorAll(controlSelector)].filter(control => control.closest('.ant-form-item') === item && visible(control))
    return { item, label, text: compact(label?.textContent), controls }
  }).filter(entry => visible(entry.label))
}
function ariaNodes(control) {
  return String(control.getAttribute('aria-labelledby') || '').split(/\s+/).filter(Boolean).map(id => document.getElementById(id))
}
function name(control) {
  const refs = ariaNodes(control)
  assert.ok(refs.every(node => node && visible(node)), 'every aria-labelledby reference exists and is visible')
  return compact(refs.map(node => node.textContent).join(' ')) || compact(control.getAttribute('aria-label')) || compact([...(control.labels || [])].filter(visible).map(label => label.textContent).join(' '))
}
function associated(entry, control) {
  const { label, text } = entry
  const native = label.control === control && [...(control.labels || [])].includes(label)
  const contextualLogUnit = text === '最大日志大小' && [...(control.labels || [])].some(node => visible(node) && compact(node.textContent) === '最大日志大小 单位' && node.control === control)
  const aria = ariaNodes(control).some(node => node && visible(node) && (node === label || label.contains(node)))
  assert.ok(native || aria || contextualLogUnit, 'visible Chinese label names its exact native control, not name/placeholder/title/adjacency: ' + text)
  assert.ok(control.id, 'actual stable control id: ' + text)
  assert.equal(document.getElementById(control.id), control, 'global id resolves own native control: ' + text)
  assert.ok(name(control).includes(text), 'accessible name retains original Chinese field: ' + text)
  if (native) assert.equal(label.htmlFor, control.id, 'for targets native control, never Antd wrapper: ' + text)
}
const TAB_KEYS = ['site', 'auth', 'payment', 'risk', 'storage']
async function activateTab(w, tabKey) { w.vm.setActiveTab(tabKey); await settle() }
async function allFieldsAcrossTabs(w) {
  const collected = []
  for (const tab of TAB_KEYS) {
    await activateTab(w, tab)
    for (const entry of fields(w)) collected.push({ ...entry, tab })
  }
  return collected
}
async function fieldInAnyTab(w, text) {
  for (const tab of TAB_KEYS) {
    await activateTab(w, tab)
    const found = fields(w).filter(entry => entry.text === text)
    if (found.length) {
      assert.equal(found.length, 1, 'one original visible label: ' + text)
      return found[0]
    }
  }
  assert.fail('label not found across settings tabs: ' + text)
}
async function idsAcrossTabs(w) {
  const result = []
  for (const tab of TAB_KEYS) {
    await activateTab(w, tab)
    for (const entry of fields(w)) {
      for (const control of entry.controls) {
        associated(entry, control)
        result.push(control.id)
      }
    }
  }
  return result
}
async function mountPages(count = 1) {
  user.setStoredCurrentUser(ADMIN)
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/system-settings', component: { render: () => null } }, { path: '/elsewhere', component: { render: () => null } }] })
  await router.push('/system-settings'); await router.isReady()
  const Host = defineComponent({ setup: () => () => h('div', Array.from({ length: count }, (_, key) => h(Page, { key }))) })
  const host = mount(Host, { attachTo: document.body, global: { plugins: [Antd, router], config: { errorHandler: error => runtimeErrors.push(String(error?.stack || error)) } } })
  wrappers.push(host); await settle()
  const pages = host.findAllComponents(Page)
  assert.equal(pages.length, count)
  for (const page of pages) { assert.equal(page.vm.settingsLoaded, true); assert.equal(page.vm.paymentMethodsLoaded, true); assert.deepEqual([...page.vm.paymentMethods], []); assert.equal(page.vm.paymentMethodVisible, false) }
  assert.equal(document.querySelector('.ant-modal'), null, 'no payment dialog opened')
  assert.equal(reads.length, count * 3, 'only settings, payment, and certificate metadata reads; diagnostics belong to server details')
  return pages
}
function type(control, value) { control.value = value; control.dispatchEvent(new Event('input', { bubbles: true })); control.dispatchEvent(new Event('change', { bubbles: true })) }
afterEach(async () => {
  for (const wrapper of wrappers.splice(0)) if (wrapper.exists()) wrapper.unmount()
  Antd.message.destroy(); Antd.Modal.destroyAll(); await settle(); user.clearStoredCurrentUser(); document.body.replaceChildren()
  assert.deepEqual(network.splice(0), [], 'ZERO_REAL_IO'); assert.deepEqual(mutations.splice(0), [], 'ZERO_MUTATIONS'); assert.deepEqual(runtimeErrors.splice(0), [], 'ZERO_RUNTIME_ERRORS'); reads.length = 0
})
test('Settings original positives preserve 2 GB, six-decimal bonus, fixed/derived states and six masked synthetic secrets', async () => {
  const [w] = await mountPages()
  assert.equal((await fieldInAnyTab(w, '网站名称')).controls[0].value, detail.siteName)
  assert.equal(w.vm.formState.maxLogSizeValue, 2); assert.equal(w.vm.formState.maxLogSizeUnit, 'GB')
  assert.equal((await fieldInAnyTab(w, '允许公开注册')).controls[0].getAttribute('aria-checked'), 'true')
  assert.equal((await fieldInAnyTab(w, '新用户赠送金额')).controls[0].value, '0.123456')
  for (const text of ['接口版本', '短信提供方']) assert.equal((await fieldInAnyTab(w, text)).controls[0].disabled, true)
  for (const text of ['异步通知地址', '同步跳转地址']) assert.equal((await fieldInAnyTab(w, text)).controls[0].readOnly, true)
  const secretFields = ['wechatApiBearerToken', 'captchaApiKey', 'uapiApiKey', 'epayPlatformPublicKey', 'epayMerchantPrivateKey', 'smsbaoSecret']
  for (let index = 0; index < SECRET_LABELS.length; index++) {
    const text = SECRET_LABELS[index], control = (await fieldInAnyTab(w, text)).controls[0]
    assert.equal(control.type, 'password'); assert.equal(control.value, detail[secretFields[index]])
  }
  assert.equal(w.vm.hasUnsavedChanges, false)
  assert.deepEqual(reads.map(entry => entry.name).sort(), ['getGatewayCertificatePasswordState', 'getPaymentMethods', 'getSystemSettings'].sort())
})
test('Settings visible Chinese form labels across tabs cover all 41 editable inputs and switches', async () => {
  const [w] = await mountPages(), entries = await allFieldsAcrossTabs(w)
  assert.deepEqual([...entries.map(entry => entry.text)].sort(), [...LABELS].sort())
  assert.equal(entries.length, LABELS.length); assert.equal(entries.reduce((sum, entry) => sum + entry.controls.length, 0), 41)
  assert.equal(new Set(await idsAcrossTabs(w)).size, 41, 'no duplicate actual control IDs')
})
test('Settings maximum log size has separately precise visible value/unit names and exact focus targets', async () => {
  const [w] = await mountPages(), entry = await fieldInAnyTab(w, '最大日志大小')
  assert.equal(entry.controls.length, 2)
  const [value, unit] = entry.controls
  associated(entry, value); associated(entry, unit)
  assert.equal(name(value), '最大日志大小 数值'); assert.equal(name(unit), '最大日志大小 单位')
  for (const [control, text] of [[value, '数值'], [unit, '单位']]) {
    const label = [...entry.item.querySelectorAll('label')].find(node => compact(node.textContent) === (text === '单位' ? '最大日志大小 单位' : text))
    assert.ok(label, 'visible sublabel: ' + text); assert.equal(label.control, control)
    control.focus(); await nextTick(); assert.equal(document.activeElement, control, 'associated native control accepts exact focus: ' + text)
  }
  entry.label.click(); await nextTick(); assert.equal(document.activeElement, value, 'original Antd label click focuses the exact numeric control')
})
test('Settings original single-control labels focus native enabled controls without changing synthetic values', async () => {
  const [w] = await mountPages(), original = clone(w.vm.formState)
  for (const tab of TAB_KEYS) {
    await activateTab(w, tab)
    for (const entry of fields(w)) {
      if (entry.controls.length !== 1 || entry.controls[0].disabled) continue
      const control = entry.controls[0]; associated(entry, control)
      if (control.getAttribute('role') === 'switch') control.focus(); else entry.label.click()
      await nextTick()
      assert.equal(document.activeElement, control, 'original label focuses exact actual control: ' + entry.text + ' focused=' + document.activeElement.outerHTML)
    }
  }
  assert.deepEqual(clone(w.vm.formState), original, 'label focus does not rewrite business/secret fields')
  assert.equal(w.vm.hasUnsavedChanges, false)
})
test('Settings two instances in one Vue app have distinct stable IDs, own focus and independent models', async () => {
  const [a, b] = await mountPages(2), aIds = await idsAcrossTabs(a), bIds = await idsAcrossTabs(b)
  assert.equal(new Set([...aIds, ...bIds]).size, 82, 'same-app instance IDs never collide')
  const aa = await fieldInAnyTab(a, '网站名称'), bb = await fieldInAnyTab(b, '网站名称'); associated(aa, aa.controls[0]); associated(bb, bb.controls[0])
  bb.label.click(); await nextTick(); assert.equal(document.activeElement, bb.controls[0])
  type(aa.controls[0], '合成实例A独立草稿'); await settle()
  assert.equal(a.vm.formState.siteName, '合成实例A独立草稿'); assert.equal(b.vm.formState.siteName, detail.siteName)
  assert.equal(a.vm.hasUnsavedChanges, true); assert.equal(b.vm.hasUnsavedChanges, false)
  a.vm.$forceUpdate(); b.vm.$forceUpdate(); await settle()
  assert.deepEqual(await idsAcrossTabs(a), aIds); assert.deepEqual(await idsAcrossTabs(b), bIds)
})
test('Settings conditional remote-captcha controls reuse stable IDs after ordinary rerender and mode reentry', async () => {
  const [w] = await mountPages(), before = await idsAcrossTabs(w), snapshot = clone(w.vm.formState)
  w.vm.$forceUpdate(); await settle(); assert.deepEqual(await idsAcrossTabs(w), before)
  await activateTab(w, 'auth')
  w.vm.updateSetting('captchaProvider', 'local'); await settle()
  assert.equal((await allFieldsAcrossTabs(w)).length, LABELS.length - 3)
  assert.equal((await fieldInAnyTab(w, '验证码提供方')).controls[0].getAttribute('role'), 'combobox')
  w.vm.updateSetting('captchaProvider', 'remote'); await settle()
  assert.deepEqual(await idsAcrossTabs(w), before); assert.deepEqual(clone(w.vm.formState), snapshot)
})

test('Settings QR guidance names the built-in mapping, optional mount, missing state and custom override', async () => {
  const [w] = await mountPages()
  const entry = await fieldInAnyTab(w, '验证码二维码')
  const input = entry.controls[0]
  const hint = entry.item.querySelector('.hint')
  assert.ok(hint, 'QR field has visible guidance')
  const text = compact(hint.textContent)
  assert.match(text, /默认预置映射为 \/api\/Wechat_qc_code；请将可选图片放到 \.\/nginx\/html\/Wechat_qc_code\.jpg/)
  assert.match(text, /Compose 会只读挂载整个 \.\/nginx\/html\/ 目录/)
  assert.match(text, /图片缺失或格式无效时返回 404，不会阻止启动/)
  assert.match(text, /自定义 URL 或路径/)
  const describedBy = input.getAttribute('aria-describedby')
  assert.equal(describedBy, hint.id, 'QR guidance is associated with its input')
  assert.equal(document.getElementById(describedBy), hint, 'the description resolves to the actual visible hint')
  const before = w.vm.formState.wechatCodeStaticQrcodeUrl
  const customURL = 'https://synthetic.invalid/custom-qr.jpg'
  type(input, customURL)
  await settle()
  assert.equal(input.value, customURL)
  assert.equal(w.vm.formState.wechatCodeStaticQrcodeUrl, customURL)
  assert.notEqual(w.vm.formState.wechatCodeStaticQrcodeUrl, before)
  assert.equal(w.vm.hasUnsavedChanges, true, 'custom URL still uses the existing dirty-state protocol')
})

test('Settings existing native action-button text remains a positive accessible name', async () => {
  const [w] = await mountPages()
  for (const [tab, text] of [['site', '刷新'], ['site', '保存'], ['payment', '从浏览器地址栏获取']]) {
    await activateTab(w, tab)
    const buttons = [...w.element.querySelectorAll('button')].filter(node => visible(node) && compact(node.textContent).replace(/\s/g, '') === text)
    assert.ok(buttons.length > 0, 'original native text button remains: ' + text)
    assert.ok(buttons.every(node => compact(node.textContent)), 'own native button text names it')
  }
})
