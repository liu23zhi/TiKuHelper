const { test, afterEach, after } = require('node:test')
const assert = require('node:assert/strict')
require('../helpers/vue-dom.cjs')
const { mount, flushPromises } = require('@vue/test-utils')
const Antd = require('ant-design-vue')
const axios = require('axios')
const { setStoredCurrentUser, clearStoredCurrentUser } = require('../../src/utils/currentUser.js')

const Prefix = 'common.settings.windows-panel-'
const fixture = { schema: 'ordinary-native-options/v1', config: {
  dataDir: 'C:\\资料\\缓存\\',
  settings: {
    [Prefix + 'enabled']: true, [Prefix + 'collapsed']: false,
    [Prefix + 'top']: 24, [Prefix + 'right']: 30,
    [Prefix + 'width']: 510, [Prefix + 'theme']: 'green',
  },
}, note: '不要写进原生输出' }
const originalAdapter = axios.defaults.adapter
let wrapper, calls
axios.defaults.adapter = async config => {
  calls.push([config.method, config.url])
  assert.deepEqual([config.method, config.url], ['get', '/api/ordinary-native-preset'])
  return { status: 200, data: fixture, config }
}
afterEach(() => { wrapper?.unmount(); clearStoredCurrentUser(); document.body.replaceChildren() })
after(() => { axios.defaults.adapter = originalAdapter })
const Preset = require('../../src/pages/ScriptManagement/OrdinaryNativePreset.vue')

async function openModal() {
  calls = []
  setStoredCurrentUser({ role: 'admin', id: 101, status: 'enabled' })
  wrapper = mount(Preset, { attachTo: document.body, props: { admin: true, entry: { isCurrent: () => true } },
    global: { plugins: [Antd] } })
  await wrapper.get('[data-preset-open]').trigger('click')
  await flushPromises()
  return wrapper.get('[role="dialog"]')
}

test('modal renders graphical native CLI and JSON from an explicit, local copy of the shared preset', async () => {
  const dialog = await openModal()
  const local = dialog.get('[data-native-parameter-generator]')
  const exe = local.get('input[name="nativePath"]')
  const cli = local.get('[data-native-output-cli]')
  const json = local.get('[data-native-output-json]')
  const load = local.get('[data-native-load-preset]')
  const localDir = local.get('input[name="generatorDataDir"]')
  assert.equal(localDir.element.value, '.data')
  assert.equal(cli.element.value, '')
  assert.equal(json.element.value, '')
  assert.equal(cli.element.readOnly, true)
  assert.equal(json.element.readOnly, true)

  await exe.setValue('C:\\Program Files\\chaoxing_plus.exe')
  await load.trigger('click')
  assert.equal(exe.element.value, 'C:\\Program Files\\chaoxing_plus.exe')
  assert.equal(localDir.element.value, fixture.config.dataDir)
  await local.get('input[name="generatorPanelWidth"]').setValue('620')
  await local.get('input[name="generatorPanelEnabled"]').setValue(false)
  await local.get('select[name="generatorPanelTheme"]').setValue('blue')
  assert.equal(cli.element.value, '"C:\\Program Files\\chaoxing_plus.exe" --data-dir "C:\\资料\\缓存\\\\" --no-panel --panel-expanded --panel-top 24 --panel-right 30 --panel-width 620 --panel-theme blue')
  assert.deepEqual(JSON.parse(json.element.value), { dataDir: fixture.config.dataDir, settings: {
    [Prefix + 'enabled']: false, [Prefix + 'collapsed']: false,
    [Prefix + 'top']: 24, [Prefix + 'right']: 30,
    [Prefix + 'width']: 620, [Prefix + 'theme']: 'blue',
  } })
  assert.doesNotMatch(json.element.value, /不要写进原生输出|chaoxing_plus\.exe|ordinary-native-options/)
  assert.deepEqual(JSON.parse(dialog.get('[data-preset-draft-preview]').element.value), fixture.config)
  assert.deepEqual(JSON.parse(dialog.get('[data-preset-preview]').element.value), fixture.config)
  assert.deepEqual(calls, [['get', '/api/ordinary-native-preset']])
  await wrapper.get('[data-preset-open]').trigger('click')
  await wrapper.get('[data-preset-open]').trigger('click')
  assert.equal(wrapper.get('[data-native-parameter-generator] input[name="nativePath"]').element.value, '')
  assert.equal(wrapper.get('[data-native-parameter-generator] input[name="generatorDataDir"]').element.value, '.data')
  assert.deepEqual(calls, [['get', '/api/ordinary-native-preset']])
})

