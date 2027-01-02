const { test, afterEach } = require('node:test')
const assert = require('node:assert/strict')
const path = require('node:path')
const Module = require('node:module')
require('../helpers/vue-dom.cjs')
const { mount, flushPromises } = require('@vue/test-utils')
const { nextTick } = require('vue')
const Antd = require('ant-design-vue')

const okay = data => ({ status: 200, data })
const calls = []
let policyFixture = { authMode: 'blacklist_only' }
let devicesFixture = [
  { id: 1, sn: '1A2B3C4D', status: 'whitelist', label: '测试棒 #1', remark: '研发', lastBoot0Version: 1, lastBoot0Abi: 1, lastAppVersion: 1, lastFlashUserId: 9, lastFlashUsername: 'admin' },
]
let serverDevicesFixture = null
let usageFixture = [
  { id: 10, sn: '1A2B3C4D', userId: 9, username: 'admin', scriptId: 7, scriptName: '数学脚本', shortCode: 'math01', source: 'activate', launchId: 'launch-1', deviceStatus: 'whitelist', deviceLabel: '测试棒 #1', detectedAt: '2027-01-02T01:00:00Z' },
]
let fwFixture = {
  items: [{ id: 2, version: '3.1.1', filename: 'Ch552WebHid.zip', boot0Version: 1, boot0Abi: 1, appVersion: 1, copierVersion: 1, fullSha256: 'a'.repeat(64), isCurrent: true, createdAt: '2027-01-02T00:00:00Z' }],
  current: { source: 'uploaded', version: '3.1.1', boot0Version: 1, boot0Abi: 1, appVersion: 1, copierVersion: 1, fullSha256: 'a'.repeat(64) },
}
let bootstrapFixture = {
  version: '1.0.0',
  channel: 'stable',
  x64: { version: '1.0.0', filename: 'TikuBootstrap-x64.exe', sha256: 'b'.repeat(64) },
  x86: { version: '1.0.0', filename: 'TikuBootstrap-x86.exe', sha256: 'c'.repeat(64) },
}
let hardwareSnFixture = { sn: '99887766', boot0Version: 2, appVersion: 3 }

const apiPath = path.resolve(__dirname, '../../src/api/AuxDeviceApi.js')
const api = new Module(apiPath)
api.loaded = true
api.exports = {
  getAuxDevicePolicy: async () => { calls.push(['getPolicy']); return okay(policyFixture) },
  updateAuxDevicePolicy: async (authMode) => { calls.push(['updatePolicy', authMode]); policyFixture = { authMode }; return okay(policyFixture) },
  listAuxDevices: async (params) => {
    calls.push(['listDevices', params])
    const pool = params?.keyword && Array.isArray(serverDevicesFixture) ? serverDevicesFixture : devicesFixture
    const kw = String(params?.keyword || '').trim().toUpperCase()
    const items = kw ? pool.filter(item => String(item.sn || '').toUpperCase().includes(kw)) : pool
    return okay({ items, total: items.length, policy: policyFixture })
  },
  createAuxDevice: async (data) => { calls.push(['createDevice', data]); return okay({ id: 2, ...data }) },
  updateAuxDevice: async (id, data) => { calls.push(['updateDevice', id, data]); return okay({ id, ...data }) },
  deleteAuxDevice: async (id) => { calls.push(['deleteDevice', id]); return { status: 204 } },
  listAuxDeviceUsageLogs: async (params) => { calls.push(['listUsage', params]); return okay({ items: usageFixture, total: usageFixture.length }) },
  listAuxFirmwareVersions: async () => { calls.push(['listFw']); return okay(fwFixture) },
  uploadAuxFirmwareVersion: async (file, opts) => { calls.push(['uploadFw', file.name, opts]); return okay({ id: 3, version: '3.2.0', isCurrent: true }) },
  publishAuxFirmwareVersion: async (id) => { calls.push(['publishFw', id]); return okay({ id, isCurrent: true }) },
  deleteAuxFirmwareVersion: async (id) => { calls.push(['deleteFw', id]); return { status: 204 } },
  getScriptBootstrapReleases: async () => { calls.push(['getBootstrap']); return okay(bootstrapFixture) },
  updateScriptBootstrapReleases: async (data) => { calls.push(['updateBootstrap', data]); return okay(data) },
  uploadScriptBootstrapArtifact: async (file, opts) => { calls.push(['uploadBootstrap', file.name, opts]); return okay(bootstrapFixture) },
}
require.cache[apiPath] = api

