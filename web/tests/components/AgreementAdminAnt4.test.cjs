const { test, afterEach } = require('node:test')
const assert = require('node:assert/strict')
require('../helpers/vue-dom.cjs')
const { mount, flushPromises, DOMWrapper, config } = require('@vue/test-utils')
const { h, nextTick, reactive } = require('vue')
const { RouterView, routeLocationKey } = require('vue-router')
const { message } = require('ant-design-vue')
const axios = require('axios')
const { registerConsoleUI } = require('../../src/registerUI.js')
const user = require('../../src/utils/currentUser.js')

const route = '/agreement-admin'
const base = '/api/admin/agreements'
const diagnostics = base + '/diagnostic-consents'
const admin = { id: 18, role: 'admin', status: 'enabled' }
const member = { id: 27, role: 'user', status: 'enabled' }
const doc = { id: 11, revision: 4, version: 'demo-2', summary: '合成摘要', body: '<strong data-fixture="markup">合成正文</strong>\n第二行' }
const release = { id: 281, draftId: 9, revision: 2, version: 'demo-1', summary: '合成历史摘要', body: '合成历史正文', publishedAt: '2026-11-18T21:20:01Z' }
const listing = row => ({ ...row, body: '' })
const preview = (draft, scope = 'extension') => ({ draft, type: 'user_agreement', audience: 'all_devices', scope })
const ok = data => ({ status: 200, data })
const err = (status, code) => ({ status, data: { code } })
const forbidden = { status: 403, data: { message: '无权限执行该操作' } }
const info = '/api/user/info'
const consent = { deviceId: 'fixture-private-device', userId: 38, username: 'audit-user', version: 'demo-1', clientKind: 'exam_client',
  accepted: true, acceptedAt: '2026-11-27T02:03:04Z', ip: '192.0.2.42' }
const examRecord = (scriptId, fields = {}) => ({ scriptId, userId: consent.userId, username: consent.username, version: consent.version,
  acceptedAt: consent.acceptedAt, state: 'available', longEntry: { state: 'active', remainingUses: 2 }, ...fields })
const deferred = () => { let resolve; const promise = new Promise(r => { resolve = r }); return { promise, resolve } }
const mounted = []
let calls = [], respond = null
axios.defaults.adapter = async config => {
  const c = { path: config.url, method: config.method, params: config.params, data: config.data ? JSON.parse(config.data) : null }
  const r = c.path === '/api/user/review-rebate/availability' ? ok({ enabled: false }) :
    c.path === '/api/user/session' ? ok({ status: 'enabled' }) : await (async () => {
    calls.push(c)
    const response = await respond?.(c)
    if (response) return response
    if (c.method !== 'get') throw new Error('unhandled mutation')
    if (c.path === base + '/drafts') return ok([listing(doc)])
    if (c.path === base + '/drafts/11') return ok(preview(doc, c.params.scope))
    if (c.path === base + '/releases') return ok([listing(release)])
    if (c.path === base + '/releases/281') return ok(release)
    if (c.path === base + '/records') return ok(c.params.scriptState ? { items: [] } : [])
    throw new Error('unhandled route')
  })()
  return { ...r, headers: {}, config, request: { memoryOnly: true } }
}
// Install the production registrations rather than the helper's default
// shared-widget registration. The HTTP adapter must precede request creation.
for (const name of ['ConsolePageHeading', 'ConsolePanel', 'ConsoleSummaryGrid', 'ConsoleTableShell']) {
  delete config.global.components[name]
}
const router = require('../../src/router/router.js').default
const Sider = require('../../src/components/SiderMenu/index.vue')
const settle = async () => { await nextTick(); await flushPromises(); await nextTick() }
const action = (w, name) => w.get('[data-action="' + name + '"]')
const modal = () => {
  const dialog = document.querySelector('[role="dialog"]')
  assert.ok(dialog, 'the real Ant Design dialog was mounted')
  return new DOMWrapper(dialog)
}
async function open(actor = admin, location) {
  user.setStoredCurrentUser(actor)
  const entry = router.resolve(route).matched.at(-1)?.components?.default
  assert.ok(entry, 'the real router should expose the agreement administration component')
  const component = typeof entry === 'function' ? await entry() : entry
  const Page = component.default || component
  const provide = location ? { [routeLocationKey]: location } : {}
  const w = mount(Page, { attachTo: document.body, global: { plugins: [{ install: registerConsoleUI }], provide } })
  mounted.push(w); await settle(); return w
}
const mutateCalls = () => calls.filter(({ method }) => method !== 'get')
const click = async (w, name) => { await action(w, name).trigger('click'); await settle() }
const selectScope = async (w, scope) => { await w.get('[data-agreement-scope="' + scope + '"]').trigger('click'); await settle() }
const fill = (w, id, value) => w.get('#agreement-' + id).setValue(value)
async function submit(w, name) { await w.get('form[aria-label="' + name + '"]').trigger('submit'); await settle() }
afterEach(async () => {
  for (const w of mounted.splice(0)) w.unmount()
  user.clearStoredCurrentUser(); message.destroy(); document.body.replaceChildren()
  calls = []; respond = null
  await settle()
})

test('changing agreement category keeps the focused button but retires the old category controls', async () => {
  const w = await open()
  const current = w.get('[data-agreement-scope="native_browser"]').element
  const oldCreate = action(w, 'create').element
  current.focus()
  current.click()
  await settle()
  assert.equal(document.activeElement, current)
  assert.equal(current.getAttribute('aria-pressed'), 'true')
  assert.equal(w.get('[data-agreement-scope="extension"]').attributes('aria-pressed'), 'false')
  assert.equal(oldCreate.isConnected, false)
  assert.equal(w.find('[aria-label="公开联系方式"]').exists(), false)
  assert.equal(calls.some(call => call.path === base + '/contacts'), false)
  assert.deepEqual(mutateCalls(), [])
})

test('the contact editor can be collapsed without submitting or losing a private draft', async () => {
  respond = c => c.path === base + '/contacts' && ok({ channels: [] })
  const w = await open()
  const button = action(w, 'edit-contacts')
  assert.equal(button.attributes('aria-expanded'), 'false')
  await click(w, 'edit-contacts')
  assert.equal(button.attributes('aria-expanded'), 'true')
  assert.ok(document.getElementById(button.attributes('aria-controls')).contains(w.get('#agreement-contact-email').element))
  await w.get('#agreement-contact-email').setValue('unsaved@example.invalid')
  await click(w, 'edit-contacts')
  assert.equal(w.find('#agreement-contact-email').exists(), false)
  await click(w, 'edit-contacts')
  assert.equal(w.get('#agreement-contact-email').element.value, 'unsaved@example.invalid')
  assert.equal(calls.filter(call => call.path === base + '/contacts').length, 1)
  assert.deepEqual(mutateCalls(), [])
})

test('a contact deep link opens exactly one panel and switching tabs preserves the draft', async () => {
  respond = c => c.path === base + '/contacts' && ok({ channels: [] })
  const location = reactive({ query: { tab: 'contacts' } })
  const w = await open(admin, location)
  const visible = () => w.findAll('.agreement-panels > [role="tabpanel"]').filter(panel => panel.isVisible())
  assert.equal(visible().length, 1)
  await w.get('#agreement-contact-email').setValue('draft@example.invalid')
  await w.get('[data-console-tab="records"]').trigger('click')
  await settle()
  assert.equal(visible().length, 1)
  assert.ok(visible()[0].find('.record-filter').exists())
  assert.equal(action(w, 'edit-contacts').attributes('aria-expanded'), 'false')
  location.query.tab = 'versions'
  await settle()
  location.query.tab = 'contacts'
  await settle()
  assert.equal(visible().length, 1)
  assert.equal(visible()[0].get('#agreement-contact-email').element.value, 'draft@example.invalid')
  assert.equal(calls.filter(call => call.path === base + '/contacts').length, 1)
  assert.deepEqual(mutateCalls(), [])
})

