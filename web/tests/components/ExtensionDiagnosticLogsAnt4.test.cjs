const { test, afterEach } = require('node:test')
const assert = require('node:assert/strict')
require('../helpers/vue-dom.cjs')
const { mount, flushPromises } = require('@vue/test-utils')
const { h, nextTick } = require('vue')
const { createRouter, createMemoryHistory } = require('vue-router')
const axios = require('axios')
const { message } = require('ant-design-vue')
const { registerConsoleUI } = require('../../src/registerUI.js')
const user = require('../../src/utils/currentUser.js')
const admin = { id: 18, role: 'admin', status: 'enabled' }, member = { id: 28, role: 'user', status: 'enabled' }
const base = '/api/admin/extension-logs'
const receipts = base + '/receipts'
const event = (kind, more = {}) => ({ event: kind, time: '2026-11-18T21:20:00Z', received_at: '2026-11-18T21:20:01Z', level: 'info', mode: 'extension', version: '1.2.3', user_id: 9, username: 'member', ...more })
const status = (data, code = 200) => ({ status: code, data })
let calls = [], respond, defaultPolicy
const mounted = []
axios.defaults.adapter = async config => {
  const record = { path: config.url, method: config.method, params: config.params, data: config.data ? JSON.parse(config.data) : null }
  calls.push(record)
  let r
  if (config.url === '/api/user/review-rebate/availability') r = status({ enabled: false })
  else if (config.url === base + '/settings' && config.method === 'get' && defaultPolicy) r = status(defaultPolicy)
  else r = await respond(record)
  return { ...r, headers: {}, config, request: { memoryOnly: true } }
}
const Page = require('../../src/pages/ExtensionLogs/index.vue')
const Sider = require('../../src/components/SiderMenu/index.vue')
const actualRouter = require('../../src/router/router.js').default
const settle = async () => { await nextTick(); await flushPromises(); await nextTick() }
const open = async (actor = admin, menu = false) => {
  user.setStoredCurrentUser(actor)
  const history = createMemoryHistory(), routes = [{ path: '/:pathMatch(.*)*', component: { render: () => null } }]
  const router = createRouter({ history, routes })
  await router.push('/extension-logs'); await router.isReady()
  const wrapper = mount(menu ? { setup() { const { currentUser } = user.useCurrentUserDisplay(); return () => h(Sider, { currentUser: currentUser.value }) } } : Page, {
    attachTo: document.body, global: { plugins: [router, { install: registerConsoleUI }] },
  })
  mounted.push({ wrapper, history }); await settle(); return wrapper
}
const deferred = () => { let resolve; const promise = new Promise(r => { resolve = r }); return { promise, resolve } }
const by = (w, key) => w.get('[data-action="' + key + '"]')
afterEach(async () => {
  for (const x of mounted.splice(0)) { x.wrapper.unmount(); x.history.destroy() }
  user.clearStoredCurrentUser(); message.destroy(); document.body.replaceChildren()
  calls = []; respond = null; defaultPolicy = null; await settle()
})
test('diagnostic console describes all clients without changing receipt endpoints', async t => {
  defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }
  respond = c => {
    assert.equal(c.path, receipts)
    return status({ entries: [event('extension.ready', { mode: 'native_exam' })], next_cursor: '' })
  }
  const w = await open()
  const heading = w.get('h1').text()
  t.diagnostic('页面标题：' + heading)
  assert.equal(heading, '客户端诊断日志')
  assert.match(w.text(), /查看各账号、设备的诊断事件，并可打开每次脚本\/考试运行的完整原生客户端日志。客户端不上传页面正文、请求内容或凭据。/)
  assert.match(w.get('thead').text(), /客户端版本/)
  assert.match(w.get('label[for="extension-log-enabled"]').text(), /启用客户端日志回传/)
})

