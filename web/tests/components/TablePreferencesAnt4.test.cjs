const { test, afterEach } = require('node:test')
const assert = require('node:assert/strict')
require('../helpers/vue-dom.cjs')
const sessionStorage = window.sessionStorage
const { effectScope, ref, reactive, watch, nextTick } = require('vue')
const { mount, flushPromises } = require('@vue/test-utils')
const { useTableColumnPreferences } = require('../../src/composables/useTableColumnPreferences.mjs')
const {
  buildTablePreferenceScope,
  useTablePaginationPreferences,
  useTableDensityPreference,
} = require('../../src/composables/useTablePreferences.mjs')
const { useScopedSessionPreferences } = require('../../src/composables/useScopedSessionPreferences.mjs')
const Component = require('../../src/components/TableColumnSettings.vue')

let scopes = [], wrappers = []
afterEach(async () => {
  wrappers.forEach(w => w.unmount()); wrappers = []
  scopes.forEach(s => s.stop()); scopes = []
  localStorage.clear(); sessionStorage.clear()
  await nextTick(); document.body.replaceChildren()
})
const setup = fn => { const s = effectScope(); scopes.push(s); return s.run(fn) }
const columns = () => [
  { key: 'id', title: '标识', width: 80 },
  { key: 'name', title: '名称', width: 120 },
  { key: 'detail', title: '详情', width: 240 },
  { title: '操作', width: 50 },
]

test('shared columns default all source order, keep required/unkeyed and never mutate source', () => {
  setup(() => {
    const input = ref(columns()), scope = ref('708:admin')
    const original = input.value.slice()
    const p = useTableColumnPreferences({ pageKey: 'probe', columns: input, scope, requiredKeys: ['id'] })
    assert.deepEqual(p.visibleColumns.value.map(c => c.title), ['标识', '名称', '详情', '操作'])
    p.setSelectedKeys(['detail', 'unknown'])
    assert.deepEqual(p.selectedKeys.value, ['id', 'detail'])
    assert.deepEqual(p.visibleColumns.value.map(c => c.title), ['标识', '详情', '操作'])
    assert.deepEqual(input.value, original)
    assert.equal(p.columnOptions.value[0].disabled, true)
  })
})

test('column persistence contains only validated keys, not row content or HTML', () => {
  setup(() => {
    const input = columns(); input[1].record = { token: 'SYNTHETIC_DO_NOT_STORE' }
    const p = useTableColumnPreferences({ pageKey: 'probe', columns: input, scope: '708:admin', requiredKeys: ['id'] })
    p.setSelectedKeys(['name', '__proto__', '<script>', 'secret'])
    const stored = localStorage.getItem(p.scopeKey.value)
    assert.deepEqual(JSON.parse(stored), { version: 2, selectedKeys: ['id', 'name'] })
    assert.doesNotMatch(stored, /SYNTHETIC|script|secret|record/)
    const again = useTableColumnPreferences({ pageKey: 'probe', columns: input, scope: '708:admin', requiredKeys: ['id'] })
    assert.deepEqual(again.selectedKeys.value, ['id', 'name'])
  })
})

test('column ordering persists across remounts, respects fixed-column buckets and preserves hidden column order', () => {
  setup(() => {
    const input = ref([
      { key: 'pinLeft', title: '左固定', fixed: 'left', width: 80 },
      { key: 'a', title: '列 A', width: 100 },
      { key: 'b', title: '列 B', width: 100 },
      { key: 'c', title: '列 C', width: 100 },
      { key: 'action', title: '操作', fixed: 'right', width: 120 },
    ])
    const scope = ref('id:708:role:admin')
    const p = useTableColumnPreferences({ pageKey: 'ordered', columns: input, scope, requiredKeys: ['pinLeft', 'action'] })
    // Attempt cross-bucket move: action dragged to front, pinLeft dragged to end -> must stay locked in fixed buckets.
    p.setOrderedKeys(['action', 'c', 'a', 'b', 'pinLeft'])
    assert.deepEqual(p.orderedKeys.value, ['pinLeft', 'c', 'a', 'b', 'action'])
    assert.equal(p.hasCustomOrder.value, true)
    assert.deepEqual(p.visibleColumns.value.map(c => c.key), ['pinLeft', 'c', 'a', 'b', 'action'])
    // Hide column a, then show again -> keeps custom order position (after c, before b).
    p.setSelectedKeys(['pinLeft', 'c', 'b', 'action'])
    assert.deepEqual(p.visibleColumns.value.map(c => c.key), ['pinLeft', 'c', 'b', 'action'])
    p.setSelectedKeys(['pinLeft', 'a', 'b', 'c', 'action'])
    assert.deepEqual(p.visibleColumns.value.map(c => c.key), ['pinLeft', 'c', 'a', 'b', 'action'])
    // Newly added column in future release appends to scrollable bucket before fixed right action.
    input.value = [...input.value.slice(0, 4), { key: 'd', title: '新列 D', width: 100 }, input.value[4]]
    assert.deepEqual(p.orderedKeys.value, ['pinLeft', 'c', 'a', 'b', 'd', 'action'])
    // Reset only order keeps selectedKeys intact.
    p.setSelectedKeys(['pinLeft', 'c', 'action'])
    p.resetColumnOrder()
    assert.equal(p.hasCustomOrder.value, false)
    assert.deepEqual(p.visibleColumns.value.map(c => c.key), ['pinLeft', 'c', 'action'])
  })
})

