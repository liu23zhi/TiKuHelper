const { test, afterEach, after } = require('node:test')
const assert = require('node:assert/strict')
require('../helpers/vue-dom.cjs')
const axios = require('axios')
const Antd = require('ant-design-vue')
const original = axios.defaults.adapter
const reads = []
let registration
axios.defaults.adapter = async config => {
  reads.push([config.method, config.url])
  if (config.url !== '/api/public/register-status') throw new Error('unexpected request')
  return { config, request: {}, headers: {}, ...await registration }
}
const router = require('../../src/router/router.js').default

afterEach(() => {
  reads.length = 0
  Antd.message.destroy()
})
after(() => {
  router.options.history.destroy()
  axios.defaults.adapter = original
})

for (const [path, status, enabled] of [
  ['/register', 200, false],
  ['/register/?ref=example', 200, false],
  ['/register?ref=invalid', 200, 'false'],
  ['/register?ref=unavailable', 503, true],
]) {
  test('registration must be explicitly open before displaying ' + path, async () => {
    registration = { status, data: { registerEnabled: enabled } }
    await router.push(path)
    assert.equal(router.currentRoute.value.path, '/login')
    assert.ok(reads.length > 0)
    assert.ok(reads.every(([method, url]) => method === 'get' && url === '/api/public/register-status'))
  })
}
test('open registration preserves the invitation and defers agreement to the signed-in account', async () => {
  registration = { status: 200, data: { registerEnabled: true } }
  await router.push('/register?inviteCode=join-me')
  assert.equal(router.currentRoute.value.name, 'adapterregister')
  assert.equal(router.currentRoute.value.query.inviteCode, 'join-me')
  assert.equal(router.currentRoute.value.meta.webAgreement, undefined)
  assert.deepEqual(reads, [['get', '/api/public/register-status']])
})

test('late closed registration result cannot redirect a newer navigation', async () => {
  let respond
  registration = new Promise(resolve => { respond = resolve })
  await router.push('/login')
  const pending = router.push('/register?ref=late')
  await new Promise(resolve => setImmediate(resolve))
  assert.equal(reads.length, 1)
  await router.push('/admin-login')
  respond({ status: 200, data: { registerEnabled: false } })
  await pending
  assert.equal(router.currentRoute.value.path, '/admin-login')
  assert.doesNotMatch(document.body.textContent, /暂未开放注册/)
})
