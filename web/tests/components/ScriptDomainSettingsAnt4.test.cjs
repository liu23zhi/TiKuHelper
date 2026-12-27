const { test, afterEach } = require('node:test')
const assert = require('node:assert/strict')
const path = require('node:path'), Module = require('node:module')
require('../helpers/vue-dom.cjs')
for (const name of ['HTMLInputElement', 'HTMLButtonElement', 'HTMLTextAreaElement']) global[name] = window[name]
const { mount, flushPromises } = require('@vue/test-utils')
const { h, nextTick } = require('vue')
const { createMemoryHistory, createRouter, RouterView } = require('vue-router')
const Antd = require('ant-design-vue')
const user = require('../../src/utils/currentUser.js')

const admin = { id: 111, role: 'admin', username: 'domain_admin' }
const otherAdmin = { id: 333, role: 'admin', username: 'other_domain_admin' }
const normal = { id: 222, role: 'user', username: 'domain_user' }
const okay = data => ({ status: 200, data })
const settings = () => ({ serverAddress: '', domains: ['*.a.com', 'a.com/*'], deniedDomains: ['api.a.com', '*.internal.a.com'], allowFullNeverExpire: true, allowShortNeverExpire: false, allowHtaHttp: false })
let saved = settings(), holdReads = false, holdFormats = false, listReads = 0, holdList = false
const formats = [], lists = []
const reads = [], writes = [], mounts = []
const apiPath = path.resolve(__dirname, '../../src/api/TikuComponentApi.js')
const api = new Module(apiPath); api.loaded = true
api.exports = {
  getScripts: async () => {
    listReads++
    const data = [{ id: 7, name: '示例脚本', ownerId: user.getStoredCurrentUser()?.id, longAddress: saved.serverAddress ? saved.serverAddress + '/api/script-long-addresses/7/0123456789abcdef0123456789abcdef' : '' }]
    if (holdList) return new Promise(resolve => lists.push({ resolve }))
    return okay(data)
  },
  getScriptVersions: async () => okay([]),
  getScriptInteractionDefaults: async () => okay({ answerMode: 'auto' }),
  getScriptDomainSettings() {
    if (holdReads) return new Promise(resolve => reads.push({ resolve }))
    reads.push({})
    return Promise.resolve(okay(saved))
  },
  updateScriptDomainSettings(payload) {
    return new Promise((resolve, reject) => writes.push({ payload, resolve, reject }))
  },
  getScriptDomainFormats: async () => {
    if (holdFormats) return new Promise(resolve => formats.push({ resolve }))
    return okay({ serverAddress: saved.serverAddress, formats: saved.domains.map(raw => ({ raw })), allowFullNeverExpire: saved.allowFullNeverExpire, allowShortNeverExpire: saved.allowShortNeverExpire, allowHtaHttp: saved.allowHtaHttp })
  },
  getScriptEscrowPolicy: async () => okay({ targetMicros: 80000000, minimumMicros: 60000000, multiplierMicros: 1000000 }),
  getScriptActivationCodePrice: async () => okay({ enabled: false, price: 0 }),
}
require.cache[apiPath] = api
const PAGE = require('../../src/pages/ScriptManagement/index.vue')