test('only four scopes can be read or edited, switching retires stale reads and keeps shared contacts', async () => {
  const stale = deferred()
  respond = c => {
    if (c.path === base + '/contacts') return ok({ channels: [{ kind: 'email', value: 'shared@example.invalid' }] })
    if (c.path === base + '/records' && c.params.scope === 'extension' && c.params.version) return stale.promise
    if (c.path === base + '/records' && c.params.scope === 'native_browser') return ok([{ ...consent,
      clientKind: 'native_browser', deviceId: 'owned-native', version: 'v1.0' }])
    return null
  }
  const w = await open()
  assert.equal(w.get('[data-agreement-scope="extension"]').attributes('aria-pressed'), 'true')
  assert.deepEqual(calls.map(c => c.params.scope), ['extension', 'extension', 'extension'])
  await click(w, 'edit-contacts')
  assert.equal(calls.at(-1).params, undefined)
  await click(w, 'set-compare-base')
  await w.get('[aria-label="选择草稿 demo-2"]').setValue(true)
  await fill(w, 'filter-version', 'v1.0')
  await fill(w, 'filter-user', '38')
  await submit(w, '同意记录筛选')
  const oldAction = action(w, 'create').element
  await selectScope(w, 'native_browser')
  assert.equal(w.get('#agreement-filter-version').element.value, '')
  assert.equal(w.get('#agreement-filter-user').element.value, '')
  assert.equal(w.get('#agreement-contact-email').element.value, 'shared@example.invalid')
  assert.equal(w.find('[aria-label="已选比较基准"]').exists(), false)
  assert.equal(w.get('[aria-label="选择草稿 demo-2"]').element.checked, false)
  assert.deepEqual(calls.at(-1).params, { scope: 'native_browser', limit: 26, offset: 0 })
  stale.resolve(ok([{ ...consent, deviceId: 'retired-extension' }]))
  oldAction.click()
  await settle()
  assert.equal(document.querySelector('[role="dialog"]'), null)
  assert.match(w.text(), /owned-native.*EXE 多浏览器模式/)
  assert.doesNotMatch(w.text(), /retired-extension/)
  assert.deepEqual(w.findAll('[data-agreement-scope]').map(button => button.attributes('data-agreement-scope')),
    ['webui', 'extension', 'native_browser', 'exam_client'])
  assert.doesNotMatch(w.text(), /历史通用协议/)
  const { listAgreementRecords, listAgreementReleases, saveAgreementDraft } = require('../../src/api/AgreementAdminApi.js')
  const before = calls.length
  for (const request of [listAgreementRecords, listAgreementReleases, saveAgreementDraft]) {
    assert.throws(() => request('legacy'), /不支持此操作/)
  }
  assert.equal(calls.length, before)
  await click(w, 'view-release')
  assert.equal(calls.at(-1).params.scope, 'native_browser')
  assert.match(modal().text(), /EXE 多浏览器模式.*合成历史正文/)
  assert.deepEqual(mutateCalls(), [])
})

test('all four scopes independently read, save and publish v1.0 built-ins with only WebUI prompting a web recheck', async t => {
  const { onWebAgreementRequired } = require('../../src/utils/webAgreementRecheck.mjs')
  let checks = 0
  t.after(onWebAgreementRequired(() => { ++checks; return false }))
  respond = c => {
    const scope = c.params.scope
    const scoped = { ...doc, version: 'v1.0', scope, body: '正文 ' + scope }
    if (c.path === base + '/templates/diagnostics-v1') return ok(scoped)
    if (c.path === base + '/drafts' && c.method === 'post') return ok({ ...scoped, revision: 1 })
    if (c.path === base + '/drafts/11') return ok(preview(scoped, scope))
    if (c.path === base + '/drafts/11/publish') return ok({ ...scoped, draftId: doc.id, id: 380, publishedAt: release.publishedAt })
    return null
  }
  const w = await open()
  for (const scope of ['extension', 'native_browser', 'exam_client', 'webui']) {
    if (scope !== 'extension') await selectScope(w, scope)
    await click(w, 'diagnostics-template')
    assert.equal(modal().get('#agreement-version').element.value, 'v1.0')
    assert.equal(modal().get('#agreement-body').element.value, '正文 ' + scope)
    await submit(modal(), '协议草稿编辑')
    await click(w, 'publish')
    assert.match(modal().text(), new RegExp('正文 ' + scope))
    await modal().get('#agreement-reviewed').setValue(true)
    await click(modal(), 'confirm-publish')
    assert.deepEqual(mutateCalls().slice(-2).map(c => c.params), [{ scope }, { scope }])
    assert.equal(checks, scope === 'webui' ? 1 : 0)
  }
})

test('a mismatched scope cannot be reviewed and new script instructions fetch the exam notice explicitly', async () => {
  respond = c => c.path === base + '/drafts/11' ? ok(preview(doc, 'webui')) :
    c.path === '/api/user/agreement' ? ok({ userId: admin.id, agreement: null }) : null
  const w = await open()
  await click(w, 'publish')
  assert.match(modal().text(), /读取失败/)
  assert.equal(modal().find('#agreement-reviewed').exists(), false)
  const { getScriptCreationAgreement } = require('../../src/api/TikuComponentApi.js')
  await getScriptCreationAgreement()
  assert.deepEqual(calls.at(-1), { path: '/api/user/agreement', method: 'get', params: { scope: 'exam_client' }, data: null })
  assert.deepEqual(mutateCalls(), [])
})

test('exam records keep separate instructions for the same account without fabricating device IDs', async () => {
  respond = c => c.path === base + '/records' && c.params.scope === 'exam_client' && ok({ items: [72, 71].map(id => examRecord(id)) })
  const w = await open()
  await selectScope(w, 'exam_client')
  const table = w.get('[aria-label="协议同意记录列表"]')
  assert.equal(table.get('th').text(), '脚本 ID')
  assert.deepEqual(table.findAll('tbody tr').map(row => row.get('td').text()), ['72', '71'])
  assert.match(table.text(), /EXE 考试模式/)
  assert.match(table.text(), /已同意.*可用.*剩余 2 次/)
  assert.equal(w.find('#agreement-filter-device').exists(), false)
  assert.equal(w.find('#agreement-filter-ip').exists(), false)
  assert.match(w.text(), /新建脚本指令并重新签收/)
})

