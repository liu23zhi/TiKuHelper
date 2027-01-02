const { test, afterEach, after } = require('node:test')
const assert = require('node:assert/strict')
require('../helpers/vue-dom.cjs')
globalThis.getComputedStyle = window.getComputedStyle
const { mount, flushPromises } = require('@vue/test-utils')
const { nextTick } = require('vue')
const { createRouter, createMemoryHistory } = require('vue-router')
const Antd = require('ant-design-vue')
const axios = require('axios')
const currentUser = require('../../src/utils/currentUser.js')

const originalAdapter = axios.defaults.adapter
let records, calls, holdSave, failSave, thresholdValue, configValue, holdThreshold, intercept
const wrappers = [], routers = []
const builtin = () => ({ ruleId: 'debt_user', name: '用户欠费', type: 'debt_user', source: 'builtin', threshold: 10, unit: '元', enabled: true, severity: 'medium', description: '内置默认', throttleSeconds: 60, updatedAt: '2026-11-20T08:00:00Z', updatedBy: 1 })
const custom = () => ({ ...builtin(), ruleId: 'custom_demo', name: '自定义欠费', source: 'custom', threshold: 25, description: '自定义说明', updatedBy: 7 })
const response = (config, data, status = 200) => ({ config, data, status, headers: {}, request: {} })
axios.defaults.adapter = async config => {
  const body = typeof config.data === 'string' ? JSON.parse(config.data) : config.data
  calls.push({ method: config.method, url: config.url, body })
  const override = intercept?.(config, body)
  if (override) return override
  if (config.url === '/api/risk/alerts') return response(config, { data: [], total: 0, page: 1, pageSize: 20 })
  if (config.url === '/api/risk/webhook') return response(config, { data: { enabled: false, configured: false, webhookUrl: '', preview: '', mentionedList: [] } })
  const threshold = () => ({ key: 'risk_rule_debt_user_threshold', ruleId: 'debt_user', label: '用户欠费阈值', value: thresholdValue, defaultValue: 10, unit: '元', configured: true })
  const setting = () => ({ key: 'risk_proxy_asn_list', ruleId: 'proxy_ip', label: 'ASN 名单', value: configValue, kind: 'asn_list', configured: true })
  if (config.url === '/api/risk/thresholds') return response(config, { items: [threshold()] })
  if (config.url === '/api/risk/config') return response(config, { items: [setting()] })
  if (config.url.startsWith('/api/risk/thresholds/')) {
    if (holdThreshold) await holdThreshold
    thresholdValue = config.method === 'delete' ? 10 : body.value
    records.find(item => item.ruleId === 'debt_user').threshold = thresholdValue
    return response(config, { message: '已保存', item: threshold() })
  }
  if (config.url.startsWith('/api/risk/config/')) {
    configValue = config.method === 'delete' ? '' : body.value
    return response(config, { message: '已保存', item: setting() })
  }
  if (config.url === '/api/risk/rule-types') return response(config, { data: [{ type: 'debt_user', name: '用户欠费', defaultThreshold: 10, defaultSeverity: 'high', defaultThrottleSeconds: 3600, hasThreshold: true, thresholdUnit: '元', description: '达到欠费阈值时告警' }, { type: 'login_bruteforce', name: '密码爆破', defaultThreshold: 10, defaultSeverity: 'medium', defaultThrottleSeconds: 600, hasThreshold: true, thresholdUnit: '次', supportsResponsePolicy: true }] })
  if (config.url === '/api/risk/rules' && config.method === 'get') {
    // Real endpoint deliberately retains the old compact shape alongside editable records.
    return response(config, { items: records.map(({ ruleId, enabled, threshold }) => ({ ruleId, enabled, threshold })), data: records.map(item => ({ ...item })) })
  }
  if (config.url === '/api/risk/rules' && config.method === 'post') {
    if (holdSave) await holdSave
    if (failSave) return response(config, { message: failSave }, 400)
    const saved = { ...custom(), ...body, ruleId: 'custom_generated' }
    records.push(saved)
    return response(config, { data: saved }, 201)
  }
  if (config.url.endsWith('/enabled')) {
    const id = config.url.split('/').at(-2)
    const saved = records.find(item => item.ruleId === id)
    saved.enabled = body.enabled
    return response(config, { message: '已保存', item: { ...saved } })
  }
  if (config.url.startsWith('/api/risk/rules/')) {
    const id = config.url.split('/').at(-1)
    if (config.method === 'delete') {
      records = records.filter(item => item.ruleId !== id)
      return response(config, { message: '已删除' })
    }
    const saved = records.find(item => item.ruleId === id)
    Object.assign(saved, body)
    if (id === 'debt_user') thresholdValue = saved.threshold
    return response(config, { data: { ...saved } })
  }
  throw new Error(`Unexpected request ${config.method} ${config.url}`)
}
const RiskAdmin = require('../../src/pages/RiskAdmin/index.vue')