const updaterPath = path.resolve(__dirname, '../../src/utils/hidKeyboardUpdater.mjs')
const updater = new Module(updaterPath)
updater.loaded = true
updater.exports = {
  readCh552DeviceSn: async () => hardwareSnFixture,
}
require.cache[updaterPath] = updater

const Panel = require('../../src/pages/ScriptManagement/AuxDeviceManagementPanel.vue')

let wrapper
async function settle() { await nextTick(); await flushPromises(); await nextTick(); await flushPromises() }

afterEach(() => {
  if (wrapper) { wrapper.unmount(); wrapper = undefined }
  Antd.Modal.destroyAll()
  Antd.message.destroy()
  document.body.replaceChildren()
  calls.length = 0
  policyFixture = { authMode: 'blacklist_only' }
  devicesFixture = [
    { id: 1, sn: '1A2B3C4D', status: 'whitelist', label: '测试棒 #1', remark: '研发', lastBoot0Version: 1, lastBoot0Abi: 1, lastAppVersion: 1, lastFlashUserId: 9, lastFlashUsername: 'admin' },
  ]
  serverDevicesFixture = null
  fwFixture = {
    items: [{ id: 2, version: '3.1.1', filename: 'Ch552WebHid.zip', boot0Version: 1, boot0Abi: 1, appVersion: 1, copierVersion: 1, fullSha256: 'a'.repeat(64), isCurrent: true, createdAt: '2027-01-02T00:00:00Z' }],
    current: { source: 'uploaded', version: '3.1.1', boot0Version: 1, boot0Abi: 1, appVersion: 1, copierVersion: 1, fullSha256: 'a'.repeat(64) },
  }
  hardwareSnFixture = { sn: '99887766', boot0Version: 2, appVersion: 3 }
})