async function settle() { await nextTick(); await flushPromises(); await nextTick(); await flushPromises() }
async function open(account = admin, viewMode = account.role === 'admin' ? 'admin' : 'self') {
  user.setStoredCurrentUser(account)
  const history = createMemoryHistory(), router = createRouter({ history, routes: [
    { path: '/script-admin', name: 'script-admin', component: PAGE, meta: { viewMode: 'admin' } },
    { path: '/scripts', name: 'scripts', component: PAGE, meta: { viewMode: 'self' } },
    { path: '/other', component: { render: () => h('div', 'Other') } },
  ] })
  await router.push(viewMode === 'admin' ? '/script-admin' : '/scripts'); await router.isReady()
  const wrapper = mount(RouterView, { attachTo: document.body, global: { plugins: [router, Antd] } })
  mounts.push({ wrapper, history })
  await settle()
  const page = wrapper.findComponent(PAGE)
  return { wrapper, router, page, state: page.vm.$.setupState }
}
const denyInput = page => page.find('textarea[aria-label="禁止设置的域名"]')
const allowInput = page => page.find('textarea[aria-label="短地址可用域名"]')
const originInput = page => page.find('input[aria-label="长地址服务器地址"]')
const saveButton = page => page.findAll('button').find(button => button.text().replace(/\s/g, '') === '保存域名设置')
async function save(page) { await saveButton(page).trigger('click'); await settle(); return writes.at(-1) }

afterEach(async () => {
  for (const { wrapper, history } of mounts.splice(0)) { wrapper.unmount(); history.destroy() }
  Antd.Modal.destroyAll(); Antd.message.destroy()
  await settle(); user.clearStoredCurrentUser(); document.body.replaceChildren()
  saved = settings(); holdReads = holdFormats = holdList = false; reads.length = writes.length = formats.length = lists.length = listReads = 0
})

test('domain settings load the administrator deny list with exact and wildcard guidance', async () => {
  const { page } = await open()
  assert.ok(denyInput(page).exists(), 'administrator can edit prohibited domains')
  assert.equal(denyInput(page).element.value, 'api.a.com\n*.internal.a.com')
  assert.equal(denyInput(page).element.disabled, false)
  assert.equal(saveButton(page).element.disabled, true)
  assert.match(page.text(), /留空时仅允许未被保留或禁止的当前站点使用非根路径。/)
  const guide = denyInput(page).element.closest('.denied-domain-field').textContent
  assert.match(guide, /每行填写完整域名或最左通配域名，不含协议、端口或路径。/)
  assert.match(guide, /\*\.internal\.example\.test 只匹配它的子域名。/)
  assert.match(guide, /禁止规则仅限制脚本，优先于可用规则，两份列表可交叠。/)
  assert.match(guide, /保存后对新命令和已有命令立即生效。/)
  const label = page.find(`label[for="${denyInput(page).attributes('id')}"]`)
  assert.equal(label.text(), '禁止设置的域名')
  assert.match(denyInput(page).attributes('placeholder'), /api\.example\.test[\s\S]*\*\.internal\.example\.test/)
})

test('domain settings save both overlapping lists atomically and explicitly clear the deny list', async () => {
  const { page, state } = await open()
  await denyInput(page).setValue(' api.a.com \r\n\n *.internal.a.com \n admin.a.com ')
  await allowInput(page).setValue(' *.a.com \n a.com/* \n')
  state.setExpiryPolicy('short', true)
  const request = await save(page)
  assert.deepEqual(request.payload, { serverAddress: '', domains: ['*.a.com', 'a.com/*', ''], deniedDomains: ['api.a.com', '', '*.internal.a.com', 'admin.a.com'], allowFullNeverExpire: true, allowShortNeverExpire: true, allowHtaHttp: false })
  assert.equal(denyInput(page).element.disabled, true)
  assert.equal(allowInput(page).element.disabled, true)
  saved = request.payload; request.resolve(okay(saved)); await settle()
  assert.equal(denyInput(page).element.value, saved.deniedDomains.join('\n'))
  assert.equal(saveButton(page).element.disabled, true)
  await denyInput(page).setValue('  \n ')
  const clear = await save(page)
  assert.deepEqual(clear.payload.deniedDomains, [])
  assert.deepEqual(clear.payload.domains, saved.domains)
  saved = clear.payload; clear.resolve(okay(saved)); await settle()
  assert.equal(denyInput(page).element.value, '')
  assert.equal(saveButton(page).element.disabled, true)
  await state.loadDomainSettings(); await settle()
  assert.equal(denyInput(page).element.value, '', 'explicit clearing survives a subsequent settings read')
})

