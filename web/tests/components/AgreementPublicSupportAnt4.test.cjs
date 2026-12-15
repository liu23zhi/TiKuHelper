const { test, afterEach } = require('node:test')
const assert = require('node:assert/strict')
require('../helpers/vue-dom.cjs')
const { mount, flushPromises } = require('@vue/test-utils')
const { nextTick } = require('vue')

const Support = require('../../src/pages/AgreementSupport/index.vue')
const contactsPath = '/api/agreements/contacts'
const releasePath = '/api/agreements/current?scope=webui'
const originalFetch = global.fetch
let wrapper

function result(status, body) {
  return { status, ok: status >= 200 && status < 300, json: async () => body }
}
function deferred() {
  let resolve
  const promise = new Promise(done => { resolve = done })
  return { promise, resolve }
}
async function settle() {
  await flushPromises()
  await nextTick()
}
function open(responses) {
  const calls = []
  global.fetch = async (path, options) => {
    calls.push(path)
    assert.equal(options.method, 'GET')
    assert.equal(options.credentials, 'omit')
    assert.equal(options.cache, 'no-store')
    assert.equal(options.redirect, 'error')
    assert.equal(options.signal.aborted, false)
    const queue = responses[path]
    assert.ok(queue?.length, 'unexpected request: ' + path)
    return queue.shift()
  }
  wrapper = mount(Support, {
    attachTo: document.body,
    global: { stubs: { RouterLink: { props: ['to'], template: '<a :href="to"><slot /></a>' } } },
  })
  return calls
}
function section(id) {
  return wrapper.get('section[aria-labelledby="' + id + '"]')
}
function retry(name) {
  return wrapper.get('button[data-agreement-support-retry="' + name + '"]')
}
afterEach(() => {
  if (wrapper) wrapper.unmount()
  wrapper = null
  document.body.replaceChildren()
  global.fetch = originalFetch
})

test('public agreement and contacts failures can recover independently without a reload', async () => {
  const pending = deferred()
  const calls = open({
    [contactsPath]: [result(503), pending.promise],
    [releasePath]: [result(503), result(200, { version: 'fixture-v1', body: '<em>正文仅作文本显示</em>' })],
  })
  await settle()
  const contacts = section('agreement-support-channels')
  const release = section('agreement-support-release')
  const contactRetry = retry('contacts')
  assert.match(contacts.text(), /暂时无法读取公开联系方式/)
  assert.match(release.text(), /暂时无法读取当前协议/)
  assert.equal(contactRetry.attributes('type'), 'button')
  const firstClick = contactRetry.trigger('click')
  const secondClick = contactRetry.trigger('click')
  await Promise.all([firstClick, secondClick])
  assert.equal(contacts.attributes('aria-busy'), 'true')
  assert.equal(calls.filter(path => path === contactsPath).length, 2)
  assert.equal(calls.filter(path => path === releasePath).length, 1)
  pending.resolve(result(200, { channels: [{ kind: 'email', value: 'support@example.test' }] }))
  await settle()
  assert.match(contacts.text(), /support@example.test/)
  assert.equal(contacts.attributes('aria-busy'), 'false')
  assert.equal(contacts.find('button').exists(), false)
  assert.match(release.text(), /暂时无法读取当前协议/)
  await retry('release').trigger('click')
  await settle()
  assert.equal(calls.filter(path => path === contactsPath).length, 2)
  assert.equal(calls.filter(path => path === releasePath).length, 2)
  assert.match(release.get('summary').text(), /fixture-v1/)
  assert.equal(release.get('pre').text(), '<em>正文仅作文本显示</em>')
  assert.equal(release.find('em').exists(), false)
  assert.equal(wrapper.findAll('h1').length, 1)
  assert.equal(wrapper.find('a[href="/login"]').exists(), true)
  assert.equal(wrapper.find('a[href="/tickets"]').exists(), true)
})

test('empty contacts and unpublished agreement are not connection failures', async () => {
  const calls = open({
    [contactsPath]: [result(200, { channels: [] })],
    [releasePath]: [result(404)],
  })
  await settle()
  assert.match(section('agreement-support-channels').text(), /尚未配置公开联系方式/)
  assert.match(section('agreement-support-release').text(), /尚未发布正式协议/)
  assert.equal(wrapper.find('[data-agreement-support-retry]').exists(), false)
  assert.deepEqual(calls, [contactsPath, releasePath])
})

test('the public page switches between four live notices and ignores a late previous body', async () => {
  const stale = deferred()
  const calls = open({
    [contactsPath]: [result(200, { channels: [] })],
    [releasePath]: [stale.promise],
    '/api/agreements/current?scope=native_browser': [result(200, { version: 'v1.0', body: '多浏览器正文' })],
  })
  await settle()
  const selector = wrapper.get('#agreement-public-scope')
  assert.deepEqual(selector.findAll('option').map(item => item.element.value), ['webui', 'extension', 'native_browser', 'exam_client'])
  await selector.setValue('native_browser')
  await settle()
  stale.resolve(result(200, { version: 'v1.0', body: '另一协议' }))
  await settle()
  assert.equal(wrapper.get('pre').text(), '多浏览器正文')
  assert.deepEqual(calls, [contactsPath, releasePath, '/api/agreements/current?scope=native_browser'])
})

test('leaving the page aborts pending public reads', async () => {
  const signals = []
  const pending = deferred()
  global.fetch = async (path, options) => {
    assert.ok([contactsPath, releasePath].includes(path))
    signals.push(options.signal)
    return pending.promise
  }
  wrapper = mount(Support, { global: { stubs: { RouterLink: true } } })
  await settle()
  assert.equal(signals.length, 2)
  wrapper.unmount()
  wrapper = null
  assert.equal(signals.every(signal => signal.aborted), true)
  pending.resolve(result(503))
  await settle()
})
