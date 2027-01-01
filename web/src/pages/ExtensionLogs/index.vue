<template>
  <div class="console-page extension-logs-page">
    <ConsolePageHeading title="客户端诊断日志" description="查看考试模式、EXE 多浏览器与浏览器扩展的脱敏运行日志。支持分段实时上传，最新接收的运行会自动展开正文；客户端不上传页面正文、请求内容或凭据。">
      <template #actions>
        <a-button v-if="authorized" data-action="refresh" :disabled="runLogReading" :loading="runLogReading" :onClick="owned(refreshLogs)">刷新日志</a-button>
      </template>
    </ConsolePageHeading>
    <p v-if="!authorized" role="status">仅当前有效的管理员账号可查看客户端诊断日志。</p>
    <div v-else :key="generation" class="extension-log-panels">
      <ConsolePanel title="完整版客户端日志" description="考试模式、EXE 多浏览器会话与普通浏览器扩展均按启动 ID 分段上传脱敏运行日志，运行期间持续追加并在退出或封口时标记为完整；选择一条运行即可查看当前已收到的正文。">
        <p class="run-log-note">新客户端在考试模式、EXE 多浏览器与普通浏览器扩展模式下均支持运行期间分段上传日志，未完成收尾的记录会明确标注为接收中。点击日志可切换到对应运行。</p>
        <form class="extension-log-form filter-form" aria-label="完整日志筛选" @submit.prevent="submitFilters">
          <label for="extension-log-user">用户 ID<input id="extension-log-user" v-model.trim="draft.user" inputmode="numeric" placeholder="全部账号" /></label>
          <label for="extension-log-device">设备 ID<input id="extension-log-device" v-model.trim="draft.device" placeholder="完整设备 ID" /></label>
          <label for="extension-log-mode">运行方式
            <select id="extension-log-mode" v-model="draft.mode">
              <option value="">全部方式</option><option v-for="[key, text] in modes" :key="key" :value="key">{{ text }}</option>
            </select>
          </label>
          <label for="extension-log-launch">启动 ID<input id="extension-log-launch" v-model.trim="draft.launch" placeholder="完整启动 UUID" /></label>
          <label for="extension-log-aux-sn">辅助设备 SN<input id="extension-log-aux-sn" v-model.trim="draft.auxSn" maxlength="8" placeholder="8 位十六进制 SN" /></label>
          <div class="filter-actions">
            <a-button html-type="submit" data-action="filter" :disabled="!!filterError">筛选</a-button>
            <a-button data-action="clear-filter" :disabled="!hasFilter" :onClick="owned(clearFilters)">清除筛选</a-button>
          </div>
          <p v-if="filterError" class="hint" role="alert">{{ filterError }}</p>
        </form>
        <div class="run-log-toolbar">
          <a-button data-action="refresh-run-logs" :disabled="runLogReading" :loading="runLogReading" :onClick="owned(refreshRunLogs)">刷新完整日志</a-button>
          <span class="hint">按接收时间倒序排列，最新接收的运行日志优先。保留天数与容量沿用下方设置。</span>
        </div>
        <p v-if="runLogError" role="alert">{{ runLogError }}</p>
        <p v-if="runLogReading && !runLogs.length" role="status">正在读取完整客户端日志…</p>
        <p v-else-if="runLogLoaded && !runLogs.length && !runLogError" role="status">暂无客户端日志。考试模式、EXE 多浏览器与浏览器扩展会在运行期间分段上传脱敏日志，请稍后刷新。</p>
        <div v-if="runLogs.length" class="extension-log-table" tabindex="0" aria-label="完整客户端日志表格，可横向滚动">
          <table>
            <caption class="sr-only">完整客户端运行日志，最新接收的在前</caption>
            <thead><tr><th scope="col">接收时间</th><th scope="col">开始时间</th><th scope="col">用户</th><th scope="col">设备 ID</th><th scope="col">浏览器 UUID</th><th scope="col">辅助设备 SN</th><th scope="col">运行方式</th><th scope="col">启动 ID</th><th scope="col">客户端版本</th><th scope="col">日志大小</th><th scope="col">完整性</th><th scope="col">操作</th></tr></thead>
            <tbody>
              <tr v-for="entry in runLogs" :key="entry.id" :data-run-log-id="entry.id" :class="{ 'run-log-selected': expandedRunLogId === entry.id }">
                <td><time :datetime="entry.received_at">{{ displayTime(entry.received_at) }}</time></td>
                <td><time :datetime="entry.started_at">{{ displayTime(entry.started_at) }}</time></td>
                <td><UserEntityLink :user-id="entry.user_id" :username="entry.username" /></td>
                <td><DiagnosticIdentifier label="设备 ID" :value="entry.device_id" /></td>
                <td><code v-if="entry.browser_id" class="browser-uuid">{{ entry.browser_id }}</code><span v-else>—</span></td>
                <td><code v-if="entry.aux_device_sn" class="aux-device-sn" data-run-log-aux-sn>{{ entry.aux_device_sn }}</code><span v-else>—</span></td>
                <td>{{ modeLabel(entry.mode) }}</td>
                <td><DiagnosticIdentifier label="启动 ID" :value="entry.launch_id" /></td>
                <td>{{ entry.version }}</td>
                <td>{{ entry.lines }} 行 · {{ entry.bytes }} 字节</td>
                <td>{{ entry.in_progress ? (entry.truncated ? '接收中或未完成收尾（缓冲已截断）' : '接收中或未完成收尾（当前进度）') : (entry.truncated ? '已截断（仅保留缓冲内日志）' : '完整') }}</td>
                <td><a-button type="link" data-action="view-run-log" :aria-expanded="expandedRunLogId === entry.id" :onClick="owned(toggleRunLog, entry)">{{ expandedRunLogId === entry.id ? '收起完整日志' : '查看完整日志' }}</a-button></td>
              </tr>
            </tbody>
          </table>
        </div>
        <a-button v-if="runLogCursor" class="older-button" data-action="more-run-logs" :disabled="runLogReading" :onClick="owned(loadOlderRunLogs)">查看更多运行日志</a-button>
        <section v-if="expandedRunLogId !== null" ref="runLogDetail" class="run-log-detail" aria-label="完整客户端运行日志正文">
          <div class="run-log-detail-heading">
            <h3>本次运行完整日志</h3>
            <span class="hint" v-if="expandedSummary">{{ formatAdminUserIdentity(expandedSummary.username, expandedSummary.user_id) }} · {{ modeLabel(expandedSummary.mode) }}<template v-if="expandedSummary.aux_device_sn"> · 辅助设备 SN {{ expandedSummary.aux_device_sn }}</template> · {{ expandedSummary.lines }} 行 / {{ expandedSummary.bytes }} 字节 · 客户端 {{ expandedSummary.version }}</span>
          </div>
          <p v-if="runLogDetailError" role="alert">{{ runLogDetailError }} <a-button type="link" data-action="retry-run-log" :onClick="owned(retryRunLog)">重试读取</a-button></p>
          <p v-else-if="runLogDetailReading" role="status">正在读取本次完整客户端日志…</p>
          <template v-else-if="expandedRunLog">
            <p v-if="expandedRunLog.in_progress" role="status">该次运行的最终日志尚未确认完成，当前显示服务器收到的最后一份进度快照；客户端继续运行时会持续更新同一份日志。</p>
            <p v-if="expandedRunLog.truncated" role="alert">本次日志达到客户端内存缓冲上限，只保留了前面的部分。</p>
            <p v-if="runLogAttribution" class="run-log-attribution" :class="{ 'run-log-attribution-danger': runLogStats.crashes > 0 || runLogStats.errors > 0 }" data-run-log-attribution>
              <strong>退出归因：</strong>{{ runLogAttribution }}
            </p>
            <div class="run-log-viewer-bar" aria-label="日志正文筛查工具">
              <div class="run-log-stats" data-run-log-stats>
                <span class="stat-chip">共 {{ runLogStats.total }} 行</span>
                <span class="stat-chip" :class="{ 'stat-chip-danger': runLogStats.errors > 0 }">错误 {{ runLogStats.errors }}</span>
                <span class="stat-chip" :class="{ 'stat-chip-warn': runLogStats.warnings > 0 }">警告 {{ runLogStats.warnings }}</span>
                <span v-if="runLogStats.crashes > 0" class="stat-chip stat-chip-crash" data-run-log-crash-badge>检测到崩溃/闪退线索 {{ runLogStats.crashes }} 条</span>
              </div>
              <div class="run-log-viewer-controls">
                <select aria-label="按日志级别筛选" data-log-level-filter v-model="logLevelFilter">
                  <option value="all">全部日志</option>
                  <option value="error">仅错误与崩溃</option>
                  <option value="warn_error">警告与错误</option>
                  <option value="crash">仅崩溃与退出线索</option>
                </select>
                <input type="search" aria-label="按关键词筛选日志" data-log-keyword-filter v-model.trim="logKeyword" placeholder="筛选关键词（如 崩溃、搜题、快捷键）" />
                <a-button v-if="logViewFiltered" size="small" data-action="reset-log-view" :onClick="resetLogViewFilter">重置视图</a-button>
                <a-button size="small" data-action="copy-run-log" :onClick="copyRunLogText">复制日志</a-button>
                <a-button size="small" data-action="download-run-log" :onClick="downloadRunLogText">下载 .log</a-button>
              </div>
            </div>
            <p v-if="logViewFiltered" class="hint" data-run-log-filter-status>当前视图显示 {{ displayedRunLogLineCount }} / {{ runLogStats.total }} 行（筛选仅影响当前页面展示，不修改原始日志）。</p>
            <p v-if="copyNotice" class="hint" role="status">{{ copyNotice }}</p>
            <pre tabindex="0" aria-label="完整客户端运行日志正文" data-run-log-text>{{ displayedRunLogText }}</pre>
          </template>
        </section>
      </ConsolePanel>
      <ConsolePanel title="回传与保留设置" description="按账号、设备和启动区分。旧版日志文件和回执先计入总容量，脚本和多浏览器的完整日志共用剩余额度，超限时先清理最早收到的完整日志。">
        <p v-if="policyError" role="alert">{{ policyError }}</p>
        <p v-if="policyNotice && !policyDirty" role="status">{{ policyNotice }}</p>
        <p v-if="policyReading" role="status">正在读取保留设置…</p>
        <div v-else-if="!saved" class="filter-actions">
          <a-button :onClick="owned(loadPolicy)">重试读取设置</a-button>
          <a-button v-if="policyError" data-action="recover-default-policy" :onClick="owned(recoverDefaultPolicy)">使用默认策略重新配置</a-button>
        </div>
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
  </div>
