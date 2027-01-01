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
const logsPath = base + '/run-logs'
const policyPath = base + '/settings'
const launch1 = '11111111-2222-4333-8444-555555555555'
const launch2 = '21111111-2222-4333-8444-555555555555'
const launch3 = '31111111-2222-4333-8444-555555555555'
const full1 = '2026-12-25T09:00:00.000Z [info] [start] Native host started\n2026-12-25T09:00:01.000Z [info] [session] first full line\n2026-12-25T09:01:00.000Z [info] [stop] client-exit\n'
const full2 = '2026-12-25T09:02:00.000Z [info] [start] Second run\n2026-12-25T09:02:01.000Z [warn] [session] second full line\n'
const full3 = '2026-12-25T09:03:00.000Z [info] [start] Third run\n'
const entry1 = { id: 1, user_id: 9, username: 'admin', mode: 'native_exam', device_id: 'h:' + 'a'.repeat(64), launch_id: launch1,
  version: '6.3.0', bytes: Buffer.byteLength(full1), lines: 3, truncated: false, started_at: '2026-12-25T09:00:00Z', received_at: '2026-12-25T09:01:01Z' }
const entry2 = { ...entry1, id: 2, launch_id: launch2, bytes: Buffer.byteLength(full2), lines: 2, received_at: '2026-12-25T09:02:01Z', started_at: '2026-12-25T09:02:00Z' }
const entry3 = { ...entry1, id: 3, launch_id: launch3, bytes: Buffer.byteLength(full3), lines: 1, received_at: '2026-12-25T09:03:01Z', started_at: '2026-12-25T09:03:00Z' }
const status = (data, code = 200) => ({ status: code, data })
let calls = [], respond, defaultPolicy
const mounted = []
axios.defaults.adapter = async config => {
  const record = { path: config.url, method: config.method, params: config.params, data: config.data ? JSON.parse(config.data) : null }
  calls.push(record)
  let r
  if (config.url === '/api/user/review-rebate/availability') r = status({ enabled: false })
  else if (config.url === policyPath && config.method === 'get' && defaultPolicy) r = status(defaultPolicy)
  else r = await respond(record)
  return { ...r, headers: {}, config, request: { memoryOnly: true } }
}
const Page = require('../../src/pages/ExtensionLogs/index.vue')
const Sider = require('../../src/components/SiderMenu/index.vue')
const settle = async () => { await nextTick(); await flushPromises(); await nextTick(); await flushPromises(); await nextTick() }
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
const by = (w, key) => w.get('[data-action="' + key + '"]')
const logRows = w => w.findAll('[data-run-log-id]')
const logText = w => w.get('[data-run-log-text]').element.textContent
const setResponse = (overrides = {}) => {
  respond = async c => {
    if (c.path === logsPath) return overrides.list ? await overrides.list(c) : status({ entries: [entry2, entry1], next_cursor: '' })
    if (c.path === logsPath + '/1') return overrides.detail1 ? await overrides.detail1(c) : status({ ...entry1, text: full1 })
    if (c.path === logsPath + '/2') return overrides.detail2 ? await overrides.detail2(c) : status({ ...entry2, text: full2 })
    if (c.path === logsPath + '/3') return overrides.detail3 ? await overrides.detail3(c) : status({ ...entry3, text: full3 })
    if (c.path === policyPath && c.method === 'put') return status({ ...defaultPolicy, ...c.data })
    throw new Error('unexpected request ' + c.method + ' ' + c.path)
  }
}
afterEach(async () => {
  for (const x of mounted.splice(0)) { x.wrapper.unmount(); x.history.destroy() }
  user.clearStoredCurrentUser(); message.destroy(); document.body.replaceChildren()
  calls = []; respond = null; defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }; await settle()
})

