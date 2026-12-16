const { test, afterEach } = require('node:test')
const assert = require('node:assert/strict')
const path = require('node:path')
const web = process.env.TIKU_WEB_SOURCE || path.resolve(__dirname, '../..')
require(path.join(web, 'tests/helpers/vue-dom.cjs'))
const { mount, flushPromises } = require('@vue/test-utils')
const { nextTick } = require('vue')
const axios = require('axios')
const Antd = require('ant-design-vue')
const user = require(path.join(web, 'src/utils/currentUser.js'))
const Panel = require(path.join(web, 'src/components/ConsolePanel.vue'))
const Heading = require(path.join(web, 'src/components/ConsolePageHeading.vue'))
const testURL = '/api/admin/extension-test'
const admin = { id: 701, role: 'admin', status: 'enabled' }
const release = {
  source: 'test', format: 'zip', extensionId: 'b'.repeat(32), name: '浏览器扩展', version: '6.3.0',
  sha256: 'a'.repeat(64), originalSha256: 'b'.repeat(64), size: 1024, ordinaryNative: true,
  updatedAt: '2026-12-02T00:00:00Z', downloadUrl: 'https://private.invalid/secret',
}
const storeConfig = {
  config: { edgeId: 'c'.repeat(32), chromeId: '', intervalMinutes: 60, autoUpdate: false },
  environmentOverrides: { edgeId: true },
  sources: [{ source: 'edge', configured: true, available: true, release: { version: '1.2', ordinaryNative: false } }],
}
const calls = [], copied = []
const ok = (enabled, release) => ({ status: 200, data: { enabled, release } })
let Page, wrapper, reply
const originalAdapter = axios.defaults.adapter
try {
  axios.defaults.adapter = async config => {
    calls.push(config)
    let response
    if (config.url === testURL) response = await reply(config)
    else if (config.url === '/api/extensions/config' && config.method === 'get') response = { status: 200, data: storeConfig }
    else throw new Error('unexpected request')
    return { ...response, config, headers: {} }
  }
  Page = require(path.join(web, 'src/pages/ExtensionUpdates/index.vue'))
} finally { axios.defaults.adapter = originalAdapter }

async function settle() {
  await nextTick()
  await flushPromises()
  await nextTick()
}
async function open() {
  user.setStoredCurrentUser(admin)
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: async value => copied.push(value) } })
  wrapper = mount(Page, { attachTo: document.body, global: { plugins: [Antd], components: { ConsolePanel: Panel, ConsolePageHeading: Heading } } })
  await settle()
  assert.deepEqual(calls.map(c => c.url), ['/api/extensions/config'])
}
async function click(action) {
  await wrapper.get('[data-test-' + action + ']').trigger('click')
  await settle()
}
async function select(name) {
  const input = wrapper.get('[data-extension-test] input[type=file]')
  Object.defineProperty(input.element, 'files', { configurable: true, value: [new File(['fixture'], name)] })
  await input.trigger('change')
  await settle()
}
afterEach(async () => {
  wrapper?.unmount()
  Antd.message.destroy()
  user.clearStoredCurrentUser()
  delete navigator.clipboard
  await settle()
  calls.length = copied.length = 0
  document.body.replaceChildren()
})

test('opening the test panel reads once, keeps focus and preserves a staged file across collapse and refresh', async () => {
  await open()
  const button = wrapper.get('[data-test-read]')
  const panel = document.getElementById(button.attributes('aria-controls'))
  assert.equal(button.attributes('aria-expanded'), 'false')
  assert.equal(panel.style.display, 'none')
  let finish
  reply = () => new Promise(resolve => { finish = resolve })
  button.element.focus()
  await click('read')
  await click('read')
  assert.equal(calls.filter(call => call.url === testURL).length, 1)
  assert.equal(document.activeElement, button.element)
  assert.match(panel.textContent, /正在读取测试包状态/)
  finish(ok(false, release))
  await settle()
  assert.equal(document.activeElement, button.element)
  assert.equal(button.attributes('aria-expanded'), 'true')
  await select('next.zip')
  await click('read')
  assert.equal(panel.style.display, 'none')
  await click('upload')
  await click('read')
  assert.match(panel.textContent, /next\.zip/)
  assert.equal(calls.length, 2, 'closing and returning to a pending selection never submits or reloads')
  reply = () => ok(false, release)
  await click('refresh')
  assert.match(panel.textContent, /next\.zip/)
  assert.deepEqual(calls.map(call => call.method), ['get', 'get', 'get'])
})

