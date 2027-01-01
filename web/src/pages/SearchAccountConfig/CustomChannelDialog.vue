<template>
  <a-modal open :get-container="false" :title="titles[mode]" :width="640" :mask-closable="false"
    :confirm-loading="busy" :cancel-button-props="{ disabled: busy }" :closable="!busy" :keyboard="!busy"
    :ok-text="mode === 'probe' ? '发起测试' : mode === 'delete' ? '删除渠道' : '保存渠道'"
    :ok-button-props="{ danger: mode === 'delete' }" @ok="submit" @cancel="close">
    <template v-if="mode === 'delete'">
      删除「{{ record.providerLabel }}」后，新的搜题请求无法使用该渠道。已产生的账单将保留原名称。
    </template>
    <a-form v-else-if="mode === 'probe'" layout="vertical">
      <a-alert type="warning" show-icon message="仅测试已保存的模板，可能产生上游费用。不会写入用户账单或收录题目。" />
      <a-form-item label="测试题目">
        <a-textarea v-model:value="question" :rows="3" :disabled="busy" />
      </a-form-item>
      <a-form-item label="选项（每行一个，可留空）">
        <a-textarea v-model:value="options" :rows="3" :disabled="busy" />
      </a-form-item>
      <a-alert v-if="testResult" type="info" :message="testResult" />
    </a-form>
    <a-form v-else layout="vertical">
      <a-form-item label="渠道名称" required><a-input v-model:value="label" :maxlength="128" :disabled="busy" /></a-form-item>
      <a-form-item label="请求地址" :html-for="fieldPrefix + '-url'" required>
        <label :for="fieldPrefix + '-method'" class="sr-only">请求方法</label>
        <a-input-group compact>
          <a-select :id="fieldPrefix + '-method'" v-model:value="method" :disabled="busy" style="width: 106px" :options="[{ value: 'GET' }, { value: 'POST' }]" />
          <a-input :id="fieldPrefix + '-url'" v-model:value="url" aria-required="true" :disabled="busy" style="width: calc(100% - 106px)" placeholder="https://example.com/search" />
        </a-input-group>
        <a-checkbox :checked="!!origin && origin === confirmedOrigin" :disabled="!origin || busy"
          @change="confirmedOrigin = $event.target.checked ? origin : ''">我确认允许访问该内网服务 {{ origin }}</a-checkbox>
        <div class="hint">公网服务无需勾选。修改主机、协议或端口后需重新确认。</div>
      </a-form-item>
      <a-form-item label="查询参数（每行一个，格式为 名称=值）">
        <a-textarea v-model:value="query" :rows="2" :disabled="busy" placeholder="q=${question}" />
      </a-form-item>
      <a-form-item label="请求头（每行一个，格式为 名称: 值）">
        <a-textarea v-model:value="headers" :rows="2" :disabled="busy" placeholder="Content-Type: application/json" />
      </a-form-item>
      <a-form-item v-if="method === 'POST'" label="请求正文（JSON 或表单）">
        <a-textarea v-model:value="body" :rows="4" :disabled="busy" placeholder='{"question":"${question}","options":"${options}","type":"${type}"}' />
      </a-form-item>
      <p class="hint" v-text="variables" />
      <a-form-item label="答案提取路径（GJSON）" required>
        <a-input v-model:value="answer" :disabled="busy" placeholder="result.answers.0.0" />
      </a-form-item>
      <a-form-item label="多答案分隔符"><a-input v-model:value="separator" :disabled="busy" placeholder="#" /></a-form-item>
      <a-alert v-if="mode === 'create'" type="info" show-icon message="新渠道的直接调用和 AI 调用均默认关闭。保存后可先测试，再按需开启。" />
    </a-form>
    <a-alert v-if="error || failure" type="error" show-icon :message="error || failure" />
  </a-modal>
</template>

<script setup>
import { computed, ref, useId, watch } from 'vue'

const props = defineProps({
  mode: { type: String, required: true },
  record: { type: Object, default: () => ({}) },
  busy: Boolean, failure: String, testResult: String,
})
const emit = defineEmits(['submit', 'close'])
const titles = { create: '新增自定义渠道', edit: '编辑自定义渠道', probe: '测试已保存的渠道', delete: '删除自定义渠道' }
const variables = '可用变量为 ${question}、${type}、${options}、${courseName}。JSON 中请用双引号包住变量，选项会自动转成数组，题型会转成整数。'
const template = props.record?.template || {}
const label = ref(props.record?.providerLabel || '')
const fieldPrefix = 'custom-channel-' + useId()
const method = ref(template.method || 'GET')
const url = ref(template.url || '')
const headers = ref((template.headers || []).map(item => `${item.key}: ${item.value}`).join('\n'))
const query = ref((template.query || []).map(item => `${item.key}=${item.value}`).join('\n'))
const body = ref(template.body || '')
const answer = ref(template.answer || '')
const separator = ref(template.separator || '#')
const question = ref('1 + 1 等于多少？')
const options = ref('')
const confirmedOrigin = ref(props.record?.confirmedOrigin || '')
const error = ref('')
const origin = computed(() => {
  try {
    const parsed = new URL(url.value.trim())
    return ['http:', 'https:'].includes(parsed.protocol) && !parsed.username && !parsed.password && !/[{}$]/.test(parsed.host) ? parsed.origin : ''
  } catch { return '' }
})
watch(origin, () => { confirmedOrigin.value = '' }, { flush: 'sync' })

function splitFields(text, delimiter) {
  return text.split(/\r?\n/).filter(line => line.trim()).map(line => {
    const index = line.indexOf(delimiter)
    if (index <= 0 || !line.slice(0, index).trim()) throw new Error()
    return { key: line.slice(0, index).trim(), value: line.slice(index + 1).trim() }
  })
}
function close() { if (!props.busy) emit('close') }
function submit() {
  if (props.busy) return
  error.value = ''
  if (props.mode === 'delete') { emit('submit', {}); return }
  if (props.mode === 'probe') {
    if (!question.value.trim()) { error.value = '请填写测试题目。'; return }
    const choices = options.value.split(/\r?\n/).map(value => value.trim()).filter(Boolean)
    emit('submit', { question: question.value.trim(), options: choices, type: choices.length ? 1 : -1 })
    return
  }
  if (!label.value.trim() || !origin.value || !answer.value.trim()) { error.value = '请填写渠道名称、固定的 HTTP 或 HTTPS 地址和答案提取路径。'; return }
  try {
    const request = {
      method: method.value, url: url.value.trim(), headers: splitFields(headers.value, ':'),
      query: splitFields(query.value, '='), body: method.value === 'POST' ? body.value : '',
      answer: answer.value.trim(), separator: separator.value || '#',
    }
    if (/^\s*[{[]/.test(request.body)) JSON.parse(request.body.replaceAll('${type}', '0'))
    emit('submit', { providerLabel: label.value.trim(), confirmedOrigin: confirmedOrigin.value, template: request })
  } catch { error.value = '请检查请求头、查询参数或 JSON 正文格式。' }
}
</script>

<style scoped>
.sr-only { position: absolute; width: 1px; height: 1px; overflow: hidden; clip-path: inset(50%); }
.hint { color: var(--console-muted); font-size: 13px; line-height: 1.7; overflow-wrap: anywhere; }
</style>
