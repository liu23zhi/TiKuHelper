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
        辅助设备是 CH552 HID 键盘。写入长命令后，插入设备会自动运行；写入默认网页时，会通过 Windows 的 Win+R 打开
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
          该模式只恢复默认网站。设备复位后会自动打开 Windows 运行框，输入网址并回车，使用默认浏览器打开。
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
        aria-label="固件更新进度"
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
          v-if="canUseManual && !busy && !completed && phase !== 'waiting-bootloader'"
          data-firmware-manual
          :disabled="bundleLoading"
          @click="chooseBootloaderAndFlash"
        >我已进入引导模式，选择设备并写入</a-button>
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
        需要桌面版 Chrome 或 Edge，并在 HTTPS 或 localhost 下打开。Windows 首次连接引导设备需要为其准备 WinUSB 驱动；浏览器会先请求访问辅助设备，再请求选择引导设备。
        设备更新后会自动复位，约两秒后执行所选动作。可手动按住 BOOT 键重新插入设备进入引导模式。
        「下载镜像（.bin）」会生成包含当前配置的 14 KiB 原始 BIN 文件（<code>HidKeyboard.bin</code>），供 WCHISPStudio 等工具在地址 <code>0x0000</code> 手动烧录。
      </p>
      <details class="firmware-driver-help" data-firmware-driver-help>
        <summary>Windows 提示 USBDevice Access denied 或设备代码 10 时</summary>
        <ol>
          <li>关闭 WCHISPTool、Zadig 以及其他占用设备的程序和浏览器标签页，只保留当前页面。</li>
          <li>让 CH552 进入引导模式；以管理员身份运行 <a href="https://zadig.akeo.ie/" target="_blank" rel="noopener noreferrer">Zadig</a>，打开 <code>Options → List All Devices</code>，选择 <code>4348:55E0</code> 或 <code>1A86:55E0</code> 引导设备。</li>
          <li>把目标驱动设为 WinUSB，点击 Replace Driver / Install Driver。只对引导设备操作，不要给应用模式的 <code>1209:C55D</code> 键盘替换驱动。</li>
          <li>重新插拔设备，回到本页点击「我已进入引导模式，选择设备并写入」；后续更新会复用已授权设备。</li>
        </ol>
        <p>这一步是在 Windows 上绑定 WinUSB；驱动绑定需要在 Windows 侧完成，网页会提示步骤。</p>
        <p><strong>如果设备管理器显示 <code>USB Module</code>（WinChipHead）且状态为代码 10：</strong>这是 Windows 没有正常启动 WinUSB 引导设备。先关闭占用程序，卸载设备及其驱动，换直连 USB 口或 USB 2.0 集线器，重新进入引导模式后再试。部分 Windows 11 版本上，Windows 启动 WCH bootloader 的 WinUSB 设备会返回 <code>0xC0000001</code>；此时网页 WebUSB 会停在这一步，请换一台能正常启动该设备的电脑完成网页烧录，或在当前电脑改用 CH375 驱动配合 WCHISPStudio 烧录。也可以点击「下载镜像」保存当前配置，再用 WCHISPStudio 手动烧录。</p>
      </details>
    </div>
  </a-modal>
</template>

<script setup>
import { computed, nextTick, ref, shallowRef, watch } from 'vue'
import { HID_FIRMWARE_LAYOUT, patchFirmwareImage } from '@/utils/hidFirmwareImage.mjs'
import { loadFirmwareBundle } from '@/utils/hidFirmwareBundle.mjs'
import { enterCh552Bootloader, requestCh552HidDevice } from '@/utils/hidKeyFirmware.mjs'
import { downloadFirmwareImage } from '@/utils/firmwareDownload.mjs'
import { isPlaintextHTACommand } from '@/utils/scriptManagementHelpers.mjs'
import {
  WebUsbIspTransport,
  authorizedBootloaderDevices,
  programCh552,
  requestBootloaderTransport,
} from '@/utils/ch552Isp.mjs'