test('AuxDeviceManagementPanel loads policy, devices, usage logs, firmware versions and bootstrap releases and switches authorization mode', async () => {
  wrapper = mount(Panel, {
    attachTo: document.body,
    props: { canAct: () => true },
    global: { plugins: [Antd] },
  })
  await settle()

  assert.match(wrapper.text(), /1A2B3C4D/)
  assert.match(wrapper.text(), /测试棒 #1/)
  assert.match(wrapper.text(), /数学脚本/)
  assert.match(wrapper.text(), /3\.1\.1/)
  assert.match(wrapper.get('[data-aux-current-firmware]').text(), /管理员上传发布/)
  assert.match(wrapper.text(), /TikuBootstrap-x64\.exe/)

  // Switch policy from blacklist_only -> whitelist_only and save.
  const whitelistRadio = wrapper.find('input[type="radio"][value="whitelist_only"]')
  await whitelistRadio.setValue(true)
  await settle()
  assert.match(wrapper.text(), /当前为白名单模式/)
  await wrapper.find('[data-aux-policy-save]').trigger('click')
  await settle()
  assert.deepEqual(calls.find(c => c[0] === 'updatePolicy'), ['updatePolicy', 'whitelist_only'])
})

test('AuxDeviceManagementPanel distinguishes uploaded vs embedded firmware source', async () => {
  fwFixture.current.source = 'embedded'
  wrapper = mount(Panel, {
    attachTo: document.body,
    props: { canAct: () => true },
    global: { plugins: [Antd] },
  })
  await settle()
  assert.match(wrapper.get('[data-aux-current-firmware]').text(), /镜像内置默认/)
})

test('reading an already-blacklisted hardware SN switches to edit mode and preserves status/label/remark instead of resetting', async () => {
  const blacklisted = { id: 88, sn: 'DEADBEEF', status: 'blacklist', label: '风险设备', remark: '风控拉黑勿放行' }
  serverDevicesFixture = [blacklisted]
  hardwareSnFixture = { sn: 'deadbeef', boot0Version: 2, appVersion: 5 }

  wrapper = mount(Panel, {
    attachTo: document.body,
    props: { canAct: () => true },
    global: { plugins: [Antd] },
  })
  await settle()

  await wrapper.get('[data-aux-read-sn]').trigger('click')
  await settle()

  const state = wrapper.vm.$.setupState
  assert.deepEqual(calls.find(c => c[0] === 'listDevices' && c[1]?.keyword === 'DEADBEEF'), ['listDevices', { keyword: 'DEADBEEF', size: 20 }])
  assert.equal(state.deviceModalOpen, true)
  assert.equal(state.editingDevice?.id, 88)
  assert.equal(state.deviceForm.sn, 'DEADBEEF')
  assert.equal(state.deviceForm.status, 'blacklist')
  assert.equal(state.deviceForm.label, '风险设备')
  assert.equal(state.deviceForm.remark, '风控拉黑勿放行')
  const notice = document.querySelector('[data-aux-modal-existing-notice]')
  assert.ok(notice)
  assert.match(notice.textContent, /该芯片 SN 已登记，已回显当前状态避免误覆盖/)

  // Submitting now updates the existing record via PUT instead of POST Upsert.
  await state.submitDeviceModal()
  await settle()
  assert.equal(calls.some(c => c[0] === 'createDevice'), false)
  assert.deepEqual(calls.find(c => c[0] === 'updateDevice'), ['updateDevice', 88, {
    sn: 'DEADBEEF',
    status: 'blacklist',
    label: '风险设备',
    remark: '风控拉黑勿放行',
  }])
})

test('register modal blocks silent overwrite when submitting an already-registered SN and switches to edit mode', async () => {
  const blacklisted = { id: 99, sn: 'CAFEBABE', status: 'blacklist', label: '封禁棒', remark: '禁止解黑' }
  serverDevicesFixture = [blacklisted]

  wrapper = mount(Panel, {
    attachTo: document.body,
    props: { canAct: () => true },
    global: { plugins: [Antd] },
  })
  await settle()

  const state = wrapper.vm.$.setupState
  await wrapper.get('[data-aux-add-device]').trigger('click')
  await settle()
  // Simulate filling an existing SN and clicking Save immediately without waiting for blur.
  state.deviceForm.sn = 'cafebabe'
  state.deviceForm.status = 'normal'
  state.deviceForm.label = ''
  state.deviceForm.remark = ''
  await state.submitDeviceModal()
  await settle()

  assert.equal(calls.some(c => c[0] === 'createDevice'), false, 'must never POST upsert over an existing SN')
  assert.equal(state.deviceModalOpen, true)
  assert.equal(state.editingDevice?.id, 99)
  assert.equal(state.deviceForm.status, 'blacklist')
  assert.equal(state.deviceForm.label, '封禁棒')
  assert.equal(state.deviceForm.remark, '禁止解黑')
  assert.match(document.querySelector('[data-aux-modal-existing-notice]').textContent, /该芯片 SN 已登记，已回显当前状态避免误覆盖/)
})

test('reading an unregistered hardware SN opens create mode with policy-based default status', async () => {
  policyFixture = { authMode: 'whitelist_only' }
  hardwareSnFixture = { sn: 'ABCDEF12', boot0Version: 3, appVersion: 4 }

  wrapper = mount(Panel, {
    attachTo: document.body,
    props: { canAct: () => true },
    global: { plugins: [Antd] },
  })
  await settle()

  await wrapper.get('[data-aux-read-sn]').trigger('click')
  await settle()

  const state = wrapper.vm.$.setupState
  assert.equal(state.editingDevice, null)
  assert.equal(state.deviceForm.sn, 'ABCDEF12')
  assert.equal(state.deviceForm.status, 'whitelist')
  assert.equal(state.deviceForm.remark, 'Boot0 v3 / OnlyA v4')
  assert.equal(document.querySelector('[data-aux-modal-existing-notice]'), null)
})
