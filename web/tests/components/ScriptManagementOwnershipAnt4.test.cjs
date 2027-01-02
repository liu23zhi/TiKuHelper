const { test, afterEach } = require('node:test')
const assert = require('node:assert/strict')
const path = require('node:path'), Module = require('node:module')
const { setDocumentURL } = require('../helpers/vue-dom.cjs')
for (const name of ['HTMLInputElement', 'HTMLButtonElement', 'HTMLTextAreaElement']) global[name] = window[name]
const { config, mount, flushPromises } = require('@vue/test-utils')
const { h, nextTick } = require('vue')
const { createMemoryHistory, createRouter, RouterView } = require('vue-router')
const Antd = require('ant-design-vue')
const { registerConsoleUI } = require('../../src/registerUI.js')
// 全量安装 Antd 会掩盖页面漏引入组件，按生产入口注册。
for (const name of ['ConsolePageHeading', 'ConsolePanel', 'ConsoleSummaryGrid', 'ConsoleTableShell']) delete config.global.components[name]
const user = require('../../src/utils/currentUser.js')
const { clearScriptPurchaseIntent } = require('../../src/utils/scriptPurchaseIntent.mjs')

const admin = { id: 111, role: 'admin', username: 'fixture_admin' }
const normal = { id: 222, role: 'user', username: 'fixture_user' }
const makeV2Cmd = (entryUrl, kind = 'http') => {
  const dl = kind === 'curl' ? 'curl.exe -fsSL --proto =https --tlsv1.2 -o $t $u;' : '(New-Object Net.WebClient).DownloadFile($u,$t);'
  return `powershell -NoProfile -ExecutionPolicy Bypass -Command "$e='TikuBootstrap.exe';${dl}& $e --entry '${entryUrl}'"`
}
const makeV2Set = (entryUrl) => ({
  defaultFormat: 'bootstrapHttp',
  bootstrapHttp: makeV2Cmd(entryUrl, 'http'),
  bootstrapHttps: makeV2Cmd(entryUrl, 'https'),
  bootstrapCurl: makeV2Cmd(entryUrl, 'curl'),
})
const ownerCommand = makeV2Cmd('https://fixture.example.test/a', 'http')
const row = (name, ownerId) => ({ id: 7, shortRemainingSupported: true, linkRevision: 'v1', ownerId, name, scheme: 'https', baseDomain: 'fixture.example.test', shortCode: 'a', versionId: 5, command: ownerCommand, commands: makeV2Set('https://fixture.example.test/a') })
const okay = data => ({ status: 200, data })
const newShortQuota = { revision: 'v1', expectedUsedCount: 0, unlimited: false, remainingUses: 1, preserveSchedule: false }
const nativeRelease = (id, version, isCurrent = false) => ({ id, version, nativeLeaseProtocol: true, isCurrent })
const answerModeWrites = []
const reads = [], writes = [], purchases = [], redemptions = [], updates = [], policyWrites = [], deletes = [], shortWrites = [], mounts = []
const accountReads = []
let holdReads = false, holdWrites = false, activationPriceFixture = 12.345678
let holdAccountReads = false, escrowBalanceFixture
let allowFullNeverExpire = true, allowShortNeverExpire = false, allowHtaHttpFixture = false
let answerModeFixture = 'auto', interactionDefaultsFixture
let domainFormatsFixture = ['*.example.test']
let reservedPrefixesFixture
let listFixture = [row('现有脚本', 111)]
let versionsFixture = [nativeRelease(5, 'synthetic', true)]
let scriptAgreementFixture
const historyWrites = []
let nextVersionRead, uploadVersionFixture, historyWriteFixture, destroyClientsFixture, destroyAllClientsFixture

const apiPath = path.resolve(__dirname, '../../src/api/TikuComponentApi.js')
const api = new Module(apiPath); api.loaded = true
api.exports = {
  getCurrentUser(options) {
    const account = { id: user.getStoredCurrentUser().id, scriptEscrowBalance: escrowBalanceFixture }
    if (!holdAccountReads) return Promise.resolve(okay(account))
    return new Promise(resolve => accountReads.push({ options, resolve }))
  },
  getScripts(params) {
    if (!holdReads) return Promise.resolve(okay(listFixture))
    return new Promise(resolve => reads.push({ params, resolve }))
  },
  getScriptsSummary: async () => okay({ total: listFixture.length, enabled: listFixture.filter(item => item.enabled !== false).length, reserved: listFixture.reduce((sum, item) => sum + (item.reservedFee || 0), 0) }),
  getScriptCreationAgreement: async () => okay({ userId: user.getStoredCurrentUser().id, accepted: true,
    agreement: scriptAgreementFixture || { version: 'v-test', summary: '示例条款', content_hash: 'a'.repeat(64), body: '协议测试正文' } }),
  async getScriptVersions() {
    if (!nextVersionRead) return okay(versionsFixture)
    const read = nextVersionRead
    nextVersionRead = undefined
    return read()
  },
  uploadScriptVersion: (...args) => uploadVersionFixture(...args),
  deleteScriptUploadRecord: async id => {
    historyWrites.push(['delete', id])
    return historyWriteFixture(id)
  },
  clearScriptUploadHistory: async () => {
    historyWrites.push(['clear'])
    return historyWriteFixture()
  },
  getScriptInteractionDefaults: async () => interactionDefaultsFixture ? okay(interactionDefaultsFixture) : answerModeFixture ? okay({ answerMode: answerModeFixture }) : { status: 503 },
  updateScriptInteractionDefaults: async payload => {
    answerModeWrites.push(payload)
    interactionDefaultsFixture = payload
    return okay(payload)
  },
  getScriptDomainSettings: async () => okay({ domains: ['*.example.test'], allowHtaHttp: allowHtaHttpFixture }),
  getScriptDomainFormats: async () => okay({ allowCurrentHostFallback: window.location.host === 'console.example.test', formats: domainFormatsFixture.map(raw => ({ raw })), allowFullNeverExpire, allowShortNeverExpire, allowHtaHttp: allowHtaHttpFixture, reservedPrefixes: reservedPrefixesFixture }),
  replaceScriptLink(id, payload) { return new Promise(resolve => shortWrites.push({ id, payload, kind: 'replace', resolve })) },
  configureScriptShortAuthorization(id, payload) { return new Promise(resolve => shortWrites.push({ id, payload, resolve })) },
  configureScriptLauncherAuthorization(id, payload) { return new Promise(resolve => shortWrites.push({ id, payload, kind: 'full', resolve })) },
  getScriptEscrowPolicy: async () => okay({ targetMicros: 80000000, minimumMicros: 60000000, multiplierMicros: 1000000 }),
  getScriptActivationCodePrice: async () => okay({ enabled: true, price: activationPriceFixture }),
  updateScriptEscrowPolicy: async payload => { policyWrites.push(payload); return okay(payload) },
  updateScriptActivationCodePrice: async payload => okay({ enabled: Number(payload.price) > 0, price: Number(payload.price) }),
  purchaseScriptActivationCode(key, quote) {
    return new Promise(resolve => purchases.push({ key, quote, resolve }))
  },
  async redeemScriptActivationCode(payload) { redemptions.push(payload); return okay({ id: 555 }) },
  async updateScript(payload) { updates.push(payload); return okay({}) },
  destroyScriptClients: (...args) => destroyClientsFixture ? destroyClientsFixture(...args) : Promise.resolve(okay({ destroyed: 1 })),
  destroyAllScriptClients: (...args) => destroyAllClientsFixture ? destroyAllClientsFixture(...args) : Promise.resolve(okay({ destroyed: 1 })),
  deleteScript(payload) {
    return new Promise((resolve, reject) => deletes.push({ payload, resolve, reject }))
  },
  createScript(payload, key) {
    if (!holdWrites) return Promise.resolve(okay({}))
    return new Promise((resolve, reject) => writes.push({ payload, key, resolve, reject }))
  },
}
require.cache[apiPath] = api
const PAGE = require('../../src/pages/ScriptManagement/index.vue')

function useAuthorizationWindowFixtureClock(t) {
  // Keep the fixture windows in the future without freezing Vue's event timestamps.
  // Node restores this mock with the owning test context.
  const fixtureEpoch = Date.UTC(2026, 10, 30, 12)
  const realStart = process.hrtime.bigint()
  t.mock.method(Date, 'now', () => fixtureEpoch + Number((process.hrtime.bigint() - realStart) / 1000000n))
}

async function settle() { await nextTick(); await flushPromises(); await nextTick(); await flushPromises() }
function scriptEditor(page) {
  const editor = page.findAllComponents(Antd.Modal).find(modal =>
    modal.props('open') && /^(新建|编辑)脚本指令$/.test(modal.props('title')))
  assert.ok(editor, 'the script instruction editor is open')
  return editor
}
async function open(account = admin, viewMode) {
  user.setStoredCurrentUser(account)
  const history = createMemoryHistory(), router = createRouter({ history, routes: [
    { path: '/adapter/scripts', name: viewMode === 'admin' ? 'script-admin' : 'scripts', component: PAGE, meta: viewMode ? { viewMode } : {} },
    { path: '/other', component: { render: () => h('div', 'Other') } },
    { path: '/login', component: { render: () => h('div', 'Login') } },
    { path: '/admin-login', component: { render: () => h('div', 'AdminLogin') } },
  ] })
  await router.push('/adapter/scripts'); await router.isReady()
  const wrapper = mount(RouterView, { attachTo: document.body, global: { plugins: [router, registerConsoleUI] } })
  mounts.push({ wrapper, history })
  await settle()
  return { wrapper, router, page: wrapper.findComponent(PAGE), state: wrapper.findComponent(PAGE).vm.$.setupState }
}

afterEach(async () => {
  for (const { wrapper, history } of mounts.splice(0)) { wrapper.unmount(); history.destroy() }
  Antd.Modal.destroyAll(); Antd.message.destroy()
  await settle()
  user.clearStoredCurrentUser()
  clearScriptPurchaseIntent(admin.id)
  clearScriptPurchaseIntent(normal.id)
  document.body.replaceChildren()
  reads.length = writes.length = purchases.length = redemptions.length = updates.length = policyWrites.length = deletes.length = shortWrites.length = 0; holdReads = holdWrites = false; activationPriceFixture = 12.345678
  accountReads.length = 0; holdAccountReads = false; escrowBalanceFixture = undefined
  listFixture = [row('现有脚本', 111)]
  versionsFixture = [nativeRelease(5, 'synthetic', true)]
  scriptAgreementFixture = undefined
  historyWrites.length = 0
  nextVersionRead = uploadVersionFixture = historyWriteFixture = destroyClientsFixture = destroyAllClientsFixture = undefined
  allowFullNeverExpire = true; allowShortNeverExpire = false; allowHtaHttpFixture = false
  domainFormatsFixture = ['*.example.test']
  reservedPrefixesFixture = undefined
  answerModeFixture = 'auto'; interactionDefaultsFixture = undefined
  answerModeWrites.length = 0
})

const activeLease = id => ({ status: 409, data: { code: 'SCRIPT_ACTIVE_LEASE_CONFIRM_REQUIRED', activeRunSessionId: id } })
const escrowRow = () => ({ ...row('冻结金脚本', 111), billingMode: 'escrow' })
const refreshScriptPage = page => page.findAll('.script-page-heading button').find(button =>
  button.text().replace(/\s/g, '') === '刷新').trigger('click')

const versionLabels = page => page.findAll('.upload-result').map(node => node.text())

test('EXE version history shows latest success and two previous native uploads, including a lower label', async t => {
  const legacy = { id: 9, version: 'legacy', nativeLeaseProtocol: false, isCurrent: true }
  versionsFixture = [legacy, nativeRelease(8, '2.0', true), nativeRelease(7, '3.0'), nativeRelease(6, '4.0')]
  const { page, state, router, wrapper } = await open(admin, 'admin')
  const before = ['当前版本：2.0', '上次版本：3.0', '上上次版本：4.0']
  t.diagnostic('初次打开：' + JSON.stringify(versionLabels(page)))
  assert.deepEqual(versionLabels(page), before)

  const oldVersions = versionsFixture
  let resolveStaleRead
  nextVersionRead = () => new Promise(resolve => { resolveStaleRead = resolve })
  await refreshScriptPage(page)
  assert.equal(typeof resolveStaleRead, 'function')

  const file = new window.File(['MZ fixture'], 'fixture.exe')
  let uploadAccepted = false
  let resolvePublishedRead
  nextVersionRead = () => new Promise(resolve => { resolvePublishedRead = resolve })
  uploadVersionFixture = async (sentFile, version, native) => {
    assert.equal(sentFile, file)
    assert.equal(version, '1.0')
    assert.equal(native, true)
    const uploaded = nativeRelease(10, version, true)
    versionsFixture = [uploaded, legacy, nativeRelease(8, '2.0'), nativeRelease(7, '3.0'), nativeRelease(6, '4.0')]
    return okay(uploaded)
  }
  await page.get('input[aria-label="EXE 版本号"]').setValue('1.0')
  await state.handleUpload({ file, onSuccess: () => { uploadAccepted = true } })
  await settle()
  assert.ok(uploadAccepted)
  assert.equal(typeof resolvePublishedRead, 'function')
  assert.match(page.text(), /正在读取 EXE 版本/)
  state.openCreate()
  await settle()
  assert.ok(state.modalOpen)
  assert.doesNotMatch(document.body.querySelector('.ant-modal').textContent, /EXE 版本/)
  state.retireEditor()
  resolvePublishedRead(okay(versionsFixture))
  await settle()
  const after = ['当前版本：1.0', '上次版本：2.0', '上上次版本：3.0']
  t.diagnostic('上传 1.0.0 后：' + JSON.stringify(versionLabels(page)))
  assert.deepEqual(versionLabels(page), after)

  resolveStaleRead(okay(oldVersions))
  await settle()
  assert.deepEqual(versionLabels(page), after, 'an older read cannot replace the post-upload history')

  await router.push('/other')
  await router.push('/adapter/scripts')
  await settle()
  const reopened = wrapper.findComponent(PAGE)
  t.diagnostic('重新打开：' + JSON.stringify(versionLabels(reopened)))
  assert.deepEqual(versionLabels(reopened), after)
})

function signScriptAgreement() {
  const box = document.querySelector('[data-script-sign]')
  assert.ok(box && !box.checked && !box.disabled)
  box.click()
}

test('an outdated or missing exam signature requires a new instruction and cannot expose an old command', async () => {
  listFixture = [{ ...row('原有脚本', normal.id), agreementSigned: false }]
  const { page, state } = await open(normal, 'self')
  assert.match(page.text(), /考试模式协议未签收或已过期.*新建脚本指令.*重新签收/)
  assert.equal(page.text().includes(ownerCommand), false)
  assert.doesNotMatch(page.text(), /复制长命令|生成短命令/)
  scriptAgreementFixture = { scope: 'webui', version: 'v1.0', summary: '题库网站用户协议', content_hash: 'a'.repeat(64), body: '其他协议' }
  state.openCreate()
  await settle()
  assert.equal(document.querySelector('[data-script-sign]'), null, 'a WebUI receipt must never authorize a new exam instruction')
})

test('only the exact automatic exam notice explains silent uploads before script signing', async () => {
  const active = {
    version: 'v1.0', summary: '用户协议与必要运行日志告知', body: '已发布的脚本使用条款',
    content_hash: '6a855f29b3c3fcbf05f517d721493baeff46d5251a840de76a1014ab382aa4d3'
  }
  scriptAgreementFixture = active
  const { state } = await open(normal, 'self')
  state.openCreate()
  await settle()
  const box = document.querySelector('[data-script-sign]')
  assert.ok(box && !box.checked)
  const note = document.getElementById(box.getAttribute('aria-describedby'))
  assert.ok(note)
  assert.match(note.textContent, /交付.*告知实际使用者/)
  assert.match(note.textContent, /静默启动.*按管理员策略自动向题库服务回传必要的诊断日志/)
  assert.match(note.textContent, /不采集题目、答案或页面内容/)
  assert.match(note.textContent, /无须另行签收或手动发送.*不能单独关闭/)
  assert.doesNotMatch(note.textContent, /tikuadapter|tikuhelper/i)
  signScriptAgreement()
  for (const content_hash of ['3f4434fa3d06ba0dc285ed3ad9cafa27b4046440c4e11a788f57de9eac643ca0',
    '30c6544c1425ede959e7ce6f5611990a67e7f2c83665e0b6f328d8c567caa305',
    '9e404caaa8c9a65b0362d0d2dc86e701848d38bcd8c1c26fd28ccc991f5c8a13']) {
    scriptAgreementFixture = { ...active, content_hash }
    await state.loadScriptAgreement()
    await settle()
    assert.match(document.querySelector('.script-diagnostic-note').textContent, /自动向题库服务回传/)
    assert.equal(document.querySelector('[data-script-sign]').checked, false)
  }
  for (const changed of [
    { content_hash: '93a4c6d73427092e5b2f0154549bf40b70dfcae81f65a41128e3abdc9739b1c2' },
    { summary: '自定义协议标题' }, { version: 'custom' }
  ]) {
    scriptAgreementFixture = { ...active, ...changed }
    await state.loadScriptAgreement()
    await settle()
    const current = document.querySelector('[data-script-sign]')
    assert.ok(current && !current.checked && !current.hasAttribute('aria-describedby'))
    assert.doesNotMatch(document.body.textContent, /自动向题库服务回传必要的诊断日志/)
  }
})

test('creating a script needs explicit current consent on each new editor and resets on conflict', async () => {
  holdWrites = true
  const { state } = await open(admin, 'self')
  state.openCreate()
  await settle()
  state.setFormField('name', '签收测试')
  await state.handleSubmit()
  assert.equal(writes.length, 0)
  assert.match(document.body.textContent, /协议测试正文/)
  signScriptAgreement()
  const result = state.handleSubmit()
  assert.deepEqual(writes[0].payload.agreement, { accepted: true, version: 'v-test', content_hash: 'a'.repeat(64) })
  writes[0].resolve({ status: 409, data: { code: 'SCRIPT_AGREEMENT_REQUIRED' } })
  await result
  await settle()
  assert.equal(document.querySelector('[data-script-sign]').checked, false)
  assert.equal(state.form.name, '签收测试')
  state.retireEditor()
  state.openCreate()
  await settle()
  assert.equal(document.querySelector('[data-script-sign]').checked, false)
})

test('open create editor submits without pinning an EXE when the release changes', async () => {
  const active = nativeRelease(9, 'same-label', true)
  const newer = nativeRelease(12, 'same-label', true)
  versionsFixture = [active]
  holdWrites = true
  const { page, state } = await open(admin, 'self')
  state.openCreate()
  await settle()
  assert.doesNotMatch(document.body.querySelector('.ant-modal').textContent, /EXE 版本/)
  state.setFormField('name', '并发发布测试')
  signScriptAgreement()
  versionsFixture = [newer, { ...active, isCurrent: false }]
  await refreshScriptPage(page)
  await settle()
  const write = state.handleSubmit()
  assert.equal(writes.length, 1)
  assert.equal(writes[0].payload.name, '并发发布测试')
  assert.equal(Object.hasOwn(writes[0].payload, 'versionId'), false)
  writes[0].resolve(okay({}))
  await write
  assert.equal(state.modalOpen, false)
})