test('complete run logs load on demand and open the full text for one launch', async () => {
  defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }
  const launch = '80c9548d-8a88-4e9b-abd3-22e57b9b67ac'
  const text = [
    '2026-12-25T09:00:00.000Z [info] [start] Native host started',
    '2026-12-25T09:00:01.000Z [info] [launch] Owned client started',
    '2026-12-25T09:01:00.000Z [warn] [session] CDP connection closed; retry scheduled',
    '2026-12-25T09:02:00.000Z [info] [stop] client-exit',
    '',
  ].join('\n')
  const entry = { id: 41, user_id: 9, username: 'admin', mode: 'native_exam', device_id: 'h:' + 'a'.repeat(64), launch_id: launch,
    version: '6.3.0', bytes: Buffer.byteLength(text), lines: 4, truncated: false,
    started_at: '2026-12-25T09:00:00Z', received_at: '2026-12-25T09:02:01Z' }
  respond = c => {
    if (c.path === base + '/run-logs') return status({ entries: [entry], next_cursor: '' })
    if (c.path === base + '/run-logs/41') return status({ ...entry, text })
    assert.equal(c.path, receipts)
    return status({ entries: [], next_cursor: '' })
  }
  const w = await open()
  assert.equal(calls.filter(c => c.path.startsWith(base + '/run-logs')).length, 0, 'full logs load only on an explicit action')
  await by(w, 'refresh-run-logs').trigger('click'); await settle()
  assert.equal(calls.filter(c => c.path === base + '/run-logs').length, 1)
  assert.equal(calls.at(-1).params.limit, 50)
  assert.match(w.text(), /4 行 · \d+ 字节/)
  assert.match(w.text(), /admin（用户id：9）/)
  assert.match(w.text(), /原生考试运行/)
  assert.match(w.text(), /完整/)
  await by(w, 'view-run-log').trigger('click'); await settle()
  const log = await (async () => { let last; for (let i = 0; i < 20 && !last; i++) { await settle(); last = document.querySelector('.ant-modal pre') } return last })()
  assert.ok(log, 'the full log modal shows a preformatted body')
  assert.equal(log.textContent, text)
  assert.match(document.querySelector('.ant-modal').textContent, /客户端 6\.3\.0/)
})

