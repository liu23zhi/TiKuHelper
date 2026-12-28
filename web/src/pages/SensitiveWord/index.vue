<template>
  <div class="console-page sensitive-word-page">
    <a-alert v-if="!canManage" type="warning" show-icon message="当前身份无敏感词检测记录管理权限，请使用管理员账号登录。" />
    <template v-else>
      <ConsolePageHeading title="敏感词检测记录" description="查看按文本哈希缓存的敏感词检测结论，并按命中/未命中/失败筛选。">
        <template #actions>
          <a-button :loading="loading" :disabled="!canAct()" @click="refresh">刷新列表</a-button>
        </template>
      </ConsolePageHeading>

      <ConsoleSummaryGrid>
        <a-statistic title="命中（全库）" :value="hasStats ? counts.hit : '--'" suffix="条" />
        <a-statistic title="未命中（全库）" :value="hasStats ? counts.clean : '--'" suffix="条" />
        <a-statistic title="失败（全库）" :value="hasStats ? counts.failed : '--'" suffix="条" />
        <a-statistic title="筛选结果" :value="hasLoaded ? total : '--'" suffix="条" />
      </ConsoleSummaryGrid>
      <RequestFailureAlert
        v-if="statsFailure" :failure="statsFailure" :message="statsFailureMessage"
        :busy="statsLoading" retryable @retry="loadStats"
      />

      <!-- 说明：这张表只存结论，不存原文。这句必须显式写出来 ——
           否则管理员会以为页面把原文藏起来了。 -->
      <a-alert
        type="info"
        show-icon
        class="cache-hint-alert"
        message="缓存按设计只保存文本哈希与结论，不保存题目/答案原文，因此这里没有原文可看。屏蔽文本（MaskedText）是上游返回的参考值，仅供排障。"
      />

      <ConsolePanel title="筛选" description="关键词匹配文本哈希、屏蔽文本、上游状态与失败原因；检测时间按上海时间筛选，包含结束日期当天。">
        <a-form layout="inline" class="filter-form" @finish="reload">
          <a-form-item label="关键词" :html-for="fieldId('keyword')">
            <a-input
              :id="fieldId('keyword')"
              :value="filters.keyword"
              allow-clear
              placeholder="文本哈希 / 屏蔽文本 / 状态 / 失败原因"
              class="keyword-input"
              :disabled="!canAct()"
              @update:value="value => setFilter('keyword', value)"
            />
          </a-form-item>
          <a-form-item label="检测结论" :html-for="fieldId('state')">
            <a-select
              :id="fieldId('state')"
              :value="filters.state"
              class="state-select"
              :disabled="!canAct()"
              @update:value="value => setFilter('state', value)"
            >
              <a-select-option value="">全部结论</a-select-option>
              <a-select-option v-for="state in stateOptions" :key="state" :value="state">
                {{ stateLabels[state] }}
              </a-select-option>
            </a-select>
          </a-form-item>
          <a-form-item label="检测时间">
            <a-space class="date-filter-space">
              <a-input
                :value="filters.checkedFrom"
                type="date"
                aria-label="检测时间起始日期"
                :disabled="!canAct()"
                @update:value="value => setFilter('checkedFrom', value)"
              />
              <span>至</span>
              <a-input
                :value="filters.checkedTo"
                type="date"
                aria-label="检测时间结束日期"
                :disabled="!canAct()"
                @update:value="value => setFilter('checkedTo', value)"
              />
            </a-space>
          </a-form-item>
          <a-form-item>
            <a-space wrap>
              <a-button type="primary" html-type="submit" :loading="loading" :disabled="!canAct()">查询</a-button>
              <a-button :disabled="!canAct()" @click="resetFilters">重置筛选</a-button>
            </a-space>
          </a-form-item>
        </a-form>
        <RequestFailureAlert
          v-if="listFailure" :failure="listFailure" :message="listFailureMessage"
          :busy="loading" retryable @retry="load"
        />
      </ConsolePanel>

      <ConsolePanel title="检测记录" :description="scopeDescription">
        <ConsoleTableToolbar
          :density="tableDensity"
          @update:density="setTableDensity"
        >
          <template #columns>
            <TableColumnSettings
              :model-value="selectedColumnKeys"
              :options="columnOptions"
              :has-custom-order="hasCustomColumnOrder"
              :context-key="columnScopeKey"
              @update:model-value="setSelectedColumnKeys"
              @update:order="setOrderedColumnKeys"
              @reset-order="resetColumnOrder"
              @reset="resetColumns"
            />
          </template>
        </ConsoleTableToolbar>
        <ConsoleTableShell label="敏感词检测记录">
          <a-table
            table-layout="fixed"
            :size="tableDensity"
            :data-source="rows"
            :columns="visibleColumns"
            :loading="loading"
            :pagination="pagination"
            row-key="textHash"
            :scroll="{ x: sumTableColumnWidths(visibleColumns) }"
            :locale="{ emptyText: listFailure ? '列表加载失败，请重试' : hasLoaded ? '暂无符合条件的检测记录' : '检测记录尚未读取成功' }"
            @change="onTableChange"
          >
            <template #bodyCell="{ column, record }">
              <a-tag v-if="column.key === 'state'" :color="stateColor(record.state)">
                {{ stateLabels[record.state] || record.state }}
              </a-tag>
              <code v-else-if="column.key === 'textHash'" class="hash-value">{{ record.textHash || '-' }}</code>
              <!-- MaskedText 可看（上游返回的屏蔽后文本），原文不可看（后端不存）。 -->
              <span v-else-if="column.key === 'maskedText'" class="masked-value">{{ record.maskedText || '—' }}</span>
              <span v-else-if="column.key === 'words'">{{ formatWords(record.words) }}</span>
              <span v-else-if="column.key === 'apiStatus'">{{ record.apiStatus || '—' }}</span>
              <span v-else-if="column.key === 'error'" class="error-value">{{ record.error || '—' }}</span>
              <span v-else-if="column.key === 'attemptCount'">{{ record.attemptCount ?? 0 }}</span>
              <span v-else-if="column.key === 'checkedAt'">{{ formatDate(record.checkedAt) }}</span>
              <span v-else>{{ record[column.dataIndex] ?? '-' }}</span>
            </template>
          </a-table>
        </ConsoleTableShell>
      </ConsolePanel>
    </template>
    <AdminDataTransfer v-if="canManage" resource="sensitive_words" title="敏感词检测记录" />

  </div>
