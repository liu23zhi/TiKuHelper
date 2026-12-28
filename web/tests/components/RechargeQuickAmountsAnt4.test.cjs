const { test, after, afterEach } = require('node:test')
const assert = require('node:assert/strict')
require('../helpers/vue-dom.cjs')
globalThis.getComputedStyle = window.getComputedStyle
const { mount, flushPromises } = require('@vue/test-utils')
const { nextTick } = require('vue')
const { createMemoryHistory, createRouter } = require('vue-router')
const Antd = require('ant-design-vue')
const axios = require('axios')
const user = require('../../src/utils/currentUser.js')

const originalAdapter = axios.defaults.adapter
const admin = { id: 91011, role: 'admin', username: 'fixture-quick-admin', status: 'enabled' }
const ordinary = { id: 91012, role: 'user', username: 'fixture-quick-user', status: 'enabled', balance: 15 }
const requests = []
let respond = null

axios.defaults.adapter = async config => {
  const req = {
    url: config.url,
    method: String(config.method || 'get').toLowerCase(),
    body: config.data ? JSON.parse(config.data) : undefined,
  }
  requests.push(req)
  const reply = await respond?.(req)
  if (!reply) throw new Error('意外接口 ' + req.method + ' ' + req.url)
  return { ...reply, config, headers: {}, request: { memoryOnly: true } }
}
after(() => { axios.defaults.adapter = originalAdapter })

const UserLevelPage = require('../../src/pages/UserLevel/index.vue')
const UserUsagePage = require('../../src/pages/UserUsage/index.vue')
const mounted = []

async function settle() {
  await nextTick()
  await flushPromises()
  await nextTick()
  await flushPromises()
}

afterEach(async () => {
  for (const { wrapper, router } of mounted.splice(0)) {
    wrapper.unmount()
    if (router) router.options.history.destroy()
  }
  Antd.message.destroy()
  user.clearStoredCurrentUser()
  requests.length = 0
  respond = null
  document.body.replaceChildren()
  await settle()
})

