<template>
  <div class="console-page extension-logs-page">
    <ConsolePageHeading title="客户端诊断日志" description="查看各账号、设备的诊断事件，并可打开每次脚本/考试运行的完整原生客户端日志。客户端不上传页面正文、请求内容或凭据。">
      <template #actions>
        <a-button v-if="authorized" data-action="refresh" :disabled="reading" :loading="reading" :onClick="owned(refreshAll)">刷新日志</a-button>
      </template>
    </ConsolePageHeading>
    <p v-if="!authorized" role="status">仅当前有效的管理员账号可查看客户端诊断日志。</p>
    <div v-else :key="generation" class="extension-log-panels">
      <ConsolePanel title="完整运行日志" description="每次脚本/考试运行保存一份完整的原生客户端日志，可查看该次运行从启动到退出的全部记录。列表沿用下方“诊断事件”的筛选条件。">
        <div class="run-log-toolbar">
          <a-button data-action="refresh-run-logs" :disabled="runLogReading" :loading="runLogReading" :onClick="owned(refreshRunLogs)">刷新完整日志</a-button>
          <span class="hint">旧客户端仅上报启动回执，没有完整日志；新客户端完成一次脚本运行后上传。</span>
        </div>
        <p v-if="runLogError" role="alert">{{ runLogError }}</p>
        <p v-if="runLogReading && !runLogs.length" role="status">正在读取完整运行日志…</p>
        <p v-else-if="runLogLoaded && !runLogs.length && !runLogError" role="status">暂无完整运行日志。</p>
        <div v-if="runLogs.length" class="extension-log-table" tabindex="0" aria-label="完整客户端运行日志表格，可横向滚动">
          <table>
            <caption class="sr-only">完整客户端运行日志，最新接收的在前</caption>
            <thead><tr><th scope="col">接收时间</th><th scope="col">开始时间</th><th scope="col">用户</th><th scope="col">设备 ID</th><th scope="col">运行方式</th><th scope="col">启动 ID</th><th scope="col">客户端版本</th><th scope="col">日志大小</th><th scope="col">完整性</th><th scope="col">操作</th></tr></thead>
            <tbody>
              <tr v-for="entry in runLogs" :key="entry.id" :data-run-log-id="entry.id">
                <td><time :datetime="entry.received_at">{{ displayTime(entry.received_at) }}</time></td>
                <td><time :datetime="entry.started_at">{{ displayTime(entry.started_at) }}</time></td>
                <td>{{ formatAdminUserIdentity(entry.username, entry.user_id) }}</td>
                <td><DiagnosticIdentifier label="设备 ID" :value="entry.device_id" /></td>
                <td>{{ modeLabel(entry.mode) }}</td>
                <td><DiagnosticIdentifier label="启动 ID" :value="entry.launch_id" /></td>
                <td>{{ entry.version }}</td>
                <td>{{ entry.lines }} 行 · {{ entry.bytes }} 字节</td>
                <td>{{ entry.truncated ? '已截断（仅保留缓冲内日志）' : '完整' }}</td>
                <td><a-button type="link" data-action="view-run-log" :onClick="owned(openRunLog, entry)">查看完整日志</a-button></td>
              </tr>
            </tbody>
          </table>
        </div>
        <a-button v-if="runLogCursor" class="older-button" data-action="more-run-logs" :disabled="runLogReading" :onClick="owned(loadOlderRunLogs)">查看更多运行日志</a-button>
      </ConsolePanel>
      <ConsolePanel title="诊断事件" :description="historical ? '旧版记录按服务器接收顺序显示，最新在前。' : '来自历史文件和回执库的日志统一按事件发生时间排序；发生时间和接收时间分别显示为北京时间。'">
        <div class="extension-log-form log-source" aria-label="诊断数据来源">
          <a-button :type="historical ? 'default' : 'primary'" data-action="show-receipts" :disabled="reading || exporting" :onClick="owned(selectSource, false)">全部诊断</a-button>
          <a-button :type="historical ? 'primary' : 'default'" data-action="show-history" :disabled="reading || exporting" :onClick="owned(selectSource, true)">历史日志</a-button>
          <a-button v-if="!historical" data-action="export" :disabled="reading || exporting || incomplete" :loading="exporting" :onClick="owned(download)">下载筛选结果</a-button>
          <p v-if="exportError" role="alert">{{ exportError }}</p>
        </div>
        <form class="extension-log-form filter-form" aria-label="日志筛选" @submit.prevent="submitFilters">
          <label for="extension-log-user">用户 ID<input id="extension-log-user" v-model.trim="draft.user" inputmode="numeric" placeholder="全部账号" /></label>
          <label for="extension-log-device">设备 ID<input id="extension-log-device" v-model.trim="draft.device" placeholder="完整设备 ID" /></label>
          <label for="extension-log-mode">运行方式
            <select id="extension-log-mode" v-model="draft.mode" @change="modeChanged">
              <option value="">全部方式</option><option v-for="[key, text] in modes" :key="key" :value="key">{{ text }}</option>
            </select>
          </label>
          <label v-if="!draft.mode || draft.mode === 'native_browser'" for="extension-log-browser">浏览器 ID<input id="extension-log-browser" v-model.trim="draft.browser" placeholder="完整浏览器 ID" /></label>
          <label for="extension-log-launch">启动 ID<input id="extension-log-launch" v-model.trim="draft.launch" placeholder="完整启动 UUID" /></label>
          <div class="filter-actions">
            <a-button html-type="submit" data-action="filter" :disabled="reading || !!filterError">筛选</a-button>
            <a-button data-action="clear-filter" :disabled="reading || !hasFilter" :onClick="owned(clearFilters)">清除筛选</a-button>
          </div>
          <p v-if="filterError" class="hint" role="alert">{{ filterError }}</p>
        </form>
        <section data-device-status aria-label="设备诊断状态" class="device-status">
          <a-button data-action="device-status" :disabled="deviceStatusUser === null || deviceStatusLoading"
            :loading="deviceStatusLoading" :onClick="owned(loadDeviceStatus)">查询设备诊断状态</a-button>
          <p v-if="!draft.user" class="hint">填写用户 ID 后，可查询该用户的设备诊断状态。</p>
        <p v-else-if="deviceStatusUser !== null" class="hint">{{ deviceStatusIdentity }} · 优先显示接收回执，缺少回执时显示客户端最近一次有效上报。此状态非实时更新。</p>
          <p v-if="deviceStatusLoading" role="status">正在核对诊断状态…</p>
          <p v-else-if="deviceStatusError" role="alert">状态未知，诊断状态读取失败，请重试。</p>
          <p v-else-if="deviceStatusLoaded && !deviceStatusRows.length" role="status">暂无接收回执或有效上报，设备状态未知。</p>
          <ul v-if="deviceStatusRows.length">
            <li v-for="entry in deviceStatusRows" :key="entry.device_id">
              <code>{{ entry.device_id }}</code>
              <template v-if="entry.state === 'received'">
                <strong>已接收 {{ entry.receipt_count }} 条诊断记录</strong>
                <span>最近接收 <time :datetime="entry.last_received_at">{{ displayTime(entry.last_received_at) }}</time></span>
              </template>
              <strong v-else>{{ deviceStatusLabels.get(entry.state) }}</strong>
            </li>
          </ul>
        </section>
        <p v-if="incomplete" role="alert">部分历史日志损坏，已跳过异常行。当前列表仅供查看，修复前暂停导出。</p>
        <p v-if="listError" role="alert">{{ listError }}</p>
        <p v-if="reading && !rows.length" role="status">正在读取日志…</p>
        <p v-else-if="hasList && !rows.length && !listError && !incomplete" role="status">暂无客户端诊断日志。</p>
        <div v-if="rows.length" class="extension-log-table" tabindex="0" aria-label="客户端诊断日志表格，可横向滚动">
          <table>
            <caption class="sr-only">{{ historical ? "历史客户端诊断，最新接收的在前" : "统一诊断，按发生时间升序" }}</caption>
            <thead><tr><th scope="col">接收时间</th><th scope="col">发生时间</th><th scope="col">级别</th><th scope="col">事件</th><th scope="col">用户</th><th scope="col">设备 ID</th><th scope="col">运行方式</th><th scope="col">浏览器 ID</th><th scope="col">启动 ID</th><th scope="col">客户端版本</th><th scope="col">耗时</th><th scope="col">数量</th><th scope="col">定位</th></tr></thead>
            <tbody>
              <tr v-for="(entry, index) in rows" :key="index">
                <td><time :datetime="entry.received_at">{{ displayTime(entry.received_at) }}</time></td>
                <td><time :datetime="entry.time">{{ displayTime(entry.time) }}</time><span v-if="entry.clock_regressed">（客户端时钟回拨）</span></td>
                <td>{{ levelLabel(entry.level) }}</td><td>{{ eventLabel(entry.event) }}</td>
                <td>{{ formatAdminUserIdentity(entry.username, entry.user_id) }}</td>
                <td><DiagnosticIdentifier label="设备 ID" :value="entry.device_id" /></td>
                <td>{{ modeLabel(entry.mode) }}</td>
                <td>
                  <DiagnosticIdentifier v-if="entry.mode === 'native_browser'" label="浏览器 ID" :value="entry.browser_id" empty="未上报" />
                  <span v-else>不适用</span>
                </td>
                <td><DiagnosticIdentifier label="启动 ID" :value="entry.launch_id" /></td>
                <td>{{ entry.version }}</td>
                <td>{{ entry.duration_ms == null ? '—' : entry.duration_ms + ' 毫秒' }}</td><td>{{ entry.count ?? '—' }}</td>
                <td><a-button v-if="entry.user_id && entry.device_id && entry.launch_id" type="link" data-action="locate-launch" :disabled="reading" :onClick="owned(locateLaunch, entry)">只看本次启动</a-button></td>
              </tr>
            </tbody>
          </table>
        </div>
        <a-button v-if="cursor" class="older-button" data-action="older" :disabled="reading" :onClick="owned(older)">{{ historical ? "查看更早的日志" : "继续查看" }}</a-button>
      </ConsolePanel>
      <ConsolePanel title="回传与保留设置" description="按账号、设备和启动区分，达到保留期限或容量上限时优先清理最早收到的日志。">
        <p v-if="policyError" role="alert">{{ policyError }}</p>
        <p v-if="policyNotice" role="status">{{ policyNotice }}</p>
        <p v-if="policyReading" role="status">正在读取保留设置…</p>
        <a-button v-else-if="!saved" :onClick="owned(loadPolicy)">重试读取设置</a-button>
        <form v-if="saved" class="extension-log-form" aria-label="回传与保留设置" @submit.prevent="submitPolicy">
          <label class="upload-toggle" for="extension-log-enabled"><input id="extension-log-enabled" v-model="enabled" type="checkbox" :disabled="saving" />启用客户端日志回传</label>
          <p class="hint">默认开启，仅在设备确认当前正式协议后生效；关闭回传不立即删除历史日志。</p>
          <label for="extension-log-retention">保留天数
            <input id="extension-log-retention" v-model.number="days" type="number" min="0" step="1" required :disabled="saving" />
          </label>
          <label for="extension-log-size">总容量上限
            <input id="extension-log-size" v-model.number="maxSize" type="number" min="0" step="1" required :disabled="saving" />
          </label>
          <label for="extension-log-unit">容量单位
            <select id="extension-log-unit" v-model="unit" :disabled="saving">
              <option v-for="name in Object.keys(units)" :key="name" :value="name">{{ name }}</option>
            </select>
          </label>
          <p class="hint">天数和容量分别填 0 表示该项不限。两项均为 0 时不按时间或容量清理。每级单位按 1000 换算。</p>
          <p v-if="!validLimits(days, maxSize, unit)" role="alert" class="hint">请填写可存储的非负整数，天数最长 106751 天，填 0 可不限期。</p>
          <p v-else-if="!days || days > 7 || !maxSize || maxSize * units[unit] > 1e10" class="hint">延长留存前，请在用户协议管理中核对留存告知和用户授权。不限容量时请监控磁盘空间。</p>
          <a-button type="primary" html-type="submit" data-action="save" :loading="saving" :disabled="!canSave">保存设置</a-button>
        </form>
      </ConsolePanel>
    </div>
    <a-modal v-if="runLogOpen" :open="true" title="完整客户端运行日志" width="min(1100px, 96vw)" :footer="null" :closable="!runLogReading" :mask-closable="!runLogReading" :onCancel="closeRunLog">
      <div class="run-log-detail">
        <p v-if="runDetail?.truncated" role="alert">本次日志达到客户端内存缓冲上限，只保留了前面的部分。</p>
        <p v-if="runLogDetailError" role="alert">{{ runLogDetailError }}</p>
        <p v-else-if="runLogDetailReading" role="status">正在读取完整日志…</p>
        <template v-else-if="runDetail">
          <p class="hint">用户 {{ formatAdminUserIdentity(runDetail.username, runDetail.user_id) }} · {{ modeLabel(runDetail.mode) }} · {{ runDetail.lines }} 行 / {{ runDetail.bytes }} 字节 · 客户端 {{ runDetail.version }}</p>
          <pre tabindex="0" aria-label="完整客户端运行日志正文">{{ runDetail.text }}</pre>
        </template>
      </div>
    </a-modal>
  </div>
