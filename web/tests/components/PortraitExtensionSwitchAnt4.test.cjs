const { test, afterEach, after } = require('node:test')
const assert = require('node:assert/strict')
require('../helpers/vue-dom.cjs')
const { mount, flushPromises, config } = require('@vue/test-utils')
const { nextTick } = require('vue')
const axios = require('axios')
const { registerConsoleUI } = require('../../src/registerUI.js')
const user = require('../../src/utils/currentUser.js')
for (const name of ['ConsolePageHeading', 'ConsolePanel', 'ConsoleSummaryGrid', 'ConsoleTableShell']) delete config.global.components[name]

const admin = { id: 1, role: 'admin', status: 'enabled' }
const requests = []
const original = axios.defaults.adapter
axios.defaults.adapter = config => new Promise(resolve => {
  requests.push({ url: config.url, finish: (data, status = 200) => resolve({ config, data, status, headers: {} }) })
})
const Portrait = require('../../src/pages/UserPortrait/index.vue')
const Dialog = require('../../src/components/UserPortraitDialog.vue')
const when = '2026-12-13T22:03:04.987654321Z'
const report = enabled => ({ enabled, receivedAt: when })
const single = (id, extensionSwitch) => ({ scope: 'user', targetUserId: id, base: { userId: id, username: 'demo-' + id }, extensionSwitch })
const hours = () => Array.from({ length: 24 }, (_, hour) => ({ hour, devices: 0 }))
const overall = extensionSwitchTotals => ({ scope: 'overall', targetUserId: 0, totals: { userCount: 1 }, extensionSwitchTotals })
const latest = '[data-extension-latest]'
const overview = '[data-extension-overview]'
let wrapper
function open(props = {}, Component = Portrait, viewer = admin) {
  user.setStoredCurrentUser(viewer)
  wrapper = mount(Component, { props, attachTo: document.body, global: { plugins: [registerConsoleUI], stubs: { PortraitChart: true } } })
  return wrapper
}
async function settle() { await flushPromises(); await nextTick() }
async function complete(data, status) {
  await settle()
  requests.at(-1).finish(data, status)
  await settle()
}
afterEach(async () => {
  wrapper?.unmount()
  user.clearStoredCurrentUser()
  requests.length = 0
  await settle()
  document.body.replaceChildren()
})
after(() => { axios.defaults.adapter = original })

test('archived-user dialog shows the latest associated device report in Beijing time, with no aggregate or event details', async () => {
  const w = open({ user: { id: 7, username: 'archived' } }, Dialog)
  await w.get('button').trigger('click')
  await complete({ ...single(7, { ...report(false), deviceId: 'PRIVATE_DEVICE' }), extensionSwitchTotals: { enabled: 11111 } })
  assert.deepEqual(requests.map(r => r.url), ['/api/admin/users/7/portrait'])
  const modal = document.querySelector('.ant-modal')
  const row = modal.querySelector(latest)
  assert.ok(row)
  assert.match(row.textContent, /最近一次上报.*已关闭/)
  assert.match(row.textContent, /服务端接收时间.*北京时间.*2026-12-14 06:03:04/)
  assert.equal(row.querySelector('time').getAttribute('datetime'), when)
  assert.doesNotMatch(modal.textContent, /PRIVATE_DEVICE|11,111|开启时段/)
  assert.equal(modal.querySelector(overview), null)
  user.setStoredCurrentUser({ ...admin, id: 9 })
  await settle()
  assert.equal(document.querySelector(latest), null)
})

