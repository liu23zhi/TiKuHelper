<template>
  <ConsolePanel title="浏览器扩展测试包" description="仅限本机和局域网。启用测试模式后，Windows 客户端在多浏览器模式下新建会话时优先使用测试包。"
    class="test-package" :class="{ 'test-package--closed': !opened }" data-extension-test :aria-busy="!!busy">
    <template #actions>
      <a-tag v-if="state" :color="state.enabled ? 'warning' : 'default'" data-test-status>
        {{ state.enabled ? '已启用' : '已关闭' }}
      </a-tag>
      <a-button data-test-read :aria-controls="panelId" :aria-expanded="opened" :aria-disabled="!!busy" @click="togglePanel">
        {{ opened ? '收起测试包' : '查看与管理' }}
      </a-button>
      <a-button v-if="opened" data-test-refresh :loading="busy === 'read'" :disabled="!!busy && busy !== 'read'" @click="run('read')">刷新测试状态</a-button>
    </template>

    <div :id="panelId" v-show="opened">
      <p class="hint">题库地址需使用 127.0.0.1 或局域网私有 IPv4 地址。局域网 HTTP 不加密，需在 EXE 确认风险后才能发送访问令牌。</p>
      <p v-if="busy === 'read'" role="status">正在读取测试包状态…</p>
      <a-alert v-if="error" type="error" show-icon role="alert" :message="error" />
      <p v-else-if="notice" role="status" class="feedback">{{ notice }}</p>
      <template v-if="state">
        <div v-if="release" class="package-details">
          <div class="controls">
            <strong><bdi>{{ release.name }}</bdi></strong>
            <span>版本 <code ref="versionText" tabindex="0">{{ release.version }}</code></span>
            <a-button size="small" data-test-copy-version :disabled="!!busy" @click="copy('version')">复制版本</a-button>
          </div>
          <dl>
            <dt>扩展 ID</dt><dd><code>{{ release.extensionId }}</code></dd>
            <dt>Windows 多浏览器</dt><dd data-test-native>{{ windowsBrowserSupport(release) }}</dd>
            <dt>上传格式</dt><dd>{{ release.format === 'zip' ? 'ZIP，已用独立测试签名封装为 CRX3' : '已签名的 CRX' }}</dd>
            <dt>下发包大小</dt><dd>{{ formatExtensionSize(release.size) }}</dd>
            <dt>更新时间</dt><dd>{{ formatExtensionTime(release.updatedAt) }}</dd>
            <dt>下发包 SHA-256</dt>
            <dd class="controls">
              <code ref="digestText" tabindex="0" data-test-sha256>{{ release.sha256 }}</code>
              <a-button size="small" data-test-copy-sha256 :disabled="!!busy" @click="copy('sha256')">复制 SHA-256</a-button>
            </dd>
          </dl>
          <p class="hint">在 EXE 中核对下发包的 SHA-256。停用后，新会话恢复使用商店版，已打开的会话不受影响。</p>
          <div class="controls">
            <a-button :type="state.enabled ? 'default' : 'primary'" :disabled="!!busy || !!file || !canToggle" :loading="busy === 'toggle'"
              data-test-toggle @click="run('toggle')">{{ state.enabled ? '停用测试模式' : '启用测试模式' }}</a-button>
            <a-popconfirm :key="release.sha256" :title="`删除版本 ${release.version} 并关闭测试模式？`"
              ok-text="确认删除" cancel-text="取消" :disabled="!!busy || !!file" @confirm="run('delete')">
              <a-button danger :disabled="!!busy || !!file" :loading="busy === 'delete'" data-test-delete>删除测试包</a-button>
            </a-popconfirm>
          </div>
        </div>
        <p v-else class="empty">尚未上传测试包。</p>
      </template>
      <div v-else-if="error && busy !== 'read'" class="package-recovery" data-test-recovery>
        <p class="hint">未能确认当前测试包状态。可重试读取，或直接上传替换包／删除异常测试包以恢复。</p>
        <div class="controls">
          <a-button size="small" data-test-retry-read :disabled="!!busy" @click="run('read')">重试读取</a-button>
          <a-popconfirm title="删除异常测试包并关闭测试模式？" ok-text="确认删除" cancel-text="取消" :disabled="!!busy || !!file" @confirm="run('delete')">
            <a-button size="small" danger :disabled="!!busy || !!file" :loading="busy === 'delete'" data-test-recovery-delete>删除异常测试包</a-button>
          </a-popconfirm>
        </div>
      </div>
      <div v-if="state || (error && busy !== 'read')" class="package-upload">
        <label :for="fileId">浏览器扩展 ZIP 或已签名 CRX</label>
        <p :id="fileId + '-rule'" class="hint">上传 build-browser.sh 生成的 ZIP 或已签名的 CRX，最大 32 MiB。服务器会用独立测试签名将 ZIP 封装为 CRX3。上传或替换后测试模式自动关闭，需要重新启用。</p>
        <div class="controls">
          <input ref="input" :id="fileId" type="file" accept=".zip,.crx" hidden :disabled="!!busy"
            :aria-describedby="fileId + '-rule'" @change="chooseFile">
          <a-button :disabled="!!busy" :aria-controls="fileId" :aria-describedby="fileId + '-rule'" @click="input.click()">选择扩展包</a-button>
          <bdi class="hint" role="status">{{ file?.name || '未选择文件' }}</bdi>
          <a-button type="primary" :disabled="!!busy || !file" :loading="busy === 'upload'" data-test-upload
            @click="run('upload', $event)">{{ release ? '替换并停用' : '上传测试包' }}</a-button>
          <a-button v-if="file" :disabled="!!busy" @click="clearFile">取消选择</a-button>
        </div>
      </div>
    </div>
  </ConsolePanel>
