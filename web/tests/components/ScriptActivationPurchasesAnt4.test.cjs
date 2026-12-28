const assert = require('node:assert/strict')
const Module = require('node:module')
const { afterEach, test } = require('node:test')
const { setTimeout: delay } = require('node:timers/promises')
require('../helpers/vue-dom.cjs')
global.getComputedStyle = element => window.getComputedStyle(element)
const { flushPromises, mount } = require('@vue/test-utils')
const Antd = require('ant-design-vue')
const user = require('../../src/utils/currentUser.js')
const { clearScriptPurchaseIntent } = require('../../src/utils/scriptPurchaseIntent.mjs')

const firstAccount = { id: 111, username: 'purchase_owner' }
const secondAccount = { id: 222, username: 'other_owner' }
const quote = '12.345678'
const okay = data => ({ status: 200, data })
const codeFor = digit => `sac_${digit.repeat(64)}`
const receipt = (entitlementId, code, status = 'unused') => ({
  entitlementId, code, status, price: quote, createdAt: '2026-11-20T04:00:00Z',
})
const history = (items, total = items.length) => okay({ items, total })
const historyRequests = []
const activityRequests = []
const purchaseRequests = []
const mounts = new Set()
let readHistory = async () => history([])
const activity = (id, action, scriptName, restored) => ({
  id, action, entitlementId: 401, scriptId: id + 100, scriptName, restored,
  createdAt: '2026-11-20T04:00:00Z',
})
const activityHistory = (records, total = records.length) => okay({ records, total })
let readActivity = async () => activityHistory([])
const offer = price => okay({ enabled: true, price })
let readOffer = async () => offer(quote)

const apiPath = require.resolve('../../src/api/TikuComponentApi.js')
const api = new Module(apiPath)
api.loaded = true
api.exports = {
  getScriptActivationCodePrice: () => readOffer(),
  getScriptActivationCodePurchases(params) {
    historyRequests.push(params)
    return readHistory(params)
  },
  getScriptActivationCodeRecords(params) {
    activityRequests.push(params)
    return readActivity(params)
  },
  purchaseScriptActivationCode(key, quotedPrice) {
    return new Promise((resolve, reject) => purchaseRequests.push({ key, quotedPrice, resolve, reject }))
  },
}
require.cache[apiPath] = api
const Purchases = require('../../src/pages/ScriptManagement/ScriptActivationPurchases.vue')

async function open(account = firstAccount) {
  user.setStoredCurrentUser(account)
  const wrapper = mount(Purchases, {
    attachTo: document.body,
    global: { plugins: [Antd] },
    props: { canUse: () => true },
  })
  mounts.add(wrapper)
  await flushPromises()
  return wrapper
}

function unmount(wrapper) {
  wrapper.unmount()
  mounts.delete(wrapper)
}

function button(label, scope = document) {
  const element = [...scope.querySelectorAll('button')].find(item => item.textContent.replace(/\s+/g, '') === label)
  assert.ok(element, `expected a native button named ${label}`)
  return element
}

function find(selector) {
  const element = document.querySelector(selector)
  assert.ok(element, `expected a DOM element matching ${selector}`)
  return element
}

async function showTab(label) {
  const tab = [...document.querySelectorAll('[role="tab"]')].find(item => item.textContent.trim() === label)
  assert.ok(tab, `expected a tab named ${label}`)
  tab.click()
  await flushPromises()
  assert.equal(tab.getAttribute('aria-selected'), 'true')
  return find('[role="tabpanel"]:not([aria-hidden="true"])')
}

const buyButton = 'button[data-standalone-activation-buy]'
const purchasePopup = '.ant-popconfirm:not(.ant-popover-hidden)'

async function openPurchaseConfirmation() {
  const trigger = find(buyButton)
  assert.equal(trigger.disabled, false)
  trigger.click()
  const deadline = Date.now() + 2000
  while (!document.querySelector(purchasePopup) && Date.now() < deadline) await delay(10)
  assert.match(find(`${purchasePopup} .ant-popconfirm-message-title`).textContent, /确认从钱包购买一次性激活码/)
  return find(purchasePopup)
}

async function confirmPurchase(quotedPrice) {
  const popup = await openPurchaseConfirmation()
  if (quotedPrice) assert.ok(popup.querySelector('.ant-popconfirm-description').textContent.includes(`¥${quotedPrice}`))
  find(`${purchasePopup} .ant-popconfirm-buttons button.ant-btn-primary`).click()
  await flushPromises()
}

afterEach(async () => {
  for (const wrapper of mounts) unmount(wrapper)
  Antd.message.destroy()
  await flushPromises()
  document.body.replaceChildren()
  delete navigator.clipboard
  user.clearStoredCurrentUser()
  clearScriptPurchaseIntent(firstAccount.id)
  clearScriptPurchaseIntent(secondAccount.id)
  historyRequests.length = 0
  activityRequests.length = 0
  purchaseRequests.length = 0
  readHistory = async () => history([])
  readActivity = async () => activityHistory([])
  readOffer = async () => offer(quote)
})

