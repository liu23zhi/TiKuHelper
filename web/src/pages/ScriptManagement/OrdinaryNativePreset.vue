<template>
  <ConsolePanel title="普通 Windows 原生预置" description="独立预览与导出；不改变任何脚本、运行授权或客户端状态。">
    <div data-native-preset>
      <a-button type="default" data-preset-open :aria-expanded="open" @click="toggle">
        {{ open ? '收起普通原生预置' : '查看普通原生预置' }}
      </a-button>
      <div v-if="open" class="preset-body">
        <p v-if="error" role="alert">{{ error }}</p>
        <p v-if="status" role="status">{{ status }}</p>
        <a-button v-if="error && !saved && !pending" @click="read">重试加载</a-button>
        <template v-if="saved">
          <label>已保存的原生配置（只读）
            <textarea :value="json" data-preset-preview rows="8" readonly spellcheck="false" />
          </label>
          <p v-if="saved.note">附加说明（仅文本，不写入原生配置）：</p>
          <pre v-if="saved.note" v-text="saved.note" data-preset-note />
          <a-button data-preset-download @click="download">下载预置 JSON</a-button>
          <p>下载后可用支持预置导入的原生参数生成器手动导入。这个预置包不能直接作为 EXE 配置使用。</p>
        </template>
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
            <a-button type="primary" html-type="submit" :disabled="pending">保存共享预置</a-button>
          </fieldset>
        </form>
      </div>
    </div>
  </ConsolePanel>
</template>

<script setup>
import { computed, onBeforeUnmount, ref } from 'vue'
import request from '@/utils/request'

const props = defineProps({ admin: Boolean, entry: { type: Object, required: true } })
const prefix = 'common.settings.windows-panel-'
const schema = 'ordinary-native-options/v1'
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
let mounted = true
onBeforeUnmount(() => { mounted = false })

function ownRequest(entry) { return mounted && entry === props.entry && entry.isCurrent() }
function install(data) {
  if (data?.schema !== schema || typeof data.note !== 'string' || typeof data.config?.dataDir !== 'string') return false
  const settings = data.config.settings
  if (typeof settings?.[prefix + 'enabled'] !== 'boolean' || typeof settings[prefix + 'collapsed'] !== 'boolean'
    || !Number.isInteger(settings[prefix + 'top']) || !Number.isInteger(settings[prefix + 'right'])
    || !Number.isInteger(settings[prefix + 'width']) || !['pink', 'blue', 'green'].includes(settings[prefix + 'theme'])) return false
  // Project only the known schema. Keep the separate note out of the EXE JSON.
  const safe = { schema, config: { dataDir: data.config.dataDir, settings: {} }, note: data.note }
  for (const field of ['enabled', 'collapsed', 'top', 'right', 'width', 'theme']) safe.config.settings[prefix + field] = settings[prefix + field]
  saved.value = safe
  draft.value = props.admin ? JSON.parse(JSON.stringify(safe)) : null
  return true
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
  if (!ownRequest(entry) || !props.admin || pending.value || !draft.value) return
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
.preset-body { display: grid; gap: 12px; margin-top: 12px; overflow-wrap: anywhere; }
.preset-body > button { justify-self: start; }
.preset-body label { display: block; }
.preset-body textarea, .preset-body input:not([type=checkbox]) { display: block; width: 100%; }
.preset-body textarea { resize: vertical; }
.preset-body :is(input, textarea, select) { color: inherit; background: var(--console-surface); }
.preset-body pre { white-space: pre-wrap; }
.preset-body fieldset { display: grid; gap: 8px; min-width: 0; }
.preset-body fieldset > button { justify-self: start; }
.preset-fields { display: grid; gap: 8px; grid-template-columns: repeat(auto-fit, minmax(min(9rem, 100%), 1fr)); }
</style>