test('single portraits distinguish never reported from invalid or unavailable and do not retain failed reads', async () => {
  const w = open({ userId: 7, embedded: true })
  await complete(single(7, report(true)))
  assert.match(w.get(latest).text(), /已开启/)
  for (const record of [null, undefined, { ...report(false), enabled: 'false' }, { enabled: 1, receivedAt: when },
    { enabled: false, receivedAt: '2026-02-30T00:00:00Z' }, { enabled: true, receivedAt: 'PRIVATE_DATE' }, { enabled: true, receivedAt: 0 }]) {
    await w.get('button').trigger('click')
    await complete(single(7, record))
    const row = w.get(latest)
    assert.match(row.text(), record == null ? /未上报/ : /无法确认/)
    assert.doesNotMatch(row.text(), /已关闭|已开启|PRIVATE_DATE|Invalid Date/)
    assert.equal(row.find('time').exists(), false)
  }
  for (const unavailable of [true, 'false']) {
    await w.get('button').trigger('click')
    await complete({ ...single(7, report(false)), extensionSwitchUnavailable: unavailable })
    assert.match(w.text(), /demo-7/)
    assert.match(w.get(latest).text(), /无法确认/)
    assert.doesNotMatch(w.get(latest).text(), /已关闭|未上报|2026/)
  }
  await w.get('button').trigger('click')
  await complete(single(7, report(false)), 404)
  assert.equal(w.find(latest).exists(), false)
  assert.match(w.text(), /获取用户画像失败/)
})

test('late replies cannot cross target, admin, scope or access changes', async () => {
  const w = open({ userId: 4, embedded: true })
  await settle()
  const oldTarget = requests.at(-1)
  await w.setProps({ userId: 8 })
  await settle()
  const oldAdmin = requests.at(-1)
  user.setStoredCurrentUser({ ...admin, id: 5 })
  await complete(single(8, report(false)))
  oldTarget.finish(single(4, report(true)))
  oldAdmin.finish(single(8, report(true)))
  await settle()
  assert.match(w.get(latest).text(), /已关闭/)
  for (const response of [single(4, report(true)), { ...single(8, report(true)), base: {userId: 4} }, overall({})]) {
    await w.get('button').trigger('click')
    await complete(response)
    assert.equal(w.find(latest).exists(), false)
    assert.equal(w.find(overview).exists(), false)
  }
  await w.get('button').trigger('click')
  await settle()
  const reads = requests.length
  user.setStoredCurrentUser({ ...admin, role: 'user' })
  await complete(single(8, report(true)))
  assert.equal(requests.length, reads)
  assert.match(w.text(), /仅管理员可见/)
  assert.equal(w.find(latest).exists(), false)
})

test('overview shows the latest device counts and every tied peak from the 24 Beijing hours, independent of user counts', async () => {
  const w = open()
  const sample = hours()
  sample[9].devices = 15
  sample[12].devices = 1
  sample[23].devices = 15
  await complete({ ...overall({ enabled: 1234, disabled: 0, unknown: null, days: 30, hours: sample.reverse() }), extensionSwitch: report(true) })
  assert.deepEqual(requests.map(r => r.url), ['/api/admin/portrait/overview'])
  assert.equal(w.find(latest).exists(), false)
  const view = w.get(overview)
  assert.match(view.text(), /未上报设备数无法统计/)
  assert.match(view.text(), /已开启.*1,234.*已关闭.*0/)
  assert.equal(view.findAll('.ant-statistic').length, 2)
  assert.match(view.text(), /09:00[–—-]10:00.*23:00[–—-]24:00.*15 台/)
  assert.doesNotMatch(view.text(), /在线|用户数|账号数/)
  const chart = view.getComponent({ name: 'PortraitChart' })
  assert.match(chart.props('title'), /30.*开启.*北京时间/)
  assert.match(chart.props('hint'), /同一设备.*同一时段.*一次/)
  const option = chart.props('options')
  assert.equal(option.series[0].name, '开启设备数')
  assert.equal(option.xAxis.data.length, 24)
  assert.equal(option.xAxis.data[9], '09:00')
  assert.deepEqual(option.series[0].data, sample.reverse().map(x => x.devices))
})