test('UserLevel links quick amounts with draft promotion tiers, supports percent/amount HOT badges, and saves cleanly', async () => {
  const initialTiers = [
    { id: 1, threshold: 20, rate: 0.5, enabled: true, sortOrder: 1 },
    { id: 2, threshold: 100, rate: 0.2, enabled: true, sortOrder: 2 },
    { id: 3, threshold: 500, rate: 0.8, enabled: false, sortOrder: 3 },
  ]
  const initialQuick = {
    showBonusBadge: true,
    badgeDisplayMode: 'percent',
    items: [
      { amount: 10, showBonusBadge: true, badgeDisplayMode: 'custom', customBadgeText: '首充推荐' },
      { amount: 20, showBonusBadge: true, badgeDisplayMode: 'amount', customBadgeText: '' },
      { amount: 100, showBonusBadge: true, badgeDisplayMode: 'inherit', customBadgeText: '' },
    ],
  }
  respond = req => {
    if (req.method === 'get' && req.url === '/api/admin/user-levels') {
      return { status: 200, data: { data: [] } }
    }
    if (req.method === 'get' && req.url === '/api/admin/recharge-promotion-tiers') {
      return {
        status: 200,
        data: { source: 'table', rows: initialTiers, effective: initialTiers.slice(0, 2), quickAmounts: initialQuick },
      }
    }
    if (req.method === 'put' && req.url === '/api/admin/recharge-quick-amounts') {
      return { status: 200, data: { config: req.body, options: [], tiers: initialTiers.slice(0, 2) } }
    }
    return null
  }

  user.setStoredCurrentUser(admin)
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/user-levels', component: UserLevelPage }] })
  await router.push('/user-levels')
  await router.isReady()
  const wrapper = mount(UserLevelPage, { attachTo: document.body, global: { plugins: [Antd, router] } })
  mounted.push({ wrapper, router })
  await settle()

  const preview = () => wrapper.get('[data-user-level-quick-preview]')
  const badges = () => preview().findAll('.recharge-hot-badge').map(node => ({
    hot: node.get('.recharge-hot-badge__hot').text().trim(),
    text: node.get('.recharge-hot-badge__text').text().trim(),
  }))

  // 10 未命中档位但配置了自定义文本「首充推荐」；20 按金额显示「赠送 10元」；100 跟随默认按比例显示「赠送 20%」。
  assert.deepEqual(badges(), [
    { hot: 'HOT', text: '首充推荐' },
    { hot: 'HOT', text: '赠送 10元' },
    { hot: 'HOT', text: '赠送 20%' },
  ])

  // 实时联动未保存的赠送档位草稿：把 100 档比例改为 50%，预览立即更新为「赠送 50%」。
  wrapper.vm.updateTierRow(wrapper.vm.tierRows[1], 'ratePercent', 50)
  await nextTick()
  assert.deepEqual(badges(), [
    { hot: 'HOT', text: '首充推荐' },
    { hot: 'HOT', text: '赠送 10元' },
    { hot: 'HOT', text: '赠送 50%' },
  ])

  // 关闭全局爆炸标签开关：所有右上角标签（含自定义文本）立即隐藏。
  wrapper.vm.updateQuickGlobal('showBonusBadge', false)
  await nextTick()
  assert.deepEqual(badges(), [])

  // 重新开启并按启用档位填充：仅导入启用的 20 与 100，保留 20 的按金额偏好，跳过停用的 500。
  wrapper.vm.updateQuickGlobal('showBonusBadge', true)
  wrapper.vm.fillQuickAmountsFromTiers()
  await nextTick()
  assert.deepEqual(wrapper.vm.quickRows.map(row => [row.amount, row.badgeDisplayMode]), [
    [20, 'amount'],
    [100, 'inherit'],
  ])
  assert.deepEqual(badges(), [
    { hot: 'HOT', text: '赠送 10元' },
    { hot: 'HOT', text: '赠送 50%' },
  ])

  // 新增自定义文本项时若留空则在客户端即拦截，不发 PUT 请求。
  wrapper.vm.addQuickAmountRow()
  wrapper.vm.updateQuickAmountRow(wrapper.vm.quickRows[2], 'amount', 200)
  wrapper.vm.updateQuickAmountRow(wrapper.vm.quickRows[2], 'badgeDisplayMode', 'custom')
  wrapper.vm.updateQuickAmountRow(wrapper.vm.quickRows[2], 'customBadgeText', '   ')
  await wrapper.vm.saveQuickAmounts()
  assert.match(wrapper.vm.quickError, /自定义文本/)
  assert.equal(requests.some(req => req.method === 'put'), false)

  // 填写自定义文本后实时预览显示并成功保存。
  wrapper.vm.updateQuickAmountRow(wrapper.vm.quickRows[2], 'customBadgeText', '超值推荐')
  await nextTick()
  assert.deepEqual(badges(), [
    { hot: 'HOT', text: '赠送 10元' },
    { hot: 'HOT', text: '赠送 50%' },
    { hot: 'HOT', text: '超值推荐' },
  ])
  await wrapper.vm.saveQuickAmounts()
  const putReq = requests.find(req => req.method === 'put' && req.url === '/api/admin/recharge-quick-amounts')
  assert.ok(putReq)
  assert.deepEqual(putReq.body, {
    showBonusBadge: true,
    badgeDisplayMode: 'percent',
    items: [
      { amount: 20, showBonusBadge: true, badgeDisplayMode: 'amount', customBadgeText: '' },
      { amount: 100, showBonusBadge: true, badgeDisplayMode: 'inherit', customBadgeText: '' },
      { amount: 200, showBonusBadge: true, badgeDisplayMode: 'custom', customBadgeText: '超值推荐' },
    ],
  })
  assert.match(wrapper.vm.actionNotice, /快捷金额与赠送标签已保存/)
})

