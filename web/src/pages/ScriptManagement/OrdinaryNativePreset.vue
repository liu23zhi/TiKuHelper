<template>
  <ConsolePanel title="普通 Windows 原生预置" description="独立预览与导出；不改变任何脚本、运行授权或客户端状态。">
    <div data-native-preset>
      <a-button type="default" data-preset-open aria-haspopup="dialog" :aria-expanded="open" @click="toggle">
        {{ open ? '收起普通原生预置' : '查看普通原生预置' }}
      </a-button>
      <a-modal :open="open" :get-container="false" :footer="null" title="普通原生预置设置"
        width="min(920px, calc(100vw - 32px))" :mask-closable="false" @cancel="toggle">
        <div v-if="open" class="preset-body">
          <p v-if="error" role="alert">{{ error }}</p>
          <p v-if="status" role="status">{{ status }}</p>
          <a-button v-if="error && !saved && !pending" @click="read">重试加载</a-button>
          <form v-if="admin && draft" @submit.prevent="save">
            <fieldset :disabled="pending">
              <legend>编辑共享预置</legend>
              <p>所有已登录用户均可读取。请勿填写密码、密钥或个人信息。</p>
              <label>数据目录 <input v-model="draft.config.dataDir" name="dataDir" maxlength="1023" required></label>
              <div class="preset-fields">
                <label><input v-model="draft.config.settings[prefix + 'enabled']" type="checkbox"> 显示面板</label>
                <label><input v-model="draft.config.settings[prefix + 'collapsed']" type="checkbox"> 面板初始折叠</label>
                <label>顶部距离 <input v-model.number="draft.config.settings[prefix + 'top']" type="number" min="0" max="10000" required></label>
                <label>右侧距离 <input v-model.number="draft.config.settings[prefix + 'right']" type="number" min="0" max="10000" required></label>
                <label>宽度 <input v-model.number="draft.config.settings[prefix + 'width']" type="number" min="320" max="800" required></label>
                <label>主题
                  <select v-model="draft.config.settings[prefix + 'theme']">
                    <option value="pink">粉色</option><option value="blue">蓝色</option><option value="green">绿色</option>
                  </select>
                </label>
              </div>
              <label>附加说明（可选） <textarea v-model="draft.note" name="note" maxlength="2048" rows="3" /></label>
              <div class="preset-json-editors">
                <div class="preset-json-source">
                  <label>手动编辑主参数 JSON
                    <textarea :value="jsonInput ?? draftJson" :aria-invalid="Boolean(jsonError)"
                      :aria-describedby="jsonError ? jsonErrorId : undefined" data-preset-json-input
                      rows="10" spellcheck="false" @input="editJson" />
                  </label>
                  <div class="preset-json-actions">
                    <a-button data-preset-json-apply :disabled="jsonInput === null" @click="applyJson">校验并应用</a-button>
                    <a-button data-preset-json-reset :disabled="jsonInput === null" @click="resetJson">还原为当前草稿</a-button>
                  </div>
                  <p v-if="jsonError" :id="jsonErrorId" role="alert" data-preset-json-error>{{ jsonError }}</p>
                  <p v-else-if="jsonInput !== null" role="status">主参数有尚未应用的修改。</p>
                </div>
                <label>当前草稿预览（只读）
                  <textarea :value="draftJson" data-preset-draft-preview rows="10" readonly spellcheck="false" />
                </label>
              </div>
              <a-button type="primary" html-type="submit" :disabled="pending || jsonInput !== null">保存共享预置</a-button>
            </fieldset>
          </form>
          <template v-if="saved">
            <label>已保存的原生配置（只读）
              <textarea :value="json" data-preset-preview rows="8" readonly spellcheck="false" />
            </label>
            <p v-if="saved.note">已保存的附加说明（仅文本）</p>
            <pre v-if="saved.note" v-text="saved.note" data-preset-note />
            <a-button data-preset-download @click="download">下载预置 JSON</a-button>
            <p>下载后可用支持预置导入的原生参数生成器手动导入。这个预置包不能直接作为 EXE 配置使用。</p>
          </template>
        </div>
      </a-modal>
    </div>
  </ConsolePanel>
</template>

<script setup>
import { computed, onBeforeUnmount, ref, useId } from 'vue'
import request from '@/utils/request'