</template>

<script setup>
import { computed, onBeforeUnmount, onMounted, reactive, ref, shallowRef, watch } from 'vue'
import DiagnosticIdentifier from './DiagnosticIdentifier.vue'
import ConsolePageHeading from '@/components/ConsolePageHeading.vue'
import ConsolePanel from '@/components/ConsolePanel.vue'
import { exportDiagnosticReceipts, getClientRunLog, getDiagnosticDeviceStatus, getExtensionLogPolicy, listClientRunLogs, listDiagnosticReceipts, listExtensionLogs, saveExtensionLogPolicy } from '@/api/ExtensionLogApi'
import { getCurrentUserLogoutEpoch, isAdminUser, useCurrentUserDisplay } from '@/utils/currentUser'
import { currentUserIdentity, useCurrentUserRequestScope } from '@/utils/currentUserScope'
import { formatAdminUserIdentity } from '@/utils/adminUserIdentity.mjs'

defineOptions({ name: 'ExtensionDiagnosticLogs' })

const labels = new Map(Object.entries({
  'session.start': '本次启动（新文件）', 'extension.ready': '扩展就绪', 'settings.saved': '设置已保存', 'sync.success': '同步成功', 'sync.failed': '同步失败',
  'network.timeout': '网络超时', 'network.offline': '网络离线', 'runtime.error': '运行错误',
}))
const modes = new Map(Object.entries({ extension: '普通浏览器扩展', native_browser: '原生浏览器运行', native_exam: '原生考试运行' }))
const modeLabel = mode => modes.get(mode) || '未标注'
const levels = new Map(Object.entries({ debug: '调试', info: '信息', warn: '警告', error: '错误' }))
const eventLabel = code => labels.get(code) || '未识别事件'
const levelLabel = code => levels.get(code) || '未知'
const deviceStatusLabels = new Map([
  ['none', '未产生（本次观察确认未产生可回传事件）'], ['pending', '待上传'], ['failed', '上传失败'], ['unknown', '状态未知'],
])
function validDeviceStatus(row) {
  if (typeof row?.device_id !== 'string' || !row.device_id.trim()) return false
  if (row.state === 'received') {
    return Number.isSafeInteger(row.receipt_count) && row.receipt_count > 0 &&
      typeof row.last_received_at === 'string' && Number.isFinite(Date.parse(row.last_received_at))
  }
  return deviceStatusLabels.has(row.state) && row.receipt_count === 0 && !row.last_received_at
}
const clock = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'short', timeStyle: 'medium', timeZone: 'Asia/Shanghai', hour12: false })
function displayTime(value) {
  const date = new Date(value)
  return value && Number.isFinite(date.getTime()) ? clock.format(date) : '—'
}
const { currentUser } = useCurrentUserDisplay()
const logout = getCurrentUserLogoutEpoch()
const authorized = computed(() => getCurrentUserLogoutEpoch() === logout && Boolean(currentUserIdentity(currentUser.value)) &&
  isAdminUser(currentUser.value) && String(currentUser.value?.status || 'enabled') === 'enabled')
