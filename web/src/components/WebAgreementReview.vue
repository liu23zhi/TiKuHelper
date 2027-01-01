<template>
  <a-card :bordered="false" class="page-card" role="region" :aria-labelledby="headingId" data-section="agreement-consent">
    <header class="agreement-consent-heading">
      <div>
        <h2 :id="headingId">用户协议同意</h2>
        <p>查看当前账号在网页端对已发布协议的同意记录。</p>
      </div>
      <a-button data-profile-agreement @click="show">查看用户协议</a-button>
    </header>
    <p v-if="!consent" class="consent-empty" role="status">未能读取网页端同意记录。</p>
    <p v-else-if="!consent.accepted" class="consent-empty" role="status">
      {{ consent.version ? '尚无当前版本的网页端同意记录。' : '尚未发布正式协议。' }}
    </p>
    <dl v-else class="agreement-consent-facts">
      <div>
        <dt>同意版本</dt>
        <dd data-profile-private>{{ consent.version || '未记录' }}</dd>
      </div>
      <div>
        <dt>同意时间</dt>
        <dd data-profile-private><time v-if="consent.acceptedAt" :datetime="consent.acceptedAt">{{ new Date(consent.acceptedAt).toLocaleString() }}</time><span v-else>未记录</span></dd>
      </div>
      <div>
        <dt>同意 IP</dt>
        <dd data-profile-private>{{ consent.acceptedIp || '未记录' }}</dd>
      </div>
    </dl>
  </a-card>
  <a-modal :open="open" title="查看用户协议" :footer="null" @cancel="close">
    <div v-if="open" data-web-agreement-review>
      <p v-if="phase === 'loading'" role="status">正在读取当前用户协议…</p>
      <template v-else-if="phase === 'error'">
        <p role="alert">未能读取当前协议，请重试。</p>
        <a-button data-web-agreement-review-retry @click="read">重试读取协议</a-button>
      </template>
      <p v-else-if="!release">尚未发布正式协议。</p>
      <template v-else>
        <p><strong>版本 {{ release.version }}</strong><template v-if="release.summary"> · {{ release.summary }}</template></p>
        <pre tabindex="0" aria-label="已发布用户协议正文">{{ release.body }}</pre>
      </template>
    </div>
  </a-modal>
</template>

<script setup>
import { computed, inject, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { routerKey } from 'vue-router'
import { isWebAgreementRelease, readWebAgreementAccountConsent, requestWebAgreement, webAgreementAccountConsentKey } from '../api/WebAgreementApi'
import { clearStoredCurrentUser, useCurrentUserDisplay } from '../utils/currentUser'
import { isChunkLoadError } from '../utils/chunkLoadRecovery'

const props = defineProps({
  userId: { type: Number, required: true },
  headingId: { type: String, required: true },
})
const router = inject(routerKey, null)
const { currentUser } = useCurrentUserDisplay()
const gateConsent = inject(webAgreementAccountConsentKey, null)
const reviewedConsent = shallowRef(null)
const consent = computed(() => {
  const receipt = reviewedConsent.value ?? gateConsent?.value
  return receipt?.userId === props.userId ? receipt : null
})
const open = ref(false)
const phase = ref('loading')
const release = ref(null)
let active

function show() {
  open.value = true
  void read()
}

function close() {
  active?.abort()
  active = null
  open.value = false
  release.value = null
}

async function read() {
  if (!open.value || active) return
  phase.value = 'loading'
  const request = new AbortController()
  active = request
  const adminEntry = currentUser.value?.adminEntry === true
  const timeout = setTimeout(() => request.abort(), 15_000)
  try {
    const { status, data } = await requestWebAgreement('account', request.signal, null, adminEntry)
    if (active !== request) return
    if (status === 401 || (adminEntry && status === 403)) {
      close()
      clearStoredCurrentUser()
      const destination = adminEntry ? '/admin-login' : '/login'
      if (router && typeof router.replace === 'function') {
        Promise.resolve(router.replace(destination)).catch((error) => {
          if (isChunkLoadError(error)) window.location.replace(destination)
        })
      } else {
        window.location.replace(destination)
      }
      return
    }
    if (status !== 200 || data?.userId !== props.userId ||
      (data.agreement !== null && !isWebAgreementRelease(data.agreement))) {
      phase.value = 'error'
      return
    }
    reviewedConsent.value = readWebAgreementAccountConsent(data)
    release.value = data.agreement
    phase.value = 'ready'
  } catch {
    if (active === request) phase.value = 'error'
  } finally {
    clearTimeout(timeout)
    if (active === request) active = null
  }
}
watch(() => props.userId, () => {
  reviewedConsent.value = null
  close()
}, { flush: 'sync' })
onBeforeUnmount(close)
</script>

<style scoped>
.agreement-consent-heading { display: flex; justify-content: space-between; align-items: center; flex-wrap: wrap; gap: 12px; }
.agreement-consent-heading h2 { margin: 0; color: var(--console-text, #172b27); font-size: 17px; font-weight: 650; line-height: 1.5; }
.agreement-consent-heading p, .consent-empty { margin: 4px 0 0; color: var(--console-muted, #62766e); font-size: 13px; }
.consent-empty { margin-top: 12px; }
.agreement-consent-facts { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 12rem), 1fr)); gap: 8px 16px; margin: 12px 0 0; }
.agreement-consent-facts dt { color: var(--console-muted, #62766e); }
.agreement-consent-facts dd { margin: 4px 0 0; overflow-wrap: anywhere; }
pre {
  max-height: 53vh;
  overflow: auto;
  padding: .875rem;
  background: var(--surface-subtle);
  border: 1px solid var(--border);
  border-radius: var(--radius-control);
  font: inherit;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
pre:focus-visible { outline: 2px solid var(--focus); outline-offset: 3px; }
</style>