test('exam records page by cursor and distinguish spent, paused, expired and actually deleted scripts', async () => {
  const deletedAt = '2026-11-28T02:03:04Z'
  const recordsPath = base + '/records'
  const examCalls = () => calls.filter(c => c.path === recordsPath && c.params.scope === 'exam_client').map(c => c.params)
  respond = c => {
    if (c.path !== recordsPath || c.params.scope !== 'exam_client') return null
    if (c.params.scriptState === 'available') return ok(c.params.cursor
      ? { items: [examRecord(60)] }
      : { items: [examRecord(72)], nextCursor: '19.61' })
    const deleted = examRecord(32, { state: 'unavailable', reason: 'deleted', deletedAt, longEntry: undefined })
    if (c.params.scriptReason === 'deleted') return ok({ items: [deleted] })
    return ok({ items: [
      examRecord(44, { state: 'unavailable', reason: 'entries_unavailable', longEntry: { state: 'exhausted', remainingUses: 0 },
        shortEntry: { state: 'paused', unlimited: true } }),
      examRecord(43, { state: 'unavailable', reason: 'entries_unavailable', longEntry: { state: 'expired', remainingUses: 5 } }),
      examRecord(42, { state: 'unavailable', reason: 'activation_consumed', longEntry: undefined }), deleted,
    ] })
  }
  const w = await open()
  const rows = () => w.get('[aria-label="协议同意记录列表"]').findAll('tbody tr')
  const available = { scope: 'exam_client', limit: 25, scriptState: 'available' }
  await selectScope(w, 'exam_client')
  assert.deepEqual(examCalls(), [available])
  assert.equal(rows()[0].get('code').text(), '72')
  await click(w, 'next-records')
  assert.deepEqual(examCalls().at(-1), { ...available, cursor: '19.61' })
  assert.equal(rows()[0].get('code').text(), '60')
  await click(w, 'previous-records')
  assert.deepEqual(examCalls().at(-1), available)
  const unavailable = w.get('[data-exam-script-state="unavailable"]')
  await unavailable.trigger('click'); await settle()
  assert.equal(unavailable.attributes('aria-pressed'), 'true')
  const inactive = { ...available, scriptState: 'unavailable' }
  assert.deepEqual(examCalls().at(-1), inactive)
  assert.match(rows()[0].text(), /已同意.*不可用.*次数已用完.*等待下一时段/)
  assert.doesNotMatch(rows()[0].text(), /已删除/)
  assert.match(rows()[1].text(), /已过期.*剩余 5 次/)
  assert.match(rows()[2].text(), /一次运行资格已使用/)
  assert.match(rows()[3].text(), /不可用.*已删除/)
  assert.deepEqual(rows()[3].findAll('time').map(time => time.attributes('datetime')), [consent.acceptedAt, deletedAt])
  await fill(w, 'filter-script-reason', 'deleted'); await submit(w, '同意记录筛选')
  assert.deepEqual(examCalls().at(-1), { ...inactive, scriptReason: 'deleted' })
  assert.deepEqual(rows().map(row => row.get('code').text()), ['32'])
  await w.get('[data-exam-script-state="available"]').trigger('click'); await settle()
  assert.deepEqual(examCalls().at(-1), available)
  assert.equal(w.find('#agreement-filter-script-reason').exists(), false)
  assert.deepEqual(mutateCalls(), [])
})

test('an empty examined batch can continue and late results cannot replace the selected exam state', async () => {
  const pending = deferred()
  respond = c => {
    if (c.path !== base + '/records' || c.params.scope !== 'exam_client') return null
    if (c.params.scriptState === 'unavailable') return pending.promise
    if (c.params.cursor) return ok({ items: [examRecord(10)] })
    return ok({ items: [], nextCursor: '31.12' })
  }
  const w = await open()
  await selectScope(w, 'exam_client')
  assert.match(w.text(), /继续查看下一页/)
  await click(w, 'next-records')
  assert.equal(w.get('tbody tr td code').text(), '10')
  await w.get('[data-exam-script-state="unavailable"]').trigger('click')
  await w.get('[data-exam-script-state="available"]').trigger('click')
  await settle()
  pending.resolve(ok({ items: [examRecord(98765, { state: 'unavailable', reason: 'deleted' })] }))
  await settle()
  assert.match(w.text(), /继续查看下一页/)
  assert.doesNotMatch(w.text(), /98765/)
})

test('restricted navigation hides the page from members and direct route is guarded before any API read', async () => {
  const w = await open(member)
  assert.match(w.text(), /仅.*管理员/)
  assert.equal(w.find('table').exists(), false)
  assert.equal(w.find('[data-exam-consent-read]').exists(), false)
  const menu = mount(Sider, { attachTo: document.body, global: { plugins: [router, { install: registerConsoleUI }] }, props: { currentUser: member } })
  mounted.push(menu)
  assert.equal(menu.find('a[href="' + route + '"]').exists(), false)
  await router.push(route)
  assert.equal(router.currentRoute.value.path, user.resolveHomePath(member))
  assert.deepEqual(calls, [])
  user.setStoredCurrentUser(admin)
  await menu.setProps({ currentUser: admin })
  assert.equal(menu.get('a[href="' + route + '"]').text(), '用户协议管理')
  assert.equal(router.resolve(route).name, 'agreement-admin')
})

test('admin consent records allow withdrawing a matching diagnostic consent of another account', async () => {
  const ref = 'private-fixture-consent'
  const active = { consentRef: ref, epoch: 1, version: release.version, acceptedAt: '2026-11-27T02:03:04Z', username: 'diagnostic-user' }
  const auditRow = { ...consent, deviceId: '11111111-aaaa-4aaa-8aaa-123456789abc' }
  Object.assign(active, { userId: auditRow.userId, deviceId: auditRow.deviceId })
  let withdrawn = false
  respond = c => {
    if (c.path === diagnostics) return ok({ items: withdrawn ? [] : [active], more: false })
    if (c.path === base + '/records') return ok(c.params.scriptState ? { items: [examRecord(71)] } : [auditRow])
    if (c.path === diagnostics + '/withdraw') {
      withdrawn = true
      return { status: 204, data: null }
    }
    return null
  }
  const w = await open()
  await selectScope(w, 'exam_client')
  const panel = title => new DOMWrapper(w.findAll('h2').find(heading => heading.text() === title).element.closest('section'))
  const records = panel('同意记录')
  assert.equal(panel('发布版本').find('[data-exam-consent-read]').exists(), false)
  assert.equal(calls.some(c => c.path.startsWith(diagnostics)), false, 'no diagnostic read on page entry')
  assert.match(records.text(), /考试诊断回传/)
  const auditTable = () => records.get('[aria-label="协议同意记录列表"]')
  assert.match(auditTable().text(), /已同意/)
  await records.get('[data-exam-consent-user-id]').setValue(String(auditRow.userId))
  assert.equal(calls.some(c => c.path.startsWith(diagnostics)), false, 'editing the filter never sends a request')
  await records.get('[data-exam-consent-read]').trigger('click'); await settle()
  const activeList = records.get('[aria-label="当前有效的考试诊断同意"]')
  assert.match(activeList.text(), /diagnostic-user（用户id：38）.*设备 ID.*11111111-aaaa-4aaa-8aaa-123456789abc.*协议.*demo-1/s)
  assert.equal(records.html().includes(ref), false, 'opaque identifier does not appear in DOM')
  await records.get('[data-exam-consent-choose]').trigger('click'); await settle()
  assert.match(records.get('[aria-label="确认撤回考试诊断同意"]').text(), /diagnostic-user（用户id：38）.*设备 ID.*11111111-aaaa-4aaa-8aaa-123456789abc/s)
  await records.get('[data-exam-consent-confirm]').trigger('click'); await settle()
  assert.match(records.text(), /已撤回这一条考试诊断同意/)
  assert.match(records.text(), /暂无可撤回/)
  assert.match(auditTable().text(), /已同意/)
  assert.doesNotMatch(auditTable().text(), /已撤回/)
  assert.equal(calls.filter(c => c.path === base + '/records' && c.params.scope === 'exam_client').length, 2, 'confirmed withdrawal refreshes the audit table')
  assert.deepEqual(calls.filter(c => c.path.startsWith(diagnostics)), [
    { path: diagnostics, method: 'get', params: { limit: 25, offset: 0, userId: 38 }, data: null },
    { path: diagnostics + '/withdraw', method: 'post', params: undefined, data: { consentRef: ref, epoch: 1 } },
    { path: diagnostics, method: 'get', params: { limit: 25, offset: 0, userId: 38 }, data: null },
  ])
})

test('diagnostic consent 403 hides all management content through the existing admin permission gate', async () => {
  respond = c => {
    if (c.path === diagnostics) return forbidden
    if (c.path === info) return ok(admin)
    return null
  }
  const w = await open()
  await selectScope(w, 'exam_client')
  await w.get('[data-exam-consent-read]').trigger('click'); await settle()
  assert.match(w.text(), /服务器已拒绝管理访问/)
  assert.equal(w.find('[data-exam-consent-read]').exists(), false)
  assert.equal(w.find('[aria-label="同意记录筛选"]').exists(), false)
  assert.equal(calls.filter(c => c.path === diagnostics).length, 1)
  assert.equal(calls.filter(c => c.path === info).length, 1)
  assert.deepEqual(mutateCalls(), [])
})