async function settle() { await nextTick(); await flushPromises(); await nextTick(); await flushPromises() }
async function openPage(otherRules = true, ruleRecords = [builtin(), custom()], override = null) {
  intercept = override
  records = ruleRecords; calls = []; holdSave = holdThreshold = null; failSave = ''; thresholdValue = 10; configValue = 'AS15169'
  currentUser.setStoredCurrentUser({ id: 7, role: 'admin', username: 'synthetic-admin' })
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/', component: RiskAdmin }] })
  routers.push(router)
  await router.push('/'); await router.isReady()
  const wrapper = mount(RiskAdmin, { attachTo: document.body, global: { plugins: [router, Antd] } })
  wrappers.push(wrapper)
  await settle()
  if (otherRules) { await wrapper.get('[data-risk-nav="other"]').trigger('click'); await settle() }
  return wrapper
}
function button(wrapper, text) {
  const found = wrapper.findAll('button').find(item => item.text().replace(/\s/g, '') === text)
  assert.ok(found, text)
  return found
}
afterEach(async () => {
  for (const wrapper of wrappers.splice(0)) wrapper.unmount()
  for (const router of routers.splice(0)) router.options.history.destroy()
  currentUser.clearStoredCurrentUser(); Antd.message.destroy(); Antd.Modal.destroyAll()
  await settle(); document.body.replaceChildren()
})
after(() => { axios.defaults.adapter = originalAdapter })

test('告警级别参与服务端查询，筛选或翻页失败时保留旧行、统计和实际筛选范围', async () => {
  let fail = false
  const queries = []
  const wrapper = await openPage(false, [], config => {
    if (config.url !== '/api/risk/alerts') return
    const { page, pageSize, severity } = config.params
    queries.push(config.params)
    if (fail) return response(config, { message: 'fixture' }, 400)
    const data = [{ id: page, severity: severity || 'low', ruleId: 'debt_user', subjectKey: '记录-' + page }]
    return response(config, { data, total: 41, page, pageSize })
  })
  await wrapper.get('[data-risk-nav="alerts"]').trigger('click'); await settle()
  assert.ok(wrapper.find('label[for$="-severity"]').exists())
  const level = wrapper.findAllComponents(Antd.Select).find(select => select.classes().includes('filter-level'))
  level.vm.$emit('update:value', 'high'); await settle()
  assert.equal(wrapper.vm.alertFilters.severity, 'high')
  await wrapper.get('form.filter-form').trigger('submit'); await settle()
  assert.deepEqual(queries.at(-1), { severity: 'high', page: 1, pageSize: 20 })
  assert.match(wrapper.get('.risk-summary').text(), /本页高级别\s*1/)
  await wrapper.vm.onTableChange({ current: 2, pageSize: 20 }); await settle()
  assert.deepEqual(queries.at(-1), { severity: 'high', page: 2, pageSize: 20 })
  const previousScope = wrapper.vm.alertScopeDescription
  assert.match(previousScope, /级别：高/)
  fail = true
  wrapper.vm.setFilter('severity', 'low')
  await wrapper.vm.reloadAlerts()
  assert.deepEqual(queries.at(-1), { severity: 'low', page: 1, pageSize: 20 })
  await wrapper.vm.onTableChange({ current: 1, pageSize: 50 }); await settle()
  assert.deepEqual(queries.at(-1), { severity: 'high', page: 1, pageSize: 50 })
  assert.equal(wrapper.vm.alertFilters.severity, 'low', 'draft remains editable')
  assert.equal(wrapper.vm.alertScopeDescription, previousScope)
  assert.equal(wrapper.vm.alertPagination.current, 2)
  assert.equal(wrapper.vm.alertPagination.pageSize, 20)
  assert.equal(wrapper.vm.alertPagination.total, 41)
  assert.match(wrapper.text(), /记录-2/)
  assert.match(wrapper.vm.alertError, /上次读取/)
  fail = false
  await button(wrapper, '刷新告警').trigger('click'); await settle()
  assert.deepEqual(queries.at(-1), { severity: 'high', page: 2, pageSize: 20 })
  await wrapper.vm.resetFilters(); await settle()
  assert.deepEqual(queries.at(-1), { page: 1, pageSize: 20 })
  assert.equal(wrapper.vm.alertError, '')
})

