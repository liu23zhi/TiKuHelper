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
let usageFixture = [
  { id: 10, sn: '1A2B3C4D', userId: 9, username: 'admin', scriptId: 7, scriptName: '数学脚本', shortCode: 'math01', source: 'activate', launchId: 'launch-1', deviceStatus: 'whitelist', deviceLabel: '测试棒 #1', detectedAt: '2027-01-02T01:00:00Z' },
]
let fwFixture = {
  items: [{ id: 2, version: '3.1.1', filename: 'Ch552WebHid.zip', boot0Version: 1, boot0Abi: 1, appVersion: 1, copierVersion: 1, fullSha256: 'a'.repeat(64), isCurrent: true, createdAt: '2027-01-02T00:00:00Z' }],
  current: { source: 'database', version: '3.1.1', boot0Version: 1, boot0Abi: 1, appVersion: 1, copierVersion: 1, fullSha256: 'a'.repeat(64) },
}
let bootstrapFixture = {
  version: '1.0.0',
  channel: 'stable',
  x64: { version: '1.0.0', filename: 'TikuBootstrap-x64.exe', sha256: 'b'.repeat(64) },
  x86: { version: '1.0.0', filename: 'TikuBootstrap-x86.exe', sha256: 'c'.repeat(64) },
}

const apiPath = path.resolve(__dirname, '../../src/api/AuxDeviceApi.js')
const api = new Module(apiPath)
api.loaded = true
api.exports = {
  getAuxDevicePolicy: async () => { calls.push(['getPolicy']); return okay(policyFixture) },
  updateAuxDevicePolicy: async (authMode) => { calls.push(['updatePolicy', authMode]); policyFixture = { authMode }; return okay(policyFixture) },
  listAuxDevices: async (params) => { calls.push(['listDevices', params]); return okay({ items: devicesFixture, total: devicesFixture.length, policy: policyFixture }) },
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

const Panel = require('../../src/pages/ScriptManagement/AuxDeviceManagementPanel.vue')

let wrapper
async function settle() { await nextTick(); await flushPromises(); await nextTick(); await flushPromises() }

afterEach(() => {
  if (wrapper) { wrapper.unmount(); wrapper = undefined }
  Antd.Modal.destroyAll()
  document.body.replaceChildren()
  calls.length = 0
  policyFixture = { authMode: 'blacklist_only' }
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
