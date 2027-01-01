<template>
  <section class="exam-consent" aria-label="考试诊断回传">
    <div class="exam-consent__heading">
      <h3>考试诊断回传</h3>
      <p>按新协议创建的脚本在启动时自动回传一条授权同步记录。停用脚本或撤销运行授权后停止回传。</p>
      <p>下方仅管理旧版客户端单独签署且仍有效的设备同意。撤回不会解绑设备、结束租约、删除历史日志或修改脚本签收记录。</p>
    </div>
    <form class="consent-filter" aria-label="考试诊断同意筛选" @submit.prevent="submitQuery">
      <label for="exam-diagnostic-consent-user">用户 ID
        <input id="exam-diagnostic-consent-user" v-model.trim="userIdInput" data-exam-consent-user-id
          maxlength="10" inputmode="numeric" placeholder="留空查询全部账号" :disabled="busy" :aria-invalid="Boolean(filterError)" />
      </label>
      <a-button
        ref="readButton"
        data-exam-consent-read
        html-type="submit"
        :loading="phase === 'loading'"
        :disabled="!canLoad() || busy || Boolean(filterError)"
      >{{ phase === 'idle' ? '查看同意记录' : '刷新同意记录' }}</a-button>
    </form>
    <p v-if="filterError" class="consent-hint" role="alert">{{ filterError }}</p>

    <a-alert v-if="notice" :type="notice.type" :message="notice.message" show-icon class="consent-alert" />
    <a-alert v-if="phase === 'error'" type="error" message="未能读取当前考试诊断同意，请刷新重试。" show-icon class="consent-alert" />
    <p v-if="phase === 'idle'" class="consent-hint">点击「查看同意记录」开始查询；可按用户 ID 筛选。</p>
    <p v-else-if="phase === 'loading'" class="consent-hint" role="status">正在读取当前考试诊断同意…</p>
    <template v-else-if="phase === 'ready'">
      <p class="consent-hint">查询范围：{{ appliedUserId ? formatAdminUserIdentity(items.find(item => item.userId === appliedUserId)?.username, appliedUserId) : '全部账号' }}</p>
      <p v-if="!items.length" class="consent-hint">暂无可撤回的考试诊断同意。</p>
      <ul v-else class="consent-list" aria-label="当前有效的考试诊断同意">
        <li v-for="item in items" :key="item.consentRef" class="consent-row">
          <span>{{ formatAdminUserIdentity(item.username, item.userId) }} · 设备 ID <code>{{ item.deviceId }}</code> · 协议 {{ item.version }} · 同意于
            <time :datetime="item.acceptedAt">{{ formatDeviceUsageTime(item.acceptedAt) }}</time></span>
          <a-button data-exam-consent-choose danger size="small" :disabled="Boolean(target) || busy || queryChanged"
            :aria-label="`撤回同意：${formatAdminUserIdentity(item.username, item.userId)}，设备 ID ${item.deviceId}`"
            @click="askToWithdraw(item, $event)">撤回同意</a-button>
        </li>
      </ul>
      <nav v-if="offset || more" class="consent-filter" aria-label="考试诊断同意分页">
        <a-button v-if="offset" data-exam-consent-previous :disabled="busy || queryChanged"
          @click="turnPage(-1)">上一页</a-button>
        <span>第 {{ offset / PAGE_SIZE + 1 }} 页</span>
        <a-button v-if="more" data-exam-consent-next :disabled="busy || queryChanged"
          @click="turnPage(1)">下一页</a-button>
      </nav>
    </template>

    <section v-if="target" class="consent-confirm" role="group" aria-label="确认撤回考试诊断同意">
      <p id="exam-consent-confirm-description">撤回 {{ formatAdminUserIdentity(target.username, target.userId) }}、设备 ID <code>{{ target.deviceId }}</code> 对协议 {{ target.version }}
        于 {{ formatDeviceUsageTime(target.acceptedAt) }} 作出的同意？撤回停止后续诊断回传，不影响设备绑定、租约或已有日志。</p>
      <a-space>
        <a-button ref="cancelButton" data-exam-consent-cancel aria-describedby="exam-consent-confirm-description"
          :disabled="withdrawing" @click="cancelWithdrawal">取消</a-button>
        <a-button data-exam-consent-confirm aria-describedby="exam-consent-confirm-description" type="primary" danger :loading="withdrawing"
          :disabled="withdrawing" @click="confirmWithdrawal">确认撤回</a-button>
      </a-space>
    </section>
  </section>
</template>

