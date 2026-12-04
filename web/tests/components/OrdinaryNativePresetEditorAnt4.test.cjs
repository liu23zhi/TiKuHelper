const { test, afterEach, after } = require('node:test')
const assert = require('node:assert/strict')
require('../helpers/vue-dom.cjs')
const { mount, flushPromises } = require('@vue/test-utils')
const Antd = require('ant-design-vue')
const axios = require('axios')
const { setStoredCurrentUser, clearStoredCurrentUser } = require('../../src/utils/currentUser.js')

const width = 'common.settings.windows-panel-width'
const config = () => ({ dataDir: '.data', settings: {
  'common.settings.windows-panel-enabled': true,
  'common.settings.windows-panel-collapsed': false,
  'common.settings.windows-panel-top': 16,
  'common.settings.windows-panel-right': 16,
  [width]: 460,
  'common.settings.windows-panel-theme': 'pink',
} })
const originalAdapter = axios.defaults.adapter
let wrapper, writes
axios.defaults.adapter = async request => {
  if (request.method === 'get') return {
    status: 200, data: { schema: 'ordinary-native-options/v1', config: config(), note: '保留说明' }, config: request,
  }
  assert.equal(request.method, 'put')
  assert.equal(request.url, '/api/admin/ordinary-native-preset')
  const data = JSON.parse(request.data)
  writes.push(data)
  return { status: 200, data, config: request }
}
afterEach(() => { wrapper?.unmount(); clearStoredCurrentUser(); document.body.replaceChildren() })
after(() => { axios.defaults.adapter = originalAdapter })
const Preset = require('../../src/pages/ScriptManagement/OrdinaryNativePreset.vue')

async function openEditor() {
  writes = []
  setStoredCurrentUser({ role: 'admin', id: 101, status: 'enabled' })
  wrapper = mount(Preset, { attachTo: document.body, props: { admin: true, entry: { isCurrent: () => true } },
    global: { plugins: [Antd] } })
  await wrapper.get('[data-preset-open]').trigger('click')
  await flushPromises()
  return wrapper.get('[role="dialog"]')
}

test('visual and JSON editors update the current draft while saved output waits for confirmation', async () => {
  const dialog = await openEditor()
  const currentPreview = dialog.get('[data-preset-draft-preview]')
  const savedPreview = dialog.get('[data-preset-preview]')
  const field = dialog.get('form input[max="800"]')
  const editor = dialog.get('[data-preset-json-input]')
  assert.equal(currentPreview.element.readOnly, true)
  assert.deepEqual(JSON.parse(currentPreview.element.value), config())
  await field.setValue(550)
  assert.equal(JSON.parse(currentPreview.element.value).settings[width], 550)
  assert.equal(JSON.parse(editor.element.value).settings[width], 550)

  const manual = config()
  manual.settings[width] = 615
  await editor.setValue(JSON.stringify(manual))
  assert.equal(field.element.value, '550')
  await dialog.get('[data-preset-json-apply]').trigger('click')
  assert.equal(field.element.value, '615')
  assert.deepEqual(JSON.parse(currentPreview.element.value), manual)
  assert.equal(JSON.parse(savedPreview.element.value).settings[width], 460)
  assert.deepEqual(writes, [])

  await dialog.get('form').trigger('submit')
  await flushPromises()
  assert.deepEqual(writes, [{ schema: 'ordinary-native-options/v1', config: manual, note: '保留说明' }])
  assert.deepEqual(JSON.parse(savedPreview.element.value), manual)
})

test('unapplied and invalid JSON cannot replace the draft or reach the save request', async () => {
  const dialog = await openEditor()
  const editor = dialog.get('[data-preset-json-input]')
  const invalid = config()
  invalid.settings[width] = 801
  const candidates = [
    '{',
    JSON.stringify(config()) + ' '.repeat(32 * 1024),
    JSON.stringify(invalid),
    JSON.stringify({ ...config(), dataDir: 'C:relative' }),
    JSON.stringify(config()).replace('"dataDir":', '"dataDir":".other","dataDir":'),
  ]
  for (const candidate of candidates) {
    await editor.setValue(candidate)
    await dialog.get('form').trigger('submit')
    assert.deepEqual(writes, [])
    await dialog.get('[data-preset-json-apply]').trigger('click')
    const message = dialog.get('[data-preset-json-error]')
    assert.equal(editor.attributes('aria-invalid'), 'true')
    assert.equal(editor.attributes('aria-describedby'), message.attributes('id'))
    assert.equal(editor.element.value, candidate)
    assert.deepEqual(JSON.parse(dialog.get('[data-preset-draft-preview]').element.value), config())
  }
  await dialog.get('[data-preset-json-reset]').trigger('click')
  assert.equal(dialog.find('[data-preset-json-error]').exists(), false)
  assert.deepEqual(JSON.parse(editor.element.value), config())
})