test('管理员打开诊断页看到完整日志且最新一条自动展开全文', async () => {
  defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }
  setResponse()
  const w = await open()
  assert.equal(w.get('h1').text(), '客户端诊断日志')
  assert.match(w.text(), /完整版客户端日志/)
  assert.match(w.text(), /客户端不上传页面正文、请求内容或凭据/)
  assert.doesNotMatch(w.text(), /诊断事件表格|全部诊断/)
  assert.equal(logRows(w).length, 2)
  assert.match(logRows(w)[0].text(), /admin（用户id：9）/)
  assert.match(logRows(w)[0].text(), /原生考试运行/)
  assert.match(logRows(w)[0].text(), /6\.3\.0/)
  assert.match(logRows(w)[0].text(), /2 行 · \d+ 字节/)
  const body = logText(w)
  assert.equal(body, full2)
  assert.match(w.text(), /本次运行完整日志/)
  assert.match(w.text(), /admin（用户id：9）/)
  assert.deepEqual(calls.filter(c => c.path === logsPath).map(c => c.params), [{ limit: 50 }])
  assert.equal(calls.filter(c => c.path === logsPath + '/2').length, 1)
  assert.equal(calls.some(c => c.path.startsWith(base + '/receipts') || c.path === base), false, '旧回执事件接口不再被诊断页请求')
})

test('多浏览器日志在设备 ID 后单独显示浏览器 UUID', async () => {
  defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }
  const browserUuid = '22222222-3333-4444-8555-666666666666'
  const browserEntry = { ...entry3, id: 4, mode: 'native_browser', browser_id: browserUuid,
    device_id: 'h:' + 'b'.repeat(64), bytes: Buffer.byteLength(full3), truncated: false }
  respond = async c => {
    if (c.path === logsPath) return status({ entries: [browserEntry], next_cursor: '' })
    if (c.path === logsPath + '/4') return status({ ...browserEntry, text: full3 })
    throw new Error('unexpected request ' + c.method + ' ' + c.path)
  }
  const w = await open()
  const headers = w.findAll('thead th').map(th => th.text())
  const deviceAt = headers.indexOf('设备 ID')
  assert.ok(deviceAt >= 0)
  assert.equal(headers[deviceAt + 1], '浏览器 UUID')
  const cells = logRows(w)[0].findAll('td')
  assert.equal(cells[deviceAt + 1].get('.browser-uuid').text(), browserUuid)
  assert.match(logRows(w)[0].text(), /原生浏览器运行/)
  assert.equal(logText(w), full3)
})

test('筛选沿用用户、设备、方式和启动 ID，并自动展开新结果的第一条完整日志', async () => {
  defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }
  const filter = { user_id: 37, device_id: 'device-x', mode: 'native_exam', launch_id: launch2 }
  setResponse({ list: c => c.params.user_id === 37 ? status({ entries: [entry2], next_cursor: '' }) : status({ entries: [entry2, entry1], next_cursor: '' }) })
  const w = await open()
  assert.equal(logText(w), full2)
  await w.get('#extension-log-user').setValue('37')
  await w.get('#extension-log-device').setValue('device-x')
  await w.get('#extension-log-mode').setValue('native_exam')
  await w.get('#extension-log-launch').setValue(launch2)
  await w.get('form[aria-label="完整日志筛选"]').trigger('submit'); await settle()
  assert.deepEqual(calls.filter(c => c.path === logsPath).at(-1).params, { limit: 50, ...filter })
  assert.equal(logRows(w).length, 1)
  assert.equal(logRows(w)[0].get('[data-action="view-run-log"]').text(), '收起完整日志')
  assert.equal(logText(w), full2)
  await by(w, 'clear-filter').trigger('click'); await settle()
  assert.deepEqual(calls.filter(c => c.path === logsPath).at(-1).params, { limit: 50 })
  assert.equal(w.find('#extension-log-user').element.value, '')
})

