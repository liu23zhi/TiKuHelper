<template>
  <div v-if="accountMounted" :key="accountKey" ref="accountSurface" class="console-page search-account-page" :onInputCapture="accountEntry.guardNative" :onChangeCapture="accountEntry.guardNative" :onClickCapture="accountEntry.guardNative">
    <ConsolePageHeading title="默认账号配置" description="直接答题优先查本地，未命中时并发检索，按提供可用答案的渠道分别计费。AI 检索按实际提供可用候选的次数计费。">
      <template #actions><a-space wrap>
        <a-button :disabled="!canEditRows" :onClick="accountEntry.bind(openDialog, 'create', null)">新增自定义渠道</a-button>
        <a-button :loading="tabLoading" :disabled="!canManageConfigs() || accountDraining || savingAll" :onClick="accountEntry.bind(handleSearchAccountConfigs)">刷新</a-button>
        <a-button type="primary" :loading="savingAll" :disabled="!canManageConfigs() || accountDraining || !configsLoaded || tabLoading || savingAll" :onClick="accountEntry.bind(onSaveAll)">保存全部配置</a-button>
      </a-space></template>
    </ConsolePageHeading>
    <a-alert v-if="!canManageConfigs()" type="warning" show-icon class="page-alert" message="当前身份尚未确认或无默认账号配置管理权限，请重新登录管理员账号。" />
    <section v-if="readFailure" class="page-alert" data-search-account-read-feedback>
      <RequestFailureAlert :key="readFailureContextKey" :failure="readFailure" :message="configsError" :busy="tabLoading" :retryable="true" :context-key="readFailureContextKey" :is-current="isCurrentReadFailure" @retry="handleSearchAccountConfigs" />
    </section>
    <a-alert v-else-if="configsError" type="error" show-icon class="page-alert" :message="configsError" />
    <a-alert v-if="hasUnsavedChanges" type="warning" show-icon class="page-alert" message="有未保存的更改，离开或刷新前请先保存。" />
    <section v-if="saveFailure" class="page-alert" data-search-account-save-feedback>
      <RequestFailureAlert :key="saveFailureContextKey" :failure="saveFailure" :message="saveFailureText" :busy="savingAll" :context-key="saveFailureContextKey" :is-current="isCurrentSaveFailure" />
    </section>
    <ConsolePanel title="渠道配置" description="每题上限为 0 表示不限次数。AI 检索未命中或失败也会占用一次额度，命中请求内缓存不重复计费。">
    <a-alert
      type="info"
      show-icon
      class="page-alert"
      message="已启用的渠道会自动使用已保存的凭据。请求中自带的凭据优先，匿名请求不能使用系统凭据和本地题库。"
    />
    <a-alert
      v-if="aiConfigDisabled"
      type="warning"
      show-icon
      class="page-alert"
      data-ai-config-disabled-alert
      message="「AI 搜索配置」页当前未开启 AI 搜索总开关"
      description="即使此处已开启 AI 搜索的「允许调用」，AI 搜题请求仍不会生效。请前往「AI 搜索配置」开启「是否启用」。"
    >
      <template #action>
        <a-button size="small" type="primary" ghost :disabled="!canManageConfigs() || accountDraining" :onClick="accountEntry.bind(goToAIConfig)">
          去开启 AI 搜索
        </a-button>
      </template>
    </a-alert>
    <ConsoleTableShell label="题库默认账号配置"><a-table
      bordered
      :data-source="accountDraining ? drainingRows : dataSource"
      :columns="columns"
      :loading="tabLoading"
      :pagination="false"
      row-key="provider"
      table-layout="fixed"
      :scroll="{ x: sumTableColumnWidths(columns) }"
    >
      <template #bodyCell="{ column, record }">
        <div v-if="column.key === 'providerLabel'" class="config-cell">
          <strong>{{ record.providerLabel }}</strong><code>{{ record.provider }}</code>
        </div>
        <div v-else-if="column.key === 'defaultParameter'" class="config-cell">
          <div class="config-cell-text">{{ buildSearchAccountDefaultParameterHint(record) }}</div>
          <template v-if="record.provider === 'ai'">
            <div v-if="record.aiConfigEnabled === false" class="config-cell-warning" data-ai-config-disabled-inline>
              AI 搜索配置页已关闭「是否启用」，当前不会生效
            </div>
            <a-button type="primary" ghost class="config-ai-button" :disabled="!canManageConfigs() || accountDraining" :onClick="accountEntry.bind(goToAIConfig)">前往 AI 搜索配置页</a-button>
          </template>
          <a-button v-else-if="record.template" :disabled="!canEditRows" :onClick="accountEntry.bind(openDialog, 'edit', record)">编辑请求模板</a-button>
          <template v-else-if="record.tokenKey">
            <a-input-password :value="record.tokenValue" v-on="{ 'update:value': accountEntry.bind(updateConfig, record, 'tokenValue') }" :disabled="!canManageConfigs() || accountDraining || !configsLoaded || savingAll" :aria-label="(record.providerLabel || record.provider) + ' 默认 Token'" placeholder="请输入默认 Token" />
            <a-button type="link" size="small" danger :disabled="!canEditRows || !record.tokenValue" :onClick="accountEntry.bind(clearCredential, record)">
              {{ record.clearToken ? '保存后清空' : '清空凭据' }}
            </a-button>
          </template>
        </div>
        <div v-else-if="column.key === 'unitPrice'" class="config-cell">
          <div class="config-cell-text">{{ buildSearchAccountUnitPriceHint(record) }}</div>
          <template v-if="record.provider !== 'ai'">
            <a-input-number
              :value="record.flatPrice"
              v-on="{ 'update:value': accountEntry.bind(updateConfig, record, 'flatPrice') }"
              :disabled="!canManageConfigs() || accountDraining || !configsLoaded || savingAll"
              :aria-label="(record.providerLabel || record.provider) + ' 固定单价'"
              :min="0"
              :precision="8"
              :step="0.01"
              style="width: 100%"
              placeholder="请输入固定单价"
            />
          </template>
        </div>
        <a-switch v-else-if="column.key === 'callEnabled'" :checked="record.callEnabled !== false" :disabled="!canManageConfigs() || accountDraining || !configsLoaded || savingAll" :aria-label="(record.providerLabel || record.provider) + ' 允许调用'" :onChange="accountEntry.bind(updateConfig, record, 'callEnabled')" />
        <template v-else-if="['aiCallEnabled', 'aiFlatPrice', 'aiMaxCallsPerQuestion'].includes(column.key)">
          <span v-if="record.provider === 'ai'">—</span>
          <a-switch v-else-if="column.key === 'aiCallEnabled'" :checked="!!record.aiCallEnabled" :disabled="!canEditRows"
            :aria-label="record.providerLabel + ' AI 调用'" :onChange="accountEntry.bind(updateConfig, record, 'aiCallEnabled')" />
          <a-input-number v-else-if="column.key === 'aiFlatPrice'" :value="record.aiFlatPrice" :min="0" :step="0.01" :precision="8"
            :aria-label="record.providerLabel + ' AI 单价'" :disabled="!canEditRows" style="width: 100%"
            v-on="{ 'update:value': accountEntry.bind(updateConfig, record, 'aiFlatPrice') }" />
          <a-input-number v-else :value="record.aiMaxCallsPerQuestion" :min="0" :step="1" :max="2147483647"
            :aria-label="record.providerLabel + ' AI 每题调用上限'" :disabled="!canEditRows" style="width: 100%"
            v-on="{ 'update:value': accountEntry.bind(updateConfig, record, 'aiMaxCallsPerQuestion') }" />
        </template>
        <a-space v-else-if="column.key === 'actions'" size="small" wrap>
          <a-button type="link" size="small" :disabled="!canEditRows" :onClick="accountEntry.bind(saveRow, record)">保存</a-button>
          <template v-if="record.template">
            <a-button type="link" size="small" :disabled="!canEditRows" :onClick="accountEntry.bind(openDialog, 'probe', record)">测试</a-button>
            <a-button type="link" danger size="small" :disabled="!canEditRows" :onClick="accountEntry.bind(openDialog, 'delete', record)">删除</a-button>
          </template>
        </a-space>
        <span v-else-if="column.key === 'remark' && record.provider === 'ai'">{{ record.remark }}</span>
        <a-input v-else-if="column.key === 'remark'" :value="record.remark" v-on="{ 'update:value': accountEntry.bind(updateConfig, record, 'remark') }" :disabled="!canManageConfigs() || accountDraining || !configsLoaded || savingAll" :aria-label="(record.providerLabel || record.provider) + ' 备注'" placeholder="备注" />
      </template>
    </a-table></ConsoleTableShell>
    </ConsolePanel>
    <CustomChannelDialog v-if="dialog && !accountDraining" :mode="dialog.mode" :record="dialog.record"
      :busy="savingAll" :failure="dialog.failure" :test-result="dialog.testResult"
      v-on="{ 'close': accountEntry.bind(closeDialog), 'submit': accountEntry.bind(submitDialog, dialog) }" />
  </div>