test('activation records show separate purchase, use and deletion tabs and refresh each record source', async () => {
  const restoredCode = codeFor('a')
  readHistory = async () => history([receipt(401, restoredCode, 'used')])
  readActivity = async ({ action }) => activityHistory(action === 'use'
    ? [activity(1, 'use', '创建过的脚本')]
    : [activity(2, 'delete', '未兑换的已删除脚本', true), activity(3, 'delete', '已兑换的已删除脚本', false)])
  const wrapper = await open()
  assert.equal(wrapper.findComponent(Antd.Modal).props('title'), '激活码记录')
  assert.ok(find(buyButton))
  assert.match(find('tr[data-row-key="401"]').textContent, /激活码编号：401/)
  assert.equal(button('填入新建脚本', find('tr[data-row-key="401"]')).disabled, true)

  const usePanel = await showTab('使用记录')
  assert.match(usePanel.textContent, /创建过的脚本/)
  assert.match(usePanel.textContent, /激活码编号[：:]?\s*401/)
  assert.doesNotMatch(usePanel.textContent, /已删除脚本/)

  const deletionPanel = await showTab('删除记录')
  assert.match(deletionPanel.textContent, /未兑换的已删除脚本.*已恢复为有效状态/)
  assert.match(deletionPanel.textContent, /已兑换的已删除脚本.*未恢复/)
  assert.doesNotMatch(deletionPanel.textContent, /创建过的脚本/)
  assert.doesNotMatch(deletionPanel.textContent, new RegExp(restoredCode))

  readHistory = async () => history([receipt(401, restoredCode)])
  readActivity = async ({ action }) => activityHistory(action === 'use'
    ? [activity(1, 'use', '创建过的脚本')]
    : [activity(4, 'delete', '新删除的脚本', true)])
  button('刷新').click()
  await flushPromises()
  assert.match(deletionPanel.textContent, /新删除的脚本/)
  assert.deepEqual(historyRequests, Array(2).fill({ page: 1, pageSize: 10 }))
  for (const action of ['use', 'delete']) assert.deepEqual(activityRequests.filter(item => item.action === action), Array(2).fill({ action, page: 1, pageSize: 10 }))
  await showTab('购买记录')
  assert.equal(button('填入新建脚本', find('tr[data-row-key="401"]')).disabled, false)
})

test('use history pages independently and an in-flight activity read cannot expose a previous account', async () => {
  let resolvePreviousAccount
  readActivity = ({ action, page }) => {
    if (action === 'delete') return activityHistory([activity(20, 'delete', '旧账号删除脚本', true)])
    if (page === 2) return new Promise(resolve => { resolvePreviousAccount = resolve })
    return activityHistory(Array.from({ length: 10 }, (_, index) => activity(index + 1, 'use', `旧账号脚本${index}`)), 11)
  }
  const first = await open()
  const panel = await showTab('使用记录')
  panel.querySelector('.ant-pagination-item-2').click()
  await flushPromises()
  assert.deepEqual(activityRequests.at(-1), { action: 'use', page: 2, pageSize: 10 })
  assert.equal(activityRequests.filter(item => item.action === 'delete').length, 1)
  assert.equal(historyRequests.length, 1)

  user.setStoredCurrentUser(secondAccount)
  await flushPromises()
  assert.doesNotMatch(document.body.textContent, /旧账号/)
  unmount(first)
  readActivity = async ({ action }) => activityHistory(action === 'use' ? [activity(31, 'use', '新账号脚本')] : [])
  await open(secondAccount)
  resolvePreviousAccount(activityHistory([activity(11, 'use', '旧账号迟到的脚本')], 11))
  await flushPromises()
  assert.match((await showTab('使用记录')).textContent, /新账号脚本/)
  assert.doesNotMatch(document.body.textContent, /旧账号/)
})