test('a stale diagnostic denial cannot block the same account after its session was replaced', async () => {
  const denied = deferred()
  respond = c => c.path === diagnostics && denied.promise
  const w = await open()
  await selectScope(w, 'exam_client')
  await w.get('[data-exam-consent-read]').trigger('click'); await settle()
  user.advanceCurrentSessionRevision()
  denied.resolve(forbidden); await settle()
  assert.doesNotMatch(w.text(), /服务器已拒绝管理访问|正在读取当前考试诊断同意/)
  assert.equal(w.find('[data-exam-consent-read]').exists(), true)
  assert.equal(calls.some(c => c.path === info), false)
})

test('admin browses multiple draft summaries and previews the server body as inert text', async () => {
  respond = c => c.path === base + '/drafts' && ok([listing(doc), listing({ ...doc, id: 12, version: 'demo-3' })])
  const w = await open()
  assert.match(w.get('[aria-label="协议草稿列表"]').text(), /demo-2.*demo-3/)
  assert.equal(calls.some(c => c.path === base + '/drafts/11'), false)
  await w.findAll('[data-action="preview"]')[0].trigger('click'); await settle()
  assert.match(modal().text(), /<strong data-fixture="markup">合成正文<\/strong>/)
  assert.equal(modal().find('strong[data-fixture="markup"]').exists(), false)
  assert.match(modal().text(), /第二行/)
  assert.deepEqual(mutateCalls(), [])
})

test('creating a draft posts only the exact editable fields and refreshes list only after receipt', async () => {
  const input = { version: 'demo-new', summary: '新摘要', body: '新正文', revision: 0 }
  const saved = { ...input, id: 12, revision: 1 }
  let created = false
  respond = c => {
    if (c.path === base + '/drafts' && c.method === 'post') { created = true; return ok(saved) }
    if (c.path === base + '/drafts' && created) return ok([listing(saved), listing(doc)])
    return null
  }
  const w = await open(); await click(w, 'create')
  const dialog = modal()
  assert.ok(action(dialog, 'save').element.disabled)
  await fill(dialog, 'version', input.version); await fill(dialog, 'summary', input.summary); await fill(dialog, 'body', input.body)
  await submit(dialog, '协议草稿编辑')
  assert.deepEqual(mutateCalls().map(({ path, method, data }) => ({ path, method, data })), [{ path: base + '/drafts', method: 'post', data: input }])
  assert.match(w.text(), /草稿已保存/)
  assert.match(w.get('[aria-label="协议草稿列表"]').text(), /demo-new/)
})

test('edit sends the loaded revision; conflict preserves input and blocks replay until an explicit reread', async () => {
  let version = 4
  respond = c => {
    if (c.path === base + '/drafts/11' && c.method === 'put') return c.data.revision === 4 ? err(409, 'version_conflict') : ok({ ...doc, ...c.data, revision: 6 })
    if (c.path === base + '/drafts/11') return ok(preview({ ...doc, revision: version, body: version === 4 ? doc.body : '他人改过的正文' }))
    return null
  }
  const w = await open(); await click(w, 'edit')
  await fill(modal(), 'body', '我的新正文')
  await submit(modal(), '协议草稿编辑')
  assert.match(modal().text(), /版本冲突/)
  assert.equal(modal().get('#agreement-body').element.value, '我的新正文')
  assert.ok(action(modal(), 'save').element.disabled)
  await submit(modal(), '协议草稿编辑')
  assert.equal(mutateCalls().length, 1)
  assert.deepEqual(mutateCalls()[0].data, { version: doc.version, summary: doc.summary, body: '我的新正文', revision: 4 })
  version = 5
  await click(modal(), 'reload-detail')
  assert.equal(modal().get('#agreement-body').element.value, '他人改过的正文')
  await fill(modal(), 'body', '审阅后的新正文')
  await submit(modal(), '协议草稿编辑')
  assert.equal(mutateCalls()[1].data.revision, 5)
  assert.match(w.text(), /草稿已保存/)
})

test('publish visibly presents the server preview and needs both review and confirmation; one in-flight POST only', async () => {
  const request = deferred()
  const published = { ...doc, id: 282, draftId: doc.id, publishedAt: '2026-11-27T02:00:00Z' }
  let finished = false
  respond = c => {
    if (c.path === base + '/drafts/11/publish') return request.promise
    if (c.path === base + '/drafts' && finished) return ok([])
    if (c.path === base + '/releases' && finished) return ok([listing(published), listing(release)])
    return null
  }
  const w = await open(); await click(w, 'publish')
  assert.match(modal().text(), /demo-2.*合成摘要.*浏览器扩展/)
  assert.match(modal().text(), /第二行/)
  assert.ok(action(modal(), 'confirm-publish').element.disabled)
  assert.deepEqual(mutateCalls(), [])
  await click(modal(), 'cancel')
  assert.deepEqual(mutateCalls(), [])
  await click(w, 'publish'); await modal().get('#agreement-reviewed').setValue(true)
  const confirm = action(modal(), 'confirm-publish')
  await confirm.trigger('click'); await confirm.trigger('click'); await settle()
  assert.ok(confirm.element.disabled)
  assert.equal(mutateCalls().length, 1)
  assert.deepEqual(mutateCalls()[0], { path: base + '/drafts/11/publish', method: 'post', params: { scope: 'extension' }, data: { revision: 4 } })
  finished = true; request.resolve(ok(published)); await settle()
  assert.match(w.text(), /协议 demo-2 已发布/)
  assert.match(w.get('[aria-label="当前发布版本"]').text(), /demo-2/)
  assert.match(w.text(), /暂无协议草稿/)
  assert.equal(w.find('[aria-label="协议草稿列表"]').exists(), false)
})

test('copies the selected published version into a persisted draft without changing the current release', async () => {
  const older = { ...release, id: 280, version: 'demo-old', summary: '旧版摘要', body: '旧版正文' }
  const copy = { id: 12, revision: 1, version: older.version, summary: older.summary, body: older.body }
  const request = deferred()
  let finished = false
  respond = c => {
    if (c.path === base + '/releases') return ok([listing(release), listing(older)])
    if (c.path === base + '/releases/280/copy-to-draft') return request.promise
    if (c.path === base + '/drafts' && finished) return ok([listing(copy), listing(doc)])
    return null
  }
  const w = await open()
  await click(w, 'copy-current-release')
  assert.match(modal().text(), /demo-1.*新版本号/)
  await click(modal(), 'cancel')
  assert.deepEqual(mutateCalls(), [])

  await w.get('[data-action="copy-release"][data-release-id="280"]').trigger('click'); await settle()
  assert.match(modal().text(), /demo-old.*新版本号/)
  const confirm = action(modal(), 'confirm-copy-release')
  await confirm.trigger('click'); await confirm.trigger('click'); await settle()
  assert.ok(confirm.element.disabled)
  assert.deepEqual(mutateCalls(), [{ path: base + '/releases/280/copy-to-draft', method: 'post', params: { scope: 'extension' }, data: null }])
  finished = true; request.resolve(ok(copy)); await settle()
  assert.match(w.text(), /已复制.*demo-old.*草稿/)
  assert.match(w.get('[aria-label="协议草稿列表"]').text(), /demo-old.*旧版摘要/)
  assert.match(w.get('[aria-label="当前发布版本"]').text(), /demo-1/)
  assert.equal(calls.filter(c => c.path === base + '/releases').length, 1)
})