</template>

<script setup>
import { computed, nextTick, onBeforeUnmount, ref, shallowRef, useId } from 'vue'
import ConsolePanel from '@/components/ConsolePanel.vue'
import { deleteExtensionTest, getExtensionTest, setExtensionTestEnabled, uploadExtensionTest } from '@/api/ExtensionUpdateApi'
import { extensionTestFailure, formatExtensionSize, formatExtensionTime, normalizeExtensionTestState, validateExtensionTestFile, windowsBrowserSupport } from '@/utils/extensionUpdateHelpers.mjs'

const props = defineProps({ isCurrent: { type: Function, required: true } })
const emit = defineEmits(['enabledChange'])
const fileId = 'extension-test-file-' + useId()
const panelId = 'extension-test-panel-' + useId()
const state = shallowRef(null), release = computed(() => state.value?.release)
const canToggle = computed(() => state.value?.enabled || release.value?.ordinaryNative === true)
const file = shallowRef(null), input = ref(null), digestText = ref(null), versionText = ref(null)
const busy = ref(''), error = ref(''), notice = ref(''), opened = ref(false)
let active = true, controller
const current = () => active && props.isCurrent()
onBeforeUnmount(() => {
  active = false
  controller?.abort()
  clearFile()
})

function clearFile() {
  file.value = null
  if (input.value) input.value.value = ''
}
function togglePanel() {
  if (!current() || busy.value) return
  opened.value = !opened.value
  if (opened.value && !file.value) void run('read')
}
function chooseFile(event) {
  if (!current() || !opened.value || busy.value) return
  const candidate = event.target.files?.[0]
  notice.value = ''
  error.value = candidate ? validateExtensionTestFile(candidate) : ''
  if (candidate && !error.value) file.value = candidate
  else clearFile()
}