test('EXE accepts a previously used label and blank labels without altering the input', async () => {
  versionsFixture = [nativeRelease(9, 'used / label', true)]
  const { page, state } = await open(admin, 'admin')
  const input = page.get('input[aria-label="EXE 版本号"]')
  const file = new window.File(['MZ fixture'], 'fixture.exe')
  const seen = []
  uploadVersionFixture = async (_file, label) => {
    seen.push(label)
    const uploaded = nativeRelease(9 + seen.length, label, true)
    versionsFixture = [uploaded, ...versionsFixture.map(item => ({ ...item, isCurrent: false }))]
    return okay(uploaded)
  }
  for (const label of ['used / label', '6.0', '', '长'.repeat(68)]) {
    await input.setValue(label)
    await input.trigger('blur')
    assert.equal(input.element.value, label)
    await state.handleUpload({ file })
    await settle()
    if (!label) assert.equal(versionLabels(page)[0], '当前版本：未填写')
  }
  assert.deepEqual(seen, ['used / label', '6.0', '', '长'.repeat(68)])
})

test('EXE version history distinguishes missing releases from a read failure', async () => {
  versionsFixture = [nativeRelease(5, '2.0', true)]
  const { page } = await open(admin, 'admin')
  assert.deepEqual(versionLabels(page), ['当前版本：2.0', '上次版本：暂无', '上上次版本：暂无'])
  nextVersionRead = () => ({ status: 503 })
  await refreshScriptPage(page)
  await settle()
  assert.deepEqual(versionLabels(page), [])
  assert.match(page.text(), /EXE 版本读取失败，请刷新重试/)
  versionsFixture = []
  await refreshScriptPage(page)
  await settle()
  assert.deepEqual(versionLabels(page), ['当前版本：暂无', '上次版本：暂无', '上上次版本：暂无'])
})

test('EXE upload records show version, time, uploader and history controls only in the administrator view', async t => {
  const uploadTime = '2026-12-06T01:15:30Z'
  const priorTime = '2026-12-05T11:05:00Z'
  const uploadRow = (id, version, date, createdBy, uploaderUsername, current) => ({
    ...nativeRelease(id, version, current), createdAt: date, createdBy, uploaderUsername,
    sha256: 'not-a-displayed-column', filename: 'not-a-displayed-file.exe',
  })
  const old = uploadRow(7, '2.0', priorTime, 89, undefined, true)
  versionsFixture = [old, { ...uploadRow(6, 'legacy', priorTime, 99, 'legacy_admin'), nativeLeaseProtocol: false }]
  const { page, state } = await open(admin, 'admin')
  const panel = page.find('.exe-upload-records')
  t.diagnostic('上传记录入口：' + (panel.exists() ? '可见' : '未显示'))
  assert.ok(panel.exists(), 'administrator upload records entry is present')
  assert.equal(panel.get('[role="button"]').text(), '上传记录')
  assert.equal(panel.get('[role="button"]').attributes('aria-expanded'), 'false')
  await panel.get('[role="button"]').trigger('click')
  await settle()
  assert.equal(panel.get('[role="button"]').attributes('aria-expanded'), 'true')
  const expectedColumns = ['版本号', '上传时间', '上传用户', '操作']
  const columns = () => panel.findAll('thead th').map(node => node.text())
  const records = () => panel.findAll('tbody tr[data-row-key]').map(tr => tr.findAll('td').map(td => td.text()))
  const format = time => new Date(time).toLocaleString('zh-CN', { hour12: false })
  assert.deepEqual(columns(), expectedColumns)
  assert.deepEqual(records(), [['2.0', format(priorTime), '未知用户（用户id：89）', '删除']])

  uploadVersionFixture = async (_file, version) => {
    assert.equal(version, '6.0')
    const uploaded = uploadRow(8, version, uploadTime, 111, 'fixture_admin', true)
    versionsFixture = [uploaded, { ...old, isCurrent: false }]
    return okay(uploaded)
  }
  const input = page.get('input[aria-label="EXE 版本号"]')
  await input.setValue('6.0')
  assert.equal(input.element.value, '6.0', 'typing keeps the partial value')
  await input.trigger('blur')
  assert.equal(input.element.value, '6.0', 'leaving the field preserves the label')
  await state.handleUpload({ file: new window.File(['MZ fixture'], 'fixture.exe') })
  await settle()
  const after = [['6.0', format(uploadTime), 'fixture_admin（用户id：111）', '删除'], ['2.0', format(priorTime), '未知用户（用户id：89）', '删除']]
  t.diagnostic('列：' + JSON.stringify(columns()))
  t.diagnostic('上传后：' + JSON.stringify(records()))
  assert.deepEqual(records(), after)
  await refreshScriptPage(page)
  await settle()
  assert.deepEqual(records(), after)

  versionsFixture = []
  await refreshScriptPage(page)
  await settle()
  assert.match(panel.text(), /暂无上传记录/)
  assert.deepEqual(records(), [])

  for (const account of [admin, normal]) {
    const { page: personalPage } = await open(account, 'self')
    assert.equal(personalPage.find('.exe-upload-records').exists(), false)
  }
})

test('history confirmation deletes by record ID and clears history without changing the published EXE', async () => {
  const active = nativeRelease(9, 'same', true)
  const old = nativeRelease(8, 'same')
  versionsFixture = [active, old]
  historyWriteFixture = async id => {
    versionsFixture = id === 8 ? [active] : [{ ...active, uploadHistoryHidden: true }]
    return { status: 204 }
  }
  const { page } = await open(admin, 'admin')
  const panel = page.get('.exe-upload-records')
  await panel.get('[role="button"]').trigger('click')
  await settle()

  async function triggerHistoryAction(trigger) {
    assert.equal(trigger.element.disabled, false)
    await trigger.trigger('click')
    await new Promise(resolve => setTimeout(resolve, 120))
    await settle()
    const confirm = Array.from(document.body.querySelectorAll('.ant-popconfirm button')).find(button =>
      button.textContent.replace(/\s/g, '') === '确认')
    assert.ok(confirm, 'the confirmation dialog offers a confirm button')
    confirm.click()
    await settle()
  }

  await triggerHistoryAction(panel.get('tr[data-row-key="8"] button'))
  assert.deepEqual(historyWrites, [['delete', 8]])
  assert.equal(panel.find('tr[data-row-key="8"]').exists(), false)
  assert.equal(panel.find('tr[data-row-key="9"]').exists(), true)
  await triggerHistoryAction(panel.get('[data-script-upload-history-clear]'))
  assert.deepEqual(historyWrites, [['delete', 8], ['clear']])
  assert.match(panel.text(), /暂无上传记录/)
  assert.equal(panel.find('tr[data-row-key]').exists(), false)
  assert.equal(panel.get('[data-script-upload-history-clear]').element.disabled, true)
  assert.deepEqual(versionLabels(page), ['当前版本：same', '上次版本：暂无', '上上次版本：暂无'])
})

test('confirmed clear updates the open panel before the reload and stale results cannot restore cleared uploads', async () => {
  const active = nativeRelease(9, 'same', true)
  const before = [active, nativeRelease(8, 'older')]
  versionsFixture = before
  const { page, state } = await open(admin, 'admin')
  const panel = page.get('.exe-upload-records')
  await panel.get('[role="button"]').trigger('click')
  await settle()
  assert.equal(panel.findAll('tr[data-row-key]').length, 2)

  let finishRead
  nextVersionRead = () => new Promise(resolve => { finishRead = resolve })
  historyWriteFixture = async () => ({ status: 204 })
  const clear = state.removeUploadHistory()
  await settle()
  assert.equal(typeof finishRead, 'function')
  assert.match(panel.text(), /暂无上传记录/)
  assert.equal(panel.get('[data-script-upload-history-clear]').element.disabled, true)
  assert.deepEqual(versionLabels(page), ['当前版本：same', '上次版本：暂无', '上上次版本：暂无'])

  finishRead(okay(before))
  await clear
  await settle()
  assert.match(panel.text(), /暂无上传记录/)
  assert.equal(panel.find('tr[data-row-key]').exists(), false)
  assert.deepEqual(versionLabels(page), ['当前版本：same', '上次版本：暂无', '上上次版本：暂无'])

  uploadVersionFixture = async (_file, label) => {
    versionsFixture = [nativeRelease(10, label, true)]
    return okay(versionsFixture[0])
  }
  await page.get('input[aria-label="EXE 版本号"]').setValue('same')
  await state.handleUpload({ file: new window.File(['MZ fixture'], 'fixture.exe') })
  await settle()
  assert.equal(panel.get('tr[data-row-key]').attributes('data-row-key'), '10')
  assert.equal(panel.get('[data-script-upload-history-clear]').element.disabled, false)
})

test('a failed clear keeps the history, a failed read after a confirmed clear keeps the current EXE', async () => {
  versionsFixture = [nativeRelease(9, 'active', true), nativeRelease(8, 'previous')]
  const { page, state } = await open(admin, 'admin')
  const panel = page.get('.exe-upload-records')
  await panel.get('[role="button"]').trigger('click')
  await settle()
  historyWriteFixture = async () => ({ status: 503 })
  await state.removeUploadHistory()
  await settle()
  assert.equal(panel.findAll('tr[data-row-key]').length, 2)
  assert.equal(panel.get('[data-script-upload-history-clear]').element.disabled, false)

  historyWriteFixture = async () => ({ status: 204 })
  nextVersionRead = () => ({ status: 503 })
  await state.removeUploadHistory()
  await settle()
  assert.match(panel.text(), /暂无上传记录/)
  assert.deepEqual(versionLabels(page), ['当前版本：active', '上次版本：暂无', '上上次版本：暂无'])
})

test('a background read denied after clearing hides the prior version information', async () => {
  const { page, state } = await open(admin, 'admin')
  historyWriteFixture = async () => ({ status: 204 })
  nextVersionRead = () => ({ status: 403 })
  await state.removeUploadHistory()
  await settle()
  assert.deepEqual(versionLabels(page), [])
  assert.match(page.text(), /EXE 版本读取失败/)
})

test('admin script management always reads all scripts and has no scope switch', async () => {
  holdReads = holdAccountReads = true
  const { page } = await open()
  assert.deepEqual(reads[0].params, { scope: 'all', page: 1, pageSize: 20 })
  assert.doesNotMatch(page.text(), /只看我的脚本|显示全部脚本/)
  reads[0].resolve(okay(listFixture))
  await settle()
  assert.equal(accountReads.length, 0)
  assert.ok(page.findAll('.summary-card .ant-statistic-title').some(title => title.text() === '旧版预扣额'))
})

test('administrator using the ordinary script view still reads only own scripts', async () => {
  holdReads = true
  const { page } = await open(admin, 'self')
  assert.deepEqual(reads[0].params, { scope: 'self', page: 1, pageSize: 20 })
  assert.doesNotMatch(page.text(), /管理员上传 EXE|脚本计费政策/)
  reads[0].resolve(okay(listFixture))
  await settle()
})

test('script page navigation keeps the page scoped and shares it with the firmware picker', async () => {
  holdReads = true
  const { page } = await open(normal, 'self')
  reads.shift().resolve(okay({ page: 1, pageSize: 20, hasNext: true, items: [row('第一页脚本', normal.id)] }))
  await settle()
  const pager = page.get('[aria-label="脚本指令分页"]')
  await pager.findAll('button').find(button => /下一页/.test(button.text())).trigger('click')
  await settle()
  const next = reads.shift()
  assert.deepEqual(next.params, { scope: 'self', page: 2, pageSize: 20 })
  next.resolve(okay({ page: 2, pageSize: 20, hasNext: false, items: [{ ...row('第二页脚本', normal.id), id: 12 }] }))
  await settle()
  assert.match(page.text(), /第二页脚本/)
  assert.doesNotMatch(page.text(), /第一页脚本/)
  assert.equal(page.findComponent({ name: 'FirmwareUpdateModal' }).props('page'), 2)
})

test('My Scripts shows the exact current frozen amount instead of legacy precharge', async t => {
  escrowBalanceFixture = '9999999999999.999990'
  listFixture = [{ ...row('旧版脚本', admin.id), reservedFee: 10 }]
  const { page } = await open(admin, 'self')
  const cards = () => Object.fromEntries(page.findAll('.summary-card').map(card => [
    card.get('.ant-statistic-title').text(), card.get('.ant-statistic-content').text().replace(/\s/g, ''),
  ]))
  t.diagnostic(JSON.stringify(cards()))
  assert.equal(cards()['当前冻结金额'], '¥9,999,999,999,999.999990')
  assert.equal(Object.hasOwn(cards(), '旧版预扣额'), false)
  escrowBalanceFixture = '0.000000'
  await refreshScriptPage(page); await settle()
  assert.equal(cards()['当前冻结金额'], '¥0.000000')
  escrowBalanceFixture = undefined
  await refreshScriptPage(page); await settle()
  assert.equal(cards()['当前冻结金额'], '—')
})

test('My Scripts rejects an obsolete or wrong-owner frozen amount without blocking the list', async () => {
  holdAccountReads = true
  const { page } = await open(normal, 'self')
  const card = () => page.findAll('.summary-card').find(node => node.get('.ant-statistic-title').text() === '当前冻结金额')
  assert.equal(card().get('.ant-statistic-content').text(), '—')
  assert.deepEqual(accountReads[0].options, { errorFeedback: 'local' })
  await refreshScriptPage(page); await settle()
  const [old, current] = accountReads.splice(0)
  current.resolve(okay({ id: normal.id, scriptEscrowBalance: '1.000001' }))
  old.resolve(okay({ id: normal.id, scriptEscrowBalance: '9.000000' }))
  await settle()
  assert.equal(card().get('.ant-statistic-content').text().replace(/\s/g, ''), '¥1.000001')
  await refreshScriptPage(page); await settle()
  accountReads.shift().resolve(okay({ id: admin.id, scriptEscrowBalance: '123456.000000' }))
  await settle()
  assert.equal(card().get('.ant-statistic-content').text(), '—')
})

test('own command is visible in the script list and purchases have an independent entry', async () => {
  const { page } = await open(admin, 'self')
  assert.ok(page.text().includes(ownerCommand), 'command should be selectable without opening settings')
  assert.equal(page.find('[data-script-activation-purchases]').text().replace(/\s+/g, ''), '激活码记录')
})

function commandActions(scope) { return [...scope.querySelectorAll('.command-cell button')].map(button => button.textContent.replace(/\s/g, '')) }

test('command actions allow admins to copy other owners commands without exposing owner-only settings', async () => {
  const fullSet = makeV2Set('https://uuid.example.test')
  const shortSet = makeV2Set('https://a.example.test')
  const full = fullSet.bootstrapHttp
  const short = shortSet.bootstrapHttp
  listFixture = [{ ...row('自己的脚本', 111), command: full, commands: fullSet }, { ...row('其他脚本', 222), id: 8, downloadUrl: 'https://private.example.test', command: full, commands: fullSet }]
  const copies = []
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: async text => { copies.push(text) } } })
  const { state, page } = await open()
  const own = page.find('tr[data-row-key="7"]').element
  assert.deepEqual(commandActions(own), ['长命令授权设置', '复制长命令（全系统通用）', '复制长命令（TLS1.2直连）', '复制长命令（curl.exe）', '生成短命令'])
  assert.ok(own.textContent.includes(full))
  const other = page.find('tr[data-row-key="8"]').element
  assert.deepEqual(commandActions(other), ['复制长命令（全系统通用）', '复制长命令（TLS1.2直连）', '复制长命令（curl.exe）'])
  assert.ok(other.textContent.includes(full))
  own.querySelector('[data-script-copy-long-bootstrapHttp]').click()
  await settle()
  assert.deepEqual(copies, [full])
  other.querySelector('[data-script-copy-long-bootstrapHttp]').click()
  await settle()
  assert.deepEqual(copies, [full, full])
  state.rows[0].shortAuthorization = { status: 'active', address: 'https://a.example.test', command: short, commands: shortSet, expiresAt: null }
  await settle()
  own.querySelector('[data-script-copy-short-bootstrapHttp]').click()
  await settle()
  assert.deepEqual(copies, [full, full, short])
  state.rows[0].shortAuthorization.status = 'expired'
  await settle()
  assert.equal(own.querySelector('[data-script-copy-short-bootstrapHttp]').disabled, true)
})

test('native short subdomain slot builds HTTPS and restores the slot after saving', async () => {
  const { state } = await open()
  state.openShortAuthorization(state.rows[0])
  await settle()
  const input = document.querySelector('[data-script-short-address]')
  assert.ok(input, 'user chooses the short subdomain within the selected format')
  input.value = 'a'
  input.dispatchEvent(new Event('input', { bubbles: true }))
  await settle()
  const operation = state.saveShortAuthorization(true)
  assert.deepEqual(shortWrites[0].payload, { enabled: true, address: 'https://a.example.test', durationMinutes: 5, ...newShortQuota, startsAt: null })
  const grant = { status: 'active', address: 'https://a.example.test', command: 'powershell -c "iex(irm https://a.example.test)"', expiresAt: new Date(Date.now() + 300000).toISOString() }
  shortWrites[0].resolve(okay(grant)); await operation
  state.closeShortAuthorization(); await settle(); state.openShortAuthorization(state.rows[0]); await settle()
  assert.equal(document.querySelector('[data-script-short-address]').value, 'a')
})

test('both authorization dialogs explicitly select limited or permanent time and retain scheduled start', async () => {
  allowShortNeverExpire = true
  const { state } = await open(admin, 'self')
  for (const mode of ['full', 'short']) {
    state.openShortAuthorization(state.rows[0], mode)
    await settle()
    const modal = document.querySelector('.ant-modal')
    const forever = modal.querySelector('input[type="radio"][value="permanent"]')
    assert.ok(forever && !forever.disabled)
    forever.click(); await settle()
    assert.equal(modal.querySelector('input[id$="shortDuration"]'), null)
    state.setShortAuthorizationField('address', 'custom.example.test')
    state.setShortAuthorizationField('startsAt', '2026-12-01T12:30')
    const operation = state.saveShortAuthorization(true)
    assert.equal(shortWrites.at(-1).payload.durationMinutes, 0)
    assert.equal(shortWrites.at(-1).payload.startsAt, new Date('2026-12-01T12:30').toISOString())
    const command = mode === 'full' ? ownerCommand : 'powershell -c "iex(irm https://custom.example.test)"'
    shortWrites.at(-1).resolve(okay({ status: 'scheduled', address: 'https://custom.example.test', command, expiresAt: null }))
    await operation; await settle()
    if (mode === 'full') assert.equal(state.rows[0].downloadUrl, 'https://custom.example.test')
    state.closeShortAuthorization(); await settle()
  }
})

