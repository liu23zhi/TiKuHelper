/* Dedicated regression tests for BlacklistApi delete reason contract, Whitelist expired display/toggle,
 * IpSegment source options/labels, and SensitiveImage UI semantics/ticket detect/dual-tab refresh.
 */
const { test, after, afterEach } = require('node:test')
const assert = require('node:assert/strict')
const path = require('node:path')
const Module = require('node:module')

const root = process.env.TIKU_WEB_SOURCE || path.resolve(__dirname, '../..')
process.env.NODE_PATH = [path.join(root, 'node_modules'), process.env.NODE_PATH].filter(Boolean).join(path.delimiter)
Module._initPaths()
require(process.env.UI_TEST_HELPER || path.join(root, 'tests/helpers/vue-dom.cjs'))
globalThis.getComputedStyle = window.getComputedStyle

const { mount, flushPromises } = require('@vue/test-utils')
const { nextTick } = require('vue')
const { createRouter, createMemoryHistory } = require('vue-router')
const Antd = require('ant-design-vue')
const axios = require('axios')
const user = require(path.join(root, 'src/utils/currentUser.js'))

const ADMIN = { id: 88101, role: 'admin', status: 'enabled', username: 'SYNTHETIC_SEC_ADMIN', balance: 10 }
const notices = []
for (const kind of ['success', 'error', 'warning', 'info']) {
  const orig = Antd.message[kind].bind(Antd.message)
  Antd.message[kind] = (...args) => {
    notices.push({ kind, text: String(args[0]?.content ?? args[0] ?? '') })
    return orig(...args)
  }
}

const savedAdapter = axios.defaults.adapter
const calls = []
let adapterHandler = null
axios.defaults.adapter = async config => {
  const method = String(config.method || 'get').toLowerCase()
  const body = typeof config.data === 'string' ? JSON.parse(config.data) : config.data
  const call = { method, url: config.url, params: config.params ? JSON.parse(JSON.stringify(config.params)) : undefined, body }
  calls.push(call)
  const custom = adapterHandler ? await adapterHandler(call, config) : null
  const status = custom?.status ?? 200
  const data = custom?.data ?? {}
  return { status, data, headers: {}, config, request: { memoryOnly: true } }
}

const BlacklistApi = require(path.join(root, 'src/api/BlacklistApi.js'))
const loadVue = rel => { const m = require(path.join(root, rel)); return m?.default || m }
const WhitelistPage = loadVue('src/pages/Whitelist/index.vue')
const IpSegmentPage = loadVue('src/pages/IpSegment/index.vue')
const SensitiveImagePage = loadVue('src/pages/SensitiveImage/index.vue')

const mounted = []
async function settle(rounds = 3) {
  for (let i = 0; i < rounds; i += 1) {
    await flushPromises()
    await nextTick()
  }
}

async function mountPage(Component, routePath) {
  user.setStoredCurrentUser(ADMIN)
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: routePath.split('?')[0], component: Component },
      { path: '/:pathMatch(.*)*', component: { template: '<div />' } },
    ],
  })
  await router.push(routePath)
  await router.isReady()
  const w = mount(Component, {
    attachTo: document.body,
    global: {
      plugins: [Antd, router],
      stubs: { AdminDataTransfer: { template: '<div />' } },
    },
  })
  mounted.push({ w, router })
  await settle()
  return w
}

afterEach(async () => {
  for (const item of mounted.splice(0)) {
    item.w.unmount()
    item.router.options.history.destroy()
  }
  Antd.Modal.destroyAll()
  Antd.message.destroy()
  await settle(2)
  user.clearStoredCurrentUser()
  document.body.replaceChildren()
  calls.length = 0
  notices.length = 0
  adapterHandler = null
})

after(() => {
  axios.defaults.adapter = savedAdapter
})