test('筛选校验不合法用户 ID 或启动 ID 时不发请求', async () => {
  defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }
  setResponse()
  const w = await open()
  const before = calls.filter(c => c.path === logsPath).length
  await w.get('#extension-log-user').setValue('0')
  assert.match(w.text(), /用户 ID 必须是有效正整数/)
  assert.equal(by(w, 'filter').element.disabled, true)
  await w.get('form[aria-label="完整日志筛选"]').trigger('submit'); await settle()
  assert.equal(calls.filter(c => c.path === logsPath).length, before)
  await w.get('#extension-log-user').setValue('9')
  await w.get('#extension-log-launch').setValue('not-uuid')
  assert.match(w.text(), /启动 ID 必须是完整的 UUID/)
  assert.equal(by(w, 'filter').element.disabled, true)
})

test('切换到另一条运行显示其完整正文，再次点击收起，再点重新读取', async () => {
  defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }
  setResponse()
  const w = await open()
  assert.equal(logText(w), full2)
  await logRows(w)[1].get('[data-action="view-run-log"]').trigger('click'); await settle()
  assert.equal(logText(w), full1)
  assert.equal(logRows(w)[0].get('[data-action="view-run-log"]').text(), '查看完整日志')
  assert.equal(logRows(w)[1].get('[data-action="view-run-log"]').text(), '收起完整日志')
  await logRows(w)[1].get('[data-action="view-run-log"]').trigger('click'); await settle()
  assert.equal(w.find('[data-run-log-text]').exists(), false)
  assert.doesNotMatch(w.text(), /本次运行完整日志/)
  await logRows(w)[1].get('[data-action="view-run-log"]').trigger('click'); await settle()
  assert.equal(logText(w), full1)
  assert.equal(calls.filter(c => c.path === logsPath + '/1').length, 2)
})

test('完整日志读取失败显示声明和重试，重试成功后展示全文', async () => {
  defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }
  let fail = true
  setResponse({ detail2: () => fail ? status({ code: 'unavailable' }, 503) : status({ ...entry2, text: full2 }) })
  const w = await open()
  assert.match(w.text(), /完整客户端日志读取失败，请重试/)
  assert.equal(w.find('[data-run-log-text]').exists(), false)
  fail = false
  await by(w, 'retry-run-log').trigger('click'); await settle()
  assert.equal(logText(w), full2)
  assert.doesNotMatch(w.text(), /完整客户端日志读取失败/)
})

test('查看更多运行日志追加下一页，不替换当前展开的完整日志', async () => {
  defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }
  setResponse({ list: c => c.params.cursor === '2' ? status({ entries: [entry3], next_cursor: '' }) : status({ entries: [entry2, entry1], next_cursor: '2' }) })
  const w = await open()
  assert.equal(logText(w), full2)
  await by(w, 'more-run-logs').trigger('click'); await settle()
  assert.equal(logRows(w).length, 3)
  assert.deepEqual(calls.filter(c => c.path === logsPath).at(-1).params, { limit: 50, cursor: '2' })
  assert.equal(logText(w), full2)
  assert.match(logRows(w)[2].text(), new RegExp(launch3))
})

test('追加失败保留当前日志与游标，重试成功后移除旧错误', async () => {
  defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }
  let attempts = 0
  setResponse({ list: c => {
    if (!c.params.cursor) return status({ entries: [entry2], next_cursor: 'older' })
    if (++attempts === 1) return status({ message: 'unavailable' }, 503)
    return status({ entries: [entry1], next_cursor: '' })
  } })
  const w = await open()
  await by(w, 'more-run-logs').trigger('click'); await settle()
  assert.match(w.text(), /完整客户端日志读取失败/)
  assert.equal(logRows(w).length, 1)
  assert.equal(logText(w), full2)
  await by(w, 'more-run-logs').trigger('click'); await settle()
  assert.deepEqual(calls.filter(c => c.params?.cursor).map(c => c.params.cursor), ['older', 'older'])
  assert.equal(logRows(w).length, 2)
  assert.equal(logText(w), full2)
  assert.doesNotMatch(w.text(), /完整客户端日志读取失败/)
})