<script setup>
import { computed, nextTick, ref, watch } from 'vue'
import { listExamDiagnosticConsents, withdrawExamDiagnosticConsent } from '@/api/ExamDiagnosticConsentApi'
import { getCurrentSessionRevision, getCurrentUserLogoutEpoch, isAdminUser, useCurrentSessionRevision, useCurrentUserDisplay } from '@/utils/currentUser'
import { useCurrentUserRequestScope } from '@/utils/currentUserScope'
import { formatDeviceUsageTime } from '@/utils/myDevicesHelpers.mjs'
import { formatAdminUserIdentity } from '@/utils/adminUserIdentity.mjs'

const emit = defineEmits(['withdrawn'])
const props = defineProps({ adminRequest: { type: Function, required: true } })
const PAGE_SIZE = 25
const MAX_USER_ID = 2147483647
const DEVICE_ID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i
const phase = ref('idle')
const items = ref([])
const more = ref(false)
const offset = ref(0)
const userIdInput = ref('')
const appliedUserId = ref(null)
const target = ref(null)
const withdrawing = ref(false)
const notice = ref(null)
const readButton = ref(null)
const cancelButton = ref(null)
const filterError = computed(() => userIdInput.value &&
  (!/^[1-9][0-9]*$/.test(userIdInput.value) || Number(userIdInput.value) > MAX_USER_ID) ? '请输入有效的用户 ID。' : '')
const queryChanged = computed(() => userIdInput.value !== String(appliedUserId.value ?? ''))
const busy = computed(() => phase.value === 'loading' || withdrawing.value)
let restoreFocus = null
let pending = null

const { currentUser } = useCurrentUserDisplay()
const mountedLogoutEpoch = getCurrentUserLogoutEpoch()
const sessionRevision = useCurrentSessionRevision()
const scope = useCurrentUserRequestScope(currentUser, { clear, reset: () => {}, reload: () => {} })
const canLoad = () => scope.canLoadForCurrentUser() && getCurrentUserLogoutEpoch() === mountedLogoutEpoch &&
  sessionRevision.value === getCurrentSessionRevision() &&
  isAdminUser(currentUser.value) && (currentUser.value?.status || 'enabled') === 'enabled'
const capture = () => {
  const owned = scope.captureDataOwner()
  const revision = sessionRevision.value
  return () => owned() && revision === sessionRevision.value && canLoad()
}
watch(sessionRevision, clear, { flush: 'sync' })
watch(userIdInput, cancelWithdrawal, { flush: 'sync' })

function clear() {
  pending?.abort()
  pending = null
  restoreFocus = null
  phase.value = 'idle'
  items.value = []
  more.value = false
  offset.value = 0
  userIdInput.value = ''
  appliedUserId.value = null
  target.value = null
  withdrawing.value = false
  notice.value = null
}

function decodeList(data, userId) {
  if (!Array.isArray(data?.items) || typeof data.more !== 'boolean' || data.items.length > PAGE_SIZE) return null
  const refs = new Set()
  const current = []
  for (const item of data.items) {
    const { consentRef, version, acceptedAt, epoch, userId: itemUserId, username, deviceId } = item || {}
    if (typeof consentRef !== 'string' || !/^[A-Za-z0-9._~-]{1,512}$/.test(consentRef) || refs.has(consentRef)
      || typeof version !== 'string' || !/^[A-Za-z0-9._-]{1,48}$/.test(version)
      || typeof acceptedAt !== 'string' || !/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{1,9})?(?:Z|[+-]\d{2}:\d{2})$/.test(acceptedAt)
      || !Number.isFinite(Date.parse(acceptedAt)) || !Number.isSafeInteger(epoch) || epoch < 0
      || !Number.isInteger(itemUserId) || itemUserId <= 0 || itemUserId > MAX_USER_ID || (userId != null && itemUserId !== userId)
      || typeof deviceId !== 'string' || !DEVICE_ID.test(deviceId)
      || (username !== undefined && typeof username !== 'string')) continue
    refs.add(consentRef)
    current.push({ consentRef, version, acceptedAt, epoch, userId: itemUserId, username: username || '', deviceId })
  }
  // Never disguise a non-empty payload of entirely malformed rows as an empty list.
  if (data.items.length > 0 && current.length === 0) return null
  return current
}

function submitQuery() {
  if (!canLoad() || busy.value || filterError.value) return
  const userId = userIdInput.value ? Number(userIdInput.value) : null
  void load(userId, queryChanged.value ? 0 : offset.value)
}

function turnPage(direction) {
  if (phase.value !== 'ready' || queryChanged.value || (direction > 0 ? !more.value : !offset.value)) return
  void load(appliedUserId.value, offset.value + direction * PAGE_SIZE)
}

