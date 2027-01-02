const { test, afterEach, after } = require('node:test')
const assert = require('node:assert/strict')
require('../helpers/vue-dom.cjs')
const { mount, flushPromises, config } = require('@vue/test-utils')
const { nextTick } = require('vue')
const { createRouter, createMemoryHistory } = require('vue-router')
const axios = require('axios')
const { registerConsoleUI } = require('../../src/registerUI.js')
const user = require('../../src/utils/currentUser.js')
for (const name of ['ConsolePageHeading', 'ConsolePanel', 'ConsoleSummaryGrid', 'ConsoleTableShell']) delete config.global.components[name]

const admin = { id: 1, role: 'admin', status: 'enabled' }
const requests = []
const originalAdapter = axios.defaults.adapter
axios.defaults.adapter = cfg => new Promise(resolve => {
  requests.push({ url: cfg.url, finish: (data, status = 200) => resolve({ config: cfg, data, status, headers: {} }) })
})

const UserPortrait = require('../../src/pages/UserPortrait/index.vue')
let activeWrapper
let activeRouter

async function mountPortrait(initialPath = '/user-portrait', props = {}) {
  user.setStoredCurrentUser(admin)
  activeRouter = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/user-portrait', name: 'user-portrait', component: { template: '<div />' } },
      { path: '/user-bans', name: 'user-bans', component: { template: '<div />' } },
      { path: '/userlist', name: 'userlist', component: { template: '<div />' } },
      { path: '/archived-users', name: 'archived-users', component: { template: '<div />' } },
      { path: '/billing-admin', name: 'billing-admin', component: { template: '<div />' } },
      { path: '/recharge-orders', name: 'recharge-orders', component: { template: '<div />' } },
      { path: '/device-admin', name: 'device-admin', component: { template: '<div />' } },
      { path: '/extension-logs', name: 'extension-logs', component: { template: '<div />' } },
      { path: '/loglist', name: 'loglist', component: { template: '<div />' } },
      { path: '/referral-rebates', name: 'referral-rebates', component: { template: '<div />' } },
    ],
  })
  await activeRouter.push(initialPath)
  await activeRouter.isReady()
  activeWrapper = mount(UserPortrait, {
    props,
    attachTo: document.body,
    global: {
      plugins: [activeRouter, { install: registerConsoleUI }],
      stubs: { PortraitChart: true },
    },
  })
  await settle()
  return { wrapper: activeWrapper, router: activeRouter }
}

async function settle() {
  await flushPromises()
  await nextTick()
}

async function finishLatest(data, status = 200) {
  await settle()
  const req = requests.at(-1)
  assert.ok(req, 'expected an in-flight request')
  req.finish(data, status)
  await settle()
}

afterEach(async () => {
  activeWrapper?.unmount()
  activeWrapper = null
  activeRouter?.options?.history?.destroy()
  activeRouter = null
  user.clearStoredCurrentUser()
  requests.length = 0
  await settle()
  document.body.replaceChildren()
})
after(() => { axios.defaults.adapter = originalAdapter })

