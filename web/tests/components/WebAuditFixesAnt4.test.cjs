const { test, after, afterEach } = require('node:test')
const assert = require('node:assert/strict')
const path = require('node:path')
const root = process.env.TIKU_WEB_SOURCE || path.resolve(__dirname, '../..')
require(path.join(root, 'tests/helpers/vue-dom.cjs'))
require.extensions['.css'] = module => { module.exports = {} }
for (const name of ['DOMParser', 'HTMLDivElement', 'HTMLVideoElement', 'HTMLAudioElement', 'CustomEvent']) globalThis[name] = window[name]
window.scrollTo = () => {}
const Swal = require('sweetalert2')
const { mount, flushPromises } = require('@vue/test-utils')
const { defineComponent, h, nextTick, reactive } = require('vue')
const { createMemoryHistory, createRouter } = require('vue-router')
const Antd = require('ant-design-vue')
const axios = require('axios')
const { settingsPanelRead } = require('../helpers/settings-panel-reads.cjs')
const users = require(path.join(root, 'src/utils/currentUser.js'))
const { useUnsavedDraft } = require(path.join(root, 'src/utils/useUnsavedDraft.js'))

const originalAdapter = axios.defaults.adapter
const originalWindow = globalThis.window
const originalCreateObjectURL = window.URL.createObjectURL
const originalRevokeObjectURL = window.URL.revokeObjectURL
const originalAnchorClick = window.HTMLAnchorElement.prototype.click

let adapterHandler = null
const calls = []
const mounts = []
const redirects = []

axios.defaults.adapter = async config => {
  const method = String(config.method || 'get').toLowerCase()
  const body = typeof config.data === 'string' ? JSON.parse(config.data) : config.data
  calls.push({ method, url: config.url, params: config.params, body })
  if (adapterHandler) {
    const custom = await adapterHandler(config, method, body)
    if (custom) return { headers: {}, request: { memoryOnly: true }, config, ...custom }
  }
  const fallback = settingsPanelRead(config)
  if (fallback) return fallback
  throw new Error(`Unexpected request: ${method} ${config.url}`)
}

const TikuAdapterLayout = require(path.join(root, 'src/layout/TikuAdapterLayout.vue'))
const InitialAdminPassword = require(path.join(root, 'src/components/InitialAdminPassword.vue'))
const QuestionTransferPanel = require(path.join(root, 'src/pages/TikuComponent/QuestionTransferPanel.vue'))
const ScriptActivationCode = require(path.join(root, 'src/pages/ScriptActivationCode/index.vue'))
const SystemSettings = require(path.join(root, 'src/pages/SystemSettings/index.vue'))

async function settle() {
  await nextTick()
  await flushPromises()
  await nextTick()
  await flushPromises()
}

function spyLocationReplace() {
  redirects.length = 0
  globalThis.window = new Proxy(originalWindow, {
    get(target, prop) {
      if (prop === 'location') {
        return {
          ...target.location,
          origin: target.location.origin,
          href: target.location.href,
          pathname: target.location.pathname,
          replace: url => redirects.push(String(url)),
        }
      }
      const value = Reflect.get(target, prop)
      return typeof value === 'function' ? value.bind(target) : value
    },
  })
}

afterEach(async () => {
  globalThis.window = originalWindow
  window.URL.createObjectURL = originalCreateObjectURL
  window.URL.revokeObjectURL = originalRevokeObjectURL
  window.HTMLAnchorElement.prototype.click = originalAnchorClick
  for (const item of mounts.splice(0)) {
    item.wrapper?.unmount()
    item.history?.destroy()
  }
  Antd.Modal.destroyAll()
  Antd.message.destroy()
  Swal.close()
  await settle()
  users.clearStoredCurrentUser()
  window.localStorage.clear()
  document.body.replaceChildren()
  adapterHandler = null
  calls.length = 0
  redirects.length = 0
})

after(() => {
  axios.defaults.adapter = originalAdapter
  globalThis.window = originalWindow
})