test('旧详情请求及告警编号不匹配的响应不能覆盖当前证据或加载错误处置目标', async () => {
  let release
  const delayed = new Promise(resolve => { release = resolve })
  const wrapper = await openPage(false, [], config => {
    const id = Number(config.url.match(/^\/api\/risk\/alerts\/(\d+)$/)?.[1])
    if (config.url.endsWith('/response')) return response(config, { data: { eligible: false, history: [] } })
    if (id === 1) return delayed.then(() => response(config, { data: { id, subjectKey: '旧证据' } }))
    if (id) return response(config, { data: { id: id === 3 ? 4 : id, subjectKey: '证据-' + id } })
  })
  const pending = wrapper.vm.openDetail({ id: 1 }); await settle()
  wrapper.vm.closeDetail()
  await wrapper.vm.openDetail({ id: 2 }); await settle()
  release(); await pending; await settle()
  assert.equal(wrapper.vm.detail.id, 2)
  assert.match(document.body.textContent, /证据-2/)
  assert.doesNotMatch(document.body.textContent, /旧证据/)
  await wrapper.vm.openDetail({ id: 3 }); await settle()
  assert.equal(wrapper.vm.detail, null)
  assert.ok(wrapper.vm.detailError)
  assert.deepEqual(calls.filter(call => call.url.endsWith('/response')).map(call => call.url), ['/api/risk/alerts/2/response'])
})

test('通知配置清除入口可用，写入前可取消，不回显凭据且测试只针对已保存地址', async () => {
  const wrapper = await openPage(false, [], (config, body) => {
    if (config.url !== '/api/risk/webhook') return
    const configured = !body?.clearWebhook
    return response(config, { data: { enabled: true, configured, webhookUrl: 'hidden-fixture-key',
      preview: configured ? 'https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=已配置' : '', mentionedList: ['ops'] } })
  })
  await wrapper.get('[data-risk-nav="global"]').trigger('click'); await settle()
  assert.equal(wrapper.get('input[type="url"]').element.value, '')
  assert.doesNotMatch(wrapper.html(), /hidden-fixture-key/)
  await button(wrapper, '清除风控地址').trigger('click')
  assert.equal(calls.filter(call => call.method !== 'get').length, 0)
  await button(wrapper, '发送测试消息').trigger('click'); await settle()
  assert.equal(calls.filter(call => call.method !== 'get').length, 0)
  await button(wrapper, '保留风控地址').trigger('click')
  assert.equal(wrapper.vm.config.clearWebhook, false)
  assert.equal(button(wrapper, '发送测试消息').attributes('disabled'), undefined)
  await button(wrapper, '清除风控地址').trigger('click')
  await wrapper.get('form.risk-config-form').trigger('submit'); await settle()
  const writes = calls.filter(call => call.method === 'put')
  assert.deepEqual(writes, [{ method: 'put', url: '/api/risk/webhook',
    body: { enabled: true, clearWebhook: true, mentionedList: ['ops'] } }])
  assert.doesNotMatch(wrapper.text(), /清除风控地址/)
  assert.match(wrapper.get('[data-risk-preview]').text(), /未配置/)
})

