import test from 'node:test'
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { extensionDatabasePayload, normalizeExtensionConfig, normalizeExtensionOverrides, validateExtensionConfig, normalizeExtensionSources, extensionStatusText, formatExtensionSize, formatExtensionTime, extensionIntervalToMinutes, splitExtensionInterval, EXTENSION_INTERVAL_MAX_MINUTES } from './extensionUpdateHelpers.mjs'
import { extensionTestFailure, normalizeExtensionTestState, validateExtensionTestFile, windowsBrowserSupport } from './extensionUpdateHelpers.mjs'

const edgeId = 'lcmeenlnjihhjcjoakekikoaldigonac'

test('only validated test release metadata can be displayed or enabled', () => {
  const release = { source: 'test', name: '浏览器扩展', format: 'zip', extensionId: edgeId, ordinaryNative: true,
    version: '6.3.0', size: 1024, updatedAt: '2026-12-01T08:00:00Z', sha256: 'a'.repeat(64),
    downloadUrl: 'not a link', originalSha256: 'b'.repeat(64) }
  const state = normalizeExtensionTestState({ enabled: false, release })
  assert.equal(state.release.sha256, release.sha256)
  assert.equal(state.release.originalSha256, undefined)
  assert.equal(state.release.downloadUrl, undefined)
  assert.equal(windowsBrowserSupport(state.release), '支持')
  assert.equal(windowsBrowserSupport({ ordinaryNative: false }), '不支持')
  assert.equal(windowsBrowserSupport({ ordinaryNative: 'true' }), '尚未确认')
  assert.deepEqual(normalizeExtensionTestState({ enabled: false, release: null }), { enabled: false, release: null })
  for (const invalid of [null, {}, { enabled: true, release: null }, { enabled: 1, release }]) {
    assert.equal(normalizeExtensionTestState(invalid), null)
  }
  for (const extra of [{ source: 'edge' }, { extensionId: '' }, { sha256: 'bad' }, { version: 'bad' },
    { format: 'exe' }, { updatedAt: 'bad' }, { size: -1 }]) {
    assert.equal(normalizeExtensionTestState({ enabled: false, release: { ...release, ...extra } }), null)
  }
})

test('test uploads only accept non-empty ZIP/CRX up to 32 MiB and unknown failures are never echoed', () => {
  const max = 32 * 1024 * 1024
  for (const name of ['browser.ZIP', 'browser.crx']) {
    assert.equal(validateExtensionTestFile({ name, size: max }), '')
    assert.match(validateExtensionTestFile({ name, size: max + 1 }), /32 MiB/)
    assert.match(validateExtensionTestFile({ name, size: 0 }), /不能为空/)
  }
  assert.match(validateExtensionTestFile({ name: 'browser.zip.exe', size: 1 }), /ZIP/)
  assert.match(extensionTestFailure({ data: { code: 'extension_test_changed' } }), /重新核对/)
  assert.doesNotMatch(extensionTestFailure({ data: { code: '__proto__', message: 'private' } }), /private/)
})
test('extension settings retain explicit disabled sources and validate integer intervals', () => {
  const config = normalizeExtensionConfig({ autoUpdate: true, intervalMinutes: 60, edgeId: ` ${edgeId} `, chromeId: '' })
  assert.deepEqual(config, { autoUpdate: true, intervalMinutes: 60, edgeId, chromeId: '' })
  assert.equal(validateExtensionConfig(config), '')
  assert.equal(validateExtensionConfig({ ...config, edgeId: '', chromeId: '' }), '')
  for (const intervalMinutes of [null, '', 0, -1, 1.2, EXTENSION_INTERVAL_MAX_MINUTES + 1, NaN]) assert.match(validateExtensionConfig({ ...config, intervalMinutes }), /间隔/)
  for (const intervalMinutes of [1, 14400, 43200]) assert.equal(validateExtensionConfig({ ...config, intervalMinutes }), '')
  for (const id of ['a'.repeat(31), 'a'.repeat(33), 'A'.repeat(32), 'q'.repeat(32), 'https://example.com']) assert.match(validateExtensionConfig({ ...config, chromeId: id }), /Chrome/)
  assert.equal(normalizeExtensionConfig({ intervalMinutes: null }).intervalMinutes, null, 'clearing an interval must remain invalid rather than silently saving a default')
})