test('domain settings save and reload explicit-port path rules for the short command selector', async () => {
  const { page, state } = await open()
  const rule = 'guangzhou.zelly.cn:10086/*'
  assert.match(allowInput(page).attributes('placeholder'), /example\.test:8443\/\*/)
  await allowInput(page).setValue(`*.a.com\n${rule}`)
  const request = await save(page)
  assert.deepEqual(request.payload.domains, ['*.a.com', rule])
  saved = request.payload
  request.resolve(okay(saved)); await settle()
  await state.loadDomainSettings(); await settle()
  assert.equal(allowInput(page).element.value, `*.a.com\n${rule}`)
  assert.equal(saveButton(page).element.disabled, true)
  assert.ok(state.authorizationFormatChoices.some(option => option.value === rule))
  assert.equal(state.domainFormats.find(format => format.raw === rule)?.host, 'guangzhou.zelly.cn:10086')
})

test('domain settings accept old records without deniedDomains as an empty editable list', async () => {
  delete saved.deniedDomains
  delete saved.serverAddress
  const { page } = await open()
  assert.equal(denyInput(page).element.value, '')
  await allowInput(page).setValue('')
  const request = await save(page)
  assert.deepEqual(request.payload, { serverAddress: '', domains: [], deniedDomains: [], allowFullNeverExpire: true, allowShortNeverExpire: false, allowHtaHttp: false })
  const legacy = { ...request.payload }
  delete legacy.serverAddress
  request.resolve(okay(legacy)); await settle()
  assert.equal(saveButton(page).element.disabled, true)
  assert.equal(originInput(page).element.value, '')
  assert.match(page.text(), /留空时仅允许未被保留或禁止的当前站点/)
})

test('domain settings display server validation errors and keep both drafts editable for retry', async () => {
  const { page } = await open()
  await allowInput(page).setValue('*.b.com')
  await denyInput(page).setValue('https://api.b.com')
  const invalid = await save(page)
  const detail = '禁止设置的域名第 1 行 https://api.b.com 无效，请填写 api.b.com 或 *.internal.b.com'
  invalid.resolve({ status: 400, data: { message: detail } }); await settle()
  assert.ok(page.find('[role="alert"]').text().includes(detail))
  assert.equal(allowInput(page).element.value, '*.b.com')
  assert.equal(denyInput(page).element.value, 'https://api.b.com')
  assert.equal(denyInput(page).element.disabled, false)
  assert.equal(saveButton(page).element.disabled, false)
  await denyInput(page).setValue('api.b.com')
  const retry = await save(page)
  retry.reject({ response: { data: { message: '网络结果未确认，请重试' } } }); await settle()
  assert.match(page.find('[role="alert"]').text(), /网络结果未确认/)
  assert.equal(denyInput(page).element.value, 'api.b.com')
  assert.equal(saveButton(page).element.disabled, false)
})

for (const field of ['domains', 'deniedDomains']) {
  test(`domain settings preserve blank ${field} rows so server errors identify the actual textarea line`, async () => {
    const { page } = await open()
    const input = field === 'domains' ? allowInput(page) : denyInput(page)
    const first = field === 'domains' ? '*.a.com' : 'api.a.com'
    const draft = `${first}\n\nhttps://bad.a.com`
    await input.setValue(draft)
    const invalid = await save(page)
    assert.deepEqual(invalid.payload[field], [first, '', 'https://bad.a.com'])
    const invalidRow = invalid.payload[field].findIndex(value => value.startsWith('https://')) + 1
    const detail = `${field === 'domains' ? '脚本可用域名' : '禁止设置的域名'}第 ${invalidRow} 行 https://bad.a.com 无效`
    invalid.resolve({ status: 400, data: { message: detail } }); await settle()
    assert.match(page.find('[role="alert"]').text(), /第 3 行 https:\/\/bad\.a\.com/)
    assert.equal(input.element.value, draft)
    assert.equal(input.element.disabled, false)
  })
}