test('a reserved-template rejection lets the admin fix the version, review again and publish', async () => {
  let draft = { ...doc, version: 'v1.1' }, published
  respond = c => {
    if (c.path === base + '/drafts') return ok(published ? [] : [listing(draft)])
    if (c.path === base + '/drafts/11' && c.method === 'get') return ok(preview(draft))
    if (c.path === base + '/drafts/11' && c.method === 'put') {
      draft = { ...draft, ...c.data, revision: draft.revision + 1 }
      return ok(draft)
    }
    if (c.path === base + '/drafts/11/publish') {
      if (draft.version === 'v1.1') return err(400, 'reserved_version_content_mismatch')
      published = { ...draft, id: 282, draftId: draft.id, publishedAt: release.publishedAt }
      return ok(published)
    }
    if (c.path === base + '/releases' && published) return ok([listing(published), listing(release)])
    return null
  }
  const w = await open()
  await click(w, 'publish'); await modal().get('#agreement-reviewed').setValue(true)
  await click(modal(), 'confirm-publish')
  assert.match(modal().text(), /v1\.1.*已审定.*新版本号/)
  await click(modal(), 'edit-publish-draft')
  assert.equal(modal().get('#agreement-body').element.value, doc.body)
  await fill(modal(), 'version', 'demo-corrected')
  await submit(modal(), '协议草稿编辑')
  await click(w, 'publish')
  assert.ok(action(modal(), 'confirm-publish').element.disabled)
  await modal().get('#agreement-reviewed').setValue(true)
  await click(modal(), 'confirm-publish')
  assert.deepEqual(mutateCalls().map(c => [c.method, c.data.revision]), [['post', 4], ['put', 4], ['post', 5]])
  assert.match(w.get('[aria-label="当前发布版本"]').text(), /demo-corrected/)
  assert.match(w.text(), /暂无协议草稿/)
})

test('HTTP 403 on publish closes the page, retires pending reads, and restores only fresh data after a verified retry', async () => {
  const pendingRelease = deferred(), pendingInfo = deferred()
  let historyReads = 0, profileReads = 0, recordReads = 0
  respond = c => {
    if (c.path === base + '/drafts/11/publish') return forbidden
    if (c.path === base + '/releases' && ++historyReads === 2) return pendingRelease.promise
    if (c.path === base + '/records') return ok([{ ...consent, deviceId: ++recordReads === 1 ? consent.deviceId : 'fresh-fixture-device' }])
    if (c.path === info) {
      profileReads++
      return profileReads === 1 ? pendingInfo.promise : profileReads === 2 ? ok({ ...admin, id: 99 }) : ok(admin)
    }
    return null
  }
  const w = await open()
  assert.match(w.text(), /合成摘要.*demo-1.*fixture-private-device.*192\.0\.2\.42/)
  await click(w, 'refresh-releases')
  await click(w, 'publish')
  assert.match(modal().text(), /合成正文/)
  await modal().get('#agreement-reviewed').setValue(true)
  const confirm = action(modal(), 'confirm-publish')
  await confirm.trigger('click'); await settle()
  assert.equal(user.getStoredCurrentUser().role, 'admin', 'no local demotion before the server verifies identity')
  assert.equal(profileReads, 1)
  assert.ok(action(w, 'recheck-access').element.disabled)
  assert.equal(document.querySelector('[role="dialog"]'), null)
  assert.equal(w.find('table').exists(), false)
  assert.doesNotMatch(w.text(), /合成摘要|demo-1|fixture-private-device|192\.0\.2\.42|已发布。/)
  pendingRelease.resolve(ok([listing({ ...release, version: 'late-private-release' })])); await settle()
  pendingInfo.resolve(err(404, 'fixture_profile_unavailable')); await settle()
  assert.match(w.text(), /未能确认/)
  assert.doesNotMatch(w.text(), /late-private-release/)
  assert.equal(w.find('table').exists(), false)
  assert.equal(w.find('[data-action="create"]').exists(), false)
  await click(w, 'recheck-access')
  assert.equal(profileReads, 2)
  assert.equal(user.getStoredCurrentUser().id, admin.id, 'a profile for a different owner cannot reopen the page')
  assert.equal(w.find('table').exists(), false)
  await click(w, 'recheck-access')
  assert.equal(profileReads, 3)
  assert.match(w.text(), /fresh-fixture-device/)
  assert.doesNotMatch(w.text(), /fixture-private-device|late-private-release|已发布。/)
  assert.equal(document.querySelector('[role="dialog"]'), null)
  assert.equal(mutateCalls().length, 1, 'recovery never replays the denied publication')
})

test('HTTP 403 loading a draft clears every list even when the profile still reports administrator', async () => {
  respond = c => {
    if (c.path === base + '/drafts/11') return forbidden
    if (c.path === base + '/records') return ok([consent])
    if (c.path === info) return ok(admin)
    return null
  }
  const w = await open()
  await click(w, 'preview')
  assert.equal(document.querySelector('[role="dialog"]'), null)
  assert.equal(w.find('table').exists(), false)
  assert.equal(calls.filter(c => c.path === info).length, 1, '403 starts only one automatic profile check')
  assert.equal(calls.filter(c => c.path === base + '/drafts').length, 1, 'admin profile alone cannot cause a background reopen loop')
  assert.match(w.text(), /拒绝.*重新检查/)
  assert.deepEqual(mutateCalls(), [])
})

test('a failed review cannot publish; a stale revision requires reread and a fresh acknowledgement', async () => {
  let reviewFails = true
  let revision = 4
  respond = c => {
    if (c.path === base + '/drafts/11') return reviewFails ? err(503, 'unavailable') : ok(preview({ ...doc, revision }))
    if (c.path === base + '/drafts/11/publish') return err(409, 'version_conflict')
    return null
  }
  const w = await open(); await click(w, 'publish')
  assert.match(modal().text(), /正文读取失败/)
  assert.ok(action(modal(), 'confirm-publish').element.disabled)
  assert.equal(modal().find('#agreement-reviewed').exists(), false)
  assert.deepEqual(mutateCalls(), [])
  reviewFails = false; await click(modal(), 'reload-detail')
  await modal().get('#agreement-reviewed').setValue(true); await click(modal(), 'confirm-publish')
  assert.match(modal().text(), /版本冲突/)
  assert.ok(action(modal(), 'confirm-publish').element.disabled)
  revision = 5; await click(modal(), 'reload-detail')
  assert.ok(action(modal(), 'confirm-publish').element.disabled)
  assert.match(modal().text(), /草稿修订5/)
  assert.equal(mutateCalls().length, 1)
})

test('a lost publication response locks the confirmation without re-POSTing or claiming success', async () => {
  respond = c => {
    if (c.path === base + '/drafts/11/publish') throw new Error('Network Error')
    return null
  }
  const w = await open(); await click(w, 'publish')
  await modal().get('#agreement-reviewed').setValue(true); await click(modal(), 'confirm-publish')
  assert.match(modal().text(), /结果未确认.*先刷新/)
  assert.ok(modal().get('#agreement-reviewed').element.disabled)
  assert.ok(action(modal(), 'confirm-publish').element.disabled)
  assert.equal(mutateCalls().length, 1)
  assert.doesNotMatch(w.text(), /已发布。/)
})

test('batch and individual deletion target drafts only and the history dialog is strictly read-only', async () => {
  let rows = [doc, { ...doc, id: 12, version: 'demo-3' }, { ...doc, id: 9, version: release.version }]
  respond = c => {
    if (c.path === base + '/drafts/batch-delete' && c.method === 'post') {
      rows = rows.filter(row => ![11, 12].includes(row.id))
      return ok([11, 12])
    }
    if (c.path === base + '/drafts/9' && c.method === 'delete') { rows = []; return ok({ deleted: 9 }) }
    if (c.path === base + '/drafts') return ok(rows.map(listing))
    return null
  }
  const w = await open()
  await w.get('[aria-label="选择草稿 demo-2"]').setValue(true)
  await w.get('[aria-label="选择草稿 demo-3"]').setValue(true)
  await click(w, 'batch-delete')
  assert.match(modal().text(), /2 个草稿.*已发布版本.*同意记录/)
  assert.deepEqual(mutateCalls(), [])
  await click(modal(), 'confirm-delete')
  assert.deepEqual(mutateCalls()[0], { path: base + '/drafts/batch-delete', method: 'post', params: { scope: 'extension' }, data: { ids: [11, 12] } })
  await click(w, 'delete'); await click(modal(), 'confirm-delete')
  assert.equal(mutateCalls()[1].method, 'delete'); assert.equal(mutateCalls()[1].path, base + '/drafts/9')
  assert.match(w.text(), /暂无协议草稿/)
  await click(w, 'view-release')
  assert.match(modal().text(), /合成历史正文/)
  assert.equal(modal().get('time').attributes('datetime'), release.publishedAt)
  assert.equal(modal().find('input, textarea, [data-action="confirm-delete"], [data-action="confirm-publish"]').exists(), false)
  assert.match(w.get('[aria-label="当前发布版本"]').text(), /demo-1/)
  assert.equal(mutateCalls().length, 2)
})

