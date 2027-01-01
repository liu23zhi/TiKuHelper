const { test, afterEach } = require('node:test')
const assert = require('node:assert/strict')
const Module = require('node:module')
require('../helpers/vue-dom.cjs')
const { mount, flushPromises } = require('@vue/test-utils')
const { nextTick } = require('vue')
const { createMemoryHistory, createRouter } = require('vue-router')
const Antd = require('ant-design-vue')

const user = require('../../src/utils/currentUser.js')
const userA = { id: 42, username: 'fixture-a', role: 'user', status: 'active' }
const userB = { id: 56, username: 'fixture-b', role: 'user', status: 'active' }
const apiPath = require.resolve('../../src/api/TikuComponentApi.js')
const api = new Module(apiPath)
api.loaded = true
api.exports = {
  getCurrentUser: async () => ({ status: 200, data: user.getStoredCurrentUser() }),
  getAdminLoginSettings: async () => ({ status: 200, data: { captchaProvider: 'local', siteName: '测试题库' } }),
  getPublicRegisterStatus: async () => ({ status: 200, data: { registerEnabled: true } }),
  getMyLocations: async () => ({ status: 200, data: {} }),
}
require.cache[apiPath] = api
const levelPath = require.resolve('../../src/api/UserLevelApi.js')
const levelApi = new Module(levelPath)
levelApi.loaded = true
levelApi.exports = { getMyUserLevel: async () => ({ status: 404 }) }
require.cache[levelPath] = levelApi
const App = require('../../src/App.vue')
const LoginLayout = require('../../src/layout/LoginLayout.vue')
const Login = require('../../src/pages/Login/index.vue')
const Profile = require('../../src/pages/Profile/index.vue')
const productionRouter = require('../../src/router/router.js').default
const request = require('../../src/utils/request.js').default

const browser = '/api/agreements/web-consent'
const account = '/api/user/agreement'
const release = { version: 'v1.0', summary: '协议摘要', body: '已发布正文 <em>只当文本</em>', content_hash: 'a'.repeat(64), publishedAt: '2026-12-04T13:10:00Z' }
const amended = { ...release, version: 'v1.1', body: '新的正式协议', content_hash: 'b'.repeat(64) }
const acceptedAt = '2026-12-04T13:11:00Z'
const accepted = (agreement, userId) => ({
  accepted: true, version: agreement.version, content_hash: agreement.content_hash, acceptedAt,
  ...(userId ? { userId } : {}),
})
const response = (status, body) => ({ status, ok: status >= 200 && status < 300, json: async () => body })
const originalFetch = global.fetch
const wrappers = []
function deferred() {
  let resolve
  const promise = new Promise(done => { resolve = done })
  return { promise, resolve }
}

function respond(fn) {
  const calls = []
  global.fetch = async (path, options) => {
    const call = { path, method: options.method, data: options.body && JSON.parse(options.body), signal: options.signal }
    calls.push(call)
    assert.equal(options.cache, 'no-store')
    assert.equal(options.redirect, 'error')
    assert.ok(path === browser || path === account || path === '/api/admin/web-agreement')
    assert.equal(options.credentials, 'same-origin')
    return fn(call)
  }
  return calls
}

async function settle() { await flushPromises(); await nextTick(); await flushPromises() }
async function open(path = '/login') {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{
      path: '/login',
      component: LoginLayout,
      children: [
        { path: '', component: Login, meta: productionRouter.resolve('/login').meta },
        { path: '/admin-login', name: 'admin-login', component: Login, meta: productionRouter.resolve('/admin-login').meta },
        { path: '/register', component: { template: '<button data-register-fixture>注册表单</button>' }, meta: productionRouter.resolve('/register').meta },
        { path: '/wechat-bind', component: { template: '<button data-wechat-bind-fixture>微信绑定表单</button>' }, meta: productionRouter.resolve('/wechat-bind').meta },
      ],
    }, {
      path: '/profile',
      component: Profile,
      meta: productionRouter.resolve('/profile').meta,
    }, {
      path: '/my-devices',
      component: { template: '<div data-owned-devices>设备记录</div>' },
      meta: productionRouter.resolve('/my-devices').meta,
    }],
  })
  await router.push(path)
  const wrapper = mount(App, {
    attachTo: document.body,
    global: {
      plugins: [router, Antd],
      stubs: {
        ClosureGuide: true,
        ConsoleSummaryGrid: { template: '<div><slot /></div>' },
      },
    },
  })
  wrappers.push(wrapper)
  await settle()
  return { wrapper, router }
}
const accept = wrapper => wrapper.get('button[data-web-agreement-accept]')
const modal = wrapper => wrapper.get('[role="dialog"][data-web-agreement]')
const consentCard = wrapper => wrapper.get('[data-section="agreement-consent"]')
afterEach(() => {
  for (const wrapper of wrappers.splice(0)) wrapper.unmount()
  window.localStorage.clear()
  document.body.replaceChildren()
  global.fetch = originalFetch
})

