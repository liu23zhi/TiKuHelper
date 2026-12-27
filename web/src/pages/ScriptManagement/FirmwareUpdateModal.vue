<template>
  <a-modal
    :open="open"
    title="更新固件到辅助设备"
    width="660px"
    :footer="null"
    :closable="!busy"
    :mask-closable="!busy"
    :keyboard="!busy"
    :onCancel="handleCancel"
    :wrap-props="{ 'aria-modal': true }"
  >
    <div class="firmware-modal">
      <p class="firmware-lead">
        辅助设备是 CH552 HID 键盘。本页通过 WebHID 写入当前配置；写入后重新插拔设备，设备下次上电时执行所选动作。
        默认网页模式会通过 Windows 的 Win+R 打开
        <code>{{ defaultUrl }}</code>。
      </p>

      <a-alert
        v-if="browserMessage"
        class="firmware-browser-alert"
        type="warning"
        show-icon
        message="当前浏览器或页面环境缺少直接连接辅助设备的能力"
        :description="browserMessage"
      />

      <div class="firmware-mode" role="radiogroup" aria-label="写入内容">
        <button
          type="button"
          role="radio"
          class="firmware-choice"
          :aria-checked="mode === 'script'"
          :class="{ active: mode === 'script' }"
          :disabled="busy || bundleLoading"
          data-firmware-mode="script"
          @click="setMode('script')"
        >写入长命令</button>
        <button
          type="button"
          role="radio"
          class="firmware-choice"
          :aria-checked="mode === 'url'"
          :class="{ active: mode === 'url' }"
          :disabled="busy || bundleLoading"
          data-firmware-mode="url"
          @click="setMode('url')"
        >仅更新默认打开网站</button>
      </div>

      <template v-if="mode === 'script'">
        <label class="firmware-field-label" for="firmware-script-select">选择脚本</label>
        <select
          id="firmware-script-select"
          class="firmware-select"
          :value="selectedScriptId"
          :disabled="busy || bundleLoading || !eligibleScripts.length"
          @change="changeScript($event.target.value)"
        >
          <option v-if="!eligibleScripts.length" value="">当前没有可写入的长命令</option>
          <option v-for="script in eligibleScripts" :key="script.id" :value="String(script.id)">{{ script.name }}</option>
        </select>

        <div class="firmware-field-label">长命令格式</div>
        <div class="firmware-format" role="radiogroup" aria-label="长命令格式">
          <button
            type="button"
            role="radio"
            class="firmware-choice"
            :aria-checked="selectedFormat === 'ps1'"
            :class="{ active: selectedFormat === 'ps1' }"
            :disabled="busy || !currentScript?.ps1"
            data-firmware-format="ps1"
            @click="setFormat('ps1')"
          >Windows 8 及以上（PS1）</button>
          <button
            type="button"
            role="radio"
            class="firmware-choice"
            :aria-checked="selectedFormat === 'hta'"
            :class="{ active: selectedFormat === 'hta' }"
            :disabled="busy || !currentScript?.hta"
            data-firmware-format="hta"
            @click="setFormat('hta')"
          >Windows 7（HTA）</button>
        </div>
        <p class="firmware-hint">
          两种长命令都固定按 Windows 处理，不跟随浏览器所在系统；短命令不会写入辅助设备。
        </p>
        <code class="firmware-command">{{ currentCommand || '暂无可用指令' }}</code>
        <a-alert
          v-if="plaintextHta"
          class="firmware-hta-warning"
          type="warning"
          show-icon
          message="当前 HTA 命令使用明文 HTTP，存在网络劫持风险，仅限不支持 TLS 1.2 的旧版 Windows 使用。"
        />
        <p v-if="commandError" class="firmware-error" role="alert">{{ commandError }}</p>
      </template>

      <template v-else>
        <p class="firmware-hint">
          该模式只恢复默认网站。重新插拔设备后，设备会打开 Windows 运行框，输入网址并回车，使用默认浏览器打开。
        </p>
        <code class="firmware-command">{{ defaultUrl }}</code>
      </template>

      <label class="firmware-field-label" for="firmware-ime-select">输入法处理</label>
      <select
        id="firmware-ime-select"
        class="firmware-select"
        :value="imeMode"
        :disabled="busy || bundleLoading"
        data-firmware-ime
        @change="changeImeMode($event.target.value)"
      >
        <option value="altCode">Alt 码兼容（默认，完全绕过输入法）</option>
        <option value="capsLock">CapsLock 快速（依赖输入法支持）</option>
      </select>
      <p class="firmware-hint">
        Alt 码模式逐个字符发送，长命令较慢；需要目标窗口支持 Alt+小键盘码。CapsLock 模式更快，仅适合微软拼音等支持 CapsLock 切换英文的输入法。Windows 7 或第三方输入法建议保持 Alt 码模式。
      </p>

      <label class="firmware-supply">
        <input
          v-model="supplyConfirmed"
          type="checkbox"
          :disabled="busy || completed"
          data-firmware-supply
        />
        <span>已确认板卡 CH552 的 VCC 实际为 5V，允许写入配置 Flash</span>
      </label>

      <div v-if="bundleError" class="firmware-error" role="alert">
        {{ bundleError }}
        <button type="button" class="firmware-link" :disabled="busy || bundleLoading" @click="loadBundle">重试读取固件</button>
      </div>
      <p v-else-if="bundleLoading" class="firmware-hint" role="status">正在读取固件信息…</p>

      <p v-if="actionError" class="firmware-error" role="alert">{{ actionError }}</p>
      <p v-if="notification" class="firmware-status" role="status" aria-live="polite">{{ notification }}</p>

      <div
        v-if="busy || completed"
        class="firmware-progress"
        role="progressbar"
        aria-label="配置写入进度"
        :aria-valuemin="0"
        :aria-valuemax="100"
        :aria-valuenow="progressPercent"
      >
        <div class="firmware-progress-bar" :style="{ width: progressPercent + '%' }" />
      </div>

      <div class="firmware-actions">
        <a-button
          type="primary"
          data-firmware-primary
          :loading="busy"
          :disabled="!canStart"
          @click="handlePrimary"
        >{{ primaryLabel }}</a-button>
        <a-button
          v-if="!busy"
          data-firmware-download
          :disabled="!canDownload"
          title="下载包含当前选择的 14 KiB BIN 固件镜像，供 WCHISPStudio 等工具手动烧录"
          @click="downloadImage"
        >下载镜像（.bin）</a-button>
        <a-button v-if="!busy" data-firmware-close @click="handleCancel">关闭</a-button>
      </div>

      <p class="firmware-hint firmware-requirements">
        需要桌面版 Chrome 或 Edge，并在 HTTPS 或 localhost 下打开。本页通过 WebHID 写入当前配置；写入完成后重新插拔辅助设备，下一次上电会执行所选动作。
        「下载镜像（.bin）」会生成包含当前配置的 14 KiB 原始 BIN 文件（<code>HidKeyboard.bin</code>），供首次安装或完整固件升级使用。
      </p>
      <details class="firmware-driver-help" data-firmware-setup-help>
        <summary>首次安装或完整固件升级</summary>
        <ol>
          <li>点击「下载镜像（.bin）」保存当前镜像。首次使用前先安装 WCHISPStudio（使用 WCH CH375 驱动）。</li>
          <li>按住 BOOT/P3.6 重新插入设备进入原厂引导模式，在 WCHISPStudio 中选择 CH552，从地址 <code>0x0000</code> 烧录该 BIN 并校验。</li>
          <li>重新插拔设备回到正常模式，再打开本页点击「更新固件到辅助设备」。网页会通过 WebHID 设备选择器请求访问带厂商集合的 CH552。</li>
          <li>在线路径写入的是当前动作和长命令配置；完整键盘应用代码升级使用同一 BIN 下载路径完成。</li>
        </ol>
        <p>只有确认 CH552 的 VCC 实际为 5V 时才写入 Flash。配置写入成功后需要重新插拔设备，新动作在下一次上电时执行。</p>
      </details>
    </div>
  </a-modal>