test('explicitly withdrawn consent is distinct from pending and retains original sign audit time', async () => {
  const acceptedAt = '2026-11-27T02:03:04Z'
  const withdrawnAt = '2026-12-01T03:04:05Z'
  respond = c => c.path === base + '/records' && ok([
    { ...consent, accepted: false, decisionState: 'withdrawn', acceptedAt, withdrawnAt },
    { deviceId: 'pending-device-fixture', userId: null, version: consent.version, clientKind: 'unknown',
      accepted: false, decisionState: 'pending', acceptedAt: null, ip: null },
  ])
  const w = await open()
  const table = w.get('[aria-label="协议同意记录列表"]')
  const rows = table.findAll('tbody tr')
  assert.match(rows[0].text(), /已撤回/)
  assert.match(rows[0].text(), /192\.0\.2\.42/)
  assert.equal(rows[0].get('time[datetime="' + acceptedAt + '"]').attributes('datetime'), acceptedAt)
  assert.equal(rows[0].get('time[datetime="' + withdrawnAt + '"]').attributes('datetime'), withdrawnAt)
  assert.match(rows[1].text(), /尚未同意/)
  assert.equal(rows[1].find('time').exists(), false)
})

test('Web consent receipts distinguish signed-in accounts and anonymous browsers without a device or IP', async () => {
  const acceptedAt = '2026-11-27T02:03:04Z'
  const webReceipt = { deviceId: '', version: 'demo-1', accepted: true, decisionState: 'accepted', acceptedAt, ip: null }
  const account = { ...webReceipt, userId: 38, username: 'web-user', clientKind: 'web_account' }
  const browser = { ...webReceipt, userId: null, clientKind: 'web_browser' }
  const recordsPath = base + '/records'
  respond = c => c.path === recordsPath && ok(c.params.clientKind === 'web_browser' ? [browser] : [account, browser])
  const w = await open()
  await selectScope(w, 'webui')
  const rows = () => w.get('[aria-label="协议同意记录列表"]').findAll('tbody tr')
  assert.match(rows()[0].text(), /web-user（用户id：38）.*WebUI（登录账号）.*demo-1.*已同意/)
  assert.match(rows()[1].text(), /未登录.*WebUI（匿名浏览器）.*demo-1.*已同意/)
  assert.doesNotMatch(rows()[1].text(), /未绑定/)
  for (const row of rows().slice(0, 2)) {
    assert.equal(row.get('time').attributes('datetime'), acceptedAt)
    assert.equal(row.findAll('td').length, 5)
  }
  assert.equal(w.find('#agreement-filter-device').exists(), false)
  assert.equal(w.find('#agreement-filter-ip').exists(), false)
  assert.deepEqual(w.findAll('#agreement-filter-client option').map(option => option.element.value), ['', 'web_account', 'web_browser'])
  await fill(w, 'filter-client', 'web_browser')
  await submit(w, '同意记录筛选')
  assert.deepEqual(calls.filter(c => c.path === recordsPath).at(-1).params, { scope: 'webui', limit: 26, offset: 0, clientKind: 'web_browser' })
  assert.equal(rows().length, 1)
  assert.match(rows()[0].text(), /WebUI（匿名浏览器）/)
})

test('device receipts show current verified accounts without attributing anonymous signatures or reusing unbound owners', async () => {
  const item = { ...consent, clientKind: 'extension', userId: null }
  respond = c => c.path === base + '/records' && ok([
    { ...item, boundUserIds: [38, 42], boundUsernames: ['bound-a', 'bound-b'] },
    { ...item, deviceId: 'former', userId: 38 },
    { ...item, deviceId: 'unclear', boundUserIds: [0, 'bad'] },
    { ...item, deviceId: 'pending', acceptedAt: null, accepted: false },
  ])
  const w = await open()
  const owners = w.get('[aria-label="协议同意记录列表"]').findAll('tbody tr').map(row => row.findAll('td')[1])
  assert.equal(owners[0].get('strong').text(), 'bound-a（用户id：38）、bound-b（用户id：42）')
  assert.equal(owners[0].get('small').text(), '首次签收时未关联账号')
  assert.equal(owners[1].get('strong').text(), '未绑定')
  assert.equal(owners[1].get('small').text(), '首次签收用户 audit-user（用户id：38）')
  assert.equal(owners[2].get('strong').text(), '无法确认')
  assert.equal(owners[3].find('small').exists(), false)
})

test('consent records use exact synchronous filters, keep false, preserve historical timestamps and represent unbound and no-event separately', async () => {
  const acceptedAt = '2026-11-27T02:03:04Z'
  respond = c => c.path === base + '/records' && ok(c.params.accepted === 'false'
    ? [{ deviceId: 'fixture-2', userId: null, version: 'demo-1', clientKind: 'native_browser', accepted: false, acceptedAt: null, ip: null }]
    : [{ deviceId: 'fixture-1', userId: null, boundUserIds: [38], version: 'demo-1', clientKind: 'native_browser', accepted: true, acceptedAt, ip: '192.0.2.42' }])
  const w = await open(), table = () => w.get('[aria-label="协议同意记录列表"]')
  await selectScope(w, 'native_browser')
  assert.match(table().text(), /fixture-1.*38.*首次签收时未关联账号.*EXE 多浏览器模式.*demo-1.*已同意.*192\.0\.2\.42/)
  assert.equal(table().get('time').attributes('datetime'), acceptedAt)
  await fill(w, 'filter-device', 'fixture-2'); await fill(w, 'filter-unbound', true); await fill(w, 'filter-version', 'demo-1')
  await fill(w, 'filter-client', 'native_browser'); await fill(w, 'filter-accepted', 'false')
  await submit(w, '同意记录筛选')
  assert.deepEqual(calls.filter(c => c.path === base + '/records').at(-1).params,
    { scope: 'native_browser', limit: 26, offset: 0, deviceId: 'fixture-2', userId: 'unbound', version: 'demo-1', clientKind: 'native_browser', accepted: 'false' })
  assert.match(table().text(), /fixture-2.*未绑定.*尚未同意.*—.*—/)
  assert.equal(table().find('time').exists(), false)
  assert.ok(w.get('#agreement-filter-user').element.disabled)
  await fill(w, 'filter-unbound', false); await fill(w, 'filter-user', '38'); await fill(w, 'filter-accepted', 'true'); await submit(w, '同意记录筛选')
  assert.equal(calls.filter(c => c.path === base + '/records').at(-1).params.userId, '38')
  await click(w, 'clear-record-filters')
  assert.deepEqual(calls.filter(c => c.path === base + '/records').at(-1).params, { scope: 'native_browser', limit: 26, offset: 0 })
})