</template>

<script setup>
import { computed, inject, nextTick, onBeforeUnmount, onMounted, reactive, ref, shallowRef, watch } from 'vue'
import { routeLocationKey } from 'vue-router'
import DiagnosticIdentifier from './DiagnosticIdentifier.vue'
import ConsolePageHeading from '@/components/ConsolePageHeading.vue'
import ConsolePanel from '@/components/ConsolePanel.vue'
import UserEntityLink from '@/components/UserEntityLink.vue'
import { getClientRunLog, getExtensionLogPolicy, listClientRunLogs, saveExtensionLogPolicy } from '@/api/ExtensionLogApi'
import { getCurrentUserLogoutEpoch, isAdminUser, useCurrentUserDisplay } from '@/utils/currentUser'
import { currentUserIdentity, useCurrentUserRequestScope } from '@/utils/currentUserScope'
import { formatAdminUserIdentity } from '@/utils/adminUserIdentity.mjs'

defineOptions({ name: 'ExtensionDiagnosticLogs' })

const modes = new Map(Object.entries({ extension: '普通浏览器扩展', native_browser: '原生浏览器运行', native_exam: '原生考试运行' }))
const modeLabel = mode => modes.get(mode) || '未标注'
const clock = new Intl.DateTimeFormat('zh-CN', { dateStyle: 'short', timeStyle: 'medium', timeZone: 'Asia/Shanghai', hour12: false })
function displayTime(value) {
  const date = new Date(value)
  return value && Number.isFinite(date.getTime()) ? clock.format(date) : '—'
}
const { currentUser } = useCurrentUserDisplay()
const logout = getCurrentUserLogoutEpoch()
const authorized = computed(() => getCurrentUserLogoutEpoch() === logout && Boolean(currentUserIdentity(currentUser.value)) &&
  isAdminUser(currentUser.value) && String(currentUser.value?.status || 'enabled') === 'enabled')