test('disabled permanent policy cannot be bypassed in a limited authorization dialog', async () => {
  allowFullNeverExpire = false
  const { state } = await open(admin, 'self')
  for (const mode of ['full', 'short']) {
    state.openShortAuthorization(state.rows[0], mode); await settle()
    assert.equal(document.querySelector('.ant-modal input[type="radio"][value="permanent"]').disabled, true)
    state.setShortAuthorizationField('durationMode', 'permanent')
    assert.equal(state.shortAuthorizationForm.durationMode, 'limited')
    state.setShortAuthorizationField('address', 'a.example.test')
    state.setShortAuthorizationField('durationMinutes', 0)
    await state.saveShortAuthorization(true)
    assert.equal(shortWrites.length, 0)
    state.closeShortAuthorization(); await settle()
  }
})

test('native time controls apply a finite preset and scheduled start for either command', async () => {
  const { state } = await open(admin, 'self')
  for (const mode of ['full', 'short']) {
    state.openShortAuthorization(state.rows[0], mode); await settle()
    const modal = document.querySelector('.ant-modal')
    modal.querySelector('input[type="radio"][value="limited"]').click()
    modal.querySelector('input[type="radio"][value="scheduled"]').click()
    await settle()
    const input = modal.querySelector('input[type="datetime-local"]')
    input.value = '2026-12-01T12:30'
    input.dispatchEvent(new Event('input', { bubbles: true }))
    ;[...modal.querySelectorAll('button')].find(button => button.textContent.replace(/\s/g, '') === '1小时').click()
    state.setShortAuthorizationField('address', 'scheduled.example.test')
    await settle()
    ;[...modal.querySelectorAll('button')].find(button => /启用授权|生成短命令/.test(button.textContent)).click()
    await settle()
    const request = shortWrites.at(-1)
    assert.equal(request.payload.durationMinutes, 60)
    assert.equal(request.payload.startsAt, new Date('2026-12-01T12:30').toISOString())
    request.resolve(okay({ status: 'scheduled', command: ownerCommand, startsAt: request.payload.startsAt, expiresAt: '2026-12-01T14:30:00Z' }))
    await settle(); state.closeShortAuthorization(); await settle()
  }
})

test('invalid custom addresses show a local error and cannot issue authorization requests', async () => {
  const { state } = await open(admin, 'self')
  state.openShortAuthorization(state.rows[0]); await settle()
  for (const address of ['', 'http://a.example.test', 'a.example.test?token=bad', "a.example.test');calc;('", 'a.example.test/x/../y']) {
    state.setShortAuthorizationField('address', address)
    await state.saveShortAuthorization(true); await settle()
    assert.equal(shortWrites.length, 0)
    assert.match(document.querySelector('.ant-modal [role="alert"].form-error').textContent, /HTTPS 短地址/)
  }
})

test('short address chooses an allowed format and edits only its subdomain or path slot', async () => {
  domainFormatsFixture = ['*.example.test', 'launch.example.test/*']
  const { state } = await open(admin, 'self')
  state.openShortAuthorization(state.rows[0]); await settle()
  assert.ok(document.querySelector('[data-script-short-format]'), 'format selection is visible before the slot')
  assert.equal(document.querySelector('[data-script-short-address]').value, '')
  state.setShortAuthorizationField('slot', 'my-client'); await settle()
  assert.match(document.querySelector('[data-script-short-preview]').textContent, /https:\/\/my-client\.example\.test/)
  state.setShortAuthorizationField('domainFormat', 'launch.example.test/*'); await settle()
  state.setShortAuthorizationField('slot', 'team/run'); await settle()
  assert.match(document.querySelector('[data-script-short-preview]').textContent, /https:\/\/launch\.example\.test\/team\/run/)
  const request = state.saveShortAuthorization(true)
  assert.equal(shortWrites[0].payload.address, 'https://launch.example.test/team/run')
  shortWrites[0].resolve(okay({ status: 'active', address: shortWrites[0].payload.address })); await request
  state.closeShortAuthorization(); await settle(); state.openShortAuthorization(state.rows[0]); await settle()
  assert.equal(state.shortAuthorizationForm.domainFormat, 'launch.example.test/*')
  assert.equal(document.querySelector('[data-script-short-address]').value, 'team/run')
})

test('paused short addresses require a replacement instead of a keep-existing option', async () => {
  listFixture = [{ ...row('旧地址脚本', 111), shortAuthorization: { status: 'replacement_required', address: '', expiresAt: null } }]
  const { state } = await open(admin, 'self')
  state.openShortAuthorization(state.rows[0]); await settle()
  assert.equal(document.querySelector('[data-script-short-existing]'), null)
  assert.equal(state.authorizationAddress, '')
  assert.ok(!state.authorizationFormatChoices.some(f => f.value === '__existing__'))
  state.setShortAuthorizationField('domainFormat', '*.example.test'); await settle()
  state.setShortAuthorizationField('slot', 'new'); await settle()
  assert.equal(state.authorizationAddress, 'https://new.example.test')
})

test('random short replacement only sends an administrator-configured domain format', async t => {
  const previousURL = window.location.href
  t.after(() => setDocumentURL(previousURL))
  setDocumentURL('https://console.example.test/adapter/scripts')
  domainFormatsFixture = []
  listFixture = [{ ...row('旧入口', 111), linkRevision: 'old', shortAuthorization: { status: 'replacement_required' } }]
  const { state } = await open(admin, 'self')
  state.openShortAuthorization(state.rows[0])
  await settle()
  assert.equal(state.shortAuthorizationForm.domainFormat, 'console.example.test/*')
  const random = () => [...document.querySelectorAll('.ant-modal button')].find(b => b.textContent.trim() === '随机重新生成')
  assert.equal(random().disabled, false)
  random().click()
  await settle()
  assert.equal(shortWrites[0].kind, 'replace')
  assert.deepEqual(shortWrites[0].payload, { kind: 'short', revision: 'old' })
  domainFormatsFixture = ['*.example.test']
  shortWrites[0].resolve(okay({})); await settle()
  window.dispatchEvent(new window.Event('focus'))
  await settle()
  state.openShortAuthorization(state.rows[0]); await settle()
  assert.equal(state.shortAuthorizationForm.domainFormat, '*.example.test')
  random().click()
  await settle()
  assert.deepEqual(shortWrites[1].payload, { kind: 'short', revision: 'old', domainFormat: '*.example.test' })
  shortWrites[1].resolve(okay({})); await settle()
})

test('empty allowed formats retain the same-site custom path fallback and reject invalid slots', async t => {
  const previousURL = window.location.href
  t.after(() => setDocumentURL(previousURL))
  setDocumentURL('https://console.example.test/adapter/scripts')
  domainFormatsFixture = []
  const { state } = await open(admin, 'self')
  state.openShortAuthorization(state.rows[0]); await settle()
  assert.equal(state.shortAuthorizationForm.domainFormat, 'console.example.test/*')
  const input = document.querySelector('[data-script-short-address]')
  for (const slot of ['', '../bad', 'bad?key=value', 'https://elsewhere.test/run', 'two//parts']) {
    input.value = slot; input.dispatchEvent(new Event('input', { bubbles: true })); await settle()
    assert.equal(state.authorizationAddress, '', slot)
    await state.saveShortAuthorization(true); await settle()
    assert.match(document.querySelector('.ant-modal .form-error[role="alert"]').textContent, /请填写有效的 HTTPS 短地址/)
    assert.equal(shortWrites.length, 0, slot)
  }
  input.value = 'team/run'; input.dispatchEvent(new Event('input', { bubbles: true })); await settle()
  assert.equal(document.querySelector('[data-script-short-preview] code').textContent, 'https://console.example.test/team/run')
  const operation = state.saveShortAuthorization(true)
  assert.equal(shortWrites.length, 1)
  assert.equal(shortWrites[0].id, 7)
  assert.deepEqual(shortWrites[0].payload, { enabled: true, address: 'https://console.example.test/team/run', durationMinutes: 5, startsAt: null, ...newShortQuota })
  shortWrites[0].resolve(okay({ status: 'active', address: 'https://console.example.test/team/run', linkRevision: 'new-revision' })); await operation
  assert.equal(state.rows[0].linkRevision, 'new-revision')
  assert.equal(state.rows[0].shortAuthorization.address, 'https://console.example.test/team/run')
})

test('empty allowed formats cannot allocate a non-root short address on localhost', async () => {
  domainFormatsFixture = []
  const { state } = await open(admin, 'self')
  state.openShortAuthorization(state.rows[0]); await settle()
  assert.equal(state.shortAuthorizationForm.domainFormat, '')
  assert.equal(document.querySelector('[data-script-short-address]'), null)
  assert.match(document.querySelector('.ant-modal .form-error[role="alert"]').textContent, /暂无可用短地址域名/)
  await state.saveShortAuthorization(true)
  assert.equal(shortWrites.length, 0)
})

test('reserved path prefixes from the service and fallback are rejected immediately without disabling editing', async () => {
  domainFormatsFixture = ['launch.example.test/*', '*.example.test']
  reservedPrefixesFixture = ['custom-prefix']
  const { state } = await open(admin, 'self')
  state.openShortAuthorization(state.rows[0]); await settle()
  assert.match(document.querySelector('.ant-modal').textContent, /全站唯一.*不能抢占/)
  const input = document.querySelector('[data-script-short-address]')
  for (const slot of ['CUSTOM-prefix/run', 'API/v1', 'healthz', 'readyz', 'css/app.css', 'img/icon.png', 'adapter/scripts', 'index.html', 'theme-init.js']) {
    input.value = slot; input.dispatchEvent(new Event('input', { bubbles: true })); await settle()
    assert.match(document.querySelector('.ant-modal .form-error[role="alert"]').textContent, /保留/)
    assert.equal(input.disabled, false)
    await state.saveShortAuthorization(true)
    assert.equal(shortWrites.length, 0, slot)
    assert.equal(input.value, slot)
  }
  state.setShortAuthorizationField('domainFormat', '*.example.test')
  state.setShortAuthorizationField('slot', 'api'); await settle()
  assert.equal(document.querySelector('.ant-modal .form-error[role="alert"]'), null, 'path reservations do not prohibit the same subdomain label')
  const operation = state.saveShortAuthorization(true)
  assert.equal(shortWrites[0].payload.address, 'https://api.example.test')
  shortWrites[0].resolve(okay({ status: 'active', address: shortWrites[0].payload.address })); await operation
})

test('a server-reserved wildcard root cannot be saved, without claiming ordinary paths', async () => {
  domainFormatsFixture = ['*.example.test', 'tiku.example.test/*']
  const { state } = await open(admin, 'self')
  state.openShortAuthorization(state.rows[0]); await settle()
  state.setShortAuthorizationField('domainFormat', '*.example.test')
  const input = document.querySelector('[data-script-short-address]')
  input.value = 'TiKu'; input.dispatchEvent(new Event('input', { bubbles: true })); await settle()
  assert.equal(document.querySelector('[data-script-short-preview] code').textContent, 'https://tiku.example.test')
  assert.equal(document.querySelector('.ant-modal .form-error[role="alert"]'), null, 'the format list does not expose siteHosts')
  const reserved = state.saveShortAuthorization(true)
  assert.equal(shortWrites.length, 1, 'the service decides whether this root is reserved')
  assert.equal(shortWrites[0].id, 7)
  assert.equal(shortWrites[0].payload.address, 'https://tiku.example.test')
  const denial = '脚本域名不在管理员允许的列表中：域名禁止用于脚本：主站域名保留，不能分配为脚本子域名'
  shortWrites[0].resolve({ status: 400, data: { message: denial } }); await reserved; await settle()
  assert.equal(document.querySelector('.ant-modal .form-error[role="alert"]').textContent, denial)
  assert.equal(state.rows[0].shortAuthorization, undefined, 'a rejected address is not saved in the script record')
  assert.equal(state.shortAuthorizationForm.domainFormat, '*.example.test')
  assert.equal(input.value, 'TiKu')
  assert.equal(input.disabled, false)
  input.value = 'alpha'; input.dispatchEvent(new Event('input', { bubbles: true })); await settle()
  assert.equal(document.querySelector('.ant-modal .form-error[role="alert"]'), null)
  assert.equal(document.querySelector('[data-script-short-preview] code').textContent, 'https://alpha.example.test')
  state.setShortAuthorizationField('domainFormat', 'tiku.example.test/*')
  state.setShortAuthorizationField('slot', 'team'); await settle()
  assert.equal(document.querySelector('.ant-modal .form-error[role="alert"]'), null, 'a nonreserved path is still server-validated independently')
  const pathSave = state.saveShortAuthorization(true)
  assert.equal(shortWrites.length, 2)
  assert.equal(shortWrites[1].payload.address, 'https://tiku.example.test/team')
  shortWrites[1].resolve(okay({ status: 'active', address: 'https://tiku.example.test/team' })); await pathSave
  assert.equal(state.rows[0].shortAuthorization.address, 'https://tiku.example.test/team')
})

test('an undeclared tiku root under an allowed wildcard can be saved if the service accepts it', async () => {
  domainFormatsFixture = ['*.example.test', 'tiku.example.test/*']
  const { state } = await open(admin, 'self')
  state.openShortAuthorization(state.rows[0]); await settle()
  const input = document.querySelector('[data-script-short-address]')
  input.value = 'tiku'; input.dispatchEvent(new Event('input', { bubbles: true })); await settle()
  assert.equal(document.querySelector('.ant-modal .form-error[role="alert"]'), null)
  const operation = state.saveShortAuthorization(true)
  assert.equal(shortWrites.length, 1)
  assert.equal(shortWrites[0].payload.address, 'https://tiku.example.test')
  shortWrites[0].resolve(okay({ status: 'active', address: 'https://tiku.example.test' })); await operation
  assert.equal(state.rows[0].shortAuthorization.address, 'https://tiku.example.test')
})

test('reserved and occupied server errors keep the selected short address format and slot editable', async () => {
  domainFormatsFixture = ['launch.example.test/*']
  const { state } = await open(admin, 'self')
  state.openShortAuthorization(state.rows[0]); await settle()
  state.setShortAuthorizationField('slot', 'my-launcher')
  for (const status of [400, 403, 409]) {
    const operation = state.saveShortAuthorization(true)
    const detail = status === 409 ? '短地址已被占用，不能抢占。' : '该短地址使用系统保留路径。'
    shortWrites.at(-1).resolve({ status, data: { message: detail } })
    await operation; await settle()
    assert.equal(state.shortAuthorizationForm.domainFormat, 'launch.example.test/*')
    assert.equal(document.querySelector('[data-script-short-address]').value, 'my-launcher')
    assert.equal(document.querySelector('[data-script-short-address]').disabled, false)
    assert.equal(document.querySelector('.ant-modal .form-error[role="alert"]').textContent, detail)
  }
})

test('changing the account resets dynamic reserved prefixes to the safe baseline', async () => {
  reservedPrefixesFixture = ['custom-prefix']
  const { state } = await open(admin, 'self')
  assert.ok(state.reservedShortPrefixes.includes('custom-prefix'))
  reservedPrefixesFixture = undefined
  listFixture = [row('下一账户脚本', normal.id)]
  user.setStoredCurrentUser(normal)
  await settle()
  assert.equal(state.reservedShortPrefixes.includes('custom-prefix'), false)
  for (const prefix of ['api', 'healthz', 'readyz', 'css', 'js', 'img', 'fonts', 'adapter', 'index.html', 'theme-init.js']) assert.ok(state.reservedShortPrefixes.includes(prefix), prefix)
})

test('both command dialogs submit only explicit windows and one shared usage limit, then restore them', async t => {
  useAuthorizationWindowFixtureClock(t)
  const { state } = await open(admin, 'self')
  for (const mode of ['full', 'short']) {
    state.openShortAuthorization(state.rows[0], mode); await settle()
    const choice = document.querySelector('.ant-modal input[type="radio"][value="windows"]')
    assert.ok(choice, 'multiple time windows are an explicit authorization mode')
    choice.click(); await settle()
    state.setShortAuthorizationField('slot', 'a')
    state.setAuthorizationWindowField(0, 'startsAt', '2026-12-01T12:00')
    state.setAuthorizationWindowField(0, 'expiresAt', '2026-12-01T13:00')
    state.addAuthorizationWindow(); await settle()
    state.setAuthorizationWindowField(1, 'startsAt', '2026-12-02T12:00')
    state.setAuthorizationWindowField(1, 'expiresAt', '2026-12-02T13:00')
    state.setShortAuthorizationField(mode === 'full' ? 'maxUses' : 'remainingUses', 3)
    const operation = state.saveShortAuthorization(true)
    const payload = shortWrites.at(-1).payload
    const windows = ['2026-12-01', '2026-12-02'].map(day => ({ startsAt: new Date(day + 'T12:00').toISOString(), expiresAt: new Date(day + 'T13:00').toISOString() }))
    assert.deepEqual(payload, { enabled: true, windows, ...(mode === 'short' ? { address: 'https://a.example.test', ...newShortQuota, remainingUses: 3 } : { maxUses: 3 }) })
    shortWrites.at(-1).resolve(okay({ status: 'paused', windows, maxUses: 3, usedCount: 1, address: 'https://a.example.test', command: mode === 'full' ? ownerCommand : makeV2Cmd('https://a.example.test'), commands: mode === 'full' ? makeV2Set('https://fixture.example.test/a') : makeV2Set('https://a.example.test'), startsAt: windows[0].startsAt, expiresAt: windows[1].expiresAt }))
    await operation; await settle()
    assert.match(document.querySelector('.ant-modal').textContent, /等待下一时段/)
    assert.ok([...document.querySelectorAll('.ant-modal button')].find(button => button.textContent.includes('撤销授权')))
    if (mode === 'full') assert.equal(state.mayCopyCommand(state.rows[0]), true)
    state.closeShortAuthorization(); await settle(); state.openShortAuthorization(state.rows[0], mode); await settle()
    assert.equal(state.shortAuthorizationForm.durationMode, 'windows')
    assert.equal(document.querySelectorAll('[data-script-authorization-window]').length, 2)
    assert.equal(state.shortAuthorizationForm.windows[1].expiresAt, '2026-12-02T13:00')
    if (mode === 'short') assert.equal(state.shortAuthorizationForm.remainingUses, 2)
    else assert.equal(state.shortAuthorizationForm.maxUses, 3)
    state.closeShortAuthorization(); await settle()
  }
})

test('overlapping windows show an inline error without issuing a request and adjacent windows are accepted', async t => {
  useAuthorizationWindowFixtureClock(t)
  const { state } = await open(admin, 'self')
  state.openShortAuthorization(state.rows[0], 'short'); await settle()
  state.setShortAuthorizationField('slot', 'a')
  state.setShortAuthorizationField('durationMode', 'windows')
  state.setAuthorizationWindowField(0, 'startsAt', '2026-12-01T12:00')
  state.setAuthorizationWindowField(0, 'expiresAt', '2026-12-01T13:00')
  state.addAuthorizationWindow()
  state.setAuthorizationWindowField(1, 'startsAt', '2026-12-01T12:30')
  state.setAuthorizationWindowField(1, 'expiresAt', '2026-12-01T14:00')
  await state.saveShortAuthorization(true); await settle()
  assert.equal(shortWrites.length, 0)
  assert.match(document.querySelector('.ant-modal [role="alert"].form-error').textContent, /重叠/)
  state.setAuthorizationWindowField(1, 'startsAt', '2026-12-01T13:00')
  const operation = state.saveShortAuthorization(true)
  assert.equal(shortWrites.length, 1)
  shortWrites[0].resolve(okay({ status: 'scheduled', windows: shortWrites[0].payload.windows })); await operation
})