test('P1-22 & P3-13: TikuAdapterLayout unwraps storage-status data and defers restricted recovery probes across all four routes', async () => {
  adapterHandler = config => {
    if (config.url === '/api/system/storage-status') {
      return { status: 200, data: { driver: 'sqlite', warning: '当前使用 SQLite 仅建议本地测试', production: true } }
    }
    if (config.url === '/api/user/review-rebate/availability') {
      return { status: 200, data: { enabled: true } }
    }
    if (config.url === '/api/admin/initial-password-prompt') {
      return { status: 200, data: { defaultAdminCredential: false } }
    }
    if (config.url === '/api/user/session') {
      return { status: 200, data: { authenticated: true } }
    }
    return null
  }
  const Stub = { render: () => h('div', 'page') }
  const history = createMemoryHistory()
  const router = createRouter({
    history,
    routes: [
      { path: '/blacklist', name: 'blacklist', component: Stub },
      { path: '/whitelist', name: 'whitelist', component: Stub },
      { path: '/user-bans', name: 'user-bans', component: Stub },
      { path: '/device-admin', name: 'device-admin', component: Stub },
      { path: '/users', name: 'users', component: Stub },
    ],
  })
  users.setStoredCurrentUser({ id: 901, role: 'admin', username: 'recovery-admin', status: 'enabled', adminEntry: true })
  await router.push('/blacklist')
  await router.isReady()
  const wrapper = mount(TikuAdapterLayout, { attachTo: document.body, global: { plugins: [Antd, router] } })
  mounts.push({ wrapper, history })
  await settle()

  for (const pathName of ['/blacklist', '/whitelist', '/user-bans', '/device-admin']) {
    await router.push(pathName)
    await settle()
    assert.equal(calls.some(c => c.url === '/api/system/storage-status'), false, `${pathName} must defer storage-status`)
    assert.equal(calls.some(c => c.url === '/api/user/review-rebate/availability'), false, `${pathName} must defer review-rebate availability`)
    assert.equal(wrapper.find('[data-role="storage-warning"]').exists(), false)
  }

  await router.push('/users')
  await settle()
  assert.ok(calls.some(c => c.url === '/api/system/storage-status'), 'leaving restricted recovery routes loads storage-status')
  assert.ok(calls.some(c => c.url === '/api/user/review-rebate/availability'), 'leaving restricted recovery routes loads review-rebate availability')
  assert.ok(wrapper.find('[data-role="storage-warning"]').exists(), 'StorageWarning renders after unwrapping payload.data')
  assert.match(wrapper.get('[data-role="storage-warning"]').text(), /当前使用 SQLite 仅建议本地测试/)
})

test('P1-24: useUnsavedDraft exempts /admin-login alongside /login while still prompting for ordinary routes', async () => {
  let exposed
  const Host = defineComponent({
    setup() {
      const form = reactive({ title: 'initial' })
      const draft = useUnsavedDraft(form, { focusTriggerAfterClose: false })
      draft.savedConfigSnapshot.value = draft.currentConfigSnapshot.value
      exposed = { form, draft }
      return () => h('div')
    },
  })
  const wrapper = mount(Host, { attachTo: document.body, global: { plugins: [Antd] } })
  mounts.push({ wrapper })
  await settle()

  exposed.form.title = 'dirty'
  assert.equal(exposed.draft.hasUnsavedChanges.value, true)
  assert.equal(await exposed.draft.requestRouteLeave({ path: '/login' }), true)
  assert.equal(await exposed.draft.requestRouteLeave({ path: '/admin-login' }), true)
  assert.equal(document.querySelector('.ant-modal-confirm'), null)

  const leaveOther = exposed.draft.requestRouteLeave({ path: '/users' })
  await settle()
  const cancelBtn = document.querySelector('.ant-modal-confirm .ant-modal-confirm-btns .ant-btn-default')
  assert.ok(cancelBtn, 'non-login route still opens dirty draft confirm')
  cancelBtn.click()
  assert.equal(await leaveOther, false)
})