test('a late domain settings read cannot overwrite a newer deny-list draft', async () => {
  const { page, state } = await open()
  holdReads = true
  const reading = state.loadDomainSettings()
  await denyInput(page).setValue('new.a.com')
  reads.at(-1).resolve(okay({ ...saved, domains: ['*.old.com'], deniedDomains: ['old.a.com'] }))
  await reading; await settle()
  assert.equal(denyInput(page).element.value, 'new.a.com')
  assert.equal(allowInput(page).element.value, '*.a.com\na.com/*')
  assert.equal(saveButton(page).element.disabled, false)
})

test('changing administrator retires pending domain saves and native handlers before new drafts load', async () => {
  const { page } = await open()
  await denyInput(page).setValue('old-admin.a.com')
  await originInput(page).setValue('old.example.test')
  const oldOrigin = originInput(page).element
  const oldInput = denyInput(page).element, pending = await save(page)
  saved = { ...settings(), serverAddress: 'https://current.example.test', deniedDomains: ['current-admin.a.com'] }
  user.setStoredCurrentUser(otherAdmin); await settle()
  assert.equal(denyInput(page).element.value, 'current-admin.a.com')
  await denyInput(page).setValue('new-edit.a.com')
  oldOrigin.value = 'stale.example.test'; oldOrigin.dispatchEvent(new Event('input', { bubbles: true }))
  oldInput.value = 'stale-handler.a.com'; oldInput.dispatchEvent(new Event('input', { bubbles: true }))
  pending.resolve(okay({ ...settings(), deniedDomains: ['late-response.a.com'] })); await settle()
  assert.equal(originInput(page).element.value, 'https://current.example.test')
  assert.equal(denyInput(page).element.value, 'new-edit.a.com')
  assert.equal(denyInput(page).element.disabled, false)
  assert.equal(saveButton(page).element.disabled, false)
  assert.equal(writes.length, 1)
})

test('ordinary script views cannot read, display or save administrator domain settings', async () => {
  for (const account of [normal, admin]) {
    const { page, state } = await open(account, 'self')
    assert.equal(denyInput(page).exists(), false)
    assert.equal(allowInput(page).exists(), false)
    assert.equal(originInput(page).exists(), false)
    state.setServerAddress('https://invalid.example.test')
    state.setDeniedDomainText('private.a.com')
    await state.saveDomainSettings()
  }
  assert.equal(reads.length, 0)
  assert.equal(writes.length, 0)
})

test('clearing custom prohibitions does not lift configured site roots or built-in host protections', async () => {
  saved.deniedDomains = []
  saved.reservedSiteHosts = ['tiku.a.com', 'fd00::7']
  const { page } = await open()
  const locked = page.get('[data-reserved-site-hosts]')
  assert.ok(locked.text().includes('tiku.a.com') && locked.text().includes('fd00::7'))
  assert.equal(locked.find('textarea, input, button').exists(), false)
  assert.ok(locked.element.compareDocumentPosition(denyInput(page).element) & window.Node.DOCUMENT_POSITION_FOLLOWING)
  const input = denyInput(page).element
  assert.equal(input.value, '')
  const guide = input.closest('.denied-domain-field').textContent
  assert.match(guide, /同步项只能在系统设置中修改。/)
  assert.match(guide, /localhost、其子域名、localhost\.localdomain、回环 IP 和未指定 IP 不能分配给短地址，仍可访问管理界面与常规 API。/)
  assert.match(page.text(), /未被脚本占用的主机名仍可访问管理界面与常规 API。已占用的独立脚本主机名只提供脚本入口。/)
  assert.doesNotMatch(guide, /留空表示不禁止/)
})