test('an exact WebUI denial requires the current release without replaying the failed operation or changing login', async () => {
  user.setStoredCurrentUser(userA)
  const recheck = deferred()
  let current = release, operations = 0
  const calls = respond(({ method }) => {
    if (method === 'POST') return response(200, accepted(amended, userA.id))
    if (current === amended) return recheck.promise
    return response(200, { agreement: release, ...accepted(release, userA.id) })
  })
  const { wrapper, router } = await open('/profile')
  const protectedWrite = clientKind => request({
    url: '/api/owned-business-write', method: 'post', errorFeedback: 'local',
    adapter: async config => {
      operations++
      return { config, status: 403, headers: {}, data: { code: 'agreement_required', clientKind } }
    },
  })
  assert.equal((await protectedWrite('exam_client')).status, 403)
  assert.equal(calls.length, 1)
  assert.equal(wrapper.find('[data-web-agreement]').exists(), false)
  current = amended
  await Promise.all([protectedWrite('webui'), protectedWrite('webui')])
  await settle()
  assert.equal(wrapper.findComponent(Profile).exists(), false)
  assert.equal(calls.length, 2, 'concurrent denials share the in-flight agreement check')
  assert.equal(operations, 3)
  await router.push('/my-devices')
  await settle()
  assert.equal(wrapper.find('[data-owned-devices]').exists(), false, 'a different protected route must wait for the same recheck')
  recheck.resolve(response(200, { userId: userA.id, agreement: amended, accepted: false }))
  await settle()
  assert.equal(modal(wrapper).get('pre').text(), amended.body)
  assert.equal(wrapper.find('[data-owned-devices]').exists(), false)
  assert.deepEqual(calls.map(call => call.method), ['GET', 'GET'])
  await accept(wrapper).trigger('click')
  await settle()
  assert.equal(wrapper.find('[data-owned-devices]').exists(), true)
  assert.equal(wrapper.findComponent(Profile).exists(), false)
  assert.deepEqual(calls.at(-1).data, { userId: userA.id, version: amended.version, content_hash: amended.content_hash })
  assert.equal(user.getStoredCurrentUser().id, userA.id)
  assert.equal(operations, 3, 'signing never repeats a denied business write')
})

test('returning to a tab preserves a current form, and a newer WebUI version asks for consent', async () => {
  user.setStoredCurrentUser(userA)
  let current = release
  const calls = respond(() => response(200, { userId: userA.id, agreement: current, accepted: current === release }))
  const { wrapper } = await open('/profile')
  const nickname = wrapper.get('input[placeholder="可选，最多255个字符"]')
  await nickname.setValue('未提交的名字')
  document.dispatchEvent(new Event('visibilitychange'))
  await settle()
  assert.equal(wrapper.get('input[placeholder="可选，最多255个字符"]').element, nickname.element)
  assert.equal(nickname.element.value, '未提交的名字')
  current = amended
  document.dispatchEvent(new Event('visibilitychange'))
  await settle()
  assert.equal(wrapper.findComponent(Profile).exists(), false)
  assert.equal(modal(wrapper).get('pre').text(), amended.body)
  assert.deepEqual(calls.map(call => call.method), ['GET', 'GET', 'GET'])
})

test('a late WebUI denial cannot force another logged-in account through an extra check', async () => {
  user.setStoredCurrentUser(userA)
  const pending = deferred()
  const calls = respond(() => response(200, { agreement: release, ...accepted(release, user.getStoredCurrentUser().id) }))
  const { wrapper } = await open('/profile')
  const result = request({ url: '/api/owned-late', method: 'get', adapter: () => pending.promise })
  await settle()
  user.setStoredCurrentUser(userB)
  await settle()
  pending.resolve({ status: 403, data: { code: 'agreement_required', clientKind: 'webui' }, headers: {} })
  assert.equal((await result).status, 403)
  await settle()
  assert.equal(calls.length, 2, 'only one read for each account')
  assert.equal(wrapper.find('[data-web-agreement]').exists(), false)
  assert.equal(user.getStoredCurrentUser().id, userB.id)
})