test('P2-21: QuestionTransferPanel validates HTTP status on list/delete/template and preserves tasks on error', async () => {
  let listStatus = 200
  let deleteStatus = 400
  let templateMode = 'http400'
  const existingTask = { taskId: 'exp-101', type: 'export', format: 'csv', status: 'succeeded', downloadUrl: '/api/export/tasks/exp-101/download', createdAt: '2026-12-01T00:00:00Z' }
  adapterHandler = (config, method) => {
    if (config.url === '/api/export/tasks' && method === 'get') {
      return listStatus === 200
        ? { status: 200, data: { data: [existingTask] } }
        : { status: 400, data: { message: '任务列表读取异常' } }
    }
    if (config.url === '/api/export/tasks/exp-101' && method === 'delete') {
      return { status: deleteStatus, data: { message: '导出文件删除被拒绝' } }
    }
    if (config.url === '/api/import/template' && method === 'get') {
      if (templateMode === 'http400') return { status: 400, data: new Blob([JSON.stringify({ message: '模板服务异常' })], { type: 'application/json' }) }
      return Promise.reject(new Error('TEMPLATE_NETWORK_DOWN'))
    }
    return null
  }
  const downloads = []
  window.URL.createObjectURL = blob => { downloads.push(blob); return 'blob:unexpected' }
  window.URL.revokeObjectURL = () => {}

  users.setStoredCurrentUser({ id: 902, role: 'admin', status: 'enabled', username: 'transfer-admin' })
  const wrapper = mount(QuestionTransferPanel, { attachTo: document.body, global: { plugins: [Antd] } })
  mounts.push({ wrapper })
  await settle()
  assert.match(wrapper.text(), /题目导出 · csv/)

  // Non-200 list refresh preserves previously loaded tasks and shows error.
  listStatus = 400
  const refreshBtn = wrapper.findAll('button').find(b => b.text().replace(/\s/g, '') === '刷新')
  await refreshBtn.trigger('click')
  await settle()
  assert.match(wrapper.get('.task-error').text(), /任务列表读取异常/)
  assert.match(wrapper.text(), /题目导出 · csv/, 'existing tasks remain visible when list refresh fails')

  // Non-200 delete does not claim success or remove the row.
  const deleteBtn = wrapper.findAll('button').find(b => b.text().replace(/\s/g, '') === '删除结果')
  await deleteBtn.trigger('click')
  await settle()
  Swal.clickConfirm()
  await settle()
  assert.match(document.body.textContent, /导出文件删除被拒绝/)
  assert.doesNotMatch(document.body.textContent, /导出结果已删除/)
  assert.match(wrapper.text(), /题目导出 · csv/)

  // Non-200 template download shows error without downloading; rejected error preserves error.message.
  const openTplBtn = wrapper.findAll('button').find(b => b.text().replace(/\s/g, '') === '下载模板')
  await openTplBtn.trigger('click')
  await settle()
  const okTplBtn = [...document.querySelectorAll('.ant-modal-footer button')].find(b => b.textContent.replace(/\s/g, '') === '下载模板')
  okTplBtn.click()
  await settle()
  assert.equal(downloads.length, 0)
  assert.match(document.querySelector('.ant-modal .task-error').textContent, /模板下载失败|模板服务异常/)

  templateMode = 'reject'
  okTplBtn.click()
  await settle()
  assert.equal(downloads.length, 0)
  assert.match(document.querySelector('.ant-modal .task-error').textContent, /TEMPLATE_NETWORK_DOWN/)
})

