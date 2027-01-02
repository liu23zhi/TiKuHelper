/* Regression tests for Wave 1: UserList dual-source ban/disabled editor consistency,
 * UserBan active='' -> 'false', Profile closure_pending, UserAccountSummary & UserBanImport statuses. */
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
window.scrollTo = () => {}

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
const UserList = require(path.join(web, 'src/pages/UserList/index.vue'))
const UserBan = require(path.join(web, 'src/pages/UserBan/index.vue'))
const Profile = require(path.join(web, 'src/pages/Profile/index.vue'))
const UserAccountSummary = require(path.join(web, 'src/components/UserAccountSummary.vue'))
const UserBanImport = require(path.join(web, 'src/components/UserBanImport.vue'))

const ADMIN = { id: 1, username: 'root', role: 'admin', status: 'enabled', balance: 10 }
const mounted = []

async function settle() {
  await nextTick()
  await flushPromises()
  await new Promise((resolve) => setTimeout(resolve, 15))
  await nextTick()
  await flushPromises()
}

afterEach(async () => {
  for (const w of mounted.splice(0)) w.unmount()
  Antd.Modal.destroyAll()
  Antd.message.destroy()
  activeAdapter = null
  user.clearStoredCurrentUser()
  window.localStorage.clear()
  window.sessionStorage.clear()
  document.body.replaceChildren()
  await settle()
})

test('UserList edit modal surfaces disabled+banned status, unbans migrated/legacy bans, and re-enables disabled account with status-only PUT', async () => {
  const requests = []
  let activeBanRows = [{ id: 50, userId: 611, reason: '历史禁用账号迁移', source: 'system', bannedBy: 0, expiresAt: null }]
  const listRows = [
    { id: 611, username: '福生', nickname: '福生', role: 'user', status: 'disabled', banned: true, balance: 0, registerSource: 'public' },
    { id: 612, username: 'legacy_ban', nickname: '历史封禁', role: 'user', status: 'banned', banned: true, balance: 0, registerSource: 'public' },
  ]
  activeAdapter = (config) => {
    const body = typeof config.data === 'string' && config.data ? JSON.parse(config.data) : config.data
    requests.push({ method: (config.method || 'get').toLowerCase(), url: config.url, params: config.params, data: body })
    if (config.url === '/api/user' && config.method === 'get') {
      return Promise.resolve({ status: 200, data: { data: listRows, total: listRows.length, page: 1, pageSize: 10 }, headers: {}, config })
    }
    if (config.url === '/api/admin/user-bans' && config.method === 'get') {
      const uid = Number(config.params?.userId)
      const data = uid === 611 ? activeBanRows : []
      return Promise.resolve({ status: 200, data: { data, total: data.length }, headers: {}, config })
    }
    if (config.url === '/api/admin/user-bans/611' && config.method === 'delete') {
      activeBanRows = []
      return Promise.resolve({ status: 200, data: { message: 'ok' }, headers: {}, config })
    }
    if (config.url === '/api/admin/user-bans/612' && config.method === 'delete') {
      return Promise.resolve({ status: 200, data: { message: 'ok' }, headers: {}, config })
    }
    if (config.url === '/api/user/611' && config.method === 'put') {
      return Promise.resolve({ status: 200, data: { ...listRows[0], status: 'enabled' }, headers: {}, config })
    }
    if (config.url === '/api/system-settings') {
      return Promise.resolve({ status: 200, data: { newUserBonusAmount: 0 }, headers: {}, config })
    }
    if (config.url?.startsWith('/api/async-tasks')) {
      return Promise.resolve({ status: 200, data: { data: [], total: 0 }, headers: {}, config })
    }
    return Promise.resolve({ status: 200, data: {}, headers: {}, config })
  }

  user.setStoredCurrentUser(ADMIN)
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/userlist', component: { render: () => h('div') } }] })
  await router.push('/userlist')
  await router.isReady()

  const w = mount(UserList, { attachTo: document.body, global: { plugins: [Antd, router] } })
  mounted.push(w)
  await settle()

  // 1) Open edit modal for disabled + migrated ban user (ID=611 福生)
  w.vm.openEditModal(listRows[0])
  await settle()
  const modal = document.querySelector('.ant-modal')
  assert.ok(modal, 'edit modal opens')
  const banner = modal.querySelector('[data-user-edit-status-banner]')
  assert.ok(banner, 'status banner renders outside form items')
  assert.equal(banner.closest('.ant-form-item'), null, 'banner must not live inside .ant-form-item')
  assert.match(banner.textContent, /禁用/)
  assert.match(banner.textContent, /已封禁/)
  assert.match(banner.textContent, /历史禁用账号迁移/)
  assert.ok(banner.querySelector('[data-action="reenable-disabled-user"]'), 're-enable button shown for disabled user')
  assert.equal(w.vm.banModeOptions[0].label, '保持当前封禁状态不变')
  assert.doesNotMatch(modal.textContent, /当前不封禁。保存资料不会改变封禁状态/)
  assert.match(modal.textContent, /当前账号处于封禁中/)
  assert.match(modal.textContent, /解除封禁/)

  // Re-enable disabled user directly sends status-only payload { id: 611, status: 'enabled' }
  await w.vm.reEnableDisabledUser()
  await settle()
  const putReq = requests.find((r) => r.method === 'put' && r.url === '/api/user/611')
  assert.ok(putReq, 'status-only PUT sent')
  assert.deepEqual(putReq.data, { id: 611, status: 'enabled' })

  // Re-open disabled+migrated and click applyUnban -> auto resets editingRawStatus to enabled
  w.vm.openEditModal(listRows[0])
  await settle()
  await w.vm.applyUnban()
  await settle()
  assert.ok(requests.some((r) => r.method === 'delete' && r.url === '/api/admin/user-bans/611'))
  assert.equal(w.vm.editingRawStatus, 'enabled')
  assert.equal(w.vm.isEditingBanned, false)

  // 2) Pure legacy status='banned' (0 user_bans rows) still shows unban block and allows unban
  w.vm.openEditModal(listRows[1])
  await settle()
  assert.equal(w.vm.currentBanActive, false)
  assert.equal(w.vm.isEditingBanned, true)
  assert.match(document.querySelector('.ant-modal').textContent, /历史账号状态/)
  assert.match(document.querySelector('.ant-modal').textContent, /解除封禁/)
  await w.vm.applyUnban()
  await settle()
  assert.ok(requests.some((r) => r.method === 'delete' && r.url === '/api/admin/user-bans/612'))
  assert.equal(w.vm.isEditingBanned, false)
})

