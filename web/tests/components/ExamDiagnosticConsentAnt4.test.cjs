const { test, afterEach } = require('node:test')
const assert = require('node:assert/strict')
const path = require('node:path')
const web = process.env.TIKU_WEB_SOURCE || path.resolve(__dirname, '../..')

const SECRET_REF = 'private-server-ref-of-another-account_1'
const ACTIVE = { consentRef: SECRET_REF, version: 'v1.0', acceptedAt: '2026-12-02T21:15:16Z', epoch: 1, userId: 1302, username: 'exam-owner', deviceId: '11111111-aaaa-4aaa-8aaa-123456789abc' }
const LIST = '/api/admin/agreements/diagnostic-consents'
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
const setAccount = id => user.setStoredCurrentUser({ id, username: 'owner-' + id, role: 'admin', status: 'enabled' })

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
        calls.push({ url: config.url, method: config.method, body, params: config.params, withCredentials: config.withCredentials })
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
  wrapper = mount(widget, { attachTo: document.body, props: { adminRequest: request => request() }, global: { plugins: [Antd] } })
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

test('existing consent lists only after a local action; cancellation writes nothing; actual 204 confirms', async () => {
  setup()
  assert.match(wrapper.text(), /按新协议创建的脚本.*自动回传/)
  assert.match(wrapper.text(), /仅管理旧版客户端单独签署/)
  assert.equal(calls.length, 0)
  respond(list())
  await open(); await settle()
  assert.deepEqual(calls, [{ url: LIST, method: 'get', body: undefined, params: { limit: 25, offset: 0 }, withCredentials: true }])
  assert.match(wrapper.text(), /v1\.0.*2026-12-03 05:15:16/s)
  assert.ok(!wrapper.html().includes(SECRET_REF), 'opaque reference is not rendered')
  assert.match(wrapper.get('[data-exam-consent-choose]').attributes('aria-label'), /撤回同意.*1302.*11111111-aaaa-4aaa-8aaa-123456789abc/s)
  await choose(); await settle()
  const cancel = wrapper.get('[data-exam-consent-cancel]')
  const confirmButton = wrapper.get('[data-exam-consent-confirm]')
  assert.equal(document.activeElement, cancel.element, 'focus must not default to the destructive action')
  const description = wrapper.get('#' + confirmButton.attributes('aria-describedby'))
  assert.match(description.text(), /exam-owner（用户id：1302）.*设备 ID.*11111111-aaaa-4aaa-8aaa-123456789abc/s)
  assert.match(wrapper.text(), /不会.*解绑|不影响.*设备/s)
  assert.equal(calls.length, 1, 'opening confirmation is not withdrawal')
  await wrapper.get('[data-exam-consent-cancel]').trigger('click')
  assert.equal(calls.length, 1, 'cancelling is not withdrawal')
  await choose()
  respond(status(204))
  respond(list([]))
  await confirm(); await settle()
  assert.deepEqual(calls.slice(1), [
    { url: WITHDRAW, method: 'post', body: { consentRef: SECRET_REF, epoch: 1 }, params: undefined, withCredentials: true },
    { url: LIST, method: 'get', body: undefined, params: { limit: 25, offset: 0 }, withCredentials: true },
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
  assert.equal(wrapper.find('[data-exam-consent-next]').exists(), true)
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

test('same-account session replacement clears a pending read and then a selected record without replaying either', async () => {
  setup()
  let resolve
  replies.push(() => new Promise(done => { resolve = done }))
  await open(); await settle()
  user.advanceCurrentSessionRevision()
  resolve(list()); await settle()
  assert.doesNotMatch(wrapper.text(), /v1\.0|正在读取/)
  assert.equal(calls.length, 1)
  respond(list()); await open(); await settle(); await choose()
  const detachedConfirm = wrapper.get('[data-exam-consent-confirm]').element
  const key = 'adapter_session_revision'
  const newValue = 'another-tab-fixture-revision'
  window.localStorage.setItem(key, newValue)
  window.dispatchEvent(new window.StorageEvent('storage', { key, newValue, storageArea: window.localStorage }))
  detachedConfirm.click(); await settle()
  assert.equal(calls.length, 2, 'stale confirmation cannot dispatch a withdrawal')
  assert.equal(wrapper.find('[data-exam-consent-confirm]').exists(), false)
  respond(list()); await open(); await settle()
  assert.equal(calls.length, 3, 'the replacement session can still query explicitly')
  assert.match(wrapper.text(), /v1\.0/)
})

test('starts with all accounts, pages the explicit query and reapplies an edited user ID only on submit', async () => {
  setup()
  respond(list([ACTIVE], true))
  await open(); await settle()
  respond(list([{ ...ACTIVE, userId: 1303 }]))
  await wrapper.get('[data-exam-consent-next]').trigger('click'); await settle()
  assert.match(wrapper.text(), /第 2 页/)
  assert.match(wrapper.text(), /exam-owner（用户id：1303）/s)
  const filter = wrapper.get('[data-exam-consent-user-id]')
  await filter.setValue('01')
  await open(); await settle()
  assert.match(wrapper.text(), /输入有效的用户 ID/)
  assert.equal(calls.length, 2)
  await filter.setValue('1302')
  assert.equal(calls.length, 2)
  respond(list([ACTIVE]))
  await open(); await settle()
  assert.deepEqual(calls.map(c => c.params), [
    { limit: 25, offset: 0 },
    { limit: 25, offset: 25 },
    { limit: 25, offset: 0, userId: 1302 },
  ])
  assert.match(wrapper.text(), /exam-owner（用户id：1302）/s)
  assert.equal(wrapper.find('[data-exam-consent-previous]').exists(), false)
})
