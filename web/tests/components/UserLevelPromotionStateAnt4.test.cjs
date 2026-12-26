const { test, after, afterEach } = require('node:test')
const assert = require('node:assert/strict')
require('../helpers/vue-dom.cjs')
globalThis.getComputedStyle = window.getComputedStyle
const { mount, flushPromises } = require('@vue/test-utils')
const { nextTick } = require('vue')
const { createMemoryHistory, createRouter } = require('vue-router')
const Antd = require('ant-design-vue')
const user = require('../../src/utils/currentUser.js')
// 保留 API 和 request.js 的真实行为，特别是非 2xx 仍会正常返回响应。
const axios = require('axios')
const original = axios.defaults.adapter
const admin = { id: 91001, role: 'admin', username: 'fixture-admin', status: 'enabled' }
const level = { id: 1, name: '基础会员', rank: 1, enabled: true, minRechargeTotal: 0, minConsumptionTotal: 0, deviceLimit: 0 }
const tier = { id: 2, threshold: 10, rate: 0.1, enabled: true, sortOrder: 1 }
const levelsPath = '/api/admin/user-levels'
const tiersPath = '/api/admin/recharge-promotion-tiers'
const response = (data, status = 200) => ({ status, data })
const tierData = (source, rows = source === 'table' ? [tier] : []) => ({ source, rows, effective: rows.filter(row => row.enabled) })
const requests = []
let source, respond
axios.defaults.adapter = async config => {
  const request = { url: config.url, method: config.method, body: config.data && JSON.parse(config.data) }
  requests.push(request)
  let reply = await respond?.(request)
  if (!reply && config.method === 'get' && config.url === levelsPath) reply = response({ data: source === 'table' ? [level] : [] })
  if (!reply && config.method === 'get' && config.url === tiersPath) reply = response(tierData(source))
  if (!reply && config.method === 'put' && config.url === tiersPath) reply = response(tierData(request.body.rows.length ? 'table' : 'empty', request.body.rows))
  if (!reply) throw new Error('意外接口 ' + config.url)
  return { ...reply, config, headers: {}, request: { memoryOnly: true } }
}
after(() => { axios.defaults.adapter = original })
const Page = require('../../src/pages/UserLevel/index.vue')
const mounted = []
const button = (w, text) => w.findAll('button').find(node => node.text().replace(/\s+/g, '') === text)
async function open(nextSource) {
  source = nextSource
  user.setStoredCurrentUser(admin)
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/user-levels', component: Page }] })
  await router.push('/user-levels')
  await router.isReady()
  const wrapper = mount(Page, { attachTo: document.body, global: { plugins: [Antd, router] } })
  mounted.push({ wrapper, router })
  await flushPromises()
  await nextTick()
  return wrapper
}
afterEach(() => {
  for (const { wrapper, router } of mounted.splice(0)) {
    wrapper.unmount()
    router.options.history.destroy()
  }
  user.clearStoredCurrentUser()
  requests.length = 0
  respond = null
  document.body.replaceChildren()
})
test('empty promotion source stays empty and explains that no gift will be issued', async () => {
  const wrapper = await open('empty')
  assert.equal(wrapper.vm.tierSource, 'empty')
  const hints = wrapper.findAll('.ant-empty-description').map(node => node.text())
  assert.equal(hints.length, 2, 'one specific empty state per table')
  assert.match(hints[0], /还没有等级。新增一个「基础会员」/)
  assert.equal(hints[1], '没有配置任何档位，保存后不会发放充值赠送。')
  assert.match(wrapper.text(), /当前没有可用充值赠送档位，充值不会发放赠金/)
  assert.doesNotMatch(wrapper.text(), /正在使用系统默认六档|回退到系统默认六档/)
  await wrapper.vm.saveTiers()
  await nextTick()
  assert.deepEqual(requests.filter(r => r.method === 'put').map(r => r.body), [{ rows: [] }])
  assert.equal(wrapper.vm.tierSource, 'empty')
  assert.match(wrapper.text(), /档位表已清空，充值赠送已停止/)
})
test('unavailable promotion configuration never claims default gifts are active', async () => {
  const wrapper = await open('unavailable')
  assert.equal(wrapper.vm.tierSource, 'unavailable')
  assert.match(wrapper.text(), /配置当前不可用，系统不会发放赠金/)
  assert.doesNotMatch(wrapper.text(), /正在使用系统默认六档|暂使用系统默认六档/)
  await wrapper.vm.saveTiers()
  assert.equal(requests.some(r => r.method === 'put'), false)
})