</template>

<script setup>
import { computed, nextTick, ref, shallowRef, watch } from 'vue'
import { HID_FIRMWARE_LAYOUT, encodeFirmwareRecord, patchFirmwareImage } from '@/utils/hidFirmwareImage.mjs'
import { loadFirmwareBundle } from '@/utils/hidFirmwareBundle.mjs'
import { requestKeyboardUpdater, writeKeyboardRecord } from '@/utils/hidKeyboardUpdater.mjs'
import { downloadFirmwareImage } from '@/utils/firmwareDownload.mjs'
import { isPlaintextHTACommand } from '@/utils/scriptManagementHelpers.mjs'

const props = defineProps({
  open: Boolean,
  scripts: { type: Array, default: () => [] },
})
const emit = defineEmits(['close'])

const PHASE_LABEL = Object.freeze({
  begin: '正在写入配置',
  write: '正在写入配置',
  verify: '正在校验配置',
  complete: '配置已写入',
})

const mode = ref('script')
const selectedScriptId = ref('')
const selectedFormat = ref('ps1')
const imeMode = ref(HID_FIRMWARE_LAYOUT.defaultImeMode)
const bundle = shallowRef(null)
const bundleLoading = ref(false)
const bundleError = ref('')
const actionError = ref('')
const notification = ref('')
const supplyConfirmed = ref(false)
const phase = ref('idle')
const completed = ref(false)
const progressPercent = ref(0)
const progressText = ref('')
let loadToken = 0
let operationToken = 0