test('administrator pages real structured events and refreshes without changing settings', async () => {
  defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }
  let reads = 0
  respond = c => {
    assert.equal(c.method, 'get'); assert.equal(c.path, receipts); assert.equal(c.params.limit, 50)
    if (c.params.cursor) { assert.equal(c.params.cursor, 'opaque/+:cursor'); return status({ entries: [event('network.offline')], next_cursor: '' }) }
    reads++
    return status({ entries: [event(reads === 1 ? 'sync.success' : 'extension.ready', { count: 0, duration_ms: 0, raw: 'SYNTHETIC_NOT_PUBLIC' })], next_cursor: reads === 1 ? 'opaque/+:cursor' : '' })
  }
  const w = await open()
  assert.match(w.text(), /同步成功/); assert.doesNotMatch(w.text(), /SYNTHETIC_NOT_PUBLIC/)
  assert.match(w.get('tbody').text(), /0 毫秒/); assert.equal(w.get('#extension-log-retention').element.value, '7')
  await by(w, 'older').trigger('click'); await settle(); assert.match(w.get('tbody').text(), /同步成功.*网络离线/)
  await by(w, 'refresh').trigger('click'); await settle()
  assert.match(w.get('tbody').text(), /扩展就绪/); assert.doesNotMatch(w.get('tbody').text(), /网络离线|同步成功/)
  assert.equal(calls.filter(c => c.path === base + '/settings').length, 1, 'refresh does not discard or reload policy')
})
test('real form saves bounded integers, preserves a draft on failure and reports success only from the server', async () => {
  defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }; let saves = 0
  respond = c => {
    if (c.path === receipts) return status({ entries: [], next_cursor: '' })
    assert.equal(c.path, base + '/settings'); assert.equal(c.method, 'put'); assert.deepEqual(c.data, { enabled: false, retention_days: 6, max_gb: 2 })
    return ++saves === 1 ? status({}, 503) : status(c.data)
  }
  const w = await open(); assert.match(w.text(), /暂无客户端诊断日志/)
  const days = w.get('#extension-log-retention'), size = w.get('#extension-log-size')
  await days.setValue('-1'); assert.ok(by(w, 'save').element.disabled)
  await days.setValue('6'); await size.setValue('2'); await w.get('#extension-log-enabled').setValue(false); await w.get('form[aria-label="回传与保留设置"]').trigger('submit'); await settle()
  assert.match(w.text(), /无法确认保留设置已完全应用，请刷新页面后核实。/)
  assert.doesNotMatch(w.text(), /尚未保存|设置已保存/)
  assert.equal(days.element.value, '6'); assert.equal(size.element.value, '2')
  assert.equal(w.get('#extension-log-enabled').element.checked, false)
  await w.get('form[aria-label="回传与保留设置"]').trigger('submit'); await settle(); assert.equal(saves, 2); assert.match(w.text(), /设置已保存/)
  assert.ok(by(w, 'save').element.disabled)
})
test('a failed page is not presented as empty; admin data disappears immediately on demotion and late completion stays discarded', async () => {
  const pending = deferred(); let read = 0
  defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }
  respond = () => ++read === 1 ? status({}, 503) : pending.promise
  const w = await open(); assert.match(w.text(), /日志读取失败/); assert.doesNotMatch(w.text(), /暂无客户端诊断日志/)
  await by(w, 'refresh').trigger('click'); await settle()
  user.setStoredCurrentUser({ ...admin, role: 'user' }); await settle()
  assert.equal(w.find('table').exists(), false); assert.equal(w.find('form').exists(), false); assert.match(w.text(), /管理员/)
  pending.resolve(status({ entries: [event('sync.failed')], next_cursor: '' })); await settle()
  assert.doesNotMatch(w.text(), /同步失败/); assert.equal(calls.filter(c => c.path === receipts).length, 2)
  user.clearStoredCurrentUser(); await settle(); assert.equal(w.find('form').exists(), false)
})
test('menu exposes the lazy admin route only for admins and normal users cannot open it by URL', async () => {
  defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }; respond = () => { throw Error('unrelated read') }
  const menu = await open(admin, true)
  assert.equal(menu.get('a[href="/extension-logs"]').text(), '客户端诊断日志')
  assert.equal(actualRouter.resolve('/extension-logs').name, 'extension-logs')
  assert.equal(calls.filter(c => c.path.startsWith(base)).length, 0, 'navigation alone must not fetch logs')
  user.setStoredCurrentUser(member); await settle()
  assert.equal(menu.find('a[href="/extension-logs"]').exists(), false)
  await actualRouter.push('/extension-logs')
  assert.equal(actualRouter.currentRoute.value.path, user.resolveHomePath(member))
  const guard = await open(member); assert.equal(guard.find('table').exists(), false)
  assert.equal(calls.filter(c => c.path.startsWith(base)).length, 0)
})
test('a pending write cannot replace the next admin’s policy or display its success, and logout clears all rows', async () => {
  const pending = deferred()
  defaultPolicy = { enabled: true, retention_days: 5, max_gb: 4 }
  respond = c => c.method === 'put' ? pending.promise : status({ entries: [event('runtime.error')], next_cursor: '' })
  const w = await open()
  await w.get('#extension-log-retention').setValue('7'); await w.get('form[aria-label="回传与保留设置"]').trigger('submit'); await settle()
  defaultPolicy = { enabled: true, retention_days: 6, max_gb: 3 }
  user.setStoredCurrentUser({ ...admin, id: 19 }); await settle()
  pending.resolve(status({ enabled: true, retention_days: 7, max_gb: 4 })); await settle()
  assert.equal(w.get('#extension-log-retention').element.value, '6'); assert.doesNotMatch(w.text(), /设置已保存。/)
  user.clearStoredCurrentUser(); await settle(); assert.equal(w.find('form').exists(), false); assert.doesNotMatch(w.text(), /运行错误/)
})
test('admin can locate one real launch by all three exact keys, paginate the selected launch, and clear or edit filters', async () => {
  const launch = '80c9548d-8a88-4e9b-abd3-22e57b9b67ac', device = 'device-45'
  const e = event('session.start', { device_id: device, launch_id: launch })
  defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }
  respond = c => status({ entries: [e], next_cursor: c.params.cursor ? '' : 'next/opaque' })
  const w = await open()
  assert.match(w.get('tbody').text(), /本次启动（新文件）/); assert.match(w.get('tbody').text(), /device-45/); assert.match(w.get('tbody').text(), /普通浏览器扩展.*不适用/)
  assert.equal(w.get('#extension-log-enabled').element.checked, true)
  const queries = () => calls.filter(c => c.path === receipts).map(c => c.params)
  await by(w, 'locate-launch').trigger('click'); await settle()
  const select = { user_id: 9, device_id: device, launch_id: launch, mode: 'extension' }
  assert.deepEqual(queries().at(-1), { limit: 50, ...select })
  await by(w, 'older').trigger('click'); await settle()
  assert.deepEqual(queries().at(-1), { limit: 50, ...select, cursor: 'next/opaque' })
  await by(w, 'clear-filter').trigger('click'); await settle()
  assert.deepEqual(queries().at(-1), { limit: 50 }); assert.equal(w.get('#extension-log-launch').element.value, '')
  await w.get('#extension-log-user').setValue('-5'); assert.ok(by(w, 'filter').element.disabled)
  await w.get('#extension-log-user').setValue('8'); await w.get('#extension-log-device').setValue('device-88')
  await w.get('form[aria-label="日志筛选"]').trigger('submit'); await settle()
  assert.deepEqual(queries().at(-1), { limit: 50, user_id: 8, device_id: 'device-88' })
})
test('long device, browser and launch identifiers expand locally and keep exact filter values', async () => {
  const device = 'h:' + 'e'.repeat(64)
  const browser = 'f3988011-0467-4ee2-890b-717d3277cdb1'
  const launch = '80c9548d-8a88-4e9b-abd3-22e57b9b67ac'
  defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }
  respond = () => status({ entries: [event('session.start', {
    mode: 'native_browser', device_id: device, browser_id: browser, launch_id: launch,
  })], next_cursor: '' })
  const w = await open()
  const details = w.findAll('tbody details')
  assert.equal(details.length, 3)
  for (const [index, id] of [device, browser, launch].entries()) {
    const item = details[index]
    assert.equal(item.element.open, false)
    assert.equal(item.get('summary').text(), id.slice(0, 10) + '…' + id.slice(-6))
    assert.equal(item.get('.full-id').text(), id)
  }
  const before = calls.length
  await details[0].get('summary').trigger('click')
  assert.equal(calls.length, before)
  await by(w, 'locate-launch').trigger('click'); await settle()
  assert.deepEqual(calls.filter(c => c.path === receipts).at(-1).params,
    { limit: 50, user_id: 9, device_id: device, launch_id: launch, browser_id: browser, mode: 'native_browser' })
})

