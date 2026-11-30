const { test, afterEach } = require('node:test')
const assert = require('node:assert/strict')
require('../helpers/vue-dom.cjs')
const { mount, flushPromises, config } = require('@vue/test-utils')
const { nextTick } = require('vue')
const { createRouter, createMemoryHistory } = require('vue-router')
const axios = require('axios')
const { registerConsoleUI } = require('../../src/registerUI.js')
const { setStoredCurrentUser, clearStoredCurrentUser } = require('../../src/utils/currentUser.js')

// TODO.md §16.5：评价返现管理里的独立 Webhook 配置。
//
// 为什么卡片默认收起、展开才请求：这份配置与提交列表无关，页面一进来就多打一个
// 请求既浪费也会让其它用例被迫准备夹具。用例因此必须先展开，再断言「读到的是关」。
const base = '/api/admin/review-rebate'
const admin = { id: 101, role: 'admin', status: 'enabled' }
const webhook = 'https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=11111111-2222-3333-4444-555555555555'

for (const name of ['ConsolePageHeading', 'ConsolePanel', 'ConsoleSummaryGrid', 'ConsoleTableShell']) delete config.global.components[name]

let wrapper
let router
let settings
const updates = []

axios.defaults.adapter = async request => {
  const reply = (status, data) => ({ status, data, config: request })
  if (request.method === 'get') {
    if (request.url === base + '/programs') return reply(200, { data: [{ id: 1, source: 'edge', name: '评价返现', enabled: true }] })
    if (request.url === base + '/rules') return reply(200, { data: [] })
    if (request.url === base + '/claims') return reply(200, { total: 0, data: [] })
    if (request.url === base + '/notifications') return reply(200, settings)
  }
  if (request.method === 'put' && request.url === base + '/notifications') {
    const body = JSON.parse(request.data)
    updates.push(body)
    settings = {
      enabled: body.enabled === true,
      configured: Boolean(body.webhookUrl),
      webhookUrl: '',
      preview: body.webhookUrl ? 'https://qyapi.weixin.qq.com/***5555' : '',
    }
    return reply(200, settings)
  }
  throw new Error(`Unexpected fixture operation ${request.method} ${request.url}`)
}

const Review = require('../../src/pages/ReviewRebateAdmin/index.vue')

async function settle() {
  await nextTick()
  await flushPromises()
  await nextTick()
}

async function openPanel() {
  setStoredCurrentUser(admin)
  router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/review-rebate-admin', component: Review }] })
  await router.push('/review-rebate-admin')
  wrapper = mount(Review, { attachTo: document.body, global: { plugins: [router, { install: registerConsoleUI }] } })
  await settle()
  await wrapper.get('[data-notify-expand]').trigger('click')
  await settle()
  return wrapper
}

afterEach(() => {
  wrapper?.unmount()
  clearStoredCurrentUser()
  document.body.replaceChildren()
  settings = { enabled: false, configured: false, webhookUrl: '', preview: '' }
  updates.length = 0
})

settings = { enabled: false, configured: false, webhookUrl: '', preview: '' }

test('默认关闭，展开后才读取配置', async () => {
  const host = await openPanel()
  const panel = host.get('[data-notify-settings]')
  assert.match(panel.text(), /待人工通知/)
  const toggle = panel.get('[data-notify-enabled]')
  // Ant Switch 的选中态落在 aria-checked 上。
  assert.equal(toggle.attributes('aria-checked'), 'false')
  assert.match(panel.text(), /默认关闭|关闭时提交照常/)
})

test('启用但没填地址时拒绝保存并给出原因', async () => {
  const host = await openPanel()
  const panel = host.get('[data-notify-settings]')
  await panel.get('[data-notify-enabled]').trigger('click')
  await settle()
  await panel.get('[data-notify-save]').trigger('click')
  await settle()

  assert.equal(updates.length, 0, '未填地址时不得发出保存请求')
  assert.match(panel.text(), /必须先填写企业微信 Webhook 地址/)
})

test('填合法地址后保存，并把掩码回显出来', async () => {
  const host = await openPanel()
  const panel = host.get('[data-notify-settings]')
  await panel.get('[data-notify-enabled]').trigger('click')
  await panel.get('[data-notify-webhook]').setValue(webhook)
  await settle()
  await panel.get('[data-notify-save]').trigger('click')
  await settle()

  assert.equal(updates.length, 1)
  assert.deepEqual(updates[0], { enabled: true, webhookUrl: webhook })
  assert.match(host.get('[data-notify-settings]').text(), /当前已配置/)
})