/* Real Vue 3 + Ant Design Vue 4 tests for P2 Entity Inspector, UserEntityLink,
 * IpEntityCell, CopyableIdentifier, and LogDetailDrawer. */
const { test, afterEach } = require('node:test')
const assert = require('node:assert/strict')
const path = require('node:path')
const Module = require('node:module')

const web = process.env.TIKU_WEB_SOURCE || path.resolve(__dirname, '../..')
process.env.NODE_PATH = [path.join(web, 'node_modules'), process.env.NODE_PATH].filter(Boolean).join(path.delimiter)
Module._initPaths()
require(process.env.UI_TEST_HELPER || path.join(web, 'tests/helpers/vue-dom.cjs'))
require.extensions['.css'] = (m) => { m.exports = {} }
globalThis.getComputedStyle = window.getComputedStyle
for (const key of ['DOMParser', 'Document', 'HTMLInputElement', 'HTMLButtonElement', 'HTMLDivElement', 'CustomEvent']) {
  globalThis[key] = window[key]
}

const { mount, flushPromises } = require('@vue/test-utils')
const { nextTick, h } = require('vue')
const { createRouter, createMemoryHistory } = require('vue-router')
const Antd = require('ant-design-vue')
const axios = require('axios')
let activeAdapter = null
axios.defaults.adapter = (config) => {
  if (activeAdapter) return activeAdapter(config)
  return Promise.resolve({ status: 200, data: {}, headers: {}, config })
}

const user = require(path.join(web, 'src/utils/currentUser.js'))
const inspector = require(path.join(web, 'src/composables/useAdminEntityInspector.mjs'))
const UserEntityLink = require(path.join(web, 'src/components/UserEntityLink.vue'))
const IpEntityCell = require(path.join(web, 'src/components/IpEntityCell.vue'))
const CopyableIdentifier = require(path.join(web, 'src/components/CopyableIdentifier.vue'))
const AdminEntityInspectorHost = require(path.join(web, 'src/components/AdminEntityInspectorHost.vue'))
const LogDetailDrawer = require(path.join(web, 'src/pages/LogList/LogDetailDrawer.vue'))

const ADMIN = { id: 9001, username: 'admin_tester', role: 'admin', status: 'enabled' }
const NORMAL = { id: 9002, username: 'normal_tester', role: 'user', status: 'enabled' }
const mounted = []

async function settle() {
  await nextTick()
  await flushPromises()
  await new Promise((resolve) => setTimeout(resolve, 10))
  await nextTick()
  await flushPromises()
}

afterEach(async () => {
  for (const w of mounted.splice(0)) w.unmount()
  activeAdapter = null
  inspector.resetEntityInspector()
  user.clearStoredCurrentUser()
  window.localStorage.clear()
  document.body.replaceChildren()
  await settle()
})

test('UserEntityLink opens global user inspector for valid userId and stays plain when non-clickable or missing ID', async () => {
  const w1 = mount(UserEntityLink, {
    props: { userId: 42, username: 'alice', clickable: true },
    global: { plugins: [Antd] },
  })
  mounted.push(w1)
  const btn = w1.find('button.user-entity-link')
  assert.ok(btn.exists(), 'renders interactive button when userId > 0 and clickable')
  assert.match(btn.text(), /alice/)
  assert.match(btn.text(), /用户id：42/)
  await btn.trigger('click')
  assert.equal(inspector.useAdminEntityInspector().inspector.open, true)
  assert.equal(inspector.useAdminEntityInspector().inspector.kind, 'user')
  assert.equal(inspector.useAdminEntityInspector().inspector.id, '42')

  inspector.resetEntityInspector()
  const w2 = mount(UserEntityLink, {
    props: { userId: 0, username: 'anonymous', clickable: true },
    global: { plugins: [Antd] },
  })
  mounted.push(w2)
  assert.equal(w2.find('button.user-entity-link').exists(), false, 'zero userId must not be clickable')

  const w3 = mount(UserEntityLink, {
    props: { userId: 42, username: 'alice', clickable: false },
    global: { plugins: [Antd] },
  })
  mounted.push(w3)
  assert.equal(w3.find('button.user-entity-link').exists(), false, 'clickable=false renders plain text')
})

test('CopyableIdentifier renders truncated display and emits inspect when clickable', async () => {
  const inspected = []
  const w = mount(CopyableIdentifier, {
    props: { value: 'req-1234567890-abcdefghij-klmnop', label: '请求 ID', clickable: true, maxLength: 14 },
    attrs: { onInspect: (val) => inspected.push(val) },
    global: { plugins: [Antd] },
  })
  mounted.push(w)
  const btn = w.find('button.copy-id-link')
  assert.ok(btn.exists())
  assert.ok(btn.text().length < 30, 'long ID is truncated visually')
  await btn.trigger('click')
  assert.deepEqual(inspected, ['req-1234567890-abcdefghij-klmnop'])
})