test('synthetic native-mode records distinguish browsers on one device without inventing a browser for exam mode', async () => {
  const launch = '15017b3c-a6d6-4bec-b348-2e70fb5325d1'
  const native = event('session.start', { mode: 'native_browser', browser_id: 'browser-2', device_id: 'same-machine', launch_id: launch })
  defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }
  respond = () => status({ entries: [native, { ...native, mode: 'native_exam', browser_id: undefined }], next_cursor: '' })
  const w = await open()
  assert.match(w.get('tbody').text(), /原生浏览器运行.*browser-2.*原生考试运行.*不适用/)
  const queries = () => calls.filter(c => c.path === receipts).map(c => c.params)
  await w.findAll('[data-action="locate-launch"]')[0].trigger('click'); await settle()
  assert.deepEqual(queries().at(-1), { limit: 50, user_id: 9, device_id: 'same-machine', launch_id: launch, mode: 'native_browser', browser_id: 'browser-2' })
  await w.get('#extension-log-mode').setValue('native_exam'); assert.equal(w.find('#extension-log-browser').exists(), false)
  await w.get('form[aria-label="日志筛选"]').trigger('submit'); await settle()
  assert.equal(queries().at(-1).mode, 'native_exam'); assert.equal(queries().at(-1).browser_id, undefined)
})

test('receipt view defaults to event time and switching to history keeps the existing endpoint and provenance label', async () => {
  defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }
  respond = c => {
    assert.ok(c.path === receipts || c.path === base)
    return status({ entries: [event(c.path === receipts ? 'extension.ready' : 'session.start')], next_cursor: '' })
  }
  const w = await open()
  assert.match(w.text(), /按事件发生时间排序/)
  assert.match(w.get('tbody').text(), /扩展就绪/)
  assert.equal(w.find('[data-action="export"]').exists(), true)
  await by(w, 'show-history').trigger('click'); await settle()
  assert.match(w.text(), /服务器接收顺序/)
  assert.match(w.get('tbody').text(), /本次启动/)
  assert.equal(w.find('[data-action="export"]').exists(), false)
  assert.equal(calls.filter(c => c.path === base).length, 1)
})
test('unified diagnostic export names the same signed snapshot as the current list', async () => {
  defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }
  respond = c => {
    if (c.path === receipts) return status({ entries: [event('runtime.error')], next_cursor: '', snapshot: 'opaque-snapshot' })
    assert.equal(c.path, receipts + '/export')
    assert.deepEqual(c.params, { snapshot: 'opaque-snapshot' })
    return status({}, 410)
  }
  const w = await open()
  assert.match(w.text(), /全部诊断/)
  await by(w, 'export').trigger('click'); await settle()
  assert.match(w.text(), /日志导出失败/)
  assert.equal(calls.filter(c => c.path === receipts + '/export').length, 1)
})