const busy = computed(() => ['connecting', 'flashing'].includes(phase.value))
const eligibleScripts = computed(() => (props.scripts || []).filter(script => script && (script.ps1 || script.hta)))
const currentScript = computed(() => eligibleScripts.value.find(script => String(script.id) === String(selectedScriptId.value)) || null)
const currentCommand = computed(() => {
  if (mode.value !== 'script' || !currentScript.value) return ''
  return selectedFormat.value === 'hta' ? currentScript.value.hta : currentScript.value.ps1
})
const defaultUrl = computed(() => bundle.value?.manifest?.defaultUrl || HID_FIRMWARE_LAYOUT.defaultUrl)
const plaintextHta = computed(() => mode.value === 'script' && selectedFormat.value === 'hta' && isPlaintextHTACommand(currentCommand.value))
const maxCommandBytes = computed(() => bundle.value?.manifest?.config?.maxCommandBytes || HID_FIRMWARE_LAYOUT.config.maxCommandBytes)
const commandBytes = computed(() => new TextEncoder().encode(currentCommand.value).length)
const commandError = computed(() => {
  if (mode.value !== 'script') return ''
  if (!bundle.value) return bundleError.value ? '' : '正在读取固件信息'
  if (!currentScript.value) return '当前没有可写入的长命令'
  if (!currentCommand.value) return '所选格式暂不可用，请切换格式或刷新脚本列表'
  if (commandBytes.value > maxCommandBytes.value) return `长命令 ${commandBytes.value} 字节，超过设备可写入上限 ${maxCommandBytes.value} 字节`
  if (![...currentCommand.value].every(char => { const code = char.charCodeAt(0); return code >= 0x20 && code <= 0x7e })) return '长命令包含不支持的字符'
  if (selectedFormat.value === 'ps1' && !/^powershell(?:\.exe)? /i.test(currentCommand.value)) return 'PS1 长命令格式无效'
  if (selectedFormat.value === 'hta' && !/^mshta /i.test(currentCommand.value)) return 'HTA 长命令格式无效'
  return ''
})
const browserMessage = computed(() => {
  if (typeof window === 'undefined') return '当前页面环境缺少 WebHID 接口'
  if (!window.isSecureContext) return '请使用 HTTPS 或 localhost 打开本页后再更新固件'
  if (!navigator.hid) return '当前浏览器没有 WebHID，请使用桌面版 Chrome 或 Edge'
  return ''
})
const canStart = computed(() => !busy.value && !completed.value && !bundleLoading.value && Boolean(bundle.value) && !browserMessage.value && !commandError.value && supplyConfirmed.value)
const canDownload = computed(() => !busy.value && !bundleLoading.value && Boolean(bundle.value) && !commandError.value)
const primaryLabel = computed(() => {
  if (completed.value) return '已完成'
  if (phase.value === 'connecting') return '正在连接辅助设备…'
  if (phase.value === 'flashing') return '正在写入配置…'
  return '更新固件到辅助设备'
})

function errorMessage(error) {
  const message = error && typeof error === 'object' && 'message' in error ? error.message : String(error || '')
  return message || '操作未完成，请重试'
}

function stopOperation() {
  operationToken += 1
  phase.value = 'idle'
}