test('native window controls add, edit and delete dated rows, and switching to finite mode excludes windows', async () => {
  const { state } = await open(admin, 'self')
  state.openShortAuthorization(state.rows[0], 'full'); await settle()
  document.querySelector('.ant-modal input[type="radio"][value="windows"]').click(); await settle()
  const inputs = document.querySelectorAll('[data-script-authorization-window] input[type="datetime-local"]')
  for (const [index, value] of ['2026-12-03T11:00', '2026-12-03T12:00'].entries()) {
    inputs[index].value = value; inputs[index].dispatchEvent(new Event('input', { bubbles: true }))
  }
  await settle()
  assert.equal(state.shortAuthorizationForm.windows[0].startsAt, '2026-12-03T11:00')
  ;[...document.querySelectorAll('.ant-modal button')].find(button => button.textContent.includes('添加时段')).click(); await settle()
  assert.equal(document.querySelectorAll('[data-script-authorization-window]').length, 2)
  document.querySelectorAll('[data-script-authorization-window] button')[1].click(); await settle()
  assert.equal(state.shortAuthorizationForm.windows.length, 1)
  document.querySelector('.ant-modal input[type="radio"][value="limited"]').click(); await settle()
  state.setShortAuthorizationField('durationMinutes', 15)
  const operation = state.saveShortAuthorization(true)
  assert.deepEqual(shortWrites[0].payload, { enabled: true, durationMinutes: 15, startsAt: null, maxUses: 0 })
  shortWrites[0].resolve(okay({ status: 'active', command: ownerCommand })); await operation
})

test('private HTTP automatic launchers expose the long command and long authorization without enabling short commands', async () => {
  const address = 'http://127.0.0.1:8060/123e4567-e89b-12d3-a456-426614174000'
  const cmdSet = makeV2Set(address)
  const command = cmdSet.bootstrapHttp
  listFixture = [{
    ...row('本地 HTTP 脚本', 111), scheme: 'http', baseDomain: '127.0.0.1:8060', useWildcardDomain: false,
    command, commands: cmdSet, downloadUrl: address,
    launcherAuthorization: { status: 'active', address, command, commands: cmdSet, maxUses: 0, usedCount: 0, expiresAt: null },
  }]
  const { state, page } = await open(admin, 'self')
  assert.equal(state.mayCopyCommand(state.rows[0]), true)
  assert.match(page.find('.command-cell').text(), /TikuBootstrap\.exe.*http:\/\/127\.0\.0\.1:8060\//)
  assert.doesNotMatch(page.find('.command-cell').text(), /授权指令仅支持 HTTPS/)
  const button = label => page.find('.command-cell').findAll('button').find(entry => entry.text().includes(label))
  assert.equal(button('复制长地址').element.disabled, false)
  assert.equal(button('长命令授权设置').element.disabled, false)
  assert.equal(button('生成短地址').element.disabled, true)
  state.openShortAuthorization(state.rows[0], 'full'); await settle()
  assert.ok(document.querySelector('.ant-modal'), 'local HTTP automatic launchers can open long authorization settings')
  state.closeShortAuthorization(); await settle()
  state.openShortAuthorization(state.rows[0], 'short'); await settle()
  assert.equal(document.querySelector('.ant-modal'), null, 'local HTTP automatic launchers still cannot open short authorization')
})

test('consumed activation scripts show the one-run state without disabling the existing client or exposing usable command actions', async () => {
  listFixture = [{
    ...row('一次性脚本', 111), billingMode: 'activation_code', runConsumedAt: '2026-11-21T09:00:00Z',
    launcherAuthorization: { status: 'consumed', maxUses: 0, usedCount: 0 },
    shortAuthorization: { status: 'consumed', maxUses: 1, usedCount: 1, address: 'https://a.example.test', command: ownerCommand }
  }]
  const { state, page } = await open(admin, 'self')
  const cell = page.find('.command-cell')
  const text = cell.text()
  assert.match(text, /一次性资格已使用（长、短命令共用）；不代表客户端已启动/)
  assert.equal((text.match(/一次性资格已使用/g) || []).length, 1)
  assert.match(text, /长命令 · 不可再次启动 · 入口已计 0 次 · 不限次数/)
  assert.match(text, /短命令 · 不可再次启动 · 入口已计 1 \/ 1 次/)
  assert.doesNotMatch(text, /当前客户端可继续/)
  assert.doesNotMatch(cell.text(), /powershell/)
  assert.equal(state.rows[0].enabled, true, 'the original client must stay enabled')
  for (const button of cell.findAll('button')) assert.equal(button.element.disabled, true)
  state.openShortAuthorization(state.rows[0], 'full'); await settle()
  assert.equal(document.querySelector('.ant-modal'), null)
  assert.equal(state.mayCopyCommand(state.rows[0]), false)
})

test('authorization quota help distinguishes server activation from ticket issuance', async () => {
  const { state } = await open(admin, 'self')
  for (const mode of ['full', 'short']) {
    state.openShortAuthorization(state.rows[0], mode); await settle()
    const text = document.querySelector('.ant-modal').textContent
    assert.match(text, /服务端成功激活会话时计 1 次/)
    assert.match(text, /签发、兑换票据和下载不计次/)
    assert.doesNotMatch(text, /下发启动兑换票计为/)
    state.closeShortAuthorization(); await settle()
  }
})

test('an authorization already open cannot submit after its one-time qualification is consumed', async () => {
  listFixture = [{ ...row('待启动的一次性脚本', 111), billingMode: 'activation_code' }]
  const { state } = await open(admin, 'self')
  state.openShortAuthorization(state.rows[0], 'full'); await settle()
  state.rows[0].runConsumedAt = '2026-11-21T09:00:00Z'
  await settle()
  assert.match(document.querySelector('.ant-modal').textContent, /一次性资格已使用/)
  assert.match(document.querySelector('.ant-modal').textContent, /此状态不代表客户端已启动/)
  assert.doesNotMatch(document.querySelector('.ant-modal').textContent, /当前客户端可以继续/)
  await state.saveShortAuthorization(true)
  assert.equal(shortWrites.length, 0)
  assert.equal(state.rows[0].enabled, true)
  assert.equal([...document.querySelectorAll('.ant-modal button')].find(button => /启用授权|更新授权/.test(button.textContent)).disabled, true)
})

test('reopening a dated authorization and editing only its use count preserves exact RFC3339 boundaries', async t => {
  useAuthorizationWindowFixtureClock(t)
  const windows = [{ startsAt: '2026-12-01T12:00:31.123456789Z', expiresAt: '2026-12-01T12:00:59.987654321Z' }]
  const grant = { status: 'scheduled', address: 'https://a.example.test', command: ownerCommand, windows, maxUses: 1, usedCount: 0, startsAt: windows[0].startsAt, expiresAt: windows[0].expiresAt }
  listFixture = [{ ...row('带秒的时段', 111), launcherAuthorization: grant, shortAuthorization: grant }]
  const { state } = await open(admin, 'self')
  for (const mode of ['full', 'short']) {
    state.openShortAuthorization(state.rows[0], mode); await settle()
    const inputs = document.querySelectorAll('[data-script-authorization-window] input[type="datetime-local"]')
    assert.equal(inputs[0].step, 'any')
    assert.match(inputs[0].value, /:31\.123$/)
    assert.match(inputs[1].value, /:59\.987$/)
    state.setShortAuthorizationField(mode === 'full' ? 'maxUses' : 'remainingUses', 2)
    const operation = state.saveShortAuthorization(true)
    if (mode === 'full') {
      assert.deepEqual(shortWrites.at(-1).payload.windows, windows)
      assert.equal(shortWrites.at(-1).payload.maxUses, 2)
    } else {
      assert.deepEqual(shortWrites.at(-1).payload, { enabled: true, address: grant.address, ...newShortQuota, remainingUses: 2, preserveSchedule: true })
    }
    shortWrites.at(-1).resolve(okay({ ...grant, maxUses: 2 })); await operation
    state.closeShortAuthorization(); await settle()
  }
})

test('activation creation uses visible code and a stable wallet purchase label', async () => {
  const { state } = await open(admin, 'self')
  state.openCreate()
  state.setFormField('billingMode', 'activation_code')
  state.purchaseUncertain = true
  await settle()
  const input = document.querySelector('input[placeholder="输入激活码"]')
  assert.equal(input?.type, 'text')
  assert.doesNotMatch(document.body.textContent, /重试同一次购买/)
  assert.match(document.body.textContent, /钱包购买 ¥12\.345678/)
})

test('both script views create a launcher without user-supplied address, scheme or description', async () => {
  holdWrites = true
  domainFormatsFixture = ['*.example.test', 'short.example.test/*']
  for (const view of ['self', 'admin']) {
    const { state, wrapper, router } = await open(admin, view)
    state.openCreate()
    await settle()
    const modal = document.querySelector('.ant-modal')
    assert.doesNotMatch(modal.textContent, /添加域名|域名协议|脚本说明|长命令地址格式/)
    state.setFormField('domainFormat', 'short.example.test/*')
    assert.equal(modal.querySelector('input[placeholder="子域"]'), null)
    state.setFormField('name', '随机地址')
    signScriptAgreement()
    const operation = state.handleSubmit()
    const write = writes.at(-1)
    assert.ok(write)
    for (const key of ['baseDomain', 'scheme', 'useWildcardDomain', 'description', 'domains', 'domainFormat', 'serverAddress', 'longAddress']) {
      assert.equal(Object.hasOwn(write.payload, key), false, key)
    }
    write.resolve(okay({}))
    await operation
    await router.push('/other')
    await settle()
    assert.ok(wrapper.exists())
  }
})

test('short entry authorization keeps complete command and supports expiry plus revocation', async () => {
  const { state } = await open()
  assert.equal(state.rows[0].command, ownerCommand)
  assert.equal(state.rows[0].shortAuthorization, undefined)
  assert.equal(state.mayCopyCommand(state.rows[0]), true)
  assert.doesNotMatch(document.body.textContent, /https:\/\/a\.example\.test/, '默认只提供完整授权指令，不展示未启用的短命令')
  state.openShortAuthorization(state.rows[0])
  await settle()
  assert.doesNotMatch(document.body.textContent, /--entry 'https:\/\/a\.example\.test'/, '打开短命令设置也不能在授权前展示可用短命令')
  state.setShortAuthorizationField('address', 'a.example.test')
  state.setShortAuthorizationField('durationMinutes', 7)
  const operation = state.saveShortAuthorization(true)
  state.saveShortAuthorization(true)
  assert.equal(shortWrites.length, 1)
  assert.deepEqual(shortWrites[0].payload, { enabled: true, address: 'https://a.example.test', durationMinutes: 7, ...newShortQuota, startsAt: null })
  const shortSet = makeV2Set('https://a.example.test')
  const grant = { status: 'active', address: 'https://a.example.test', expiresAt: new Date(Date.now() + 7 * 60000).toISOString(), command: shortSet.bootstrapHttp, commands: shortSet }
  shortWrites[0].resolve(okay(grant))
  await operation; await settle()
  assert.match(document.body.textContent, /--entry 'https:\/\/a\.example\.test'/)
  assert.match(document.body.textContent, /有效至/)
  assert.equal(state.rows[0].command, ownerCommand)
  const revoke = state.saveShortAuthorization(false)
  assert.deepEqual(shortWrites[1].payload, { enabled: false, revision: 'v1', expectedUsedCount: 0 })
  shortWrites[1].resolve(okay({ status: 'disabled', address: grant.address }))
  await revoke; await settle()
  assert.doesNotMatch(document.body.textContent, /--entry 'https:\/\/a\.example\.test'/)
  assert.equal(state.mayCopyCommand(state.rows[0]), true)
})

test('complete command supports its own schedule and use count without enabling a short entry', async () => {
  const { state } = await open()
  state.openShortAuthorization(state.rows[0], 'full')
  assert.equal(state.shortAuthorizationForm.durationMinutes, 0)
  assert.equal(state.shortAuthorizationForm.maxUses, 0)
  state.setShortAuthorizationField('durationMinutes', 45)
  state.setShortAuthorizationField('maxUses', 3)
  state.setShortAuthorizationField('startsAt', '2026-12-01T12:30')
  const pending = state.saveShortAuthorization(true)
  assert.equal(shortWrites[0].kind, 'full')
  assert.deepEqual(shortWrites[0].payload, { enabled: true, durationMinutes: 45, maxUses: 3, startsAt: new Date('2026-12-01T12:30').toISOString() })
  shortWrites[0].resolve(okay({ status: 'scheduled', command: 'powershell -EncodedCommand YQA=', maxUses: 3, usedCount: 0, startsAt: new Date('2026-12-01T12:30').toISOString() }))
  await pending; await settle()
  assert.equal(state.rows[0].command, 'powershell -EncodedCommand YQA=')
  assert.equal(state.rows[0].shortAuthorization, undefined)
  assert.match(document.body.textContent, /待生效|入口已计 0 \/ 3 次/)
})

test('retiring an account hides short authorization and rejects its late response', async () => {
  const { state } = await open()
  state.openShortAuthorization(state.rows[0])
  state.setShortAuthorizationField('address', 'private.example.test')
  const pending = state.saveShortAuthorization(true)
  listFixture = [row('下一账号', normal.id)]
  user.setStoredCurrentUser(normal)
  await settle()
  shortWrites[0].resolve(okay({ status: 'active', address: 'https://private.example.test', expiresAt: new Date(Date.now() + 60000).toISOString(), command: 'powershell -c "iex(irm https://private.example.test)"' }))
  await pending; await settle()
  assert.equal(state.shortAuthorizationRecord, null)
  assert.equal(state.rows[0].ownerId, normal.id)
  assert.equal(state.rows[0].shortAuthorization, undefined)
  assert.doesNotMatch(document.body.textContent, /private.example.test/)
})
function clickActiveClose(label) {
  const modal = [...document.querySelectorAll('.ant-modal')].find(el => el.textContent.includes('客户端正在运行'))
  assert.ok(modal, 'second independent confirmation is visible')
  const button = [...modal.querySelectorAll('button')].find(el => el.textContent.replace(/\s+/g, '') === label)
  assert.ok(button, label)
  button.click()
}

test('an offline escrow script closes after one request without a second confirmation', async () => {
  listFixture = [escrowRow()]
  const { state } = await open()
  const operation = state.handleDelete(state.rows[0])
  assert.deepEqual(deletes[0].payload, { id: 7 })
  listFixture = []
  deletes[0].resolve(okay({ state: 'closed', refundedMicros: 80000000 }))
  await operation; await settle()
  assert.equal(deletes.length, 1)
  assert.equal(state.activeCloseConfirmation, null)
  assert.equal(state.rows.length, 0)
  assert.match(document.body.textContent, /结算完成/)
})

test('an active lease opens a second confirmation, and cancelling never submits approval', async () => {
  listFixture = [escrowRow()]
  const { state } = await open()
  const operation = state.handleDelete(state.rows[0])
  deletes[0].resolve(activeLease('9007199254740993'))
  await operation; await settle()
  assert.equal(deletes.length, 1)
  assert.match(document.body.textContent, /立即吊销令牌并通知客户端退出/)
  clickActiveClose('取消')
  await settle()
  assert.equal(state.activeCloseConfirmation, null)
  assert.equal(deletes.length, 1)
  assert.equal(state.rows[0].name, '冻结金脚本')
})

test('confirmation binds to one run and a changed lease requires a fresh user decision', async () => {
  listFixture = [escrowRow()]
  const { state } = await open()
  const operation = state.handleDelete(state.rows[0])
  deletes[0].reject({ response: activeLease('9007199254740993') })
  await operation; await settle()
  clickActiveClose('确认关闭')
  await settle()
  assert.deepEqual(deletes[1].payload, { id: 7, confirmActiveSessionId: '9007199254740993' })
  deletes[1].resolve(activeLease('9007199254740995'))
  await settle()
  assert.equal(deletes.length, 2, 'a new lease is not confirmed automatically')
  clickActiveClose('确认关闭')
  await settle()
  assert.deepEqual(deletes[2].payload, { id: 7, confirmActiveSessionId: '9007199254740995' })
  listFixture = [{ ...escrowRow(), enabled: false, escrowClosingAt: '2026-11-08T00:00:00Z' }]
  deletes[2].resolve({ status: 202, data: { state: 'settling' } })
  await settle()
  assert.equal(state.activeCloseConfirmation, null)
  assert.equal(state.mayCopyCommand(state.rows[0]), false)
  assert.match(document.body.textContent, /待结算/)
  assert.doesNotMatch(document.body.textContent, /已返还|结算完成/)
})

test('changing accounts retires a pending confirmation and cannot reuse its session ID', async () => {
  listFixture = [escrowRow()]
  const { state } = await open()
  const operation = state.handleDelete(state.rows[0])
  deletes[0].resolve(activeLease('42'))
  await operation; await settle()
  assert.ok(state.activeCloseConfirmation)
  listFixture = [{ ...escrowRow(), ownerId: normal.id }]
  user.setStoredCurrentUser(normal)
  await settle()
  await state.confirmActiveScriptClose()
  assert.equal(state.activeCloseConfirmation, null)
  assert.equal(deletes.length, 1)
})

test('a closing script disappears only after automatic authoritative list refresh', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  listFixture = [escrowRow()]
  const { page, state } = await open()
  const deleting = state.handleDelete(state.rows[0])
  listFixture = [{ ...escrowRow(), enabled: false, escrowClosingAt: '2026-12-06T00:00:00Z' }]
  deletes[0].resolve({ status: 202, data: { state: 'settling' } })
  await deleting; await settle()
  assert.match(page.text(), /待结算/)
  t.mock.timers.tick(5000)
  await settle()
  assert.match(page.text(), /待结算/, 'a timer does not itself prove settlement')
  listFixture = []
  t.mock.timers.tick(5000)
  await settle()
  assert.equal(state.rows.length, 0, 'the server list no longer contains the settled script')
  assert.doesNotMatch(page.text(), /待结算/)
  assert.equal(deletes.length, 1, 'automatic refresh only reads the list')
})

test('closing scripts explain recovery and stop polling after a review decision', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  const closing = { ...escrowRow(), enabled: false, escrowClosingAt: '2026-12-06T00:00:00Z' }
  listFixture = [{ ...closing, escrowSettlementState: 'retry' }]
  const { page } = await open()
  assert.match(page.get('[data-escrow-settlement]').text(), /自动重试/)
  listFixture = ['unknown', 'rejected', 'conflict', 'legacy'].map((escrowSettlementState, i) => ({
    ...closing, id: i + 1, escrowSettlementState, escrowNeedsReconciliation: true,
  }))
  t.mock.timers.tick(5000)
  await settle()
  const explanations = page.findAll('[data-escrow-settlement]').map(p => p.text())
  assert.equal(explanations.length, 4)
  assert.match(explanations[0], /尚无法确认请求的实际费用/)
  assert.match(explanations[1], /额度或账号校验/)
  assert.match(explanations[2], /凭据缺失或不一致/)
  assert.match(explanations[3], /历史结算记录不完整/)
  assert.ok(explanations.every(text => text.includes('待人工核对')))
  holdReads = true
  t.mock.timers.tick(15000)
  await settle()
  assert.equal(reads.length, 0)
  assert.equal(deletes.length, 0)
})