test('admin sees finite diagnostic states only for the selected user, without exposing report payloads', async () => {
  const endpoint = receipts + '/device-status'
  const known = 'h:' + 'a'.repeat(64)
  defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }
  respond = c => {
    if (c.path !== endpoint) return status({ entries: [], next_cursor: '' })
    assert.equal(c.method, 'get')
    assert.equal(c.data, null)
    if (c.params.user_id === 9) return status({ username: 'member', devices: [
      { device_id: known, state: 'received', receipt_count: 2, last_received_at: '2026-11-18T21:20:01Z', debug: 'SYNTHETIC_NOT_PUBLIC' },
      { device_id: 'fixture-empty', state: 'none', receipt_count: 0 },
      { device_id: 'fixture-queued', state: 'pending', receipt_count: 0, queued_batches: 3 },
      { device_id: 'fixture-error', state: 'failed', receipt_count: 0, last_error: 'SYNTHETIC_ERROR_SECRET' },
      { device_id: 'fixture-unknown', state: 'unknown', receipt_count: 0 },
      { device_id: 'not-a-known-state', state: '<unknown-protocol-state>', receipt_count: 0 },
      { device_id: 'not-a-valid-receipt', state: 'received', receipt_count: 2, last_received_at: 'bad' },
      { device_id: 'contradictory-count', state: 'none', receipt_count: 3 },
    ] })
    if (c.params.user_id === 11) return status({ devices: [{ device_id: 'not-a-known-state', state: 'unsupported', receipt_count: 0 }] })
    if (c.params.user_id === 12) return status({}, 503)
    return status({ devices: [] })
  }
  const w = await open()
  assert.equal(calls.filter(c => c.path === endpoint).length, 0)
  assert.equal(by(w, 'device-status').element.disabled, true)
  assert.match(w.get('[data-device-status]').text(), /填写用户 ID 后/)
  assert.doesNotMatch(w.get('[data-device-status]').text(), /非实时|状态未知/)
  await w.get('#extension-log-user').setValue('2147483648')
  assert.equal(by(w, 'device-status').element.disabled, true)
  await w.get('#extension-log-user').setValue('9')
  await by(w, 'device-status').trigger('click'); await settle()
  const area = () => w.get('[data-device-status]')
  assert.match(area().text(), /已接收 2 条诊断记录/)
  assert.ok(area().text().includes(known))
  const items = area().findAll('li').map(row => row.text())
  assert.equal(items.length, 5)
  for (const [id, label] of [['fixture-empty', '未产生（本次观察确认未产生可回传事件）'], ['fixture-queued', '待上传'], ['fixture-error', '上传失败'], ['fixture-unknown', '状态未知']]) {
    assert.ok(items.find(line => line.startsWith(id) && line.includes(label)), id + ': ' + label)
  }
  assert.match(area().text(), /member（用户id：9） .*接收回执.*客户端最近一次有效上报.*非实时/)
  assert.equal(area().findAll('time').length, 1)
  assert.equal(area().get('time').attributes('datetime'), '2026-11-18T21:20:01Z')
  assert.doesNotMatch(area().text(), /SYNTHETIC|queued_batches|not-a-known-state|not-a-valid-receipt|contradictory-count/)
  assert.deepEqual(calls.filter(c => c.path === endpoint).map(c => c.params), [{ user_id: 9 }])
  await w.get('#extension-log-user').setValue('10'); await settle()
  assert.ok(!area().text().includes(known))
  await by(w, 'device-status').trigger('click'); await settle()
  assert.match(area().text(), /状态未知/)
  assert.doesNotMatch(area().text(), /未产生|上传失败|待上传/)
  await w.get('#extension-log-user').setValue('11')
  await by(w, 'device-status').trigger('click'); await settle()
  assert.match(area().text(), /状态未知/)
  assert.doesNotMatch(area().text(), /not-a-known-state/)
  await w.get('#extension-log-user').setValue('12')
  await by(w, 'device-status').trigger('click'); await settle()
  assert.match(area().get('[role="alert"]').text(), /状态未知.*读取失败/)
})

