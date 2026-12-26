// Actual password form, CAPTCHA dialog, administrator session and consent
// gate. Only the HTTP transport and final protected page are synthetic.
const { test, after, afterEach } = require('node:test')
const assert = require('node:assert/strict')
require('../helpers/vue-dom.cjs')
require.extensions['.css'] = module => { module.exports = {} }
for (const name of ['DOMParser', 'HTMLDivElement', 'HTMLVideoElement', 'HTMLAudioElement', 'CustomEvent']) globalThis[name] = window[name]
window.scrollTo = () => {}
const { mount, flushPromises } = require('@vue/test-utils')
const { h, nextTick } = require('vue')
const { createRouter, createMemoryHistory } = require('vue-router')
const Antd = require('ant-design-vue')
const Swal = require('sweetalert2')
const axios = require('axios')
const original = axios.defaults.adapter
const originalFetch = globalThis.fetch
const actor = { id: 881, username: 'recovery-fixture', role: 'admin', status: 'enabled' }
const accepted = { version: 'v1', content_hash: 'e'.repeat(64), userId: actor.id, accepted: true }
const requests = []
let loginStatus, sessionRole, ready, wrapper, router, delayedRead, delayedLogout
axios.defaults.adapter = async config => {
  const call = config.method + ' ' + config.url
  const body = config.data && JSON.parse(config.data)
  requests.push({ call, body })
  const response = (status, data) => ({ status, headers: {}, request: {}, config, data })
  switch (call) {
    case 'get /api/public/register-status':
      return response(403, { code: 403, message: '当前访问受限，如有疑问请联系管理员' })
    case 'get /api/admin-login':
      if (delayedRead) await delayedRead
      return ready ? response(200, { siteName: '演示', captchaProvider: 'local', smsLoginEnabled: true, wechatLoginEnabled: true }) : response(503, {})
    case 'post /api/public/captcha/challenge':
      return response(200, { challengeId: 'owned', imageData: 'data:image/png;base64,iVBORw0KGgo=' })
    case 'post /api/public/captcha/verify':
      return response(200, { captchaToken: 'fixture-confirmed' })
    case 'post /api/admin-login':
      return loginStatus === 200 ? response(200, { jwt: 'fixture-only' }) : response(loginStatus, { remainingMinutes: 4 })
    case 'get /api/admin/session':
      return response(200, { ...actor, role: sessionRole, extra: 'must-not-persist' })
    case 'post /api/admin/logout':
      if (delayedLogout) await delayedLogout
      return response(200, { message: 'ok' })
    default:
      throw new Error('unexpected request: ' + call)
  }
}
globalThis.fetch = window.fetch = async (url, options) => {
  requests.push({ call: options.method + ' ' + url, body: options.body && JSON.parse(options.body) })
  if (url !== '/api/admin/web-agreement') throw new Error('unexpected consent route')
  const data = options.method === 'POST' ? accepted : {
    userId: actor.id, accepted: false,
    agreement: { version: accepted.version, body: '本地测试协议', summary: '', content_hash: accepted.content_hash },
  }
  return { status: 200, json: async () => data }
}
const user = require('../../src/utils/currentUser')
const App = require('../../src/App.vue')
const LoginLayout = require('../../src/layout/LoginLayout.vue')
const Login = require('../../src/pages/Login/index.vue')
const Header = require('../../src/components/PageHeader/index.vue')
const production = require('../../src/router/router').default
async function settle() { await nextTick(); await flushPromises(); await nextTick() }
async function until(check) {
  const start = Date.now()
  while (!check() && Date.now() - start < 3500) {
    await settle()
    await new Promise(resolve => setTimeout(resolve, 15))
  }
  assert.ok(check(), 'expected UI state; requests: ' + requests.map(x => x.call).join(', '))
}
async function open({ status = 200, role = 'admin', settings = true, path = '/admin-login' } = {}) {
  loginStatus = status
  sessionRole = role
  ready = settings
  window.history.replaceState({}, '', path)
  const layout = production.options.routes.find(record => record.name === 'loginlayout')
  const entry = layout.children.find(record => record.name === 'admin-login')
  assert.equal(entry.path, 'admin-login')
  router = createRouter({ history: createMemoryHistory(), routes: [
    { path: '/', component: LoginLayout, children: [{ ...entry, component: Login }, { path: 'login', name: 'adapterlogin', component: Login }] },
    { path: '/blacklist', meta: { webAgreement: 'account' }, component: { render: () => h(Header, { hasLogout: true }) } },
  ] })
  await router.push(path)
  await router.isReady()
  wrapper = mount(App, { attachTo: document.body, global: { plugins: [Antd, router] } })
  await settle()
  if (path !== '/admin-login') return
  assert.equal(wrapper.get('.form-title').text(), '管理员登录')
  assert.equal(wrapper.find('.login-mode-switch').exists(), false)
  assert.equal(wrapper.find('.auth-actions').exists(), false)
}
async function signIn() {
  await wrapper.get('input[autocomplete="username"]').setValue(actor.username)
  await wrapper.get('input[autocomplete="current-password"]').setValue('local-fixture')
  await settle()
  wrapper.get('.submit-button').element.click()
  await until(() => document.querySelector('#captcha-code-input'))
  assert.equal(requests.some(x => x.call === 'post /api/admin-login'), false)
  document.querySelector('#captcha-code-input').value = 'demo'
  Swal.clickConfirm()
  await until(() => requests.some(x => x.call === 'post /api/admin-login'))
  await settle()
}
afterEach(async () => {
  wrapper?.unmount()
  router?.options.history.destroy()
  window.history.replaceState({}, '', '/')
  Swal.close()
  Antd.message.destroy()
  user.clearStoredCurrentUser()
  document.body.replaceChildren()
  requests.length = 0
  delayedRead = delayedLogout = undefined
  await settle()
})
after(() => {
  axios.defaults.adapter = original
  globalThis.fetch = originalFetch
})
test('a restricted ordinary login offers the dedicated entry without carrying form values over', async () => {
  await open({ path: '/login' })
  const entry = wrapper.get('a[href="/admin-login"]')
  await wrapper.get('input[autocomplete="username"]').setValue('regular')
  await wrapper.get('input[autocomplete="current-password"]').setValue('fixture')
  assert.equal(wrapper.get('.submit-button').element.disabled, true)
  await entry.trigger('click')
  await until(() => wrapper.find('.form-title').text() === '管理员登录')
  assert.equal(wrapper.get('input[autocomplete="username"]').element.value, '')
  assert.equal(wrapper.get('input[autocomplete="current-password"]').element.value, '')
  assert.deepEqual(requests.map(x => x.call), ['get /api/public/register-status', 'get /api/admin-login'])
})
test('recovery uses only administrator login, cookie identity and explicit account consent before showing management', async () => {
  user.setStoredCurrentUser({ ...actor, role: 'user' })
  await open()
  await signIn()
  await until(() => document.querySelector('[data-web-agreement-accept]'))
  assert.equal(wrapper.find('.logout-btn').exists(), false)
  assert.deepEqual(user.getStoredCurrentUser(), { ...actor, adminEntry: true })
  assert.deepEqual(requests.map(x => x.call), [
    'get /api/admin-login', 'post /api/public/captcha/challenge', 'post /api/public/captcha/verify',
    'post /api/admin-login', 'get /api/admin/session', 'GET /api/admin/web-agreement',
  ])
  assert.equal(requests[1].body.scene, 'login_password')
  assert.equal(requests[2].body.scene, 'login_password')
  assert.equal(requests[3].body.captchaToken, 'fixture-confirmed')
  wrapper.get('[data-web-agreement-accept]').element.click()
  await until(() => wrapper.find('.logout-btn').exists())
  assert.equal(router.currentRoute.value.path, '/blacklist')
  assert.deepEqual(requests.at(-1).body, { userId: actor.id, version: accepted.version, content_hash: accepted.content_hash })
  wrapper.get('.logout-btn').element.click()
  await until(() => router.currentRoute.value.path === '/admin-login')
  assert.ok(requests.some(x => x.call === 'post /api/admin/logout'))
  assert.equal(user.getStoredCurrentUser(), null)
})
test('lockout is shown with the supplied duration and the login request is never replayed', async () => {
  await open({ status: 429 })
  await signIn()
  await until(() => document.body.textContent.includes('4 分钟后再试'))
  assert.equal(requests.filter(x => x.call === 'post /api/admin-login').length, 1)
  assert.equal(user.getStoredCurrentUser(), null)
})
test('invalid session role cannot mount the protected page', async () => {
  await open({ role: 'user' })
  await signIn()
  await until(() => document.body.textContent.includes('未能确认当前管理员身份'))
  assert.equal(router.currentRoute.value.path, '/admin-login')
  assert.equal(user.getStoredCurrentUser(), null)
})
test('unavailable CAPTCHA settings keep the form disabled and can be retried', async () => {
  await open({ settings: false })
  assert.equal(wrapper.get('.submit-button').element.disabled, true)
  ready = true
  wrapper.get('[role="status"] button').element.click()
  await until(() => !wrapper.text().includes('正在读取管理员登录设置') && !wrapper.text().includes('管理员登录设置暂时不可用'))
  await signIn()
  await until(() => document.querySelector('[data-web-agreement-accept]'))
})

