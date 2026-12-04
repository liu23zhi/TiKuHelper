<template>
  <section class="exam-consent" aria-label="考试诊断回传">
    <div class="exam-consent__heading">
      <div>
        <h3>考试诊断回传</h3>
        <p>仅显示当前管理员账号在当前协议下仍有效的考试诊断同意，即使考试会话已经结束也可撤回。撤回不会解绑设备、结束租约或删除历史日志。</p>
      </div>
      <a-button
        ref="readButton"
        data-exam-consent-read
        :loading="phase === 'loading'"
        :disabled="!canLoad() || phase === 'loading' || withdrawing"
        @click="load()"
      >{{ phase === 'idle' ? '查看同意记录' : '刷新同意记录' }}</a-button>
    </div>

    <a-alert v-if="notice" :type="notice.type" :message="notice.message" show-icon class="consent-alert" />
    <a-alert v-if="phase === 'error'" type="error" message="未能读取当前考试诊断同意，请刷新重试。" show-icon class="consent-alert" />
    <p v-if="phase === 'idle'" class="consent-hint">点击「查看同意记录」读取当前账号的有效同意。</p>
    <p v-else-if="phase === 'loading'" class="consent-hint" role="status">正在读取当前考试诊断同意…</p>
    <template v-else-if="phase === 'ready'">
      <p v-if="!items.length" class="consent-hint">暂无可撤回的考试诊断同意。</p>
      <ul v-else class="consent-list" aria-label="当前有效的考试诊断同意">
        <li v-for="item in items" :key="item.consentRef" class="consent-row">
          <span>协议 {{ item.version }} · 同意于 <time :datetime="item.acceptedAt">{{ formatDeviceUsageTime(item.acceptedAt) }}</time></span>
          <a-button data-exam-consent-choose danger size="small" :disabled="Boolean(target) || withdrawing"
            @click="askToWithdraw(item, $event)">撤回同意</a-button>
        </li>
      </ul>
      <p v-if="more" class="consent-hint">仅显示部分有效同意。撤回后会刷新列表，可能显示其他记录。</p>
    </template>

    <section v-if="target" class="consent-confirm" role="group" aria-label="确认撤回考试诊断同意">
      <p>撤回协议 {{ target.version }} 中于 {{ formatDeviceUsageTime(target.acceptedAt) }} 作出的这一条同意？撤回停止后续诊断回传，不影响设备绑定或已有日志。</p>
      <a-space>
        <a-button data-exam-consent-cancel :disabled="withdrawing" @click="cancelWithdrawal">取消</a-button>
        <a-button ref="confirmButton" data-exam-consent-confirm type="primary" danger :loading="withdrawing"
          :disabled="withdrawing" @click="confirmWithdrawal">确认撤回</a-button>
      </a-space>
    </section>
  </section>
</template>

<script setup>
import { nextTick, ref } from 'vue'
import { listExamDiagnosticConsents, withdrawExamDiagnosticConsent } from '@/api/ExamDiagnosticConsentApi'
import { getCurrentUserLogoutEpoch, useCurrentUserDisplay } from '@/utils/currentUser'
import { useCurrentUserRequestScope } from '@/utils/currentUserScope'
import { formatDeviceUsageTime } from '@/utils/myDevicesHelpers.mjs'

const emit = defineEmits(['withdrawn'])
const phase = ref('idle')
const items = ref([])
const more = ref(false)
const target = ref(null)
const withdrawing = ref(false)
const notice = ref(null)
const readButton = ref(null)
const confirmButton = ref(null)
let restoreFocus = null
let pending = null

const { currentUser } = useCurrentUserDisplay()
const mountedLogoutEpoch = getCurrentUserLogoutEpoch()
const scope = useCurrentUserRequestScope(currentUser, { clear, reset: () => {}, reload: () => {} })
const canLoad = () => scope.canLoadForCurrentUser() && getCurrentUserLogoutEpoch() === mountedLogoutEpoch

function clear() {
  pending?.abort()
  pending = null
  restoreFocus = null
  phase.value = 'idle'
  items.value = []
  more.value = false
  target.value = null
  withdrawing.value = false
  notice.value = null
}

