<template>
  <a-modal
    :open="open"
    title="更新固件到辅助设备"
    width="700px"
    :footer="null"
    :closable="!busy"
    :mask-closable="!busy"
    :keyboard="!busy"
    :onCancel="handleCancel"
    :wrap-props="{ 'aria-modal': true }"
  >
    <div class="firmware-modal">
      <aside v-if="isAdmin" class="firmware-maintenance" data-firmware-admin-console aria-label="管理员 CH552 WebHID 维护台">
        <a
          href="/firmware/ch552-webhid/flash.html"
          target="_blank"
          rel="noopener noreferrer"
          aria-label="CH552 WebHID 维护台（新标签页打开）"
        >CH552 WebHID 维护台 <span aria-hidden="true">↗</span></a>
        <p class="firmware-hint">
          仅管理员可见。支持自定义测试固件烧录、Boot0 手动升级、清空数据分区，以及下载完整 14 KiB BIN/HEX 镜像（配合 WCHISPStudio 恢复无 BootLoader 或损坏设备）。
        </p>
      </aside>

      <p class="firmware-lead">
        通过 WebHID 一键更新新版 CH552（BootLoader + OnlyA）辅助设备：点击下方更新按钮后，系统会自动读取芯片唯一标识（SN）并核验授权、自动判断是否需要同步升级 BootLoader 与应用固件、自动完成重启与烧录，并将所选命令配置写入设备。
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
          :aria-checked="mode === 'long'"
          :class="{ active: mode === 'long' }"
          :disabled="busy || bundleLoading"
          data-firmware-mode="long"
          @click="setMode('long')"
        >写入长命令</button>
        <button
          type="button"
          role="radio"
          class="firmware-choice"
          :aria-checked="mode === 'short'"
          :class="{ active: mode === 'short' }"
          :disabled="busy || bundleLoading"
          data-firmware-mode="short"
          @click="setMode('short')"
        >写入短命令</button>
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

      <template v-if="mode === 'long' || mode === 'short'">
        <label class="firmware-field-label" for="firmware-script-select">
          选择脚本（{{ mode === 'short' ? '仅显示已启用且有效的短命令' : '显示当前页可用长命令' }}）
        </label>
        <select
          id="firmware-script-select"
          class="firmware-select"
          :value="selectedScriptId"
          :disabled="busy || listBusy || bundleLoading || !eligibleScripts.length"
          @change="changeScript($event.target.value)"
        >
          <option v-if="!eligibleScripts.length" value="">
            {{ mode === 'short' ? '当前页没有可用的短命令，请先在列表中生成或开启短命令授权' : '当前页没有可写入的长命令' }}
          </option>
          <option v-for="script in eligibleScripts" :key="script.id" :value="String(script.id)">{{ script.name }}</option>
        </select>
        <ConsolePageControls label="固件脚本分页" :page="page" :has-next="hasNext" :busy="busy || listBusy" @change="$emit('changePage', $event)" />

        <div class="firmware-field-label">命令下载格式（默认选择兼容性最高的方式）</div>
        <div class="firmware-format" role="radiogroup" aria-label="命令下载格式">
          <button
            v-for="fmt in SCRIPT_COMMAND_FORMATS"
            :key="fmt.key"
            type="button"
            role="radio"
            class="firmware-choice"
            :aria-checked="selectedFormat === fmt.key"
            :class="{ active: selectedFormat === fmt.key }"
            :disabled="busy || !currentCommandSet?.[fmt.key]"
            :data-firmware-format="fmt.key"
            @click="setFormat(fmt.key)"
          >
            {{ fmt.label }}
          </button>
        </div>
        <p v-if="selectedFormatMeta" class="firmware-hint">{{ selectedFormatMeta.description }}</p>

        <a-alert
          v-if="serverUsageSummary"
          :type="serverUsageSummary.alertType"
          show-icon
          class="firmware-usage-alert"
          data-firmware-server-uses
          :message="serverUsageSummary.title"
          :description="serverUsageSummary.description"
        />

        <code class="firmware-command">{{ currentCommand || '暂无可用指令' }}</code>
        <p v-if="commandError" class="firmware-error" role="alert">{{ commandError }}</p>
      </template>

      <template v-else>
        <p class="firmware-hint">
          该模式将设备恢复为打开默认网站。设备重启或重新插拔后，会通过 Windows 运行框（Win+R）输入默认网址并回车打开。
        </p>
        <code class="firmware-command">{{ defaultUrl }}</code>
      </template>

      <section class="firmware-section" aria-label="辅助设备本地使用次数限制">
        <div class="firmware-field-label">辅助设备本地使用次数</div>
        <div class="firmware-uses-row">
          <div class="firmware-mode" role="radiogroup" aria-label="本地使用次数模式">
            <button
              type="button"
              role="radio"
              class="firmware-choice"
              :aria-checked="!finiteUses"
              :class="{ active: !finiteUses }"
              :disabled="busy"
              data-firmware-uses-mode="unlimited"
              @click="setFiniteUses(false)"
            >无限次（默认）</button>
            <button
              type="button"
              role="radio"
              class="firmware-choice"
              :aria-checked="finiteUses"
              :class="{ active: finiteUses }"
              :disabled="busy"
              data-firmware-uses-mode="limited"
              @click="setFiniteUses(true)"
            >限定使用次数</button>
          </div>
          <label v-if="finiteUses" class="firmware-uses-input-wrap" for="firmware-max-uses">
            <span>最多可用</span>
            <input
              id="firmware-max-uses"
              v-model.number="deviceMaxUses"
              type="number"
              min="1"
              max="65535"
              step="1"
              class="firmware-number-input"
              data-firmware-max-uses
              :disabled="busy"
              @input="resetOutcome"
            />
            <span>次（1–65535）</span>
          </label>
        </div>
        <a-alert
          v-if="finiteUses"
          type="warning"
          show-icon
          data-firmware-wipe-warning
          message="达到设定使用次数后将自动清空设备数据"
          description="CH552 本地计数达到上限时，设备将立即自动清空业务固件与命令配置数据（含 OnlyA 与配置区），仅保留 BootLoader 分区。清空后须重新通过本页烧录方可恢复使用。"
        />
        <p v-else class="firmware-hint">
          默认不限制设备本地使用次数；如需发放临时受控设备，可切换为“限定使用次数”，达到上限后自动清空数据，仅保留 BootLoader 分区。
        </p>
        <p v-if="maxUsesError" class="firmware-error" role="alert">{{ maxUsesError }}</p>
      </section>

      <section class="firmware-section" aria-label="USB 显示名称">
        <label class="firmware-field-label" for="firmware-usb-name">USB 设备显示名称（可选，留空保持不变）</label>
        <input
          id="firmware-usb-name"
          v-model="usbProductName"
          type="text"
          maxlength="32"
          class="firmware-text-input"
          data-firmware-usb-name
          :placeholder="`留空保持当前名称（默认 ${defaultName}）`"
          :disabled="busy"
          @input="resetOutcome"
        />
        <p v-if="nameError" class="firmware-error" role="alert">{{ nameError }}</p>
      </section>

      <div v-if="bundle" class="firmware-meta" data-firmware-server-meta>
        <span>服务端当前固件：<strong>v{{ bundle.version }}</strong></span>
        <span>BootLoader (Boot0)：<code>v{{ bundle.boot0Version }} (ABI v{{ bundle.boot0Abi }})</code></span>
        <span>应用固件 (OnlyA)：<code>v{{ bundle.appVersion }}</code></span>
        <span v-if="detectedSn">已连接 SN：<code>{{ detectedSn }}</code></span>
      </div>

      <p class="firmware-hint">
        设备采用标准键码输入：输入前若 CapsLock 未开启则自动开启以绕过中文输入法，使用 Shift 输入小写字母，完成后恢复原有 CapsLock 状态。
      </p>

      <div v-if="bundleError" class="firmware-error" role="alert">
        {{ bundleError }}
        <button type="button" class="firmware-link" :disabled="busy || bundleLoading" @click="loadBundle">重试读取固件</button>
      </div>
      <p v-else-if="bundleLoading" class="firmware-hint" role="status">正在读取服务端 CH552 固件清单…</p>

      <p v-if="actionError" class="firmware-error" role="alert">{{ actionError }}</p>
      <p v-if="notification" class="firmware-status" role="status" aria-live="polite">{{ notification }}</p>

      <div
        v-if="busy || completed"
        class="firmware-progress"
        role="progressbar"
        aria-label="固件与配置更新进度"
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
        <a-button v-if="!busy" data-firmware-close @click="handleCancel">关闭</a-button>
      </div>

      <p class="firmware-hint firmware-requirements">
        需要桌面版 Chrome 或 Edge，并在 HTTPS 或 localhost 下打开。更新过程中如检测到 BootLoader 需要升级，只需点击一次更新并选择设备，软件将自动完成 BootLoader 迁移、重启、应用固件烧录与配置写入，全程请勿拔出设备。
      </p>
    </div>
  </a-modal>
