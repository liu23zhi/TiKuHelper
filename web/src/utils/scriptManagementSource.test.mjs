import test from 'node:test'
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { fileURLToPath } from 'node:url'
import { dirname, resolve } from 'node:path'

const testDir = dirname(fileURLToPath(import.meta.url))
const read = (relative) => readFile(resolve(testDir, '..', relative), 'utf8')

test('script management is routed for both scopes and exposes admin upload and aux-device tabs', async () => {
  const [router, menu, api, page] = await Promise.all([
    read('router/router.js'),
    read('components/SiderMenu/index.vue'),
    read('api/TikuComponentApi.js'),
    read('pages/ScriptManagement/index.vue'),
  ])
  assert.match(router, /path: 'scripts',[\s\S]*?name: 'scripts',[\s\S]*?component: ScriptManagement,[\s\S]*?meta: \{ viewMode: 'self' \}/)
  assert.match(router, /path: 'script-admin',[\s\S]*?name: 'script-admin',[\s\S]*?component: ScriptManagement,[\s\S]*?meta: \{ viewMode: 'admin' \}/)
  const adminOnlyBlock = router.match(/const ADMIN_ONLY_ROUTE_NAMES[\s\S]*?\]\)/)?.[0] || ''
  assert.doesNotMatch(adminOnlyBlock, /'scripts'/)
  assert.match(adminOnlyBlock, /'script-admin'/)
  assert.match(menu, /\{ key: 'script-admin', label: '脚本管理'/)
  assert.match(menu, /\{ key: 'scripts', label: '我的脚本'/)
  assert.match(api, /url: `\/api\/scripts`/)
  assert.match(api, /url: `\/api\/script-versions\/upload`/)
  assert.match(page, /accept="\.exe,application\/vnd\.microsoft\.portable-executable"/)
  assert.doesNotMatch(page, /只看我的脚本|显示全部脚本|toggleScope/)
  assert.match(page, /预置参数/)
  assert.match(page, /冻结金模式/)
  assert.match(page, /一次性激活码/)
  assert.match(page, /辅助设备与固件/)
  assert.match(page, /import AuxDeviceManagementPanel from '\.\/AuxDeviceManagementPanel\.vue'/)
  assert.doesNotMatch(page, /data-script-allow-hta-http/)
  assert.doesNotMatch(page, /复制兼容指令/)
})

test('both My Scripts and Script Management expose auxiliary-device firmware update with admin-gated console, short+long commands, and finite-use wipe', async () => {
  const page = await read('pages/ScriptManagement/index.vue')
  const modal = await read('pages/ScriptManagement/FirmwareUpdateModal.vue')
  // Both views expose the firmware update button (no v-if="!isAdmin" restriction).
  assert.match(page, /<a-button data-script-firmware-update[^>]*>更新固件到辅助设备<\/a-button>/)
  assert.match(page, /<FirmwareUpdateModal[\s\S]*?:scripts="firmwareScripts"[\s\S]*?:is-admin="isAdministrator"[\s\S]*?@close="closeFirmwareUpdate"/)
  assert.match(page, /longCommands: commandSetFor\(record, 'long'\)[\s\S]*?shortCommands: commandSetFor\(record, 'short'\)/)

  // Modal gates maintenance console on isAdmin, removes BIN download, supports long+short+url & local maxUses.
  assert.match(modal, /v-if="isAdmin"[^>]*data-firmware-admin-console/)
  assert.doesNotMatch(modal, /data-firmware-download|下载镜像（\.bin）|HidKeyboard\.bin/)
  assert.match(modal, /data-firmware-mode="long"/)
  assert.match(modal, /data-firmware-mode="short"/)
  assert.match(modal, /data-firmware-mode="url"/)
  assert.match(modal, /SCRIPT_COMMAND_FORMATS/)
  assert.match(modal, /data-firmware-server-uses/)
  assert.match(modal, /data-firmware-max-uses/)
  assert.match(modal, /仅保留 BootLoader 分区/)
  assert.match(modal, /updateCh552Device/)
  assert.match(modal, /authorizeAuxDeviceSn/)
  assert.match(modal, /CapsLock/)
  assert.doesNotMatch(modal, /WinUSB|Zadig|USBDevice|WebUSB/)
})