test('the signed-out login form is usable without any agreement request even with a published unaccepted release', async () => {
  const calls = respond(() => response(200, { agreement: release, accepted: false }))
  const { wrapper } = await open('/login')
  assert.equal(wrapper.find('[data-web-agreement]').exists(), false, 'login must not render an agreement dialog')
  const submit = wrapper.get('button[type="submit"]')
  await wrapper.get('input[autocomplete="username"]').setValue('fixture-user')
  await wrapper.get('input[autocomplete="current-password"]').setValue('fixture-password')
  assert.equal(submit.element.disabled, false)
  assert.deepEqual(calls, [])
})

test('public registration and WeChat binding render without reading or writing a browser receipt', async () => {
  const calls = respond(() => response(503))
  const { wrapper, router } = await open('/register')
  assert.equal(wrapper.find('[data-register-fixture]').exists(), true)
  assert.equal(wrapper.find('[data-web-agreement]').exists(), false)
  await router.push('/wechat-bind')
  await settle()
  assert.equal(wrapper.find('[data-wechat-bind-fixture]').exists(), true)
  assert.equal(wrapper.find('[data-web-agreement]').exists(), false)
  await router.push('/admin-login')
  await settle()
  assert.equal(wrapper.find('[data-web-agreement]').exists(), false)
  assert.deepEqual(calls, [])
})

test('the first console entry following registration requires explicit account assent and does not repeat for the current version', async () => {
  const save = deferred()
  let receipt = false
  const calls = respond(({ path, method }) => {
    assert.equal(path, account)
    if (method === 'GET') return response(200, { agreement: release, accepted: receipt, userId: userA.id, ...(receipt ? { acceptedAt } : {}) })
    return save.promise
  })
  const { wrapper, router } = await open('/register')
  assert.equal(wrapper.find('[data-register-fixture]').exists(), true)
  await router.push('/login')
  await settle()
  assert.deepEqual(calls, [])
  user.setStoredCurrentUser(userA)
  await router.push('/profile')
  await settle()
  assert.equal(wrapper.findComponent(Profile).exists(), false)
  assert.match(modal(wrapper).text(), /v1\.0/)
  assert.equal(modal(wrapper).get('pre').text(), release.body)
  assert.equal(modal(wrapper).find('em').exists(), false)
  assert.equal(document.activeElement, modal(wrapper).element)
  await modal(wrapper).trigger('keydown', { key: 'Escape' })
  assert.equal(wrapper.findComponent(Profile).exists(), false)
  assert.equal(calls.length, 1)
  await accept(wrapper).trigger('click')
  assert.equal(accept(wrapper).element.disabled, true)
  assert.deepEqual(calls.map(({ method, data }) => ({ method, data })), [
    { method: 'GET', data: undefined },
    { method: 'POST', data: { version: 'v1.0', content_hash: 'a'.repeat(64), userId: userA.id } },
  ])
  assert.equal(wrapper.findComponent(Profile).exists(), false)
  receipt = true
  save.resolve(response(200, accepted(release, userA.id)))
  await settle()
  assert.equal(wrapper.findComponent(Profile).exists(), true)
  assert.equal(wrapper.find('[data-web-agreement]').exists(), false)
  const reopened = await open('/profile')
  assert.equal(reopened.wrapper.findComponent(Profile).exists(), true)
  assert.equal(reopened.wrapper.find('[data-web-agreement]').exists(), false)
  assert.equal(calls.length, 3)
})

test('a newer release replaces the stale dialog without auto-assent, and a failed mutation requires a status read before resubmission', async () => {
  user.setStoredCurrentUser(userA)
  let published = release
  let mutation = 0
  const calls = respond(({ method }) => {
    if (method === 'GET') return response(200, { agreement: published, accepted: false, userId: userA.id })
    if (++mutation === 1) {
      published = amended
      return response(409, { code: 'version_conflict' })
    }
    return response(503)
  })
  const { wrapper } = await open('/profile')
  await accept(wrapper).trigger('click')
  await settle()
  assert.equal(modal(wrapper).get('pre').text(), amended.body)
  assert.equal(mutation, 1)
  await accept(wrapper).trigger('click')
  await settle()
  assert.equal(wrapper.findComponent(Profile).exists(), false)
  assert.match(modal(wrapper).text(), /未能确认/)
  assert.equal(wrapper.find('button[data-web-agreement-accept]').exists(), false)
  await wrapper.get('button[data-web-agreement-retry]').trigger('click')
  await settle()
  assert.deepEqual(calls.map(c => [c.method, c.data?.version]), [
    ['GET', undefined], ['POST', 'v1.0'], ['GET', undefined], ['POST', 'v1.1'], ['GET', undefined],
  ])
})