test('刷新日志保留未保存的设置，包括无效草稿，干净表单仍同步最新设置', async () => {
  defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }
  setResponse()
  const w = await open()
  const days = w.get('#extension-log-retention')
  defaultPolicy = { ...defaultPolicy, retention_days: 9 }
  await by(w, 'refresh').trigger('click'); await settle()
  assert.equal(days.element.value, '9')
  for (const value of ['14', '']) {
    await days.setValue(value)
    await by(w, 'refresh').trigger('click'); await settle()
    assert.equal(days.element.value, value)
    assert.equal(by(w, 'save').element.disabled, value === '')
  }
  assert.equal(calls.filter(c => c.path === logsPath).length, 4)
  assert.equal(calls.some(c => c.method !== 'get'), false)
})

test('刷新期间输入或提交的新设置不会被较早发起的读取覆盖', async () => {
  defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }
  setResponse()
  const w = await open()
  const days = w.get('#extension-log-retention')
  const previous = defaultPolicy
  defaultPolicy = null
  const normalResponse = respond
  let finish
  respond = c => {
    if (c.path !== policyPath) return normalResponse(c)
    if (c.method === 'put') return status(c.data)
    return new Promise(resolve => { finish = () => resolve(status(previous)) })
  }
  await by(w, 'refresh').trigger('click'); await settle()
  await days.setValue('14')
  finish(); await settle()
  assert.equal(days.element.value, '14')
  await days.setValue('7')
  await by(w, 'refresh').trigger('click'); await settle()
  await days.setValue('15')
  await w.get('form[aria-label="回传与保留设置"]').trigger('submit'); await settle()
  assert.equal(calls.filter(c => c.method === 'put').length, 1)
  finish(); await settle()
  assert.equal(days.element.value, '15')
  assert.equal(by(w, 'save').element.disabled, true)
  assert.match(w.text(), /设置已保存/)
})

test('截断日志在正文上方明确提示且仍显示服务端提供的全部文本', async () => {
  defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }
  const truncated = { ...entry2, truncated: true }
  respond = c => {
    if (c.path === logsPath) return status({ entries: [truncated], next_cursor: '' })
    if (c.path === logsPath + '/2') return status({ ...truncated, text: full2 })
    if (c.path === policyPath) return status(defaultPolicy)
    throw new Error('unexpected request ' + c.path)
  }
  const w = await open()
  assert.match(w.text(), /达到客户端内存缓冲上限，只保留了前面的部分/)
  assert.equal(logText(w), full2)
  assert.match(logRows(w)[0].text(), /已截断（仅保留缓冲内日志）/)
})

test('运行中周期快照明确标注为当前进度且不冒充已完整收尾', async () => {
  defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }
  const live = { ...entry2, id: 6, in_progress: true, lines: 3, bytes: Buffer.byteLength(full1) }
  respond = c => {
    if (c.path === logsPath) return status({ entries: [live], next_cursor: '' })
    if (c.path === logsPath + '/6') return status({ ...live, text: full1 })
    throw new Error('unexpected request ' + c.method + ' ' + c.path)
  }
  const w = await open()
  assert.equal(logText(w), full1)
  assert.match(logRows(w)[0].text(), /接收中或未完成收尾（当前进度）/)
  assert.match(w.text(), /最终日志尚未确认完成，当前显示服务器收到的最后一份进度快照/)
  assert.doesNotMatch(logRows(w)[0].text(), /已截断|（完整）/)
})

test('普通用户不能读取完整诊断日志，也不再显示旧诊断事件入口', async () => {
  defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }
  setResponse()
  const w = await open(member)
  assert.match(w.text(), /仅当前有效的管理员账号可查看客户端诊断日志/)
  assert.equal(calls.filter(c => c.path.startsWith(base)).length, 0)
  assert.doesNotMatch(w.text(), /完整客户端日志表格/)
})