test('startup debug mode is visible only to administrators and enters the script parameter snapshot', async () => {
  const page = await read('pages/ScriptManagement/index.vue')
  const interaction = await read('utils/scriptInteraction.mjs')
  assert.match(page, /v-if="isAdministrator"[^>]*data-script-debug-card[\s\S]{0,420}调试模式（仅管理员可见）/)
  assert.match(page, /v-if="isAdministrator && record\.parameterSnapshot\?\.\['script\.ui\.debugMode'\] === true"[^>]*data-script-debug-badge/)
  assert.match(page, /忽略日志白名单过滤/)
  assert.match(page, /const interactionDirty = computed/)
  assert.match(page, /const debugModeChanged = computed/)
  assert.match(page, /buildScriptDebugParameters\(snapshot, form\.debugMode\)/)
  assert.match(page, /script\.ui\.debugMode/)
  assert.match(interaction, /export function buildScriptDebugParameters/)
})

test('paid script creation sends exactly one stable idempotency header without changing the payload', async () => {
  const api = await read('api/TikuComponentApi.js')
  const start = api.indexOf('export function createScript(')
  const end = api.indexOf('\n}', start)
  assert.ok(start >= 0 && end > start)
  const declaration = api.slice(start, end + 2).replace('export ', '')
  const invoke = new Function('request', declaration + '; return createScript')(config => config)
  const payload = { name: 'fixture script' }, key = 'script-create-' + '1'.repeat(32)
  assert.deepEqual(invoke(payload, key), {
    errorFeedback: 'local',
    retryPolicy: 'single',
    headers: { 'Idempotency-Key': key },
    url: '/api/scripts',
    method: 'post',
    data: payload,
  })
  assert.equal(Object.hasOwn(invoke(payload), 'headers'), false)
})

test('script deletion retries only after explicit user action and carries the confirmed run as a decimal query string', async () => {
  const api = await read('api/TikuComponentApi.js')
  const start = api.indexOf('export function deleteScript(')
  const end = api.indexOf('\n}', start)
  assert.ok(start >= 0 && end > start)
  const declaration = api.slice(start, end + 2).replace('export ', '')
  const invoke = new Function('request', declaration + '; return deleteScript')(config => config)
  const base = { errorFeedback: 'local', retryPolicy: 'single', url: '/api/scripts/7', method: 'delete' }
  assert.deepEqual(invoke({ id: 7 }), base)
  assert.deepEqual(invoke({ id: 7, confirmActiveSessionId: '9007199254740993' }), {
    ...base, params: { confirmActiveSessionId: '9007199254740993' },
  })
  for (const invalid of [42, true, null, '', '00', '12&confirmActive=true']) {
    assert.throws(() => invoke({ id: 7, confirmActiveSessionId: invalid }), TypeError)
  }
})

test('activation purchase never sends the code or a wallet mutation without its idempotency key', async () => {
  const api = await read('api/TikuComponentApi.js')
  const start = api.indexOf('export function purchaseScriptActivationCode(')
  const end = api.indexOf('\n}', start)
  assert.ok(start >= 0 && end > start)
  const declaration = api.slice(start, end + 2).replace('export ', '')
  const invoke = new Function('request', declaration + '; return purchaseScriptActivationCode')(config => config)
  const key = 'script-activation-purchase-' + '1'.repeat(32)
  assert.deepEqual(invoke(key), {
    errorFeedback: 'local',
    retryPolicy: 'single',
    headers: { 'Idempotency-Key': key },
    url: '/api/script-activation-codes/purchase',
    method: 'post',
  })
  assert.deepEqual(invoke(key, '12.345678').data, { quotedPrice: '12.345678' })
})

test('explicit renewal updates have a stable idempotency header and isolate the admin scope from ordinary edits', async () => {
  const api = await read('api/TikuComponentApi.js')
  const start = api.indexOf('export function updateScript(')
  const end = api.indexOf('\n}', start)
  assert.ok(start >= 0 && end > start)
  const declaration = api.slice(start, end + 2).replace('export ', '')
  const invoke = new Function('request', declaration + '; return updateScript')(config => config)
  const data = { id: 7, name: '脚本' }
  const plain = { method: 'put', url: '/api/scripts/7', errorFeedback: 'local', data }
  assert.deepEqual(invoke(data, undefined, true), plain)
  const renewal = { ...data, renewal: { revision: 'v1', billingMode: 'activation_code', entitlementId: 4, confirmReuse: true } }
  assert.throws(() => invoke(renewal), TypeError)
  const key = 'script-renew-' + 'a'.repeat(32)
  const expected = { ...plain, data: renewal, retryPolicy: 'single', headers: { 'Idempotency-Key': key } }
  assert.deepEqual(invoke(renewal, key), expected)
  assert.deepEqual(invoke(renewal, key, true), { ...expected, params: { scope: 'all' } })
})