test('stale diagnostic device responses disappear on a filter or privilege change', async () => {
  const endpoint = receipts + '/device-status'
  const known = 'h:' + 'b'.repeat(64)
  const old = deferred(), next = deferred()
  defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }
  respond = c => c.path !== endpoint ? status({ entries: [], next_cursor: '' }) : (c.params.user_id === 9 ? old.promise : next.promise)
  const w = await open()
  const input = w.get('#extension-log-user')
  await input.setValue('9')
  await by(w, 'device-status').trigger('click'); await settle()
  await input.setValue('10')
  await by(w, 'device-status').trigger('click'); await settle()
  const reply = status({ devices: [{ device_id: known, state: 'received', receipt_count: 1, last_received_at: '2026-11-18T21:20:01Z' }] })
  old.resolve(reply); await settle()
  assert.ok(!w.text().includes(known))
  user.setStoredCurrentUser(member); await settle()
  next.resolve(reply); await settle()
  assert.equal(w.find('[data-device-status]').exists(), false)
  assert.ok(!w.text().includes(known))
})

test('zero limits and decimal storage units survive save and reload, including the legacy GB form', async () => {
  defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }
  respond = c => c.path === receipts ? status({ entries: [] }) : status(c.data)
  const w = await open()
  const days = w.get('#extension-log-retention'), size = w.get('#extension-log-size'), unit = w.get('#extension-log-unit')
  assert.equal(unit.element.value, 'GB')
  for (const [daysValue, sizeValue, sizeUnit] of [[0,0,'TB'], [0,500,'KB'], [365,12,'MB'], [30,2,'TB']]) {
    await days.setValue(String(daysValue)); await size.setValue(String(sizeValue)); await unit.setValue(sizeUnit)
    assert.equal(by(w, 'save').element.disabled, false)
    await w.get('form[aria-label="回传与保留设置"]').trigger('submit'); await settle()
    assert.deepEqual(calls.filter(c => c.method === 'put').at(-1).data, { enabled: true, retention_days: daysValue, max_size: sizeValue, max_unit: sizeUnit })
    assert.equal(unit.element.value, sizeUnit)
    assert.equal(by(w, 'save').element.disabled, true)
  }
  await size.setValue(''); assert.equal(by(w, 'save').element.disabled, true)
})

test('unavailable receipts identify storage issues without showing internal error text', async () => {
  defaultPolicy = { enabled: true, retention_days: 0, max_size: 0, max_unit: 'KB' }
  respond = () => status({ code: 'diagnostic_unavailable', reason: 'storage', message: 'PRIVATE_DIR' }, 503)
  const w = await open()
  assert.match(w.text(), /诊断存储/)
  assert.doesNotMatch(w.text(), /PRIVATE_DIR|暂无客户端诊断日志/)
  respond = () => status({ code: 'diagnostic_unavailable', reason: 'root_permissions', path: 'PRIVATE_DIR' }, 503)
  await by(w, 'refresh').trigger('click'); await settle()
  assert.match(w.text(), /日志根目录.*核对挂载目录和属主.*写权限后刷新日志/)
  assert.doesNotMatch(w.text(), /Docker Desktop|0777/)
  assert.doesNotMatch(w.text(), /回执库格式|PRIVATE_DIR|暂无客户端诊断日志|专用卷|compose\.windows/)
  respond = () => status({ entries: [event('sync.success')] })
  await by(w, 'refresh').trigger('click'); await settle()
  assert.match(w.get('tbody').text(), /同步成功/)
  assert.doesNotMatch(w.text(), /Docker Desktop|暂时不可用/)
})

test('partial preview shows classified events and blocks incomplete exports until a clean refresh', async () => {
  defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }
  respond = () => status({ entries: [event('sync.success')], incomplete: true })
  const w = await open()
  assert.match(w.get('tbody').text(), /同步成功/)
  assert.match(w.text(), /部分历史日志损坏/)
  assert.equal(by(w, 'export').element.disabled, true)
  respond = () => status({ entries: [] })
  await by(w, 'refresh').trigger('click'); await settle()
  assert.doesNotMatch(w.text(), /部分历史日志损坏/)
  assert.equal(by(w, 'export').element.disabled, false)
})

test('a tiny capacity displays the saved limit and explains when the proof index cannot fit', async () => {
  defaultPolicy = { enabled: true, retention_days: 0, max_gb: 0 }
  respond = c => c.path === receipts ? status({ entries: [] }) : status({ code: 'diagnostic_capacity', policy: c.data }, 409)
  const w = await open()
  await w.get('#extension-log-unit').setValue('KB')
  await w.get('#extension-log-size').setValue('1')
  await w.get('form[aria-label="回传与保留设置"]').trigger('submit'); await settle()
  assert.match(w.text(), /容量不足以保留回执索引/)
  assert.equal(by(w, 'save').element.disabled, true)
})
