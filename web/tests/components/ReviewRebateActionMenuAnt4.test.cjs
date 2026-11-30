const { test, afterEach } = require('node:test')
const assert = require('node:assert/strict')
const { setViewport } = require('../helpers/vue-dom.cjs')
const { mount, flushPromises, config } = require('@vue/test-utils')
const { nextTick } = require('vue')
const { createRouter, createMemoryHistory } = require('vue-router')
const axios = require('axios')
const { registerConsoleUI } = require('../../src/registerUI.js')
const { setStoredCurrentUser, clearStoredCurrentUser } = require('../../src/utils/currentUser.js')

// TODO.md §16.4 第三项 + 第一项的界面面：
//   - 提交列表「操作」列在窄屏必须收进「更多」，不能被横向滚动条截掉；
//   - 规则表必须能看见并编辑「动作」，否则自动处置配不出来。
//
// 为什么必须在组件层钉：操作列的按钮是模板里手写的，服务层再对也管不到它；
// 而「动作」列如果只加在数据里、没加进 columns，界面就是一片空白，
// 运营会以为后端没实现。

const base = '/api/admin/review-rebate'
const row = { id: 42, status: 'pending_review', userId: 102, source: 'edge', username: 'u' }
const admin = { id: 101, role: 'admin', status: 'enabled' }
let rules
for (const name of ['ConsolePageHeading', 'ConsolePanel', 'ConsoleSummaryGrid', 'ConsoleTableShell']) delete config.global.components[name]

let wrapper
let router
axios.defaults.adapter = async request => {
  const reply = (status, data) => ({ status, data, config: request })
  if (request.method === 'get') {
    if (request.url === base + '/programs') return reply(200, { data: [{ id: 1, source: 'edge', name: '评价返现', enabled: true }] })
    if (request.url === base + '/rules') return reply(200, { data: rules })
    if (request.url === base + '/claims') return reply(200, { total: 1, data: [row] })
  }
  throw new Error(`Unexpected fixture operation ${request.method} ${request.url}`)
}

const Review = require('../../src/pages/ReviewRebateAdmin/index.vue')

async function settle() {
  await nextTick()
  await flushPromises()
  await nextTick()
}

async function open() {
  setStoredCurrentUser(admin)
  router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/review-rebate-admin', component: Review }] })
  await router.push('/review-rebate-admin')
  wrapper = mount(Review, { attachTo: document.body, global: { plugins: [router, { install: registerConsoleUI }] } })
  await settle()
  return wrapper
}

const rowOf = id => wrapper.get(`tr[data-row-key="${id}"]`)

afterEach(() => {
  wrapper?.unmount()
  clearStoredCurrentUser()
  document.body.replaceChildren()
  setViewport(1440)
  rules = []
})

rules = []

test('窄屏把批准与拒绝收进更多菜单', async () => {
  setViewport(375)
  await open()

  const cell = rowOf(42)
  const labels = cell.findAll('button').map(button => button.text())
  assert.equal(labels.includes('批准'), false, '窄屏不得并排显示批准')
  assert.equal(labels.includes('拒绝'), false, '窄屏不得并排显示拒绝')

  const more = cell.get('[data-claim-more]')
  assert.match(more.text(), /更多操作/)
  await more.trigger('click')
  await settle()

  // Ant 会在两个中文字之间插空格（「批 准」），断言用宽松匹配。
  const menuText = document.body.textContent || ''
  assert.match(menuText, /批\s*准/)
  assert.match(menuText, /拒\s*绝/)
})

test('宽屏并排显示批准与拒绝', async () => {
  setViewport(1280)
  await open()

  const cell = rowOf(42)
  assert.ok(cell.get('[data-claim-approve]'))
  assert.ok(cell.get('[data-claim-reject]'))
  assert.equal(cell.find('[data-claim-more]').exists(), false)
})

test('规则表展示动作，并在编辑弹窗里可改', async () => {
  rules = [
    { id: 7, programId: 1, minStars: 5, maxStars: 5, minContentScore: 8, maxContentScore: 10, amount: 0.8, priority: 10, enabled: true, action: 'approve', rejectReason: '', remark: '' },
    { id: 8, programId: 1, minStars: 1, maxStars: 2, minContentScore: 1, maxContentScore: 3, amount: 0, priority: 5, enabled: true, action: 'reject', rejectReason: '截图与评价内容不一致', remark: '' },
    { id: 9, programId: 1, minStars: 3, maxStars: 4, minContentScore: 4, maxContentScore: 7, amount: 0.2, priority: 1, enabled: true, action: 'manual', rejectReason: '', remark: '' },
  ]
  await open()

  assert.match(rowOf(7).text(), /自动批准/)
  assert.match(rowOf(8).text(), /自动驳回/)
  assert.match(rowOf(9).text(), /人工复核/)

  // 编辑自动驳回那条：理由输入只在动作=驳回时出现（人工复核不需要理由）。
  const edit = rowOf(8).findAll('button').find(button => button.text() === '编辑')
  await edit.trigger('click')
  await settle()

  const dialog = document.querySelector('[role="dialog"]')
  assert.ok(dialog, '编辑规则必须打开弹窗')
  assert.match(dialog.textContent, /命中后动作/)
  const reasonInput = dialog.querySelector('[data-rule-reject-reason]')
  assert.ok(reasonInput, '动作=驳回时弹窗必须提供驳回理由输入')
  assert.equal(reasonInput.value, '截图与评价内容不一致', '编辑时必须回填既有理由')
})