test('UserUsage renders configured quick amounts with top-right HOT explosion badges and bonus preview', async () => {
  respond = req => {
    if (req.url === '/api/user/info') {
      return {
        status: 200,
        data: {
          ...ordinary,
          minRechargeAmount: 1,
          rechargePromotionTiers: [
            { threshold: 20, rate: 0.5 },
            { threshold: 100, rate: 0.5 },
          ],
          rechargeQuickAmounts: [
            { amount: 10, showBonusBadge: true, badgeDisplayMode: 'custom', badgeText: '首充推荐', matchedTier: false },
            { amount: 20, showBonusBadge: true, badgeDisplayMode: 'amount', badgeText: '赠送 10元', matchedTier: true, tierThreshold: 20, tierRate: 0.5, giftAmount: 10 },
            { amount: 50, showBonusBadge: false, badgeDisplayMode: 'percent', matchedTier: true, tierThreshold: 20, tierRate: 0.5, giftAmount: 25 },
            { amount: 100, showBonusBadge: true, badgeDisplayMode: 'percent', badgeText: '赠送 50%', matchedTier: true, tierThreshold: 100, tierRate: 0.5, giftAmount: 50 },
          ],
        },
      }
    }
    if (req.url.startsWith('/api/billing-records')) {
      return { status: 200, data: { data: [], total: 0, page: 1, pageSize: 10, summary: { currentPageAmount: 0 } } }
    }
    if (req.url === '/api/payment-methods') {
      return { status: 200, data: [{ id: 1, name: '测试支付', enabled: true, sort: 0, epayType: 'alipay', iconSvg: '' }] }
    }
    return null
  }

  user.setStoredCurrentUser(ordinary)
  const wrapper = mount(UserUsagePage, { attachTo: document.body, global: { plugins: [Antd] } })
  mounted.push({ wrapper })
  await settle()

  const buttons = wrapper.findAll('.recharge-quick-amount')
  assert.equal(buttons.length, 4)
  assert.equal(buttons[0].get('.recharge-hot-badge__hot').text().trim(), 'HOT')
  assert.equal(buttons[0].get('.recharge-hot-badge__text').text().trim(), '首充推荐')
  assert.equal(buttons[1].get('.recharge-hot-badge__hot').text().trim(), 'HOT')
  assert.equal(buttons[1].get('.recharge-hot-badge__text').text().trim(), '赠送 10元')
  assert.equal(buttons[2].find('.recharge-hot-badge').exists(), false)
  assert.equal(buttons[3].get('.recharge-hot-badge__hot').text().trim(), 'HOT')
  assert.equal(buttons[3].get('.recharge-hot-badge__text').text().trim(), '赠送 50%')

  // 点击 100 元快捷按钮：填充充值金额并展示预计赠送提示。
  await buttons[3].trigger('click')
  await nextTick()
  assert.equal(wrapper.vm.rechargeAmount, 100)
  assert.match(wrapper.get('.recharge-bonus-preview').text(), /预计赠送 ¥50.*满 ¥100.*50%/)
})

test('UserUsage hides quick amount buttons when admin explicitly clears them', async () => {
  respond = req => {
    if (req.url === '/api/user/info') {
      return {
        status: 200,
        data: {
          ...ordinary,
          minRechargeAmount: 1,
          rechargePromotionTiers: [],
          rechargeQuickAmounts: [],
        },
      }
    }
    if (req.url.startsWith('/api/billing-records')) {
      return { status: 200, data: { data: [], total: 0, page: 1, pageSize: 10, summary: { currentPageAmount: 0 } } }
    }
    if (req.url === '/api/payment-methods') {
      return { status: 200, data: [] }
    }
    return null
  }

  user.setStoredCurrentUser(ordinary)
  const wrapper = mount(UserUsagePage, { attachTo: document.body, global: { plugins: [Antd] } })
  mounted.push({ wrapper })
  await settle()

  assert.equal(wrapper.find('.recharge-quick-amounts').exists(), false)
})