const historical = ref(false), incomplete = ref(false), exporting = ref(false), exportError = ref('')
const rows = shallowRef([]), cursor = ref(''), snapshot = ref(''), reading = ref(false), hasList = ref(false), listError = ref('')
const runLogs = shallowRef([]), runLogCursor = ref(''), runLogReading = ref(false), runLogLoaded = ref(false), runLogError = ref('')
const runLogOpen = ref(false), runLogDetailReading = ref(false), runLogDetailError = ref(''), runDetail = shallowRef(null)
let runLogRequest = 0
const saved = shallowRef(null), enabled = ref(false), days = ref(null), maxSize = ref(null), unit = ref('GB'), saving = ref(false), policyReading = ref(false)
const blankFilter = () => ({ user: '', device: '', launch: '', mode: '', browser: '' })
const draft = reactive(blankFilter()), applied = shallowRef({})
const deviceStatusUser = computed(() => /^[1-9][0-9]{0,9}$/.test(draft.user) && Number(draft.user) <= 2147483647 ? Number(draft.user) : null)
const deviceStatusIdentity = computed(() => {
  const id = deviceStatusUser.value
  const known = [...rows.value, ...runLogs.value].find(entry => Number(entry.user_id) === id)
  return formatAdminUserIdentity(deviceStatusUsername.value || known?.username, id)
})
const deviceStatusUsername = ref(''), deviceStatusRows = shallowRef([]), deviceStatusLoading = ref(false), deviceStatusLoaded = ref(false), deviceStatusError = ref(false)
let deviceStatusRequest
const uuid = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i
const filterError = computed(() => {
  if (draft.user && deviceStatusUser.value === null) return '用户 ID 必须是有效正整数。'
  if (draft.launch && !uuid.test(draft.launch)) return '启动 ID 必须是完整的 UUID。'
  return ''
})
const hasFilter = computed(() => draft.user || draft.device || draft.launch || draft.mode || draft.browser || Object.keys(applied.value).length)
const policyError = ref(''), policyNotice = ref(''), generation = ref(0)
const units = { KB: 1e3, MB: 1e6, GB: 1e9, TB: 1e12 }
const valid = (n, max) => Number.isSafeInteger(n) && n >= 0 && n <= max
const validLimits = (d, n, u) => valid(d, 106751) && Object.hasOwn(units, u) && valid(n, Number.MAX_SAFE_INTEGER) && n * units[u] < 2 ** 63
const canSave = computed(() => authorized.value && saved.value && !saving.value && validLimits(days.value, maxSize.value, unit.value) &&
  (enabled.value !== saved.value.enabled || days.value !== saved.value.retention_days || maxSize.value !== saved.value.max_size || unit.value !== saved.value.max_unit))