test('回传与保留设置仍可读取并保存', async () => {
  defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }
  setResponse()
  const w = await open()
  assert.equal(w.get('#extension-log-enabled').element.checked, true)
  await w.get('#extension-log-enabled').setValue(false)
  await w.get('#extension-log-retention').setValue('3')
  await w.get('#extension-log-size').setValue('2')
  await w.get('form[aria-label="回传与保留设置"]').trigger('submit'); await settle()
  assert.deepEqual(calls.filter(c => c.path === policyPath && c.method === 'put').map(c => c.data),
    [{ enabled: false, retention_days: 3, max_gb: 2 }])
  assert.match(w.text(), /设置已保存/)
})

test('离开页面后迟到响应不再填充日志或正文', async () => {
  defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }
  let resolveList
  setResponse({ list: () => new Promise(resolve => { resolveList = resolve }) })
  const w = await open()
  w.unmount(); mounted.splice(0)
  resolveList(status({ entries: [entry2, entry1], next_cursor: '' })); await settle()
  assert.equal(calls.some(c => c.path === logsPath + '/2'), false)
})

test('中文诊断日志统计错误警告与崩溃线索，并支持按级别和关键词筛选及重置视图', async () => {
  defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }
  const crashLog = [
    '2026-12-31T10:00:00.000Z [信息] [启动] 原生考试宿主启动：宿主PID=1234',
    '2026-12-31T10:00:01.000Z [信息] [快捷键] 页面收到「按住显示面板」按下，已切换为显示面板',
    '2026-12-31T10:00:02.000Z [警告] [搜题答题] 普通搜题失败：结果数=0，耗时=3000ms，说明=题库请求超时',
    '2026-12-31T10:00:03.000Z [错误] [进程崩溃] 托管客户端疑似崩溃或异常退出：客户端PID=5678，主进程退出码=0xC0000005（访问违例崩溃）'
  ].join('\n') + '\n'
  const crashEntry = { ...entry2, id: 9, bytes: Buffer.byteLength(crashLog), lines: 4 }
  respond = async c => {
    if (c.path === logsPath) return status({ entries: [crashEntry], next_cursor: '' })
    if (c.path === logsPath + '/9') return status({ ...crashEntry, text: crashLog })
    throw new Error('unexpected request ' + c.method + ' ' + c.path)
  }
  const w = await open()
  // 默认视图原样保留完整日志文本
  assert.equal(logText(w), crashLog)
  assert.match(w.get('[data-run-log-stats]').text(), /共 4 行/)
  assert.match(w.get('[data-run-log-stats]').text(), /错误 1/)
  assert.match(w.get('[data-run-log-stats]').text(), /警告 1/)
  assert.match(w.get('[data-run-log-crash-badge]').text(), /检测到崩溃\/闪退线索 1 条/)

  // 仅错误与崩溃
  await w.get('[data-log-level-filter]').setValue('error'); await settle()
  assert.match(logText(w), /进程崩溃/)
  assert.doesNotMatch(logText(w), /普通搜题失败/)
  assert.match(w.get('[data-run-log-filter-status]').text(), /显示 1 \/ 4 行/)

  // 警告与错误 + 关键词筛选
  await w.get('[data-log-level-filter]').setValue('warn_error')
  await w.get('[data-log-keyword-filter]').setValue('搜题'); await settle()
  assert.match(logText(w), /普通搜题失败/)
  assert.doesNotMatch(logText(w), /进程崩溃/)

  // 重置视图恢复原始完整日志
  await by(w, 'reset-log-view').trigger('click'); await settle()
  assert.equal(logText(w), crashLog)
  assert.equal(w.find('[data-run-log-filter-status]').exists(), false)
})