test('losing the admin role hides and retires the domain policy before navigation completes', async () => {
  const { page, state } = await open()
  const adminReadCount = reads.length
  await denyInput(page).setValue('private.example.test')
  user.setStoredCurrentUser(normal)
  await settle()
  assert.equal(denyInput(page).exists(), false)
  await state.saveDomainSettings()
  assert.equal(reads.length, adminReadCount)
  assert.equal(writes.length, 0)
  assert.doesNotMatch(page.text(), /private\.example\.test/)
})

test('a successful HTTP envelope without the saved policy does not acknowledge the admin draft', async () => {
  const { page } = await open()
  await denyInput(page).setValue('restricted.example.test')
  const request = await save(page)
  request.resolve(okay({ domains: saved.domains }))
  await settle()
  assert.match(page.find('[role="alert"]').text(), /未确认/)
  assert.equal(denyInput(page).element.value, 'restricted.example.test')
  assert.equal(saveButton(page).element.disabled, false)
  assert.doesNotMatch(document.body.textContent, /脚本域名设置已保存/)
})

test('one HTTPS display origin is independent of the short templates and existing command policy', async () => {
  const { page, state } = await open()
  const origin = originInput(page)
  assert.equal(page.get('label[for="' + origin.attributes('id') + '"]').text(), '长地址服务器地址')
  assert.match(page.text(), /短地址可用域名/)
  assert.match(page.text(), /不会更改已签发的启动命令/)
  assert.match(page.get('[data-script-long-address]').text(), /请先.*设置.*服务器地址/)
  assert.equal(page.find('[data-script-copy-address]').exists(), false)
  assert.equal(origin.element.value, '')
  await origin.setValue('  HTTPS://[2001:DB8::1]:9443/  ')
  const request = await save(page)
  assert.equal(origin.element.disabled, true)
  assert.deepEqual(request.payload, { ...settings(), serverAddress: 'https://[2001:db8::1]:9443' })
  const before = listReads
  saved = request.payload
  request.resolve(okay(saved)); await settle()
  assert.equal(origin.element.value, saved.serverAddress)
  assert.equal(saveButton(page).element.disabled, true)
  assert.equal(listReads, before + 1)
  assert.equal(page.get('[data-script-long-address] code').text(), saved.serverAddress + '/api/script-long-addresses/7/0123456789abcdef0123456789abcdef')
  assert.deepEqual(state.authorizationFormatChoices.map(item => item.value), settings().domains)
  await origin.setValue('https://[2001:db8::1]:9443/')
  assert.equal(saveButton(page).element.disabled, true, 'normalized equivalent is not a configuration change')
  state.setExpiryPolicy('short', true)
  const policyWrite = await save(page)
  assert.equal(policyWrite.payload.serverAddress, saved.serverAddress)
  saved = policyWrite.payload
  policyWrite.resolve(okay(saved)); await settle()
  assert.equal(listReads, before + 1, 'expiry only does not disturb the list')
})

test('local HTTP can be saved and copied by the administrator and read back in the personal list', async t => {
  const copied = []
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: async value => copied.push(value) } })
  t.after(() => { delete navigator.clipboard })
  const { page } = await open()
  const origin = originInput(page)
  await origin.setValue('http://127.0.0.1:8060')
  assert.equal(origin.attributes('aria-invalid'), 'false')
  assert.equal(saveButton(page).element.disabled, false)
  const request = await save(page)
  assert.deepEqual(request.payload, { ...settings(), serverAddress: 'http://127.0.0.1:8060' })
  saved = request.payload
  request.resolve(okay(saved)); await settle()
  const expected = saved.serverAddress + '/api/script-long-addresses/7/0123456789abcdef0123456789abcdef'
  assert.equal(page.get('[data-script-long-address] code').text(), expected)
  await page.get('[data-script-copy-address]').trigger('click')
  assert.deepEqual(copied, [expected])
  await origin.setValue('http://192.168.1.10:8680')
  assert.equal(saveButton(page).element.disabled, false)
  assert.equal(page.get('[data-script-long-address] code').text(), expected, 'unsaved origin must not replace the URL')
  const { page: personal } = await open(normal, 'self')
  assert.equal(personal.get('[data-script-long-address] code').text(), expected)
  assert.match(personal.get('[data-script-long-address]').text(), /HTTP 未加密/)
  await personal.get('[data-script-copy-address]').trigger('click')
  assert.deepEqual(copied, [expected, expected])
})