const runLogs = shallowRef([]), runLogCursor = ref(''), runLogReading = ref(false), runLogLoaded = ref(false), runLogError = ref('')
const expandedRunLogId = ref(null), expandedRunLog = shallowRef(null), runLogDetailReading = ref(false), runLogDetailError = ref('')
const runLogDetail = ref(null)
const logLevelFilter = ref('all'), logKeyword = ref(''), copyNotice = ref('')
const errorLinePattern = /\[(?:错误|error)\]|\[(?:进程崩溃|crash)\]/i
const warnLinePattern = /\[(?:警告|warn)\]/i
const crashLinePattern = /\[(?:进程崩溃|crash|客户端退出|client-exit)\]|未捕获异常|访问违例|targetCrashed|闪退|崩溃|异常退出|异常终止|提前退出/i
const rawRunLogLines = computed(() => {
  const text = expandedRunLog.value?.text
  if (typeof text !== 'string' || !text) return []
  const lines = text.split(/\r?\n/)
  if (lines.length && lines[lines.length - 1] === '') lines.pop()
  return lines
})
const runLogStats = computed(() => {
  let errors = 0, warnings = 0, crashes = 0
  for (const line of rawRunLogLines.value) {
    if (errorLinePattern.test(line)) errors += 1
    else if (warnLinePattern.test(line)) warnings += 1
    if (crashLinePattern.test(line)) crashes += 1
  }
  return { total: rawRunLogLines.value.length, errors, warnings, crashes }
})
const runLogAttribution = computed(() => {
  for (let i = rawRunLogLines.value.length - 1; i >= 0; i -= 1) {
    const match = /退出归因=([^，）\r\n]+)/.exec(rawRunLogLines.value[i])
    if (match && match[1]) return match[1].trim()
  }
  return ''
})
const logViewFiltered = computed(() => logLevelFilter.value !== 'all' || logKeyword.value.length > 0)
const filteredRunLogLines = computed(() => {
  const keyword = logKeyword.value.toLowerCase()
  const level = logLevelFilter.value
  return rawRunLogLines.value.filter(line => {
    if (level === 'error' && !errorLinePattern.test(line)) return false
    if (level === 'warn_error' && !errorLinePattern.test(line) && !warnLinePattern.test(line)) return false
    if (level === 'crash' && !crashLinePattern.test(line)) return false
    if (keyword && !line.toLowerCase().includes(keyword)) return false
    return true
  })
})
const displayedRunLogLineCount = computed(() => logViewFiltered.value ? filteredRunLogLines.value.length : rawRunLogLines.value.length)
const displayedRunLogText = computed(() => {
  const raw = expandedRunLog.value?.text || ''
  if (!logViewFiltered.value) return raw
  return filteredRunLogLines.value.length
    ? filteredRunLogLines.value.join('\n')
    : '（当前筛选条件下没有匹配的日志行）'
})
function resetLogViewFilter() {
  logLevelFilter.value = 'all'
  logKeyword.value = ''
  copyNotice.value = ''
}
async function copyRunLogText() {
  const text = displayedRunLogText.value
  if (!text) return
  try {
    if (navigator?.clipboard?.writeText) {
      await navigator.clipboard.writeText(text)
      copyNotice.value = '已复制当前显示的日志内容。'
      return
    }
  } catch { /* fallback below */ }
  copyNotice.value = '当前浏览器不支持剪贴板写入，请点击“下载 .log”或手动全选复制。'
}
function downloadRunLogText() {
  const text = displayedRunLogText.value
  if (!text || typeof Blob === 'undefined' || typeof URL === 'undefined' || typeof URL.createObjectURL !== 'function') return
  const meta = expandedSummary.value || expandedRunLog.value || {}
  const mode = String(meta.mode || 'client').replace(/[^a-z0-9_-]/gi, '')
  const launch = String(meta.launch_id || 'run').replace(/[^a-z0-9-]/gi, '').slice(0, 8)
  const blob = new Blob([text], { type: 'text/plain;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  try {
    const link = document.createElement('a')
    link.href = url
    link.download = `client-log-${mode}-${launch || 'run'}.log`
    document.body.appendChild(link)
    link.click()
    link.remove()
  } finally {
    URL.revokeObjectURL(url)
  }
}
let runLogRequest = 0, runLogDetailRequest = 0
const saved = shallowRef(null), policyRecoveryMode = ref(false), enabled = ref(false), days = ref(null), maxSize = ref(null), unit = ref('GB'), saving = ref(false), policyReading = ref(false)
const blankFilter = () => ({ user: '', device: '', launch: '', mode: '', auxSn: '' })
const draft = reactive(blankFilter()), applied = shallowRef({})
const uuid = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i
const auxSnPattern = /^[0-9a-f]{8}$/i
const filterError = computed(() => {
  if (draft.user && (!/^[1-9][0-9]*$/.test(draft.user) || Number(draft.user) > 2147483647)) return '用户 ID 必须是有效正整数。'
  if (draft.launch && !uuid.test(draft.launch)) return '启动 ID 必须是完整的 UUID。'
  if (draft.auxSn && !auxSnPattern.test(draft.auxSn)) return '辅助设备 SN 必须是 8 位十六进制芯片标识。'
  return ''
})
const hasFilter = computed(() => draft.user || draft.device || draft.launch || draft.mode || draft.auxSn || Object.keys(applied.value).length)
const expandedSummary = computed(() => runLogs.value.find(entry => entry.id === expandedRunLogId.value) || null)
const policyError = ref(''), policyNotice = ref(''), generation = ref(0)
const units = { KB: 1e3, MB: 1e6, GB: 1e9, TB: 1e12 }
const valid = (n, max) => Number.isSafeInteger(n) && n >= 0 && n <= max
const validLimits = (d, n, u) => valid(d, 106751) && Object.hasOwn(units, u) && valid(n, Number.MAX_SAFE_INTEGER) && n * units[u] < 2 ** 63
const policyDirty = computed(() => saved.value &&
  (policyRecoveryMode.value || enabled.value !== saved.value.enabled || days.value !== saved.value.retention_days || maxSize.value !== saved.value.max_size || unit.value !== saved.value.max_unit))
const canSave = computed(() => authorized.value && policyDirty.value && !saving.value && validLimits(days.value, maxSize.value, unit.value))
function clear() {
  generation.value++
  runLogRequest++
  runLogDetailRequest++
  runLogs.value = []; runLogCursor.value = ''; runLogReading.value = runLogLoaded.value = false; runLogError.value = ''
  expandedRunLogId.value = null; expandedRunLog.value = null; runLogDetailReading.value = false; runLogDetailError.value = ''
  resetLogViewFilter()
  Object.assign(draft, blankFilter()); applied.value = {}; enabled.value = false
  saved.value = days.value = maxSize.value = null; policyRecoveryMode.value = false; unit.value = 'GB'; saving.value = policyReading.value = false; policyError.value = policyNotice.value = ''
}
const scope = useCurrentUserRequestScope(currentUser, { clear, reset() {}, reload: () => openRunLogPanel() })
function capture() {
  const isOwner = scope.captureDataOwner(), version = generation.value
  return () => isOwner() && version === generation.value && authorized.value
}
function owned(fn, ...preset) {
  const isCurrent = capture()
  return (...args) => { if (isCurrent()) return fn(...preset, ...args) }
}
const route = inject(routeLocationKey, null)
function applyRouteQueryFilters() {
  const q = route?.query || {}
  const rawDevice = Array.isArray(q.device) ? q.device[0] : q.device
  const rawUser = Array.isArray(q.userId) ? q.userId[0] : q.userId
  const rawAuxSn = Array.isArray(q.aux_device_sn) ? q.aux_device_sn[0] : (Array.isArray(q.auxSn) ? q.auxSn[0] : (q.aux_device_sn || q.auxSn))
  const dev = String(rawDevice || '').trim()
  const uid = String(rawUser || '').trim()
  const auxSn = String(rawAuxSn || '').trim().toUpperCase()
  let changed = false
  if (dev) { draft.device = dev; changed = true }
  if (uid && /^[1-9][0-9]*$/.test(uid)) { draft.user = uid; changed = true }
  if (auxSn && auxSnPattern.test(auxSn)) { draft.auxSn = auxSn; changed = true }
  if (changed && !filterError.value) {
    applied.value = {
      ...(draft.user && { user_id: Number(draft.user) }),
      ...(draft.device && { device_id: draft.device }),
      ...(draft.auxSn && { aux_device_sn: draft.auxSn.toUpperCase() }),
    }
  }
}
function openRunLogPanel() { if (authorized.value) { applyRouteQueryFilters(); loadRunLogs(false); loadPolicy() } }
onMounted(openRunLogPanel)
// Identity and role transitions are already owned by the shared scope. Only
// a status-only change (e.g. enabled → banned) needs its own invalidation.
watch(currentUser, (next, previous) => {
  if (currentUserIdentity(next) !== currentUserIdentity(previous) || isAdminUser(next) !== isAdminUser(previous) ||
      (next?.status || 'enabled') === (previous?.status || 'enabled')) return
  clear(); openRunLogPanel()
}, { flush: 'sync' })
onBeforeUnmount(clear)

function collapseRunLog() {
  runLogDetailRequest++
  expandedRunLogId.value = null; expandedRunLog.value = null; runLogDetailError.value = ''; runLogDetailReading.value = false
  resetLogViewFilter()
}
async function showRunLog(entry) {
  if (!authorized.value || !entry?.id) return
  const live = capture()
  resetLogViewFilter()
  expandedRunLogId.value = entry.id; expandedRunLog.value = null; runLogDetailError.value = ''
  const ticket = ++runLogDetailRequest
  runLogDetailReading.value = true
  try {
    const result = await getClientRunLog(entry.id)
    if (!live() || ticket !== runLogDetailRequest || expandedRunLogId.value !== entry.id) return
    if (result?.status !== 200 || typeof result.data?.text !== 'string') throw new Error()
    expandedRunLog.value = result.data
    await nextTick()
    if (runLogDetail.value?.scrollIntoView) runLogDetail.value.scrollIntoView({ block: 'nearest' })
  } catch {
    if (live() && ticket === runLogDetailRequest && expandedRunLogId.value === entry.id) {
      runLogDetailError.value = '完整客户端日志读取失败，请重试。'
    }
  } finally {
    if (live() && ticket === runLogDetailRequest) runLogDetailReading.value = false
  }
}
function toggleRunLog(entry) {
  if (expandedRunLogId.value === entry.id && !runLogDetailError.value) collapseRunLog()
  else void showRunLog(entry)
}
function retryRunLog() {
  const entry = expandedSummary.value
  if (entry) void showRunLog(entry)
}
async function loadRunLogs(append) {
  if (!authorized.value || !scope.canLoadForCurrentUser() || (append && !runLogCursor.value)) return
  const live = capture()
  const request = ++runLogRequest
  runLogReading.value = true
  runLogError.value = ''
  try {
    const result = await listClientRunLogs(applied.value, append ? runLogCursor.value : '')
    if (!live() || request !== runLogRequest) return
    if (result?.status !== 200 || !Array.isArray(result.data?.entries)) throw new Error()
    runLogs.value = append ? [...runLogs.value, ...result.data.entries] : result.data.entries
    runLogCursor.value = result.data.next_cursor || ''; runLogLoaded.value = true
    if (!append) {
      collapseRunLog()
      if (runLogs.value.length) void showRunLog(runLogs.value[0])
    }
  } catch {
    if (live() && request === runLogRequest) runLogError.value = '完整客户端日志读取失败，请刷新后重试。'
  } finally { if (live() && request === runLogRequest) runLogReading.value = false }
}
const refreshRunLogs = () => loadRunLogs(false)
const loadOlderRunLogs = () => loadRunLogs(true)
function refreshLogs() { loadRunLogs(false); loadPolicy() }
function applyFilter() {
  if (!authorized.value || filterError.value) return
  applied.value = {
    ...(draft.user && { user_id: Number(draft.user) }),
    ...(draft.device && { device_id: draft.device }),
    ...(draft.launch && { launch_id: draft.launch }),
    ...(draft.mode && { mode: draft.mode }),
    ...(draft.auxSn && { aux_device_sn: draft.auxSn.toUpperCase() }),
  }
  runLogRequest++
  runLogs.value = []; runLogCursor.value = ''; runLogLoaded.value = false; runLogError.value = ''
  collapseRunLog()
  void loadRunLogs(false)
}
const submitFilters = computed(() => owned(applyFilter))
function clearFilters() { Object.assign(draft, blankFilter()); applyFilter() }

function recoverDefaultPolicy() {
  if (!authorized.value || policyReading.value || saving.value) return
  policyError.value = ''
  policyNotice.value = ''
  policyRecoveryMode.value = true
  saved.value = { enabled: true, retention_days: 7, max_size: 10, max_unit: 'GB' }
  enabled.value = true
  days.value = 7
  maxSize.value = 10
  unit.value = 'GB'
}
function setPolicy(value) {
  const hasExplicitUnit = value && (Object.hasOwn(value, 'max_size') || Object.hasOwn(value, 'max_unit'))
  const legacy = !hasExplicitUnit && value && Object.hasOwn(value, 'max_gb')
  const size = legacy ? value.max_gb : value?.max_size
  const name = legacy ? 'GB' : (typeof value?.max_unit === 'string' ? value.max_unit.trim().toUpperCase() : value?.max_unit)
  if (typeof value?.enabled !== 'boolean' || !validLimits(value.retention_days, size, name)) throw new Error()
  policyRecoveryMode.value = false
  saved.value = { ...value, max_size: size, max_unit: name }
  enabled.value = value.enabled; days.value = value.retention_days; maxSize.value = size; unit.value = name
}
async function loadPolicy() {
  if (!authorized.value || !scope.canLoadForCurrentUser() || policyReading.value || saving.value || policyDirty.value) return
  const live = capture()
  // 刷新期间可以继续编辑或保存。保存成功后表单重新变为干净，但基准已变。
  const baseline = saved.value
  const canApply = () => live() && saved.value === baseline && !saving.value && !policyDirty.value
  policyReading.value = true; policyError.value = policyNotice.value = ''
  try {
    const result = await getExtensionLogPolicy()
    if (!canApply()) return
    if (result?.status !== 200) throw new Error()
    setPolicy(result.data)
  } catch { if (canApply()) policyError.value = '保留设置读取失败，请重试。' }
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
  } catch { if (live()) policyError.value = '无法确认保留设置是否已完全应用，请刷新页面后核实。' }
  finally { if (live()) saving.value = false }
}))
</script>