function decodeList(data) {
  if (!Array.isArray(data?.items) || typeof data.more !== 'boolean' || data.items.length > 200) return null
  const refs = new Set()
  const current = []
  for (const item of data.items) {
    const { consentRef, version, acceptedAt, epoch } = item || {}
    if (typeof consentRef !== 'string' || !/^[A-Za-z0-9._~-]{1,512}$/.test(consentRef) || refs.has(consentRef)
      || typeof version !== 'string' || !/^[A-Za-z0-9._-]{1,48}$/.test(version)
      || typeof acceptedAt !== 'string' || !/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d{1,9})?(?:Z|[+-]\d{2}:\d{2})$/.test(acceptedAt)
      || !Number.isFinite(Date.parse(acceptedAt)) || !Number.isSafeInteger(epoch) || epoch < 0) return null
    refs.add(consentRef)
    current.push({ consentRef, version, acceptedAt, epoch })
  }
  return current
}

async function load(keepNotice = false) {
  if (!canLoad() || pending) return
  const owned = scope.captureDataOwner()
  const controller = new AbortController()
  pending = controller
  if (!keepNotice) notice.value = null
  cancelWithdrawal()
  phase.value = 'loading'
  items.value = []
  more.value = false
  try {
    const response = await listExamDiagnosticConsents(controller.signal)
    if (!owned() || pending !== controller) return
    const rows = response.status === 200 ? decodeList(response.data) : null
    if (!rows) {
      phase.value = 'error'
      return
    }
    items.value = rows
    more.value = response.data.more
    phase.value = 'ready'
  } catch {
    if (owned() && pending === controller) phase.value = 'error'
  } finally {
    if (pending === controller) pending = null
  }
}

function askToWithdraw(item, event) {
  if (!canLoad() || pending || target.value || phase.value !== 'ready' || !items.value.includes(item)) return
  const owned = scope.captureDataOwner()
  restoreFocus = event?.currentTarget ?? null
  notice.value = null
  target.value = item
  void nextTick(() => {
    if (owned() && target.value === item) confirmButton.value?.$el?.focus()
  })
}

function cancelWithdrawal() {
  if (withdrawing.value) return
  const previous = restoreFocus
  restoreFocus = null
  target.value = null
  if (!previous) return
  const owned = scope.captureDataOwner()
  void nextTick(() => { if (owned() && !target.value && previous.isConnected) previous.focus() })
}

async function confirmWithdrawal() {
  const item = target.value
  if (!canLoad() || pending || !item || phase.value !== 'ready' || !items.value.includes(item)) return
  const owned = scope.captureDataOwner()
  const controller = new AbortController()
  pending = controller
  withdrawing.value = true
  notice.value = null
  let refresh = false
  try {
    const response = await withdrawExamDiagnosticConsent(item.consentRef, item.epoch, controller.signal)
    if (!owned() || pending !== controller) return
    if (response.status === 204) {
      notice.value = { type: 'success', message: '已撤回这一条考试诊断同意。' }
      refresh = true
      emit('withdrawn')
    } else if (response.status === 409 || response.status === 404) {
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
  if (refresh && owned()) await load(true)
  void nextTick(() => { if (owned() && !pending) readButton.value?.$el?.focus() })
}
</script>

<style scoped>
.exam-consent { margin-top: 24px; padding-top: 16px; border-top: 1px solid var(--console-border); }
.exam-consent__heading { display: flex; align-items: start; justify-content: space-between; gap: 12px 16px; flex-wrap: wrap; margin-bottom: 12px; }
.exam-consent__heading > div { flex: 1 1 28rem; }
.exam-consent__heading h3 { margin: 0 0 4px; color: var(--console-text); }
.exam-consent__heading p { margin: 0; color: var(--console-muted); }
.consent-alert { margin-bottom: 12px; }
.consent-list { list-style: none; padding: 0; margin: 0; }
.consent-row { display: flex; justify-content: space-between; align-items: center; gap: 8px 16px; flex-wrap: wrap; padding: 12px 0; }
.consent-row + .consent-row { border-top: 1px solid var(--console-border); }
.consent-hint { color: var(--console-muted); margin: 8px 0; }
.consent-confirm { margin-top: 12px; padding-top: 12px; border-top: 1px solid var(--console-border); }
</style>