</template>

<script>
import { computed, defineComponent, nextTick, onBeforeUnmount, onMounted, reactive, ref, shallowRef, watch } from 'vue';
import { onBeforeRouteLeave, useRouter } from 'vue-router';
import { message, Modal } from 'ant-design-vue';
import RequestFailureAlert from '@/components/RequestFailureAlert.vue';
import { inheritTransportRequestId } from '@/utils/requestHelpers.mjs';
import { inheritRequestFailureView } from '@/utils/requestFailureView.mjs';
import { sumTableColumnWidths } from '@/utils/tableLayout.mjs';
import CustomChannelDialog from './CustomChannelDialog.vue';
import { createSearchAccountConfig, deleteSearchAccountConfig, probeSearchAccountConfig, getSearchAccountConfigs, updateSearchAccountConfig } from '@/api/TikuComponentApi';
import { isAdminUser, useCurrentUserDisplay } from '@/utils/currentUser';
import { useUnsavedDraft } from '@/utils/useUnsavedDraft';
import {
  buildSearchAccountConfigSavePayloads,
  buildSearchAccountDefaultParameterHint,
  buildSearchAccountUnitPriceHint,
} from '@/utils/paymentMethodHelpers.mjs';

// Keep only fixed public classification and a validated ID, never the PUT config/Token.
const projectSaveFailure = source => {
  const carrier = Object.freeze({})
  inheritTransportRequestId(carrier, source)
  return inheritRequestFailureView(carrier, source)
}