test('single user portrait shows dual-source disabled+banned state, hides overall-only tiles & 1-slice charts, and renders all 6 domain panels', async () => {
  const { wrapper, router } = await mountPortrait('/user-portrait?userId=611')
  assert.deepEqual(requests.map(r => r.url), ['/api/admin/users/611/portrait'])

  await finishLatest({
    scope: 'user',
    targetUserId: 611,
    generatedAt: '2027-01-02T08:00:00Z',
    totals: { userCount: null, activeUserCount: null, recordCount: 5, consumptionCount: 3, amount: 25.5, expenseAmount: 5.5, incomeAmount: 20, ticketCount: 1 },
    daily: [{ date: '2027-01-02', count: 2, amount: 3.5 }],
    monthly: [{ date: '2026-10', count: 3, amount: 22 }, { date: '2027-01', count: 2, amount: 3.5 }],
    hours: [{ bucket: 10, label: '10:00', count: 5, amount: 25.5 }],
    weekdays: [{ bucket: 5, label: '周五', count: 5, amount: 25.5 }],
    billingTypes: [{ type: 'normal_search', label: '题目消费', direction: 'expense', count: 3, amount: 5.5 }],
    userStatuses: [{ source: 'disabled', label: '已禁用', count: 1 }],
    userRoles: [{ source: 'user', label: '普通用户', count: 1 }],
    registerSources: [{ source: 'public', label: '公开注册', count: 1 }],
    registerRegions: [{ region: '中国 广东', label: '中国 广东', count: 1, ipCount: 1 }],
    base: {
      userId: 611,
      username: '福生',
      nickname: '福生',
      role: 'user',
      status: 'disabled',
      effectiveStatus: 'disabled',
      banned: true,
      banSource: 'active_record',
      activeBan: { id: 9, reason: '历史禁用账号迁移', bannedAt: '2026-11-01T00:00:00Z', expiresAt: null, bannedBy: 0, bannedByUsername: '', active: true },
      banHistoryCount: 1,
      recentBans: [{ id: 9, reason: '历史禁用账号迁移', bannedAt: '2026-11-01T00:00:00Z', expiresAt: null, bannedBy: 0, bannedByUsername: '', active: true }],
      archived: false,
      levelName: '标准会员',
      levelRank: 1,
      deviceLimit: 3,
      activeDeviceCount: 1,
      userBlockedDeviceCount: 1,
      balance: 10,
      giftBalance: 2,
      totalBalance: 12,
      scriptEscrowBalance: '5.50',
      phoneMasked: '138****8001',
      wechatBound: true,
      wechatMasked: 'wx_ope****7890',
      bindingStats: { active: 2, released: 1, voided: 0, total: 3 },
      invitedByUserId: 10,
      invitedByUsername: 'inviter',
      inviteCode: 'CODE611',
      invitedCount: 2,
      registerSource: 'public',
      registerIp: '203.0.113.1',
      registerRegion: '中国 广东',
      lastLoginIp: '198.51.100.2',
      lastLoginRegion: '中国 北京',
      createdAt: '2026-06-01T00:00:00Z',
      lastLoginAt: '0001-01-01T00:00:00Z',
    },
    auxDevices: {
      deviceTotal: 1,
      statusBreakdown: [{ source: 'whitelist', label: '白名单', count: 1 }],
      usageLogCount: 4,
      distinctSnCount: 1,
      flashedCount: 1,
      recentDevices: [{ sn: 'AABBCCDD', status: 'whitelist', statusLabel: '白名单', label: '主力棒', usageCount: 4, lastDetectedAt: '2027-01-01T12:00:00Z', flashedByUser: true }],
    },
    scriptSummary: {
      scriptTotal: 2, enabledCount: 1, disabledCount: 1, deletedCount: 0, shortEntryEnabled: 1,
      sessionTotal: 6, activeLeaseCount: 1, remoteDestructCount: 1, lastDestructAt: '2027-01-01T11:00:00Z', auxSessionCount: 3,
      revokeReasons: [{ source: 'remote_destruct', label: '远程自毁', count: 1 }],
      entitlementTotal: 2, entitlementBound: 1, entitlementConsumed: 1,
    },
    agreements: {
      scopes: [
        { scope: 'webui', label: '网站用户协议', currentVersion: 'v1.0', status: 'accepted', statusLabel: '已签收', acceptedCount: 1, withdrawnCount: 0, latestAt: '2026-12-01T00:00:00Z' },
        { scope: 'extension', label: '浏览器扩展协议', currentVersion: 'v1.0', status: 'accepted', statusLabel: '已签收', acceptedCount: 1, withdrawnCount: 0, latestAt: '2026-12-02T00:00:00Z' },
        { scope: 'native_browser', label: 'Windows 多浏览器协议', currentVersion: 'v1.0', status: 'withdrawn', statusLabel: '已撤回', acceptedCount: 0, withdrawnCount: 1, latestAt: '2026-12-03T00:00:00Z' },
        { scope: 'exam_client', label: 'Windows 考试模式协议', currentVersion: 'v1.0', status: 'unsigned', statusLabel: '未签收', acceptedCount: 0, withdrawnCount: 0, latestAt: null },
      ],
    },
    clientRunLogs: {
      totalCount: 3, totalBytes: 4096, totalLines: 120, inProgressCount: 1, truncatedCount: 0, lastReceivedAt: '2027-01-02T01:00:00Z',
      modes: [{ source: 'exam_client', label: 'Windows 考试模式', count: 3 }],
      versions: [{ source: '2.3.1', label: '2.3.1', count: 3 }],
      auxDeviceSns: ['AABBCCDD'],
    },
    promotions: {
      referralRebateTotal: 2, referralSettledAmount: 8.5, referralReversedAmount: 1.5,
      referralStatuses: [{ status: 'settled', label: '已结算', count: 2, amount: 8.5 }],
      reviewClaimTotal: 1, reviewApprovedAmount: 1.68, reviewClawbackCount: 0, reviewClawbackAmount: 0,
      reviewStatuses: [{ status: 'approved', label: '已发放', count: 1, amount: 1.68 }],
    },
    security: {
      riskWarningTotal: 1,
      riskBySeverity: [{ source: 'high', label: '高危', count: 1 }],
      riskByRule: [{ source: 'debt_user', label: '单用户欠款', count: 1 }],
      recentRiskWarnings: [{ id: 88, ruleId: 'debt_user', severity: 'high', ip: '198.51.100.2', notified: true, createdAt: '2027-01-02T00:00:00Z' }],
      loginFailure30dCount: 4, loginLocked30dCount: 1,
      loginFailureReasons: [{ source: 'bad_password', label: '密码错误', count: 4 }],
      blacklistEnabled: false,
      blacklistMatches: [{ entryId: 7, kind: 'phone', kindLabel: '手机号黑名单', matchType: 'exact', valueMasked: '138****8001', reason: '风控核查', expiresAt: null, sourceField: '手机号' }],
    },
  })

  const text = wrapper.text()
  // Dual-source status + ban banner + escrow + zero-time safe fallback
  assert.match(text, /福生/)
  assert.match(text, /已禁用/)
  assert.match(text, /已封禁/)
  assert.match(text, /历史禁用账号迁移/)
  assert.match(text, /永久封禁/)
  assert.match(text, /托管冻结余额¥ 5\.5/)
  assert.match(text, /138\*\*\*\*8001/)
  assert.doesNotMatch(text, /0001|1\/1\/1/, 'Go zero timestamp must not render as year 1')

  // Overall-only tiles hidden in single-user mode
  assert.doesNotMatch(text, /用户总数|有账单用户数/)

  // 1-slice pie charts hidden in single-user mode
  const chartTitles = wrapper.findAllComponents({ name: 'PortraitChart' }).map(c => c.props('title'))
  assert.equal(chartTitles.includes('账号状态'), false)
  assert.equal(chartTitles.includes('账号角色'), false)
  assert.equal(chartTitles.includes('账号注册来源'), false)
  assert.equal(chartTitles.includes('账号注册地区'), false)

  // All 6 Tier-B domains rendered
  assert.match(text, /AABBCCDD/)
  assert.match(text, /远程自毁/)
  assert.match(text, /网站用户协议/)
  assert.match(text, /Windows 考试模式协议/)
  assert.match(text, /4\.0 KB/)
  assert.match(text, /¥ 8\.5/)
  assert.match(text, /手机号黑名单/)
  assert.match(text, /未开启（当前仅匹配不拦截）/)

  // Billing trend switcher switches from daily -> monthly with ZERO extra HTTP requests
  assert.equal(chartTitles[0], '近 30 天账单趋势')
  const monthlyInput = wrapper.get('[aria-label="账单趋势统计范围"] input[value="monthly"]')
  await monthlyInput.setValue()
  await settle()
  assert.equal(requests.length, 1, 'switching billing trend to all-time monthly must not send another HTTP request')
  const switchedChart = wrapper.findAllComponents({ name: 'PortraitChart' })[0]
  assert.equal(switchedChart.props('title'), '全部历史账单趋势（按月）')
  assert.deepEqual(switchedChart.props('options').xAxis.data, ['2026-10', '2027-01'])

  // Quick-jump to user-bans carries userId=611
  const banBtn = wrapper.findAll('button').find(b => b.text().replace(/\s/g, '') === '账号封禁')
  assert.ok(banBtn)
  await banBtn.trigger('click')
  await settle()
  assert.equal(router.currentRoute.value.path, '/user-bans')
  assert.equal(router.currentRoute.value.query.userId, '611')
})