test('overview never infers missing data, uses device counts only and omits peaks for empty or malformed hours', async () => {
  const w = open()
  const counts = { enabled: 0, disabled: 2, unknown: 3, days: 30 }
  await complete(overall({ ...counts, hours: hours() }))
  assert.match(w.get(overview).text(), /已开启.*0.*已关闭.*2.*未上报.*3/)
  assert.match(w.get(overview).text(), /暂无开启记录/)
  assert.doesNotMatch(w.get(overview).text(), /最集中/)
  await w.get('button').trigger('click')
  await complete(overall({ ...counts, hours: hours().map(row => ({ ...row, devices: 4 })) }))
  assert.match(w.get(overview).text(), /全天 24 个时段并列.*各 4 台/)
  for (const patch of [{ days: 7 }, { hours: [] }, { hours: [{hour:0,devices:40}, ...hours().slice(0,23)] },
    { hours: [{hour:0,devices:'70'}, ...hours().slice(1)] }, { hours: [{hour:24,devices:100}, ...hours().slice(1)] }]) {
    await w.get('button').trigger('click')
    await complete(overall({ ...counts, hours: hours(), ...patch }))
    const view = w.get(overview)
    assert.doesNotMatch(view.text(), /最集中|暂无开启记录/)
    assert.equal(view.findComponent({name:'PortraitChart'}).exists(), false)
  }
  for (const invalid of [null, { ...counts, enabled: '0' }, { ...counts, disabled: -2 }, { ...counts, unknown: 1.2 }]) {
    await w.get('button').trigger('click')
    await complete(overall(invalid))
    assert.match(w.get(overview).text(), /暂无.*统计/)
    assert.doesNotMatch(w.get(overview).text(), /最集中|已开启|已关闭/)
  }
  await w.get('button').trigger('click')
  await complete(overall(counts), 404)
  assert.equal(w.find(overview).exists(), false)
  assert.match(w.text(), /获取整体用户画像失败/)
})

test('history selector changes only the 24-hour distribution and peaks, not current device counts', async () => {
  const w = open()
  const recent = hours(), all = hours()
  recent[6].devices = 2
  all[6].devices = 8
  all[9].devices = 11
  all[19].devices = 11
  const data = { enabled: 1, disabled: 0, unknown: null, days: 30, hours: recent, allHours: all }
  await complete(overall(data))
  const view = w.get(overview)
  const group = view.get('[role="radiogroup"][aria-label="扩展开启时段统计范围"]')
  const range = value => group.get('input[value="' + value + '"]')
  const bars = () => view.getComponent({ name: 'PortraitChart' }).props('options').series[0].data
  const summary = view.get('.extension-counts').text()
  assert.match(view.text(), /仍绑定/)
  assert.match(view.text(), /已解绑设备仅计入脱敏后的历史时段统计/)
  assert.equal(range('recent').element.checked, true)
  assert.match(view.get('.extension-peak').text(), /06:00–07:00.*2 台/)
  assert.deepEqual(bars(), recent.map(row => row.devices))
  await range('all').setValue()
  assert.equal(range('all').element.checked, true)
  assert.match(view.getComponent({name:'PortraitChart'}).props('title'), /全部历史/)
  assert.match(view.get('.extension-peak').text(), /09:00–10:00.*19:00–20:00.*各 11 台/)
  assert.deepEqual(bars(), all.map(row => row.devices))
  assert.equal(view.get('.extension-counts').text(), summary)
  await range('recent').setValue()
  assert.deepEqual(bars(), recent.map(row => row.devices))
  assert.equal(requests.length, 1)
  await range('all').setValue()
  user.setStoredCurrentUser({ ...admin, id: 12 })
  await complete(overall(data))
  assert.equal(w.get(overview).get('input[value="recent"]').element.checked, true)
})

test('all-time retained activations remain available after unbinding and never fall back to the 30-day data', async () => {
  const w = open()
  const data = { enabled: 0, disabled: 0, unknown: null, days: 30, hours: hours() }
  const historical = hours()
  historical[16].devices = 13
  await complete(overall({ ...data, allHours: historical }))
  const view = w.get(overview)
  assert.match(view.text(), /近 30 天暂无开启记录/)
  await view.get('input[value="all"]').setValue()
  assert.match(view.text(), /16:00–17:00.*13 台/)
  assert.match(view.text(), /已开启设备数0.*已关闭设备数0/)
  for (const allHours of [undefined, null, [], [historical[0], ...historical.slice(0,23)]]) {
    await w.get('button').trigger('click')
    await complete(overall({ ...data, allHours }))
    assert.equal(view.get('input[value="all"]').element.disabled, true)
    assert.equal(view.get('input[value="recent"]').element.checked, true)
    assert.doesNotMatch(view.text(), /最集中|13 台/)
  }
})