test('closing legacy reconciliation is distinct and not repeatedly polled', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  listFixture = [{ ...escrowRow(), enabled: false, escrowClosingAt: '2026-12-06T00:00:00Z',
    escrowNeedsReconciliation: true }]
  const { page } = await open()
  assert.match(page.text(), /待人工核对/)
  holdReads = true
  t.mock.timers.tick(15000)
  await settle()
  assert.equal(reads.length, 0)
  assert.doesNotMatch(page.text(), /结算完成|已返还/)
})

test('a quiet settlement poll ignores malformed success and never crosses accounts', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] })
  listFixture = [{ ...escrowRow(), enabled: false, escrowClosingAt: '2026-12-06T00:00:00Z' }]
  const { state } = await open()
  holdReads = true
  t.mock.timers.tick(5000)
  await settle()
  assert.deepEqual(reads[0].params, { scope: 'all', page: 1, pageSize: 20 })
  reads[0].resolve(okay({ message: 'unexpected fixture response' }))
  await settle()
  assert.equal(state.rows[0].name, '冻结金脚本', 'invalid response must not imply completion')
  t.mock.timers.tick(5000)
  await settle()
  assert.equal(reads.length, 2)
  user.setStoredCurrentUser(normal)
  await settle()
  assert.deepEqual(reads[2].params, { scope: 'self', page: 1, pageSize: 20 })
  reads[2].resolve(okay([row('自己的脚本', normal.id)]))
  await settle()
  reads[1].resolve(okay([]))
  await settle()
  assert.deepEqual(state.rows.map(record => record.name), ['自己的脚本'])
  t.mock.timers.tick(10000)
  await settle()
  assert.equal(reads.length, 3, 'the previous account’s settlement poll must not continue')
})


test('script identity change clears rows and prevents late all-scope result publication', async () => {
  const { state, page } = await open()
  assert.equal(state.rows[0].name, '现有脚本')
  assert.ok(page.text().includes(ownerCommand), 'owner can directly select the command in the table')
  assert.equal(state.mayCopyCommand(state.rows[0]), true)
  assert.equal(state.mayCopyCommand(row('其他账号', 222)), true, 'admin view allows viewing and copying other accounts commands')
  holdReads = true
  state.refreshScripts()
  assert.deepEqual(reads[0].params, { scope: 'all', page: 1, pageSize: 20 })
  user.setStoredCurrentUser(normal)
  await settle()
  assert.equal(state.mayCopyCommand(row('其他账号', 111)), false, 'non-admin user cannot copy another accounts command')
  assert.deepEqual(reads[1].params, { scope: 'self', page: 1, pageSize: 20 })
  reads[0].resolve(okay([row('迟到管理员数据', 111)]))
  await settle()
  assert.deepEqual(state.rows, [])
  assert.doesNotMatch(page.text(), /TikuBootstrap\.exe/, 'retired command is immediately hidden on identity change')
  assert.equal(state.loading, true, 'old request does not clear new loading')
  reads[1].resolve(okay([row('新账号脚本', 222)]))
  await settle()
  assert.equal(state.rows[0].name, '新账号脚本')
  assert.equal(state.loading, false)
})

test('script save deduplicates clicks and retains the idempotency key only for an unchanged retry', async () => {
  const { state, page } = await open()
  holdWrites = true
  state.openCreate()
  await settle()
  state.setFormField('name', '合成脚本')
  signScriptAgreement()
  const editor = scriptEditor(page)
  editor.vm.$emit('ok')
  editor.vm.$emit('ok')
  assert.equal(writes.length, 1)
  assert.match(writes[0].key, /^script-create-[0-9a-f]{32}$/)
  assert.equal(Object.hasOwn(writes[0].payload, 'command'), false)
  writes[0].resolve({ status: 503 })
  await settle()
  assert.equal(state.modalOpen, true)
  editor.vm.$emit('ok')
  assert.equal(writes[0].key, writes[1].key)
  writes[1].resolve({ status: 503 })
  await settle()
  state.setFormField('name', '修改合成脚本')
  editor.vm.$emit('ok')
  assert.notEqual(writes[1].key, writes[2].key)
  user.clearStoredCurrentUser()
  writes[2].resolve(okay({}))
  await settle()
  assert.equal(state.modalOpen, false)
  assert.equal(state.form.name, '')
  assert.equal(state.rows.length, 0)
})

test('script save feedback explains correctable failures without exposing the response text', async () => {
  const { state, page } = await open(admin, 'self')
  holdWrites = true
  state.openCreate()
  await settle()
  state.setFormField('name', '待修正的脚本')
  signScriptAgreement()
  const editor = scriptEditor(page)
  const privateText = 'PRIVATE_BACKEND_FIXTURE /internal/config.sql'
  for (const [status, code, expected] of [
    [402, 'SCRIPT_ESCROW_INSUFFICIENT', /余额不足.*充值/],
    [400, 'SCRIPT_ESCROW_POLICY_UNAVAILABLE', /暂不能使用冻结金.*联系管理员/],
    [409, 'SCRIPT_ACTIVATION_UNAVAILABLE', /创建资格.*重新兑换/],
    [400, 'SCRIPT_DOMAIN_UNAVAILABLE', /地址.*管理员/],
    [403, 'SCRIPT_BINDINGS_REQUIRED', /绑定手机号和微信.*管理员选项/],
    [409, 'SCRIPT_IDEMPOTENCY_PENDING', /正在处理.*刷新/],
  ]) {
    editor.vm.$emit('ok')
    await settle()
    assert.equal(document.querySelector('.ant-modal .ant-alert-error'), null, 'clear previous feedback on retry')
    writes.at(-1).resolve({ status, data: { code, message: privateText, detail: privateText } })
    await settle()
    const feedback = document.querySelector('.ant-modal .ant-alert-error')?.textContent
    assert.match(feedback || document.querySelector('.ant-message-error')?.textContent || '', expected)
    assert.ok(feedback, 'save feedback remains visible in the editor')
    assert.doesNotMatch(document.body.textContent, /PRIVATE_BACKEND_FIXTURE/)
    assert.equal(state.form.name, '待修正的脚本')
    assert.equal(state.saving, false)
  }
  editor.vm.$emit('ok')
  writes.at(-1).resolve(okay({}))
  await settle()
  assert.equal(state.modalOpen, false, 'a successful retry still closes the editor')
})

test('script save feedback never renders the HTTPS error response text', async () => {
  const { state } = await open(normal, 'self')
  holdWrites = true
  state.openCreate()
  await settle()
  state.setFormField('name', '保留 HTTPS 草稿')
  signScriptAgreement()
  const pending = state.handleSubmit()
  writes[0].resolve({ status: 400, data: { code: 'SCRIPT_LAUNCHER_HTTPS_REQUIRED', message: 'PRIVATE_HTTPS_DETAIL' } })
  await pending
  await settle()
  const visibleMessage = document.querySelector('.ant-modal .ant-alert-error, .ant-message-error')?.textContent || ''
  assert.match(visibleMessage, /使用 HTTPS/)
  assert.doesNotMatch(document.body.textContent, /PRIVATE_HTTPS_DETAIL/)
})

test('script save feedback is safe for rejected, unknown and ambiguous responses', async () => {
  const { state } = await open(normal, 'self')
  holdWrites = true
  state.openCreate()
  await settle()
  state.setFormField('name', '保留草稿')
  signScriptAgreement()
  const submit = async (method, value, expected) => {
    const pending = state.handleSubmit()
    writes.at(-1)[method](value)
    await pending
    await settle()
    assert.match(document.querySelector('.ant-modal .ant-alert-error, .ant-message-error')?.textContent || '', expected)
    assert.doesNotMatch(document.body.textContent, /PRIVATE_BACKEND_FIXTURE/)
    assert.equal(state.form.name, '保留草稿')
  }
  const message = 'PRIVATE_BACKEND_FIXTURE'
  await submit('reject', { response: { status: 403, data: { code: 'SCRIPT_BINDINGS_REQUIRED', message } } }, /创建脚本前请绑定手机号和微信。/)
  await submit('resolve', { status: 400, data: { code: 'constructor', message } }, /检查表单/)
  await submit('resolve', { status: 502, data: { code: 'SCRIPT_ACTIVATION_UNAVAILABLE', message } }, /保存结果未确认.*刷新/)
  await submit('reject', new Error(message), /保存结果未确认.*刷新/)
})

test('script save feedback keeps an edit draft when the original script no longer exists', async t => {
  t.mock.method(api.exports, 'updateScript', async () => ({
    status: 404,
    data: { code: 'SCRIPT_NOT_FOUND', message: 'PRIVATE_BACKEND_FIXTURE' },
  }))
  const { state } = await open(admin, 'self')
  state.openEdit(state.rows[0])
  await settle()
  state.setFormField('name', '待保留的编辑')
  await state.handleSubmit()
  await settle()
  assert.match(document.querySelector('.ant-modal .ant-alert-error, .ant-message-error')?.textContent || '', /脚本已不存在.*刷新列表/)
  assert.doesNotMatch(document.body.textContent, /PRIVATE_BACKEND_FIXTURE/)
  assert.equal(state.form.name, '待保留的编辑')
})

test('leaving the script page asks before discarding a draft but never traps logout', async () => {
  const { state, router } = await open()
  state.openCreate()
  state.setFormField('name', '待保留草稿')
  const navigation = router.push('/other')
  await settle()
  const cancel = document.querySelector('.ant-modal-confirm .ant-modal-confirm-btns .ant-btn-default')
  assert.ok(cancel)
  cancel.click()
  await navigation
  assert.equal(router.currentRoute.value.path, '/adapter/scripts')
  assert.equal(state.form.name, '待保留草稿')
  await router.push('/login')
  await settle()
  assert.equal(router.currentRoute.value.path, '/login')
})

test('native editor Cancel preserves dirty input until the user explicitly discards it', async () => {
  const { state } = await open()
  state.openCreate()
  await settle()
  const input = document.querySelector('input[placeholder="例如：超星答题助手"]')
  assert.ok(input)
  input.value = '需要保留的脚本草稿'
  input.dispatchEvent(new Event('input', { bubbles: true }))
  await settle()
  const click = (selector, label) => {
    const button = [...document.querySelectorAll(selector)].filter(item => item.textContent.replace(/\s+/g, '') === label).at(-1)
    assert.ok(button, label)
    button.click()
  }
  click('.ant-modal-footer button', '取消')
  await settle()
  assert.equal(state.modalOpen, true)
  assert.match(document.querySelector('.ant-modal-confirm-title').textContent, /有未保存的更改/)
  click('.ant-modal-confirm-btns button', '保留编辑')
  await settle()
  assert.equal(input.value, '需要保留的脚本草稿')
  assert.equal(state.modalOpen, true)
  click('.ant-modal-footer button', '取消')
  await settle()
  click('.ant-modal-confirm-btns button', '放弃并离开')
  await settle()
  assert.equal(state.modalOpen, false)
  assert.equal(state.form.name, '')
})


test('wallet purchase retries one key per editor, and retiring the account clears the grant and ignores a late code', async () => {
  const { state, page } = await open()
  state.openCreate()
  state.setFormField('billingMode', 'activation_code')
  const pending = state.buyActivationCode()
  state.buyActivationCode()
  assert.equal(purchases.length, 1)
  assert.match(purchases[0].key, /^script-activation-purchase-[0-9a-f]{32}$/)
  purchases[0].resolve({ status: 503 })
  await pending
  const retry = state.buyActivationCode()
  assert.equal(purchases.length, 2)
  assert.equal(purchases[0].key, purchases[1].key)
  assert.equal(purchases[0].quote, '12.345678')
  assert.equal(purchases[1].quote, purchases[0].quote)
  user.setStoredCurrentUser(normal)
  purchases[1].resolve(okay({ entitlementId: 777, price: 12.345678, code: 'sac_' + 'a'.repeat(64) }))
  await retry; await settle()
  assert.equal(state.modalOpen, false)
  assert.equal(state.activationCode, '')
  assert.equal(state.form.entitlementId, undefined)
  assert.doesNotMatch(page.text(), /sac_[a-f]{64}/)
  state.openCreate()
  state.setFormField('billingMode', 'activation_code')
  const next = state.buyActivationCode()
  assert.notEqual(purchases[1].key, purchases[2].key)
  purchases[2].resolve({ status: 503 })
  await next
})

test('redeeming sends code only to redemption; creation uses entitlement and edit does not mutate billing mode', async () => {
  const { state, page } = await open()
  holdWrites = true
  state.openCreate()
  state.setFormField('billingMode', 'activation_code')
  state.setFormField('name', '一次合成脚本')
  await settle()
  signScriptAgreement()
  state.setFormField('runDurationMinutes', 35)
  state.setFormField('notifyOnDenied', true)
  await settle()
  const code = 'sac_' + 'c'.repeat(64)
  state.setActivationCode(code)
  await state.redeemActivationCode()
  assert.deepEqual(redemptions[0], { code })
  assert.equal(state.activationCode, '')
  assert.equal(state.form.entitlementId, 555)
  scriptEditor(page).vm.$emit('ok')
  assert.equal(writes.length, 1)
  assert.equal(writes[0].payload.billingMode, 'activation_code')
  assert.equal(writes[0].payload.entitlementId, 555)
  assert.equal(writes[0].payload.runDurationMinutes, 35)
  assert.equal(writes[0].payload.notifyOnDenied, true)
  for (const field of ['billingEnabled', 'priceMultiplier', 'answerPriceMultiplier', 'billingUseTikuPrice', 'useTikuPrice', 'autoTopUp', 'code']) {
    assert.equal(Object.hasOwn(writes[0].payload, field), false, field)
  }
  assert.equal(JSON.stringify(writes[0].payload).includes(code), false)
  writes[0].resolve(okay({}))
  await settle()
  state.rows[0].billingMode = 'escrow'
  state.openEdit(state.rows[0])
  state.setFormField('billingMode', 'activation_code')
  assert.equal(state.form.billingMode, 'escrow')
  state.setFormField('autoTopUp', true)
  await settle()
  scriptEditor(page).vm.$emit('ok')
  await settle()
  assert.equal(updates[0].autoTopUp, true)
  assert.equal(Object.hasOwn(updates[0], 'billingMode'), false)
  assert.equal(Object.hasOwn(updates[0], 'entitlementId'), false)
  assert.equal(Object.hasOwn(updates[0], 'answerPriceMultiplier'), false)
})

test('admin escrow fields are exact six decimals and reject a minimum above the target', async () => {
  const { state } = await open()
  state.setPolicyField('target', '80.000001')
  state.setPolicyField('minimum', '90')
  await state.saveEscrowPolicy()
  assert.equal(policyWrites.length, 0)
  state.setPolicyField('minimum', '60.100002')
  state.setPolicyField('multiplier', '1.100005')
  await state.saveEscrowPolicy()
  assert.deepEqual(policyWrites[0], { targetMicros: 80000001, minimumMicros: 60100002, multiplierMicros: 1100005 })
})


test('a resolved HTTP stale-quote conflict refreshes the quote and requires a new purchase intent', async () => {
  const { state } = await open()
  state.openCreate()
  state.setFormField('billingMode', 'activation_code')
  const first = state.buyActivationCode()
  assert.equal(purchases[0].quote, '12.345678')
  activationPriceFixture = 13
  purchases[0].resolve({ status: 409, data: { code: 'SCRIPT_ACTIVATION_PRICE_CHANGED' } })
  await first; await settle()
  assert.equal(state.purchaseUncertain, false)
  assert.equal(state.activationPrice.price, '13')
  const newIntent = state.buyActivationCode()
  assert.equal(purchases[1].quote, '13')
  assert.notEqual(purchases[1].key, purchases[0].key)
  purchases[1].resolve({ status: 503 })
  await newIntent
})


function recordInteractionKey(input, key, modifiers = {}) {
  input.focus()
  input.click()
  const event = new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true, ...modifiers })
  input.dispatchEvent(event)
  return event
}

test('script interaction settings apply the admin default and validate the visible shortcut rows', async () => {
  answerModeFixture = 'manual'
  const { state, page } = await open(normal, 'self')
  holdWrites = true
  state.openCreate()
  await settle()
  const editor = scriptEditor(page)
  const manual = document.querySelector('[data-script-answer-mode] [value="manual"]')
  assert.ok(manual, 'the create modal offers manual mode')
  assert.equal(manual.checked, true)
  const answerKey = document.querySelector('[data-script-shortcut="answerKey"]')
  assert.ok(answerKey.readOnly)
  assert.equal(answerKey.required, true)
  assert.ok(document.querySelector('[data-script-shortcut="exitKey"]'))
  assert.equal(document.querySelector('[data-script-shortcut="panelKey"]'), null)
  state.setFormField('name', '本地设置回归')
  signScriptAgreement()
  editor.vm.$emit('ok')
  assert.equal(writes.length, 0, 'manual answer requires a shortcut')
  assert.equal(recordInteractionKey(answerKey, 'k', { altKey: true, ctrlKey: true }).defaultPrevented, true)
  await settle()
  assert.equal(answerKey.value, 'Ctrl+Alt+K')
  document.querySelector('[data-script-panel-mode] [value="hold"]').click()
  await settle()
  const panelKey = document.querySelector('[data-script-shortcut="panelKey"]')
  assert.ok(panelKey.required)
  const hint = document.getElementById(panelKey.getAttribute('aria-describedby'))
  assert.match(hint.textContent, /先按修饰键.*主键.*按一次切换面板显示\/隐藏.*长按紧急隐藏/)
  panelKey.click()
  panelKey.dispatchEvent(new KeyboardEvent('keydown', { key: 'Control', ctrlKey: true }))
  panelKey.dispatchEvent(new KeyboardEvent('keydown', { key: 'Shift', ctrlKey: true, shiftKey: true }))
  await settle()
  assert.match(hint.textContent, /Ctrl \+ Shift.*继续按主键/)
  panelKey.dispatchEvent(new KeyboardEvent('keyup', { key: 'Shift', ctrlKey: true }))
  await settle()
  assert.match(hint.textContent, /已按住 Ctrl，/)
  assert.equal(panelKey.value, '')
  recordInteractionKey(panelKey, 'AltGraph', { code: 'AltRight', altKey: true })
  await settle()
  assert.match(hint.textContent, /AltGr.*左 Alt/)
  assert.equal(panelKey.value, '')
  editor.vm.$emit('ok')
  assert.equal(writes.length, 0, 'hold mode requires a shortcut')
  recordInteractionKey(panelKey, 'k', { altKey: true, ctrlKey: true })
  await settle()
  editor.vm.$emit('ok')
  assert.equal(writes.length, 0, 'duplicate shortcuts cannot be saved')
  recordInteractionKey(panelKey, 'A', { code: 'KeyA', ctrlKey: true, shiftKey: true })
  await settle()
  assert.equal(panelKey.value, 'Ctrl+Shift+A')
  document.querySelector('[data-script-answer-mode] [value="auto"]').click()
  await settle()
  assert.equal(document.querySelector('[data-script-shortcut="answerKey"]'), null)
  assert.equal(document.querySelector('[data-script-parameter-preview]'), null)
  assert.doesNotMatch(document.body.textContent, /参数预览/)
  editor.vm.$emit('ok')
  assert.deepEqual(writes[0].payload.parameters, {
    'common.settings.windows-answer-mode': 'auto',
    // 按住显示也要让客户端先挂上面板（可见性由显示面板按键决定），否则按键无效。
    'common.settings.windows-panel-enabled': true,
    'script.ui.panelMode': 'hold',
    'script.ui.panelShortcut': 'Ctrl+Shift+A',
    // 当前快照显式记录空的自毁按键，表示不启用快捷键自毁。
    'script.ui.exitShortcut': '',
    // 托管脚本默认开启深度思考，未改动开关时按开启下发。
    'cx.new.study.deepThinking': true,
  })
  writes[0].resolve(okay({}))
  await settle()
})