<style scoped>
.extension-log-panels { display: grid; grid-template-columns: minmax(0, 1fr); gap: 1rem; }
.run-log-note { margin: 0 0 1rem; color: var(--console-muted); line-height: 1.6; }
.run-log-toolbar { display: flex; flex-wrap: wrap; align-items: center; gap: .6rem 1rem; margin-bottom: .8rem; }
.run-log-toolbar .hint { flex: 1 1 20rem; color: var(--console-muted); }
.run-log-detail { margin-top: 1rem; padding-top: .9rem; border-top: 1px solid var(--console-border, #d9d9d9); }
.run-log-detail-heading { display: flex; flex-wrap: wrap; align-items: baseline; gap: .4rem 1rem; margin-bottom: .6rem; }
.run-log-detail-heading h3 { margin: 0; font-size: 1rem; }
.run-log-detail-heading .hint { color: var(--console-muted); }
.run-log-attribution { margin: .4rem 0; padding: .45rem .7rem; border-radius: .45rem; font-size: 13px; background: var(--surface-subtle, #f6f8fa); border: 1px solid var(--console-border, #d9d9d9); color: var(--console-text); }
.run-log-attribution-danger { background: #fff2f0; border-color: #ffccc7; color: #a8071a; }
.run-log-viewer-bar { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: .5rem .75rem; margin: .45rem 0; }
.run-log-stats { display: flex; flex-wrap: wrap; align-items: center; gap: .4rem; }
.stat-chip { display: inline-flex; align-items: center; padding: .15rem .55rem; border-radius: 999px; font-size: 12px; background: var(--surface-subtle, #f5f5f5); color: var(--text-muted, #555); border: 1px solid var(--console-border, #d9d9d9); }
.stat-chip-warn { background: #fffbe6; color: #ad6800; border-color: #ffe58f; }
.stat-chip-danger { background: #fff2f0; color: #cf1322; border-color: #ffccc7; font-weight: 600; }
.stat-chip-crash { background: #cf1322; color: #fff; border-color: #cf1322; font-weight: 600; }
.run-log-viewer-controls { display: flex; flex-wrap: wrap; align-items: center; gap: .4rem; }
.run-log-viewer-controls select, .run-log-viewer-controls input { color: var(--text); background: var(--surface); border: 1px solid var(--control-border); border-radius: var(--radius-control); padding: .28rem .5rem; font-size: 12px; }
.run-log-viewer-controls input { min-width: 14rem; }
.run-log-detail pre {
  margin: .35rem 0 0; padding: .85rem; max-height: 70vh; overflow: auto; white-space: pre; tab-size: 2;
  color: var(--console-text); background: var(--console-canvas); border: 1px solid var(--console-border, #d9d9d9);
  border-radius: .5rem; font: 12px/1.5 ui-monospace, SFMono-Regular, Consolas, monospace;
}
.extension-log-table { overflow: auto; border: 1px solid var(--border); border-radius: 10px; scrollbar-width: thin; }
.extension-log-table table { width: 100%; border-collapse: collapse; text-align: left; }
.extension-log-table th { background: var(--table-header); color: var(--text-muted); font-size: 13px; font-weight: 600; }
.extension-log-table th, .extension-log-table td { padding: .7rem .65rem; white-space: nowrap; border-bottom: 1px solid var(--console-border, #d9d9d9); }
.extension-log-table tr:last-child td { border-bottom: 0; }
.extension-log-table tr.run-log-selected { background: var(--surface-subtle); box-shadow: inset 3px 0 var(--primary); }
.extension-log-table time { display: block; width: 11ch; white-space: normal; line-height: 1.45; }
.browser-uuid, .aux-device-sn { font: 12px/1.45 ui-monospace, SFMono-Regular, Consolas, monospace; }
.aux-device-sn { padding: 2px 6px; border-radius: 4px; background: var(--surface-subtle, #f5f5f5); border: 1px solid var(--border); }
.extension-log-form { display: flex; flex-wrap: wrap; align-items: end; gap: .7rem 1rem; }
.extension-log-form label { display: grid; grid-template-columns: minmax(0, 1fr); max-width: 100%; gap: .25rem; }
.extension-log-form input:not([type="checkbox"]), .extension-log-form select { min-width: 0; max-width: 100%; }
.extension-log-form input, .extension-log-form select { color: var(--text); background: var(--surface); border: 1px solid var(--control-border); border-radius: var(--radius-control); padding: .4rem .55rem; }
.extension-log-form .upload-toggle { display: flex; align-items: center; gap: .5rem; }
.filter-form { margin-bottom: 1rem; }
.hint { flex-basis: 100%; margin: 0; color: var(--text-muted); font-size: 13px; }
.hint[role="alert"] { color: var(--danger-fg); }
.filter-form label { flex: 1 1 9rem; min-width: 0; }
.filter-actions { display: flex; gap: .5rem; flex-wrap: wrap; }
@media (max-width: 560px) {
  .filter-form label { flex-basis: 100%; }
}
.older-button { margin-top: .75rem; }
.sr-only { position: absolute; width: 1px; height: 1px; overflow: hidden; clip-path: inset(50%); }
</style>