const props = defineProps({
  open: Boolean,
  scripts: { type: Array, default: () => [] },
})
const emit = defineEmits(['close'])

const PHASE_LABEL = Object.freeze({
  identify: '正在识别辅助设备',
  'read-config': '正在读取辅助设备信息',
  erase: '正在擦除固件',
  write: '正在写入固件',
  verify: '正在校验固件',
  reset: '正在重启辅助设备',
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
const phase = ref('idle')
const completed = ref(false)
const progressPercent = ref(0)
const progressText = ref('')
let loadToken = 0
let operationToken = 0

const busy = computed(() => ['connecting', 'selecting', 'flashing'].includes(phase.value))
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
  if (typeof window === 'undefined') return '当前页面环境缺少 USB 连接接口'
  if (!window.isSecureContext) return '请使用 HTTPS 或 localhost 打开本页后再更新固件'
  if (!navigator.hid || !navigator.usb) return '当前浏览器没有 WebHID/WebUSB，请使用桌面版 Chrome 或 Edge'
  return ''
})
const canUseManual = computed(() => !browserMessage.value && Boolean(bundle.value) && !commandError.value)
const canStart = computed(() => !busy.value && !completed.value && !bundleLoading.value && Boolean(bundle.value) && !browserMessage.value && !commandError.value)
const canDownload = computed(() => !busy.value && !bundleLoading.value && Boolean(bundle.value) && !commandError.value)
const primaryLabel = computed(() => {
  if (completed.value) return '已完成'
  if (phase.value === 'waiting-bootloader') return '选择引导设备并开始写入'
  if (phase.value === 'connecting') return '正在连接辅助设备…'
  if (phase.value === 'selecting') return '正在打开引导设备…'
  if (phase.value === 'flashing') return '正在更新固件…'
  return '更新固件到辅助设备'
})

function errorMessage(error) {
  const message = error && typeof error === 'object' && 'message' in error ? error.message : String(error || '')
  return message || '操作未完成，请重试'
}

function usbAccessHint(error) {
  const message = errorMessage(error)
  if (!/USBDevice/i.test(message) || !/Access denied|SecurityError/i.test(message)) return ''
  return 'Windows 拒绝把引导设备交给浏览器：请关闭 WCHISPTool、Zadig 和其他占用设备的程序，用 Zadig 只给 4348:55E0 / 1A86:55E0 安装 WinUSB，重新插拔后再试；若设备管理器里的该设备显示代码 10，请看下方的驱动帮助'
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
  resetOutcome()
}

function changeScript(value) {
  if (busy.value) return
  selectedScriptId.value = value
  const script = currentScript.value
  if (script && !script[selectedFormat.value]) selectedFormat.value = script.ps1 ? 'ps1' : (script.hta ? 'hta' : 'ps1')
  resetOutcome()
}

function setFormat(next) {
  if (busy.value || !currentScript.value?.[next]) return
  selectedFormat.value = next
  resetOutcome()
}

function changeImeMode(next) {
  if (busy.value || !Object.prototype.hasOwnProperty.call(HID_FIRMWARE_LAYOUT.imeModes, next)) return
  imeMode.value = next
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
  if (event.phase === 'identify') progressPercent.value = 3
  else if (event.phase === 'read-config') progressPercent.value = 6
  else if (event.phase === 'erase') progressPercent.value = 15
  else if (event.phase === 'write') progressPercent.value = 15 + Math.round((done / total) * 65)
  else if (event.phase === 'verify') progressPercent.value = 80 + Math.round((done / total) * 17)
  else if (event.phase === 'reset') progressPercent.value = 99
  progressText.value = PHASE_LABEL[event.phase] || '正在更新固件'
  notification.value = progressText.value
}

async function flashWithTransport(transport, image) {
  phase.value = 'flashing'
  actionError.value = ''
  progressPercent.value = 0
  try {
    await programCh552(transport, image, {
      maxImageSize: bundle.value.manifest.imageSize,
      onProgress: handleProgress,
    })
    progressPercent.value = 100
    completed.value = true
    phase.value = 'success'
    notification.value = '固件已更新，设备复位后会自动执行所选动作。'
  } finally {
    await transport.close?.()
  }
}