const props = defineProps({ admin: Boolean, entry: { type: Object, required: true } })
const prefix = 'common.settings.windows-panel-'
const schema = 'ordinary-native-options/v1'
const panelFields = ['enabled', 'collapsed', 'top', 'right', 'width', 'theme']
const numberLimits = { top: [0, 10000], right: [0, 10000], width: [320, 800] }
const numberKeys = new Set(Object.keys(numberLimits).map(key => prefix + key))
const maxConfigBytes = 32 * 1024
// Validation messages are fixed by the preset endpoint; other response details are not UI copy.
const validationMessages = new Set([
  '普通原生预置不符合配置格式',
  '普通原生预置不符合配置格式：说明最多 2048 个 UTF-16 单元，不能含 NUL',
  '普通原生预置不符合配置格式：请输入有效的普通 Windows 数据目录',
  '普通原生预置不符合配置格式：面板开关、位置、宽度或主题无效',
  '无法读取预置内容',
  '预置内容过大',
])
const open = ref(false)
const operation = ref('')
const pending = computed(() => Boolean(operation.value))
const savedConfirmed = ref(false)
const status = computed(() => operation.value === 'save' ? '正在保存…'
  : operation.value === 'load' ? '正在加载…'
    : savedConfirmed.value ? '已保存共享预置。' : '')
const saved = ref(null)
const draft = ref(null)
const error = ref('')
const json = computed(() => saved.value ? JSON.stringify(saved.value.config, null, 2) : '')
const draftJson = computed(() => draft.value ? JSON.stringify(draft.value.config, null, 2) : '')
const jsonInput = ref(null)
const jsonError = ref('')
const jsonErrorId = useId()
let mounted = true
onBeforeUnmount(() => { mounted = false })

function ownRequest(entry) { return mounted && entry === props.entry && entry.isCurrent() }
function install(data) {
  if (data?.schema !== schema || typeof data.note !== 'string' || typeof data.config?.dataDir !== 'string') return false
  const settings = data.config.settings
  if (!validPanel(settings)) return false
  // Project only the known schema. Keep the separate note out of the EXE JSON.
  const safe = { schema, config: { dataDir: data.config.dataDir, settings: {} }, note: data.note }
  for (const field of panelFields) safe.config.settings[prefix + field] = settings[prefix + field]
  saved.value = safe
  draft.value = props.admin ? JSON.parse(JSON.stringify(safe)) : null
  resetJson()
  return true
}

function exactKeys(object, keys) {
  return object !== null && typeof object === 'object' && !Array.isArray(object)
    && Object.keys(object).length === keys.length && keys.every(key => Object.hasOwn(object, key))
}

function validPanel(settings) {
  return typeof settings?.[prefix + 'enabled'] === 'boolean' && typeof settings[prefix + 'collapsed'] === 'boolean'
    && ['pink', 'blue', 'green'].includes(settings[prefix + 'theme'])
    && Object.entries(numberLimits).every(([name, [min, max]]) => {
      const value = settings[prefix + name]
      return Number.isInteger(value) && value >= min && value <= max
    })
}