test('non-sensitive UI layout preferences isolate by id:role and survive logout/relogin without leaking across accounts', () => {
  setup(() => {
    const input = ref([...columns(), { key: 'username', title: '所属用户' }])
    const scope = ref('id:708:role:admin')
    const p = useTableColumnPreferences({ pageKey: 'probe', columns: input, scope, requiredKeys: ['id'] })
    const pagination = reactive({ current: 1, pageSize: 10 })
    const pg = useTablePaginationPreferences({ pageKey: 'probe', scope, pagination, defaultPageSize: 10 })
    const dn = useTableDensityPreference({ pageKey: 'probe', scope, defaultDensity: 'middle' })

    p.setSelectedKeys(['username'])
    p.setOrderedKeys(['username', 'detail', 'name', 'id'])
    pagination.pageSize = 50
    dn.setDensity('small')
    const adminKey = p.scopeKey.value

    // Switch to another role/account: strictly isolated and cannot see admin-only column.
    input.value = columns()
    scope.value = 'id:708:role:user'
    assert.equal(p.columnOptions.value.some(c => c.key === 'username'), false)
    assert.equal(pagination.pageSize, 10)
    assert.equal(dn.density.value, 'middle')

    // Logout: reactive view resets to defaults, but localStorage retains non-sensitive layout for same id:role.
    scope.value = ''
    assert.equal(pagination.pageSize, 10)
    assert.equal(dn.density.value, 'middle')
    assert.ok(localStorage.getItem(adminKey), 'non-sensitive UI layout stays persisted across logout')

    // Same user logs back in with same role -> restored immediately.
    input.value = [...columns(), { key: 'username', title: '所属用户' }]
    scope.value = 'id:708:role:admin'
    assert.deepEqual(p.selectedKeys.value, ['username', 'id'])
    assert.deepEqual(p.orderedKeys.value, ['username', 'detail', 'name', 'id'])
    assert.equal(pagination.pageSize, 50)
    assert.equal(dn.density.value, 'small')

    // Resetting columns must NOT wipe pageSize or density.
    p.resetColumns()
    assert.equal(pg.pageSize.value, 50)
    assert.equal(JSON.parse(localStorage.getItem(adminKey)).pageSize, 50)
    assert.equal(JSON.parse(localStorage.getItem(adminKey)).density, 'small')
  })
})

test('legacy v1 column preferences migrate cleanly and malformed/blocked storage falls back safely', () => {
  setup(() => {
    const input = ref(columns()), scope = '708:admin'
    const legacyKey = 'tikuhelper:columns:v1:probe:' + encodeURIComponent(scope)
    localStorage.setItem(legacyKey, JSON.stringify({ version: 1, selectedKeys: ['id', 'detail'] }))
    const p = useTableColumnPreferences({ pageKey: 'probe', columns: input, scope, requiredKeys: ['id'], priorityKeys: ['name'] })
    assert.deepEqual(p.selectedKeys.value, ['id', 'detail'])
    p.resetColumns()
    assert.equal(p.visibleColumns.value.length, 4)
    assert.equal(localStorage.getItem(legacyKey), null)

    const v2Key = p.scopeKey.value
    localStorage.setItem(v2Key, 'BROKEN_JSON')
    const broken = useTableColumnPreferences({ pageKey: 'probe', columns: input, scope, requiredKeys: ['id'], priorityKeys: ['name'] })
    assert.equal(broken.visibleColumns.value.length, 4)
    broken.showPriorityColumns()
    assert.deepEqual(broken.selectedKeys.value, ['id', 'name'])
    input.value = [...columns().map(c => c.key === 'name' ? { ...c, width: 300 } : c)]
    assert.equal(broken.visibleColumns.value[1].width, 300)

    const bad = useTableColumnPreferences({
      pageKey: 'blocked', columns: input, scope,
      storage: { getItem() { throw Error('blocked') }, setItem() { throw Error('quota') }, removeItem() { throw Error('blocked') } },
    })
    bad.setSelectedKeys([]); assert.equal(bad.visibleColumns.value.length, 2)
  })
})

