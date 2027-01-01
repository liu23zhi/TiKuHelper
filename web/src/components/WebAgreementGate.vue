<template>
  <slot v-if="!scope || phase === 'clear'" />
  <div v-else class="web-agreement-overlay">
    <section
      ref="dialog" role="dialog" aria-modal="true" :aria-labelledby="titleId" tabindex="-1"
      class="web-agreement-dialog" data-web-agreement @keydown.tab="trapTab"
    >
      <h1 :id="titleId">用户协议</h1>
      <p v-if="phase === 'loading'" role="status">正在读取当前用户协议…</p>
      <template v-else-if="phase === 'error'">
        <p role="alert">{{ feedback }}</p>
        <button type="button" data-web-agreement-retry @click="check()">重试读取协议</button>
        <router-link v-if="networkRestricted" to="/admin-login">管理员登录</router-link>
      </template>
      <template v-else-if="phase === 'session-changed'">
        <p role="alert">当前登录状态已变化，请重新登录后继续。</p>
        <button type="button" @click="returnToLogin()">重新登录</button>
      </template>
      <template v-else-if="agreement">
        <p v-if="feedback" role="status">{{ feedback }}</p>
        <p><strong>版本 {{ agreement.version }}</strong><template v-if="agreement.summary"> · {{ agreement.summary }}</template></p>
        <pre :key="agreement.content_hash" tabindex="0" aria-label="已发布用户协议正文">{{ agreement.body }}</pre>
        <p v-if="scope === 'browser'">此处的同意仅记录在当前浏览器。登录后需为当前账号确认；如不同意，请关闭页面。</p>
        <p v-else>请为当前账号确认此版本。若不同意，请关闭页面。</p>
        <button type="button" data-web-agreement-accept :disabled="phase === 'saving'" @click="agree">
          {{ phase === 'saving' ? '正在记录同意…' : '同意并继续' }}
        </button>
      </template>
    </section>
  </div>
</template>

<script setup>
import { computed, onBeforeUnmount, onMounted, provide, readonly, ref, shallowRef, useId, watch } from 'vue'
import { useRouter } from 'vue-router'
import { isWebAgreementRelease, readWebAgreementAccountConsent, requestWebAgreement, webAgreementAccountConsentKey } from '../api/WebAgreementApi'
import { onWebAgreementRequired } from '../utils/webAgreementRecheck.mjs'
import { clearStoredCurrentUser, useCurrentUserDisplay, useCurrentSessionRevision, getCurrentSessionRevision } from '../utils/currentUser'
import { currentUserIdentity } from '../utils/currentUserScope'
import { isChunkLoadError } from '../utils/chunkLoadRecovery'

const props = defineProps({ routeScope: { type: String, default: '' } })
const router = useRouter()
const { currentUser } = useCurrentUserDisplay()
const identity = computed(() => currentUserIdentity(currentUser.value))
// A stored account visiting /login must reach LoginLayout's existing redirect
// rather than be asked to provide a second, anonymous record.
const scope = computed(() => props.routeScope === 'account' || (props.routeScope === 'browser' && !identity.value) ? props.routeScope : '')
const adminEntry = computed(() => scope.value === 'account' && currentUser.value?.adminEntry === true)
const sessionRevision = useCurrentSessionRevision()
const ownerKey = computed(() => scope.value === 'account'
  ? JSON.stringify([adminEntry.value, identity.value, sessionRevision.value]) : scope.value)
const networkRestricted = ref(false)
let leaving = false
const phase = ref('loading')
const agreement = ref(null)
const confirmedUserId = ref(null)
const accountConsent = shallowRef(null)
provide(webAgreementAccountConsentKey, readonly(accountConsent))
const feedback = ref('')
const dialog = ref(null)
const titleId = 'web-agreement-title-' + useId()
let active

function cancelRequest() {
  active?.abort()
  active = null
}

async function send(payload, handleResponse, onError) {
  cancelRequest()
  const request = new AbortController()
  active = request
  const revision = scope.value === 'account' ? getCurrentSessionRevision() : null
  const owns = () => active === request && (revision === null || revision === getCurrentSessionRevision())
  const timeout = setTimeout(() => request.abort(), 15_000)
  try {
    const { status, data } = await requestWebAgreement(scope.value, request.signal, payload, adminEntry.value)
    if (!owns()) return
    if (scope.value === 'account' && (status === 401 || (adminEntry.value && status === 403))) {
      returnToLogin()
      return
    }
    if (!adminEntry.value && scope.value === 'account' && status === 403 && data?.code === 403) {
      networkRestricted.value = true
      accountConsent.value = null
      agreement.value = null
      fail('当前访问受限，暂时无法读取账号协议。')
      return
    }
    handleResponse(status, data)
  } catch {
    if (owns()) onError()
  } finally {
    clearTimeout(timeout)
    if (owns()) active = null
  }
}

function fail(message) {
  feedback.value = message
  phase.value = 'error'
}