test('切换管理员后不继承告警筛选、旧管理员的详情或通知配置', async () => {
  let release, first = true
  const delayed = new Promise(resolve => { release = resolve })
  const wrapper = await openPage(false, [], config => {
    if (config.url === '/api/risk/alerts/9') return delayed.then(() => response(config, { data: { id: 9 } }))
    if (config.url !== '/api/risk/webhook') return
    if (first) {
      first = false
      return delayed.then(() => response(config, { data: { enabled: true, configured: true, mentionedList: ['old'] } }))
    }
    return response(config, { data: { enabled: false, configured: false, mentionedList: ['current'] } })
  })
  wrapper.vm.setFilter('userId', '38')
  await wrapper.vm.reloadAlerts()
  const pending = wrapper.vm.openDetail({ id: 9 }); await settle()
  currentUser.setStoredCurrentUser({ id: 88, role: 'admin', username: 'next-admin' }); await settle()
  release(); await pending; await settle()
  assert.equal(wrapper.vm.detail, null)
  assert.equal(wrapper.vm.loadingDetail, false)
  assert.equal(wrapper.vm.detailVisible, false)
  assert.equal(wrapper.vm.alertFilters.userId, '')
  assert.equal(wrapper.vm.appliedFilters.userId || '', '')
  assert.equal(wrapper.vm.config.mentionedList, 'current')
  assert.equal(wrapper.vm.settings.configured, false)
  const count = calls.length
  currentUser.setStoredCurrentUser({ id: 88, role: 'admin', username: 'next-admin', status: 'banned' }); await settle()
  assert.equal(wrapper.vm.canManage(), false)
  assert.equal(wrapper.vm.config.mentionedList, '')
  assert.equal(calls.length, count, 'blocked accounts do not refresh risk data')
})

test('首次读取失败与未配置可区分，重新读取后才允许使用服务端配置', async () => {
  let first = true
  const wrapper = await openPage(false, [], config => {
    if (config.url === '/api/risk/alerts') return response(config, { data: [], total: null })
    if (config.url !== '/api/risk/webhook') return
    if (first) {
      first = false
      return response(config, { message: '读取风控配置失败' }, 400)
    }
    return response(config, { data: { enabled: false, configured: true, mentionedList: ['current'] } })
  })
  await wrapper.get('[data-risk-nav="alerts"]').trigger('click'); await settle()
  assert.match(wrapper.get('.risk-summary').text(), /读取失败/)
  assert.doesNotMatch(wrapper.vm.alertError, /上次读取/)
  assert.equal(wrapper.vm.hasLoadedAlerts, false)
  await wrapper.get('[data-risk-nav="global"]').trigger('click'); await settle()
  assert.equal(button(wrapper, '保存风控通知设置').attributes('disabled'), '')
  await button(wrapper, '重新读取通知配置').trigger('click'); await settle()
  assert.equal(wrapper.vm.config.mentionedList, 'current')
  assert.equal(wrapper.vm.configError, '')
  assert.equal(button(wrapper, '保存风控通知设置').attributes('disabled'), undefined)
  assert.equal(button(wrapper, '发送测试消息').attributes('disabled'), '')
})

test('new and existing rule editors expose one associated control for each field', async () => {
  const wrapper = await openPage()
  for (const open of [() => wrapper.vm.openCreateRule(), () => wrapper.vm.openEditRule(wrapper.vm.rules[1])]) {
    await open(); await settle()
    const editor = document.querySelector('.risk-rule-editor')
    const labels = [...editor.querySelectorAll('label')]
    assert.equal(labels.filter(label => label.textContent.trim() === '节流秒数').length, 1, 'one throttle field')
    for (const title of ['规则类型', '规则名称', '说明', '告警级别', '阈值（元）', '节流秒数']) {
      const label = labels.find(item => item.textContent.trim() === title)
      assert.ok(label, title)
      assert.ok(label.htmlFor, `${title} label links to a control`)
      const control = document.getElementById(label.htmlFor)
      assert.ok(control && editor.contains(control), `${title} target belongs to this editor`)
    }
    wrapper.vm.closeRuleEditor(); await settle()
  }
})

test('renders editable records rather than legacy compact states and preserves the chosen detector', async () => {
  const wrapper = await openPage()
  assert.equal(wrapper.findAll('.risk-rule-row').length, 2, JSON.stringify({ calls, error: wrapper.vm.rulesError, canManage: wrapper.vm.canManage() }))
  const row = wrapper.findAll('.risk-rule-row')[1]
  assert.match(row.text(), /自定义欠费/)
  assert.match(row.text(), /自定义/)
  assert.equal(row.find('.risk-rule-id').text(), 'custom_demo')
  assert.equal(row.find('.risk-rule-type').text(), '类型：用户欠费')
  assert.match(row.text(), /25 元/)
  await button(row, '编辑').trigger('click'); await settle()
  const editor = document.querySelector('.risk-rule-editor')
  assert.ok(editor.textContent.includes('规则信息'))
  assert.ok(editor.textContent.includes('触发条件'))
  assert.ok(editor.textContent.includes('通知行为'))
  assert.ok(editor.textContent.includes('达到欠费阈值时告警'))
  assert.ok(editor.textContent.includes('默认值：10 元'))
  assert.ok(editor.textContent.includes('0 表示同一告警主体只记录一次'))
  assert.equal(wrapper.vm.ruleDraft.type, 'debt_user')
  assert.equal(wrapper.vm.ruleDraft.throttleSeconds, 60)
  wrapper.vm.ruleDraft.name = '更新后的规则'
  wrapper.vm.ruleDraft.threshold = 30
  await wrapper.vm.saveRule(); await settle()
  assert.equal(wrapper.vm.ruleEditorOpen, false)
  assert.match(wrapper.findAll('.risk-rule-row')[1].text(), /更新后的规则/)
  assert.ok(calls.some(item => item.method === 'put' && item.url === '/api/risk/rules/custom_demo' && item.body.threshold === 30))
})