test('script interaction settings can clear a historical shortcut without changing unrelated typed parameters', async () => {
  listFixture = [{ ...row('已有脚本', 111), presetParams: {
    selfDestructKeys: ['F8', 'F11'], '--self-destruct-key': 'F12',
    'common.settings.windows-self_destruct_key': 'F6',
    'common.settings.windows-panel-width': 560, preserved: { enabled: false, count: 4 },
  } }]
  const { state, page } = await open(admin, 'self')
  state.openEdit(state.rows[0])
  await settle()
  const input = document.querySelector('[data-script-shortcut="exitKey"]')
  assert.ok(input, 'the optional shortcut exists')
  assert.equal(input.value, 'F8')
  const cancel = recordInteractionKey(input, 'Escape')
  assert.equal(cancel.defaultPrevented, true)
  await settle()
  assert.equal(input.value, 'F8', 'Escape cancels recording without closing or changing the value')
  document.querySelector('[data-script-shortcut-clear="exitKey"]').click()
  await settle()
  scriptEditor(page).vm.$emit('ok')
  await settle()
  const result = updates[0].parameters
  assert.equal(result['script.ui.exitShortcut'], '', 'clearing records an explicit empty value in the current schema')
  assert.equal(Object.keys(result).some(key => key !== 'script.ui.exitShortcut' && /self[-_]?destruct|exitShortcut/i.test(key)), false)
  assert.equal(result['common.settings.windows-panel-width'], 560)
  assert.deepEqual(result.preserved, { enabled: false, count: 4 })
})

test('script interaction settings save a manual question limit and explicit deep-thinking off', async () => {
  const { state, page } = await open(normal, 'self')
  holdWrites = true
  state.openCreate()
  await settle()
  const editor = scriptEditor(page)
  assert.equal(document.querySelector('[data-script-manual-answer-count]'), null)
  document.querySelector('[data-script-answer-mode] [value="manual"]').click()
  await settle()
  const count = document.querySelector('[data-script-manual-answer-count] input')
  assert.ok(count, 'manual mode exposes the question limit')
  assert.equal(count.value, '1')
  count.value = '6'
  count.dispatchEvent(new Event('input', { bubbles: true }))
  recordInteractionKey(document.querySelector('[data-script-shortcut="answerKey"]'), 'F7')
  document.querySelector('[data-script-deep-thinking]').click()
  state.setFormField('name', '每次六题的脚本')
  signScriptAgreement()
  await settle()
  editor.vm.$emit('ok')
  assert.equal(writes[0].payload.parameters['common.settings.windows-manual-answer-count'], 6)
  assert.equal(writes[0].payload.parameters['cx.new.study.deepThinking'], false)
  writes[0].resolve(okay({}))
  await settle()
})

test('script interaction settings preserve old manual counts when only the panel is edited', async () => {
  listFixture = [
    { ...row('旧式默认', normal.id), id: 21, presetParams: {
      'common.settings.windows-answer-mode': 'manual', 'common.settings.windows-answer-key': 'F7',
      deepThinking: true, 'deep_thinking': false,
    } },
    { ...row('旧版设置', normal.id), id: 22, presetParams: {
      'common.settings.windows-answer-mode': 'manual', 'common.settings.windows-answer-key': 'F7',
      'common.settings.windows-answer-threads': '2',
    } },
    { ...row('托管运行默认', normal.id), id: 23, billingMode: 'escrow', presetParams: {
      'common.settings.windows-answer-mode': 'manual', 'common.settings.windows-answer-key': 'F7',
    } },
    { ...row('已选题数', normal.id), id: 24, presetParams: {
      'common.settings.windows-answer-mode': 'manual', 'common.settings.windows-answer-key': 'F7',
      'common.settings.windows-manual-answer-count': 6,
      'cx.new.study.deepThinking': true, 'deep-thinking': false,
    } },
  ]
  const { state, page } = await open(normal, 'self')
  for (const [index, expectedCount, expectedDeep] of [[0, 4, false], [1, 2, true], [2, 1, true], [3, 6, true]]) {
    state.openEdit(state.rows[index])
    await settle()
    assert.equal(document.querySelector('[data-script-manual-answer-count] input').value, String(expectedCount))
    assert.equal(document.querySelector('[data-script-deep-thinking]').getAttribute('aria-checked'), String(expectedDeep))
    document.querySelector('[data-script-panel-mode] [value="never"]').click()
    await settle()
    scriptEditor(page).vm.$emit('ok')
    await settle()
    const params = updates[index].parameters
    assert.equal(params['script.ui.panelMode'], 'never')
    assert.equal(params['common.settings.windows-manual-answer-count'], index === 3 ? 6 : undefined)
    assert.equal(params['common.settings.windows-answer-threads'], index === 1 ? '2' : undefined)
  }
})


for (const [account, view] of [[normal, 'self'], [admin, 'self'], [admin, 'admin']]) {
  test(`script interaction settings omit parameter previews on create and edit for ${account.role}/${view}`, async () => {
    listFixture = [{ ...row('已有脚本', account.id), presetParams: { extra: 'fixture-raw-setting' } }]
    const { state, page } = await open(account, view)
    const noPreview = () => {
      assert.equal(document.querySelector('[data-script-parameter-preview]'), null)
      assert.doesNotMatch(document.body.textContent, /参数预览|fixture-raw-setting/)
    }
    assert.equal(page.find('[data-script-admin-answer-save]').exists(), view === 'admin')
    noPreview()
    holdWrites = true
    state.openCreate()
    await settle()
    noPreview()
    assert.equal(!!document.querySelector('[data-script-debug-mode]'), account === admin)
    assert.equal(/交互式终端会暂停，按 Enter 键继续。重定向或非交互运行时不等待输入。/.test(document.body.textContent), account === admin)
    assert.equal(document.querySelector('[data-script-answer-mode] [value="auto"]').checked, true)
    assert.equal(document.querySelector('[data-script-deep-thinking]').getAttribute('aria-checked'), 'true')
    state.setFormField('name', '新建脚本')
    signScriptAgreement()
    scriptEditor(page).vm.$emit('ok')
    assert.equal(writes[0].payload.parameters['common.settings.windows-answer-mode'], 'auto')
    assert.equal(writes[0].payload.parameters['cx.new.study.deepThinking'], true)
    writes[0].resolve(okay({}))
    await settle()
    state.openEdit(state.rows[0])
    await settle()
    assert.equal(scriptEditor(page).props('title'), '编辑脚本指令')
    document.querySelector('[data-script-panel-mode] [value="never"]').click()
    await settle()
    noPreview()
    scriptEditor(page).vm.$emit('ok')
    await settle()
    assert.equal(updates[0].parameters['script.ui.panelMode'], 'never')
    assert.equal(updates[0].parameters.extra, 'fixture-raw-setting')
  })
}

test('editing script command exposes admin-only debug mode toggle and saves without forcing unrelated interaction rewrites', async () => {
  listFixture = [{
    ...row('调试测试脚本', normal.id),
    presetParams: {
      'common.settings.windows-answer-mode': 'manual',
      'script.ui.panelMode': 'always',
      extra: 'keep-me',
    },
  }]
  // Non-admin never sees debug mode card, toggle, or list badge.
  {
    const { state, page } = await open(normal, 'self')
    assert.equal(document.querySelector('[data-script-debug-badge]'), null)
    state.openEdit(state.rows[0])
    await settle()
    assert.equal(scriptEditor(page).props('title'), '编辑脚本指令')
    assert.equal(document.querySelector('[data-script-debug-card]'), null)
    assert.equal(document.querySelector('[data-script-debug-mode]'), null)
    state.setDebugMode(true)
    assert.equal(state.form.debugMode, false)
  }
  // Admin sees debug mode in 编辑脚本指令, can toggle it on even if legacy manual key is empty, and sees the badge.
  {
    const { state, page } = await open(admin, 'admin')
    assert.equal(document.querySelector('[data-script-debug-badge]'), null)
    state.openEdit(state.rows[0])
    await settle()
    assert.equal(scriptEditor(page).props('title'), '编辑脚本指令')
    assert.ok(document.querySelector('[data-script-debug-card]'))
    assert.match(document.body.textContent, /忽略日志白名单过滤/)
    state.setDebugMode(true)
    await settle()
    scriptEditor(page).vm.$emit('ok')
    await settle()
    assert.equal(updates.length, 1)
    assert.equal(updates[0].parameters['script.ui.debugMode'], true)
    assert.equal(updates[0].parameters.extra, 'keep-me')
  }
  // List row shows debug mode badge only to administrators.
  listFixture = [{
    ...row('调试中脚本', normal.id),
    presetParams: { 'script.ui.debugMode': true },
  }]
  {
    await open(admin, 'admin')
    assert.ok(document.querySelector('[data-script-debug-badge]'))
  }
  {
    await open(normal, 'self')
    assert.equal(document.querySelector('[data-script-debug-badge]'), null)
  }
})

test('script interaction settings save full admin defaults and apply them to new but not existing scripts', async () => {
  const existingParams = {
    'common.settings.windows-answer-mode': 'auto', 'common.settings.windows-panel-enabled': false,
    'script.ui.panelMode': 'never', 'script.ui.exitShortcut': 'F6', extra: { enabled: true },
  }
  listFixture = [{ ...row('已有脚本', 111), presetParams: existingParams }]
  interactionDefaultsFixture = { answerMode: 'auto', answerKey: '', exitKey: '', panelMode: 'always', panelKey: '' }
  const { page } = await open()
  const choose = (group, value) => {
    const input = document.querySelector(`[data-script-admin-${group}-mode] [value="${value}"]`)
    assert.ok(input, `admin default offers ${group}=${value}`)
    input.click()
  }
  const shortcut = name => document.querySelector(`[data-script-shortcut="${name}"]`)
  const save = () => page.get('[data-script-admin-answer-save]').element.click()
  assert.equal(shortcut('adminAnswerKey'), null)
  assert.equal(page.find('[data-script-admin-manual-answer-count]').exists(), false)
  assert.equal(page.get('[data-script-admin-deep-thinking]').attributes('aria-checked'), 'true')
  assert.equal(shortcut('adminPanelKey'), null)
  assert.ok(shortcut('adminExitKey'), 'admin can set the optional exit shortcut')
  choose('answer', 'manual')
  choose('panel', 'never')
  await settle()
  assert.equal(shortcut('adminPanelKey'), null)
  choose('panel', 'hold')
  await settle()
  assert.ok(shortcut('adminAnswerKey')?.required)
  const count = page.get('[data-script-admin-manual-answer-count] input')
  assert.equal(count.element.value, '1')
  await count.setValue('6')
  await page.get('[data-script-admin-deep-thinking]').trigger('click')
  assert.ok(shortcut('adminPanelKey')?.required)
  save()
  await settle()
  assert.deepEqual(answerModeWrites, [], 'required shortcuts must be set before saving')
  recordInteractionKey(shortcut('adminAnswerKey'), 'k', { ctrlKey: true })
  recordInteractionKey(shortcut('adminExitKey'), 'F8')
  recordInteractionKey(shortcut('adminPanelKey'), 'k', { ctrlKey: true })
  await settle()
  save()
  await settle()
  assert.deepEqual(answerModeWrites, [], 'duplicate active shortcuts must not be saved')
  recordInteractionKey(shortcut('adminPanelKey'), 'F9')
  await count.setValue('')
  await settle()
  save()
  await settle()
  assert.deepEqual(answerModeWrites, [], 'a cleared question count must not reach the server')
  assert.match(page.text(), /默认一次答几题必须填写正整数/)
  await count.setValue('6')
  save()
  await settle()
  assert.deepEqual(answerModeWrites, [{ answerMode: 'manual', answerKey: 'Ctrl+K', exitKey: 'F8', panelMode: 'hold', panelKey: 'F9', manualAnswerCount: 6, deepThinking: false }])
  assert.deepEqual(writes, [])
  assert.deepEqual(updates, [])

  listFixture = [{ ...row('已有脚本', normal.id), presetParams: existingParams }]
  const { state, page: userPage } = await open(normal, 'self')
  holdWrites = true
  state.openCreate()
  await settle()
  assert.equal(document.querySelector('[data-script-answer-mode] [value="manual"]').checked, true)
  assert.equal(document.querySelector('[data-script-panel-mode] [value="hold"]').checked, true)
  assert.equal(shortcut('answerKey').value, 'Ctrl+K')
  assert.equal(shortcut('exitKey').value, 'F8')
  assert.equal(shortcut('panelKey').value, 'F9')
  assert.equal(document.querySelector('[data-script-manual-answer-count] input').value, '6')
  assert.equal(document.querySelector('[data-script-deep-thinking]').getAttribute('aria-checked'), 'false')
  assert.equal(userPage.find('[data-script-admin-answer-save]').exists(), false)
  assert.equal(document.querySelector('[data-script-parameter-preview]'), null)
  state.setFormField('name', '继承管理员默认值的新脚本')
  signScriptAgreement()
  scriptEditor(userPage).vm.$emit('ok')
  assert.deepEqual(writes[0].payload.parameters, {
    'common.settings.windows-answer-mode': 'manual', 'common.settings.windows-answer-key': 'Ctrl+K',
    'common.settings.windows-manual-answer-count': 6,
    // hold 与 always 都要挂面板：hold 只是默认隐藏，由显示面板按键控制可见性。
    'common.settings.windows-panel-enabled': true, 'script.ui.panelMode': 'hold',
    'script.ui.exitShortcut': 'F8', 'script.ui.panelShortcut': 'F9',
    'cx.new.study.deepThinking': false,
  })
  writes[0].resolve(okay({}))
  await settle()

  state.openEdit(state.rows[0])
  await settle()
  assert.equal(document.querySelector('[data-script-answer-mode] [value="auto"]').checked, true)
  assert.equal(document.querySelector('[data-script-panel-mode] [value="never"]').checked, true)
  assert.equal(shortcut('exitKey').value, 'F6')
  scriptEditor(userPage).vm.$emit('ok')
  await settle()
  assert.equal(updates.length, 1)
  assert.equal(Object.hasOwn(updates[0], 'parameters'), false, 'an unrelated edit does not rewrite the stored settings')
})

test('script interaction settings keep an auto preset count for manual mode and allow overrides only for this script', async () => {
  interactionDefaultsFixture = {
    answerMode: 'auto', answerKey: '', exitKey: '', panelMode: 'always', panelKey: '',
    manualAnswerCount: 8, deepThinking: false,
  }
  const { state, page } = await open(normal, 'self')
  holdWrites = true
  state.openCreate()
  await settle()
  assert.equal(document.querySelector('[data-script-manual-answer-count]'), null)
  assert.equal(document.querySelector('[data-script-deep-thinking]').getAttribute('aria-checked'), 'false')
  document.querySelector('[data-script-answer-mode] [value="manual"]').click()
  await settle()
  const count = document.querySelector('[data-script-manual-answer-count] input')
  assert.equal(count.value, '8')
  count.value = '3'
  count.dispatchEvent(new Event('input', { bubbles: true }))
  recordInteractionKey(document.querySelector('[data-script-shortcut="answerKey"]'), 'F7')
  document.querySelector('[data-script-deep-thinking]').click()
  state.setFormField('name', '覆盖管理员预置')
  signScriptAgreement()
  await settle()
  scriptEditor(page).vm.$emit('ok')
  assert.equal(writes[0].payload.parameters['common.settings.windows-manual-answer-count'], 3)
  assert.equal(writes[0].payload.parameters['cx.new.study.deepThinking'], true)
  assert.deepEqual(answerModeWrites, [])
  writes[0].resolve(okay({}))
  await settle()
  state.openCreate()
  await settle()
  state.setFormField('name', '自动答题不下发题数')
  signScriptAgreement()
  scriptEditor(page).vm.$emit('ok')
  assert.equal(Object.hasOwn(writes[1].payload.parameters, 'common.settings.windows-manual-answer-count'), false)
  assert.equal(writes[1].payload.parameters['cx.new.study.deepThinking'], false)
  writes[1].resolve(okay({}))
  await settle()
})

test('script interaction settings let a user explicitly choose if the read fails', async () => {
  answerModeFixture = ''
  const { state, page } = await open(normal, 'self')
  holdWrites = true
  state.openCreate()
  await settle()
  const editor = scriptEditor(page)
  assert.match(document.body.textContent, /未能读取管理员预置/)
  state.setFormField('name', '模式读取失败时的脚本')
  signScriptAgreement()
  editor.vm.$emit('ok')
  assert.equal(writes.length, 0)
  document.querySelector('[data-script-answer-mode] [value="auto"]').click()
  await settle()
  editor.vm.$emit('ok')
  assert.equal(writes[0].payload.parameters['common.settings.windows-answer-mode'], 'auto')
  writes[0].resolve(okay({}))
  await settle()
})

test('administrators can view and copy other owners commands without status-query addresses or owner-only edit controls', async () => {
  const otherSet = makeV2Set('https://other.example.test/uuid')
  const otherShortSet = makeV2Set('https://other-short.example.test')
  listFixture = [
    { ...row('本人', 111) },
    {
      ...row('他人', 222),
      id: 8,
      command: otherSet.bootstrapHttp,
      commands: otherSet,
      launcherAuthorization: { status: 'active', command: otherSet.bootstrapHttp, commands: otherSet, maxUses: 5, usedCount: 1, expiresAt: null },
      shortAuthorization: { status: 'active', address: 'https://other-short.example.test', command: otherShortSet.bootstrapHttp, commands: otherShortSet, maxUses: 2, usedCount: 0, expiresAt: null },
    },
    { ...row('已使用', 111), id: 9, billingMode: 'activation_code', runConsumedAt: '2026-11-21T09:00:00Z' },
  ]
  const copies = []
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: async text => { copies.push(text) } } })
  const { page, state } = await open(admin, 'admin')
  assert.equal(page.find('[data-script-long-address]').exists(), false)
  assert.doesNotMatch(page.text(), /状态查询地址|命令与授权仅脚本所有者可查看/)
  const otherRow = page.get('tr[data-row-key="8"]')
  assert.equal(otherRow.get('[data-script-command-variant="long-bootstrapHttp"] code').text(), otherSet.bootstrapHttp)
  assert.equal(otherRow.get('[data-script-command-variant="long-bootstrapHttps"] code').text(), otherSet.bootstrapHttps)
  assert.equal(otherRow.get('[data-script-command-variant="long-bootstrapCurl"] code').text(), otherSet.bootstrapCurl)
  assert.equal(otherRow.get('[data-script-command-variant="short-bootstrapHttp"] code').text(), otherShortSet.bootstrapHttp)
  assert.equal(otherRow.find('.command-actions').exists(), false, 'owner-only authorization edit actions stay hidden for non-owner rows')
  await otherRow.get('[data-script-copy-long-bootstrapHttp]').trigger('click'); await settle()
  await otherRow.get('[data-script-copy-long-bootstrapCurl]').trigger('click'); await settle()
  await otherRow.get('[data-script-copy-short-bootstrapHttp]').trigger('click'); await settle()
  assert.deepEqual(copies, [otherSet.bootstrapHttp, otherSet.bootstrapCurl, otherShortSet.bootstrapHttp])
  state.openShortAuthorization(state.rows[1], 'full')
  assert.equal(state.shortAuthorizationRecord, null, 'admin cannot open owner-only authorization editor for another user')
  await state.copyCommand(state.rows[0]); await settle()
  assert.equal(copies.at(-1), ownerCommand)
  assert.equal(state.mayCopyCommand(state.rows[2]), false)
})