</template>

<script>
import AdminDataTransfer from '@/components/AdminDataTransfer.vue'
import RequestFailureAlert from '@/components/RequestFailureAlert.vue'
import { computed, defineComponent, onMounted, reactive, ref, shallowRef, useId } from 'vue'
import {
  SENSITIVE_WORD_CACHE_STATES,
  SENSITIVE_WORD_CACHE_STATE_LABELS,
  getSensitiveWordCacheEntries,
  getSensitiveWordCacheStatus,
} from '@/api/SensitiveWordApi'
import {
  buildSensitiveWordCacheListParams,
  formatSensitiveWordCacheDate,
  formatSensitiveWordCacheWords,
  sensitiveWordCacheStateColor,
} from '@/utils/sensitiveWordCacheHelpers.mjs'
import { useCurrentUserDisplay, isAdminUser } from '@/utils/currentUser'
import { buildTablePreferenceScope, useTableDensityPreference, useTablePaginationPreferences } from '@/composables/useTablePreferences.mjs'
import { useTableColumnPreferences } from '@/composables/useTableColumnPreferences.mjs'
import ConsoleTableToolbar from '@/components/ConsoleTableToolbar.vue'
import TableColumnSettings from '@/components/TableColumnSettings.vue'
import { useCurrentUserRequestScope } from '@/utils/currentUserScope'
import { ensureRequestFailure } from '@/utils/requestFailureView.mjs'
import { sumTableColumnWidths } from '@/utils/tableLayout.mjs'