test('only confirmed test distribution changes the store update notice, never the rebate IDs', async () => {
  await open()
  const store = () => wrapper.get('#extension-edge-id').element.closest('.console-panel')
  const scope = () => store().querySelector('.console-panel__heading').textContent
  assert.match(wrapper.get('[data-extension-test] h2').text(), /浏览器扩展测试包/)
  assert.match(wrapper.get('[data-extension-test] header').text(), /本机和局域网.*新建会话.*优先使用测试包/)
  assert.doesNotMatch(wrapper.text(), /Windows 测试包|默认关闭|测试模式已启用/)
  assert.match(scope(), /只更新商店版.*不会替换测试包/)
  const input = wrapper.get('#extension-chrome-id')
  const idHint = document.getElementById(input.attributes('aria-describedby'))
  assert.match(idHint.textContent, /评价返现.*商店扩展 ID.*不受测试模式或自动检查开关影响/)
  assert.match(idHint.textContent, /清空.*停用对应商店的更新和返现入口/)
  reply = () => ok(true, release)
  await click('read')
  assert.match(scope(), /测试模式已启用.*商店更新对使用测试包的会话不生效/)
  assert.equal(input.element.disabled, false)
  assert.equal(input.element.value, '')
  assert.equal(wrapper.get('#extension-edge-id').element.value, storeConfig.config.edgeId)
  await click('read')
  assert.match(scope(), /测试模式已启用/)
  reply = () => ({ status: 503 })
  await click('read')
  assert.doesNotMatch(scope(), /测试模式已启用/)
  assert.deepEqual(calls.map(c => c.url), ['/api/extensions/config', testURL, testURL])
})

test('an upload returning after keyboard focus moved cannot take focus back from the store form', async () => {
  await open()
  reply = () => ok(false, null)
  await click('read')
  await select('browser.zip')
  let finish
  reply = () => new Promise(resolve => { finish = resolve })
  wrapper.get('[data-test-upload]').element.focus()
  await click('upload')
  const other = wrapper.get('#extension-chrome-id').element
  other.focus()
  finish(ok(false, release))
  await settle()
  assert.equal(document.activeElement, other)
  assert.equal(wrapper.get('[data-test-sha256]').text(), release.sha256)
})

