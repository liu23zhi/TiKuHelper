const { test, afterEach } = require('node:test')
const assert = require('node:assert/strict')
const path = require('node:path')
const Module = require('node:module')
const web = process.env.TIKU_WEB_SOURCE || path.resolve(__dirname, '../..')
require(path.join(web, 'tests/helpers/vue-dom.cjs'))
const { mount, flushPromises } = require('@vue/test-utils')
const { nextTick } = require('vue')
const { createRouter, createMemoryHistory } = require('vue-router')
const Antd = require('ant-design-vue')
const user = require(path.join(web, 'src/utils/currentUser.js'))
const apiPath = path.join(web, 'src/api/ServiceStatusApi.js')
let summaryResult
let seriesResult
let wrapper
const calls = []
const AS_OF = '2026-11-27T05:04:30.123Z'
const MINUTE = Math.floor(Date.parse(AS_OF) / 60000)
const seriesAt = (points, extra = {}) => ({ schemaVersion: 1, asOf: AS_OF, searchPoints: points, ...extra })
const api = new Module(apiPath)
api.loaded = true
api.exports = {
  getServiceStatusSummary: () => { calls.push('summary'); return Promise.resolve(summaryResult) },
  getServiceStatusSeries: () => { calls.push('series'); return Promise.resolve(seriesResult) },
}
require.cache[apiPath] = api

const summary = () => ({ status: 200, data: {
  schemaVersion: 1, status: 'healthy', successRate: 1, successRateAvailable: true,
  totalRequests: 3, successRequests: 3, avgLatencyMs: 12, windowMinutes: 5,
  endpoints: { search: { totalRequests: 3, successRequests: 3, avgLatencyMs: 12, samples: 1 } },
} })
async function settle() {
  await nextTick()
  await flushPromises()
  await nextTick()
  await flushPromises()
  await nextTick()
}
async function openPage() {
  user.setStoredCurrentUser({ id: 7302, username: 'status-owner', role: 'user' })
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/service-status', component: { template: '<div />' } }] })
  await router.push('/service-status')
  await router.isReady()
  wrapper = mount(require(path.join(web, 'src/pages/ServiceStatus/index.vue')), { attachTo: document.body, global: { plugins: [Antd, router] } })
  await settle()
}
async function sendPointer(element, type, clientX, pointerType = 'mouse', relatedTarget = null) {
  const event = new MouseEvent(type, { clientX, relatedTarget, bubbles: type === 'pointermove' })
  Object.defineProperty(event, 'pointerType', { value: pointerType })
  element.dispatchEvent(event)
  await nextTick()
}
function inspectableBand() {
  const band = wrapper.get('[data-status-history-band]')
  band.element.getBoundingClientRect = () => ({ left: 10, width: 288, top: 180, bottom: 204 })
  return band
}
afterEach(async () => {
  if (wrapper?.exists()) wrapper.unmount()
  Antd.Modal.destroyAll()
  Antd.message.destroy()
  await settle()
  document.body.replaceChildren()
  calls.length = 0
})

test('status page renders a search-only 24-hour band and supports keyboard inspection', async () => {
  summaryResult = summary()
  seriesResult = { status: 200, data: seriesAt(
    [{ minute: MINUTE, totalRequests: 3, successRequests: 3, avgLatencyMs: 12 }],
    { points: [{ minute: MINUTE, totalRequests: 99, successRequests: 0, avgLatencyMs: 30 }] },
  ) }
  await openPage()
  assert.deepEqual(calls.sort(), ['series', 'summary'])
  assert.ok(wrapper.text().includes('最近 24 小时'))
  const cells = wrapper.findAll('[data-search-history-cell]')
  assert.equal(cells.length, 288)
  assert.equal(cells.at(-1).attributes('data-history-tier'), 't100')
  assert.equal(cells[0].attributes('data-history-tier'), 'unknown')
  const band = wrapper.find('[data-search-history-band]')
  assert.equal(band.attributes('role'), 'slider')
  await band.trigger('keydown', { key: 'Home' })
  assert.match(wrapper.get('[data-status-history-band]').attributes('aria-valuetext'), /暂无采样/)
  await band.trigger('keydown', { key: 'End' })
  assert.match(wrapper.get('[data-status-history-band]').attributes('aria-valuetext'), /100%.*3 次请求/)
  assert.ok(!wrapper.text().includes('99 次请求'), 'must never mix site-wide series into search history')
})