function clearDeviceStatus() {
  deviceStatusRequest?.abort()
  deviceStatusRequest = undefined
  deviceStatusRows.value = []
  deviceStatusUsername.value = ''
  deviceStatusLoading.value = deviceStatusLoaded.value = deviceStatusError.value = false
}
watch(() => draft.user, clearDeviceStatus, { flush: 'sync' })
onBeforeUnmount(clearDeviceStatus)
function clear() {
  generation.value++
  clearDeviceStatus()
  historical.value = exporting.value = false; exportError.value = ""
  incomplete.value = false; rows.value = []; cursor.value = ''; snapshot.value = ''; hasList.value = reading.value = false; listError.value = ''
  runLogRequest++; runLogs.value = []; runLogCursor.value = ''; runLogReading.value = runLogLoaded.value = false; runLogError.value = ''
  runLogOpen.value = runLogDetailReading.value = false; runLogDetailError.value = ''; runDetail.value = null
  Object.assign(draft, blankFilter()); applied.value = {}; enabled.value = false
  saved.value = days.value = maxSize.value = null; unit.value = 'GB'; saving.value = policyReading.value = false; policyError.value = policyNotice.value = ''
}
const scope = useCurrentUserRequestScope(currentUser, { clear, reset() {}, reload: open })
function capture() {
  const isOwner = scope.captureDataOwner(), version = generation.value
  return () => isOwner() && version === generation.value && authorized.value
}
function owned(fn, ...preset) {
  const isCurrent = capture()
  return (...args) => { if (isCurrent()) return fn(...preset, ...args) }
}
function open() { if (authorized.value) { refresh(); loadPolicy() } }
onMounted(open)
// Identity and role transitions are already owned by the shared scope. Only
// a status-only change (e.g. enabled → banned) needs its own invalidation.
watch(currentUser, (next, previous) => {
  if (currentUserIdentity(next) !== currentUserIdentity(previous) || isAdminUser(next) !== isAdminUser(previous) ||
      (next?.status || 'enabled') === (previous?.status || 'enabled')) return
  clear(); open()
}, { flush: 'sync' })
async function loadDeviceStatus() {
  const owner = deviceStatusUser.value
  if (!authorized.value || !scope.canLoadForCurrentUser() || owner === null || deviceStatusLoading.value) return
  clearDeviceStatus()
  const controller = new AbortController()
  deviceStatusRequest = controller
  const current = capture()
  const live = () => current() && deviceStatusRequest === controller
  deviceStatusLoading.value = true
  try {
    const result = await getDiagnosticDeviceStatus(owner, controller.signal)
    if (!live()) return
    if (result?.status !== 200 || !Array.isArray(result.data?.devices)) throw new Error()
    // Use only the server's finite states and receipt metadata. Never infer an
    // outcome from missing rows or retain client error details for rendering.
    deviceStatusRows.value = result.data.devices.filter(validDeviceStatus)
      .map(({ device_id, state, receipt_count, last_received_at }) => ({ device_id, state, receipt_count, last_received_at }))
    deviceStatusUsername.value = typeof result.data.username === 'string' ? result.data.username : ''
    deviceStatusLoaded.value = true
  } catch {
    if (live()) deviceStatusError.value = true
  } finally {
    if (live()) {
      deviceStatusRequest = undefined
      deviceStatusLoading.value = false
    }
  }
}
async function loadPage(append) {
  if (!authorized.value || !scope.canLoadForCurrentUser() || reading.value || (append && !cursor.value)) return
  const live = capture()
  reading.value = true; listError.value = ''
  try {
    const list = historical.value ? listExtensionLogs : listDiagnosticReceipts
    const result = await list(applied.value, append ? cursor.value : '')
    if (!live()) return
    if (result?.status === 503 && result.data?.code === 'diagnostic_unavailable') {
      const hints = {
        root_permissions: '日志根目录允许其他用户写入。请核对挂载目录和属主，移除组和其他用户的写权限后刷新日志。',
        storage: '请检查诊断存储目录权限和回执库格式。',
        policy: '请检查日志保留设置是否完整。',
        history: '历史日志文件损坏或不完整，请核对服务端日志。',
      }
      listError.value = '诊断日志暂时不可用。' + (Object.hasOwn(hints, result.data.reason) ? hints[result.data.reason] : '请检查服务端诊断存储状态。')
      return
    }
    if (result?.status !== 200 || !Array.isArray(result.data?.entries)) throw new Error()
    incomplete.value = result.data.incomplete === true
    rows.value = append ? [...rows.value, ...result.data.entries] : result.data.entries
    cursor.value = result.data.next_cursor || ''; snapshot.value = historical.value ? '' : result.data.snapshot || ''; hasList.value = true
  } catch {
    if (live()) listError.value = '日志读取失败，请刷新日志或重试查看下一页。'
  } finally { if (live()) reading.value = false }
}
async function loadRunLogs(append) {
  if (!authorized.value || !scope.canLoadForCurrentUser() || (append && !runLogCursor.value)) return
  const live = capture()
  const request = ++runLogRequest
  runLogReading.value = true; runLogError.value = ''
  try {
    const result = await listClientRunLogs(applied.value, append ? runLogCursor.value : '')
    if (!live() || request !== runLogRequest) return
    if (result?.status !== 200 || !Array.isArray(result.data?.entries)) throw new Error()
    runLogs.value = append ? [...runLogs.value, ...result.data.entries] : result.data.entries
    runLogCursor.value = result.data.next_cursor || ''; runLogLoaded.value = true
  } catch {
    if (live() && request === runLogRequest) runLogError.value = '完整运行日志读取失败，请刷新后重试。'
  } finally { if (live() && request === runLogRequest) runLogReading.value = false }
}
const refreshRunLogs = () => loadRunLogs(false)
const loadOlderRunLogs = () => loadRunLogs(true)
async function openRunLog(entry) {
  if (!authorized.value || !entry?.id) return
  const live = capture()
  runLogOpen.value = true; runDetail.value = null; runLogDetailError.value = ''
  if (runLogDetailReading.value) return
  runLogDetailReading.value = true
  try {
    const result = await getClientRunLog(entry.id)
    if (!live()) return
    if (result?.status !== 200 || typeof result.data?.text !== 'string' || !result.data.text.length) throw new Error()
    runDetail.value = result.data
  } catch {
    if (live()) runLogDetailError.value = '完整运行日志读取失败，请刷新后重试。'
  } finally { if (live()) runLogDetailReading.value = false }
}
function closeRunLog() {
  if (runLogDetailReading.value) return
  runLogOpen.value = false; runDetail.value = null; runLogDetailError.value = ''
}
const refresh = () => loadPage(false)
const older = () => loadPage(true)
function refreshAll() { refresh(); if (runLogLoaded.value) loadRunLogs(false) }
function applyFilter() {
  if (!authorized.value || filterError.value || reading.value) return
  const hadRunLogs = runLogLoaded.value || runLogReading.value
  applied.value = { ...(draft.user && { user_id: Number(draft.user) }), ...(draft.device && { device_id: draft.device }), ...(draft.launch && { launch_id: draft.launch }),
    ...(draft.mode && { mode: draft.mode }), ...(draft.browser && { browser_id: draft.browser }) }
  // A cursor belongs to its exact filter. Never show an old selection as the new one on error.
  incomplete.value = false; rows.value = []; cursor.value = ''; snapshot.value = ''; hasList.value = false; refresh()
  runLogRequest++; runLogs.value = []; runLogCursor.value = ''; runLogLoaded.value = false
  if (hadRunLogs) loadRunLogs(false)
}
const submitFilters = computed(() => owned(applyFilter))
function modeChanged() { if (draft.mode && draft.mode !== 'native_browser') draft.browser = '' }
function clearFilters() { Object.assign(draft, blankFilter()); applyFilter() }
function selectSource(history) {
  if (historical.value === history || reading.value || exporting.value) return
  historical.value = history; exportError.value = ''
  Object.assign(draft, blankFilter()); applyFilter()
}
async function download() {
  if (!authorized.value || exporting.value || incomplete.value || historical.value || !scope.canLoadForCurrentUser()) return
  const live = capture()
  exporting.value = true; exportError.value = ''
  try {
    const result = await exportDiagnosticReceipts(applied.value, snapshot.value)
    if (!live()) return
    if (result?.status !== 200 || !(result.data instanceof Blob)) throw new Error()
    const url = URL.createObjectURL(result.data)
    try {
      const link = document.createElement('a')
      link.href = url; link.download = 'diagnostic-receipts.jsonl'; link.click()
    } finally { setTimeout(() => URL.revokeObjectURL(url), 1000) }
  } catch { if (live()) exportError.value = '日志导出失败。请缩小筛选范围或刷新后重试。' }
  finally { if (live()) exporting.value = false }
}
function locateLaunch(entry) {
  Object.assign(draft, { user: String(entry.user_id), device: entry.device_id, launch: entry.launch_id,
    mode: modes.has(entry.mode) ? entry.mode : '', browser: entry.mode === 'native_browser' ? entry.browser_id || '' : '' })
  applyFilter()
}
function setPolicy(value) {
  const legacy = value && Object.hasOwn(value, 'max_gb')
  const size = legacy ? value.max_gb : value?.max_size
  const name = legacy ? 'GB' : value?.max_unit
  if (typeof value?.enabled !== 'boolean' || !validLimits(value.retention_days, size, name)) throw new Error()
  saved.value = { ...value, max_size: size, max_unit: name }
  enabled.value = value.enabled; days.value = value.retention_days; maxSize.value = size; unit.value = name
}
async function loadPolicy() {
  if (!authorized.value || !scope.canLoadForCurrentUser() || policyReading.value || saving.value) return
  const live = capture()
  policyReading.value = true; policyError.value = policyNotice.value = ''
  try {
    const result = await getExtensionLogPolicy()
    if (!live()) return
    if (result?.status !== 200) throw new Error()
    setPolicy(result.data)
  } catch { if (live()) policyError.value = '保留设置读取失败，请重试。' }
  finally { if (live()) policyReading.value = false }
}
const submitPolicy = computed(() => owned(async () => {
  if (!canSave.value) return
  const live = capture()
  saving.value = true; policyError.value = policyNotice.value = ''
  try {
    const capacity = unit.value === 'GB' ? { max_gb: maxSize.value } : { max_size: maxSize.value, max_unit: unit.value }
    const result = await saveExtensionLogPolicy({ enabled: enabled.value, retention_days: days.value, ...capacity })
    if (!live()) return
    if (result?.status === 409 && result.data?.code === 'diagnostic_capacity') {
      setPolicy(result.data.policy)
      policyError.value = '设置已保存，但容量不足以保留回执索引。请调大容量或改为 0，否则无法接收新日志。'
      return
    }
    if (result?.status !== 200) throw new Error()
    setPolicy(result.data); policyNotice.value = '设置已保存。'
  } catch { if (live()) policyError.value = '无法确认保留设置已完全应用，请刷新页面后核实。' }
  finally { if (live()) saving.value = false }
}))
</script>

