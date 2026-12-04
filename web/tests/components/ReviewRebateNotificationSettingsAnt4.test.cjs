const { test, afterEach } = require('node:test')
const assert = require('node:assert/strict')
require('../helpers/vue-dom.cjs')
const { mount, flushPromises, config } = require('@vue/test-utils')
const { nextTick } = require('vue')
const { createRouter, createMemoryHistory } = require('vue-router')
const axios = require('axios')
const { registerConsoleUI } = require('../../src/registerUI.js')
const { setStoredCurrentUser, clearStoredCurrentUser } = require('../../src/utils/currentUser.js')

const base = '/api/admin/review-rebate'
const notificationConfigPath = '/api/tickets/config'
const admin = { id: 101, role: 'admin', status: 'enabled' }
const initialSettings = () => ({ enabled: true, configured: true, reviewRebateEnabled: false })

for (const name of ['ConsolePageHeading', 'ConsolePanel', 'ConsoleSummaryGrid', 'ConsoleTableShell']) delete config.global.components[name]

let wrapper
let router
let settings = initialSettings()
let readStatus = 200
let saveStatus = 200
let wrapConfig = true
const reads = []
const updates = []

axios.defaults.adapter = async request => {
  const reply = (status, data) => ({ status, data, config: request })
  if (request.method === 'get') {
    if (request.url === base + '/programs') return reply(200, { data: [{ id: 1, source: 'edge', name: '评价返现', enabled: true }] })
    if (request.url === base + '/rules') return reply(200, { data: [] })
    if (request.url === base + '/claims') return reply(200, { total: 0, data: [] })
    if (request.url === notificationConfigPath) {
      reads.push(request.url)
      return reply(readStatus, wrapConfig ? { data: settings } : settings)
    }
  }
  if (request.method === 'put' && request.url === notificationConfigPath) {
    const body = JSON.parse(request.data)
    updates.push(body)
    if (saveStatus !== 200) return reply(saveStatus, { message: '模拟写入失败' })
    settings = { ...settings, reviewRebateEnabled: body.reviewRebateEnabled }
    return reply(200, wrapConfig ? { data: settings } : settings)
  }
  throw new Error(`Unexpected fixture operation ${request.method} ${request.url}`)
}

const Review = require('../../src/pages/ReviewRebateAdmin/index.vue')

async function settle() {
  await nextTick()
  await flushPromises()
  await nextTick()
}

async function mountPage() {
  setStoredCurrentUser(admin)
  router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/review-rebate-admin', component: Review }] })
  await router.push('/review-rebate-admin')
  wrapper = mount(Review, { attachTo: document.body, global: { plugins: [router, { install: registerConsoleUI }] } })
  await settle()
  return wrapper
}

async function openPanel() {
  if (!wrapper) await mountPage()
  await wrapper.get('[data-notify-expand]').trigger('click')
  await settle()
  return wrapper.get('[data-notify-settings]')
}

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  clearStoredCurrentUser()
  document.body.replaceChildren()
  settings = initialSettings()
  readStatus = saveStatus = 200
  wrapConfig = true
  reads.length = 0
  updates.length = 0
})

test('展开后才读取工单通知配置；默认只关闭本类别，不展示凭据输入', async () => {
  await mountPage()
  assert.deepEqual(reads, [])
  const panel = await openPanel()
  assert.deepEqual(reads, [notificationConfigPath])
  assert.equal(panel.get('[data-notify-enabled]').attributes('aria-checked'), 'false')
  assert.equal(panel.find('[data-notify-webhook]').exists(), false)
  assert.match(panel.text(), /工单管理/)
  assert.match(panel.get('[data-notify-status]').text(), /本类别未开启/)
})

test('通道可用时只更新评价类别布尔值，成功读取直接响应并显示已启用', async () => {
  wrapConfig = false
  const panel = await openPanel()
  await panel.get('[data-notify-enabled]').trigger('click')
  await settle()
  await panel.get('[data-notify-save]').trigger('click')
  await settle()
  assert.deepEqual(updates, [{ reviewRebateEnabled: true }])
  assert.match(panel.get('[data-notify-status]').text(), /已生效/)
})

test('未配置工单通道时禁止开启和提交', async () => {
  settings = { enabled: false, configured: false, reviewRebateEnabled: false }
  const panel = await openPanel()
  const toggle = panel.get('[data-notify-enabled]')
  const saveButton = panel.get('[data-notify-save]')
  assert.equal(toggle.element.disabled, true)
  assert.equal(saveButton.element.disabled, true)
  assert.match(panel.get('[data-notify-status]').text(), /工单通道尚未配置/)
  await toggle.trigger('click')
  await saveButton.trigger('click')
  assert.deepEqual(updates, [])
})

test('工单通道已配置但全局关闭时，可关闭已有类别设置而不改通道', async () => {
  settings = { enabled: false, configured: true, reviewRebateEnabled: true }
  const panel = await openPanel()
  assert.match(panel.get('[data-notify-status]').text(), /已配置.*全局关闭/)
  const toggle = panel.get('[data-notify-enabled]')
  assert.equal(toggle.attributes('aria-checked'), 'true')
  assert.equal(toggle.element.disabled, false)
  await toggle.trigger('click')
  await settle()
  await panel.get('[data-notify-save]').trigger('click')
  await settle()
  assert.deepEqual(updates, [{ reviewRebateEnabled: false }])
  assert.equal(toggle.element.disabled, true)
})

test('读取失败或配置缺少类别状态时不能保存，可收起后重试', async () => {
  // Use a terminal response; retry/backoff for transient GET failures has its own tests.
  readStatus = 422
  const panel = await openPanel()
  assert.equal(panel.get('[data-notify-save]').element.disabled, true)
  assert.match(panel.get('[role="alert"]').text(), /读取通知配置失败/)
  await panel.get('[data-notify-close]').trigger('click')
  readStatus = 200
  settings = { enabled: true, configured: true }
  await openPanel()
  assert.equal(panel.get('[data-notify-save]').element.disabled, true)
  assert.match(panel.get('[role="alert"]').text(), /读取通知配置失败/)
  await panel.get('[data-notify-close]').trigger('click')
  settings = initialSettings()
  await openPanel()
  assert.equal(panel.find('[role="alert"]').exists(), false)
  assert.equal(panel.get('[data-notify-enabled]').element.disabled, false)
  assert.deepEqual(updates, [])
})

test('保存失败保留本次开关但不会误报已生效', async () => {
  saveStatus = 503
  const panel = await openPanel()
  await panel.get('[data-notify-enabled]').trigger('click')
  await settle()
  await panel.get('[data-notify-save]').trigger('click')
  await settle()
  assert.deepEqual(updates, [{ reviewRebateEnabled: true }])
  assert.match(panel.get('[role="alert"]').text(), /保存通知配置失败/)
  assert.match(panel.get('[data-notify-status]').text(), /本类别未开启/)
  assert.equal(panel.get('[data-notify-enabled]').attributes('aria-checked'), 'true')
})
