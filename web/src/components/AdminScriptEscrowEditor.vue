<template>
  <a-modal
    :open="true" title="调整脚本冻结余额" ok-text="确认划转" cancel-text="取消"
    :wrap-props="{ 'aria-modal': true }" :confirm-loading="submitting"
    :ok-button-props="{ disabled: !readyToSubmit }"
    :closable="!submitting" :mask-closable="!submitting" :keyboard="!submitting"
    :cancel-button-props="{ disabled: submitting }" @ok="submit" @cancel="close"
  >
    <p>目标用户：{{ formatAdminUserIdentity(username, userId) }}。金额仅在充值本金和所选脚本冻结金之间划转，不动赠送余额。</p>
    <a-alert v-if="error" type="warning" show-icon :message="error" />
    <p v-if="loading" role="status">正在读取脚本冻结余额…</p>
    <a-form layout="vertical" autocomplete="off">
      <a-form-item label="脚本" :html-for="fieldId('script')" required>
        <select
          :id="fieldId('script')" v-model="selectedId" data-admin-escrow-script class="script-picker"
          :disabled="loading || submitting"
        >
          <option value="">请选择需要划转的脚本</option>
          <option v-for="script in scripts" :key="script.scriptId" :value="script.scriptId" :disabled="!script.modifiable">
            {{ script.name }}（¥{{ script.balance }}{{ script.modifiable ? '' : '，当前不可调整' }}）
          </option>
        </select>
        <div v-if="!loading && loaded && !scripts.some(script => script.modifiable)" class="escrow-hint">
          没有可调整的脚本。运行中、待结算或使用旧冻结金记录的脚本不可操作。
        </div>
        <div v-if="skippedCount > 0" class="escrow-hint" role="status">
          另有 {{ skippedCount }} 条格式异常的脚本记录已跳过，请刷新核对。
        </div>
        <a-button size="small" :disabled="loading || submitting" @click="loadScripts">刷新脚本冻结余额</a-button>
      </a-form-item>
      <a-form-item label="划转方向" :html-for="fieldId('direction')" required>
        <select :id="fieldId('direction')" v-model="direction" class="script-picker" :disabled="submitting">
          <option value="freeze">本金转入冻结余额</option>
          <option value="release">冻结余额返还本金</option>
        </select>
      </a-form-item>
      <a-form-item label="划转金额（元）" :html-for="fieldId('amount')" required>
        <a-input :id="fieldId('amount')" v-model:value="amount" data-admin-escrow-amount inputmode="decimal" :maxlength="19" :disabled="submitting" placeholder="最多六位小数" />
      </a-form-item>
      <a-form-item label="调整原因" :html-for="fieldId('reason')" required>
        <a-input :id="fieldId('reason')" v-model:value="reason" data-admin-escrow-reason :maxlength="200" :disabled="submitting" />
      </a-form-item>
    </a-form>
  </a-modal>
</template>

<script setup>
import { computed, onBeforeUnmount, onMounted, ref, useId, watch } from 'vue'
import { getAdminUserScriptEscrows, transferAdminUserScriptEscrow } from '@/api/UserEscrowAdminApi'
import { createIdempotencyKey } from '@/utils/requestRetry.mjs'
import { formatAdminUserIdentity } from '@/utils/adminUserIdentity.mjs'

const props = defineProps({
  userId: { type: Number, required: true },
  username: { type: String, required: true },
  isCurrent: { type: Function, required: true },
})
const emit = defineEmits(['close', 'transferred'])
const fieldPrefix = 'admin-script-escrow-' + useId()
const fieldId = name => fieldPrefix + '-' + name
const fixedSix = /^\d{1,12}\.\d{6}$/
const scripts = ref([]), skippedCount = ref(0), loaded = ref(false), loading = ref(false), submitting = ref(false), error = ref('')
const selectedId = ref(''), direction = ref('freeze'), amount = ref(''), reason = ref('')
const selected = computed(() => scripts.value.find(script => script.scriptId === selectedId.value && script.modifiable))
const validAmount = computed(() => /^\d{1,12}(?:\.\d{1,6})?$/.test(amount.value.trim()) && /[1-9]/.test(amount.value))
const readyToSubmit = computed(() => Boolean(selected.value && validAmount.value && reason.value.trim() && !loading.value && !submitting.value))
let live = true, lastAttempt = null, loadVersion = 0
const owns = () => live && props.isCurrent()

function close() {
  if (owns() && !submitting.value) emit('close')
}