test('after WeChat binding login the account must sign, and changing accounts retires pending responses', async () => {
  const pending = deferred()
  const calls = respond(({ path, method, data }) => {
    if (path === browser) return response(200, { agreement: release, accepted: true })
    if (method === 'POST') return data.userId === userA.id ? pending.promise : response(200, { ...accepted(release, userB.id), acceptedIp: '2001:db8::56' })
    return response(200, { agreement: release, accepted: false, userId: user.getStoredCurrentUser().id })
  })
  const { wrapper, router } = await open('/wechat-bind')
  assert.equal(wrapper.find('[data-wechat-bind-fixture]').exists(), true)
  assert.deepEqual(calls, [])
  user.setStoredCurrentUser(userA)
  await router.push('/profile')
  await settle()
  assert.match(modal(wrapper).text(), /当前账号/)
  assert.equal(wrapper.findComponent(Profile).exists(), false)
  await accept(wrapper).trigger('click')
  assert.deepEqual(calls.at(-1).data, { version: 'v1.0', content_hash: 'a'.repeat(64), userId: userA.id })
  const retired = calls.at(-1).signal
  user.setStoredCurrentUser(userB)
  await settle()
  assert.equal(retired.aborted, true)
  pending.resolve(response(200, accepted(release, userA.id)))
  await settle()
  assert.equal(wrapper.findComponent(Profile).exists(), false)
  await accept(wrapper).trigger('click')
  await settle()
  assert.deepEqual(calls.at(-1).data, { version: 'v1.0', content_hash: 'a'.repeat(64), userId: userB.id })
  assert.equal(wrapper.findComponent(Profile).exists(), true)
  const card = consentCard(wrapper)
  assert.equal(card.get('time').attributes('datetime'), acceptedAt)
  assert.match(card.text(), /2001:db8::56/)
})

test('no published version does not gate registration or write a receipt; profile viewer distinguishes it from errors', async () => {
  let failsRead = false
  const calls = respond(({ path }) => {
    if (path === browser) return response(200, { agreement: null, accepted: false })
    return failsRead
      ? response(503)
      : response(200, { agreement: null, accepted: false, userId: userA.id })
  })
  const { wrapper, router } = await open('/register')
  assert.equal(wrapper.find('[data-register-fixture]').exists(), true)
  assert.equal(wrapper.find('[data-web-agreement]').exists(), false)
  user.setStoredCurrentUser(userA)
  await router.push('/profile')
  await settle()
  assert.equal(wrapper.get('h1').text(), '个人中心')
  const card = consentCard(wrapper)
  assert.match(card.text(), /尚未发布正式协议/)
  assert.equal(card.find('time').exists(), false)
  const trigger = card.get('button[data-profile-agreement]')
  assert.match(trigger.text(), /查看用户协议/)
  failsRead = true
  await trigger.trigger('click')
  await settle()
  const review = document.querySelector('[data-web-agreement-review]')
  assert.match(review.textContent, /未能读取/)
  assert.doesNotMatch(review.textContent, /尚未发布/)
  failsRead = false
  review.querySelector('button[data-web-agreement-review-retry]').click()
  await settle()
  assert.match(review.textContent, /尚未发布正式协议/)
  assert.deepEqual(calls.map(c => [c.path, c.method]), [
    [account, 'GET'], [account, 'GET'], [account, 'GET'],
  ])
})

test('Profile consent card displays the receipt and owns the read-only agreement button', async t => {
  user.setStoredCurrentUser(userA)
  const calls = respond(() => response(200, { agreement: release, ...accepted(release, userA.id), acceptedIp: '198.51.100.42' }))
  const { wrapper } = await open('/profile')
  assert.equal(wrapper.find('[data-web-agreement]').exists(), false)
  const profileTrigger = wrapper.get('button[data-profile-agreement]')
  t.diagnostic(JSON.stringify({
    cardExists: wrapper.find('[data-section="agreement-consent"]').exists(),
    buttonInsideCard: !!profileTrigger.element.closest('[data-section="agreement-consent"]'),
    cardText: wrapper.find('[data-section="agreement-consent"]').exists() ? consentCard(wrapper).text() : '',
  }))
  const card = consentCard(wrapper)
  assert.equal(card.get('h2').text(), '用户协议同意')
  assert.equal(profileTrigger.element, card.get('button[data-profile-agreement]').element)
  assert.equal(wrapper.findAll('button[data-profile-agreement]').length, 1)
  assert.match(card.text(), /v1\.0/)
  assert.equal(card.get('time').attributes('datetime'), acceptedAt)
  assert.match(card.text(), /198\.51\.100\.42/)
  assert.doesNotMatch(window.localStorage.getItem('adapter_current_user'), /198\.51\.100\.42/)
  const nickname = wrapper.get('input[placeholder="可选，最多255个字符"]')
  await nickname.setValue('未保存的名字')
  await profileTrigger.trigger('click')
  await settle()
  const review = document.querySelector('[data-web-agreement-review]')
  assert.equal(review.querySelector('pre').textContent, release.body)
  assert.equal(review.querySelector('em, [data-web-agreement-accept]'), null)
  assert.equal(nickname.element.value, '未保存的名字')
  assert.deepEqual(calls.map(c => [c.path, c.method]), [[account, 'GET'], [account, 'GET']])
})

