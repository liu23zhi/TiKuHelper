<template>
  <main class="agreement-support">
    <header>
      <h1>协议与公开联系方式</h1>
      <p>不需要登录，也不需要同意协议，即可查看本页。请勿向任何渠道发送密码、验证码或访问凭据。</p>
    </header>
    <div class="agreement-support__sections">
      <section aria-labelledby="agreement-support-channels" :aria-busy="contactState === 'loading'">
        <h2 id="agreement-support-channels">公开联系方式</h2>
        <p v-if="contactState === 'idle' || contactState === 'loading'" role="status">正在读取公开联系方式…</p>
        <template v-else-if="contactState === 'error'">
          <p role="status">暂时无法读取公开联系方式。</p>
          <button type="button" data-agreement-support-retry="contacts" @click="loadContacts">重试读取公开联系方式</button>
        </template>
        <p v-else-if="!channels.length">管理员尚未配置公开联系方式。</p>
        <dl v-else>
          <template v-for="row in channels" :key="row.kind">
            <dt>{{ row.label }}</dt>
            <dd>{{ row.value }}</dd>
          </template>
        </dl>
        <p>已登录用户可在 <RouterLink to="/tickets">工单反馈</RouterLink> 提交问题。</p>
      </section>
      <section aria-labelledby="agreement-support-release" :aria-busy="releaseState === 'loading'">
        <h2 id="agreement-support-release">当前已发布协议</h2>
        <label for="agreement-public-scope">协议分类</label>
        <select id="agreement-public-scope" v-model="scope" @change="loadRelease">
          <option v-for="item in agreementScopes" :key="item.value" :value="item.value">{{ item.label }}</option>
        </select>
        <p v-if="releaseState === 'idle' || releaseState === 'loading'" role="status">正在读取当前已发布协议…</p>
        <template v-else-if="releaseState === 'error'">
          <p role="status">暂时无法读取当前协议。</p>
          <button type="button" data-agreement-support-retry="release" @click="loadRelease">重试读取当前协议</button>
        </template>
        <p v-else-if="releaseState === 'missing'">尚未发布正式协议。</p>
        <details v-else>
          <summary>{{ release.summary || '阅读正式协议' }}（{{ release.version }}）</summary>
          <pre>{{ release.body }}</pre>
        </details>
      </section>
    </div>
    <RouterLink to="/login">返回登录页</RouterLink>
  </main>
</template>

<script setup>
import { onMounted, onBeforeUnmount, ref } from 'vue'
import { readAgreementChannels } from '@/utils/agreementContacts.mjs'
import { agreementScopes } from '@/utils/agreementScopes.mjs'

defineOptions({ name: 'AgreementPublicSupport' })

const channels = ref([])
const requested = new URLSearchParams(location.search).get('scope')
const scope = ref(agreementScopes.some(item => item.value === requested) ? requested : 'webui')
const release = ref(null)
const contactState = ref('idle')
const releaseState = ref('idle')
const abort = new AbortController()
let releaseRequest
const READ_TIMEOUT_MS = 15_000
async function read(path, parentSignal = abort.signal) {
  const timeoutController = new AbortController()
  const forwardAbort = () => timeoutController.abort()
  if (parentSignal?.aborted) {
    timeoutController.abort()
  } else {
    parentSignal?.addEventListener('abort', forwardAbort, { once: true })
  }
  const timer = setTimeout(() => timeoutController.abort(), READ_TIMEOUT_MS)
  timer?.unref?.()
  try {
    return await fetch(path, { method: 'GET', cache: 'no-store', credentials: 'omit', redirect: 'error', signal: timeoutController.signal })
  } finally {
    clearTimeout(timer)
    parentSignal?.removeEventListener('abort', forwardAbort)
  }
}

async function loadContacts() {
  if (contactState.value === 'loading' || abort.signal.aborted) return
  contactState.value = 'loading'
  try {
    const result = await read('/api/agreements/contacts')
    const data = result.ok ? readAgreementChannels(await result.json()) : null
    if (!data) throw new Error('invalid public contact catalog')
    if (abort.signal.aborted) return
    channels.value = data
    contactState.value = 'ready'
  } catch {
    if (!abort.signal.aborted) contactState.value = 'error'
  }
}

async function loadRelease() {
  if (abort.signal.aborted || (releaseState.value === 'loading' && releaseRequest?.scope === scope.value)) return
  releaseRequest?.controller.abort()
  const controller = new AbortController()
  const selected = scope.value
  releaseRequest = { scope: selected, controller }
  release.value = null
  releaseState.value = 'loading'
  try {
    const result = await read('/api/agreements/current?scope=' + encodeURIComponent(selected), controller.signal)
    if (controller.signal.aborted) return
    if (result.status === 404) {
      releaseState.value = 'missing'
      return
    }
    if (!result.ok) throw new Error('published agreement unavailable')
    const data = await result.json()
    if (typeof data?.version !== 'string' || typeof data?.body !== 'string' ||
        (data.scope !== undefined && data.scope !== selected)) throw new Error('invalid published agreement')
    if (controller.signal.aborted) return
    release.value = data
    releaseState.value = 'ready'
  } catch {
    if (!controller.signal.aborted) releaseState.value = 'error'
  }
}
onMounted(() => { void loadContacts(); void loadRelease() })
onBeforeUnmount(() => { abort.abort(); releaseRequest?.controller.abort() })
</script>

<style scoped>
.agreement-support {
  box-sizing: border-box;
  max-width: 68rem;
  margin: 0 auto;
  padding: clamp(1rem, 5vw, 3rem);
  color: var(--console-text);
  overflow-wrap: anywhere;
}
.agreement-support header h1 { margin: 0 0 10px; font-size: clamp(24px, 3vw, 32px); font-weight: 700; }
.agreement-support header p { margin: 0; color: var(--text-muted); }
.agreement-support a { color: var(--link); font-weight: 600; text-decoration: underline; }
.agreement-support__sections {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  align-items: start;
  gap: 1rem;
  margin: 1.5rem 0;
}
.agreement-support section {
  min-width: 0;
  padding: clamp(.75rem, 3vw, 1.5rem);
  border: 1px solid var(--console-border);
  border-radius: var(--radius-card, .75rem);
  background: var(--console-surface);
  box-shadow: var(--shadow-1);
}
.agreement-support h2 { margin: 0 0 16px; font-size: 18px; font-weight: 650; }
.agreement-support select { margin: 0 0 1rem .75rem; max-width: 100%; padding: .45rem .65rem; border: 1px solid var(--control-border); border-radius: var(--radius-control); color: inherit; background: var(--console-surface); }
.agreement-support section > :last-child { margin-bottom: 0; }
.agreement-support dt { font-weight: 600; }
.agreement-support dd { margin: 0 0 .65rem; }
.agreement-support summary { cursor: pointer; }
.agreement-support pre { white-space: pre-wrap; overflow-wrap: anywhere; font: inherit; }
.agreement-support button {
  max-width: 100%;
  padding: .45rem .75rem;
  color: inherit;
  font: inherit;
  white-space: normal;
  border: 1px solid var(--control-border);
  border-radius: var(--radius-control);
  background: transparent;
  cursor: pointer;
}
.agreement-support :is(a, button, summary):focus-visible {
  outline: 2px solid currentColor;
  outline-offset: 3px;
}
@media (max-width: 44rem) {
  .agreement-support__sections { grid-template-columns: minmax(0, 1fr); }
}
</style>