test('BlacklistApi.deleteBlacklistEntry rejects missing/short reason and sends params.reason', async () => {
  for (const bad of [undefined, null, '', '   ', '误']) {
    assert.throws(() => BlacklistApi.deleteBlacklistEntry(12, bad), /请填写删除原因/)
  }
  assert.equal(calls.length, 0)

  adapterHandler = () => ({ status: 200, data: { message: 'ok', id: 12 } })
  const res = await BlacklistApi.deleteBlacklistEntry(12, '  规则误拦  ')
  assert.equal(res.status, 200)
  assert.equal(calls.length, 1)
  assert.equal(calls[0].method, 'delete')
  assert.equal(calls[0].url, '/api/blacklist/12')
  assert.deepEqual(calls[0].params, { reason: '规则误拦' })
})

test('Whitelist displays expired badge/hint and warns instead of claiming immediate allow when enabling expired entry', async () => {
  const rows = [
    { id: 1, kind: 'ip', valueMasked: '203.0.113.*', matchType: 'exact', reason: '临时放行', enabled: true, expired: true, effectiveActive: false, expiresAt: '2026-01-01T00:00:00Z' },
    { id: 2, kind: 'ip', valueMasked: '198.51.100.*', matchType: 'exact', reason: '旧数据兜底', enabled: true, expiresAt: '2020-01-01T00:00:00Z' },
    { id: 3, kind: 'ip', valueMasked: '192.0.2.*', matchType: 'exact', reason: '永久有效', enabled: false, expired: false, effectiveActive: false, expiresAt: null },
  ]
  adapterHandler = ({ method, url, body }) => {
    if (method === 'get' && url === '/api/whitelist') return { status: 200, data: { data: rows, total: rows.length, page: 1, pageSize: 20 } }
    if (method === 'put' && url === '/api/whitelist/1/enabled') return { status: 200, data: { ...rows[0], enabled: body.enabled, expired: true, effectiveActive: false } }
    if (method === 'put' && url === '/api/whitelist/3/enabled') return { status: 200, data: { ...rows[2], enabled: body.enabled, expired: false, effectiveActive: body.enabled } }
    return { status: 200, data: {} }
  }

  const w = await mountPage(WhitelistPage, '/whitelist')
  const domRows = w.findAll('.ant-table-tbody .ant-table-row')
  assert.equal(domRows.length, 3)
  assert.match(domRows[0].text(), /已过期（不生效）/)
  assert.match(domRows[1].text(), /已过期（不生效）/)
  assert.doesNotMatch(domRows[2].text(), /已过期（不生效）/)

  // 启用过期规则：必须警告且不得出现「立即放行」
  notices.length = 0
  await w.vm.toggleEnabled(w.vm.entries[0], true)
  await settle()
  assert.ok(notices.some(n => n.kind === 'warning' && n.text === '规则已保存为启用，但已过期当前不会放行'))
  assert.equal(notices.some(n => n.text.includes('立即放行')), false)

  // 启用未过期规则：保持「规则已启用（立即放行）」
  notices.length = 0
  await w.vm.toggleEnabled(w.vm.entries[2], true)
  await settle()
  assert.ok(notices.some(n => n.kind === 'success' && n.text === '规则已启用（立即放行）'))
})

test('IpSegment supports legacy filter option and renders empty/standard/commercial/legacy sources in table and lookup', async () => {
  adapterHandler = ({ method, url }) => {
    if (method === 'get' && url === '/api/admin/ip-segments') {
      return {
        status: 200,
        data: {
          items: [
            { id: 1, beginText: '1.0.0.0', endText: '1.0.0.255', region: '中国 广东 深圳', llc: '电信', source: '' },
            { id: 2, beginText: '2.0.0.0', endText: '2.0.0.255', region: '中国 浙江 杭州', llc: '移动', source: 'standard' },
            { id: 3, beginText: '3.0.0.0', endText: '3.0.0.255', region: '中国 北京 北京', llc: '联通', source: 'commercial' },
            { id: 4, beginText: '4.0.0.0', endText: '4.0.0.255', region: '中国 上海 上海', llc: '电信', source: 'legacy' },
          ],
          total: 4,
          page: 1,
          pageSize: 20,
          summary: { segmentCount: 4, coveredAddresses: 1024, asnCount: 2 },
        },
      }
    }
    if (method === 'get' && url === '/api/admin/ip-segments/lookup') {
      return {
        status: 200,
        data: {
          ip: '1.0.0.8',
          matched: true,
          segment: { beginText: '1.0.0.0', endText: '1.0.0.255', region: '中国 广东 深圳', llc: '电信', source: '' },
        },
      }
    }
    return { status: 200, data: {} }
  }

  const w = await mountPage(IpSegmentPage, '/ip-segments')
  assert.deepEqual(w.vm.sourceOptions, [
    { label: '标准源', value: 'standard' },
    { label: '商业增强', value: 'commercial' },
    { label: '历史源', value: 'legacy' },
  ])
  const domRows = w.findAll('.ant-table-tbody .ant-table-row')
  assert.equal(domRows.length, 4)
  assert.match(domRows[0].text(), /标准源/)
  assert.match(domRows[1].text(), /标准源/)
  assert.match(domRows[2].text(), /商业增强/)
  assert.match(domRows[3].text(), /历史源/)

  w.vm.lookupInput = '1.0.0.8'
  await w.vm.runLookup()
  await settle()
  assert.match(w.find('.lookup-result').text(), /标准源/)
})