async function load(userId, pageOffset, keepNotice = false) {
  if (!canLoad() || pending) return
  const owned = capture()
  const controller = new AbortController()
  pending = controller
  if (!keepNotice) notice.value = null
  cancelWithdrawal()
  phase.value = 'loading'
  items.value = []
  more.value = false
  try {
    const params = { limit: PAGE_SIZE, offset: pageOffset, ...(userId == null ? {} : { userId }) }
    const response = await props.adminRequest(() => listExamDiagnosticConsents(params, controller.signal))
    if (!owned() || pending !== controller) return
    const rows = response?.status === 200 ? decodeList(response.data, userId) : null
    if (!rows) {
      phase.value = 'error'
      return
    }
    items.value = rows
    more.value = response.data.more
    offset.value = pageOffset
    appliedUserId.value = userId
    phase.value = 'ready'
  } catch {
    if (owned() && pending === controller) phase.value = 'error'
  } finally {
    if (pending === controller) pending = null
  }
}

function askToWithdraw(item, event) {
  if (!canLoad() || pending || target.value || phase.value !== 'ready' || queryChanged.value || !items.value.includes(item)) return
  const owned = capture()
  restoreFocus = event?.currentTarget ?? null
  notice.value = null
  target.value = item
  void nextTick(() => {
    if (owned() && target.value === item) cancelButton.value?.$el?.focus()
  })
}

function cancelWithdrawal() {
  if (withdrawing.value) return
  const previous = restoreFocus
  restoreFocus = null
  target.value = null
  if (!previous) return
  const owned = capture()
  void nextTick(() => { if (owned() && !target.value && previous.isConnected) previous.focus() })
}

async function confirmWithdrawal() {
  const item = target.value
  if (!canLoad() || pending || !item || phase.value !== 'ready' || queryChanged.value || !items.value.includes(item)) return
  const owned = capture()
  const controller = new AbortController()
  pending = controller
  withdrawing.value = true
  notice.value = null
  let refresh = false
  try {
    const response = await props.adminRequest(() => withdrawExamDiagnosticConsent(item.consentRef, item.epoch, controller.signal))
    if (!owned() || pending !== controller) return
    if (response?.status === 204) {
      notice.value = { type: 'success', message: '已撤回这一条考试诊断同意。' }
      refresh = true
      emit('withdrawn')
    } else if (response?.status === 409 || response?.status === 404) {
      notice.value = { type: 'warning', message: '记录状态已变化。请核对刷新后的列表，再决定是否撤回。' }
      refresh = true
    } else {
      notice.value = { type: 'error', message: '未能确认撤回结果。请先刷新同意记录，再决定是否重试。' }
    }
  } catch {
    if (owned() && pending === controller) {
      notice.value = { type: 'error', message: '未能确认撤回结果。请先刷新同意记录，再决定是否重试。' }
    }
  } finally {
    if (owned() && pending === controller) {
      pending = null
      withdrawing.value = false
      restoreFocus = null
      target.value = null
      // On an uncertain outcome, do not leave a clickable stale confirmation/epoch.
      phase.value = 'idle'
      items.value = []
      more.value = false
    }
  }
  if (refresh && owned()) await load(appliedUserId.value, offset.value, true)
  void nextTick(() => { if (owned() && !pending) readButton.value?.$el?.focus() })
}
</script>

<style scoped>
.exam-consent { margin-top: 24px; padding-top: 16px; border-top: 1px solid var(--console-border); }
.exam-consent__heading { margin-bottom: 12px; }
.exam-consent__heading h3 { margin: 0 0 4px; color: var(--console-text); }
.exam-consent__heading p { margin: 0; color: var(--console-muted); }
.consent-filter { display: flex; align-items: center; flex-wrap: wrap; gap: 8px 16px; margin-bottom: 12px; }
.consent-filter input { color: var(--console-text); background: var(--console-surface); border: 1px solid var(--console-border); border-radius: 6px; padding: 5px 8px; }
.consent-alert { margin-bottom: 12px; }
.consent-list { list-style: none; padding: 0; margin: 0; }
.consent-row { display: flex; justify-content: space-between; align-items: center; gap: 8px 16px; flex-wrap: wrap; padding: 12px 0; }
.consent-row + .consent-row { border-top: 1px solid var(--console-border); }
.consent-row code, .consent-confirm code { overflow-wrap: anywhere; }
.consent-hint { color: var(--console-muted); margin: 8px 0; }
.consent-confirm { margin-top: 12px; padding-top: 12px; border-top: 1px solid var(--console-border); }
</style>