test('buildTablePreferenceScope rejects legacy objects without numeric IDs and never uses username', () => {
  assert.equal(buildTablePreferenceScope({ username: 'PRIVATE_NAME', role: 'admin' }), '')
  assert.equal(buildTablePreferenceScope({ id: 0, role: 'admin' }), '')
  assert.equal(buildTablePreferenceScope({ id: 42, role: 'admin' }), 'id:42:role:admin')
  assert.equal(buildTablePreferenceScope({ id: '42', role: 'user' }, 'view:billing'), 'id:42:role:user:view:billing')
})

test('session restore is identity isolated and logout clears sensitive session facets', () => {
  setup(() => {
    const scope = ref('708:admin'), state = reactive({ role: undefined, status: undefined, pageSize: 10 })
    watch(scope, () => { state.role = undefined; state.status = undefined; state.pageSize = 10 }, { flush: 'sync' })
    const p = useScopedSessionPreferences({
      pageKey: 'users', scope,
      fields: {
        role: { get: () => state.role, set: v => { state.role = v }, validate: v => ['admin', 'user'].includes(v) },
        status: { get: () => state.status, set: v => { state.status = v }, validate: v => ['enabled', 'disabled'].includes(v) },
        pageSize: { get: () => state.pageSize, set: v => { state.pageSize = v }, validate: v => [10, 20, 50].includes(v) },
      },
    })
    state.role = 'user'; state.status = 'disabled'; state.pageSize = 50
    const adminKey = p.scopeKey.value
    scope.value = '709:admin'; assert.equal(state.role, undefined); assert.equal(state.pageSize, 10)
    scope.value = '708:admin'; assert.equal(state.role, 'user'); assert.equal(state.pageSize, 50)
    scope.value = ''; assert.equal(state.role, undefined); assert.equal(sessionStorage.getItem(adminKey), null)
  })
})

test('session whitelist rejects credential fields and malformed enum/page-size values', () => {
  setup(() => {
    const scope = '708:admin', key = 'tikuhelper:session:v1:users:' + encodeURIComponent(scope)
    sessionStorage.setItem(key, JSON.stringify({ version: 1, values: { role: 'root', pageSize: 999, keyword: 'SYNTHETIC_PRIVATE' } }))
    const state = reactive({ role: 'user', pageSize: 10, keyword: '' })
    useScopedSessionPreferences({
      pageKey: 'users', scope,
      fields: {
        role: { get: () => state.role, set: v => { state.role = v }, validate: v => ['admin', 'user'].includes(v) },
        pageSize: { get: () => state.pageSize, set: v => { state.pageSize = v }, validate: v => [10, 20].includes(v) },
        keyword: { get: () => state.keyword, set: v => { state.keyword = v }, validate: () => true },
      },
    })
    assert.equal(state.role, 'user'); assert.equal(state.pageSize, 10); assert.equal(state.keyword, '')
    state.keyword = 'SYNTHETIC_NEVER_PERSIST'; state.pageSize = 20
    assert.doesNotMatch(sessionStorage.getItem(key), /SYNTHETIC|keyword/)
  })
})

test('actual settings popover supports checkbox toggle, reorder step buttons, and retires stale context events', async () => {
  const onOrder = () => {}
  const w = mount(Component, {
    attachTo: document.body,
    props: {
      modelValue: ['id', 'name'],
      options: [
        { key: 'id', label: '标识', disabled: true, bucket: 'scrollable' },
        { key: 'name', label: '名称', disabled: false, bucket: 'scrollable' },
      ],
      contextKey: '708:admin',
      priorityKeys: ['id'],
      'onUpdate:order': onOrder,
    },
  })
  wrappers.push(w)
  await w.find('button[aria-label="列设置"]').trigger('click')
  await flushPromises(); await new Promise(r => setTimeout(r, 35)); await nextTick()
  const checkbox = document.querySelector('input[type="checkbox"][value="id"]')
  assert.ok(checkbox); assert.equal(checkbox.disabled, true)
  const moveLeft = document.querySelector('button[aria-label="名称左移一位"]')
  assert.ok(moveLeft)
  moveLeft.click()
  await nextTick()
  assert.deepEqual(w.emitted('update:order').at(-1), [['name', 'id']])
  w.vm.update(['id']); assert.deepEqual(w.emitted('update:modelValue').at(-1), [['id']])
  const count = w.emitted('update:modelValue').length
  await w.setProps({ contextKey: '709:user' })
  w.vm.update(['name']); assert.equal(w.emitted('update:modelValue').length, count)
  assert.equal(w.vm.open, false)
})