function validDataDir(value) {
  if (typeof value !== 'string' || !value || value.length > 1023 || value.trim() !== value || value.startsWith('-')
    || /[\uD800-\uDFFF"<>|?*!%^&;$]/u.test(value)) return false
  for (const character of value) {
    const code = character.codePointAt(0)
    if (code < 32 || code === 127) return false
  }
  const path = value.replace(/\//g, '\\')
  const driveRoot = /^[A-Za-z]:\\/u.test(path)
  const unc = /^\\\\([^\\]+)\\([^\\]+)(?:\\(.*))?$/u.exec(path)
  const uncRoot = unc && !['.', '..'].includes(unc[1]) && !['.', '..', 'pipe', 'mailslot'].includes(unc[2].toLowerCase())
  if ((path.startsWith('\\') && !uncRoot) || (path.includes(':') && (!driveRoot || path.slice(2).includes(':')))) return false
  const rest = driveRoot ? path.slice(3) : uncRoot ? unc[3] || '' : path
  return rest.split('\\').every(part => !part || part === '.' || part === '..'
    || (!/[ .]$/u.test(part) && !/^(?:CON|PRN|AUX|NUL|COM[1-9¹²³]|LPT[1-9¹²³])(?:\.|$)/iu.test(part)))
}

// JSON.parse checks syntax but discards duplicate keys and integer spelling.
// Preserve the same checks as the local generator and preset API.
function checkJsonTokens(text) {
  const tokens = text.match(/"(?:[^"\\]|\\[\s\S])*"|[{}:,]|\[|\]|-?(?:0|[1-9]\d*)(?:\.\d+)?(?:[eE][+-]?\d+)?|true|false|null/gu) || []
  const levels = []
  for (let i = 0; i < tokens.length; i++) {
    const token = tokens[i]
    if (token === '{') levels.push(new Set())
    else if (token === '[') levels.push(null)
    else if (token === '}' || token === ']') levels.pop()
    else if (token[0] === '"' && tokens[i + 1] === ':') {
      const key = JSON.parse(token)
      const names = levels.at(-1)
      if (names.has(key)) throw new Error('主参数包含重复字段。')
      names.add(key)
      if (numberKeys.has(key) && !/^-?(?:0|[1-9]\d*)$/u.test(tokens[i + 2])) {
        throw new Error('面板位置和宽度须使用整数。')
      }
    }
  }
}

function editJson(event) {
  jsonInput.value = event.target.value
  jsonError.value = ''
}

function resetJson() {
  jsonInput.value = null
  jsonError.value = ''
}

function applyJson() {
  if (!ownRequest(props.entry) || !props.admin || !draft.value || pending.value || jsonInput.value === null) return
  const source = jsonInput.value
  if (source.length > maxConfigBytes || new TextEncoder().encode(source).length > maxConfigBytes) {
    jsonError.value = '主参数 JSON 超过 32 KiB。'
    return
  }
  let config
  try {
    config = JSON.parse(source)
  } catch {
    jsonError.value = '主参数须为有效的 JSON。'
    return
  }

  if (!exactKeys(config, ['dataDir', 'settings']) || !exactKeys(config.settings, panelFields.map(key => prefix + key))) {
    jsonError.value = '主参数字段须与当前草稿中的数据目录和六项面板设置一致。'
    return
  }
  if (!validDataDir(config.dataDir)) {
    jsonError.value = '请输入有效的普通 Windows 数据目录。'
    return
  }
  if (!validPanel(config.settings)) {
    jsonError.value = '面板开关、位置、宽度或主题无效。'
    return
  }
  try {
    checkJsonTokens(source)
  } catch (validationError) {
    jsonError.value = validationError.message
    return
  }
  draft.value.config = config
  resetJson()
}
async function read() {
  const entry = props.entry
  if (!ownRequest(entry) || pending.value) return
  error.value = ''
  operation.value = 'load'
  try {
    const result = await request({ url: '/api/ordinary-native-preset', method: 'get', errorFeedback: 'local' })
    if (!ownRequest(entry)) return
    if (result.status !== 200 || !install(result.data)) {
      error.value = result.status === 403 ? '无权限查看普通原生预置。请核对当前账号。' : '加载普通原生预置失败，请重试。'
    }
  } catch {
    if (ownRequest(entry)) error.value = '加载普通原生预置失败，请重试。'
  } finally {
    if (ownRequest(entry)) operation.value = ''
  }
}
function toggle() {
  if (!ownRequest(props.entry)) return
  open.value = !open.value
  if (!open.value) savedConfirmed.value = false
  else if (!saved.value) void read()
}
async function save() {
  const entry = props.entry
  if (!ownRequest(entry) || !props.admin || pending.value || !draft.value || jsonInput.value !== null) return
  error.value = ''
  savedConfirmed.value = false
  operation.value = 'save'
  try {
    const result = await request({ url: '/api/admin/ordinary-native-preset', method: 'put',
      data: JSON.parse(JSON.stringify(draft.value)), errorFeedback: 'local' })
    if (!ownRequest(entry)) return
    if (result.status === 200 && install(result.data)) savedConfirmed.value = open.value
    else if (result.status === 403) error.value = '无权限保存共享预置。请核对当前账号。'
    else if ([400, 413].includes(result.status) && validationMessages.has(result.message)) error.value = result.message + '，请修改后重试。'
    else error.value = '保存结果未确认，请先刷新核对。'
  } catch {
    if (ownRequest(entry)) error.value = '保存结果未确认，请先刷新核对。'
  } finally {
    if (ownRequest(entry)) operation.value = ''
  }
}
function download() {
  if (!ownRequest(props.entry) || !saved.value) return
  const url = URL.createObjectURL(new Blob([JSON.stringify(saved.value, null, 2) + '\n'], { type: 'application/json' }))
  const link = document.createElement('a')
  link.href = url
  link.download = 'ordinary-native-preset.json'
  link.click()
  setTimeout(() => URL.revokeObjectURL(url), 0)
}
</script>

<style scoped>
.preset-body { display: grid; gap: 16px; overflow-wrap: anywhere; }
.preset-body > button { justify-self: start; }
.preset-body p { margin: 0; }
.preset-body label { display: block; }
.preset-body textarea, .preset-body input:not([type=checkbox]) { display: block; width: 100%; }
.preset-body textarea { resize: vertical; }
.preset-body :is(input, textarea, select) { color: inherit; background: var(--console-surface); }
.preset-body pre { white-space: pre-wrap; }
.preset-body fieldset { display: grid; gap: 8px; min-width: 0; }
.preset-body fieldset > button { justify-self: start; }
.preset-fields { display: grid; gap: 8px; grid-template-columns: repeat(auto-fit, minmax(min(9rem, 100%), 1fr)); }
.preset-json-editors { display: grid; gap: 12px; grid-template-columns: repeat(auto-fit, minmax(min(18rem, 100%), 1fr)); }
.preset-json-source { display: grid; gap: 8px; min-width: 0; }
.preset-json-editors textarea { font-family: ui-monospace, monospace; }
.preset-json-actions { display: flex; flex-wrap: wrap; gap: 8px; }
</style>