test('P2-23: ScriptActivationCode formats timestamps once, resets page on filter, renders blank-username userId, and ignores stale reads', async () => {
  const pendingReads = []
  let holdReads = false
  let listItems = [
    { id: 1, codeMask: '****abcd', status: 'used', remark: '测试', usedBy: 99, usedByUsername: '', usedAt: '2026-12-01T00:00:00Z', expiresAt: null },
  ]
  adapterHandler = (config, method) => {
    if (config.url === '/api/admin/script-activation-codes' && method === 'get') {
      if (holdReads) {
        return new Promise(resolve => pendingReads.push(items => resolve({ status: 200, data: { items, total: items.length } })))
      }
      return { status: 200, data: { items: listItems, total: 60 } }
    }
    if (config.url === '/api/admin/script-activation-codes/1' && method === 'get') {
      return {
        status: 200,
        data: {
          code: { id: 1, code: 'sac_' + 'a'.repeat(64), status: 'used', remark: '测试', createdAt: '2026-12-01T00:00:00Z' },
          usages: [{ action: 'redeem', at: '2026-12-01T00:00:00Z', userId: 99, username: '' }],
        },
      }
    }
    return null
  }
  const history = createMemoryHistory()
  const router = createRouter({ history, routes: [{ path: '/script-activation-codes', name: 'script-activation-codes', component: ScriptActivationCode }] })
  users.setStoredCurrentUser({ id: 903, role: 'admin', status: 'enabled', username: 'code-admin-1' })
  await router.push('/script-activation-codes')
  await router.isReady()
  const wrapper = mount(ScriptActivationCode, { attachTo: document.body, global: { plugins: [Antd, router] } })
  mounts.push({ wrapper, history })
  await settle()

  const expectedShanghai = new Date('2026-12-01T00:00:00Z').toLocaleString('zh-CN', { hour12: false, timeZone: 'Asia/Shanghai' })
  assert.ok(wrapper.text().includes(expectedShanghai), `expected single formatted timestamp ${expectedShanghai}`)
  assert.ok(wrapper.text().includes('未知用户（用户id：99）'))

  // Open detail modal and verify timeline shows userId even when username is empty.
  const detailBtn = wrapper.findAll('button').find(b => b.text().replace(/\s/g, '') === '详情')
  await detailBtn.trigger('click')
  await settle()
  assert.match(document.body.textContent, /用户：未知用户（用户id：99）/)

  // Navigate to page 3, then search -> must reset page to 1.
  wrapper.vm.handleTableChange({ current: 3 })
  await settle()
  assert.equal(calls.filter(c => c.url === '/api/admin/script-activation-codes').at(-1).params.page, 3)
  const searchBtn = wrapper.findAll('button').find(b => b.text().replace(/\s/g, '') === '查询')
  await searchBtn.trigger('click')
  await settle()
  assert.equal(calls.filter(c => c.url === '/api/admin/script-activation-codes').at(-1).params.page, 1)

  // Stale response after actor switch cannot populate the new actor's table.
  holdReads = true
  const staleLoad = wrapper.vm.loadCodes()
  await settle()
  assert.equal(pendingReads.length, 1)
  users.setStoredCurrentUser({ id: 904, role: 'admin', status: 'enabled', username: 'code-admin-2' })
  await settle()
  pendingReads[0]([{ id: 999, codeMask: '****STALE', status: 'unused' }])
  await staleLoad
  await settle()
  assert.doesNotMatch(wrapper.text(), /STALE/)
})

test('P2-26: InitialAdminPassword redirects to /admin-login when adminEntry is true and /login otherwise', async () => {
  adapterHandler = (config, method) => {
    if (config.url === '/api/admin/security-status?prompt=1' && method === 'get') {
      return { status: 200, data: { defaultAdminCredential: true } }
    }
    if (config.url === '/api/admin/initial-password' && method === 'post') {
      return { status: 200, data: { changed: true } }
    }
    return null
  }
  spyLocationReplace()

  for (const [adminEntry, expectedPath] of [[true, '/admin-login'], [false, '/login']]) {
    redirects.length = 0
    users.setStoredCurrentUser({ id: 1, role: 'admin', status: 'enabled', username: 'root', ...(adminEntry ? { adminEntry: true } : {}) })
    const wrapper = mount(InitialAdminPassword, { attachTo: document.body, global: { plugins: [Antd] } })
    mounts.push({ wrapper })
    await settle()
    const inputs = document.querySelectorAll('.ant-modal input[type="password"]')
    assert.equal(inputs.length, 2)
    for (const input of inputs) {
      input.value = 'NewStrongPass!2026'
      input.dispatchEvent(new Event('input', { bubbles: true }))
    }
    await settle()
    await wrapper.vm.$.setupState.save(false)
    await settle()
    assert.equal(users.getStoredCurrentUser(), null)
    assert.deepEqual(redirects, [expectedPath])
    wrapper.unmount()
    mounts.pop()
    document.body.replaceChildren()
  }
})