test('SensitiveImage shows -- when quota read fails, fixes ticket detect outcome, and refreshes both list tabs', async () => {
  let quotaFail = true
  let entriesCalls = []
  adapterHandler = ({ method, url, params }) => {
    if (method === 'get' && url === '/api/sensitive-image/quota') {
      if (quotaFail) return { status: 400, data: { message: 'quota unavailable' } }
      return { status: 200, data: { enabled: false, perTicketLimit: 30, dailyUserLimit: 15 } }
    }
    if (method === 'get' && url === '/api/sensitive-image/request-base-url') {
      return { status: 200, data: { transferMode: 'file_only', requestBaseUrl: '', urlMode: false, directMaxBytes: 10485760 } }
    }
    if (method === 'get' && url === '/api/sensitive-image/entries') {
      entriesCalls.push(params || {})
      return { status: 200, data: { data: [], total: 0, page: 1, pageSize: 20 } }
    }
    if (method === 'post' && url === '/api/sensitive-image/detect') {
      return {
        status: 200,
        data: {
          ticketId: 55,
          total: 2,
          detected: 2,
          skipped: 0,
          results: [{ state: 'sensitive' }, { state: 'clean' }],
        },
      }
    }
    return { status: 200, data: {} }
  }

  const w = await mountPage(SensitiveImagePage, '/sensitive-image?tab=settings')
  // 额度读取失败时必须显示 --，绝不误显「已停用」
  assert.equal(w.vm.quotaLoaded, false)
  assert.equal(w.get('[data-testid="quota-enabled-summary"]').text().trim(), '--')
  assert.doesNotMatch(w.text(), /当日剩余（可选用户）/)
  assert.match(w.text(), /检测额度保护/)
  assert.match(w.text(), /启用额度限流/)

  // 恢复读取后按真实值显示「已停用」
  quotaFail = false
  await w.vm.loadQuota()
  await settle()
  assert.equal(w.vm.quotaLoaded, true)
  assert.equal(w.get('[data-testid="quota-enabled-summary"]').text().trim(), '已停用')

  // 按工单手动检测：回执不再显「未拿到结论」或「涉及行数：未知」，且同时刷新两个列表 Tab
  entriesCalls = []
  w.vm.setDetectField('ticketId', '55')
  await w.vm.runDetect()
  await settle()

  const summaryText = w.get('[data-testid="detect-outcome-summary"]').text()
  assert.match(summaryText, /工单检测完成：本工单共 2 张，重新检测 2 张，跳过 0 张；其中敏感 1 张，正常 1 张/)
  assert.doesNotMatch(summaryText, /未拿到结论/)
  assert.equal(w.find('[data-testid="detect-outcome-rows"]').exists(), false, 'ticket mode must not render affected rows')
  assert.ok(entriesCalls.some(p => !Object.hasOwn(p, 'status')), 'records tab must reload after runDetect')
  assert.ok(entriesCalls.some(p => p.status === 'error'), 'quota tab must reload after runDetect')
})