test('an invalid native input clears the last successful output and disables copy and download', async () => {
  const dialog = await openModal()
  const local = dialog.get('[data-native-parameter-generator]')
  const exe = local.get('input[name="nativePath"]')
  const dataDir = local.get('input[name="generatorDataDir"]')
  const width = local.get('input[name="generatorPanelWidth"]')
  const cli = local.get('[data-native-output-cli]')
  const json = local.get('[data-native-output-json]')
  await exe.setValue('C:\\Tools\\chaoxing_plus.exe')
  for (const [field, bad, restored] of [
    [exe, 'chaoxing_plus.exe', 'C:\\Tools\\chaoxing_plus.exe'],
    [exe, '\\\\.\\C:\\Tools\\chaoxing_plus.exe', 'C:\\Tools\\chaoxing_plus.exe'],
    [exe, 'C:\\Tools\\other.exe', 'C:\\Tools\\chaoxing_plus.exe'],
    [dataDir, 'C:relative', '.data'],
    [dataDir, 'C:\\資料\\NUL.txt', '.data'],
    [dataDir, '.data & extra', '.data'],
    [width, '5e2', '500'],
    [width, '801', '500'],
  ]) {
    assert.notEqual(json.element.value, '')
    await field.setValue(bad)
    assert.equal(cli.element.value, '', bad)
    assert.equal(json.element.value, '', bad)
    assert.equal(local.get('[data-native-copy-cli]').element.disabled, true, bad)
    assert.equal(local.get('[data-native-copy-json]').element.disabled, true, bad)
    assert.equal(local.get('[data-native-export-config]').element.disabled, true, bad)
    await field.setValue(restored)
  }
  assert.deepEqual(calls, [['get', '/api/ordinary-native-preset']])
})

test('copy and native JSON download emit only the visible isolated outputs', async () => {
  const dialog = await openModal()
  const local = dialog.get('[data-native-parameter-generator]')
  await local.get('input[name="nativePath"]').setValue('\\\\files\\share\\chaoxing_plus.exe')
  const clipboard = [], links = [], blobs = []
  const oldClipboard = Object.getOwnPropertyDescriptor(navigator, 'clipboard')
  const oldCreate = URL.createObjectURL
  const oldRevoke = URL.revokeObjectURL
  const oldClick = window.HTMLAnchorElement.prototype.click
  Object.defineProperty(navigator, 'clipboard', { value: { writeText: async text => { clipboard.push(text) } }, configurable: true })
  URL.createObjectURL = blob => (blobs.push(blob), 'blob:fixture/ordinary-native-config')
  URL.revokeObjectURL = () => {}
  window.HTMLAnchorElement.prototype.click = function () { links.push([this.href, this.download]) }
  try {
    await local.get('[data-native-copy-cli]').trigger('click')
    await local.get('[data-native-copy-json]').trigger('click')
    await local.get('[data-native-export-config]').trigger('click')
    await new Promise(resolve => setTimeout(resolve, 1))
  } finally {
    if (oldClipboard) Object.defineProperty(navigator, 'clipboard', oldClipboard)
    else delete navigator.clipboard
    URL.createObjectURL = oldCreate
    URL.revokeObjectURL = oldRevoke
    window.HTMLAnchorElement.prototype.click = oldClick
  }
  assert.deepEqual(clipboard, [local.get('[data-native-output-cli]').element.value, local.get('[data-native-output-json]').element.value])
  assert.deepEqual(links, [['blob:fixture/ordinary-native-config', 'chaoxing-plus.json']])
  assert.equal(blobs[0].type, 'application/json')
  assert.equal(await blobs[0].text(), clipboard[1] + '\n')
  assert.deepEqual(calls, [['get', '/api/ordinary-native-preset']])
})