test('reopening purchase history restores codes for copying and filling a new script', async () => {
  const unusedCode = codeFor('a')
  const usedCode = codeFor('b')
  readHistory = async () => history([receipt(1, unusedCode), receipt(2, usedCode, 'used')])
  const first = await open()
  assert.equal(find('tr[data-row-key="1"] code').textContent, unusedCode)

  button('关闭').click()
  await flushPromises()
  assert.deepEqual(first.emitted('close'), [[]])
  unmount(first)
  assert.doesNotMatch(document.body.textContent, new RegExp(unusedCode))

  const reopened = await open()
  assert.deepEqual(historyRequests, [{ page: 1, pageSize: 10 }, { page: 1, pageSize: 10 }])
  const unused = find('tr[data-row-key="1"]')
  const used = find('tr[data-row-key="2"]')
  assert.equal(unused.querySelector('code').textContent, unusedCode)
  assert.equal(used.querySelector('code').textContent, usedCode)
  assert.equal(button('填入新建脚本', used).disabled, true)

  const copies = []
  Object.defineProperty(navigator, 'clipboard', {
    configurable: true,
    value: { writeText: async code => { copies.push(code) } },
  })
  button('复制', unused).click()
  button('填入新建脚本', used).click()
  button('填入新建脚本', unused).click()
  await flushPromises()
  assert.deepEqual(copies, [unusedCode])
  assert.deepEqual(reopened.emitted('use'), [[unusedCode]])
  assert.equal(purchaseRequests.length, 0)
})

test('retrying an uncertain purchase after reopening uses the same key and quote', async () => {
  const purchasedCode = codeFor('c')
  const first = await open()
  await confirmPurchase()
  assert.equal(purchaseRequests.length, 1)
  assert.match(purchaseRequests[0].key, /^script-activation-purchase-[a-f0-9]{32}$/)
  assert.equal(purchaseRequests[0].quotedPrice, quote)

  purchaseRequests[0].reject(new Error('购买请求超时'))
  await flushPromises()
  assert.match(find('.ant-alert-error').textContent, /购买请求超时/)
  button('关闭').click()
  await flushPromises()
  unmount(first)

  await open()
  await confirmPurchase()
  assert.equal(purchaseRequests.length, 2)
  assert.equal(purchaseRequests[1].key, purchaseRequests[0].key)
  assert.equal(purchaseRequests[1].quotedPrice, purchaseRequests[0].quotedPrice)

  readHistory = async () => history([receipt(3, purchasedCode)])
  purchaseRequests[1].resolve(okay({ entitlementId: 3, code: purchasedCode }))
  await flushPromises()
  assert.equal(find('.ant-alert-success code').textContent, purchasedCode)
  assert.equal(find('tr[data-row-key="3"] code').textContent, purchasedCode)
  assert.deepEqual(historyRequests, Array(3).fill({ page: 1, pageSize: 10 }))
})

test('a 409 price change refreshes the quote and requires a new explicit purchase confirmation', async () => {
  const newQuote = '13.654321'
  const newCode = codeFor('6')
  await open()
  await confirmPurchase(quote)
  assert.equal(purchaseRequests.length, 1)
  assert.equal(purchaseRequests[0].quotedPrice, quote)

  let resolveOffer
  readOffer = () => new Promise(resolve => { resolveOffer = resolve })
  purchaseRequests[0].resolve({ status: 409, data: { code: 'SCRIPT_ACTIVATION_PRICE_CHANGED', message: '价格已变更' } })
  await flushPromises()
  assert.equal(historyRequests.length, 2)
  assert.equal(find(buyButton).disabled, true)
  assert.equal(purchaseRequests.length, 1)

  readOffer = async () => offer(newQuote)
  resolveOffer(offer(newQuote))
  await flushPromises()
  assert.match(find('.ant-alert-error').textContent, /价格已变更/)
  assert.ok(find(buyButton).textContent.includes(`¥${newQuote}`))
  assert.equal(purchaseRequests.length, 1)

  await confirmPurchase(newQuote)
  assert.equal(purchaseRequests.length, 2)
  assert.notEqual(purchaseRequests[1].key, purchaseRequests[0].key)
  assert.equal(purchaseRequests[1].quotedPrice, newQuote)

  readHistory = async () => history([{ ...receipt(8, newCode), price: newQuote }])
  purchaseRequests[1].resolve(okay({ entitlementId: 8, code: newCode }))
  await flushPromises()
  assert.equal(find('tr[data-row-key="8"] code').textContent, newCode)
})

test('an account switch hides previous records and discards a late history response', async () => {
  const visibleCode = codeFor('d')
  const lateCode = codeFor('e')
  const otherCode = codeFor('f')
  readHistory = async () => history([receipt(4, visibleCode)])
  const first = await open()
  assert.equal(find('tr[data-row-key="4"] code').textContent, visibleCode)

  let resolveHistory
  readHistory = () => new Promise(resolve => { resolveHistory = resolve })
  button('刷新').click()
  await flushPromises()
  assert.equal(historyRequests.length, 2)

  user.setStoredCurrentUser(secondAccount)
  await flushPromises()
  assert.doesNotMatch(document.body.textContent, new RegExp(visibleCode))
  unmount(first)
  readHistory = async () => history([receipt(6, otherCode)])
  await open(secondAccount)
  resolveHistory(history([receipt(5, lateCode)]))
  await flushPromises()

  assert.equal(find('tr[data-row-key="6"] code').textContent, otherCode)
  assert.doesNotMatch(document.body.textContent, new RegExp(lateCode))
})

