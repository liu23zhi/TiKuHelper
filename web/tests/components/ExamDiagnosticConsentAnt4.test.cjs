const { test, afterEach } = require('node:test')
const assert = require('node:assert/strict')
const path = require('node:path')
const fs = require('node:fs')
const web = process.env.TIKU_WEB_SOURCE || path.resolve(__dirname, '../..')

const SECRET_REF = 'private-server-ref-of-my-consent_1'
const ACTIVE = { consentRef: SECRET_REF, version: 'v1.0', acceptedAt: '2026-12-02T21:15:16Z', epoch: 1 }
const LIST = '/api/user/diagnostic-agreements'
const WITHDRAW = LIST + '/withdraw'
const calls = []
const replies = []
let widget, wrapper, mount, flushPromises, nextTick, Antd, axios, user

async function settle() {
  if (!nextTick) return
  await nextTick()
  await flushPromises()
  await nextTick()
}
const status = (number, data) => ({ status: number, data })
const list = (items = [ACTIVE], more = false) => status(200, { items, more })
const setAccount = id => user.setStoredCurrentUser({ id, username: 'owner-' + id, role: 'user' })

function setup() {
  if (!widget) {
    require(path.join(web, 'tests/helpers/vue-dom.cjs'))
    ;({ mount, flushPromises } = require('@vue/test-utils'))
    ;({ nextTick } = require('vue'))
    Antd = require('ant-design-vue')
    axios = require('axios')
    user = require(path.join(web, 'src/utils/currentUser.js'))
    const saved = axios.defaults.adapter
    try {
      axios.defaults.adapter = async config => {
        const body = typeof config.data === 'string' ? JSON.parse(config.data) : config.data
        calls.push({ url: config.url, method: config.method, body, withCredentials: config.withCredentials })
        const next = replies.shift()
        assert.ok(next, 'unexpected privacy request')
        return { ...await next(), config, headers: {} }
      }
      widget = require(path.join(web, 'src/components/ExamDiagnosticConsentPanel.vue'))
    } finally {
      axios.defaults.adapter = saved
    }
  }
  setAccount(7701)
  wrapper = mount(widget, { attachTo: document.body, global: { plugins: [Antd] } })
}
const respond = response => replies.push(() => Promise.resolve(response))
const open = () => wrapper.get('[data-exam-consent-read]').trigger('click')
const choose = () => wrapper.get('[data-exam-consent-choose]').trigger('click')
const confirm = () => wrapper.get('[data-exam-consent-confirm]').trigger('click')

afterEach(async () => {
  wrapper?.unmount()
  wrapper = null
  await settle()
  globalThis.document?.body.replaceChildren()
  replies.length = 0
  calls.length = 0
  user?.clearStoredCurrentUser()
})

test('MyDevices mounts its own independent exam diagnostic consent panel', () => {
  const page = fs.readFileSync(path.join(web, 'src/pages/MyDevices/index.vue'), 'utf8')
  assert.match(page, /<ExamDiagnosticConsentPanel\b/)
})

test('existing consent lists only after a local action; cancellation writes nothing; actual 204 confirms', async () => {
  setup()
  assert.equal(calls.length, 0)
  respond(list())
  await open(); await settle()
  assert.deepEqual(calls, [{ url: LIST, method: 'get', body: undefined, withCredentials: true }])
  assert.match(wrapper.text(), /v1\.0.*2026-12-03 05:15:16/s)
  assert.ok(!wrapper.html().includes(SECRET_REF), 'opaque reference is not rendered')
  await choose()
  assert.match(wrapper.text(), /不会.*解绑|不影响.*设备/s)
  assert.equal(calls.length, 1, 'opening confirmation is not withdrawal')
  await wrapper.get('[data-exam-consent-cancel]').trigger('click')
  assert.equal(calls.length, 1, 'cancelling is not withdrawal')
  await choose()
  respond(status(204))
  respond(list([]))
  await confirm(); await settle()
  assert.deepEqual(calls.slice(1), [
    { url: WITHDRAW, method: 'post', body: { consentRef: SECRET_REF, epoch: 1 }, withCredentials: true },
    { url: LIST, method: 'get', body: undefined, withCredentials: true },
  ])
  assert.match(wrapper.text(), /已撤回/)
  assert.match(wrapper.text(), /暂无可撤回/)
})