function check(message = '', background = false) {
  if (!scope.value) return
  // Returning to an unchanged tab should preserve its forms. A server denial
  // or a new notice immediately blocks the protected UI.
  if (!background) {
    networkRestricted.value = false
    phase.value = 'loading'
    agreement.value = null
    confirmedUserId.value = null
    accountConsent.value = null
    feedback.value = message
  }
  if (scope.value === 'account' && !identity.value) {
    phase.value = 'session-changed'
    return
  }
  const readFailed = () => { if (!background) fail('未能读取当前协议，请重试。') }
  void send(null, (status, data) => {
    if (status !== 200 || typeof data?.accepted !== 'boolean' ||
      (data.agreement !== null && !isWebAgreementRelease(data.agreement)) ||
      (data.agreement === null && data.accepted)) {
      readFailed()
      return
    }
    if (scope.value === 'account') {
      if (!Number.isSafeInteger(data.userId) || data.userId <= 0) {
        readFailed()
        return
      }
      const displayId = currentUser.value?.id
      if (displayId != null && String(displayId) !== String(data.userId)) {
        phase.value = 'session-changed'
        return
      }
      confirmedUserId.value = data.userId
      accountConsent.value = readWebAgreementAccountConsent(data)
    }
    agreement.value = data.agreement
    phase.value = data.agreement === null || data.accepted ? 'clear' : 'consent'
    if (background && phase.value === 'consent') feedback.value = message
  }, readFailed)
}

function agree() {
  if (phase.value !== 'consent' || !agreement.value) return
  const { version, content_hash } = agreement.value
  const payload = { version, content_hash }
  if (scope.value === 'account') payload.userId = confirmedUserId.value
  phase.value = 'saving'
  feedback.value = ''
  const saveFailed = () => fail('未能确认同意记录，请重试读取当前状态。')
  void send(payload, (status, data) => {
    if (status === 409 || status === 404) {
      check('协议版本或会话已变化，请确认当前协议。')
      return
    }
    if (status === 429) {
      fail('确认过于频繁，请稍后重试读取协议。')
      return
    }
    if (status !== 200 || data?.accepted !== true || data.version !== version ||
      data.content_hash !== content_hash || (scope.value === 'account' && data.userId !== payload.userId)) {
      saveFailed()
      return
    }
    if (scope.value === 'account') accountConsent.value = readWebAgreementAccountConsent(data)
    phase.value = 'clear'
  }, saveFailed)
}

function returnToLogin() {
  cancelRequest()
  // Do not reuse a local display snapshot after the server rejects this session.
  const destination = adminEntry.value ? '/admin-login' : '/login'
  leaving = true
  clearStoredCurrentUser()
  leaving = false
  Promise.resolve(router.replace(destination)).catch((error) => {
    if (isChunkLoadError(error)) window.location.replace(destination)
  })
}

function trapTab(event) {
  const controls = dialog.value?.querySelectorAll('button:not([disabled]), a[href], [tabindex="0"]')
  if (!controls?.length) { event.preventDefault(); return }
  const first = controls[0], last = controls[controls.length - 1]
  const focus = document.activeElement
  if (event.shiftKey ? focus === first || focus === dialog.value : focus === last) {
    event.preventDefault()
    const destination = event.shiftKey ? last : first
    destination.focus()
  }
}

watch(ownerKey, () => {
  cancelRequest()
  accountConsent.value = null
  if (scope.value && !leaving) check()
}, { immediate: true, flush: 'sync' })
watch([dialog, phase], ([element, next]) => {
  if (element && ['consent', 'saving', 'error', 'session-changed'].includes(next)) element.focus({ preventScroll: true })
}, { flush: 'post' })
const updated = 'WebUI 用户协议已更新，请重新阅读并同意。'
const unsubscribe = onWebAgreementRequired(() => {
  if (!scope.value) return false
  if (phase.value === 'clear') check(updated)
  return true
})
function checkVisible() {
  if (document.visibilityState === 'visible' && !active && phase.value === 'clear') check(updated, true)
}
onMounted(() => document.addEventListener('visibilitychange', checkVisible))
onBeforeUnmount(() => {
  unsubscribe()
  document.removeEventListener('visibilitychange', checkVisible)
  cancelRequest()
})
</script>

<style scoped>
.web-agreement-overlay {
  position: fixed;
  inset: 0;
  display: grid;
  place-items: center;
  padding: 1rem;
  background: var(--overlay);
  z-index: 1200;
}
.web-agreement-dialog {
  width: min(100%, 46rem);
  max-height: 100%;
  overflow: auto;
  padding: clamp(1rem, 4vw, 1.75rem);
  background: var(--surface);
  color: var(--text);
  border: 1px solid var(--border);
  border-radius: var(--radius-card);
  box-shadow: var(--shadow-2);
}
.web-agreement-dialog h1 { margin: 0 0 1rem; font-size: 1.4rem; font-weight: 650; }
.web-agreement-dialog pre {
  max-height: min(48vh, 29rem);
  overflow: auto;
  padding: .875rem;
  background: var(--surface-subtle);
  border: 1px solid var(--border);
  border-radius: var(--radius-control);
  font: inherit;
  line-height: 1.8;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.web-agreement-dialog button {
  min-height: 44px;
  padding: .45rem .95rem;
  border: 1px solid transparent;
  border-radius: var(--radius-control);
  background: var(--primary);
  color: var(--on-primary);
  cursor: pointer;
}
.web-agreement-dialog button:disabled { background: var(--disabled-bg); color: var(--disabled-text); cursor: wait; }
.web-agreement-dialog a {
  display: inline-flex;
  align-items: center;
  min-height: 44px;
  margin-inline-start: 1rem;
  color: var(--text);
  text-decoration: underline;
  text-underline-offset: .2em;
}
.web-agreement-dialog :is(button, pre, a):focus-visible { outline: 2px solid var(--focus); outline-offset: 3px; }
</style>
