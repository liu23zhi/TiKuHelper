const { test, afterEach, after } = require('node:test')
const assert = require('node:assert/strict')
require('../helpers/vue-dom.cjs')
const { mount, flushPromises } = require('@vue/test-utils')
const { nextTick } = require('vue')
const { createRouter, createMemoryHistory, RouterView } = require('vue-router')
const axios = require('axios')
const Antd = require('ant-design-vue')
const { setStoredCurrentUser, clearStoredCurrentUser } = require('../../src/utils/currentUser.js')

const previewRoute = '/api/ordinary-native-preset'
const saveRoute = '/api/admin/ordinary-native-preset'
const fixture = () => ({
  schema: 'ordinary-native-options/v1',
  config: { dataDir: 'C:\\资料\\工作目录\\', settings: {
    'common.settings.windows-panel-enabled': true, 'common.settings.windows-panel-collapsed': true,
    'common.settings.windows-panel-top': 16, 'common.settings.windows-panel-right': 16,
    'common.settings.windows-panel-width': 460, 'common.settings.windows-panel-theme': 'pink',
  } },
  note: '  <em>只是说明</em> 📎  ',
})
const original = axios.defaults.adapter
let wrapper, history, router, calls, saved, saveReply, readReply
axios.defaults.adapter = async config => {
  if (config.url === previewRoute || config.url === saveRoute) {
    calls.push([config.method, config.url])
    if (config.method === 'get') return { ...await (readReply || { status: 200, data: saved }), config }
    assert.equal(config.method, 'put')
    assert.equal(config.url, saveRoute)
    const update = JSON.parse(config.data)
    const response = saveReply ? await saveReply : { status: 200, data: update }
    if (response.status === 200) saved = update
    return { ...response, config }
  }
  assert.equal(config.method, 'get', 'opening a preset must not touch script mutations')
  return { status: 200, data: config.url.includes('script-domain-formats') ? { formats: [] } : [], config }
}
const Page = require('../../src/pages/ScriptManagement/index.vue')
const settle = async () => { await nextTick(); await flushPromises(); await nextTick(); await flushPromises() }

async function open(role, route = role === 'admin' ? '/script-admin' : '/scripts') {
  calls = []; saved = fixture(); saveReply = readReply = undefined
  setStoredCurrentUser({ role, id: role === 'admin' ? 101 : 102, status: 'enabled' })
  history = createMemoryHistory()
  router = createRouter({ history, routes: [
    { path: '/script-admin', name: 'script-admin', component: Page, meta: { viewMode: 'admin' } },
    { path: '/scripts', name: 'scripts', component: Page, meta: { viewMode: 'self' } },
  ] })
  await router.push(route)
  wrapper = mount(RouterView, { attachTo: document.body, global: { plugins: [router, Antd] } })
  await settle()
  assert.deepEqual(calls, [], 'loading the surrounding page does not read or write presets')
}
const toggle = () => wrapper.get('[data-preset-open]')
const panel = () => wrapper.get('[data-native-preset]')
const form = () => panel().find('form')
const preview = () => panel().get('[data-preset-preview]')
const note = () => panel().get('[data-preset-note]')
const show = async () => { await toggle().trigger('click'); await settle() }

afterEach(async () => {
  wrapper?.unmount(); history?.destroy(); clearStoredCurrentUser(); document.body.replaceChildren()
  await settle()
})
after(() => { axios.defaults.adapter = original })

test('authenticated ordinary view previews the saved config, renders inert note and explicitly downloads the envelope', async () => {
  await open('user')
  await show()
  assert.equal(form().exists(), false)
  assert.equal(preview().element.readOnly, true)
  assert.deepEqual(JSON.parse(preview().element.value), saved.config)
  assert.equal(note().element.textContent, saved.note)
  assert.equal(note().find('em').exists(), false)
  assert.match(panel().text(), /支持预置导入的原生参数生成器/)

  const links = [], blobs = []
  const originalBlobURL = URL.createObjectURL
  const originalRevoke = URL.revokeObjectURL
  const originalClick = window.HTMLAnchorElement.prototype.click
  URL.createObjectURL = blob => (blobs.push(blob), 'blob:fixture/ordinary-preset')
  URL.revokeObjectURL = () => {}
  window.HTMLAnchorElement.prototype.click = function () { links.push([this.href, this.download]) }
  try {
    await panel().get('[data-preset-download]').trigger('click')
    await new Promise(resolve => setTimeout(resolve, 1))
  } finally {
    URL.createObjectURL = originalBlobURL
    URL.revokeObjectURL = originalRevoke
    window.HTMLAnchorElement.prototype.click = originalClick
  }
  assert.deepEqual(links, [['blob:fixture/ordinary-preset', 'ordinary-native-preset.json']])
  assert.equal(blobs[0].type, 'application/json')
  assert.deepEqual(JSON.parse(await blobs[0].text()), saved)
  assert.deepEqual(calls, [['get', previewRoute]])
})

test('only explicit admin save updates the published preview; rejection retains the draft; my scripts stays read-only', async () => {
  await open('admin')
  await show()
  const dataDir = () => form().get('input[name="dataDir"]')
  await dataDir().setValue('.\\工作资料')
  await form().get('textarea[name="note"]').setValue('说明\n 第二行  ')
  assert.equal(JSON.parse(preview().element.value).dataDir, saved.config.dataDir)
  assert.deepEqual(calls, [['get', previewRoute]])

  saveReply = { status: 400, data: { message: '配置不符合原生契约' } }
  await form().trigger('submit'); await settle()
  assert.match(panel().text(), /配置不符合原生契约/)
  assert.equal(dataDir().element.value, '.\\工作资料')
  saveReply = undefined
  await form().trigger('submit'); await settle()
  assert.deepEqual(calls, [['get', previewRoute], ['put', saveRoute], ['put', saveRoute]])
  assert.equal(JSON.parse(preview().element.value).dataDir, '.\\工作资料')
  assert.equal(note().element.textContent, '说明\n 第二行  ')

  await router.push('/scripts'); await settle()
  await show()
  assert.equal(form().exists(), false)
  assert.equal(JSON.parse(preview().element.value).dataDir, '.\\工作资料')
})

test('an older administrator preview response does not populate a replacement account view', async () => {
  await open('admin')
  let release
  readReply = new Promise(resolve => { release = resolve })
  await show()
  setStoredCurrentUser({ id: 221, role: 'user', status: 'enabled' })
  await router.push('/scripts'); await settle()
  release({ status: 200, data: { ...saved, note: 'previous scope marker' } })
  await settle()
  assert.doesNotMatch(wrapper.text(), /previous scope marker/)
  readReply = undefined
  await show()
  assert.equal(note().element.textContent, saved.note)
  assert.equal(form().exists(), false)
})