test('creates a server-ID rule, toggles it, and deletes only after confirmation', async () => {
  const wrapper = await openPage()
  await button(wrapper, '新增规则').trigger('click'); await settle()
  const editor = document.querySelector('.risk-rule-editor')
  assert.ok(editor.textContent.includes('规则信息'))
  assert.ok(editor.textContent.includes('触发条件'))
  assert.ok(editor.textContent.includes('通知行为'))
  assert.ok(editor.textContent.includes('用户欠费'))
  assert.ok(editor.textContent.includes('默认值：10 元'))
  assert.ok(editor.textContent.includes('0 表示同一告警主体只记录一次'))
  wrapper.vm.ruleDraft.name = '新增规则示例'
  wrapper.vm.ruleDraft.threshold = 45
  await wrapper.vm.saveRule(); await settle()
  const create = calls.find(item => item.method === 'post')
  assert.equal(create.body.type, 'debt_user')
  assert.equal(create.body.ruleId, undefined)
  assert.equal(create.body.enabled, false)
  assert.deepEqual(create.body.config, {})
  let row = wrapper.findAll('.risk-rule-row').find(item => item.text().includes('custom_generated'))
  assert.ok(row)
  assert.match(row.text(), /已停用/)
  await row.find('button[role="switch"]').trigger('click'); await settle()
  row = wrapper.findAll('.risk-rule-row').find(item => item.text().includes('custom_generated'))
  assert.equal(row.find('button[role="switch"]').attributes('aria-checked'), 'true')
  await button(row, '删除').trigger('click'); await settle()
  await new Promise(resolve => setTimeout(resolve, 60)); await settle()
  assert.equal(calls.some(item => item.method === 'delete'), false, 'opening confirmation cannot delete')
  const confirm = [...document.querySelectorAll('.ant-popconfirm button')].find(item => item.textContent.replace(/\s/g, '') === '删除')
  assert.ok(confirm, 'delete confirmation')
  confirm.click(); await settle()
  assert.ok(calls.some(item => item.method === 'delete' && item.url.endsWith('/custom_generated')))
  assert.equal(wrapper.findAll('.risk-rule-row').length, 2)
})

test('validation failure keeps the rule draft and modal open', async () => {
  const wrapper = await openPage()
  await wrapper.vm.openCreateRule(); await settle()
  wrapper.vm.ruleDraft.name = '保留草稿'
  failSave = '阈值必须大于 0'
  await wrapper.vm.saveRule(); await settle()
  assert.equal(wrapper.vm.ruleEditorOpen, true)
  assert.equal(wrapper.vm.ruleDraft.name, '保留草稿')
  assert.match(wrapper.vm.rulesError, /阈值必须大于 0/)
  assert.match(document.querySelector('.risk-rule-editor').textContent, /阈值必须大于 0/)
})

test('a pending save cannot close or overwrite the next administrator rule editor', async () => {
  const wrapper = await openPage()
  await wrapper.vm.openCreateRule(); await settle()
  wrapper.vm.ruleDraft.name = '旧账号草稿'
  let release
  holdSave = new Promise(resolve => { release = resolve })
  const saving = wrapper.vm.saveRule(); await settle()
  currentUser.setStoredCurrentUser({ id: 8, role: 'admin', username: 'next-admin' }); await settle()
  await wrapper.get('[data-risk-nav="other"]').trigger('click'); await settle()
  assert.equal(wrapper.vm.ruleEditorOpen, false, 'switching administrator clears old draft')
  assert.equal(wrapper.vm.ruleWriting, false)
  await wrapper.vm.openCreateRule(); await settle()
  wrapper.vm.ruleDraft.name = '新账号草稿'
  release(); await saving; await settle()
  assert.equal(wrapper.vm.ruleEditorOpen, true, 'old completion cannot close new editor')
  assert.equal(wrapper.vm.ruleDraft.name, '新账号草稿')
  assert.equal(wrapper.vm.rulesSuccess, '')
})