test('T06 consent records send Beijing time bounds as RFC3339 and exact literal IP through paging and reset', async () => {
  const recordsPath = base + '/records'
  const lastRecords = () => calls.filter(c => c.path === recordsPath).at(-1).params
  respond = c => c.path === recordsPath && ok(c.params.ip && c.params.offset === 0
    ? Array.from({ length: 26 }, (_, i) => ({ ...consent, deviceId: 'filter-fixture-' + i })) : [])
  const w = await open()
  await fill(w, 'filter-accepted-from', '2026-11-27T10:03:04')
  await fill(w, 'filter-accepted-to', '2026-11-27T10:04:05')
  await fill(w, 'filter-ip', ' 2001:db8::2 ')
  await submit(w, '同意记录筛选')
  const range = { accepted_from: '2026-11-27T02:03:04.000Z', accepted_to: '2026-11-27T02:04:05.000Z', ip: '2001:db8::2' }
  assert.deepEqual(lastRecords(), { scope: 'extension', limit: 26, offset: 0, ...range })
  await click(w, 'next-records')
  assert.deepEqual(lastRecords(), { scope: 'extension', limit: 26, offset: 25, ...range })
  await click(w, 'clear-record-filters')
  assert.deepEqual(lastRecords(), { scope: 'extension', limit: 26, offset: 0 })
  for (const key of ['accepted-from', 'accepted-to', 'ip']) assert.equal(w.get('#agreement-filter-' + key).element.value, '')
  await fill(w, 'filter-accepted-to', '2026-11-27T00:00')
  await fill(w, 'filter-ip', '192.0.2.42')
  await submit(w, '同意记录筛选')
  assert.deepEqual(lastRecords(), { scope: 'extension', limit: 26, offset: 0, accepted_to: '2026-11-26T16:00:00.000Z', ip: '192.0.2.42' })
  assert.deepEqual(mutateCalls(), [])
})

test('T06 inverted or equal time bounds and non-literal IPs never issue consent queries', async () => {
  const w = await open()
  const count = () => calls.filter(c => c.path === base + '/records').length
  await fill(w, 'filter-accepted-from', '2026-11-27T10:04')
  await fill(w, 'filter-accepted-to', '2026-11-27T10:03')
  await submit(w, '同意记录筛选')
  assert.equal(count(), 1)
  assert.equal(action(w, 'apply-record-filters').element.disabled, true)
  assert.match(w.text(), /起始时间必须早于结束时间/)
  await fill(w, 'filter-accepted-to', '2026-11-27T10:04')
  await submit(w, '同意记录筛选')
  assert.equal(count(), 1)
  await fill(w, 'filter-accepted-to', '')
  for (const nonLiteral of ['192.0.2.0/24', '192.0.2.01', '999.0.0.1', 'example.test', 'fe80::1%eth0', '2001:db8:::2']) {
    await fill(w, 'filter-ip', nonLiteral)
    await submit(w, '同意记录筛选')
    assert.equal(count(), 1, nonLiteral)
    assert.match(w.text(), /请输入单个有效的 IPv4 或 IPv6 地址/)
  }
})

test('record failures distinguish database, query, audit and proxy errors without disclosing backend details', async () => {
  let data
  respond = c => c.path === base + '/records' && (data ? { status: 503, data } : ok([consent]))
  const w = await open()
  for (const [reason, message] of [
    ['query', /同意记录查询失败/], ['audit', /管理员审计写入失败/],
    ['database', /数据库连接和事务/], [undefined, /数据库查询和管理员审计/],
    ['private_info', /数据库查询和管理员审计/], ['source', /请求来源/],
  ]) {
    data = { operation: 'records', code: reason === 'source' ? 'source_unavailable' : 'unavailable', reason, message: 'private_info' }
    await click(w, 'refresh-records')
    assert.match(w.text(), message)
    assert.doesNotMatch(w.text(), /private_info|fixture-private-device|没有符合条件的同意记录/)
  }
  data = null
  await click(w, 'refresh-records')
  assert.match(w.text(), /fixture-private-device/)
  assert.doesNotMatch(w.text(), /请求来源/)
})

test('records distinguish empty/current-not-published/version-not-found from failure and do not leak late rows after demotion', async () => {
  let mode = 'not_published'
  const late = deferred()
  respond = c => {
    if (c.path === base + '/releases') return ok(mode === 'not_published' ? [] : [listing(release)])
    if (c.path !== base + '/records') return null
    if (mode === 'not_published' || mode === 'not_found') return err(404, 'not_found')
    if (mode === 'empty') return ok([])
    if (mode === 'failure') return err(503, 'unavailable')
    return late.promise
  }
  const w = await open()
  assert.match(w.text(), /尚未发布用户协议/)
  assert.match(w.text(), /当前没有发布版本，暂无同意记录/)
  mode = 'not_found'
  await fill(w, 'filter-version', 'not-found'); await submit(w, '同意记录筛选')
  assert.match(w.text(), /未找到指定的发布版本/)
  mode = 'empty'; await click(w, 'clear-record-filters')
  assert.match(w.text(), /没有符合条件的同意记录/)
  mode = 'failure'; await click(w, 'refresh-records')
  assert.match(w.text(), /同意记录读取失败/)
  assert.doesNotMatch(w.text(), /没有符合条件的同意记录/)
  mode = 'late'; await click(w, 'refresh-records')
  user.setStoredCurrentUser({ ...admin, role: 'user' }); await settle()
  late.resolve(ok([{ deviceId: 'late-private', accepted: false }])); await settle()
  assert.equal(w.find('table').exists(), false)
  assert.doesNotMatch(w.text(), /late-private/)
})

test('paged lists use bounded provider offsets; current version stays anchored to the first history page', async () => {
  const full = Array.from({ length: 26 }, (_, i) => listing({ ...release, id: 281 - i, version: i ? 'old-' + i : 'current-demo' }))
  respond = c => c.path === base + '/releases' && ok(c.params.offset ? [full[25]] : full)
  const w = await open()
  assert.match(w.get('[aria-label="当前发布版本"]').text(), /current-demo/)
  await click(w, 'next-releases')
  assert.match(w.get('[aria-label="发布版本历史"]').text(), /old-25/)
  assert.match(w.get('[aria-label="当前发布版本"]').text(), /current-demo/)
  assert.equal(w.find('[data-action="next-releases"]').exists(), false)
  assert.deepEqual(calls.filter(c => c.path === base + '/releases').map(c => c.params), [
    { scope: 'extension', limit: 26, offset: 0 }, { scope: 'extension', limit: 26, offset: 25 },
  ])
})

test('live administrator demotion removes the real RouterView and returns to the personal home', async () => {
  user.setStoredCurrentUser(admin)
  assert.equal(router.resolve(route).name, 'agreement-admin')
  await router.push(route)
  const shell = mount({ render: () => h(RouterView) }, { attachTo: document.body, global: { plugins: [router, { install: registerConsoleUI }] } })
  mounted.push(shell); await settle()
  assert.match(shell.text(), /合成摘要/)
  user.setStoredCurrentUser({ ...admin, role: 'user' }); await settle()
  assert.doesNotMatch(shell.text(), /合成摘要/)
  assert.equal(router.currentRoute.value.path, user.resolveHomePath(member))
})

test('server-confirmed demotion after a list 403 sends the live RouterView to personal home', async () => {
  const profile = deferred()
  let revokeOnRefresh = false
  respond = c => {
    if (c.path === base + '/drafts' && revokeOnRefresh) return forbidden
    if (c.path === base + '/records') return ok([consent])
    if (c.path === info) return profile.promise
    return null
  }
  user.setStoredCurrentUser(admin)
  await router.push(route)
  const shell = mount({ render: () => h(RouterView) }, { attachTo: document.body, global: { plugins: [router, { install: registerConsoleUI }] } })
  mounted.push(shell); await settle()
  assert.match(shell.text(), /fixture-private-device/)
  revokeOnRefresh = true
  await click(shell, 'refresh-drafts')
  assert.equal(user.getStoredCurrentUser().role, 'admin')
  assert.equal(router.currentRoute.value.path, route)
  assert.doesNotMatch(shell.text(), /fixture-private-device|合成历史摘要/)
  assert.equal(shell.find('[data-action="create"]').exists(), false)
  profile.resolve(ok({ ...admin, role: 'user' })); await settle()
  assert.equal(user.getStoredCurrentUser().role, 'user')
  assert.equal(router.currentRoute.value.path, user.resolveHomePath(member))
  assert.deepEqual(mutateCalls(), [])
})


