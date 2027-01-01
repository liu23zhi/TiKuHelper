import test from 'node:test'
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { fileURLToPath } from 'node:url'
import { dirname, resolve } from 'node:path'

const testDir = dirname(fileURLToPath(import.meta.url))
const read = (relative) => readFile(resolve(testDir, '..', relative), 'utf8')

test('script management is routed for both scopes and exposes admin upload controls', async () => {
  const [router, menu, api, page] = await Promise.all([
    read('router/router.js'),
    read('components/SiderMenu/index.vue'),
    read('api/TikuComponentApi.js'),
    read('pages/ScriptManagement/index.vue'),
  ])
  // 两个入口拆成两个路由、两个 key（2026-11-14 用户实测报出的缺陷驱动）：
  //   scripts（viewMode='self'）→ 我的脚本
  //   script-admin（viewMode='admin'）→ 脚本管理
  assert.match(router, /path: 'scripts',[\s\S]*?name: 'scripts',[\s\S]*?component: ScriptManagement,[\s\S]*?meta: \{ viewMode: 'self' \}/)
  assert.match(router, /path: 'script-admin',[\s\S]*?name: 'script-admin',[\s\S]*?component: ScriptManagement,[\s\S]*?meta: \{ viewMode: 'admin' \}/)
  // `scripts`（我的脚本）对普通用户开放，不能进管理路由名单；
  // 而 `script-admin`（含上传 EXE 与计费政策）**必须**在里面。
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
  assert.doesNotMatch(page, /独立答题倍率（X）/)
  assert.match(page, /发布为最新版本/)
  assert.match(page, /默认生成随机长命令/)
  assert.match(page, /data-script-short-address/)
  assert.doesNotMatch(page, /复制兼容指令/)
})

test('My Scripts exposes the auxiliary-device firmware update entry and passes long commands', async () => {
  const page = await read('pages/ScriptManagement/index.vue')
  const modal = await read('pages/ScriptManagement/FirmwareUpdateModal.vue')
  assert.match(page, /<a-button v-if="!isAdmin" data-script-firmware-update[^>]*>更新固件到辅助设备<\/a-button>/)
  assert.match(page, /import FirmwareUpdateModal from '\.\/FirmwareUpdateModal\.vue'/)
  assert.match(page, /<FirmwareUpdateModal[\s\S]*?:scripts="firmwareScripts"[\s\S]*?@close="closeFirmwareUpdate"/)
  assert.match(page, /const firmwareScripts = computed\(\(\) => rows\.value\.map\(record => \(\{[\s\S]*?ps1: commandFor\(record, 'long', 'ps1'\)[\s\S]*?hta: commandFor\(record, 'long', 'hta'\)/)
  assert.match(modal, /requestKeyboardUpdater/)
  assert.match(modal, /writeKeyboardRecord/)
  assert.match(modal, /encodeFirmwareRecord/)
  assert.match(modal, /Windows 8 及以上（PS1）/)
  assert.match(modal, /Windows 7（HTA）/)
  assert.match(modal, /CapsLock/)
  assert.doesNotMatch(modal, /data-firmware-ime|Alt 码/)
  assert.match(modal, /WebHID/)
  assert.match(modal, /首次安装或完整固件升级/)
  assert.match(modal, /WCHISPStudio/)
  assert.match(modal, /0x0000/)
  assert.doesNotMatch(modal, /data-firmware-supply/)
  assert.doesNotMatch(modal, /已确认板卡 CH552 的 VCC 实际为 5V/)
  assert.doesNotMatch(modal, /WinUSB|Zadig|USBDevice|WebUSB|代码 10|0xC0000001/)
  assert.doesNotMatch(modal, /data-firmware-manual/)
  assert.doesNotMatch(modal, /macOS|Linux/)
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