test('the independent package flow uses multipart, pins the served digest and preserves the unsaved store form', async () => {
  await open()
  assert.equal(wrapper.get('[data-edge-native]').text(), '不支持')
  assert.equal(wrapper.get('#extension-edge-id').element.disabled, true)
  await wrapper.get('#extension-chrome-id').setValue('d'.repeat(32))
  reply = () => ok(false, null)
  await click('read')
  assert.equal(wrapper.get('[data-test-status]').text(), '已关闭')
  await select('wrong.exe')
  assert.equal(wrapper.get('[data-test-upload]').element.disabled, true)
  await select('browser.zip')
  assert.equal(calls.length, 2)
  reply = () => ok(false, release)
  await click('upload')
  const post = calls.at(-1)
  assert.equal(post.method, 'post')
  assert.deepEqual([...post.data.keys()], ['file'])
  assert.equal(post.data.get('file').name, 'browser.zip')
  assert.equal(wrapper.get('[data-test-native]').text(), '支持')
  assert.equal(wrapper.get('[data-test-sha256]').text(), release.sha256)
  assert.doesNotMatch(wrapper.text(), /private\.invalid|secret|b{64}/)
  await click('copy-version')
  await click('copy-sha256')
  assert.deepEqual(copied, [release.version, release.sha256])
  for (const enabled of [true, false, true]) {
    reply = () => ok(enabled, release)
    await click('toggle')
    assert.deepEqual(JSON.parse(calls.at(-1).data), { enabled, sha256: release.sha256 })
    assert.equal(wrapper.get('[data-test-status]').text(), enabled ? '已启用' : '已关闭')
    assert.equal(wrapper.text().includes('商店更新对使用测试包的会话不生效'), enabled)
    assert.equal(wrapper.get('#extension-chrome-id').element.value, 'd'.repeat(32))
  }
  await select('replacement.crx')
  assert.equal(wrapper.get('[data-test-toggle]').element.disabled, true)
  reply = () => ok(false, { ...release, format: 'crx', sha256: 'd'.repeat(64) })
  await click('upload')
  assert.equal(wrapper.get('[data-test-status]').text(), '已关闭')
  assert.doesNotMatch(wrapper.text(), /测试模式已启用/)
  assert.equal(wrapper.get('[data-test-sha256]').text(), 'd'.repeat(64))
  reply = () => ok(false, null)
  await click('delete')
  assert.equal(calls.at(-1).method, 'post')
  const confirmation = () => [...document.querySelectorAll('button')].find(button => button.textContent.trim() === '确认删除')
  for (let count = 0; count < 50 && !confirmation(); ++count) await new Promise(resolve => setTimeout(resolve, 10))
  const confirm = confirmation()
  assert.ok(confirm)
  confirm.click()
  await settle()
  assert.equal(wrapper.find('[data-test-toggle]').exists(), false)
  assert.deepEqual(calls.slice(1).map(c => c.method), ['get', 'post', 'put', 'put', 'put', 'post', 'delete'])
  assert.ok(calls.slice(1).every(c => c.url === testURL && c.retryPolicy === 'single' && c.withCredentials))
  assert.equal(wrapper.get('#extension-chrome-id').element.value, 'd'.repeat(32))
  assert.equal(wrapper.get('#extension-edge-id').element.disabled, true)
})

test('invalid uploads keep the known package, changed hashes and uncertain operations require a fresh read', async () => {
  await open()
  reply = () => ok(false, release)
  await click('read')
  reply = () => ({ status: 400, data: { code: 'invalid_extension_test_package', message: 'private diagnostic' } })
  await select('not-an-extension.zip')
  await click('upload')
  assert.match(wrapper.text(), /校验失败/)
  assert.doesNotMatch(wrapper.text(), /private diagnostic/)
  assert.equal(wrapper.get('[data-test-sha256]').text(), release.sha256)
  reply = () => ({ status: 409, data: { code: 'extension_test_changed' } })
  await click('toggle')
  assert.match(wrapper.text(), /已变更/)
  assert.equal(wrapper.find('[data-test-toggle]').exists(), false)
  reply = () => ok(false, { ...release, ordinaryNative: false })
  await click('refresh')
  assert.equal(wrapper.get('[data-test-toggle]').element.disabled, true)
  reply = () => ok(false, release)
  await click('refresh')
  reply = () => ok(true, { ...release, sha256: 'c'.repeat(64) })
  await click('toggle')
  assert.match(wrapper.text(), /暂时无法确认/)
  assert.equal(wrapper.find('[data-test-sha256]').exists(), false)
})

test('a role change clears the package and aborts pending uploads without publishing a late result', async () => {
  await open()
  reply = () => ok(false, null)
  await click('read')
  let finish
  reply = () => new Promise(resolve => { finish = resolve })
  await select('browser.zip')
  await click('upload')
  const upload = calls.at(-1)
  const stale = wrapper.get('[data-test-read]').element
  user.setStoredCurrentUser({ ...admin, role: 'user' })
  await settle()
  assert.equal(upload.signal.aborted, true)
  stale.click()
  finish(ok(false, release))
  await settle()
  assert.equal(wrapper.find('[data-extension-test]').exists(), false)
  assert.equal(calls.length, 3)
})