test('Profile discards an old account receipt and preserves a legacy timestamp without inventing an IP', async () => {
  user.setStoredCurrentUser(userA)
  const openedReview = deferred()
  let aReads = 0
  const calls = respond(() => {
    const id = user.getStoredCurrentUser().id
    if (id === userB.id) return response(200, { agreement: release, ...accepted(release, id) })
    if (++aReads > 1) return openedReview.promise
    return response(200, { agreement: release, ...accepted(release, id), acceptedIp: '198.51.100.42' })
  })
  const { wrapper } = await open('/profile')
  await consentCard(wrapper).get('button[data-profile-agreement]').trigger('click')
  const retired = calls.at(-1).signal
  user.setStoredCurrentUser(userB)
  await settle()
  assert.equal(retired.aborted, true)
  openedReview.resolve(response(200, { agreement: release, ...accepted(release, userA.id), acceptedIp: '198.51.100.42' }))
  await settle()
  const card = consentCard(wrapper)
  assert.match(card.text(), /未记录/)
  assert.equal(card.get('time').attributes('datetime'), acceptedAt)
  assert.doesNotMatch(document.body.textContent, /198\.51\.100\.42/)
  assert.equal(document.querySelector('[data-web-agreement-review]'), null)
  assert.ok(calls.every(call => call.method === 'GET'))
})

test('an expired account session returns to login without checking a browser receipt', async () => {
  user.setStoredCurrentUser(userA)
  const calls = respond(({ path }) => path === account
    ? response(401)
    : response(200, { agreement: release, accepted: true }))
  const { wrapper, router } = await open('/profile')
  assert.equal(router.currentRoute.value.path, '/login')
  assert.equal(user.getStoredCurrentUser(), null)
  assert.equal(wrapper.findComponent(Login).exists(), true)
  assert.deepEqual(calls.map(c => [c.path, c.method]), [[account, 'GET']])
})

test('only a confirmed restricted network offers the administrator entry for a stored login', async () => {
  user.setStoredCurrentUser(userA)
  let denied = { code: 'unrelated', message: 'RAW_FAILURE_SENTINEL' }
  respond(() => response(403, denied))
  const { wrapper, router } = await open('/my-devices')
  assert.equal(wrapper.find('a[href="/admin-login"]').exists(), false)
  denied = { code: 403, message: 'RAW_FAILURE_SENTINEL' }
  await wrapper.get('[data-web-agreement-retry]').trigger('click')
  await settle()
  assert.doesNotMatch(document.body.textContent, /RAW_FAILURE_SENTINEL/)
  const entry = wrapper.get('a[href="/admin-login"]')
  await entry.trigger('click')
  await settle()
  assert.equal(router.currentRoute.value.path, '/admin-login')
  assert.equal(wrapper.get('.form-title').text(), '管理员登录')
  assert.equal(wrapper.find('[data-owned-devices]').exists(), false)
  assert.deepEqual(user.getStoredCurrentUser(), userA)
})

for (const adminEntry of [false, true]) {
  test('a previous session response cannot log out a new session for the same account, adminEntry=' + adminEntry, async () => {
    const actor = { ...userA, role: adminEntry ? 'admin' : 'user', adminEntry }
    user.setStoredCurrentUser(actor)
    const old = deferred()
    let reads = 0
    const calls = respond(() => ++reads === 1 ? old.promise : response(200, { agreement: release, ...accepted(release, userA.id) }))
    const { wrapper, router } = await open('/my-devices')
    user.advanceCurrentSessionRevision()
    user.setStoredCurrentUser(actor)
    await settle()
    old.resolve(response(401))
    await settle()
    assert.deepEqual(user.getStoredCurrentUser(), actor)
    assert.equal(calls.length, 2)
    assert.equal(calls[0].signal.aborted, true)
    assert.ok(calls.every(x => x.path === (adminEntry ? '/api/admin/web-agreement' : account) && x.method === 'GET'))
    assert.equal(router.currentRoute.value.path, '/my-devices')
    assert.ok(wrapper.find('[data-owned-devices]').exists())
  })
}