test('a late purchase result after an account switch cannot publish a code or reload history', async () => {
  const oldCode = codeFor('1')
  await open()
  await confirmPurchase()
  assert.equal(purchaseRequests.length, 1)

  user.setStoredCurrentUser(secondAccount)
  await flushPromises()
  purchaseRequests[0].resolve(okay({ entitlementId: 7, code: oldCode }))
  await flushPromises()

  assert.doesNotMatch(document.body.textContent, new RegExp(oldCode))
  assert.equal(document.querySelector('.ant-alert-success'), null)
  assert.deepEqual(historyRequests, [{ page: 1, pageSize: 10 }])
})

test('native pagination requests the selected page and shows that page’s records', async () => {
  const firstCode = codeFor('3')
  const secondCode = codeFor('4')
  const firstPage = Array.from({ length: 10 }, (_, index) => receipt(index + 10, index ? codeFor('5') : firstCode))
  readHistory = async ({ page }) => history(page === 1 ? firstPage : [receipt(20, secondCode, 'frozen')], 11)
  await open()
  assert.equal(find('tr[data-row-key="10"] code').textContent, firstCode)

  find('.ant-pagination-item-2 a').click()
  await flushPromises()

  assert.deepEqual(historyRequests, [{ page: 1, pageSize: 10 }, { page: 2, pageSize: 10 }])
  assert.equal(find('.ant-pagination-item-active').textContent, '2')
  assert.equal(find('tr[data-row-key="20"] code').textContent, secondCode)
  assert.equal(document.querySelector('tr[data-row-key="10"]'), null)
  assert.equal(button('填入新建脚本', find('tr[data-row-key="20"]')).disabled, true)
})

test('buying waits for a pending page and returns to the latest receipts after purchase', async () => {
  const newCode = codeFor('7')
  const secondCode = codeFor('8')
  const firstPage = Array.from({ length: 10 }, (_, index) => receipt(index + 10, codeFor('9')))
  let resolvePage
  let purchased = false
  readHistory = ({ page }) => {
    if (page === 2) return new Promise(resolve => { resolvePage = resolve })
    if (purchased) return Promise.resolve(history([receipt(21, newCode), ...firstPage.slice(0, 9)], 12))
    return Promise.resolve(history(firstPage, 11))
  }
  await open()

  const popup = await openPurchaseConfirmation()
  const confirm = popup.querySelector('.ant-popconfirm-buttons button.ant-btn-primary')
  find('.ant-pagination-item-2 a').click()
  await flushPromises()
  assert.deepEqual(historyRequests, [{ page: 1, pageSize: 10 }, { page: 2, pageSize: 10 }])
  assert.equal(find(buyButton).disabled, true)
  assert.equal(confirm.isConnected, true)
  find(buyButton).click()
  confirm.click()
  await flushPromises()
  assert.equal(purchaseRequests.length, 0, 'an open confirmation cannot bypass the pending page guard')

  resolvePage(history([receipt(20, secondCode)], 11))
  await flushPromises()
  assert.equal(find('tr[data-row-key="20"] code').textContent, secondCode)
  await confirmPurchase()
  assert.equal(purchaseRequests.length, 1)
  find('.ant-pagination-item-1 a').click()
  await flushPromises()
  assert.equal(historyRequests.length, 2, 'pagination cannot start another read during the purchase')

  purchased = true
  purchaseRequests[0].resolve(okay({ entitlementId: 21, code: newCode }))
  await flushPromises()
  assert.deepEqual(historyRequests, [{ page: 1, pageSize: 10 }, { page: 2, pageSize: 10 }, { page: 1, pageSize: 10 }])
  assert.equal(find('.ant-pagination-item-active').textContent, '1')
  assert.equal(find('tr[data-row-key="21"] code').textContent, newCode)
  assert.equal(document.querySelector('tr[data-row-key="20"]'), null)
})

test('two activation codes bound to one script have independent use rows, including after a refresh', async () => {
  const first = activity(11, 'use', '旧名称')
  const second = { ...first, scriptName: '新名称', entitlementId: 402 }
  readActivity = async ({ action }) => activityHistory(action === 'use' ? [second, first] : [])
  await open()
  const panel = await showTab('使用记录')
  const shown = () => [...panel.querySelectorAll('.record-list li')].map(node => node.textContent)
  assert.equal(shown().length, 2)
  assert.match(shown()[0], /新名称.*402/)
  assert.match(shown()[1], /旧名称.*401/)
  readActivity = async ({ action }) => activityHistory(action === 'use' ? [first] : [])
  button('刷新').click(); await flushPromises()
  assert.equal(shown().length, 1)
  assert.match(shown()[0], /旧名称.*401/)
})
