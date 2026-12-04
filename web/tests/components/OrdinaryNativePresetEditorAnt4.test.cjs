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