</template>

<script setup>
import { computed, nextTick, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import {
  HID_FIRMWARE_LAYOUT,
  encodeConfigV2,
  encodeUsbProductName,
} from '@/utils/hidFirmwareImage.mjs'
import {
  authorizeAuxDeviceSn,
  downloadAuxFirmwarePart,
  loadCurrentFirmwareInfo,
} from '@/utils/hidFirmwareBundle.mjs'
import { updateCh552Device } from '@/utils/hidKeyboardUpdater.mjs'
import {
  DEFAULT_SCRIPT_COMMAND_FORMAT,
  SCRIPT_COMMAND_FORMATS,
  hasAnyScriptCommand,
} from '@/utils/scriptManagementHelpers.mjs'
import ConsolePageControls from '@/components/ConsolePageControls.vue'

const props = defineProps({
  open: Boolean,
  scripts: { type: Array, default: () => [] },
  isAdmin: Boolean,
  page: { type: Number, default: 1 },
  hasNext: Boolean,
  listBusy: Boolean,
})
const emit = defineEmits(['close', 'changePage'])

const mode = ref('long')
const selectedScriptId = ref('')
const selectedFormat = ref(DEFAULT_SCRIPT_COMMAND_FORMAT)
const finiteUses = ref(false)
const deviceMaxUses = ref(1)
const usbProductName = ref('')
const bundle = shallowRef(null)
const bundleLoading = ref(false)
const bundleError = ref('')
const actionError = ref('')
const notification = ref('')
const phase = ref('idle')
const completed = ref(false)
const progressPercent = ref(0)
const detectedSn = ref('')

let loadToken = 0
let operationToken = 0
let bundleAbort = null
let operationAbort = null

function abortBundleLoad() {
  if (bundleAbort) {
    bundleAbort.abort()
    bundleAbort = null
  }
}

function stopOperation() {
  operationToken += 1
  if (operationAbort) {
    operationAbort.abort()
    operationAbort = null
  }
  phase.value = 'idle'
}

const busy = computed(() => !['idle', 'success'].includes(phase.value))

const eligibleScripts = computed(() => {
  const list = Array.isArray(props.scripts) ? props.scripts : []
  if (mode.value === 'short') {
    return list.filter(script => script && hasAnyScriptCommand(script.shortCommands))
  }
  return list.filter(script => script && hasAnyScriptCommand(script.longCommands))
})

const currentScript = computed(() =>
  eligibleScripts.value.find(script => String(script.id) === String(selectedScriptId.value)) || null,
)

const currentCommandSet = computed(() => {
  if (!currentScript.value) return null
  return mode.value === 'short' ? currentScript.value.shortCommands : currentScript.value.longCommands
})

const currentGrant = computed(() => {
  if (!currentScript.value) return null
  return mode.value === 'short' ? currentScript.value.shortGrant : currentScript.value.longGrant
})

const currentCommand = computed(() => {
  if (mode.value === 'url' || !currentCommandSet.value) return ''
  return currentCommandSet.value[selectedFormat.value] || ''
})

const selectedFormatMeta = computed(() =>
  SCRIPT_COMMAND_FORMATS.find(item => item.key === selectedFormat.value) || null,
)

const defaultUrl = computed(() => bundle.value?.manifest?.defaultUrl || HID_FIRMWARE_LAYOUT.defaultUrl)
const defaultName = computed(() => bundle.value?.manifest?.defaultName || HID_FIRMWARE_LAYOUT.defaultName)
const maxCommandBytes = computed(() =>
  bundle.value?.manifest?.partitions?.config?.maxCommandBytes || HID_FIRMWARE_LAYOUT.partitions.config.maxCommandBytes,
)

function formatDateTime(value) {
  if (!value) return '永久有效'
  const d = new Date(value)
  return Number.isNaN(d.getTime()) ? String(value) : d.toLocaleString('zh-CN', { hour12: false })
}

const serverUsageSummary = computed(() => {
  if (mode.value === 'url' || !currentScript.value) return null
  const grant = currentGrant.value
  const label = mode.value === 'short' ? '短命令' : '长命令'
  if (!grant) {
    return {
      alertType: 'info',
      title: `${label}使用次数提醒`,
      description: `服务端授权使用次数取决于该脚本的「${label}授权设置」；请确认剩余次数与有效期充足后再烧录到辅助设备。`,
    }
  }
  const used = Number(grant.usedCount) || 0
  const max = Number(grant.maxUses) || 0
  const expiryText = grant.expiresAt ? `有效期至 ${formatDateTime(grant.expiresAt)}` : '永久有效'
  if (max > 0) {
    const remaining = Math.max(0, max - used)
    return {
      alertType: remaining <= 3 ? 'warning' : 'info',
      title: `${label}服务端授权使用次数提醒：已用 ${used} / ${max} 次，剩余 ${remaining} 次`,
      description: `当前${label}${expiryText}。服务端在客户端成功激活会话时计 1 次；次数用完或过期后辅助设备无法继续启动，请在「${label}授权设置」中调整。`,
    }
  }
  return {
    alertType: mode.value === 'short' ? 'warning' : 'info',
    title: `${label}服务端授权使用次数提醒：已用 ${used} 次 · 服务端不限次数`,
    description: `当前${label}${expiryText}。${mode.value === 'short' ? '短命令通常设置了较短有效期，请留意有效期并在需要时搭配下方本地使用次数限制。' : '如需限制辅助设备端触发次数，可在下方设置本地使用次数上限。'}`,
  }
})

const maxUsesError = computed(() => {
  if (!finiteUses.value) return ''
  const v = Number(deviceMaxUses.value)
  if (!Number.isInteger(v) || v < 1 || v > HID_FIRMWARE_LAYOUT.partitions.config.maxUsesLimit) {
    return `本地使用次数须为 1 至 ${HID_FIRMWARE_LAYOUT.partitions.config.maxUsesLimit} 的整数`
  }
  return ''
})

const nameError = computed(() => {
  if (!usbProductName.value.trim()) return ''
  try {
    encodeUsbProductName(usbProductName.value)
    return ''
  } catch (error) {
    return error?.message || 'USB 显示名称无效'
  }
})

const commandError = computed(() => {
  if (mode.value === 'url') return ''
  if (!bundle.value) return bundleError.value ? '' : '正在读取服务端固件清单'
  if (!currentScript.value) {
    return mode.value === 'short' ? '当前页没有可用的短命令' : '当前页没有可写入的长命令'
  }
  if (!currentCommand.value) return '所选下载格式暂不可用，请切换其他格式或刷新列表'
  if (currentCommand.value.length > maxCommandBytes.value) {
    return `命令长度 ${currentCommand.value.length} 字节，超过设备可写入上限 ${maxCommandBytes.value} 字节`
  }
  for (let i = 0; i < currentCommand.value.length; i += 1) {
    const code = currentCommand.value.charCodeAt(i)
    if (code < 0x20 || code > 0x7e) return '命令包含不支持的非 ASCII 字符'
  }
  return ''
})

const browserMessage = computed(() => {
  if (typeof window === 'undefined') return '当前页面环境缺少 WebHID 接口'
  if (!window.isSecureContext) return '请使用 HTTPS 或 localhost 打开本页后再更新固件'
  if (!navigator.hid) return '当前浏览器没有 WebHID，请使用桌面版 Chrome 或 Edge'
  return ''
})

const scriptPageLoading = computed(() => mode.value !== 'url' && props.listBusy)
const canStart = computed(() =>
  !busy.value
  && !scriptPageLoading.value
  && !completed.value
  && !bundleLoading.value
  && Boolean(bundle.value)
  && !browserMessage.value
  && !commandError.value
  && !maxUsesError.value
  && !nameError.value,
)

const primaryLabel = computed(() => {
  if (completed.value) return '已完成更新'
  if (phase.value === 'connecting') return '正在连接辅助设备…'
  if (phase.value === 'authorizing') return '正在校验设备授权…'
  if (phase.value === 'upgrading_boot0') return '正在自动升级 BootLoader…'
  if (phase.value === 'flashing_onlya' || phase.value === 'confirming_trial') return '正在更新应用固件…'
  if (busy.value) return '正在写入配置并重启…'
  return '一键更新辅助设备'
})

function errorMessage(error) {
  const msg = error && typeof error === 'object' && 'message' in error ? error.message : String(error || '')
  return msg || '操作未完成，请重试'
}

function resetOutcome() {
  actionError.value = ''
  notification.value = ''
  progressPercent.value = 0
  completed.value = false
  if (!busy.value) phase.value = 'idle'
}

function pickBestFormat(commandSet) {
  if (!commandSet) return DEFAULT_SCRIPT_COMMAND_FORMAT
  for (const meta of SCRIPT_COMMAND_FORMATS) {
    if (commandSet[meta.key]) return meta.key
  }
  return DEFAULT_SCRIPT_COMMAND_FORMAT
}

function chooseDefaultSelection() {
  const list = Array.isArray(props.scripts) ? props.scripts : []
  const firstLong = list.find(s => s && hasAnyScriptCommand(s.longCommands))
  const firstShort = list.find(s => s && hasAnyScriptCommand(s.shortCommands))
  if (firstLong) {
    mode.value = 'long'
    selectedScriptId.value = String(firstLong.id)
    selectedFormat.value = pickBestFormat(firstLong.longCommands)
  } else if (firstShort) {
    mode.value = 'short'
    selectedScriptId.value = String(firstShort.id)
    selectedFormat.value = pickBestFormat(firstShort.shortCommands)
  } else {
    mode.value = 'url'
    selectedScriptId.value = ''
    selectedFormat.value = DEFAULT_SCRIPT_COMMAND_FORMAT
  }
}

function syncMenu() {
  if (mode.value === 'url') return
  if (!eligibleScripts.value.some(script => String(script.id) === String(selectedScriptId.value))) {
    selectedScriptId.value = eligibleScripts.value[0] ? String(eligibleScripts.value[0].id) : ''
  }
  const cmds = currentCommandSet.value
  if (cmds && !cmds[selectedFormat.value]) {
    selectedFormat.value = pickBestFormat(cmds)
  }
}

async function loadBundle() {
  abortBundleLoad()
  const token = ++loadToken
  const controller = typeof AbortController !== 'undefined' ? new AbortController() : null
  bundleAbort = controller
  bundleError.value = ''
  bundleLoading.value = true
  try {
    const loaded = await loadCurrentFirmwareInfo(globalThis.fetch, {
      signal: controller?.signal,
      timeoutMs: 15000,
    })
    if (token !== loadToken) return
    bundle.value = loaded
  } catch (error) {
    if (token !== loadToken || controller?.signal?.aborted) return
    bundle.value = null
    bundleError.value = errorMessage(error)
  } finally {
    if (bundleAbort === controller) bundleAbort = null
    if (token === loadToken) bundleLoading.value = false
  }
}

function setMode(next) {
  if (busy.value || next === mode.value) return
  mode.value = next
  syncMenu()
  resetOutcome()
}

function changeScript(value) {
  if (busy.value) return
  selectedScriptId.value = value
  syncMenu()
  resetOutcome()
}

function setFormat(next) {
  if (busy.value || !currentCommandSet.value?.[next]) return
  selectedFormat.value = next
  resetOutcome()
}

function setFiniteUses(enabled) {
  if (busy.value) return
  finiteUses.value = Boolean(enabled)
  if (finiteUses.value && (!Number.isInteger(Number(deviceMaxUses.value)) || Number(deviceMaxUses.value) < 1)) {
    deviceMaxUses.value = 1
  }
  resetOutcome()
}

function buildConfigSelection() {
  const maxUses = finiteUses.value ? Number(deviceMaxUses.value) : 0
  if (mode.value === 'url') {
    return { action: 'url', format: 'url', command: '', maxUses }
  }
  return {
    action: 'script',
    format: selectedFormat.value,
    command: currentCommand.value,
    maxUses,
  }
}

async function handlePrimary() {
  if (!canStart.value) return
  const token = ++operationToken
  resetOutcome()
  detectedSn.value = ''
  const selection = buildConfigSelection()
  try {
    // Pre-validate locally before invoking WebHID device picker.
    encodeConfigV2(bundle.value.manifest, selection)
    if (usbProductName.value.trim()) encodeUsbProductName(usbProductName.value)
  } catch (error) {
    actionError.value = errorMessage(error)
    return
  }

  const controller = typeof AbortController !== 'undefined' ? new AbortController() : null
  operationAbort = controller
  phase.value = 'connecting'
  notification.value = '请在浏览器中选择 CH552 辅助设备…'

  try {
    const result = await updateCh552Device({
      manifest: bundle.value.manifest,
      config: selection,
      productName: usbProductName.value.trim(),
      signal: controller?.signal,
      authorizeDevice: (info) => authorizeAuxDeviceSn(info, globalThis.fetch, {
        forFlash: true,
        signal: controller?.signal,
        timeoutMs: 15000,
      }),
      downloadPart: (name, sn) => downloadAuxFirmwarePart(name, bundle.value.manifest, {
        sn,
        fetchImpl: globalThis.fetch,
        signal: controller?.signal,
        timeoutMs: 25000,
      }),
      onProgress: (ev) => {
        if (token !== operationToken) return
        if (ev.sn) detectedSn.value = ev.sn
        if (ev.phase) phase.value = ev.phase
        if (Number.isFinite(ev.percent)) progressPercent.value = ev.percent
        if (ev.message) notification.value = ev.message
      },
    })
    if (token !== operationToken) return
    detectedSn.value = result.sn || detectedSn.value
    progressPercent.value = 100
    completed.value = true
    phase.value = 'success'
  } catch (error) {
    if (token !== operationToken || controller?.signal?.aborted) return
    phase.value = 'idle'
    notification.value = ''
    actionError.value = errorMessage(error)
  } finally {
    if (operationAbort === controller) operationAbort = null
  }
}

function handleCancel() {
  if (busy.value) return
  stopOperation()
  emit('close')
}

async function resetForOpen() {
  await nextTick()
  abortBundleLoad()
  loadToken += 1
  stopOperation()
  bundle.value = null
  bundleError.value = ''
  bundleLoading.value = false
  detectedSn.value = ''
  finiteUses.value = false
  deviceMaxUses.value = 1
  usbProductName.value = ''
  resetOutcome()
  chooseDefaultSelection()
  syncMenu()
  loadBundle()
}

watch(() => props.open, (open) => {
  if (open) {
    resetForOpen()
  } else {
    abortBundleLoad()
    loadToken += 1
    stopOperation()
  }
}, { immediate: true })

watch(() => props.scripts, () => {
  if (!props.open || busy.value) return
  const prevKey = `${mode.value}:${selectedScriptId.value}:${selectedFormat.value}:${currentCommand.value}`
  syncMenu()
  const nextKey = `${mode.value}:${selectedScriptId.value}:${selectedFormat.value}:${currentCommand.value}`
  if (nextKey !== prevKey) resetOutcome()
}, { deep: true })

onBeforeUnmount(() => {
  abortBundleLoad()
  loadToken += 1
  stopOperation()
})
</script>

<style scoped>
.firmware-modal { display: grid; gap: 12px; min-width: 0; }
.firmware-maintenance {
  display: grid;
  gap: 4px;
  min-width: 0;
  padding: 10px 12px;
  background: var(--surface-subtle);
  border: 1px solid var(--border);
  border-radius: var(--radius-control);
}
.firmware-maintenance a {
  justify-self: start;
  color: var(--primary);
  font-weight: 600;
  text-decoration: underline;
  text-underline-offset: .2em;
}
.firmware-lead, .firmware-hint { margin: 0; color: var(--text-muted); font-size: 13px; line-height: 1.65; }
.firmware-field-label { margin-top: 2px; font-size: 13px; font-weight: 600; color: var(--text); }
.firmware-mode, .firmware-format { display: flex; flex-wrap: wrap; gap: 8px; }
.firmware-choice {
  min-height: 34px;
  padding: 5px 12px;
  border: 1px solid var(--border);
  border-radius: var(--radius-control);
  background: var(--surface);
  color: var(--text);
  cursor: pointer;
  font-size: 13px;
}
.firmware-choice.active {
  border-color: var(--primary);
  background: var(--surface-subtle);
  color: var(--primary);
  font-weight: 600;
}
.firmware-choice:disabled { cursor: not-allowed; opacity: .55; }
.firmware-select, .firmware-text-input {
  width: 100%;
  min-height: 36px;
  padding: 6px 10px;
  border: 1px solid var(--border);
  border-radius: var(--radius-control);
  background: var(--surface);
  color: var(--text);
}
.firmware-section {
  display: grid;
  gap: 8px;
  padding: 10px 12px;
  border: 1px solid var(--border);
  border-radius: var(--radius-control);
  background: var(--surface-subtle);
}
.firmware-uses-row { display: flex; flex-wrap: wrap; align-items: center; gap: 10px; }
.firmware-uses-input-wrap { display: inline-flex; align-items: center; gap: 6px; font-size: 13px; color: var(--text); }
.firmware-number-input {
  width: 110px;
  min-height: 34px;
  padding: 4px 8px;
  border: 1px solid var(--border);
  border-radius: var(--radius-control);
  background: var(--surface);
  color: var(--text);
}
.firmware-meta {
  display: flex;
  flex-wrap: wrap;
  gap: 6px 14px;
  padding: 8px 10px;
  border-radius: var(--radius-control);
  background: var(--surface-subtle);
  border: 1px solid var(--border);
  font-size: 12px;
  color: var(--text-muted);
}
.firmware-command {
  display: block;
  max-height: 130px;
  overflow: auto;
  padding: 9px 10px;
  border: 1px solid var(--border);
  border-radius: var(--radius-control);
  background: var(--surface-subtle);
  color: var(--text);
  font: 12px/1.6 var(--console-mono, monospace);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.firmware-error { margin: 0; color: var(--danger-fg); font-size: 13px; line-height: 1.6; }
.firmware-status { margin: 0; font-size: 13px; line-height: 1.6; color: var(--text); }
.firmware-progress { height: 8px; overflow: hidden; border-radius: 999px; background: var(--surface-subtle); }
.firmware-progress-bar { height: 100%; background: var(--primary); transition: width .2s ease; }
.firmware-actions { display: flex; flex-wrap: wrap; gap: 8px; }
.firmware-link { padding: 0; border: 0; background: transparent; color: var(--primary); cursor: pointer; text-decoration: underline; }
.firmware-requirements { margin-top: 2px; font-size: 12px; }
@media (max-width: 480px) {
  .firmware-actions > * { flex: 1 1 100%; }
}
</style>