test('T06 contact panel is administrator-owned, validates saves and confirms the returned public catalog', async () => {
  respond = c => c.path === base + '/contacts' && ok({ channels: c.method === 'put' ? c.data.channels : [] })
  const w = await open()
  await click(w, 'edit-contacts')
  assert.equal(calls.filter(c => c.path === base + '/contacts' && c.method === 'get').length, 1)
  await fill(w, 'contact-email', 'fixture@example.invalid')
  await fill(w, 'contact-wecom', '第一方企业微信客服')
  await w.find('form[aria-label="公开联系方式"]').trigger('submit'); await settle()
  assert.deepEqual(mutateCalls(), [{ method: 'put', path: base + '/contacts', params: undefined, data: { channels: [
    { kind: 'email', value: 'fixture@example.invalid' }, { kind: 'wecom', value: '第一方企业微信客服' },
  ] } }])
  assert.match(w.text(), /公开联系方式已保存/)
  await fill(w, 'contact-email', 'unsaved@example.invalid')
  await click(w, 'edit-contacts')
  await click(w, 'edit-contacts')
  assert.doesNotMatch(w.text(), /公开联系方式已保存/)
  assert.equal(mutateCalls().length, 1)
})

test('the default template loads the privacy notice without saving or publishing', async () => {
  respond = c => c.path === base + '/templates/diagnostics-v1' && c.params.scope === 'extension' &&
    ok({ version: 'v1.0', summary: '用户协议与必要运行日志告知', body: '扩展和 Windows 多浏览器客户端的必要诊断不能单独关闭。考试模式包括静默启动，按脚本签收回传。设备解绑时删除关联，按小时段使用单向去重标识。日志可能无限期保留。' })
  const w = await open()
  assert.doesNotMatch(w.text(), /v1\.0 模板/)
  await click(w, 'diagnostics-template')
  assert.equal(modal().get('#agreement-version').element.value, 'v1.0')
  assert.match(modal().get('#agreement-body').element.value, /Windows 多浏览器.*不能单独关闭.*静默启动.*脚本签收.*设备解绑时删除关联.*单向去重标识.*无限期保留/)
  assert.deepEqual(mutateCalls(), [])
})

test('a legacy extension notice cannot be loaded as a new default draft', async () => {
  respond = c => c.path === base + '/templates/diagnostics-v1' &&
    ok({ version: 'v1.3-extension', summary: '用户协议与必要运行日志告知', body: '旧版声明' })
  const w = await open()
  await click(w, 'diagnostics-template')
  assert.match(modal().text(), /未能读取协议模板/)
  assert.equal(modal().find('#agreement-version').exists(), false)
  assert.deepEqual(mutateCalls(), [])
})

test('T06 public support opens before login and only renders public text from anonymous reads', async t => {
  const seen = []
  t.mock.method(global, 'fetch', async (path, opts) => {
    seen.push({ path, credentials: opts.credentials, cache: opts.cache })
    const data = path === '/api/agreements/contacts'
      ? { channels: [{ kind: 'wechat_official', value: '<img data-unsafe-fixture>官方客服' }] }
      : { version: 'v1.0', body: '公开的已发布正文<em data-unsafe-fixture>' }
    return { ok: true, status: 200, json: async () => data }
  })
  await router.push('/agreement-support')
  assert.equal(router.currentRoute.value.name, 'agreement-support')
  const entry = router.currentRoute.value.matched.at(-1)?.components?.default
  const Page = entry.__asyncLoader ? await entry.__asyncLoader() : entry
  const w = mount(Page.default || Page, { attachTo: document.body, global: { plugins: [router] } })
  mounted.push(w); await settle()
  assert.match(w.text(), /公众号.*官方客服/s)
  assert.match(w.text(), /已发布正文/)
  assert.equal(w.find('[data-unsafe-fixture]').exists(), false)
  assert.deepEqual(seen.sort((a, b) => a.path.localeCompare(b.path)), [
    { path: '/api/agreements/contacts', credentials: 'omit', cache: 'no-store' },
    { path: '/api/agreements/current?scope=webui', credentials: 'omit', cache: 'no-store' },
  ])
})

test('T06 compares two published versions across history pages using only exact audited reads', async () => {
  const left = { ...release, body: '共同开头\n<img data-fixture="compare-markup" src="x">旧条款\n共同结尾' }
  const right = { ...release, id: 256, version: 'demo-earlier', summary: '第二版概要', body: '共同开头\n新条款\n共同结尾' }
  const page = [left, ...Array.from({ length: 25 }, (_, i) => ({ ...release, id: 280 - i, version: 'fixture-' + i }))]
  respond = c => {
    if (c.path === base + '/releases') return ok((c.params.offset ? [right] : page).map(listing))
    if (c.path === base + '/releases/281') return ok(left)
    if (c.path === base + '/releases/256') return ok(right)
    return null
  }
  const w = await open()
  await w.findAll('[data-action="set-compare-base"]')[0].trigger('click')
  await settle()
  assert.match(w.get('[aria-label="已选比较基准"]').text(), /demo-1/)
  assert.equal(w.find('[data-action="compare-release"][data-release-id="281"]').exists(), false)
  await click(w, 'next-releases')
  assert.match(w.get('[aria-label="已选比较基准"]').text(), /demo-1/)
  await click(w, 'compare-release')
  const m = modal()
  assert.match(m.text(), /demo-1/)
  assert.match(m.text(), /demo-earlier/)
  assert.match(m.text(), /合成历史摘要/)
  assert.match(m.text(), /第二版概要/)
  assert.match(m.text(), /旧条款/)
  assert.match(m.text(), /新条款/)
  assert.doesNotMatch(m.text(), /共同开头|共同结尾/)
  assert.equal(m.find('img[data-fixture="compare-markup"]').exists(), false)
  assert.equal(m.find('input,textarea,[data-action="confirm-publish"],[data-action="save"]').exists(), false)
  assert.deepEqual(calls.filter(c => /^\/api\/admin\/agreements\/releases\/\d+$/.test(c.path)).map(c => [c.method,c.path]), [
    ['get',base+'/releases/281'], ['get',base+'/releases/256'],
  ])
  assert.ok(calls.every(c => c.params.scope === 'extension'))
  assert.deepEqual(mutateCalls(), [])
})

test('T06 identifies identical published bodies without reporting fabricated changes', async () => {
  const peer = { ...release, id: 280, version: 'demo-0' }
  respond = c => {
    if (c.path === base + '/releases') return ok([listing(release), listing(peer)])
    if (c.path === base + '/releases/280') return ok(peer)
    return null
  }
  const w = await open()
  await w.findAll('[data-action="set-compare-base"]')[0].trigger('click')
  await settle()
  await click(w, 'compare-release')
  assert.match(modal().text(), /正文无差异/)
  assert.deepEqual(mutateCalls(), [])
})

test('T06 never shows a partial comparison or retains old content on account change', async () => {
  const pending = deferred()
  const peer = { ...release, id: 280, version: 'demo-0', body: '另一个账号不可见的正文' }
  respond = c => {
    if (c.path === base + '/releases') return ok([listing(release), listing(peer)])
    if (c.path === base + '/releases/280') return pending.promise
    return null
  }
  const w = await open()
  await w.findAll('[data-action="set-compare-base"]')[0].trigger('click')
  await settle()
  await click(w, 'compare-release')
  assert.doesNotMatch(modal().text(), /合成历史正文/)
  user.setStoredCurrentUser({ ...admin, id: 999 })
  await settle()
  pending.resolve(ok(peer))
  await settle()
  assert.equal(document.querySelector('[role="dialog"]'), null)
  assert.equal(w.find('[aria-label="已选比较基准"]').exists(), false)
  assert.doesNotMatch(document.body.textContent, /另一个账号不可见的正文/)
  assert.deepEqual(mutateCalls(), [])
})