test('column settings popover adapts placement to viewport space and supports HTML5 drag-and-drop reorder', async () => {
  const prevInnerHeight = window.innerHeight
  Object.defineProperty(window, 'innerHeight', { configurable: true, writable: true, value: 900 })
  try {
    const w = mount(Component, {
      attachTo: document.body,
      props: {
        modelValue: ['id', 'user', 'amount'],
        options: [
          { key: 'id', label: '标识', disabled: false, bucket: 'scrollable' },
          { key: 'user', label: '用户', disabled: false, bucket: 'scrollable' },
          { key: 'amount', label: '金额', disabled: false, bucket: 'scrollable' },
        ],
        contextKey: '708:admin',
        'onUpdate:order': () => {},
      },
    })
    wrappers.push(w)
    const triggerBtn = w.find('button[aria-label="列设置"]').element
    // Near bottom of viewport -> should flip upward to topRight
    triggerBtn.getBoundingClientRect = () => ({ top: 720, bottom: 752, left: 1200, right: 1290, width: 90, height: 32 })
    w.vm.updatePopoverViewportPlacement()
    assert.equal(w.vm.popoverPlacement, 'topRight')
    assert.ok(w.vm.panelMaxHeight >= 200 && w.vm.panelMaxHeight <= 520)

    // Near top of viewport -> should open downward as bottomRight
    triggerBtn.getBoundingClientRect = () => ({ top: 120, bottom: 152, left: 1200, right: 1290, width: 90, height: 32 })
    w.vm.updatePopoverViewportPlacement()
    assert.equal(w.vm.popoverPlacement, 'bottomRight')
    assert.ok(w.vm.panelMaxHeight >= 200 && w.vm.panelMaxHeight <= 520)

    await w.find('button[aria-label="列设置"]').trigger('click')
    await flushPromises(); await new Promise(r => setTimeout(r, 35)); await nextTick()

    const amountRow = document.querySelector('.column-settings-row[data-column-key="amount"]')
    const idRow = document.querySelector('.column-settings-row[data-column-key="id"]')
    assert.ok(amountRow && idRow)
    assert.equal(amountRow.getAttribute('draggable'), 'true')

    amountRow.dispatchEvent(new Event('dragstart', { bubbles: true, cancelable: true }))
    idRow.dispatchEvent(new Event('dragenter', { bubbles: true, cancelable: true }))
    idRow.dispatchEvent(new Event('dragover', { bubbles: true, cancelable: true }))
    idRow.dispatchEvent(new Event('drop', { bubbles: true, cancelable: true }))
    amountRow.dispatchEvent(new Event('dragend', { bubbles: true }))
    await nextTick()

    assert.deepEqual(w.emitted('update:order').at(-1), [['amount', 'id', 'user']])
  } finally {
    Object.defineProperty(window, 'innerHeight', { configurable: true, writable: true, value: prevInnerHeight })
  }
})

test('open column settings fit a shorter viewport and keyboard users can enter and dismiss the panel', async () => {
  const previousHeight = window.innerHeight
  try {
    window.innerHeight = 840
    const w = mount(Component, {
      attachTo: document.body,
      props: { options: [{ key: 'name', label: '名称' }], contextKey: '708:admin' },
    })
    wrappers.push(w)
    const trigger = w.get('button[aria-label="列设置"]')
    trigger.element.getBoundingClientRect = () => ({ top: 160, bottom: 196, left: 120, right: 216, width: 96, height: 36 })
    trigger.element.focus()
    await trigger.trigger('click')
    await flushPromises()
    await new Promise(resolve => setTimeout(resolve, 40))
    const panel = document.getElementById(trigger.attributes('aria-controls'))
    assert.ok(panel)
    assert.equal(w.vm.popoverPlacement, 'bottomRight')
    assert.ok(parseFloat(panel.style.maxHeight) > 200)

    window.innerHeight = 320
    window.dispatchEvent(new Event('resize'))
    await nextTick()
    assert.equal(w.vm.popoverPlacement, 'topRight')
    assert.ok(parseFloat(panel.style.maxHeight) > 0 && parseFloat(panel.style.maxHeight) + 48 <= 160)

    await trigger.trigger('keydown', { key: 'Tab' })
    assert.equal(document.activeElement, panel.querySelector('button:enabled'))
    document.activeElement.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await nextTick()
    assert.equal(trigger.attributes('aria-expanded'), 'false')
    assert.equal(document.activeElement, trigger.element)
    window.innerHeight = previousHeight
    window.dispatchEvent(new Event('resize'))
    assert.equal(w.vm.popoverPlacement, 'topRight', 'closed panels retire their resize listener')
  } finally {
    window.innerHeight = previousHeight
  }
})