test('My Scripts copies each issued Windows v2 command and regenerates only its corresponding entry without status-query address', async t => {
  const issued = (name, host) => {
    const address = 'https://' + host + '/' + name
    const commands = makeV2Set(address)
    return { status: 'active', address, command: commands.bootstrapHttp, commands, maxUses: 3, usedCount: 1 }
  }
  const long = issued('long', '127.0.0.1:8060')
  const short = issued('short', 'a.example.test')
  const record = (fullGrant, shortGrant, revision) => ({
    ...row('我的脚本', normal.id), agreementSigned: true, linkRevision: revision,
    launcherAuthorization: fullGrant, shortAuthorization: shortGrant,
    command: fullGrant.command, commands: fullGrant.commands,
  })
  listFixture = [record(long, short, 'first')]
  const copies = []
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: async value => copies.push(value) } })
  const confirm = t.mock.method(window, 'confirm', () => false)
  const { page, state } = await open(normal, 'self')
  assert.equal(page.find('[data-script-long-address]').exists(), false)
  assert.doesNotMatch(page.text(), /状态查询地址/)
  for (const [kind, label, grant] of [['long', '长地址', long], ['short', '短地址', short]]) {
    const group = page.get('[data-script-command-group="' + kind + '"]')
    assert.equal(group.get('.command-group-title').text(), label)
    assert.ok(group.text().includes('重新生成' + label))
    for (const format of ['bootstrapHttp', 'bootstrapHttps', 'bootstrapCurl']) {
      const variant = group.get('[data-script-command-variant="' + kind + '-' + format + '"]')
      assert.equal(variant.get('code').text(), grant.commands[format])
      const button = variant.get('button')
      await button.trigger('click'); await settle()
      assert.equal(copies.at(-1), grant.commands[format])
    }
  }
  assert.equal(copies.length, 6)
  await page.get('[data-script-replace-launcher]').trigger('click')
  assert.equal(shortWrites.length, 0, 'cancelling keeps both existing commands')
  confirm.mock.mockImplementation(() => true)
  await page.get('[data-script-replace-launcher]').trigger('click')
  assert.deepEqual(shortWrites[0].payload, { kind: 'launcher', revision: 'first' })
  const next = issued('renewed', '127.0.0.1:8060')
  listFixture = [record(next, short, 'second')]
  shortWrites[0].resolve(okay(listFixture[0])); await settle()
  assert.equal(page.get('[data-script-command-variant="long-bootstrapHttp"] code').text(), next.command)
  assert.equal(page.get('[data-script-command-variant="short-bootstrapHttp"] code').text(), short.command)
  await page.get('[data-script-replace-short]').trigger('click'); await settle()
  const dialog = document.querySelector('.ant-modal')
  assert.ok(dialog.textContent.includes('重新生成短地址'))
  assert.doesNotMatch(dialog.textContent, /更新授权|撤销授权|mshta|TikuBootstrap/)
  await state.saveShortAuthorization(true)
  assert.equal(shortWrites.length, 1, 'replacement must not reset authorization')
  const random = [...dialog.querySelectorAll('button')].find(b => b.textContent.trim() === '随机重新生成')
  random.click()
  assert.deepEqual(shortWrites[1].payload, { kind: 'short', revision: 'second', domainFormat: '*.example.test' })
  listFixture = [record(next, issued('other', 'b.example.test'), 'third')]
  shortWrites[1].resolve(okay(listFixture[0])); await settle()
  assert.equal(state.shortAuthorizationRecord, null)
  assert.equal(page.get('[data-script-command-variant="long-bootstrapHttp"] code').text(), next.command)
  assert.equal(page.get('[data-script-command-variant="short-bootstrapCurl"] code').text(), listFixture[0].shortAuthorization.commands.bootstrapCurl)
})

test('My Scripts explains a retired v1 entry and clears commands if the post-replacement read fails', async t => {
  listFixture = [{ ...row('旧脚本', normal.id), linkRevision: 'old', agreementSigned: true, launcherAuthorization: { status: 'replacement_required' } }]
  t.mock.method(window, 'confirm', () => true)
  const { page, state } = await open(normal, 'self')
  assert.match(page.text(), /旧版长命令已停用，需重新生成新版启动命令/)
  holdReads = true
  await page.get('[data-script-replace-launcher]').trigger('click')
  shortWrites[0].resolve(okay({})); await settle()
  reads[0].resolve({ status: 503 }); await settle()
  assert.equal(state.mayCopyCommand(state.rows[0]), false)
  assert.ok(!page.text().includes(ownerCommand))
  assert.match(page.text(), /加载脚本列表失败/)
})

test('My Scripts rejects stale copies and stops all v2 formats after expiry or exhaustion', async t => {
  const warning = t.mock.method(Antd.message, 'warning', () => {})
  const address = 'https://demo.example.test/item'
  const cmdSet = makeV2Set(address)
  const grant = { status: 'active', address, command: cmdSet.bootstrapHttp, commands: cmdSet, usedCount: 0, maxUses: 1 }
  listFixture = [{ ...row('两个入口', normal.id), command: grant.command, commands: cmdSet,
    linkRevision: 'revision', agreementSigned: true, launcherAuthorization: { ...grant }, shortAuthorization: { ...grant } }]
  const copies = []
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: async value => copies.push(value) } })
  const { page, state } = await open(normal, 'self')
  const record = state.rows[0]
  const retired = page.get('[data-script-copy-long-bootstrapHttp]')
  assert.equal(page.findAll('[data-script-command-variant] code').length, 6)
  record.launcherAuthorization.expiresAt = new Date(Date.now() - 1000).toISOString()
  record.shortAuthorization.usedCount = 1
  await settle()
  assert.equal(page.findAll('[data-script-command-variant] code').length, 0)
  await retired.trigger('click')
  for (const kind of ['long', 'short']) for (const format of ['bootstrapHttp', 'bootstrapHttps', 'bootstrapCurl']) {
    await state.copyCommand(record, kind, format)
  }
  record.launcherAuthorization.expiresAt = null
  record.shortAuthorization.usedCount = 0
  record.agreementSigned = false
  await settle()
  await state.copyCommand(record, 'long', 'bootstrapHttp')
  await state.copyCommand(record, 'short', 'bootstrapCurl')
  state.openShortAuthorization(record, 'full')
  assert.equal(state.shortAuthorizationRecord, null)
  assert.equal(page.find('[data-script-replace-launcher]').exists(), false)
  assert.deepEqual(copies, [])
  assert.ok(warning.mock.callCount() >= 6)
})

test('long and short commands expose all 3 v2 bootstrap formats in the table and authorization modal', async () => {
  const longSet = makeV2Set('https://uuid.example.test')
  const shortSet = makeV2Set('https://a.example.test')
  listFixture = [
    {
      ...row('新版三格式脚本', 111),
      command: longSet.bootstrapHttp,
      commands: longSet,
      launcherAuthorization: { status: 'active', command: longSet.bootstrapHttp, commands: longSet, maxUses: 0, usedCount: 0, expiresAt: null },
      shortAuthorization: { status: 'active', address: 'https://a.example.test', command: shortSet.bootstrapHttp, commands: shortSet, maxUses: 1, usedCount: 0, expiresAt: null },
    },
  ]
  const copies = []
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: async text => { copies.push(text) } } })
  const { page, state } = await open(admin, 'admin')

  const own = page.find('tr[data-row-key="7"]').element
  assert.ok(own.querySelector('[data-script-command-variant="long-bootstrapHttp"]'))
  assert.ok(own.querySelector('[data-script-command-variant="long-bootstrapHttps"]'))
  assert.ok(own.querySelector('[data-script-command-variant="long-bootstrapCurl"]'))
  assert.ok(own.querySelector('[data-script-command-variant="short-bootstrapHttp"]'))
  assert.ok(own.querySelector('[data-script-command-variant="short-bootstrapHttps"]'))
  assert.ok(own.querySelector('[data-script-command-variant="short-bootstrapCurl"]'))
  assert.doesNotMatch(own.textContent, /mshta/)

  for (const [mode, expected] of [['full', longSet], ['short', shortSet]]) {
    state.openShortAuthorization(state.rows[0], mode)
    await settle()
    const modal = [...document.querySelectorAll('.ant-modal')].find(el => el.querySelector('.short-authorization-result'))
    assert.ok(modal, `authorization modal opens for ${mode}`)
    assert.ok(modal.querySelector('[data-script-auth-variant="bootstrapHttp"]'))
    assert.ok(modal.querySelector('[data-script-auth-variant="bootstrapHttps"]'))
    assert.ok(modal.querySelector('[data-script-auth-variant="bootstrapCurl"]'))
    copies.length = 0
    modal.querySelector('[data-script-auth-copy-bootstrapHttp]').click()
    await settle()
    modal.querySelector('[data-script-auth-copy-bootstrapHttps]').click()
    await settle()
    modal.querySelector('[data-script-auth-copy-bootstrapCurl]').click()
    await settle()
    assert.deepEqual(copies, [expected.bootstrapHttp, expected.bootstrapHttps, expected.bootstrapCurl])
    state.closeShortAuthorization()
    await settle()
  }
})