// A failed read or uncertain write must not leave the old digest available
// for activation. A rejected upload leaves the existing package untouched.
async function run(action, event) {
  if (!current() || !opened.value || busy.value) return
  const keyboardUpload = action === 'upload' && event?.detail === 0 && event.currentTarget === document.activeElement
  const previous = state.value
  const recovering = !previous && Boolean(error.value)
  if (action === 'upload' && ((!previous && !recovering) || !file.value)) return
  if (action === 'toggle' && (!previous?.release || file.value || !canToggle.value)) return
  if (action === 'delete' && ((!previous?.release && !recovering) || file.value)) return
  controller = new AbortController()
  const { signal } = controller
  busy.value = action
  notice.value = error.value = ''
  try {
    let response
    if (action === 'read') response = await getExtensionTest(signal)
    else if (action === 'upload') response = await uploadExtensionTest(file.value, signal)
    else if (action === 'toggle') response = await setExtensionTestEnabled(!previous.enabled, previous.release.sha256, signal)
    else if (action === 'delete') response = await deleteExtensionTest(signal)
    if (!current()) return
    if (response?.status !== 200) throw response
    const next = normalizeExtensionTestState(response.data)
    if (!next || (action === 'upload' && (next.enabled || !next.release)) ||
        (action === 'toggle' && (next.enabled === previous.enabled || next.release?.sha256 !== previous.release.sha256)) ||
        (action === 'delete' && next.release)) throw new Error()
    state.value = next
    emit('enabledChange', next.enabled)
    if (action === 'upload') notice.value = '测试包已更新，测试模式已关闭。请核对新摘要后再启用。'
    if (keyboardUpload) {
      await nextTick()
      if (current() && document.activeElement === document.body) digestText.value?.focus()
    }
    if (action === 'toggle') notice.value = next.enabled ? '测试模式已启用，评价返现不受影响。' : '测试模式已停用，测试包已保留。'
    if (action === 'delete') notice.value = '测试包已删除，测试模式已关闭。'
  } catch (failure) {
    if (!current()) return
    if (action !== 'upload' || ![400, 413].includes(failure?.status)) {
      state.value = null
      emit('enabledChange', null)
    }
    error.value = extensionTestFailure(failure)
  } finally {
    if (current()) {
      busy.value = ''
      if (action !== 'read' || !state.value) clearFile()
    }
  }
}

async function copy(field) {
  if (!current() || !opened.value || busy.value || !release.value) return
  const snapshot = release.value
  const label = field === 'sha256' ? '下发包 SHA-256' : '版本号'
  const element = field === 'sha256' ? digestText.value : versionText.value
  error.value = notice.value = ''
  try {
    if (navigator.clipboard?.writeText) await navigator.clipboard.writeText(snapshot[field])
    else {
      window.getSelection().selectAllChildren(element)
      if (!document.execCommand?.('copy')) throw new Error()
    }
    if (current() && snapshot === release.value) notice.value = label + '已复制。'
  } catch {
    if (current() && snapshot === release.value) {
      element.focus()
      window.getSelection()?.selectAllChildren(element)
      notice.value = '请手动复制选中的' + label + '。'
    }
  }
}
</script>

<style scoped>
.test-package { min-width: 0; overflow-wrap: anywhere; }
.test-package--closed :deep(.console-panel__body) { display: none; }
.test-package--closed :deep(.console-panel__heading) { border-bottom: 0; }
.hint, .empty, .feedback { margin: 0; color: var(--console-muted); font-size: 13px; line-height: 1.7; }
.empty, .feedback, .test-package .ant-alert { margin-top: 12px; }
.feedback { color: var(--console-text); }
.package-details, .package-upload, .package-recovery { display: grid; gap: 12px; margin-top: 16px; }
.package-upload { padding-top: 16px; border-top: 1px solid var(--console-border); }
.package-upload label { font-weight: 600; }
.controls { display: flex; flex-wrap: wrap; align-items: center; gap: 8px 12px; min-width: 0; }
.controls input, .controls code { min-width: 0; max-width: 100%; }
code { user-select: text; font-size: 13px; }
dl { display: grid; grid-template-columns: 120px minmax(0, 1fr); gap: 8px 12px; margin: 0; }
dt { color: var(--console-muted); }
dd { margin: 0; }
@media (max-width: 560px) {
  dl { grid-template-columns: 1fr; gap: 4px; }
  dd { margin-bottom: 8px; }
}
</style>