test('hovering the history band opens a transient popover and follows five-minute cells', async () => {
  summaryResult = summary()
  seriesResult = { status: 200, data: seriesAt([
    { minute: MINUTE - 5, totalRequests: 2, successRequests: 0, avgLatencyMs: 9 },
    { minute: MINUTE, totalRequests: 3, successRequests: 3, avgLatencyMs: 12 },
  ]) }
  await openPage()
  const band = inspectableBand()
  band.element.getBoundingClientRect = () => ({ left: 10, width: 288, top: 580, bottom: 604 })
  assert.equal(wrapper.find('[data-history-zoom]').exists(), false)

  await sendPointer(band.element, 'pointerenter', 297)
  const popup = wrapper.get('[data-history-zoom]')
  assert.equal(popup.isVisible(), true)
  assert.equal(popup.attributes('data-placement'), 'above', 'initial placement prioritizes room for the enlarged history')
  assert.equal(band.attributes('aria-valuenow'), '287')
  assert.equal(wrapper.find('[data-history-cursor]').exists(), true, 'band shows cursor marker while loupe is open')
  assert.equal(popup.find('[data-history-loupe]').exists(), true, 'loupe lens renders magnified neighborhood with reticle')
  assert.match(popup.get('[data-history-readout]').text(), /全部成功.*100%/)
  assert.equal(popup.findAll('[data-history-zoom-index]').length, 12)
  assert.equal(popup.findAll('[data-history-minute]').length, 5)
  assert.match(popup.get(`[data-history-minute="${MINUTE}"]`).text(), /全部成功.*3 次请求/)

  await sendPointer(band.element, 'pointermove', 296)
  assert.equal(band.attributes('aria-valuenow'), '286')
  assert.match(popup.get('[data-history-readout]').text(), /全部失败.*0%/)
  assert.match(popup.get(`[data-history-minute="${MINUTE - 5}"]`).text(), /全部失败.*2 次请求/)
  await sendPointer(band.element, 'pointerleave', 296, 'mouse', popup.element)
  assert.equal(popup.isVisible(), true)
  await popup.get('[data-history-next]').trigger('click')
  assert.equal(band.attributes('aria-valuenow'), '287')

  await sendPointer(band.element.parentElement, 'pointerleave', 400, 'mouse', document.body)
  assert.equal(popup.isVisible(), false)
  await sendPointer(band.element, 'pointerenter', 297)
  document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
  await nextTick()
  assert.equal(popup.isVisible(), false, 'Escape dismisses hover even when the history widget does not own focus')
  await sendPointer(band.element, 'pointermove', 296)
  assert.equal(popup.isVisible(), false, 'moving within the dismissed band does not immediately reopen it')
  await sendPointer(band.element.parentElement, 'pointerleave', 400, 'mouse', document.body)
  await sendPointer(band.element, 'pointerenter', 297)
  assert.equal(popup.isVisible(), true)
  assert.deepEqual(calls.sort(), ['series', 'summary'], 'the popover reads the currently loaded samples only')
})

test('history popup lives through keyboard and touch use, and Escape restores focus', async () => {
  summaryResult = summary()
  seriesResult = { status: 200, data: seriesAt([{ minute: MINUTE, totalRequests: 3, successRequests: 3, avgLatencyMs: 12 }]) }
  await openPage()
  const band = inspectableBand()
  await sendPointer(band.element, 'pointerenter', 297, 'touch')
  assert.equal(wrapper.find('[data-history-zoom]').exists(), false)
  await band.trigger('click', { clientX: 297 })
  const popup = wrapper.get('[data-history-zoom]')
  await sendPointer(band.element.parentElement, 'pointerleave', 400, 'touch', document.body)
  assert.equal(popup.isVisible(), true)
  const close = popup.get('[data-history-close]')
  close.element.focus()
  await close.trigger('keydown', { key: 'Escape' })
  assert.equal(popup.isVisible(), false)
  assert.equal(document.activeElement, band.element)

  band.element.focus()
  await band.trigger('keydown', { key: 'Home' })
  assert.equal(popup.isVisible(), true)
  assert.equal(band.attributes('aria-valuenow'), '0')
  assert.match(popup.text(), /暂无采样/)
  await sendPointer(band.element.parentElement, 'pointerleave', 400, 'mouse', document.body)
  assert.equal(popup.isVisible(), true)
})