test('a query change during the initial challenge read never strands the administrator login form', async () => {
  let release
  delayedRead = new Promise(resolve => { release = resolve })
  await open()
  assert.match(wrapper.text(), /正在读取管理员登录设置/)
  delayedRead = undefined
  await router.replace('/admin-login?return=blacklist')
  release()
  await settle()
  assert.doesNotMatch(wrapper.text(), /正在读取管理员登录设置/)
  assert.equal(requests.filter(x => x.call === 'get /api/admin-login').length, 2)
  await signIn()
  await until(() => document.querySelector('[data-web-agreement-accept]'))
})

test('a late logout cannot discard a subsequent login', async () => {
  await open()
  await signIn()
  await until(() => document.querySelector('[data-web-agreement-accept]'))
  wrapper.get('[data-web-agreement-accept]').element.click()
  await until(() => wrapper.find('.logout-btn').exists())
  let release
  delayedLogout = new Promise(resolve => { release = resolve })
  wrapper.get('.logout-btn').element.click()
  await until(() => requests.some(x => x.call === 'post /api/admin/logout'))
  user.advanceCurrentSessionRevision()
  const newest = { ...actor, username: 'fresh-session', adminEntry: true }
  user.setStoredCurrentUser(newest)
  release()
  await settle()
  assert.deepEqual(user.getStoredCurrentUser(), newest)
  assert.equal(router.currentRoute.value.path, '/blacklist')
})
