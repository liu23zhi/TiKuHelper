const { test, afterEach } = require('node:test')
const assert = require('node:assert/strict'), path = require('node:path'), Module = require('node:module')
const web = process.env.TIKU_WEB_SOURCE || path.resolve(__dirname, '../..')
require(path.resolve(__dirname, '../helpers/vue-dom.cjs'))
const { mount, flushPromises } = require('@vue/test-utils'), { nextTick } = require('vue'), Antd = require('ant-design-vue')
const user = require(path.join(web, 'src/utils/currentUser.js'))
const config = { enabled: true, baseUrl: 'https://fixture.invalid/v1', apiKey: 'SYNTHETIC', model: 'MODEL-ZERO', manualModels: ['MODEL-ZERO'], prompt: 'SYNTHETIC_PROMPT', remark: '', temperature: 0, topP: 0, maxAISearchModelCalls: 4, maxAISearches: 3, maxAISearchRetries: 3, searchPricePerCall: 0, maxAIWebReads: 5, webReadPricePerCall: 0, enableAIStagedTokenBilling: true, smoothAIStagedTokenMultiplier: true, stagedTokenMultiplierPoints: [{ tokens: 0, multiplier: 2 }, { tokens: 1000, multiplier: 1 }] }
const ok = data => ({ status: 200, data }), apiPath = path.join(web, 'src/api/TikuComponentApi.js'), api = new Module(apiPath)
api.loaded = true
// Upstream parent mounts with one readonly OCR status GET; never clear/write/provider.
let ocrStatusReads = 0
function syntheticOCRStatus(feedback) {
  assert.deepEqual(feedback, { errorFeedback: 'local' }, 'exact readonly OCR feedback contract')
  ocrStatusReads += 1
  return Promise.resolve({ status: 200, data: { configured: false, entries: 0 } })
}
require('node:test').after(() => console.log('AI_OCR_STATUS_READS ' + JSON.stringify({ fixture: __filename, method: 'GET', count: ocrStatusReads, configured: false, entries: 0 })))
api.exports = { getAIOCRCacheStatus: syntheticOCRStatus, getAISearchConfig: () => Promise.resolve(ok(structuredClone(config))), getAIModelPrices: () => Promise.resolve(ok([])), getUAPISearchEngines: () => Promise.resolve(ok({})), getUAPIUsageStatus: () => Promise.resolve(ok({ endpoints: [] })) }
require.cache[apiPath] = api
const pagePath = path.join(web, 'src/pages/AISearchConfig/index.vue'), wrappers = []
async function settle() { await nextTick(); await flushPromises(); await nextTick(); await flushPromises(); await nextTick() }
async function start() { const ocrReadStart = ocrStatusReads; user.setStoredCurrentUser({ id: 37, username: 'fixture-admin', role: 'admin', balance: 1 }); const w = mount(require(pagePath), { attachTo: document.body, global: { plugins: [Antd] } }); wrappers.push(w); await settle(); assert.equal(ocrStatusReads, ocrReadStart + 1, 'one initial readonly OCR status GET per parent'); return w }
afterEach(async () => { for (const w of wrappers.splice(0)) w.unmount(); Antd.Modal.destroyAll(); Antd.message.destroy(); await settle(); document.body.replaceChildren(); user.setStoredCurrentUser(null) })
const tabLabels = ['连接与模型', '执行预算与压缩', '计费策略与工具单价', 'Prompt 设置', '模型价格表']
const expected = ['连接与模型', '执行预算与压缩', '图片 OCR 缓存', '工具调用单价', '单次模型调用计费策略', 'Prompt', '模型价格表']
test('five tabbed AI regions plus upstream OCR cache panel preserve exact headings and unique per-instance IDs', async () => {
  const a = await start(), b = await start()
  for (const w of [a, b]) {
    assert.deepEqual(w.findAll('h2').map(h => h.text()), expected, 'all reorganized AI panel headings must be explicit and ordered')
    const tabs = w.findAll('[data-console-tab]')
    assert.deepEqual(tabs.map(t => t.find('span').text()), tabLabels, 'five top-level ConsolePageTabs match approved structure')
    assert.equal(w.findAll('[role="tab"]').length, 5, 'five real Antd tabs rendered')
    for (const section of w.findAll('section[aria-labelledby]')) {
      const heading = section.find('h2')
      assert.ok(section.attributes('id'), 'each region has a unique section id')
      assert.ok(heading.exists() && section.attributes('aria-labelledby') === heading.attributes('id'), 'region names its real heading')
    }
  }
  const ids = [...a.element.querySelectorAll('[id]'), ...b.element.querySelectorAll('[id]')].map(x => x.id)
  assert.equal(new Set(ids).size, ids.length, 'two mounted page instances cannot share IDs')
})
test('upstream field order, fixed readonly sampling, and draft changes survive five-tab composition', async () => {
  const w = await start()
  const labels = w.findAll('.ai-config-form .ant-form-item-label').map(x => x.text())
  assert.deepEqual(labels, ['是否启用', '服务地址', 'API Key', '默认模型', '备用模型', '模型列表', '模型最大调用次数', '联网搜索最大次数', '每轮重试次数', '网页读取次数', '答题时辅助 OCR', '自动压缩上下文', '压缩执行顺序', '压缩触发比例', '压缩目标比例', '压缩最大尝试次数', '联网搜索单价（元/次）', '网页读取单价（元/次）', '图片 OCR 单价（元/次）', '启用阶段计费', '平滑变化倍率', 'Prompt 设置', '温度', 'Top P'])
  for (const label of ['温度', 'Top P']) {
    const item = w.findAll('.ant-form-item').find(x => x.find('.ant-form-item-label').exists() && x.find('.ant-form-item-label').text() === label)
    const input = item.find('input'); assert.equal(input.element.value, '0'); assert.equal(input.element.readOnly, true); assert.equal(input.element.disabled, true)
  }
  assert.equal(w.vm.hasUnsavedChanges, false)
  await w.find('textarea[placeholder="留空时将自动使用系统内置 Prompt"]').setValue('SYNTHETIC_UNSAVED')
  assert.equal(w.vm.hasUnsavedChanges, true)
  assert.ok(w.findAll('.ant-alert-message').some(x => x.text().includes('未保存')))
  console.log('SECTION_PRESERVATION ' + JSON.stringify({ labels, temperature: w.vm.formState.temperature, topP: w.vm.formState.topP, dirty: w.vm.hasUnsavedChanges }))
})