test('an invalid origin neither changes the saved address nor submits through either save action', async () => {
  saved.serverAddress = 'https://valid.example.test'
  const { state, page } = await open()
  for (const invalid of ['', 'http://localhost.example.test', 'http://192.0.2.1', 'http://127.0.0.1/x', 'https://host/path', 'host?x', '*.test', 'a.test/*', 'https://@host', '0.0.0.0', '[::]']) {
    await originInput(page).setValue(invalid)
    assert.equal(originInput(page).attributes('aria-invalid'), 'true')
    assert.match(page.get('[role="alert"]').text(), /不能为空|HTTPS/)
    assert.equal(saveButton(page).element.disabled, true)
    await state.saveDomainSettings(); await settle()
    assert.equal(writes.length, 0)
    assert.equal(page.get('[data-script-long-address] code').text(), 'https://valid.example.test/api/script-long-addresses/7/0123456789abcdef0123456789abcdef')
  }
  await originInput(page).setValue('127.0.0.1:18060')
  const change = await save(page)
  assert.equal(change.payload.serverAddress, 'https://127.0.0.1:18060')
  const old = { ...settings() }; delete old.serverAddress
  change.resolve(okay(old)); await settle()
  assert.match(page.get('[role="alert"]').text(), /未确认/)
  assert.equal(originInput(page).element.value, '127.0.0.1:18060')
  assert.equal(saveButton(page).element.disabled, false)
})

test('a stale public format response cannot replace a saved address, a newer template or an unsaved expiry', async () => {
  holdFormats = true
  const { page, state } = await open()
  assert.equal(formats.length, 1)
  await originInput(page).setValue('new.example.test')
  await allowInput(page).setValue('new.example.test:8443/*')
  const request = await save(page)
  saved = request.payload
  request.resolve(okay(saved)); await settle()
  assert.equal(formats.length, 2)
  formats[1].resolve(okay({ serverAddress: saved.serverAddress, formats: [{ raw: saved.domains[0] }] }))
  await settle()
  state.setExpiryPolicy('short', true)
  formats[0].resolve(okay({ serverAddress: 'https://old.example.test', formats: [{ raw: '*.old.test' }], allowShortNeverExpire: false }))
  await settle()
  assert.equal(state.allowShortNeverExpire, true)
  assert.equal(originInput(page).element.value, saved.serverAddress)
  assert.deepEqual(state.authorizationFormatChoices.map(item => item.value), saved.domains)
})

test('a late administrative read cannot replace the address draft and saving invalidates the old list URL', async () => {
  saved.serverAddress = 'https://old.example.test'
  const { state, page } = await open()
  holdReads = holdList = true
  const read = state.loadDomainSettings()
  await originInput(page).setValue('new.example.test')
  reads.at(-1).resolve(okay({ ...saved, serverAddress: 'https://stale.example.test' }))
  await read; await settle()
  assert.equal(originInput(page).element.value, 'new.example.test')
  const request = await save(page)
  saved = request.payload
  request.resolve(okay(saved)); await settle()
  assert.equal(lists.length, 1)
  assert.equal(page.find('[data-script-copy-address]').exists(), false)
  lists[0].resolve({ status: 503 }); await settle()
  assert.doesNotMatch(page.get('[data-script-long-address]').text(), /old\.example/)
  assert.equal(page.find('[data-script-copy-address]').exists(), false)
})