test('日志页顶部突出展示退出归因，清晰区分第三方客户端先退与宿主因租约失效主动终止', async () => {
  defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }
  const clientCrashLog = [
    '2026-12-31T11:00:00.000Z [信息] [启动] 原生考试宿主启动：宿主PID=1234',
    '2026-12-31T11:00:05.000Z [错误] [进程崩溃] 检测到托管考试客户端异常退出/闪退：退出归因=第三方考试客户端自行异常闪退/崩溃导致整体退出，客户端PID=5678，主进程退出码=0xC0000005（访问违例崩溃），退出前最近关键错误=[页面会话] CDP 连接断开（距结束120ms）',
    '2026-12-31T11:00:05.100Z [信息] [汇总] 运行结束汇总：结果=成功，退出归因=第三方考试客户端自行异常闪退/崩溃导致整体退出，宿主退出码=0',
    '2026-12-31T11:00:05.200Z [信息] [结束] 运行结束：托管考试客户端已退出，退出归因=第三方考试客户端自行异常闪退/崩溃导致整体退出，停止代码=client-exit'
  ].join('\n') + '\n'
  const leaseLostLog = [
    '2026-12-31T11:05:00.000Z [信息] [启动] 原生考试宿主启动：宿主PID=2234',
    '2026-12-31T11:05:30.000Z [错误] [脚本会话] 脚本租约或心跳已失效，宿主主动停止运行并即将关闭托管客户端：退出归因=脚本租约或心跳失效导致宿主主动终止并关闭客户端(非客户端先退)，失效原因=心跳接口返回异常HTTP状态(令牌失效/被撤销/服务端异常)，HTTP状态=403，客户端PID=6678(当前仍存活)',
    '2026-12-31T11:05:30.100Z [错误] [结束] 运行结束：脚本租约或心跳失效导致宿主主动终止，退出归因=脚本租约或心跳失效导致宿主主动终止并关闭客户端(非客户端先退)，停止代码=script-lease-lost'
  ].join('\n') + '\n'
  const eCrash = { ...entry1, id: 11, bytes: Buffer.byteLength(clientCrashLog), lines: 4 }
  const eLease = { ...entry2, id: 12, bytes: Buffer.byteLength(leaseLostLog), lines: 3 }
  respond = async c => {
    if (c.path === logsPath) return status({ entries: [eLease, eCrash], next_cursor: '' })
    if (c.path === logsPath + '/12') return status({ ...eLease, text: leaseLostLog })
    if (c.path === logsPath + '/11') return status({ ...eCrash, text: clientCrashLog })
    throw new Error('unexpected request ' + c.method + ' ' + c.path)
  }
  const w = await open()
  const leaseBanner = w.get('[data-run-log-attribution]')
  assert.equal(leaseBanner.text(), '退出归因：脚本租约或心跳失效导致宿主主动终止并关闭客户端(非客户端先退)')
  assert.equal(leaseBanner.classes().includes('run-log-attribution-danger'), true)
  assert.equal(logText(w), leaseLostLog)

  await logRows(w)[1].get('[data-action="view-run-log"]').trigger('click'); await settle()
  const crashBanner = w.get('[data-run-log-attribution]')
  assert.equal(crashBanner.text(), '退出归因：第三方考试客户端自行异常闪退/崩溃导致整体退出')
  assert.equal(crashBanner.classes().includes('run-log-attribution-danger'), true)
  assert.equal(logText(w), clientCrashLog)
})

test('完整日志支持展示并按辅助设备 SN（aux_device_sn）筛选', async () => {
  defaultPolicy = { enabled: true, retention_days: 7, max_gb: 10 }
  const auxEntry = { ...entry2, id: 21, aux_device_sn: '1A2B3C4D' }
  setResponse({
    list: c => c.params.aux_device_sn === '1A2B3C4D'
      ? status({ entries: [auxEntry], next_cursor: '' })
      : status({ entries: [auxEntry, entry1], next_cursor: '' }),
    detail: () => status({ ...auxEntry, text: full2 }),
  })
  const w = await open()
  assert.equal(w.get('[data-run-log-aux-sn]').text(), '1A2B3C4D')
  await w.get('#extension-log-aux-sn').setValue('1a2b3c4d')
  await w.get('form[aria-label="完整日志筛选"]').trigger('submit'); await settle()
  assert.equal(calls.filter(c => c.path === logsPath).at(-1).params.aux_device_sn, '1A2B3C4D')
  assert.equal(logRows(w).length, 1)
})