function resetOutcome() {
  actionError.value = ''
  notification.value = ''
  progressPercent.value = 0
  progressText.value = ''
  completed.value = false
  if (!busy.value) phase.value = 'idle'
}

function chooseDefaultSelection() {
  const first = eligibleScripts.value[0]
  selectedScriptId.value = first ? String(first.id) : ''
  selectedFormat.value = first?.ps1 ? 'ps1' : (first?.hta ? 'hta' : 'ps1')
  mode.value = first ? 'script' : 'url'
}

function syncMenu() {
  if (mode.value === 'script' && !eligibleScripts.value.length) mode.value = 'url'
  if (!eligibleScripts.value.some(script => String(script.id) === String(selectedScriptId.value))) {
    selectedScriptId.value = eligibleScripts.value[0] ? String(eligibleScripts.value[0].id) : ''
  }
  const script = currentScript.value
  if (mode.value === 'script' && script && !script[selectedFormat.value]) {
    selectedFormat.value = script.ps1 ? 'ps1' : (script.hta ? 'hta' : 'ps1')
  }
}

async function loadBundle() {
  const token = ++loadToken
  bundleError.value = ''
  bundleLoading.value = true
  try {
    const loaded = await loadFirmwareBundle()
    if (token !== loadToken) return
    bundle.value = loaded
  } catch (error) {
    if (token !== loadToken) return
    bundle.value = null
    bundleError.value = errorMessage(error)
  } finally {
    if (token === loadToken) bundleLoading.value = false
  }
}

function setMode(next) {
  if (busy.value || next === mode.value) return
  mode.value = next
  supplyConfirmed.value = false
  resetOutcome()
}

function changeScript(value) {
  if (busy.value) return
  selectedScriptId.value = value
  const script = currentScript.value
  if (script && !script[selectedFormat.value]) selectedFormat.value = script.ps1 ? 'ps1' : (script.hta ? 'hta' : 'ps1')
  supplyConfirmed.value = false
  resetOutcome()
}

function setFormat(next) {
  if (busy.value || !currentScript.value?.[next]) return
  selectedFormat.value = next
  supplyConfirmed.value = false
  resetOutcome()
}

function changeImeMode(next) {
  if (busy.value || !Object.prototype.hasOwnProperty.call(HID_FIRMWARE_LAYOUT.imeModes, next)) return
  imeMode.value = next
  supplyConfirmed.value = false
  resetOutcome()
}

function selection() {
  if (mode.value === 'url') return { action: 'url', format: 'url', command: '', imeMode: imeMode.value }
  return { action: 'script', format: selectedFormat.value, command: currentCommand.value, imeMode: imeMode.value }
}

function prepareImage() {
  if (!bundle.value) throw new Error('固件信息尚未读取完成')
  return patchFirmwareImage(bundle.value.image, bundle.value.manifest, selection())
}

function downloadImage() {
  if (!canDownload.value) return
  try {
    downloadFirmwareImage(prepareImage(), 'HidKeyboard.bin')
    actionError.value = ''
    notification.value = '已下载当前镜像。可在 WCHISPStudio 中从地址 0x0000 烧录。'
  } catch (error) {
    actionError.value = errorMessage(error)
  }
}

function handleProgress(event) {
  const total = event.total || 1
  const done = Math.min(Math.max(event.done || 0, 0), total)
  if (event.phase === 'begin') progressPercent.value = 1
  else if (event.phase === 'write') progressPercent.value = 5 + Math.round((done / total) * 90)
  else if (event.phase === 'verify') progressPercent.value = 96
  else if (event.phase === 'complete') progressPercent.value = 100
  progressText.value = PHASE_LABEL[event.phase] || '正在写入配置'
  notification.value = progressText.value
}

async function connectAndUpdate() {
  if (busy.value) return
  const token = ++operationToken
  resetOutcome()
  let record
  try {
    record = encodeFirmwareRecord(bundle.value.manifest, selection())
  } catch (error) {
    actionError.value = errorMessage(error)
    return
  }
  phase.value = 'connecting'
  notification.value = '请在浏览器中选择 CH552 辅助设备…'
  let device
  try {
    device = await requestKeyboardUpdater()
    if (token !== operationToken) return
    phase.value = 'flashing'
    actionError.value = ''
    await writeKeyboardRecord(device, record, {
      supplyConfirmed: supplyConfirmed.value,
      onProgress: event => {
        if (token === operationToken) handleProgress(event)
      },
    })
    if (token !== operationToken) return
    progressPercent.value = 100
    completed.value = true
    phase.value = 'success'
    notification.value = '配置已写入；请重新插拔辅助设备，设备下次上电时会执行新动作。'
  } catch (error) {
    if (token !== operationToken) return
    phase.value = 'idle'
    notification.value = ''
    actionError.value = errorMessage(error)
  } finally {
    if (device?.opened) {
      try {
        await device.close?.()
      } catch {
        // The device can disappear while closing; the write result is already decided.
      }
    }
  }
}