test('invalid ?userId= query shows friendly alert without silently loading overview, and overview shows extension empty-state disambiguation', async () => {
  const { wrapper, router } = await mountPortrait('/user-portrait?userId=not-a-number')
  assert.equal(requests.length, 0, 'invalid ?userId= must not silently fetch overview')
  assert.match(wrapper.text(), /目标用户参数「not-a-number」无效/)

  const backBtn = wrapper.findAll('button').find(b => b.text().includes('查看全站整体画像'))
  assert.ok(backBtn)
  await backBtn.trigger('click')
  await settle()
  assert.equal(router.currentRoute.value.path, '/user-portrait')
  assert.equal(requests.length, 1)
  assert.equal(requests[0].url, '/api/admin/portrait/overview')

  const emptyHours = Array.from({ length: 24 }, (_, hour) => ({ hour, devices: 0 }))
  await finishLatest({
    scope: 'overall',
    targetUserId: 0,
    generatedAt: '2027-01-02T08:00:00Z',
    totals: { userCount: 5 },
    extensionSwitchTotals: { enabled: 4, disabled: 0, unknown: null, days: 30, hours: emptyHours, allHours: emptyHours },
  })
  const extView = wrapper.get('[data-extension-overview]').text()
  assert.match(extView, /仅统计用户主动从关切到开的操作/)
  assert.match(extView, /近 30 天暂无开启记录/)
  assert.doesNotMatch(extView, /在线|用户数|账号数/)
})