test('series failure or an older response preserves the summary and shows unavailable gray history', async () => {
  for (const response of [{ status: 503 }, { status: 200, data: { schemaVersion: 1, points: [{ minute: Math.floor(Date.now() / 60000), totalRequests: 99, successRequests: 99, avgLatencyMs: 5 }] } }]) {
    summaryResult = summary()
    seriesResult = response
    await openPage()
    assert.equal(wrapper.find('[data-metric="search-success-rate"]').text(), '100%')
    assert.match(wrapper.find('[data-search-history-hint]').text(), /历史状态暂不可用/)
    assert.equal(wrapper.findAll('[data-search-history-cell]').length, 288)
    assert.ok(wrapper.findAll('[data-search-history-cell]').every(cell => cell.attributes('data-history-tier') === 'unknown'))
    wrapper.unmount()
  }
})

test('summary failure does not discard successful search history', async () => {
  summaryResult = { status: 500 }
  seriesResult = { status: 200, data: seriesAt([{ minute: MINUTE, totalRequests: 2, successRequests: 0, avgLatencyMs: 10 }]) }
  await openPage()
  assert.equal(wrapper.findAll('[data-search-history-cell]').at(-1).attributes('data-history-tier'), 't0')
  assert.match(wrapper.get('[data-status-history-band]').attributes('aria-valuetext'), /0%.*2 次请求/)
  assert.ok(wrapper.find('[role="alert"]').exists())
})

test('refresh failure keeps the last rendered summary and history snapshot', async () => {
  summaryResult = summary()
  seriesResult = { status: 200, data: seriesAt([{ minute: MINUTE, totalRequests: 2, successRequests: 2, avgLatencyMs: 10 }], {
    endpoints: { search: { totalRequests: 2, successRequests: 2, avgLatencyMs: 10, samples: 1 } },
  }) }
  await openPage()
  assert.equal(wrapper.findAll('[data-search-history-cell]').at(-1).attributes('data-history-tier'), 't100')

  summaryResult = { status: 503 }
  seriesResult = { status: 503 }
  await wrapper.find('[data-action="refresh-service-status"]').trigger('click')
  await settle()
  assert.equal(wrapper.find('[data-metric="search-success-rate"]').text(), '100%')
  assert.equal(wrapper.findAll('[data-search-history-cell]').at(-1).attributes('data-history-tier'), 't100')
  assert.ok(wrapper.find('[role="alert"]').exists())
})

test('服务器状态不常驻显示区间摘要或放大历史按钮，色带仍可交互', async () => {
  summaryResult = summary()
  seriesResult = { status: 200, data: seriesAt([]) }
  await openPage()
  const history = wrapper.get('[data-status-history]')
  assert.equal(history.find('[data-history-zoom-toggle]').exists(), false)
  assert.equal(history.find(':scope > [data-status-history-active]').exists(), false)
  assert.equal(history.find('[data-history-zoom]').exists(), false)
  const band = inspectableBand()
  band.element.focus()
  await nextTick()
  const popup = history.get('[data-history-zoom]')
  assert.match(popup.text(), /暂无采样.*覆盖 0\/5 分钟/)
  popup.get('[data-history-close]').element.focus()
  await popup.get('[data-history-close]').trigger('keydown', { key: 'Escape' })
  await nextTick()
  assert.equal(history.find('[data-history-zoom]').exists(), false)
  assert.equal(document.activeElement, band.element, '关闭后回到色带，但不重新弹出')
})