async function waitForAuthorizedBootloader(timeoutMs = 1500) {
  const deadline = Date.now() + timeoutMs
  while (Date.now() < deadline) {
    const devices = await authorizedBootloaderDevices(navigator.usb, bundle.value.manifest.usb.bootloader)
    if (devices.length) {
      const transport = new WebUsbIspTransport(devices[0])
      await transport.open()
      return transport
    }
    await new Promise(resolve => setTimeout(resolve, 250))
  }
  return null
}

async function connectAndFlash() {
  if (busy.value) return
  const token = ++operationToken
  resetOutcome()
  let image
  try {
    image = prepareImage()
  } catch (error) {
    actionError.value = errorMessage(error)
    return
  }
  phase.value = 'connecting'
  notification.value = '请选择辅助设备，随后为引导设备授权。'
  try {
    const manifest = bundle.value.manifest
    const alreadyAuthorized = await authorizedBootloaderDevices(navigator.usb, manifest.usb.bootloader)
    if (alreadyAuthorized.length) {
      const transport = new WebUsbIspTransport(alreadyAuthorized[0])
      await transport.open()
      await flashWithTransport(transport, image)
      return
    }
    const hid = await requestCh552HidDevice()
    if (token !== operationToken) return
    await enterCh552Bootloader(hid)
    if (token !== operationToken) return
    phase.value = 'selecting'
    notification.value = '正在等待辅助设备进入引导模式…'
    const transport = await waitForAuthorizedBootloader()
    if (token !== operationToken) return
    if (!transport) {
      phase.value = 'waiting-bootloader'
      notification.value = '设备已进入引导模式。请点击“选择引导设备并开始写入”，首次使用需要允许浏览器访问。'
      return
    }
    await flashWithTransport(transport, image)
  } catch (error) {
    if (token !== operationToken) return
    phase.value = 'idle'
    const usbHint = usbAccessHint(error)
    actionError.value = usbHint
      ? `${errorMessage(error)}。${usbHint}。`
      : `${errorMessage(error)}。若设备已手动进入引导模式，可点击“我已进入引导模式，选择设备并写入”。`
  }
}

async function chooseBootloaderAndFlash() {
  if (busy.value) return
  let image
  try {
    image = prepareImage()
  } catch (error) {
    actionError.value = errorMessage(error)
    return
  }
  const token = ++operationToken
  resetOutcome()
  phase.value = 'selecting'
  notification.value = '请在浏览器中选择 WCH 引导设备。'
  try {
    const transport = await requestBootloaderTransport(navigator.usb, bundle.value.manifest.usb.bootloader)
    if (token !== operationToken) {
      await transport.close?.()
      return
    }
    await flashWithTransport(transport, image)
  } catch (error) {
    if (token !== operationToken) return
    phase.value = 'idle'
    const usbHint = usbAccessHint(error)
    actionError.value = usbHint
      ? `${errorMessage(error)}。${usbHint}。`
      : `${errorMessage(error)}。请确认引导设备已连接，且 Windows 已为其准备 WinUSB 驱动。`
  }
}

async function handlePrimary() {
  if (phase.value === 'waiting-bootloader') {
    await chooseBootloaderAndFlash()
    return
  }
  if (!canStart.value) return
  await connectAndFlash()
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
.firmware-driver-help { padding: 9px 11px; border: 1px solid var(--border); border-radius: var(--radius-control); color: var(--text-muted); font-size: 12px; line-height: 1.7; }
.firmware-driver-help summary { cursor: pointer; color: var(--text); font-weight: 600; }
.firmware-driver-help ol { margin: 8px 0 0; padding-left: 20px; }
.firmware-driver-help p { margin: 6px 0 0; }
.firmware-driver-help a { color: var(--primary); text-decoration: underline; }
@media (max-width: 480px) {
  .firmware-actions > * { flex: 1 1 100%; }
}
</style>