test('P2-24 & P2-26: SystemSettings allows 0 newUserBonusAmount and rotateKey respects adminEntry redirect', async () => {
  const settingsData = {
    siteName: '题库', maxLogSizeBytes: 5 * 1024 ** 3, registerEnabled: true,
    newUserBonusAmount: 0, minRechargeAmount: 1, deviceIdleRevokeAfterDays: 0,
    deviceIdleRevokeAllowUserDisable: false, blacklistEnabled: false,
    epayVersion: 'v2', epayGatewayUrl: '', epayPartnerId: '', epayPlatformPublicKey: '',
    epayMerchantPrivateKey: '', epayNotifyUrl: '', epayReturnUrl: '',
    smsProvider: 'smsbao', smsbaoUsername: '', smsbaoSecret: '', smsCodeSignName: '',
    smsCodeTemplate: '', smsLoginEnabled: false, wechatLoginEnabled: false,
    wechatScanLoginEnabled: false, wechatCodeLoginEnabled: false, wechatDefaultLoginMode: 'scan',
    wechatCodeStaticQrcodeUrl: '', wechatApiBaseUrl: '', wechatApiBearerToken: '',
    captchaProvider: 'local', captchaApiBaseUrl: '', captchaApiKey: '', captchaType: 'ROTATE',
    smsbaoCredentialType: 'password', smsbaoRegionMode: 'domestic', uapiApiKey: '',
    sensitiveWordCheckEnabled: false,
  }
  adapterHandler = (config, method) => {
    if (config.url === '/api/system-settings' && method === 'get') return { status: 200, data: settingsData }
    if (config.url === '/api/system-settings' && method === 'put') return { status: 200, data: settingsData }
    if (config.url === '/api/payment-methods' && method === 'get') return { status: 200, data: [] }
    if (config.url === '/api/admin/system-settings/rotate-jwt-secret' && method === 'post') return { status: 200, data: { rotated: true } }
    return null
  }
  spyLocationReplace()

  for (const [adminEntry, expectedPath] of [[true, '/admin-login'], [false, '/login']]) {
    redirects.length = 0
    users.setStoredCurrentUser({ id: 905, role: 'admin', status: 'enabled', username: 'settings-admin', ...(adminEntry ? { adminEntry: true } : {}) })
    const wrapper = mount(SystemSettings, { attachTo: document.body, global: { plugins: [Antd] } })
    mounts.push({ wrapper })
    await settle()

    if (adminEntry) {
      const bonusLabel = wrapper.findAll('label').find(l => l.text().includes('新用户赠送金额'))
      const bonusInput = document.getElementById(bonusLabel.attributes('for'))
      assert.equal(bonusInput.getAttribute('aria-valuemin'), '0', 'newUserBonusAmount allows 0')
    }

    const rotating = wrapper.vm.rotateKey()
    await settle()
    const confirmBtn = [...document.querySelectorAll('.ant-modal-confirm-btns button')].find(b => b.textContent.replace(/\s/g, '') === '确认更换')
    assert.ok(confirmBtn)
    confirmBtn.click()
    await rotating
    await settle()
    assert.equal(users.getStoredCurrentUser(), null)
    assert.deepEqual(redirects, [expectedPath])
    wrapper.unmount()
    mounts.pop()
    Antd.Modal.destroyAll()
    document.body.replaceChildren()
  }
})