test('stale consent refreshes without retrying; network error does not turn into success', async () => {
  setup()
  respond(list())
  await open(); await settle(); await choose()
  respond(status(409, { message: '<UNSAFE_RAW_ERROR>' }))
  respond(list([{ ...ACTIVE, epoch: 3 }], true))
  await confirm(); await settle()
  assert.match(wrapper.text(), /状态已变化/)
  assert.match(wrapper.text(), /仅显示部分/)
  assert.doesNotMatch(wrapper.text(), /已撤回|UNSAFE_RAW_ERROR/)
  assert.equal(calls.filter(call => call.method === 'post').length, 1)
  await choose()
  replies.push(() => Promise.reject(new Error('Network Error')))
  await confirm(); await settle()
  const posts = calls.filter(call => call.method === 'post')
  assert.deepEqual(posts.map(call => call.body), [
    { consentRef: SECRET_REF, epoch: 1 },
    { consentRef: SECRET_REF, epoch: 3 },
  ])
  assert.match(wrapper.text(), /未能确认撤回.*刷新/s)
  assert.doesNotMatch(wrapper.text(), /已撤回/)
  assert.equal(wrapper.find('[data-exam-consent-choose]').exists(), false)
})

test('account switch retires a pending list and invalidates a previously opened confirmation', async () => {
  setup()
  let resolve
  replies.push(() => new Promise(done => { resolve = done }))
  await open(); await settle()
  setAccount(7702)
  resolve(list()); await settle()
  assert.doesNotMatch(wrapper.text(), /v1\.0|2026-12-03 05:15:16/)
  assert.equal(calls.length, 1, 'another account must explicitly open the panel')
  respond(list())
  await open(); await settle(); await choose()
  const detachedConfirm = wrapper.get('[data-exam-consent-confirm]').element
  setAccount(7703); await settle()
  detachedConfirm.click()
  await settle()
  assert.equal(calls.length, 2, 'stale detached control can never dispatch a mutation')
  assert.equal(wrapper.find('[data-exam-consent-confirm]').exists(), false)
})

test('malformed data or read failure never appears as an empty successful list', async () => {
  setup()
  respond(list([{ ...ACTIVE, acceptedAt: 'UNSAFE_DATE_TEXT' }]))
  await open(); await settle()
  assert.match(wrapper.text(), /未能读取/)
  assert.doesNotMatch(wrapper.text(), /暂无可撤回|UNSAFE_DATE_TEXT/)
  assert.equal(wrapper.find('[data-exam-consent-choose]').exists(), false)
})

test('double confirmation sends only one request and a non-204 response is not a withdrawal receipt', async () => {
  setup()
  respond(list())
  await open(); await settle(); await choose()
  let resolve
  replies.push(() => new Promise(done => { resolve = done }))
  await confirm(); await settle()
  await confirm(); await settle()
  assert.equal(calls.filter(call => call.method === 'post').length, 1)
  assert.doesNotMatch(wrapper.text(), /已撤回/)
  resolve(status(200, { message: '已撤回' }))
  await settle()
  assert.match(wrapper.text(), /未能确认撤回/)
  assert.doesNotMatch(wrapper.text(), /已撤回/)
})

test('an old withdrawal acknowledgement cannot produce success or refresh after account switch', async () => {
  setup()
  respond(list())
  await open(); await settle(); await choose()
  let resolve
  replies.push(() => new Promise(done => { resolve = done }))
  await confirm(); await settle()
  assert.equal(calls.length, 2)
  setAccount(7710)
  resolve(status(204))
  await settle()
  assert.equal(calls.length, 2)
  assert.doesNotMatch(wrapper.text(), /已撤回|v1\.0/)
})
