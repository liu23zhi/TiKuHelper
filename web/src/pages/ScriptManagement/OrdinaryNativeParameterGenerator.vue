<template>
  <section class="generator" :aria-labelledby="titleId" data-native-parameter-generator>
    <header>
      <h3 :id="titleId">原生 EXE 参数生成器</h3>
      <p>仅在本弹窗生成普通 Windows 会话的 CLI 文本与原生 JSON。不会保存预置、写入本机配置或运行程序。</p>
    </header>
    <div class="generator-layout">
      <fieldset class="generator-card">
        <legend>普通会话设置</legend>
        <div class="generator-actions">
          <a-button size="small" html-type="button" data-native-load-preset :disabled="!savedConfig"
            @click="loadSaved">载入已保存的预置</a-button>
        </div>
        <p class="generator-help">可手动载入共享设置。本机 EXE 路径不会载入或保存。</p>
        <label>原生 EXE 绝对路径
          <input v-model="fields.nativePath" class="ant-input" name="nativePath" maxlength="1023"
            autocomplete="off" placeholder="C:\Tools\chaoxing_plus.exe" :required="!output.jsonOnly">
        </label>
        <label>数据目录
          <input v-model="fields.dataDir" class="ant-input" name="generatorDataDir" maxlength="1023"
            :aria-describedby="titleId + '-data-dir'" autocomplete="off" required>
        </label>
        <p :id="titleId + '-data-dir'" class="generator-help">默认目录 <code>{{ defaultDataDir }}</code> 位于 EXE 同级。可指定本机盘符绝对路径，其他相对路径以启动时的工作目录为准。数据目录不支持网络共享路径。</p>
        <div class="generator-options">
          <label><input v-model="fields.enabled" name="generatorPanelEnabled" type="checkbox"> 显示面板</label>
          <label><input v-model="fields.collapsed" name="generatorPanelCollapsed" type="checkbox"> 面板初始折叠</label>
        </div>
        <div class="generator-numbers">
          <label v-for="({ name, label, field }) in numericFields" :key="name">{{ label }}
            <input :value="fields[name]" class="ant-input" :name="field" type="number" inputmode="numeric"
              :min="numberLimits[name][0]" :max="numberLimits[name][1]" step="1" required
              @input="fields[name] = $event.target.value">
          </label>
        </div>
        <label>主题
          <select v-model="fields.theme" class="ant-input" name="generatorPanelTheme">
            <option value="pink">粉色</option><option value="blue">蓝色</option><option value="green">绿色</option>
          </select>
        </label>
        <OrdinaryNativeAdvancedFields v-model:settings="fields.advanced" />
        <p class="generator-help" aria-live="polite">{{ output.error }}</p>
      </fieldset>
      <div class="generator-card">
        <label>原生 CLI
          <textarea ref="cliPreview" :value="output.cli" class="ant-input" data-native-output-cli rows="4"
            readonly spellcheck="false" />
        </label>
        <p v-if="output.jsonOnly" class="generator-help" role="status">已选的普通浏览器会话偏好仅支持原生 JSON，不能通过普通 CLI 完整表达，请复制或下载 JSON。</p>
        <p v-else class="generator-help">CLI 使用 Win32 参数格式，请勿作为 Shell 脚本运行。</p>
        <div class="generator-actions">
          <a-button size="small" html-type="button" data-native-copy-cli :disabled="!output.cli"
            @click="copy('cli')">复制 CLI 文本</a-button>
        </div>
        <label>原生 JSON
          <textarea ref="jsonPreview" :value="output.json" class="ant-input" data-native-output-json rows="8"
            readonly spellcheck="false" />
        </label>
        <p v-if="output.jsonOnly" class="generator-help">请使用已支持这些偏好的普通 Windows EXE，将下载的 chaoxing-plus.json 放在 EXE 同目录后正常打开首页。</p>
        <div class="generator-actions">
          <a-button size="small" html-type="button" data-native-copy-json :disabled="!output.json"
            @click="copy('json')">复制 JSON</a-button>
          <a-button size="small" html-type="button" data-native-export-config :disabled="!output.json"
            @click="download">下载原生 JSON</a-button>
        </div>
        <p v-if="feedback" class="generator-help" aria-live="polite">{{ feedback }}</p>
      </div>
    </div>
  </section>
</template>

<script setup>
import { computed, reactive, ref, useId, watch } from 'vue'
import OrdinaryNativeAdvancedFields from './OrdinaryNativeAdvancedFields.vue'
import { buildOrdinaryNativeOutputs, defaultDataDir, getAdvancedSettings, numberLimits, panelFields, panelPrefix } from './ordinaryNativePresetExports.mjs'

const props = defineProps({ savedConfig: Object })
const titleId = useId()
const fields = reactive({ nativePath: '', dataDir: defaultDataDir, enabled: true, collapsed: true,
  top: 16, right: 16, width: 460, theme: 'pink', advanced: {} })
const numericFields = [
  { name: 'top', label: '顶部距离', field: 'generatorPanelTop' },
  { name: 'right', label: '右侧距离', field: 'generatorPanelRight' },
  { name: 'width', label: '宽度', field: 'generatorPanelWidth' },
]
const cliPreview = ref(null)
const jsonPreview = ref(null)
const feedback = ref('')

const output = computed(() => {
  try {
    return { ...buildOrdinaryNativeOutputs(fields), error: '' }
  } catch (error) {
    return { cli: '', json: '', error: error.message }
  }
})
watch(output, () => { feedback.value = '' }, { flush: 'sync' })

function loadSaved() {
  const config = props.savedConfig
  if (!config) return
  fields.dataDir = config.dataDir
  for (const field of panelFields) fields[field] = config.settings[panelPrefix + field]
  fields.advanced = getAdvancedSettings(config.settings)
}

async function copy(kind) {
  const value = output.value[kind]
  if (!value) return
  try {
    await navigator.clipboard.writeText(value)
    if (output.value[kind] === value) feedback.value = kind === 'cli' ? '已复制 CLI 文本。' : '已复制原生 JSON。'
  } catch {
    if (output.value[kind] !== value) return
    const preview = kind === 'cli' ? cliPreview.value : jsonPreview.value
    if (!preview) return
    preview.focus()
    preview.select()
    feedback.value = '浏览器未允许自动复制。已选中文本，请手动复制。'
  }
}

function download() {
  if (!output.value.json) return
  const href = URL.createObjectURL(new Blob([output.value.json + '\n'], { type: 'application/json' }))
  const link = document.createElement('a')
  link.href = href
  link.download = 'chaoxing-plus.json'
  link.click()
  setTimeout(() => URL.revokeObjectURL(href), 0)
}
</script>

<style scoped>
.generator { display: grid; gap: 12px; }
.generator h3 { margin: 0 0 4px; }
.generator-layout { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(20rem, 100%), 1fr)); gap: 12px; }
.generator-card { display: grid; align-content: start; gap: 8px; min-width: 0; margin: 0; padding: 12px;
  border: 1px solid var(--console-border); border-radius: 8px; }
.generator-card legend { float: none; width: auto; margin: 0; padding: 0 4px; color: inherit; font-size: inherit; font-weight: 600; }
.generator-card input:not([type=checkbox]), .generator-card select, .generator-card textarea { display: block; width: 100%; }
.generator-card textarea { font-family: ui-monospace, monospace; }
.generator-options, .generator-actions { display: flex; flex-wrap: wrap; gap: 8px 12px; }
.generator-numbers { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(6rem, 100%), 1fr)); gap: 8px; }
.generator-help { font-size: .875em; line-height: 1.5; }
</style>