test('IpEntityCell renders IP + location and exposes admin quick-filter popover', async () => {
  const filtered = []
  const w = mount(IpEntityCell, {
    props: { ip: '203.0.113.8', location: '中国 上海 电信', isAdmin: true },
    attrs: { onFilter: (val) => filtered.push(val) },
    global: { plugins: [Antd] },
  })
  mounted.push(w)
  assert.match(w.text(), /203\.0\.113\.8/)
  assert.match(w.text(), /中国 上海 电信/)
  assert.ok(w.find('button.ip-entity-trigger').exists())
})

test('AdminEntityInspectorHost loads user summary and request trace for admin and stays closed for normal user', async () => {
  const requests = []
  activeAdapter = (config) => {
    requests.push({ url: config.url, params: config.params })
    if (config.url === '/api/admin/users/77/summary') {
      return Promise.resolve({
        status: 200,
        data: {
          id: 77, username: 'alice_vip', nickname: 'Alice', role: 'user', status: 'enabled',
          balance: 12.5, giftBalance: 3.5, totalBalance: 16.0,
          levelName: '黄金会员', deviceLimit: 5, activeDeviceCount: 2, totalDeviceCount: 3,
          billingCount: 19, openTicketCount: 1, archived: false,
        },
        headers: {}, config,
      })
    }
    if (config.url === '/api/billing-records') {
      return Promise.resolve({
        status: 200,
        data: { data: [{ id: 501, userId: 77, username: 'alice_vip', amount: 0.02, direction: 'expense', subject: '搜题测试' }], total: 1 },
        headers: {}, config,
      })
    }
    if (config.url === '/api/logs') {
      return Promise.resolve({
        status: 200,
        data: { data: [{ id: 801, userId: 77, username: 'alice_vip', module: 'search', action: 3, description: '搜索完成 requestId=req-xyz' }], total: 1 },
        headers: {}, config,
      })
    }
    return Promise.resolve({ status: 200, data: {}, headers: {}, config })
  }

  user.setStoredCurrentUser(ADMIN)
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/', component: { render: () => h('div') } },
      { path: '/billing-admin', component: { render: () => h('div') } },
      { path: '/loglist', component: { render: () => h('div') } },
    ],
  })
  await router.push('/')
  await router.isReady()

  const host = mount(AdminEntityInspectorHost, {
    attachTo: document.body,
    global: { plugins: [Antd, router] },
  })
  mounted.push(host)

  inspector.openUserInspector(77, { username: 'alice_vip' })
  await settle()
  assert.ok(requests.some((r) => r.url === '/api/admin/users/77/summary'), 'fetches user summary API')
  assert.match(document.body.textContent, /alice_vip/)
  assert.match(document.body.textContent, /黄金会员/)
  assert.match(document.body.textContent, /19 笔账单/)
  const userDrawerEl = document.querySelector('.entity-inspector-drawer')
  assert.ok(userDrawerEl, 'inspector drawer renders with entity-inspector-drawer root class')
  assert.equal(host.vm.drawerWidth, 620)

  inspector.openRequestTraceInspector('req-xyz')
  await settle()
  assert.equal(host.vm.drawerWidth, 700)
  assert.ok(requests.some((r) => r.url === '/api/billing-records' && r.params?.requestId === 'req-xyz'), 'fetches linked bills')
  assert.ok(requests.some((r) => r.url === '/api/logs' && r.params?.requestId === 'req-xyz'), 'fetches linked logs')
  assert.match(document.body.textContent, /搜题测试/)

  // Non-admin never triggers lookup
  host.unmount()
  mounted.pop()
  requests.length = 0
  inspector.resetEntityInspector()
  user.setStoredCurrentUser(NORMAL)
  const normalHost = mount(AdminEntityInspectorHost, {
    attachTo: document.body,
    global: { plugins: [Antd, router] },
  })
  mounted.push(normalHost)
  inspector.openUserInspector(77)
  await settle()
  assert.equal(requests.length, 0, 'non-admin must not issue admin lookup requests')
})