test('未改动的六位等级门槛与赠送比例可原精度显示、试算和保存', async () => {
  const preciseLevel = { ...level, minRechargeTotal: 19.123456, minConsumptionTotal: 0.000062 }
  const preciseTier = { ...tier, rate: 0.123456 }
  respond = r => {
    if (r.url === levelsPath) return response({ data: [preciseLevel] })
    if (r.url === levelsPath + '/1') return response({ data: preciseLevel })
    if (r.url === tiersPath && r.method === 'get') return response(tierData('table', [preciseTier]))
    if (r.url === tiersPath + '/preview') return response({ matched: true, threshold: 10, rate: 0.123456, gift: 1.23456 })
  }
  const w = await open('table')
  const vm = w.vm
  assert.match(w.text(), /19\.123456/)
  assert.match(w.text(), /0\.000062/)
  assert.match(w.text(), /12\.3456%/)
  await button(w, '编辑').trigger('click')
  await flushPromises()
  assert.equal(document.getElementById(vm.fieldId('level-consumption')).value, '0.000062')
  document.querySelector('.ant-modal-footer .ant-btn-primary').click()
  await flushPromises()
  const edit = requests.find(r => r.method === 'put' && r.url === levelsPath + '/1')
  assert.equal(edit.body.minRechargeTotal, 19.123456)
  assert.equal(edit.body.minConsumptionTotal, 0.000062)
  vm.previewAmount = 10
  await nextTick()
  button(w, '按当前未保存的档位试算').element.click()
  await flushPromises()
  assert.match(w.get('.preview-result').text(), /12\.3456%.*1\.23456/)
  assert.equal(requests.at(-1).body.rows[0].rate, 0.123456)
  await button(w, '保存档位').trigger('click')
  await flushPromises()
  assert.equal(requests.at(-1).body.rows[0].rate, 0.123456)
  assert.equal(requests.at(-1).method, 'put')
  assert.equal(requests.at(-1).url, tiersPath)
  assert.equal(vm.tierRows[0].ratePercent, 12.3456)
})

test('读取失败或返回结构异常不会变成可保存的空表，成功刷新后才可编辑', async () => {
  respond = r => r.url === tiersPath ? response({ message: '读取失败' }, 400) : null
  const w = await open('table')
  const save = () => button(w, '保存档位')
  assert.ok(w.vm.actionWarning)
  assert.equal(save().element.disabled, true)
  assert.doesNotMatch(w.text(), /没有配置任何档位|当前没有可用充值赠送档位/)
  await w.vm.saveTiers()
  assert.equal(requests.some(r => r.method === 'put'), false)
  respond = null
  await w.vm.load()
  assert.equal(save().element.disabled, false)
  assert.equal(w.vm.tierRows.length, 1)
  respond = r => r.url === levelsPath ? response({ message: 'malformed' }) : null
  await w.vm.load()
  assert.ok(w.vm.actionWarning)
  assert.equal(w.vm.tierRows.length, 1)
  assert.equal(w.vm.levels[0].name, level.name)
  assert.equal(w.vm.hasLoaded, true)
})

test('等级新增、编辑和删除失败时保留原记录和表单，不报成功', async () => {
  const w = await open('table')
  const vm = w.vm
  respond = r => {
    if (r.method === 'post') return response({ message: '等级排序号已被占用' }, 400)
    if (r.method === 'put') return response({ data: { ...level, id: 999 } })
    if (r.method === 'delete') return response({ message: '该等级不存在' }, 404)
  }
  vm.openCreate()
  vm.editor.name = '新等级'
  vm.editor.rank = 1
  await vm.submitEditor()
  assert.equal(vm.editor.open, true)
  assert.equal(vm.editor.name, '新等级')
  assert.equal(vm.editor.error, '等级排序号已被占用')
  assert.equal(vm.actionNotice, '')
  vm.closeEditor()
  vm.openEdit(vm.levels[0])
  vm.editor.description = '未保存的修改'
  await vm.submitEditor()
  assert.equal(vm.editor.open, true)
  assert.equal(vm.editor.description, '未保存的修改')
  assert.ok(vm.editor.error)
  vm.closeEditor()
  await vm.removeLevel(vm.levels[0])
  assert.equal(vm.actionWarning, '该等级不存在')
  assert.equal(vm.levels[0].name, level.name)
  assert.equal(vm.actionNotice, '')
  assert.deepEqual(requests.filter(r => r.method !== 'get').map(r => r.url), [levelsPath, levelsPath + '/1', levelsPath + '/1'])
  assert.equal(requests.filter(r => r.method === 'get').length, 2)
})

test('等级保存和删除后仅更新等级，不抹掉正在编辑的充值档位', async () => {
  const w = await open('table')
  const vm = w.vm
  let levels = [level]
  respond = r => {
    if (r.method === 'post') {
      const created = { ...r.body, id: 2 }
      levels = [level, created]
      return response({ data: created })
    }
    if (r.method === 'delete') {
      levels = [level]
      return response({ message: '已删除' })
    }
    if (r.url === levelsPath) return response({ data: levels })
  }
  vm.updateTierRow(vm.tierRows[0], 'threshold', 29)
  vm.openCreate()
  vm.editor.name = '新等级'
  await vm.submitEditor()
  assert.equal(vm.editor.open, false)
  assert.equal(vm.actionNotice, '等级已新增')
  assert.equal(vm.levels.length, 2)
  assert.equal(vm.tierRows[0].threshold, 29)
  await vm.removeLevel(vm.levels[1])
  assert.equal(vm.levels.length, 1)
  assert.match(vm.actionNotice, /已删除/)
  assert.equal(vm.tierRows[0].threshold, 29)
})

