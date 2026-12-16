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
const scriptsRoute = '/api/scripts'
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
let wrapper, history, router, calls, saved, saveReply, readReply, scriptReply, scriptScopes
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
  if (config.url === '/api/script-interaction-defaults') return { status: 200, data: { answerMode: 'auto' }, config }
  if (config.url === scriptsRoute) {
    scriptScopes.push(config.params.scope)
    return { ...await (scriptReply || { status: 200, data: [] }), config }
  }
  return { status: 200, data: config.url.includes('script-domain-formats') ? { formats: [] } : [], config }
}
const Page = require('../../src/pages/ScriptManagement/index.vue')
const settle = async () => { await nextTick(); await flushPromises(); await nextTick(); await flushPromises() }

async function open(role, route = role === 'admin' ? '/script-admin' : '/scripts', initialScripts) {
  calls = []; scriptScopes = []; saved = fixture(); saveReply = readReply = undefined
  scriptReply = initialScripts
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
const deferred = () => {
  let finish
  const promise = new Promise(resolve => { finish = resolve })
  return { promise, finish }
}
const show = async () => { await toggle().trigger('click'); await settle() }

afterEach(async () => {
  wrapper?.unmount(); history?.destroy(); clearStoredCurrentUser(); document.body.replaceChildren()
  await settle()
})
after(() => { axios.defaults.adapter = original })

test('my scripts has no standalone preset for a regular user', async () => {
  await open('user')
  assert.match(wrapper.text(), /我的脚本/)
  assert.equal(wrapper.find('[data-native-preset]').exists(), false)
  assert.deepEqual(calls, [])
})

test('旧预置的网络共享目录可由管理员改为本机目录，修正前不可载入、另存或导出', async () => {
  await open('admin')
  saved.config.dataDir = '\\\\team\\share\\data'
  await show()
  const path = form().get('input[name="dataDir"]')
  assert.equal(path.element.value, saved.config.dataDir)
  assert.match(panel().text(), /已保存的预置使用网络共享目录/)
  assert.equal(panel().get('[data-native-load-preset]').element.disabled, true)
  assert.equal(panel().get('[data-preset-download]').element.disabled, true)
  await form().trigger('submit')
  assert.deepEqual(calls, [['get', previewRoute]])
  await path.setValue('.\\本机目录')
  await form().trigger('submit')
  await settle()
  assert.deepEqual(calls, [['get', previewRoute], ['put', saveRoute]])
  assert.equal(saved.config.dataDir, '.\\本机目录')
  assert.equal(panel().get('[data-preset-download]').element.disabled, false)
  await panel().get('[data-native-load-preset]').trigger('click')
  assert.equal(panel().get('input[name="generatorDataDir"]').element.value, '.\\本机目录')
  await form().get('[data-preset-json-input]').setValue(JSON.stringify({ ...saved.config, dataDir: '//team/share/data' }))
  await form().get('[data-preset-json-apply]').trigger('click')
  assert.match(form().get('[data-preset-json-error]').text(), /数据目录不支持网络共享路径/)
  assert.equal(path.element.value, '.\\本机目录')
})

test('admin view previews the saved config, renders inert note and explicitly downloads the envelope', async () => {
  await open('admin')
  await show()
  assert.equal(preview().element.readOnly, true)
  assert.deepEqual(JSON.parse(preview().element.value), saved.config)
  assert.equal(note().element.textContent, saved.note)
  assert.equal(note().find('em').exists(), false)
  assert.match(panel().text(), /支持相应版本的原生参数生成器手动导入。这个预置包不能直接作为 EXE 配置使用/)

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

test('only explicit admin save updates the published preview; rejection retains the draft; my scripts has no preset', async () => {
  await open('admin')
  await show()
  const dataDir = () => form().get('input[name="dataDir"]')
  await dataDir().setValue('.\\工作资料')
  await form().get('textarea[name="note"]').setValue('说明\n 第二行  ')
  assert.equal(JSON.parse(preview().element.value).dataDir, saved.config.dataDir)
  assert.deepEqual(calls, [['get', previewRoute]])

  saveReply = { status: 400, data: { message: '普通原生预置不符合配置格式：请输入有效的普通 Windows 数据目录' } }
  await form().trigger('submit'); await settle()
  assert.match(panel().text(), /普通原生预置不符合配置格式：请输入有效的普通 Windows 数据目录/)
  assert.equal(dataDir().element.value, '.\\工作资料')
  saveReply = undefined
  await form().trigger('submit'); await settle()
  assert.deepEqual(calls, [['get', previewRoute], ['put', saveRoute], ['put', saveRoute]])
  assert.equal(JSON.parse(preview().element.value).dataDir, '.\\工作资料')
  assert.equal(note().element.textContent, '说明\n 第二行  ')

  await router.push('/scripts'); await settle()
  assert.match(wrapper.text(), /我的脚本/)
  assert.equal(wrapper.find('[data-native-preset]').exists(), false)
  assert.deepEqual(calls, [['get', previewRoute], ['put', saveRoute], ['put', saveRoute]])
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
  assert.equal(wrapper.find('[data-native-preset]').exists(), false)
  assert.deepEqual(calls, [['get', previewRoute]])
})

test('script list announces loading and failure without presenting a false empty result, then retries the same scope', async () => {
  const firstRead = deferred()
  await open('user', '/scripts', firstRead.promise)
  assert.deepEqual(scriptScopes, ['self'])
  assert.ok(wrapper.findAll('[role="status"]').some(node => node.text() === '正在加载…'))
  assert.doesNotMatch(wrapper.text(), /暂无脚本指令|脚本列表尚未读取成功|脚本数/)
  firstRead.finish({ status: 400, data: { message: 'fixture internal list detail' } })
  await settle()
  assert.ok(wrapper.findAll('[role="alert"]').some(node => /加载脚本列表失败/.test(node.text())))
  assert.doesNotMatch(wrapper.text(), /正在加载…|暂无脚本指令|fixture internal list detail/)
  const retry = wrapper.findAll('button').find(node => node.text() === '重试加载')
  assert.ok(retry)
  scriptReply = { status: 200, data: [] }
  await retry.trigger('click'); await settle()
  assert.deepEqual(scriptScopes, ['self', 'self'])
  assert.match(wrapper.text(), /暂无脚本指令/)
  assert.doesNotMatch(wrapper.text(), /加载脚本列表失败/)
})

test('preset preview distinguishes pending, access denied and successful retry without raw failure detail', async () => {
  await open('admin')
  const firstRead = deferred()
  readReply = firstRead.promise
  await show()
  assert.equal(panel().get('[role="status"]').text(), '正在加载…')
  assert.equal(panel().find('[data-preset-preview]').exists(), false)
  firstRead.finish({ status: 403, data: { message: 'fixture internal access detail' } })
  await settle()
  assert.match(panel().get('[role="alert"]').text(), /无权限/)
  assert.doesNotMatch(panel().text(), /fixture internal access detail/)
  const secondRead = deferred()
  readReply = secondRead.promise
  await panel().findAll('button').find(node => node.text() === '重试加载').trigger('click')
  await settle()
  secondRead.finish({ status: 200, data: saved })
  await settle()
  assert.equal(panel().find('[role="status"]').exists(), false)
  assert.equal(panel().find('[role="alert"]').exists(), false)
  assert.equal(preview().element.readOnly, true)
})

test('admin save reports a confirmed result only after the valid response and keeps the draft on failure', async () => {
  await open('admin')
  await show()
  const dataDir = () => form().get('input[name="dataDir"]')
  await dataDir().setValue('.\\待提交')
  const firstSave = deferred()
  saveReply = firstSave.promise
  await form().trigger('submit'); await settle()
  assert.equal(panel().get('[role="status"]').text(), '正在保存…')
  assert.doesNotMatch(panel().text(), /已保存共享预置/)
  assert.equal(JSON.parse(preview().element.value).dataDir, saved.config.dataDir)
  firstSave.finish({ status: 500, data: { message: 'fixture internal save detail' } })
  await settle()
  assert.match(panel().get('[role="alert"]').text(), /保存结果未确认.*核对/)
  assert.doesNotMatch(panel().text(), /fixture internal save detail|已保存共享预置/)
  assert.equal(dataDir().element.value, '.\\待提交')
  saveReply = undefined
  await form().trigger('submit'); await settle()
  assert.equal(panel().get('[role="status"]').text(), '已保存共享预置。')
  assert.equal(panel().find('[role="alert"]').exists(), false)
  assert.equal(JSON.parse(preview().element.value).dataDir, '.\\待提交')
  await toggle().trigger('click'); await show()
  assert.equal(panel().find('[role="status"]').exists(), false)
})