<style scoped>
.extension-log-panels { display: grid; grid-template-columns: minmax(0, 1fr); gap: 1rem; }
.run-log-toolbar { display: flex; flex-wrap: wrap; align-items: center; gap: .6rem 1rem; margin-bottom: .8rem; }
.run-log-toolbar .hint { flex: 1 1 20rem; color: var(--console-muted); }
.run-log-detail pre {
  margin: .75rem 0 0; padding: .85rem; max-height: 65vh; overflow: auto; white-space: pre; tab-size: 2;
  color: var(--console-text); background: var(--console-canvas); border: 1px solid var(--console-border, #d9d9d9);
  border-radius: .5rem; font: 12px/1.5 ui-monospace, SFMono-Regular, Consolas, monospace;
}
.extension-log-table { overflow: auto; }
.extension-log-table table { width: 100%; border-collapse: collapse; text-align: left; }
.extension-log-table th, .extension-log-table td { padding: .55rem .4rem; white-space: nowrap; border-bottom: 1px solid var(--console-border, #d9d9d9); }
.extension-log-table [data-action="locate-launch"] { padding-inline: 0; }
.extension-log-table time { display: block; width: 11ch; white-space: normal; line-height: 1.45; }
.extension-log-form { display: flex; flex-wrap: wrap; align-items: end; gap: .7rem 1rem; }
.extension-log-form label { display: grid; grid-template-columns: minmax(0, 1fr); max-width: 100%; gap: .25rem; }
.extension-log-form input:not([type="checkbox"]), .extension-log-form select { min-width: 0; max-width: 100%; }
.extension-log-form input, .extension-log-form select { color: var(--console-text); background: var(--console-surface); border: 1px solid var(--console-border, #aaa); border-radius: .4rem; padding: .4rem .55rem; }
.extension-log-form .upload-toggle { display: flex; align-items: center; gap: .5rem; }
.filter-form, .log-source { margin-bottom: 1rem; }
.hint { flex-basis: 100%; margin: 0; }
.filter-form label { flex: 1 1 9rem; min-width: 0; }
.filter-actions { display: flex; gap: .5rem; flex-wrap: wrap; }
.device-status {
  display: flex; flex-wrap: wrap; align-items: center; gap: .6rem .8rem;
  margin-bottom: 1rem; padding: .8rem 1rem; border-radius: .6rem; background: var(--console-canvas);
}
.device-status p { flex: 1 1 20rem; margin: 0; line-height: 1.5; }
.device-status .hint, .device-status li span { color: var(--console-muted); font-size: 13px; }
.device-status ul { flex-basis: 100%; padding: 0; margin: 0; list-style: none; min-width: 0; }
.device-status li {
  display: flex; flex-wrap: wrap; gap: .4rem 1rem; align-items: baseline;
  padding-top: .65rem; border-top: 1px solid var(--console-border);
}
.device-status li + li { margin-top: .65rem; }
.device-status code { flex: 1 1 32ch; font-size: 13px; overflow-wrap: anywhere; }
.device-status strong { font-weight: 600; }
.device-status [role="status"], .device-status [role="alert"] { flex-basis: 100%; }
@media (max-width: 560px) {
  .filter-form label { flex-basis: 100%; }
  .device-status code { flex-basis: 100%; }
}
.older-button { margin-top: .75rem; }
.sr-only { position: absolute; width: 1px; height: 1px; overflow: hidden; clip-path: inset(50%); }
</style>