test('legacy HTA and legacy PowerShell commands are never displayed even if returned on stale rows', async () => {
  listFixture = [{
    ...row('遗留脚本', normal.id),
    command: 'powershell -c "iex(irm https://uuid.example.test)"',
    commands: null,
    htaCommand: 'mshta https://uuid.example.test/payload.hta',
    shortAuthorization: { status: 'active', address: 'https://a.example.test', command: 'powershell -c "iex(irm https://a.example.test)"', htaCommand: 'mshta https://a.example.test', expiresAt: null },
  }]
  const { page } = await open(normal, 'self')
  assert.doesNotMatch(page.text(), /mshta|iex\(irm/)
})

test('submitDestroy reports explicit non-200 and network errors, and escrow-closing rows disable destroy action', async () => {
  listFixture = [
    row('运行中脚本', 111),
    { ...escrowRow(), id: 8, enabled: false, escrowClosingAt: '2026-12-06T00:00:00Z' },
  ]
  const { page, state } = await open(admin, 'self')
  assert.equal(page.get('tr[data-row-key="7"] [data-script-destroy-row]').element.disabled, false)
  assert.equal(page.get('tr[data-row-key="8"] [data-script-destroy-row]').element.disabled, true)

  destroyClientsFixture = async () => ({ status: 500, data: { message: '自毁下发服务端异常' } })
  await state.handleDestroyClients(state.rows[0])
  await settle()
  assert.match(document.body.textContent, /自毁下发服务端异常/)

  Antd.message.destroy()
  await settle()
  destroyClientsFixture = async () => { const err = new Error('timeout'); err.code = 'UNKNOWN_OUTCOME'; throw err }
  await state.handleDestroyClients(state.rows[0])
  await settle()
  assert.match(document.body.textContent, /自毁指令下达结果未确认/)

  Antd.message.destroy()
  await settle()
  destroyClientsFixture = async () => ({ status: 200, data: { destroyed: 0, pending: 0, clearedTokens: 1, message: '当前没有在线客户端，已清理 1 个未使用的启动令牌，现在可以重新启动。' } })
  await state.handleDestroyClients(state.rows[0])
  await settle()
  assert.match(document.body.textContent, /已清理 1 个未使用的启动令牌/)

  Antd.message.destroy()
  await settle()
  destroyClientsFixture = async () => ({ status: 200, data: { destroyed: 0, pending: 1, clearedTokens: 0 } })
  await state.handleDestroyClients(state.rows[0])
  await settle()
  assert.match(document.body.textContent, /已有 1 个客户端待处理本次自毁指令/)

  Antd.message.destroy()
  await settle()
  destroyClientsFixture = async () => { throw new Error('网络中断') }
  await state.handleDestroyClients(state.rows[0])
  await settle()
  assert.match(document.body.textContent, /网络中断/)
})

test('leaving the script page with an open dirty draft never traps redirect to /admin-login', async () => {
  const { state, router } = await open(admin, 'admin')
  state.openCreate()
  state.setFormField('name', '管理员未保存脚本')
  await router.push('/admin-login')
  await settle()
  assert.equal(router.currentRoute.value.path, '/admin-login')
})

const spentScript = (ownerId = normal.id) => ({
  ...row('续用脚本', ownerId), billingMode: 'activation_code', runConsumedAt: '2026-12-28T03:00:00Z', agreementSigned: true,
})
const selectorButton = selector => {
  const button = document.querySelector(selector)
  assert.ok(button, selector)
  button.click()
}
const confirmUse = () => selectorButton('[data-script-confirm-reuse]')

test('the remaining short quota changes 1/1 to 1/4 at the same URL without extending expiry or resetting usage', async () => {
  const grant = { address: 'https://a.example.test', status: 'exhausted', usedCount: 1, maxUses: 1, expiresAt: new Date(Date.now() + 253000).toISOString() }
  listFixture = [{ ...row('短地址', normal.id), shortAuthorization: grant }]
  const { state, page } = await open(normal, 'self')
  const script = state.rows[0]
  state.openShortAuthorization(script); await settle()
  assert.match(page.text(), /入口已计 1 \/ 1 次 · 剩余 0 次/)
  const count = document.querySelector('input[id$="remainingUses"]')
  assert.equal(count.value, '0')
  assert.equal(document.querySelector('[data-script-unlimited-uses]').getAttribute('aria-checked'), 'false')
  count.value = '3'; count.dispatchEvent(new Event('input', { bubbles: true })); await settle()
  const operation = state.saveShortAuthorization(true)
  assert.deepEqual(shortWrites[0].payload, { ...newShortQuota, enabled: true, address: grant.address, remainingUses: 3, expectedUsedCount: 1, preserveSchedule: true })
  shortWrites[0].resolve(okay({ ...grant, status: 'active', maxUses: 4, linkRevision: 'v2' }))
  await operation; await settle()
  assert.equal(count.value, '3')
  assert.match(page.text(), /入口已计 1 \/ 4 次 · 剩余 3 次/)
  selectorButton('[data-script-unlimited-uses]'); await settle()
  assert.equal(count.disabled, true)
  const second = state.saveShortAuthorization(true)
  assert.deepEqual(shortWrites[1].payload, { ...shortWrites[0].payload, remainingUses: 0, unlimited: true, revision: 'v2' })
  shortWrites[1].resolve(okay({ ...grant, status: 'active', maxUses: 0, linkRevision: 'v3' }))
  await second; await settle()
  assert.match(page.text(), /入口已计 1 次 · 不限次数/)
  selectorButton('[data-script-unlimited-uses]'); await settle()
  state.setShortAuthorizationField('remainingUses', 0)
  const third = state.saveShortAuthorization(true)
  assert.deepEqual(shortWrites[2].payload, { ...shortWrites[0].payload, remainingUses: 0, unlimited: false, revision: 'v3' })
  shortWrites[2].resolve(okay({ ...grant, linkRevision: 'v4' }))
  await third; await settle()
  assert.equal(count.value, '0')
})

test('expired short commands require an explicit time change and preserve drafts on a stale count', async () => {
  const grant = { address: 'https://a.example.test', status: 'expired', usedCount: 1, maxUses: 3, expiresAt: new Date(Date.now() - 60000).toISOString() }
  listFixture = [{ ...row('过期短地址', normal.id), shortAuthorization: grant }]
  const { state } = await open(normal, 'self')
  state.openShortAuthorization(state.rows[0]); await settle()
  assert.equal(document.querySelector('input[id$="remainingUses"]').value, '2')
  state.setShortAuthorizationField('remainingUses', 3)
  await state.saveShortAuthorization(true)
  assert.equal(shortWrites.length, 0)
  assert.match(state.authorizationError, /重新设置有效期/)
  state.setShortAuthorizationField('durationMinutes', 15)
  const request = state.saveShortAuthorization(true)
  assert.deepEqual(shortWrites[0].payload, { ...newShortQuota, enabled: true, address: grant.address, remainingUses: 3, expectedUsedCount: 1, durationMinutes: 15, startsAt: null })
  shortWrites[0].resolve({ status: 409, data: { message: '短命令授权或已用次数已变化，请刷新后重试' } })
  await request; await settle()
  assert.match(state.authorizationError, /刷新/)
  assert.equal(state.shortAuthorizationForm.remainingUses, 3)
  assert.equal(state.shortAuthorizationForm.durationMinutes, 15)
  assert.equal(state.rows[0].shortAuthorization.maxUses, 3)
})

test('new finite short grant requires at least one use, old servers cannot silently grant unlimited uses or a renewal', async () => {
  const { state } = await open(admin, 'self')
  state.openShortAuthorization(state.rows[0])
  state.setShortAuthorizationField('slot', 'a')
  state.setShortAuthorizationField('remainingUses', 0)
  await state.saveShortAuthorization(true)
  assert.match(state.authorizationError, /至少设置 1 次/)
  delete state.rows[0].shortRemainingSupported
  state.setShortAuthorizationField('remainingUses', 3)
  await state.saveShortAuthorization(true)
  assert.equal(shortWrites.length, 0)
  assert.match(state.authorizationError, /更新服务端/)
  state.closeShortAuthorization()
  Object.assign(state.rows[0], spentScript(admin.id), { shortRemainingSupported: undefined })
  state.openEdit(state.rows[0]); await settle()
  assert.match(document.querySelector('.script-editor-modal').textContent, /更新服务端/)
  assert.equal(document.querySelector('[data-script-renewal]'), null)
})

test('renewal is explicit, accepts a fresh code and retries the same confirmed request without exposing the code', async t => {
  listFixture = [spentScript()]
  const saves = []
  t.mock.method(api.exports, 'updateScript', (payload, key, all) => new Promise(resolve => saves.push({ payload, key, all, resolve })))
  const { state } = await open(normal, 'self')
  state.openEdit(state.rows[0]); await settle()
  assert.equal(document.querySelector('[data-script-confirm-reuse]'), null)
  selectorButton('[data-script-renewal="activation_code"]'); await settle()
  assert.match(document.querySelector('.script-editor-modal').textContent, /持有原命令的人.*新激活码/)
  assert.equal(document.querySelector('button[id$=skipBinding]'), null)
  const code = 'TKA-' + 'c'.repeat(32)
  state.setActivationCode(code)
  await state.redeemActivationCode(); await settle()
  assert.deepEqual(redemptions, [{ code }])
  assert.equal(state.form.entitlementId, 555)
  await state.handleSubmit()
  assert.equal(saves.length, 0)
  confirmUse(); await settle()
  const first = state.handleSubmit()
  await state.handleSubmit()
  assert.equal(saves.length, 1)
  assert.equal(saves[0].all, false)
  assert.match(saves[0].key, /^script-renew-[a-f0-9]{32}$/)
  assert.deepEqual(saves[0].payload.renewal, { billingMode: 'activation_code', entitlementId: 555, confirmReuse: true, revision: 'v1' })
  assert.equal(JSON.stringify(saves[0].payload).includes(code), false)
  assert.equal(Object.hasOwn(saves[0].payload, 'skipBindingCheck'), false)
  saves[0].resolve({ status: 409, data: { code: 'SCRIPT_RENEWAL_BUSY', message: 'SECRET' } })
  await first; await settle()
  assert.match(state.saveError, /退出客户端/)
  assert.doesNotMatch(document.body.textContent, /SECRET/)
  assert.equal(state.form.entitlementId, 555)
  const retry = state.handleSubmit()
  assert.equal(saves[1].key, saves[0].key)
  saves[1].resolve(okay({ id: 7, billingMode: 'activation_code', linkRevision: 'v2' }))
  await retry; await settle()
  assert.equal(state.modalOpen, false)
  assert.equal(state.form.entitlementId, undefined)
  assert.equal(state.form.confirmReuse, false)
})

test('escrow conversion confirms the current quote and preserves the draft on policy or balance failures', async t => {
  listFixture = [spentScript(admin.id)]
  const saves = []
  t.mock.method(api.exports, 'updateScript', (payload, key, all) => new Promise(resolve => saves.push({ payload, key, all, resolve })))
  const { state } = await open(admin, 'admin')
  state.openEdit(state.rows[0]); await settle()
  selectorButton('[data-script-renewal="escrow"]'); await settle()
  assert.match(document.querySelector('.script-editor-modal').textContent, /消耗我的冻结金/)
  state.setFormField('name', '换冻结金')
  state.setFormField('autoTopUp', true)
  confirmUse(); await settle()
  const first = state.handleSubmit()
  assert.equal(saves[0].all, true)
  assert.equal(saves[0].payload.autoTopUp, true)
  assert.deepEqual(saves[0].payload.renewal, { billingMode: 'escrow', confirmReuse: true, revision: 'v1', targetMicros: 80000000, minimumMicros: 60000000, multiplierMicros: 1000000 })
  t.mock.method(api.exports, 'getScriptEscrowPolicy', async () => okay({ targetMicros: 90000000, minimumMicros: 60000000, multiplierMicros: 1000000 }))
  saves[0].resolve({ status: 409, data: { code: 'SCRIPT_RENEWAL_POLICY_CHANGED' } })
  await first; await settle()
  assert.equal(state.form.name, '换冻结金')
  assert.equal(state.form.confirmReuse, false)
  assert.equal(state.escrowPolicy.targetMicros, 90000000)
  await state.handleSubmit()
  assert.equal(saves.length, 1)
  confirmUse(); await settle()
  const second = state.handleSubmit()
  assert.notEqual(saves[1].key, saves[0].key)
  assert.equal(saves[1].payload.renewal.targetMicros, 90000000)
  saves[1].resolve({ status: 402, data: { code: 'SCRIPT_ESCROW_INSUFFICIENT' } })
  await second; await settle()
  assert.match(state.saveError, /余额不足/)
  assert.equal(state.form.autoTopUp, true)
  const third = state.handleSubmit()
  saves[2].resolve(okay({ id: 7, billingMode: 'escrow', linkRevision: 'v2' }))
  await third; await settle()
  assert.equal(state.modalOpen, false)
})

test('admin acting on a different owner cannot renew, ordinary edits and cancelled renewals do not spend', async () => {
  listFixture = [spentScript(normal.id), { ...spentScript(admin.id), id: 8 }]
  const { state } = await open(admin, 'admin')
  state.openEdit(state.rows[0]); await settle()
  assert.equal(document.querySelector('[data-script-renewal]'), null)
  state.setFormField('billingMode', 'escrow')
  assert.equal(state.form.billingMode, 'activation_code')
  await state.handleSubmit(); await settle()
  state.openEdit(state.rows[1]); await settle()
  state.setFormField('billingMode', 'escrow')
  state.cancelRenewal()
  await state.handleSubmit(); await settle()
  assert.equal(updates.length, 2)
  for (const data of updates) {
    for (const key of ['renewal', 'entitlementId', 'billingMode', 'skipBindingCheck', 'autoTopUp']) assert.equal(Object.hasOwn(data, key), false)
  }
})

test('renewal can use purchase history or wallet and clears old credential state on identity change', async () => {
  listFixture = [spentScript(admin.id)]
  const { state } = await open(admin, 'self')
  state.openEdit(state.rows[0]); await settle()
  selectorButton('[data-script-renewal="activation_code"]'); await settle()
  assert.ok(document.querySelector('[id$=skipBinding]'))
  const pending = state.buyActivationCode()
  const code = 'sac_' + 'a'.repeat(64)
  purchases[0].resolve(okay({ code, price: 12.345678 }))
  await pending; await settle()
  assert.equal(state.activationCode, code)
  state.clearActivationSelection()
  const selected = 'sac_' + 'b'.repeat(64)
  state.usePurchasedCode(selected)
  await state.redeemActivationCode(); await settle()
  assert.deepEqual(redemptions, [{ code: selected }])
  confirmUse(); await settle()
  user.setStoredCurrentUser(normal); await settle()
  assert.equal(state.modalOpen, false)
  assert.equal(state.activationCode, '')
  assert.equal(state.form.entitlementId, undefined)
  assert.equal(state.form.renewing, false)
  assert.equal(state.form.confirmReuse, false)
  assert.equal(document.querySelector('[data-script-confirm-reuse]'), null)
})

test('regenerating a short address with zero remaining uses warns clearly, offers shortcut to add uses, and confirms before replacing', async t => {
  const warnings = []
  const errors = []
  t.mock.method(Antd.message, 'warning', text => warnings.push(text))
  t.mock.method(Antd.message, 'error', text => errors.push(text))
  const confirm = t.mock.method(window, 'confirm', () => false)
  const exhausted = {
    address: 'https://a.example.test',
    status: 'exhausted',
    usedCount: 1,
    maxUses: 1,
    expiresAt: new Date(Date.now() + 600000).toISOString(),
  }
  listFixture = [{ ...row('零次数短地址', normal.id), linkRevision: 'r1', agreementSigned: true, shortAuthorization: exhausted }]
  const { page, state } = await open(normal, 'self')

  await page.get('[data-script-replace-short]').trigger('click'); await settle()
  const alert = document.querySelector('[data-script-replace-no-uses-alert]')
  assert.ok(alert, 'zero-use warning alert must be displayed in regenerate modal')
  assert.match(alert.textContent, /没有剩余使用次数（剩余 0 次）/)
  assert.match(alert.textContent, /不会增加使用次数/)

  // 1-click shortcut switches to short authorization settings to add remaining uses.
  selectorButton('[data-script-switch-short-authorization]'); await settle()
  assert.equal(document.querySelector('[data-script-replace-no-uses-alert]'), null)
  assert.equal(document.querySelector('input[id$="remainingUses"]').value, '0')
  state.closeShortAuthorization(); await settle()

  // Reopen regenerate modal: cancelling confirm prevents sending any request.
  await page.get('[data-script-replace-short]').trigger('click'); await settle()
  state.setShortAuthorizationField('slot', 'aa'); await settle()
  const manualButton = () => [...document.querySelectorAll('.ant-modal button')].find(b => b.textContent.trim() === '更换为填写的地址')
  manualButton().click(); await settle()
  assert.equal(confirm.mock.callCount(), 1)
  assert.match(confirm.mock.calls[0].arguments[0], /没有剩余使用次数/)
  assert.equal(shortWrites.length, 0)

  // Confirming proceeds; server error surfaces exact response.data.message inline and via toast.
  confirm.mock.mockImplementation(() => true)
  manualButton().click(); await settle()
  assert.equal(shortWrites.length, 1)
  assert.deepEqual(shortWrites[0].payload, { kind: 'short', revision: 'r1', domainFormat: '*.example.test', address: 'https://aa.example.test' })
  shortWrites[0].resolve({ status: 409, data: { message: '此短命令入口已被使用，请更换子域或路径' } }); await settle()
  assert.match(state.authorizationError, /此短命令入口已被使用/)
  assert.match(errors.at(-1), /此短命令入口已被使用/)

  // Succeeding with 0 remaining uses warns instead of claiming the command is ready to copy.
  manualButton().click(); await settle()
  assert.equal(shortWrites.length, 2)
  listFixture = [{ ...row('零次数短地址', normal.id), linkRevision: 'r2', agreementSigned: true, shortAuthorization: { ...exhausted, address: 'https://aa.example.test' } }]
  shortWrites[1].resolve(okay(listFixture[0])); await settle()
  assert.equal(state.shortAuthorizationRecord, null)
  assert.match(warnings.at(-1), /剩余使用次数为 0/)
})

test('replacement_required short address with zero remaining uses warns without exposing settings shortcut, while unlimited does not warn', async t => {
  const confirm = t.mock.method(window, 'confirm', () => false)
  listFixture = [
    { ...row('暂停零次', normal.id), id: 11, linkRevision: 'p1', agreementSigned: true, shortAuthorization: { status: 'replacement_required', address: '', usedCount: 2, maxUses: 2 } },
    { ...row('不限次数', normal.id), id: 12, linkRevision: 'u1', agreementSigned: true, shortAuthorization: { status: 'active', address: 'https://u.example.test', usedCount: 5, maxUses: 0 } },
  ]
  const { state } = await open(normal, 'self')

  state.openShortAuthorization(state.rows[0]); await settle()
  assert.ok(document.querySelector('[data-script-replace-no-uses-alert]'))
  assert.equal(document.querySelector('[data-script-switch-short-authorization]'), null)
  const random = () => [...document.querySelectorAll('.ant-modal button')].find(b => b.textContent.trim() === '随机重新生成')
  random().click(); await settle()
  assert.equal(confirm.mock.callCount(), 1)
  assert.equal(shortWrites.length, 0)
  state.closeShortAuthorization(); await settle()

  state.openShortAuthorization(state.rows[1], 'short', true); await settle()
  assert.equal(document.querySelector('[data-script-replace-no-uses-alert]'), null)
  random().click(); await settle()
  assert.equal(confirm.mock.callCount(), 1, 'unlimited grant must not show zero-use confirm')
  assert.equal(shortWrites.length, 1)
  shortWrites[0].resolve(okay({})); await settle()
})

test('backend JSON string parameters preserve debugMode boolean and manualAnswerCount integer across list, edit and save', async () => {
  listFixture = [{
    ...row('后端真实 JSON 参数脚本', normal.id),
    parameters: JSON.stringify({
      'script.ui.debugMode': true,
      'common.settings.windows-answer-mode': 'manual',
      'common.settings.windows-answer-key': 'F7',
      'common.settings.windows-manual-answer-count': 5,
      'cx.new.study.deepThinking': false,
      '--answer-count': 5,
    }),
  }]
  const { state, page } = await open(admin, 'admin')
  assert.ok(document.querySelector('[data-script-debug-badge]'), 'debug mode badge must show for backend JSON string parameters')

  state.openEdit(state.rows[0])
  await settle()
  assert.strictEqual(state.form.debugMode, true)
  assert.strictEqual(state.form.manualAnswerCount, 5)
  assert.strictEqual(state.form.deepThinking, false)
  assert.equal(document.querySelector('[data-script-manual-answer-count] input').value, '5')

  // Editing another interaction setting keeps debugMode=true and numeric manualAnswerCount=5.
  document.querySelector('[data-script-panel-mode] [value="never"]').click()
  await settle()
  scriptEditor(page).vm.$emit('ok')
  await settle()
  assert.equal(updates.length, 1)
  assert.strictEqual(updates[0].parameters['script.ui.debugMode'], true)
  assert.strictEqual(updates[0].parameters['common.settings.windows-manual-answer-count'], 5)
  assert.strictEqual(updates[0].parameters['--answer-count'], 5)

  // Toggling only debugMode off preserves numeric manualAnswerCount=5 (never stringified '5').
  state.openEdit(state.rows[0])
  await settle()
  state.setDebugMode(false)
  await settle()
  scriptEditor(page).vm.$emit('ok')
  await settle()
  assert.equal(updates.length, 2)
  assert.equal(Object.hasOwn(updates[1].parameters, 'script.ui.debugMode'), false)
  assert.strictEqual(updates[1].parameters['common.settings.windows-manual-answer-count'], 5)
})

test('revoked (disabled) short authorization clears retired address, warns user, blocks reusing retired address, and accepts a new address', async () => {
  const retired = {
    address: 'https://a.example.test',
    status: 'disabled',
    usedCount: 2,
    maxUses: 3,
    expiresAt: new Date(Date.now() + 600000).toISOString(),
  }
  listFixture = [{ ...row('已撤销短命令', normal.id), shortAuthorization: retired }]
  const { state } = await open(normal, 'self')
  state.openShortAuthorization(state.rows[0], 'short')
  await settle()

  assert.equal(state.shortAuthorizationForm.slot, '', 'must not backfill retired address slot')
  assert.equal(state.authorizationAddress, '')
  assert.equal(state.preserveShortSchedule, false)
  const alert = document.querySelector('[data-script-short-retired-alert]')
  assert.ok(alert)
  assert.match(alert.textContent, /原短地址已撤销退役，重新启用需生成或填写新短地址/)
  const submitButton = [...document.querySelectorAll('.ant-modal button')].find(b => /生成短命令|更新授权/.test(b.textContent))
  assert.equal(submitButton.textContent.replace(/\s/g, ''), '生成短命令')

  // Manually typing back the retired address must be blocked locally without issuing a 409 request.
  state.setShortAuthorizationField('slot', 'a')
  await settle()
  assert.equal(state.preserveShortSchedule, false)
  await state.saveShortAuthorization(true)
  await settle()
  assert.equal(shortWrites.length, 0)
  assert.match(state.authorizationError, /原短地址已撤销退役/)

  // Typing a new address succeeds with preserveSchedule: false and expectedUsedCount: 2.
  state.setShortAuthorizationField('slot', 'fresh-short')
  await settle()
  const operation = state.saveShortAuthorization(true)
  assert.equal(shortWrites.length, 1)
  assert.deepEqual(shortWrites[0].payload, {
    enabled: true,
    address: 'https://fresh-short.example.test',
    durationMinutes: 5,
    startsAt: null,
    revision: 'v1',
    expectedUsedCount: 2,
    unlimited: false,
    remainingUses: 1,
    preserveSchedule: false,
  })
  shortWrites[0].resolve(okay({ status: 'active', address: 'https://fresh-short.example.test', expiresAt: new Date(Date.now() + 300000).toISOString(), linkRevision: 'v2' }))
  await operation
})

test('legacy permanent grants with forever policy disabled never silently overwrite to 5 minutes', async () => {
  allowFullNeverExpire = false
  allowShortNeverExpire = false
  const permanentFull = { status: 'active', address: 'https://fixture.example.test/a', command: ownerCommand, commands: makeV2Set('https://fixture.example.test/a'), maxUses: 5, usedCount: 1, expiresAt: null }
  const permanentShort = { status: 'active', address: 'https://a.example.test', command: makeV2Cmd('https://a.example.test'), commands: makeV2Set('https://a.example.test'), maxUses: 3, usedCount: 1, expiresAt: null }
  listFixture = [{ ...row('存量永久脚本', normal.id), launcherAuthorization: permanentFull, shortAuthorization: permanentShort }]
  const { state } = await open(normal, 'self')

  // 1) Long command: reflects legacy permanent state, blocks saving without explicit finite/windows selection.
  state.openShortAuthorization(state.rows[0], 'full')
  await settle()
  assert.equal(state.shortAuthorizationForm.durationMode, 'permanent')
  assert.equal(state.shortAuthorizationForm.durationMinutes, null)
  assert.ok(document.querySelector('[data-script-legacy-permanent-alert]'))
  state.setShortAuthorizationField('maxUses', 10)
  await state.saveShortAuthorization(true)
  assert.equal(shortWrites.length, 0, 'must not silently overwrite permanent long grant to 5 minutes')
  assert.match(state.authorizationError, /历史永久有效/)

  // Switching to limited keeps durationMinutes empty until explicitly chosen.
  state.setShortAuthorizationField('durationMode', 'limited')
  await settle()
  assert.equal(state.shortAuthorizationForm.durationMinutes, null)
  await state.saveShortAuthorization(true)
  assert.equal(shortWrites.length, 0, 'must require explicit duration after switching to limited')

  // Explicitly picking 60 minutes succeeds.
  state.setShortAuthorizationField('durationMinutes', 60)
  const fullSave = state.saveShortAuthorization(true)
  assert.equal(shortWrites.length, 1)
  assert.deepEqual(shortWrites[0].payload, { enabled: true, maxUses: 10, durationMinutes: 60, startsAt: null })
  shortWrites[0].resolve(okay({ ...permanentFull, maxUses: 10, expiresAt: new Date(Date.now() + 3600000).toISOString() }))
  await fullSave
  state.closeShortAuthorization(); await settle()

  // 2) Short command: editing only remainingUses preserves legacy permanent schedule; changing address requires explicit expiry.
  state.openShortAuthorization(state.rows[0], 'short')
  await settle()
  assert.equal(state.shortAuthorizationForm.durationMode, 'permanent')
  assert.equal(state.shortAuthorizationForm.durationMinutes, null)
  assert.equal(state.preserveShortSchedule, true)
  assert.ok(document.querySelector('[data-script-legacy-permanent-alert]'))
  state.setShortAuthorizationField('remainingUses', 5)
  const shortQuotaSave = state.saveShortAuthorization(true)
  assert.equal(shortWrites.length, 2)
  assert.deepEqual(shortWrites[1].payload, {
    enabled: true,
    address: 'https://a.example.test',
    revision: 'v1',
    expectedUsedCount: 1,
    unlimited: false,
    remainingUses: 5,
    preserveSchedule: true,
  })
  shortWrites[1].resolve(okay({ ...permanentShort, maxUses: 6, linkRevision: 'v2' }))
  await shortQuotaSave; await settle()

  // Changing address drops preserveSchedule and blocks until explicit finite/windows expiry is chosen.
  state.setShortAuthorizationField('slot', 'b')
  await settle()
  assert.equal(state.preserveShortSchedule, false)
  await state.saveShortAuthorization(true)
  assert.equal(shortWrites.length, 2)
  assert.match(state.authorizationError, /历史永久有效/)
})