function transferFailure(status, serverMessage) {
  const detail = String(serverMessage || '').trim()
  if (status === 402) return detail || '来源余额不足，未执行划转。'
  if (status === 409 || status === 404) return detail || '未完成划转，请刷新核对脚本状态及余额后再操作。'
  if (status === 400) return detail || '参数未通过校验，未执行划转。请核对金额及原因。'
  return '划转结果未确认。请刷新核对，不要按新操作重复提交。'
}

async function loadScripts() {
  if (!owns() || loading.value || submitting.value) return
  const seq = ++loadVersion
  const targetUserId = props.userId
  const ownsLoad = () => owns() && seq === loadVersion && targetUserId === props.userId
  loading.value = true
  loaded.value = false
  error.value = ''
  scripts.value = []
  skippedCount.value = 0
  try {
    const res = await getAdminUserScriptEscrows(targetUserId)
    if (!ownsLoad()) return
    if (res?.status !== 200 || !Array.isArray(res.data?.items)) {
      error.value = res?.message || '未能读取脚本冻结余额，请刷新后再操作。'
      return
    }
    const normalized = []
    let skipped = 0
    for (const script of res.data.items) {
      if (!Number.isSafeInteger(script?.scriptId) || script.scriptId <= 0 || typeof script.name !== 'string') {
        skipped += 1
        continue
      }
      const strictValid = typeof script.balance === 'string' && fixedSix.test(script.balance)
        && Number.isSafeInteger(script.revision) && script.revision > 0
        && typeof script.modifiable === 'boolean'
      normalized.push(strictValid ? script : {
        scriptId: script.scriptId,
        name: script.name,
        balance: typeof script.balance === 'string' && script.balance.trim() ? script.balance.trim() : '0.000000',
        revision: Number.isSafeInteger(script.revision) ? script.revision : 0,
        modifiable: false,
      })
    }
    scripts.value = normalized
    skippedCount.value = skipped
    if (!selected.value) selectedId.value = ''
    loaded.value = true
  } catch {
    if (ownsLoad()) error.value = '未能读取脚本冻结余额，请刷新后再操作。'
  } finally { if (ownsLoad()) loading.value = false }
}

async function submit() {
  if (!owns() || !readyToSubmit.value) return
  const script = selected.value
  const targetUserId = props.userId
  const seq = loadVersion
  const ownsSubmit = () => owns() && seq === loadVersion && targetUserId === props.userId
  const payload = { direction: direction.value, amount: amount.value.trim(), revision: script.revision, reason: reason.value.trim() }
  const fingerprint = JSON.stringify([targetUserId, script.scriptId, payload])
  if (lastAttempt?.fingerprint !== fingerprint) {
    try { lastAttempt = { fingerprint, key: createIdempotencyKey() } }
    catch { error.value = '无法生成安全请求编号，未提交划转。'; return }
  }
  submitting.value = true
  error.value = ''
  try {
    const res = await transferAdminUserScriptEscrow(targetUserId, script.scriptId, payload, lastAttempt.key)
    if (!ownsSubmit()) return
    if (res?.status === 200 && res.data?.scriptId === script.scriptId &&
      res.data.revision === script.revision + 1 && typeof res.data.balance === 'string' && fixedSix.test(res.data.balance)) {
      emit('transferred')
      return
    }
    error.value = transferFailure(res?.status, res?.message || res?.data?.message)
  } catch (failure) {
    if (ownsSubmit()) {
      error.value = transferFailure(
        failure?.response?.status ?? failure?.status,
        failure?.response?.data?.message || failure?.data?.message,
      )
    }
  } finally { if (ownsSubmit()) submitting.value = false }
}

watch(() => props.userId, () => {
  loadVersion += 1
  lastAttempt = null
  selectedId.value = ''
  amount.value = ''
  reason.value = ''
  error.value = ''
  loaded.value = false
  loading.value = false
  submitting.value = false
  scripts.value = []
  skippedCount.value = 0
  if (owns()) void loadScripts()
})

onMounted(loadScripts)
onBeforeUnmount(() => { live = false; loadVersion += 1 })
</script>

<style scoped>
.script-picker { width: 100%; min-height: 32px; padding: 3px 11px; color: var(--console-text); background: var(--console-surface); border: 1px solid var(--console-border); border-radius: var(--radius-control, 6px); }
.escrow-hint { margin: 6px 0; color: var(--console-muted); }
</style>