test('试算和保存拒绝业务错误或损坏的成功响应，修正后按真实提交内容保存', async () => {
  const w = await open('table')
  const vm = w.vm
  vm.addTierRow()
  vm.updateTierRow(vm.tierRows[1], 'threshold', 10)
  vm.updateTierRow(vm.tierRows[1], 'ratePercent', 20)
  respond = () => response({ message: '同一门槛不能设置不同赠送比例' }, 400)
  await vm.runTierPreview()
  assert.equal(vm.previewResult, null)
  assert.match(vm.previewError, /同一门槛/)
  await vm.saveTiers()
  assert.match(vm.actionWarning, /同一门槛/)
  assert.equal(vm.actionNotice, '')
  for (const malformed of [{}, { source: 'table' }, { source: 'empty', rows: [] }, { source: 'table', rows: [null] }]) {
    respond = () => response(malformed)
    await vm.saveTiers()
    assert.ok(vm.actionWarning)
    assert.equal(vm.actionNotice, '')
    assert.deepEqual(vm.tierRows.map(r => r.ratePercent), [10, 20])
  }
  vm.updateTierRow(vm.tierRows[1], 'threshold', 20)
  respond = null
  await vm.saveTiers()
  assert.deepEqual(requests.at(-1).body.rows.map(r => [r.threshold, r.rate]), [[10, 0.1], [20, 0.2]])
  assert.equal(vm.actionWarning, '')
  assert.match(vm.actionNotice, /档位已保存/)
})

test('试算结果只对应当前金额和档位，修改期间返回的旧结果失效', async () => {
  const w = await open('table')
  const vm = w.vm
  const ok = response({ matched: true, threshold: 10, rate: 0.1, gift: 10 })
  respond = () => ok
  await vm.runTierPreview()
  assert.equal(vm.previewResult.gift, 10)
  vm.previewAmount = 50
  await nextTick()
  assert.equal(vm.previewResult, null)
  let finish
  respond = () => new Promise(resolve => { finish = resolve })
  const pending = vm.runTierPreview()
  await flushPromises()
  vm.updateTierRow(vm.tierRows[0], 'ratePercent', 25)
  finish(ok)
  await pending
  assert.equal(vm.previewResult, null)
  assert.equal(vm.previewLoading, false)
  respond = () => response({ matched: false })
  await vm.runTierPreview()
  assert.ok(vm.previewError)
})

test('切换管理员后过期的等级提交响应不会关闭新表单或回写旧通知', async () => {
  const w = await open('table')
  const vm = w.vm
  let finish
  respond = r => r.method === 'post' ? new Promise(resolve => { finish = resolve }) : null
  vm.openCreate()
  vm.editor.name = '账号甲'
  const pending = vm.submitEditor()
  await flushPromises()
  user.setStoredCurrentUser({ ...admin, id: 91002 })
  await flushPromises()
  assert.equal(vm.editor.open, false)
  assert.equal(vm.busy(), false)
  vm.openCreate()
  vm.editor.name = '账号乙'
  finish(response({ data: { ...level, id: 3, name: '账号甲' } }))
  await pending
  assert.equal(vm.editor.name, '账号乙')
  assert.equal(vm.editor.open, true)
  assert.equal(vm.actionNotice, '')
})

test('全部停用与清空档位区分显示，重新启用仍保留原档位', async () => {
  const w = await open('table')
  const vm = w.vm
  respond = r => response(tierData(r.body.rows[0].enabled ? 'table' : 'empty', r.body.rows))
  vm.updateTierRow(vm.tierRows[0], 'enabled', false)
  await vm.saveTiers()
  assert.equal(vm.tierSource, 'empty')
  assert.equal(vm.tierRows.length, 1)
  assert.doesNotMatch(vm.actionNotice, /已清空|此后按表发放/)
  vm.updateTierRow(vm.tierRows[0], 'enabled', true)
  await vm.saveTiers()
  assert.equal(vm.tierSource, 'table')
  assert.equal(vm.tierRows[0].enabled, true)
})

test('重评保留预览和确认两步，缺少审计编号时不报告已记录或前移游标', async () => {
  const { vm } = await open('table')
  const preview = { nextId: 32, hasMore: true, examined: 8, changed: 4, skipped: 2, digest: 'd'.repeat(64) }
  respond = () => response({ data: preview })
  await vm.runReevaluate(false)
  assert.equal(requests.at(-1).body.applyDigest, '')
  assert.match(vm.actionNotice, /预览未修改数据/)
  vm.rebuildReason = '复核'
  await vm.runReevaluate(true)
  assert.equal(requests.at(-1).body.applyDigest, preview.digest)
  assert.equal(vm.actionNotice, '')
  assert.ok(vm.actionWarning)
  await vm.runReevaluate(false)
  assert.equal(requests.at(-1).body.afterId, 0)
  respond = () => response({ data: { ...preview, auditId: 19 } })
  await vm.runReevaluate(true)
  assert.match(vm.actionNotice, /已记录重评 #19/)
  await vm.runReevaluate(false)
  assert.equal(requests.at(-1).body.afterId, 32)
})
