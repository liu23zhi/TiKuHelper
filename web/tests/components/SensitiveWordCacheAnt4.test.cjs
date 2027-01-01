const { test, afterEach } = require('node:test')
const assert = require('node:assert/strict')
require('../helpers/vue-dom.cjs')
const { mount, flushPromises, config } = require('@vue/test-utils')
const { nextTick } = require('vue')
const axios = require('axios')
const { setStoredCurrentUser, clearStoredCurrentUser } = require('../../src/utils/currentUser.js')
const { registerConsoleUI } = require('../../src/registerUI.js')

for (const name of ['ConsolePageHeading', 'ConsolePanel', 'ConsoleSummaryGrid', 'ConsoleTableShell']) delete config.global.components[name]

const entriesUrl = '/api/admin/sensitive-word-cache'
const statusUrl = entriesUrl + '/status'
const diagnosticId = '3'.repeat(32)
const calls = []
let entries, status, page
axios.defaults.adapter = async config => {
  calls.push(config)
  if (config.url !== entriesUrl && config.url !== statusUrl) throw new Error('Unmocked request')
  const response = await (config.url === entriesUrl ? entries(config) : status(config))
  return { headers: { 'x-request-id': diagnosticId }, config, request: { memoryOnly: true }, ...response }
}
const SensitiveWord = require('../../src/pages/SensitiveWord/index.vue')

async function settle() {
  await nextTick()
  await flushPromises()
  await nextTick()
}

async function open() {
  setStoredCurrentUser({ id: 1, status: 'enabled', role: 'admin' })
  page = mount(SensitiveWord, { global: { plugins: [{ install: registerConsoleUI }], stubs: { AdminDataTransfer: true } } })
  await settle()
  return page
}

afterEach(() => {
  page?.unmount()
  page = null
  clearStoredCurrentUser()
  calls.length = 0
})

test('entries become usable while global statistics are pending and page changes do not fan out', async () => {
  let finishStats
  status = () => new Promise(resolve => { finishStats = resolve })
  entries = config => ({ status: 200, data: {
    data: [{ textHash: String(config.params.page).repeat(64), state: 'hit', maskedText: '屏蔽参考' }],
    total: 40, page: config.params.page, pageSize: 20,
  } })
  const wrapper = await open()
  assert.deepEqual(calls.map(call => call.url), [entriesUrl, statusUrl])
  assert.equal(calls[0].params.includeStates, false)
  assert.match(wrapper.text(), /屏蔽参考/)
  assert.equal(wrapper.vm.hasStats, false)
  assert.equal(wrapper.vm.loading, false)
  assert.equal(wrapper.vm.statsLoading, true)
  await wrapper.vm.onTableChange({ current: 2, pageSize: 20 })
  assert.equal(wrapper.vm.pagination.current, 2)
  assert.equal(calls.filter(call => call.url === statusUrl).length, 1)

  finishStats({ status: 503, data: { code: 'sensitive_word_cache_unavailable', message: 'PRIVATE_FIXTURE_MESSAGE' } })
  await settle()
  assert.match(wrapper.text(), /全库统计暂不可用/)
  assert.match(wrapper.text(), /屏蔽参考/)
  assert.doesNotMatch(wrapper.text(), /PRIVATE_FIXTURE_MESSAGE/)
  assert.equal(wrapper.find('[data-request-diagnostic]').text(), diagnosticId)
})

test('list failures stay separate from counters and demoting the account clears both', async () => {
  entries = () => ({ status: 503, data: { code: 'sensitive_word_cache_schema_unavailable' } })
  status = () => ({ status: 200, data: { states: { hit: 11, clean: 20, failed: 5 } } })
  const wrapper = await open()
  assert.equal(wrapper.vm.hasStats, true)
  assert.equal(wrapper.vm.counts.hit, 11)
  assert.match(wrapper.text(), /敏感词检测记录的数据表未就绪/)
  assert.equal(calls.filter(call => call.url === entriesUrl).length, 1)

  setStoredCurrentUser({ id: 2, status: 'enabled', role: 'user' })
  await settle()
  assert.match(wrapper.text(), /当前身份无敏感词检测记录管理权限/)
  assert.doesNotMatch(wrapper.text(), /数据表未就绪/)
  assert.equal(calls.length, 2)
})