test('legacy threshold and text settings load real envelopes and keep the rule editor synchronized', async () => {
  const wrapper = await openPage()
  assert.equal(wrapper.vm.thresholds.length, 1)
  assert.equal(wrapper.vm.configItems.length, 1)
  assert.equal(wrapper.vm.configItemDraft.risk_proxy_asn_list, 'AS15169')
  wrapper.vm.thresholdDraft.risk_rule_debt_user_threshold = 55
  await wrapper.vm.saveThreshold(wrapper.vm.thresholds[0]); await settle()
  assert.equal(wrapper.vm.rules.find(item => item.ruleId === 'debt_user').threshold, 55)
  wrapper.vm.openEditRule(wrapper.vm.rules.find(item => item.ruleId === 'debt_user'))
  wrapper.vm.ruleDraft.threshold = 65
  await wrapper.vm.saveRule(); await settle()
  assert.equal(wrapper.vm.thresholdDraft.risk_rule_debt_user_threshold, 65)
  await wrapper.vm.resetThreshold(wrapper.vm.thresholds[0]); await settle()
  assert.equal(wrapper.vm.rules.find(item => item.ruleId === 'debt_user').threshold, 10)
  wrapper.vm.configItemDraft.risk_proxy_asn_list = 'AS16509'
  await wrapper.vm.saveConfigItem(wrapper.vm.configItems[0]); await settle()
  assert.equal(wrapper.vm.configItems[0].value, 'AS16509')
})

test('retired threshold completion cannot update the next admin status or start follow-up reads', async () => {
  const wrapper = await openPage()
  assert.equal(wrapper.vm.thresholds.length, 1)
  let release
  holdThreshold = new Promise(resolve => { release = resolve })
  const saving = wrapper.vm.saveThreshold(wrapper.vm.thresholds[0]); await settle()
  currentUser.setStoredCurrentUser({ id: 8, role: 'admin', username: 'next-admin' }); await settle()
  await wrapper.get('[data-risk-nav="other"]').trigger('click'); await settle()
  assert.equal(wrapper.vm.thresholdWriting, false)
  const count = calls.length
  release(); await saving; await settle()
  assert.equal(calls.length, count)
  assert.equal(wrapper.vm.thresholdSuccess, '')
})

test('核心保护是默认入口；其他规则保留，新增时继承类型实际的级别与节流', async () => {
  const wrapper = await openPage(false)
  assert.equal(wrapper.get('[data-risk-nav="core"]').element.closest('[role="tab"]')?.getAttribute('aria-selected'), 'true')
  assert.ok(!calls.some(call => call.url.includes('/response-policies/')))
  assert.equal(wrapper.findAll('.risk-rule-row').length, 0, '财务规则不混入核心保护')
  await wrapper.get('[data-risk-nav="other"]').trigger('click')
  await button(wrapper, '新增规则').trigger('click'); await settle()
  assert.equal(wrapper.vm.ruleDraft.severity, 'high')
  assert.equal(wrapper.vm.ruleDraft.throttleSeconds, 3600)
})