test('LogDetailDrawer supports prev/next stepping and preserves SensitiveText default masking', async () => {
  const stepped = []
  const w = mount(LogDetailDrawer, {
    attachTo: document.body,
    props: {
      open: true,
      record: {
        id: 101,
        userId: 77,
        username: 'alice_vip',
        module: 'search',
        action: 3,
        clientIp: '198.51.100.4',
        qid: 888,
        billingIds: [501],
        description: '搜索完成 requestId=req-drawer-1',
        oldAnswer: '{"question":"敏感内容已遮挡"}',
        newAnswer: '{"answers":["已遮挡"]}',
        sensitiveHit: true,
        sensitiveMasked: true,
        createTime: '2026-12-28T10:00:00Z',
      },
      isAdmin: true,
      hasPrev: true,
      hasNext: true,
      ipLocation: '中国 北京',
      isSensitive: true,
      isServerMasked: true,
      isRevealed: () => false,
      summaryText: '[敏感词已遮挡]',
      detailText: '[敏感词已遮挡]',
      requestSnapshotText: '[敏感词已遮挡]',
      responseSnapshotText: '[敏感词已遮挡]',
    },
    attrs: {
      onPrev: () => stepped.push(-1),
      onNext: () => stepped.push(1),
    },
    global: { plugins: [Antd] },
  })
  mounted.push(w)
  await settle()
  assert.match(document.body.textContent, /#101/)
  assert.match(document.body.textContent, /alice_vip/)
  assert.match(document.body.textContent, /#888/)
  assert.match(document.body.textContent, /#501/)
  assert.ok(document.querySelector('.log-detail-drawer'), 'LogDetailDrawer renders with log-detail-drawer root class')
  // SensitiveText remains masked by default
  assert.match(document.body.textContent, /显示原文/)
  const buttons = [...document.body.querySelectorAll('button')]
  const prevBtn = buttons.find((b) => b.textContent.includes('上一条'))
  const nextBtn = buttons.find((b) => b.textContent.includes('下一条'))
  assert.ok(prevBtn && nextBtn)
  prevBtn.click()
  nextBtn.click()
  await settle()
  assert.deepEqual(stepped, [-1, 1])
})

test('AdminEntityInspectorHost renders dual-source user ban, disabled device limit, account-blocked device, order snapshot/review, and question types -4/15', async () => {
  activeAdapter = (config) => {
    if (config.url === '/api/admin/users/611/summary') {
      return Promise.resolve({
        status: 200,
        data: {
          id: 611, username: '福生', nickname: '福生', role: 'user', status: 'disabled',
          banned: true, banSource: 'active_record', banReason: '历史禁用账号迁移',
          balance: 0, giftBalance: 0, totalBalance: 0,
          levelName: '普通会员', deviceLimit: -1, activeDeviceCount: 0, totalDeviceCount: 2,
          billingCount: 0, openTicketCount: 0, archived: false,
        },
        headers: {}, config,
      })
    }
    if (config.url === '/api/admin/devices') {
      return Promise.resolve({
        status: 200,
        data: {
          data: [{
            id: 9, userId: 611, username: '福生', deviceId: 'dev-account-blocked',
            deviceLabel: 'Chrome', lastIp: '1.2.3.4', lastSeenAt: '2026-12-30T10:00:00Z',
            status: 'banned', banned: false, accountBlocked: true,
          }],
        },
        headers: {}, config,
      })
    }
    if (config.url === '/api/recharge-orders') {
      return Promise.resolve({
        status: 200,
        data: {
          data: [{
            orderNo: 'ORD-2027-1', userId: 611, username: '福生', amount: 18.8,
            paymentMethodNameSnapshot: '支付宝直连', status: 'paid',
            settlementNeedsReview: true, thirdPartyOrderNo: 'ALI-998877',
            createdAt: '2026-12-30T10:00:00Z', paidAt: '2026-12-30T10:01:00Z',
          }],
        },
        headers: {}, config,
      })
    }
    if (config.url === '/api/questions/404') {
      return Promise.resolve({
        status: 200,
        data: { id: 404, type: -4, question: '大作业题目', options: '[]', answer: '["参考"]' },
        headers: {}, config,
      })
    }
    if (config.url === '/api/questions/415') {
      return Promise.resolve({
        status: 200,
        data: { id: 415, type: 15, question: '阅读理解题目', options: '[]', answer: '["A"]' },
        headers: {}, config,
      })
    }
    return Promise.resolve({ status: 200, data: {}, headers: {}, config })
  }

  user.setStoredCurrentUser(ADMIN)
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/', component: { render: () => h('div') } }] })
  await router.push('/')
  await router.isReady()

  const host = mount(AdminEntityInspectorHost, { attachTo: document.body, global: { plugins: [Antd, router] } })
  mounted.push(host)

  inspector.openUserInspector(611)
  await settle()
  assert.match(document.body.textContent, /禁用/)
  assert.match(document.body.textContent, /已封禁/)
  assert.match(document.body.textContent, /历史禁用账号迁移/)
  assert.match(document.body.textContent, /已禁用设备绑定/)
  assert.doesNotMatch(document.body.textContent, /在线设备 0 \/ 不限/)

  inspector.openDeviceInspector('dev-account-blocked')
  await settle()
  assert.match(document.body.textContent, /已拉黑（仅此账号）/)
  assert.doesNotMatch(document.body.textContent, /已移除/)

  inspector.openOrderInspector('ORD-2027-1')
  await settle()
  assert.match(document.body.textContent, /支付宝直连/)
  assert.match(document.body.textContent, /已支付/)
  assert.match(document.body.textContent, /历史入账待核对/)
  assert.match(document.body.textContent, /ALI-998877/)

  inspector.openQuestionInspector(404)
  await settle()
  assert.match(document.body.textContent, /大作业/)

  inspector.openQuestionInspector(415)
  await settle()
  assert.match(document.body.textContent, /阅读理解/)
})