test('the address column fits the visible script table as its panel resizes', async t => {
  const previous = global.ResizeObserver
  let resize, disconnected = false
  t.after(() => {
    if (previous) global.ResizeObserver = previous
    else delete global.ResizeObserver
  })
  global.ResizeObserver = class {
    constructor(callback) { this.callback = callback }
    observe(node) {
      if (node.getAttribute('aria-label') !== '脚本指令列表') return
      this.scriptTable = true
      resize = width => this.callback([{ target: node, contentRect: { width } }])
    }
    disconnect() { if (this.scriptTable) disconnected = true }
  }
  const { state, router } = await open()
  const columnWidth = () => state.columns.find(col => col.key === 'command').width
  const originalWidth = state.tableScrollX
  assert.equal(columnWidth(), 430)
  resize(254)
  assert.equal(columnWidth(), 252)
  assert.equal(state.tableScrollX, originalWidth - (430 - 252))
  resize(1122)
  assert.equal(columnWidth(), 430)
  await router.push('/other'); await settle()
  assert.equal(disconnected, true)
})

test('allowHtaHttp toggle requires confirmation to enable, warns, saves and reloads scripts', async () => {
  const { page, state } = await open()
  const toggle = () => page.get('[data-script-allow-hta-http]')
  assert.equal(toggle().attributes('aria-checked'), 'false')
  assert.equal(page.find('[data-script-hta-http-warning]').exists(), false)

  // Clicking false -> true must NOT enable immediately before popconfirm confirmation.
  await toggle().trigger('click')
  await new Promise(resolve => setTimeout(resolve, 120))
  await settle()
  assert.equal(state.allowHtaHttp, false)
  const confirmBtn = Array.from(document.body.querySelectorAll('.ant-popconfirm button')).find(btn => btn.textContent.replace(/\s/g, '') === '确认开启')
  assert.ok(confirmBtn, 'enabling HTA HTTP shows a confirmation dialog')
  confirmBtn.click()
  await settle()
  assert.equal(state.allowHtaHttp, true)
  assert.ok(page.find('[data-script-hta-http-warning]').exists())
  assert.match(page.get('[data-script-hta-http-warning]').text(), /明文 HTTP/)
  assert.doesNotMatch(page.text(), /Windows XP|WinXP|\bXP\b/i)

  const beforeReload = listReads
  const enableReq = await save(page)
  assert.equal(enableReq.payload.allowHtaHttp, true)
  saved = enableReq.payload
  enableReq.resolve(okay(saved))
  await settle()
  assert.equal(listReads, beforeReload + 1, 'changing allowHtaHttp refreshes script commands')

  // Disabling true -> false turns off directly without popconfirm.
  await toggle().trigger('click')
  await settle()
  assert.equal(state.allowHtaHttp, false)
  assert.equal(page.find('[data-script-hta-http-warning]').exists(), false)
  const disableReq = await save(page)
  assert.equal(disableReq.payload.allowHtaHttp, false)
  saved = disableReq.payload
  disableReq.resolve(okay(saved))
  await settle()
  assert.equal(listReads, beforeReload + 2)
})

test('losing admin role retires allowHtaHttp and ordinary views read allowHtaHttp from domain formats only', async () => {
  saved.allowHtaHttp = true
  const { page, state } = await open()
  assert.equal(state.allowHtaHttp, true)
  assert.ok(page.find('[data-script-allow-hta-http]').exists())
  user.setStoredCurrentUser(normal)
  await settle()
  assert.equal(page.find('[data-script-allow-hta-http]').exists(), false)
  assert.equal(state.allowHtaHttp, true, 'ordinary account receives allowHtaHttp read-only from domain formats')

  saved.allowHtaHttp = false
  const { page: selfPage, state: selfState } = await open(normal, 'self')
  assert.equal(selfPage.find('[data-script-allow-hta-http]').exists(), false)
  assert.equal(selfState.allowHtaHttp, false)
  selfState.setAllowHtaHttp(true)
  assert.equal(selfState.allowHtaHttp, false, 'non-admin cannot flip allowHtaHttp directly')
})