export default defineComponent({
  components: { RequestFailureAlert, CustomChannelDialog },
  name: 'SearchAccountConfig',
  setup() {
    const router = useRouter()
    const { currentUser } = useCurrentUserDisplay()
    const dataSource = ref([])
    const tabLoading = ref(false)
    const savingAll = ref(false)
    const configsLoaded = ref(false)
    const configsError = ref('')
    const accountSurface = ref(null)
    const accountMounted = ref(true)
    const accountKey = ref(0)
    const accountDraining = ref(false)
    const drainingRows = ref([])
    const principal = () => {
      const id = currentUser.value?.id
      if (typeof id !== 'number' && (typeof id !== 'string' || !/^[0-9]+$/.test(id.trim()))) return ''
      const value = Number(id)
      return Number.isSafeInteger(value) && value > 0 && value <= 2147483647 ? `id:${value}` : ''
    }
    const role = () => String(currentUser.value?.role || '').trim().toLowerCase()
    let alive = true
    let mounted = false
    let epoch = 0
    let readVersion = 0
    let writeVersion = 0
    let renderVersion = 0
    let refreshPrompt = null
    const canManageConfigs = () => alive && Boolean(principal()) && isAdminUser(currentUser.value)
    const captureOwner = () => {
      const ticket = epoch, identity = principal(), privilege = role()
      return () => alive && ticket === epoch && identity === principal() && privilege === role() && canManageConfigs()
    }
    const saveFailure = shallowRef(null)
    const saveFailureContextKey = ref(0)
    const saveFailureText = ref('')
    let saveFailureOwner = () => false
    const clearSaveFailure = () => {
      saveFailure.value = null
      saveFailureText.value = ''
      saveFailureOwner = () => false
      saveFailureContextKey.value += 1
    }
    // This helper's closure has only authority and numbers, not a save's secret snapshot.
    const captureSaveFailureOwner = (owns, ticket) => {
      const context = saveFailureContextKey.value
      return () => owns() && ticket === writeVersion && context === saveFailureContextKey.value
    }
    const showSaveFailure = (carrier, owns, partial) => {
      if (!carrier || !owns()) return
      saveFailureOwner = owns
      saveFailureText.value = partial
        ? '部分配置已提交，后续保存失败；当前编辑仍保留，请核对后重试。'
        : '保存默认账号配置失败，当前编辑仍保留，请重试。'
      saveFailure.value = carrier
    }
    const isCurrentSaveFailure = (failure, context) => saveFailureOwner() && Boolean(failure)
      && failure === saveFailure.value && context === saveFailureContextKey.value
    const readFailure = shallowRef(null)
    const readFailureContextKey = ref(0)
    let readFailureOwner = () => false
    const clearReadFailure = () => {
      readFailure.value = null
      readFailureOwner = () => false
      readFailureContextKey.value += 1
    }
    const captureReadFailureOwner = (owns, ticket) => {
      const context = readFailureContextKey.value
      return () => owns() && ticket === readVersion && context === readFailureContextKey.value
    }
    const showReadFailure = (carrier, owns) => {
      if (!carrier || !owns()) return
      readFailureOwner = owns
      readFailure.value = carrier
    }
    const isCurrentReadFailure = (failure, context) => readFailureOwner() && Boolean(failure)
      && failure === readFailure.value && context === readFailureContextKey.value
    const makeEntry = () => {
      const owns = captureOwner(), version = renderVersion
      const isCurrent = () => owns() && version === renderVersion && !accountDraining.value
      return {
        guardNative(event) {
          if (isCurrent()) return
          event.preventDefault(); event.stopImmediatePropagation()
        },
        bind: (fn, ...args) => (...events) => isCurrent() ? fn(...args, ...events) : undefined,
      }
    }
    const accountEntry = shallowRef(makeEntry())
    const renewEntry = () => { renderVersion += 1; accountEntry.value = makeEntry() }
    const draftState = reactive({ configs: computed(() => dataSource.value) })
    const { currentConfigSnapshot, savedConfigSnapshot, hasUnsavedChanges, requestRouteLeave: requestDraftLeave } = useUnsavedDraft(draftState, { focusTriggerAfterClose: false })
    const requestRouteLeave = async to => {
      const ticket = epoch
      const allow = await requestDraftLeave(to)
      if (!allow || !alive || ticket !== epoch) return false
      // A real router leave waits for Antd's accepted controlled-input queue.
      await nextTick()
      await nextTick()
      return Boolean(alive && ticket === epoch)
    }
    onBeforeRouteLeave(requestRouteLeave)
    const closeRefreshPrompt = () => {
      const prompt = refreshPrompt
      if (!prompt) return
      refreshPrompt = null
      prompt.resolve(false); prompt.modal?.destroy()
    }
    const confirmRefresh = owns => {
      if (refreshPrompt) return refreshPrompt.promise
      if (!owns()) return Promise.resolve(false)
      const prompt = { resolve: null, modal: null, promise: null }
      prompt.promise = new Promise(resolve => { prompt.resolve = resolve })
      refreshPrompt = prompt
      const settle = allow => {
        if (refreshPrompt !== prompt) return
        refreshPrompt = null
        prompt.resolve(Boolean(allow && owns())); prompt.modal?.destroy()
      }
      prompt.modal = Modal.confirm({
        title: '有未保存的更改，确认刷新？', content: '刷新将放弃当前未保存的默认参数编辑。',
        okText: '放弃更改', cancelText: '保留编辑', autoFocusButton: null, focusTriggerAfterClose: false,
        cancelButtonProps: {
          onVnodeMounted({ el }) {
            if (refreshPrompt === prompt && owns()) el.focus({ preventScroll: true })
          },
        },
        onOk: () => settle(true), onCancel: () => settle(false),
      })
      return prompt.promise
    }
    const normalizeConfigs = configs => configs.map(item => ({
      ...item, callEnabled: item.callEnabled !== false, flatPrice: Number(item?.flatPrice || 0),
      ...(item.provider === 'ai' ? {} : {
        aiCallEnabled: !!item.aiCallEnabled, aiFlatPrice: Number(item.aiFlatPrice ?? 0),
        aiMaxCallsPerQuestion: Number(item.aiMaxCallsPerQuestion ?? 0),
      }),
    }))
    const reportReadFailure = (carrier = null, ownsFailure = () => false) => {
      configsError.value = configsLoaded.value
        ? '刷新默认账号配置失败，当前已加载的配置与编辑仍保留，请重试。'
        : '获取默认账号配置失败，请重试；未加载成功前不能保存。'
      showReadFailure(carrier, ownsFailure)
      message.error(configsError.value)
    }
    const loadConfigs = () => {
      if (!canManageConfigs() || accountDraining.value || savingAll.value) return
      const owns = captureOwner(), ticket = ++readVersion
      const before = currentConfigSnapshot.value
      clearSaveFailure()
      clearReadFailure()
      const ownsFailure = captureReadFailureOwner(owns, ticket)
      let failure = null
      tabLoading.value = true; configsError.value = ''
      return Promise.resolve().then(() => {
        if (!owns()) return null
        return getSearchAccountConfigs({ errorFeedback: 'local' }).catch(error => {
          // Project only this GET failure, never normalization/cache exceptions.
          if (owns() && ticket === readVersion) failure = projectSaveFailure(error)
          throw error
        })
      }).then(res => {
        if (!owns() || ticket !== readVersion) return
        if (res?.status !== 200 || !Array.isArray(res.data) || res.data.some(item => !item || typeof item !== 'object' || Array.isArray(item))) {
          reportReadFailure(projectSaveFailure(res), ownsFailure)
          return
        }
        // An accepted read cannot replace edits made after that read began.
        if (currentConfigSnapshot.value !== before) return
        dataSource.value = normalizeConfigs(res.data)
        configsLoaded.value = true
        savedConfigSnapshot.value = currentConfigSnapshot.value
        renewEntry()
      }).catch(() => {
        if (owns() && ticket === readVersion) {
          reportReadFailure(failure, ownsFailure)
        }
      }).finally(() => { if (owns() && ticket === readVersion) tabLoading.value = false })
    }
    const handleSearchAccountConfigs = async () => {
      if (!canManageConfigs() || accountDraining.value || savingAll.value) return
      const owns = captureOwner()
      if (hasUnsavedChanges.value && !await confirmRefresh(owns)) return
      if (!owns() || accountDraining.value || savingAll.value) return
      return loadConfigs()
    }
    const updateConfig = (record, field, value) => {
      if (!canManageConfigs() || accountDraining.value || !configsLoaded.value || savingAll.value || !dataSource.value.includes(record)) return
      if (['tokenValue', 'flatPrice', 'remark', 'callEnabled', 'aiCallEnabled', 'aiFlatPrice', 'aiMaxCallsPerQuestion'].includes(field)) {
        if (field === 'tokenValue') delete record.clearToken
        if (record[field] !== value) clearSaveFailure()
        record[field] = value
      }
    }
    const canEditRows = computed(() => canManageConfigs() && !accountDraining.value && configsLoaded.value && !tabLoading.value && !savingAll.value)
    const aiConfigDisabled = computed(() => {
      const aiRow = dataSource.value.find(row => row?.provider === 'ai')
      return Boolean(aiRow && aiRow.aiConfigEnabled === false)
    })
    const dialog = ref(null)
    const clearCredential = record => {
      if (!canEditRows.value || !dataSource.value.includes(record)) return
      updateConfig(record, 'tokenValue', '')
      record.clearToken = true
    }
    const validateRows = rows => {
      for (const row of rows) {
        if (row.provider === 'ai') continue
        if (!Number.isInteger(row.aiMaxCallsPerQuestion) || row.aiMaxCallsPerQuestion < 0 || row.aiMaxCallsPerQuestion > 2147483647) {
          message.warning(`请为${row.providerLabel}填写有效的非负整数上限`)
          return false
        }
        if ([row.flatPrice, row.aiFlatPrice].some(value => !Number.isFinite(value) || value < 0 || value >= 1e10)) {
          message.warning(`请检查${row.providerLabel}的直接和 AI 单价`)
          return false
        }
      }
      return true
    }
    const openDialog = (mode, record) => {
      if (!canEditRows.value || dialog.value || (record && !dataSource.value.includes(record))) return
      dialog.value = { mode, record: record || {}, failure: '', testResult: '' }
    }
    const closeDialog = () => { if (!savingAll.value) dialog.value = null }
    // Preserve other rows' drafts even when a single edit has been committed.
    const applyRow = (provider, saved) => {
      const next = saved && normalizeConfigs([saved])[0]
      const apply = rows => {
        const index = rows.findIndex(row => row.provider === provider)
        if (index < 0) { if (next) rows.push(next) }
        else if (next) rows.splice(index, 1, next)
        else rows.splice(index, 1)
      }
      apply(dataSource.value)
      if (savedConfigSnapshot.value !== null) {
        const baseline = JSON.parse(savedConfigSnapshot.value)
        apply(baseline.configs)
        savedConfigSnapshot.value = JSON.stringify(baseline)
      }
    }
    const submitRow = async (mode, record, fields, ownerDialog = null) => {
      if (!canEditRows.value || ownerDialog !== dialog.value || (mode !== 'create' && !dataSource.value.includes(record))) return
      if (['save', 'edit'].includes(mode) && !validateRows([record])) return
      const owns = captureOwner(), ticket = ++writeVersion
      const current = () => owns() && ticket === writeVersion && ownerDialog === dialog.value
      const provider = record.provider
      clearSaveFailure()
      if (ownerDialog) { ownerDialog.failure = ''; ownerDialog.testResult = '' }
      savingAll.value = true
      let serverError = ''
      try {
        let response
        if (mode === 'create') response = await createSearchAccountConfig(fields)
        else if (mode === 'delete') response = await deleteSearchAccountConfig(provider)
        else if (mode === 'probe') response = await probeSearchAccountConfig(provider, fields)
        else {
          const [{ payload }] = buildSearchAccountConfigSavePayloads([{ ...record, ...fields }])
          response = await updateSearchAccountConfig(provider, payload, { errorFeedback: 'local' })
        }
        if (!current()) return
        if (response?.status !== 200) {
          if (response?.status === 400) {
            serverError = String(response?.data?.message || response?.message || '').trim()
          }
          throw new Error(serverError || 'request failed')
        }
        if (mode === 'probe') {
          const answers = response.data?.answers
          ownerDialog.testResult = Array.isArray(answers) && answers.length ? answers.map(group => group.join(' / ')).join(' · ') : '未找到可用答案'
          return
        }
        if (mode !== 'delete' && (!response.data?.provider || (provider && response.data.provider !== provider))) throw new Error()
        applyRow(provider, mode === 'delete' ? null : response.data)
        message.success(mode === 'delete' ? '已删除自定义渠道' : '渠道保存成功')
        dialog.value = null
      } catch (error) {
        if (!current()) return
        const validationMessage = serverError
          || (error?.response?.status === 400 ? String(error?.response?.data?.message || '').trim() : '')
        const failure = validationMessage || (mode === 'probe' ? '测试失败，请检查请求地址、内网授权及响应格式。'
          : mode === 'delete' ? '渠道删除失败，请刷新核对。' : '保存渠道失败，当前编辑已保留，请检查参数。')
        if (ownerDialog) ownerDialog.failure = failure
        else message.error(failure)
      } finally {
        if (owns() && ticket === writeVersion) savingAll.value = false
      }
    }
    const submitDialog = (entry, fields) => submitRow(entry.mode, entry.record, fields, entry)
    const saveRow = record => submitRow('save', record, {})
    const goToAIConfig = () => {
      if (canManageConfigs() && !accountDraining.value) router.push('/ai-search-config')
    }
    const onSaveAll = async () => {
      if (dialog.value || !validateRows(dataSource.value)) return
      if (!canManageConfigs() || accountDraining.value || !configsLoaded.value || tabLoading.value || savingAll.value) return
      const owns = captureOwner(), ticket = ++writeVersion
      // The existing helper remains authoritative for provider filtering, trims and price precision.
      const payloads = buildSearchAccountConfigSavePayloads(dataSource.value)
      if (!payloads.length) { message.warning('当前没有可保存的默认账号配置'); return }
      const snapshot = currentConfigSnapshot.value
      clearSaveFailure()
      const ownsFailure = captureSaveFailureOwner(owns, ticket)
      let failure = null
      let completed = 0
      let succeeded = false
      savingAll.value = true
      try {
        for (const item of payloads) {
          if (!owns() || ticket !== writeVersion) return
          let res
          try {
            res = await updateSearchAccountConfig(item.provider, item.payload, { errorFeedback: 'local' })
          } catch (error) {
            if (owns() && ticket === writeVersion) failure = projectSaveFailure(error)
            throw error
          }
          // Already-issued requests are not cancelled or described as rolled back.
          if (!owns() || ticket !== writeVersion) return
          if (res?.status !== 200) {
            failure = projectSaveFailure(res)
            throw new Error('默认账号配置提交失败')
          }
          completed += 1
        }
        if (!owns() || ticket !== writeVersion) return
        savedConfigSnapshot.value = snapshot
        message.success('保存成功')
        succeeded = true
      } catch {
        if (!owns() || ticket !== writeVersion) return
        savedConfigSnapshot.value = null
        showSaveFailure(failure, ownsFailure, completed > 0)
        message.error(completed ? '部分配置已提交，后续保存失败；当前编辑仍保留，请核对后重试。' : '保存默认账号配置失败，当前编辑仍保留，请重试。')
      } finally {
        if (owns() && ticket === writeVersion) {
          savingAll.value = false
          if (succeeded && currentConfigSnapshot.value === snapshot) loadConfigs()
        }
      }
    }
    // Clear private pixels synchronously, but keep Antd input refs alive for its
    // queued controlled-input reconciliation before disposing the guarded subtree.
    const hidePrivateSurface = () => {
      const surface = accountSurface.value
      if (!(surface instanceof HTMLElement)) return
      surface.hidden = true; surface.style.display = 'none'
      for (const input of surface.querySelectorAll('input, textarea')) {
        input.value = ''
        if (input.tagName === 'INPUT' && input.type !== 'checkbox' && input.type !== 'radio') input.type = 'password'
      }
      if (surface.contains(document.activeElement)) document.activeElement.blur?.()
    }
    const retireScope = () => {
      clearReadFailure()
      clearSaveFailure()
      epoch += 1; readVersion += 1; writeVersion += 1
      if (!accountDraining.value) drainingRows.value = dataSource.value
      accountDraining.value = true
      hidePrivateSurface()
      closeRefreshPrompt()
      requestDraftLeave({ path: '/login' })
      // Retained row references must not retain the previous actor's private draft.
      dialog.value = null
      for (const row of dataSource.value) {
        row.tokenValue = ''; row.remark = ''
        if (row.template) { row.template.url = ''; row.template.headers = []; row.template.query = []; row.template.body = '' }
      }
      dataSource.value = []
      configsLoaded.value = false; configsError.value = ''
      tabLoading.value = false; savingAll.value = false
      savedConfigSnapshot.value = currentConfigSnapshot.value
      renewEntry()
      const ticket = epoch
      nextTick().then(() => nextTick()).then(async () => {
        if (!alive || ticket !== epoch) return
        accountMounted.value = false
        await nextTick()
        if (!alive || ticket !== epoch) return
        drainingRows.value = []
        accountKey.value += 1; accountMounted.value = true; accountDraining.value = false
        renewEntry()
        if (mounted && canManageConfigs()) loadConfigs()
      })
    }
    watch(() => [principal(), role()], (next, previous) => {
      if (next[0] !== previous[0] || next[1] !== previous[1]) retireScope()
    }, { flush: 'sync' })
    onMounted(() => { mounted = true; if (canManageConfigs()) loadConfigs() })
    onBeforeUnmount(() => { alive = false; mounted = false; retireScope() })
    return {
      readFailure, readFailureContextKey, isCurrentReadFailure,
      saveFailure, saveFailureContextKey, saveFailureText, isCurrentSaveFailure,
      dataSource, tabLoading, savingAll, configsLoaded, configsError, hasUnsavedChanges, requestRouteLeave,
      accountSurface, accountMounted, accountKey, accountDraining, drainingRows, accountEntry, canManageConfigs,
      normalizeConfigs, handleSearchAccountConfigs, onSaveAll, updateConfig, goToAIConfig,
      dialog, canEditRows, aiConfigDisabled, clearCredential, openDialog, closeDialog, submitDialog, saveRow,
      buildSearchAccountDefaultParameterHint, buildSearchAccountUnitPriceHint, sumTableColumnWidths,
      columns: [
        { title: '题库名称', dataIndex: 'providerLabel', key: 'providerLabel', width: 175, fixed: 'left' },
        { title: '默认参数', key: 'defaultParameter', width: 255 },
        { title: '直接答题', key: 'direct', width: 265, children: [
          { title: '允许调用', key: 'callEnabled', width: 105 },
          { title: '单价（元/次）', key: 'unitPrice', width: 160 },
        ] },
        { title: 'AI 搜索', key: 'assistant', width: 425, children: [
          { title: '允许调用', key: 'aiCallEnabled', width: 105 },
          { title: '单价（元/次）', key: 'aiFlatPrice', width: 160 },
          { title: '每题调用上限', key: 'aiMaxCallsPerQuestion', width: 160 },
        ] },
        { title: '备注', dataIndex: 'remark', key: 'remark', width: 180 },
        { title: '操作', key: 'actions', width: 180, fixed: 'right' },
      ],
    };
  },
});
</script>

<style scoped>
.page-alert { margin-bottom: 20px; }
.config-cell { display: flex; flex-direction: column; align-items: center; gap: 12px; }
.config-cell code { overflow-wrap: anywhere; font-size: 12px; color: var(--console-muted); }
.config-cell-text { color: var(--console-muted); line-height: 1.7; overflow-wrap: anywhere; }
.config-cell-warning { color: var(--console-warning, #b45309); font-size: 12px; line-height: 1.5; font-weight: 500; overflow-wrap: anywhere; }
.config-cell :deep(.ant-input-affix-wrapper), .config-cell :deep(.ant-input-number) { width: 100%; }
.config-ai-button { max-width: 100%; white-space: normal; height: auto; min-height: 32px; }
@media (max-width: 650px) {
  .search-account-page :deep(.ant-table-cell-fix-left),
  .search-account-page :deep(.ant-table-cell-fix-right) { position: static !important; }
}
</style>