test('UserBan sends active=false explicitly when viewing all records or jumping by userId', async () => {
  const requests = []
  activeAdapter = (config) => {
    requests.push({ url: config.url, params: { ...(config.params || {}) } })
    return Promise.resolve({ status: 200, data: { data: [], total: 0 }, headers: {}, config })
  }

  user.setStoredCurrentUser(ADMIN)
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/user-bans', component: { render: () => h('div') } }] })
  await router.push('/user-bans?userId=42')
  await router.isReady()

  const w = mount(UserBan, { attachTo: document.body, global: { plugins: [Antd, router] } })
  mounted.push(w)
  await settle()

  const initialCall = requests.find((r) => r.url === '/api/admin/user-bans')
  assert.ok(initialCall, 'initial getUserBans request sent')
  assert.equal(initialCall.params.active, 'false', 'active="" must send explicit active=false to backend')
  assert.equal(initialCall.params.userId, '42')

  // Switching to active='true' sends 'true', clearing back to '' sends 'false'
  requests.length = 0
  w.vm.setFilter('active', 'true')
  w.vm.reload()
  await settle()
  assert.equal(requests.at(-1)?.params?.active, 'true')

  requests.length = 0
  w.vm.setFilter('active', '')
  w.vm.reload()
  await settle()
  assert.equal(requests.at(-1)?.params?.active, 'false')
})

test('Profile renders closure_pending as 注销冷静期 and reloads profile on ClosureGuide requested/cancelled events', async () => {
  let infoCalls = 0
  activeAdapter = (config) => {
    if (config.url === '/api/user/info') {
      infoCalls += 1
      return Promise.resolve({
        status: 200,
        data: { id: 9, username: 'closing_u', role: 'user', status: 'closure_pending', balance: 0, giftBalance: 0 },
        headers: {}, config,
      })
    }
    if (config.url === '/api/user/closure/status') {
      return Promise.resolve({
        status: 200,
        data: { status: 'closure_pending', pending: true, remainingDays: 5, waitDays: 7 },
        headers: {}, config,
      })
    }
    return Promise.resolve({ status: 200, data: {}, headers: {}, config })
  }

  user.setStoredCurrentUser({ id: 9, username: 'closing_u', role: 'user', status: 'closure_pending' })
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/profile', component: { render: () => h('div') } }] })
  await router.push('/profile')
  await router.isReady()

  const w = mount(Profile, { attachTo: document.body, global: { plugins: [Antd, router] } })
  mounted.push(w)
  await settle()
  assert.match(w.text(), /注销冷静期/)
  assert.equal(w.vm.statusText('closure_pending'), '注销冷静期')
  assert.equal(w.vm.statusText('closing'), '注销中')

  const guide = w.findComponent({ name: 'ClosureGuide' })
  assert.ok(guide.exists(), 'ClosureGuide mounts when profileReady')
  const before = infoCalls
  guide.vm.$emit('requested')
  await settle()
  assert.ok(infoCalls > before, '@requested triggers loadProfile')
  const afterReq = infoCalls
  guide.vm.$emit('cancelled')
  await settle()
  assert.ok(infoCalls > afterReq, '@cancelled triggers loadProfile')
})

test('UserAccountSummary and UserBanImport map closure_pending/archived/missing and overlay banned state', async () => {
  const cases = [
    [{ id: 1, username: 'a', role: 'user', status: 'disabled', banned: true }, /禁用（已封禁）/],
    [{ id: 2, username: 'b', role: 'user', status: 'closure_pending', banned: false }, /注销冷静期/],
    [{ id: 3, username: 'c', role: 'user', status: 'closure_pending', banned: true }, /注销冷静期（已封禁）/],
    [{ id: 4, username: 'd', role: 'user', status: 'archived', banned: false }, /已归档/],
    [{ id: 5, username: 'e', role: 'user', status: 'missing', banned: false }, /账号不存在/],
  ]
  for (const [sample, expected] of cases) {
    const w = mount(UserAccountSummary, { props: { user: sample }, global: { plugins: [Antd] } })
    mounted.push(w)
    assert.match(w.text(), expected)
  }

  user.setStoredCurrentUser(ADMIN)
  const wImport = mount(UserBanImport, { global: { plugins: [Antd] } })
  mounted.push(wImport)
  assert.equal(wImport.vm.statusLabel({ status: 'disabled', banned: true }), '禁用（已封禁）')
  assert.equal(wImport.vm.statusLabel({ status: 'closure_pending', banned: false }), '注销冷静期')
  assert.equal(wImport.vm.statusLabel({ status: 'archived', banned: false }), '已归档')
  assert.equal(wImport.vm.statusLabel({ status: 'missing', banned: false }), '账号不存在')
  assert.equal(wImport.vm.statusLabel({ status: 'banned', banned: true }), '已封禁')
})
