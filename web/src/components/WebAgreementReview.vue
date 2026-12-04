<template>
  <a-button data-profile-agreement @click="show">查看用户协议</a-button>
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
import { onBeforeUnmount, ref } from 'vue'
import { isWebAgreementRelease, requestWebAgreement } from '../api/WebAgreementApi'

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
  const timeout = setTimeout(() => request.abort(), 15_000)
  try {
    const { status, data } = await requestWebAgreement('account', request.signal)
    if (active !== request) return
    if (status !== 200 || (data?.agreement !== null && !isWebAgreementRelease(data?.agreement))) {
      phase.value = 'error'
      return
    }
    release.value = data.agreement
    phase.value = 'ready'
  } catch {
    if (active === request) phase.value = 'error'
  } finally {
    clearTimeout(timeout)
    if (active === request) active = null
  }
}
onBeforeUnmount(close)
</script>

<style scoped>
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