test('单规则编辑默认仅告警；精确段及永封确认不继承，列表显示实效与配置', async () => {
  const record = { ...custom(), type: 'login_bruteforce', name: '合成密码爆破', responsePolicy: { mode: 'temporary', scope: 'ip', durationMinutes: 45 },
    effectiveResponsePolicy: { mode: 'notify' } }
  const wrapper = await openPage(false, [record])
  assert.match(wrapper.get('[data-rule-response]').text(), /生效处置：仅告警.*已配置：告警 \+ 临时封禁 · 单 IP · 45 分钟/)
  await wrapper.vm.openCreateRule(); await settle()
  assert.equal(wrapper.vm.ruleDraft.responseMode, 'notify')
  assert.ok(!document.querySelector('label[for$="editor-response-scope"]'))
  wrapper.vm.closeRuleEditor(); await settle()
  await wrapper.vm.openEditRule(wrapper.vm.rules[0]); await settle()
  assert.match(document.querySelector('[data-editor-effective-policy]').textContent, /当前生效：仅告警/)
  assert.match(document.querySelector('.risk-rule-editor').textContent, /仅用于发送通知时显示，不参与触发条件、处置动作或封禁范围判断/)
  assert.equal(wrapper.vm.ruleDraft.responseMinutes, 45)
  wrapper.vm.ruleDraft.responseScope = 'segment'; await settle()
  await wrapper.vm.saveRule()
  assert.ok(!calls.some(call => call.method === 'put'))
  assert.match(wrapper.vm.rulesError, /明确确认/)
  wrapper.vm.ruleDraft.responseConfirmed = true
  wrapper.vm.ruleDraft.responseMode = 'permanent'
  await wrapper.vm.saveRule()
  assert.ok(!calls.some(call => call.method === 'put'), 'changing riskier parameters cleared confirmation')
  assert.ok(!document.querySelector('label[for$="editor-response-duration"]'))
  wrapper.vm.ruleDraft.responseConfirmed = true
  await wrapper.vm.saveRule(); await settle()
  assert.deepEqual(calls.find(call => call.method === 'put').body.responsePolicy, { mode: 'permanent', scope: 'segment', confirmed: true })
})

test('黑名单总开关关闭导致降级时，列表行与编辑弹窗均明确提示；内置或未落表规则隐藏删除按钮并保留编辑按钮', async () => {
  const degradedBuiltin = {
    ...builtin(),
    ruleId: 'login_bruteforce',
    type: 'login_bruteforce',
    name: '密码爆破（内置未落表）',
    source: 'builtin',
    exists: false,
    enabled: true,
    blacklistEnabled: false,
    degradedReason: 'blacklist_disabled',
    responsePolicy: { mode: 'temporary', scope: 'ip', durationMinutes: 30 },
    effectiveResponsePolicy: { mode: 'notify' },
  }
  const normalCustom = {
    ...custom(),
    ruleId: 'custom_login',
    type: 'login_bruteforce',
    name: '自定义密码爆破',
    source: 'custom',
    exists: true,
    enabled: true,
    blacklistEnabled: true,
    degradedReason: '',
    responsePolicy: { mode: 'temporary', scope: 'ip', durationMinutes: 30 },
    effectiveResponsePolicy: { mode: 'temporary', scope: 'ip', durationMinutes: 30 },
  }
  const wrapper = await openPage(false, [degradedBuiltin, normalCustom])
  const rows = wrapper.findAll('.risk-rule-row')
  assert.equal(rows.length, 2)

  // 内置未落表行：展示降级标签与提示、保留「编辑」、隐藏「删除」。
  assert.match(rows[0].get('[data-rule-degraded-tag]').text(), /降级为仅告警/)
  assert.match(rows[0].get('[data-rule-degraded]').text(), /黑名单总开关已关闭，自动封禁\/拉黑处置当前降级为仅告警/)
  assert.ok(rows[0].findAll('button').some(b => b.text().replace(/\s/g, '') === '编辑'), 'builtin row keeps edit button')
  assert.equal(rows[0].findAll('button').some(b => b.text().replace(/\s/g, '') === '删除'), false, 'builtin/unpersisted row must hide delete button')

  // 防御调用 deleteRule(builtin) 也不发 DELETE。
  await wrapper.vm.deleteRule(wrapper.vm.rules[0])
  assert.equal(calls.some(call => call.method === 'delete'), false)

  // 自定义已落表行：非降级、保留「删除」。
  assert.equal(rows[1].find('[data-rule-degraded]').exists(), false)
  assert.ok(rows[1].findAll('button').some(b => b.text().replace(/\s/g, '') === '删除'), 'custom persisted row keeps delete button')

  // 打开内置未落表行编辑弹窗：展示降级警告，并支持直接 PUT 保存。
  await button(rows[0], '编辑').trigger('click'); await settle()
  const editorDegraded = document.querySelector('[data-editor-degraded]')
  assert.ok(editorDegraded, 'edit modal must display blacklist-disabled degradation alert')
  assert.match(editorDegraded.textContent, /黑名单总开关已关闭，自动封禁\/拉黑处置当前降级为仅告警/)
  wrapper.vm.ruleDraft.name = '已补插保存的内置规则'
  await wrapper.vm.saveRule(); await settle()
  assert.ok(calls.some(call => call.method === 'put' && call.url === '/api/risk/rules/login_bruteforce' && call.body.name === '已补插保存的内置规则'))
})