test('extension interval input supports all units and safe long durations', () => {
  assert.equal(extensionIntervalToMinutes(90, 'minute'), 90)
  assert.equal(extensionIntervalToMinutes(2, 'hour'), 120)
  assert.equal(extensionIntervalToMinutes(10, 'day'), 14400)
  assert.equal(extensionIntervalToMinutes(2, 'week'), 20160)
  assert.equal(extensionIntervalToMinutes(1, 'month'), 43200)
  assert.equal(extensionIntervalToMinutes(1.5, 'hour'), 90)
  assert.equal(Number.isNaN(extensionIntervalToMinutes(0.5, 'minute')), true)
  assert.deepEqual(splitExtensionInterval(14400), { value: 10, unit: 'day' })
  assert.deepEqual(splitExtensionInterval(43200), { value: 1, unit: 'month' })
  assert.equal(extensionIntervalToMinutes(EXTENSION_INTERVAL_MAX_MINUTES, 'minute'), EXTENSION_INTERVAL_MAX_MINUTES)
  assert.equal(Number.isNaN(extensionIntervalToMinutes(EXTENSION_INTERVAL_MAX_MINUTES + 1, 'minute')), true)
})

test('saving editable extension settings retains database values hidden by environment overrides', () => {
  const databaseConfig = { autoUpdate: true, intervalMinutes: 360, edgeId, chromeId: 'b'.repeat(32) }
  const form = { autoUpdate: false, intervalMinutes: 30, edgeId: 'c'.repeat(32), chromeId: '' }
  const overrides = normalizeExtensionOverrides({ autoUpdate: true, intervalMinutes: true, chromeId: true })
  assert.deepEqual(extensionDatabasePayload(form, databaseConfig, overrides), { ...databaseConfig, edgeId: form.edgeId })
  assert.deepEqual(extensionDatabasePayload(form, databaseConfig, normalizeExtensionOverrides()), form)
})

test('extension state separates disabled, empty, updating and preserved-cache failure', () => {
  const sources = normalizeExtensionSources([{ source: 'edge', configured: true, available: true, release: { version: '2.0' }, lastError: 'internal diagnostic' }])
  assert.equal(sources.length, 2)
  assert.equal(extensionStatusText(sources[0]), '检查失败，保留缓存')
  assert.equal(sources[0].release.version, '2.0')
  assert.equal(extensionStatusText(sources[1]), '未启用')
  assert.equal(extensionStatusText({ configured: true, available: false }), '尚无缓存')
  assert.equal(extensionStatusText({ configured: true, updating: true }), '正在检查')
  assert.equal(formatExtensionSize(1048576), '1.00 MB')
  assert.equal(formatExtensionSize(0), '-')
  assert.equal(formatExtensionTime('bad date'), '-')
})

test('extension update page is admin-only and does not display internal errors or server paths', async () => {
  const [router, menu, api, page, status] = await Promise.all([
    readFile(new URL('../router/router.js', import.meta.url), 'utf8'),
    readFile(new URL('../components/SiderMenu/index.vue', import.meta.url), 'utf8'),
    readFile(new URL('../api/ExtensionUpdateApi.js', import.meta.url), 'utf8'),
    readFile(new URL('../pages/ExtensionUpdates/index.vue', import.meta.url), 'utf8'),
    readFile(new URL('../pages/ExtensionUpdates/ExtensionSourceStatus.vue', import.meta.url), 'utf8'),
  ])
  assert.match(router, /ADMIN_ONLY_ROUTE_NAMES[\s\S]*'extension-updates'/)
  assert.match(menu.split('const USER_MENU_ITEMS')[0], /key: 'extension-updates', label: '扩展更新'/)
  assert.doesNotMatch(menu.split('const USER_MENU_ITEMS')[1], /extension-updates/)
  assert.match(api, /extensions\/config/)
  assert.match(api, /method: 'put'/)
  assert.match(api, /method: 'post', timeout: 120_000/)
  assert.match(page, /busy\.value \|\| dirty\.value \|\| !loaded\.value/)
  assert.doesNotMatch(status, /\{\{[^}]*lastError|:message="source\.lastError|downloadUrl|cacheDir|apiKey/)
})