test('the modal close control returns to the preset entry', async () => {
  const dialog = await openEditor()
  const trigger = wrapper.get('[data-preset-open]')
  assert.equal(trigger.attributes('aria-haspopup'), 'dialog')
  assert.equal(trigger.attributes('aria-expanded'), 'true')
  await dialog.get('button.ant-modal-close').trigger('click')
  assert.equal(trigger.attributes('aria-expanded'), 'false')
  assert.equal(wrapper.find('[data-preset-draft-preview]').exists(), false)
})

test('advanced preferences save only explicit values, reload into the local generator, and can return to legacy v1', async () => {
  const dialog = await openEditor()
  const shared = dialog.get('form [data-native-advanced]')
  const generator = dialog.get('[data-native-parameter-generator]')
  const field = (area, key) => area.get(`select[name="${key}"]`)
  const advanced = {
    'common.settings.extension-enabled': false,
    'common.settings.windows-answer-threads': 2,
    'cx.new.study.enableAnswer': false,
    'cx.new.study.enableAIFallbackAnswer': true,
    'cx.new.study.useAsyncTikuSearch': false,
    'cx.new.study.aiFallbackFailureAction': 'skip',
    'cx.new.study.enableLocalQuestionCache': false,
  }
  for (const [key, value] of Object.entries(advanced)) {
    assert.equal(field(shared, key).element.value, '')
    await field(shared, key).setValue(String(value))
  }
  assert.deepEqual(writes, [])
  const extendedConfig = config()
  Object.assign(extendedConfig.settings, advanced)
  assert.deepEqual(JSON.parse(dialog.get('[data-preset-draft-preview]').element.value), extendedConfig)
  await dialog.get('form').trigger('submit')
  await flushPromises()
  assert.deepEqual(writes, [{ schema: 'ordinary-native-options/v2', config: extendedConfig, note: '保留说明' }])

  await generator.get('input[name="nativePath"]').setValue('C:\\Tools\\chaoxing_plus.exe')
  assert.equal(generator.get('[data-native-copy-cli]').element.disabled, false)
  await generator.get('[data-native-load-preset]').trigger('click')
  assert.equal(generator.get('[data-native-copy-cli]').element.disabled, true)
  assert.equal(generator.get('[data-native-output-cli]').element.value, '')
  assert.match(generator.text(), /仅支持原生 JSON/)
  assert.equal(generator.get('[data-native-copy-json]').element.disabled, false)
  assert.deepEqual(JSON.parse(generator.get('[data-native-output-json]').element.value), extendedConfig)

  const editor = dialog.get('[data-preset-json-input]')
  for (const invalid of [
    { 'common.settings.extension-enabled': null },
    { 'common.settings.windows-answer-threads': 5 },
    { 'cx.new.study.aiFallbackFailureAction': 'ignore' },
    { 'cx.new.study.enableExamAutoSubmit': true },
  ]) {
    const input = config()
    Object.assign(input.settings, invalid)
    await editor.setValue(JSON.stringify(input))
    await dialog.get('[data-preset-json-apply]').trigger('click')
    assert.ok(dialog.get('[data-preset-json-error]').text())
    assert.deepEqual(JSON.parse(dialog.get('[data-preset-draft-preview]').element.value), extendedConfig)
  }
  await editor.setValue(JSON.stringify(config()))
  await dialog.get('[data-preset-json-apply]').trigger('click')
  assert.deepEqual(JSON.parse(dialog.get('[data-preset-draft-preview]').element.value), config())
  await dialog.get('form').trigger('submit')
  await flushPromises()
  assert.deepEqual(writes[1], { schema: 'ordinary-native-options/v1', config: config(), note: '保留说明' })
  await generator.get('[data-native-load-preset]').trigger('click')
  assert.equal(generator.get('[data-native-copy-cli]').element.disabled, false)
  assert.deepEqual(JSON.parse(generator.get('[data-native-output-json]').element.value), config())
})