export default defineComponent({
  name: 'SensitiveWordCachePage',
  components: { AdminDataTransfer, RequestFailureAlert, ConsoleTableToolbar, TableColumnSettings },
  // ConsoleTableShell / ConsolePanel / ConsoleSummaryGrid / ConsolePageHeading
  // 都已在 main.js 里 app.component 全局注册，这里不重复注册。
  setup() {
    const fieldIdPrefix = 'sensitive-word-' + useId()
    const fieldId = field => fieldIdPrefix + '-' + field
    const { currentUser } = useCurrentUserDisplay()
    const rows = ref([])
    const loading = ref(false)
    const hasLoaded = ref(false)
    const listFailure = shallowRef(null)
    const statsFailure = shallowRef(null)
    const statsLoading = ref(false)
    const hasStats = ref(false)
    const total = ref(0)
    const counts = reactive({ hit: 0, clean: 0, failed: 0 })
    const pagination = reactive({ current: 1, pageSize: 20, total: 0, showSizeChanger: true, pageSizeOptions: ['10', '20', '50', '100'] })
    useTablePaginationPreferences({
      pageKey: 'SensitiveWord',
      scope: () => buildTablePreferenceScope(currentUser.value),
      pagination,
      defaultPageSize: 20,
    })
    const emptyFilters = () => ({ keyword: '', state: '', checkedFrom: '', checkedTo: '' })
    const filters = reactive(emptyFilters())
    const appliedFilters = ref({})
    let listRequest = null
    let statsRequest = null

    const canManage = computed(() => isAdminUser(currentUser.value))
    const canRead = () => canManage.value && canLoadForCurrentUser()
    const canAct = () => canRead() && !loading.value
    const failureCode = failure => failure?.data?.code || failure?.response?.data?.code
    const listFailureMessage = computed(() => failureCode(listFailure.value) === 'sensitive_word_cache_schema_unavailable'
      ? '敏感词检测记录的数据表未就绪。' : '获取敏感词检测记录失败，请重试。')
    const statsFailureMessage = computed(() => failureCode(statsFailure.value) === 'sensitive_word_cache_schema_unavailable'
      ? '统计所需的数据表未就绪。' : '全库统计暂不可用，检测记录仍可单独查询。')

    const stateOptions = SENSITIVE_WORD_CACHE_STATES
    const stateLabels = SENSITIVE_WORD_CACHE_STATE_LABELS
    const stateColor = sensitiveWordCacheStateColor
    const formatWords = formatSensitiveWordCacheWords
    const formatDate = formatSensitiveWordCacheDate

    const scopeDescription = computed(() => {
      if (!hasLoaded.value) return '尚未读取。'
      const parts = []
      if (appliedFilters.value.state) parts.push(`结论：${stateLabels[appliedFilters.value.state] || appliedFilters.value.state}`)
      if (appliedFilters.value.keyword) parts.push(`关键词：${appliedFilters.value.keyword}`)
      if (appliedFilters.value.checkedFrom || appliedFilters.value.checkedTo) {
        parts.push(`时间：${appliedFilters.value.checkedFrom || '不限'} 至 ${appliedFilters.value.checkedTo || '不限'}`)
      }
      return parts.length ? `当前筛选 — ${parts.join('；')}` : '当前筛选 — 全部检测记录'
    })

    const columns = computed(() => [
      { title: '检测结论', dataIndex: 'state', key: 'state', width: 110 },
      { title: '文本哈希', dataIndex: 'textHash', key: 'textHash', width: 260 },
      { title: '屏蔽文本（参考）', dataIndex: 'maskedText', key: 'maskedText', width: 280 },
      { title: '命中词', dataIndex: 'words', key: 'words', width: 200 },
      { title: '上游状态', dataIndex: 'apiStatus', key: 'apiStatus', width: 140 },
      { title: '失败原因', dataIndex: 'error', key: 'error', width: 220 },
      { title: '失败次数', dataIndex: 'attemptCount', key: 'attemptCount', width: 110 },
      { title: '检测时间（上海）', dataIndex: 'checkedAt', key: 'checkedAt', width: 190 },
    ])
    const tableScrollX = computed(() => sumTableColumnWidths(columns.value))

    const setFilter = (key, value) => { filters[key] = value }
    const resetFilters = () => {
      Object.assign(filters, emptyFilters())
      appliedFilters.value = {}
      pagination.current = 1
      return load()
    }

    async function load() {
      if (!canRead()) return
      listRequest?.abort()
      const request = new AbortController()
      listRequest = request
      const owns = captureDataOwner()
      const current = () => canRead() && owns() && listRequest === request
      loading.value = true
      listFailure.value = null
      const submitted = { ...filters }
      try {
        const params = buildSensitiveWordCacheListParams(submitted, pagination.current, pagination.pageSize)
        const res = await getSensitiveWordCacheEntries({ ...params, includeStates: false }, { errorFeedback: 'local', signal: request.signal })
        if (!current()) return
        const data = res?.data
        if (res?.status !== 200 || !Array.isArray(data?.data) || !Number.isSafeInteger(data.total) || data.total < 0) throw res
        rows.value = data.data
        total.value = data.total
        pagination.total = total.value
        if (Number.isInteger(data.page) && data.page > 0) pagination.current = data.page
        if (Number.isInteger(data.pageSize) && data.pageSize > 0) pagination.pageSize = data.pageSize
        appliedFilters.value = submitted
        hasLoaded.value = true
      } catch (error) {
        if (current()) listFailure.value = ensureRequestFailure(error)
      } finally {
        if (current()) {
          loading.value = false
          listRequest = null
        }
      }
    }

    async function loadStats() {
      if (!canRead()) return
      statsRequest?.abort()
      const request = new AbortController()
      statsRequest = request
      const owns = captureDataOwner()
      const current = () => canRead() && owns() && statsRequest === request
      statsLoading.value = true
      statsFailure.value = null
      try {
        const res = await getSensitiveWordCacheStatus({ errorFeedback: 'local', signal: request.signal })
        if (!current()) return
        const states = res?.data?.states
        if (res?.status !== 200 || !states || !stateOptions.every(state => Number.isSafeInteger(states[state]) && states[state] >= 0)) throw res
        for (const state of stateOptions) counts[state] = states[state]
        hasStats.value = true
      } catch (error) {
        if (current()) statsFailure.value = ensureRequestFailure(error)
      } finally {
        if (current()) {
          statsLoading.value = false
          statsRequest = null
        }
      }
    }

    function refresh() {
      const entries = load()
      void loadStats()
      return entries
    }

    const reload = () => { pagination.current = 1; return load() }
    const onTableChange = (page) => {
      pagination.current = page?.pageSize === pagination.pageSize ? page.current : 1
      pagination.pageSize = page?.pageSize || pagination.pageSize
      return load()
    }

    const { canLoadForCurrentUser, captureDataOwner } = useCurrentUserRequestScope(currentUser, {
      clear() {
        listRequest?.abort(); statsRequest?.abort()
        listRequest = statsRequest = null
        loading.value = hasLoaded.value = statsLoading.value = hasStats.value = false
        listFailure.value = statsFailure.value = null
        rows.value = []
        total.value = pagination.total = 0
        appliedFilters.value = {}
        Object.assign(counts, { hit: 0, clean: 0, failed: 0 })
      },
      reset() { Object.assign(filters, emptyFilters()); pagination.current = 1 },
      reload: refresh,
    })
    onMounted(refresh)

    const tablePrefScope = () => buildTablePreferenceScope(currentUser.value)
    const { density: tableDensity, setDensity: setTableDensity } = useTableDensityPreference({
      pageKey: 'SensitiveWord', scope: tablePrefScope, defaultDensity: 'middle',
    })
    const {
      visibleColumns, selectedKeys: selectedColumnKeys, columnOptions,
      hasCustomOrder: hasCustomColumnOrder, scopeKey: columnScopeKey,
      setSelectedKeys: setSelectedColumnKeys, setOrderedKeys: setOrderedColumnKeys,
      resetColumnOrder, resetColumns,
    } = useTableColumnPreferences({
      pageKey: 'SensitiveWord', columns, scope: tablePrefScope,
      requiredKeys: ['state', 'maskedText'],
    })

    return {
      fieldId, rows, loading, hasLoaded, listFailure, listFailureMessage, total, counts, pagination, filters,
      hasStats, statsLoading, statsFailure, statsFailureMessage, loadStats,
      canManage, canAct, stateOptions, stateLabels, stateColor, formatWords, formatDate,
      scopeDescription, columns, visibleColumns, tableScrollX, sumTableColumnWidths,
      tableDensity, setTableDensity,
      selectedColumnKeys, columnOptions, hasCustomColumnOrder, columnScopeKey,
      setSelectedColumnKeys, setOrderedColumnKeys, resetColumnOrder, resetColumns,
      setFilter, resetFilters, load, reload, refresh, onTableChange,
    }
  },
})
</script>

<style scoped>
.sensitive-word-page {
  display: flex;
  flex-direction: column;
  gap: 16px;
  min-width: 0;
}

.cache-hint-alert {
  margin-bottom: 0;
}

.filter-form {
  display: flex;
  flex-wrap: wrap;
  gap: 12px;
}

.keyword-input {
  width: 280px;
}

.state-select {
  width: 160px;
}

.hash-value {
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  font-size: 12px;
  overflow-wrap: anywhere;
}

.masked-value,
.error-value {
  overflow-wrap: anywhere;
}

.error-value {
  color: var(--console-danger, #c13e41);
}

@media (max-width: 640px) {
  .keyword-input,
  .state-select {
    width: 100%;
  }
}
</style>