async function handlePrimary() {
  if (!canStart.value) return
  await connectAndUpdate()
}

function handleCancel() {
  if (busy.value) return
  stopOperation()
  emit('close')
}

async function resetForOpen() {
  await nextTick()
  loadToken += 1
  operationToken += 1
  bundle.value = null
  bundleError.value = ''
  bundleLoading.value = false
  supplyConfirmed.value = false
  resetOutcome()
  imeMode.value = HID_FIRMWARE_LAYOUT.defaultImeMode
  chooseDefaultSelection()
  syncMenu()
  loadBundle()
}

watch(() => props.open, (open) => {
  if (open) {
    resetForOpen()
  } else {
    stopOperation()
  }
}, { immediate: true })

watch(() => props.scripts, () => {
  if (!props.open || busy.value) return
  syncMenu()
  supplyConfirmed.value = false
  resetOutcome()
}, { deep: true })
</script>

<style scoped>
.firmware-modal { display: grid; gap: 12px; min-width: 0; }
.firmware-lead, .firmware-hint { margin: 0; color: var(--text-muted); font-size: 13px; line-height: 1.7; }
.firmware-field-label { margin-top: 2px; font-size: 13px; font-weight: 600; color: var(--text); }
.firmware-mode, .firmware-format { display: flex; flex-wrap: wrap; gap: 8px; }
.firmware-choice { min-height: 34px; padding: 5px 12px; border: 1px solid var(--border); border-radius: var(--radius-control); background: var(--surface); color: var(--text); cursor: pointer; }
.firmware-choice.active { border-color: var(--primary); background: var(--surface-subtle); color: var(--primary); font-weight: 600; }
.firmware-choice:disabled { cursor: not-allowed; opacity: .55; }
.firmware-select { width: 100%; min-height: 36px; padding: 6px 10px; border: 1px solid var(--border); border-radius: var(--radius-control); background: var(--surface); color: var(--text); }
.firmware-command { display: block; max-height: 130px; overflow: auto; padding: 9px 10px; border: 1px solid var(--border); border-radius: var(--radius-control); background: var(--surface-subtle); color: var(--text); font: 12px/1.6 var(--console-mono, monospace); white-space: pre-wrap; overflow-wrap: anywhere; }
.firmware-error { margin: 0; color: var(--danger-fg); font-size: 13px; line-height: 1.6; }
.firmware-status { margin: 0; font-size: 13px; line-height: 1.6; }
.firmware-progress { height: 8px; overflow: hidden; border-radius: 999px; background: var(--surface-subtle); }
.firmware-progress-bar { height: 100%; background: var(--primary); transition: width .2s ease; }
.firmware-actions { display: flex; flex-wrap: wrap; gap: 8px; }
.firmware-link { padding: 0; border: 0; background: transparent; color: var(--primary); cursor: pointer; text-decoration: underline; }
.firmware-requirements { margin-top: 2px; font-size: 12px; }
.firmware-supply { display: flex; align-items: flex-start; gap: 8px; color: var(--text); font-size: 13px; line-height: 1.5; }
.firmware-supply input { margin-top: 3px; }
.firmware-driver-help { padding: 9px 11px; border: 1px solid var(--border); border-radius: var(--radius-control); color: var(--text-muted); font-size: 12px; line-height: 1.7; }
.firmware-driver-help summary { cursor: pointer; color: var(--text); font-weight: 600; }
.firmware-driver-help ol { margin: 8px 0 0; padding-left: 20px; }
.firmware-driver-help p { margin: 6px 0 0; }
.firmware-driver-help a { color: var(--primary); text-decoration: underline; }
@media (max-width: 480px) {
  .firmware-actions > * { flex: 1 1 100%; }
}
</style>
