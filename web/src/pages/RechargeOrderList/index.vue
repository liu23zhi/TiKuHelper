<template>
  <div ref="pageRoot" :key="renderKey" class="console-page recharge-order-page"
    @input.capture="renderHandlers.guardEvent" @paste.capture="renderHandlers.guardEvent"
    @change.capture="renderHandlers.guardEvent" @click.capture="renderHandlers.guardEvent"
    @keydown.capture="renderHandlers.guardEvent">
    <ConsolePageHeading title="充值记录" :description="isAdmin ? '查看全部充值订单、支付方式和到账状态。' : '查看自己的充值订单和到账状态。'">
      <template #actions><a-button @click="renderHandlers.load" :loading="tableLoading">刷新</a-button></template>
    </ConsolePageHeading>
    <ConsoleSummaryGrid data-recharge-private>
      <div>
          <a-statistic title="充值总数（筛选结果）" :value="summary.total" />
      </div>
      <div>
          <a-statistic title="当前页条数" :value="summary.currentPageCount" />
      </div>
      <div>
          <a-statistic title="累计充值金额（当前筛选，全部页）" prefix="¥" :value="summary.totalAmount" :precision="2" />
          <div class="summary-hint">统计当前权限与筛选条件下的全部订单</div>
      </div>
      <div>
          <a-statistic title="当前页累计充值金额" prefix="¥" :value="summary.currentPageAmount" :precision="2" />
          <div class="summary-hint">仅统计第 {{ pagination.current }} 页 {{ summary.currentPageCount }} 条</div>
      </div>
    </ConsoleSummaryGrid>

    <ConsolePanel title="订单列表" description="按关键词、支付状态和渠道筛选充值记录。">
      <a-alert
        type="info"
        show-icon
        class="page-alert"
        :message="isAdmin ? '管理员可查看全部充值记录。人工核对不会入账或执行退款。历史入账待核对的订单，请按订单号核对支付渠道与账单流水；不要重复加款。' : '普通用户只能查看自己的充值记录，支付结果以异步通知入账为准。'"
      />

      <RequestFailureAlert v-if="loadFailure" :failure="loadFailure" :message="loadFailureMessage"
        :retryable="true" :busy="tableLoading" :context-key="queryEpoch"
        :is-current="renderHandlers.isCurrentFailure" @retry="renderHandlers.load" />

      <a-form layout="inline" class="filter-form">
        <a-form-item label="关键词" :html-for="filterFieldId('keyword')">
          <a-input-search
            :id="filterFieldId('keyword')"
            :value="keywordInput" @update:value="renderHandlers.setKeyword"
            placeholder="订单号 / 第三方单号 / 用户 / 支付方式"
            allow-clear
            style="width: 280px"
            @search="renderHandlers.applyKeyword"
            @press-enter="renderHandlers.applyKeyword"
          />
        </a-form-item>
        <a-form-item label="状态" :html-for="filterFieldId('status')">
          <a-select
            :id="filterFieldId('status')"
            :value="filters.status" @update:value="renderHandlers.setStatus"
            allow-clear
            placeholder="全部状态"
            style="width: 150px"
            :options="statusOptions"
            @change="renderHandlers.onFilterChange"
          />
        </a-form-item>
        <a-form-item label="支付渠道" :html-for="filterFieldId('provider')">
          <a-input
            :id="filterFieldId('provider')"
            :value="filters.paymentProvider" @update:value="renderHandlers.setProvider"
            placeholder="例如 epay"
            allow-clear
            style="width: 160px"
            @press-enter="renderHandlers.onProviderEnter"
            @blur="renderHandlers.onProviderBlur"
          />
        </a-form-item>
        <a-form-item v-if="isAdmin" label="用户 ID">
          <a-input-number :value="filters.userId" @update:value="renderHandlers.setUserId" :min="1" placeholder="精确用户" style="width: 130px" @change="renderHandlers.onFilterChange" />
        </a-form-item>
        <a-form-item label="创建日期">
          <a-input :value="filters.createdFrom" @update:value="renderHandlers.setCreatedFrom" type="date" style="width: 155px" @change="renderHandlers.onFilterChange" aria-label="创建日期起始" />
          <span class="filter-range-separator">至</span>
          <a-input :value="filters.createdTo" @update:value="renderHandlers.setCreatedTo" type="date" style="width: 155px" @change="renderHandlers.onFilterChange" aria-label="创建日期截止" />
        </a-form-item>
        <a-form-item label="付款日期">
          <a-input :value="filters.paidFrom" @update:value="renderHandlers.setPaidFrom" type="date" style="width: 155px" @change="renderHandlers.onFilterChange" aria-label="付款日期起始" />
          <span class="filter-range-separator">至</span>
          <a-input :value="filters.paidTo" @update:value="renderHandlers.setPaidTo" type="date" style="width: 155px" @change="renderHandlers.onFilterChange" aria-label="付款日期截止" />
        </a-form-item>
        <a-form-item label="金额范围">
          <a-input-number :value="filters.amountMin" @update:value="renderHandlers.setAmountMin" :min="0" :precision="2" placeholder="最低" style="width: 110px" @change="renderHandlers.onFilterChange" />
          <span class="filter-range-separator">至</span>
          <a-input-number :value="filters.amountMax" @update:value="renderHandlers.setAmountMax" :min="0" :precision="2" placeholder="最高" style="width: 110px" @change="renderHandlers.onFilterChange" />
        </a-form-item>
        <a-form-item>
          <a-space>
            <a-button @click="renderHandlers.resetFilters">重置筛选</a-button>
            <a-tag v-if="activeFilterCount > 0" color="blue">已启用 {{ activeFilterCount }} 个筛选条件</a-tag>
          </a-space>
        </a-form-item>
      </a-form>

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

      <ConsoleTableShell label="充值记录"><a-table
        bordered
        :size="tableDensity"
        :data-source="dataSource"
        :columns="visibleColumns"
        :loading="tableLoading"
        :pagination="pagination"
        row-key="id"
        table-layout="fixed"
        :scroll="{ x: sumTableColumnWidths(visibleColumns) }"
        @change="renderHandlers.handleTableChange"
      >
        <template #bodyCell="{ column, record }">
          <CopyableIdentifier v-if="column.key === 'orderNo'" :value="record.orderNo" label="订单号" :clickable="isAdmin" :max-length="0" @inspect="openOrderInspector" />
          <UserEntityLink v-else-if="column.key === 'username'" :user-id="record.userId" :username="record.username" :clickable="isAdmin" />
          <CopyableIdentifier v-else-if="column.key === 'thirdPartyOrderNo'" :value="record.thirdPartyOrderNo" label="第三方单号" :max-length="0" />
          <span v-else-if="column.key === 'amount'" class="money-cell">¥ {{ formatAmount(record.amount) }}</span>
          <div v-else-if="column.key === 'status'">
            <a-tag :color="record.settlementNeedsReview ? 'orange' : buildStatusColor(record.status)">{{ record.settlementNeedsReview ? '历史入账待核对' : buildStatusLabel(record.status) }}</a-tag>
            <div v-if="record.refundMarked">退款工单已核销</div>
            <div v-else-if="record.refundReserved">已有退款申请</div>
            <div v-else-if="record.refundOrderCapCents > 0">订单退款上限 ¥{{ formatAmount(record.refundOrderCapCents / 100) }}</div>
          </div>
          <span v-else-if="column.key === 'paidAt' || column.key === 'createdAt'" class="time-cell">{{ formatDateTime(record[column.key]) }}</span>
          <a-button v-else-if="column.key === 'review' && canEditStatus" type="link" size="small"
            :disabled="!canReviewOrder(record)"
            @click="renderHandlers.openStatusModal(record)">核对状态</a-button>
        </template>
        <template #emptyText>
          <a-empty v-if="hasLoaded && !tableLoading && !loadFailure" description="当前还没有充值记录。" />
          <span v-else>{{ tableLoading ? '正在加载充值记录…' : '充值记录尚未加载成功，请重试读取。' }}</span>
        </template>
      </a-table></ConsoleTableShell>

      <a-modal
        :open="statusModalVisible"
        :get-container="false"
        title="核对充值订单状态"
        :confirm-loading="statusSubmitting"
        :closable="!statusSubmitting"
        :mask-closable="!statusSubmitting"
        :keyboard="!statusSubmitting"
        :cancel-button-props="{ disabled: statusSubmitting }"
        ok-text="保存"
        cancel-text="取消"
        data-testid="recharge-status-modal"
        @update:open="renderHandlers.setStatusModalOpen"
        @ok="renderHandlers.submitStatusChange"
        @cancel="renderHandlers.cancelStatusModal"
      >
        <a-form layout="vertical">
          <a-form-item label="订单号">
            <span class="refund-order-no" data-recharge-private>{{ statusTarget.orderNo }}</span>
          </a-form-item>
          <a-form-item label="当前状态">
            <a-tag :color="buildStatusColor(statusTarget.current)">
              {{ buildStatusLabel(statusTarget.current) }}
            </a-tag>
          </a-form-item>
          <a-form-item label="改为">
            <a-select
              :value="statusTarget.next"
              :options="reviewOptions"
              data-testid="recharge-status-select"
              @update:value="value => (statusTarget.next = value)"
            />
          </a-form-item>
          <a-alert
            type="info"
            show-icon
            message="人工核对不会入账，也不会触发退款。只有支付渠道的有效回调会写入钱包和充值流水；请勿另行加款。"
            data-testid="recharge-status-hint"
          />
          <a-alert v-if="statusError" type="error" show-icon :message="statusError" />
        </a-form>
      </a-modal>
    </ConsolePanel>
    <AdminDataTransfer v-if="isAdmin" resource="recharge_orders" title="充值订单" />

  </div>
</template>

<script>
import AdminDataTransfer from '@/components/AdminDataTransfer.vue'
import ConsoleTableToolbar from '@/components/ConsoleTableToolbar.vue'
import TableColumnSettings from '@/components/TableColumnSettings.vue'
import UserEntityLink from '@/components/UserEntityLink.vue'
import CopyableIdentifier from '@/components/CopyableIdentifier.vue'
import { computed, defineComponent, getCurrentInstance, nextTick, onBeforeUnmount, onMounted, reactive, ref, shallowRef, useId, watch } from 'vue'
import { useRouter } from 'vue-router'
import RequestFailureAlert from '@/components/RequestFailureAlert.vue'
import { getRechargeOrders, updateRechargeOrderStatus } from '@/api/TikuComponentApi'
import { message } from 'ant-design-vue'
import { useCurrentUserDisplay, isAdminUser, getCurrentUserLogoutEpoch } from '@/utils/currentUser'
import { buildTablePreferenceScope, useTableDensityPreference, useTablePaginationPreferences } from '@/composables/useTablePreferences.mjs'
import { useTableColumnPreferences } from '@/composables/useTableColumnPreferences.mjs'
import { openOrderInspector } from '@/composables/useAdminEntityInspector.mjs'
import { currentUserIdentity } from '@/utils/currentUserScope'
import { formatAdminUserIdentity } from '@/utils/adminUserIdentity.mjs'
import { ensureRequestFailure } from '@/utils/requestFailureView.mjs'
import { buildSearchParams, countActiveFilters, normalizeSearchKeyword } from '@/utils/listSearchHelpers.mjs'
import { sumTableColumnWidths } from '@/utils/tableLayout.mjs'

// Missing or malformed statistics are unknown, never an invented zero.
function readNonnegativeNumber(value) {
  if (!['number', 'string'].includes(typeof value) || String(value).trim() === '') return null
  const number = Number(value)
  return Number.isFinite(number) && number >= 0 ? number : null
}
const orderFields = ['id', 'userId', 'username', 'orderNo', 'paymentProvider', 'paymentMethodNameSnapshot', 'amount', 'status', 'settlementNeedsReview', 'refundMarked', 'refundReserved', 'refundOrderCapCents', 'thirdPartyOrderNo', 'paidAt', 'createdAt', 'updatedAt']

export default defineComponent({
  name: 'RechargeOrderList',
  components: { AdminDataTransfer, RequestFailureAlert, ConsoleTableToolbar, TableColumnSettings, UserEntityLink, CopyableIdentifier },
  setup() {
    const filterIdPrefix = 'recharge-orders-' + useId()
    const filterFieldId = field => filterIdPrefix + '-' + field
    const dataSource = ref([]), tableLoading = ref(false), hasLoaded = ref(false)
    const loadFailure = shallowRef(null), summaryIncomplete = ref(false)
    // 服务端统计：totalAmount 覆盖全部筛选结果，currentPageAmount 仅当前页。
    const amountSummary = reactive({ totalAmount: null, currentPageAmount: null })
    // keywordInput 是草稿；只有搜索后 keyword 才进入 GET 参数。
    const filters = reactive({ keyword: '', status: undefined, paymentProvider: '',
    userId: undefined,
    createdFrom: '',
    createdTo: '',
    paidFrom: '',
    paidTo: '',
    amountMin: undefined,
    amountMax: undefined,
  })
    const keywordInput = ref('')
    const pagination = reactive({
      current: 1, pageSize: 10, total: 0, showSizeChanger: true, showQuickJumper: true,
      showTotal: total => `共 ${total} 条`, pageSizeOptions: ['10', '20', '50', '100'],
    })
    const { currentUser } = useCurrentUserDisplay()
    const isAdmin = computed(() => isAdminUser(currentUser.value))
    const rechargePagePref = useTablePaginationPreferences({
      pageKey: 'RechargeOrderList',
      scope: () => buildTablePreferenceScope(currentUser.value),
      defaultPageSize: 10,
    })
    pagination.pageSize = rechargePagePref.pageSize.value
    watch(() => rechargePagePref.pageSize.value, size => { pagination.pageSize = size }, { flush: 'sync' })

    const STATUS_OPTIONS = [
      { label: '待支付', value: 'pending' },
      { label: '已核对，待回调', value: 'awaiting_callback' },
      { label: '已支付', value: 'paid' },
      { label: '已退款', value: 'refunded' },
    ]
    // 与后端 allowedRechargeStatusTransition 保持一致，避免弹窗展示必然 400 的流转选项。
    const ALLOWED_REVIEW_TRANSITIONS = {
      pending: ['awaiting_callback', 'refunded'],
      awaiting_callback: ['pending', 'refunded'],
      paid: ['refunded'],
    }
    const allowedReviewStatuses = status => ALLOWED_REVIEW_TRANSITIONS[String(status || '').trim().toLowerCase()] || []
    const statusModalVisible = ref(false), statusSubmitting = ref(false), statusError = ref('')
    const statusTarget = reactive({ orderId: 0, orderNo: '', current: '', next: undefined })
    const canEditStatus = computed(() => isAdmin.value)
    const canReviewOrder = record => Boolean(
      canEditStatus.value
      && record
      && !record.settlementNeedsReview
      && !record.refundReserved
      && !record.refundMarked
      && allowedReviewStatuses(record.status).length > 0
    )
    const reviewOptions = computed(() => {
      const allowed = allowedReviewStatuses(statusTarget.current)
      return STATUS_OPTIONS.filter(option => allowed.includes(option.value))
    })
    let statusRequest = 0
    const resetStatusReview = () => {
      ++statusRequest
      statusModalVisible.value = false; statusSubmitting.value = false; statusError.value = ''
      Object.assign(statusTarget, { orderId: 0, orderNo: '', current: '', next: undefined })
    }
    const cancelStatusModal = () => {
      if (statusSubmitting.value) return
      resetStatusReview()
    }
    const setStatusModalOpen = value => {
      if (!value) cancelStatusModal()
    }
    watch(statusModalVisible, open => {
      if (!open) ++statusRequest
    }, { flush: 'sync' })
    const openStatusModal = (record) => {
      if (!canReviewOrder(record)) return
      resetStatusReview()
      Object.assign(statusTarget, { orderId: record.id, orderNo: record.orderNo, current: record.status })
      statusModalVisible.value = true
    }
    const submitStatusChange = async () => {
      if (!canEditStatus.value || !statusModalVisible.value || statusSubmitting.value) return
      if (!statusTarget.next) { statusError.value = '请选择运营标记'; return }
      if (statusTarget.next === statusTarget.current) { statusModalVisible.value = false; return }
      const request = ++statusRequest
      statusSubmitting.value = true; statusError.value = ''
      try {
        const response = await updateRechargeOrderStatus(statusTarget.orderId, statusTarget.next)
        if (request !== statusRequest) return
        if (response?.status !== 200) {
          statusError.value = response?.data?.message || '状态更新失败，请稍后重试'
          return
        }
        statusModalVisible.value = false
        message.success(response?.data?.message || '运营标记已保存，不会入账或执行退款')
        await handleLoad()
      } catch (error) {
        if (request === statusRequest) statusError.value = error?.response?.data?.message || '状态更新失败，请刷新后重试'
      } finally {
        if (request === statusRequest) statusSubmitting.value = false
      }
    }
    const instance = getCurrentInstance()
    const router = useRouter()
    const route = () => router?.currentRoute?.value || instance?.proxy?.$route || {}
    const routeKey = () => JSON.stringify([route().fullPath, route().path, route().query, route().params, route().hash])
    const mountedPath = route().path
    const principal = user => JSON.stringify([currentUserIdentity(user), String(user?.role || '').trim().toLowerCase(), String(user?.status || '').trim().toLowerCase()])
    const pageRoot = ref(null), renderKey = ref(0), queryEpoch = ref(0)
    let alive = true, mounted = false, renderEpoch = 0, loadedQuery = ''
    const mountedLogoutEpoch = getCurrentUserLogoutEpoch()
    let observedLogoutEpoch = mountedLogoutEpoch
    const pageActive = () => alive && route().path === mountedPath
    // Keep the original id/username availability rule; server authorization is authoritative.
    // Explicit logout retires this mount even if cache removal was denied and A
    // is still readable. Unknown storage alone is not a logout; login remounts.
    const canLoadForCurrentUser = () => pageActive() && getCurrentUserLogoutEpoch() === mountedLogoutEpoch && Boolean(currentUserIdentity(currentUser.value))
    const clearData = () => {
      dataSource.value = []; pagination.total = 0; hasLoaded.value = false
      amountSummary.totalAmount = null; amountSummary.currentPageAmount = null
      summaryIncomplete.value = false; loadedQuery = ''
    }
    let providerSubmittedByEnter = false, lastProviderEnterValue = ''
    const resetInputs = () => {
      providerSubmittedByEnter = false; lastProviderEnterValue = ''
      filters.keyword = ''; keywordInput.value = ''; filters.status = undefined; filters.paymentProvider = ''; filters.userId = undefined; filters.createdFrom = ''; filters.createdTo = ''; filters.paidFrom = ''; filters.paidTo = ''; filters.amountMin = undefined; filters.amountMax = undefined; pagination.current = 1
    }
    const scrubPrivateDom = () => {
      pageRoot.value?.querySelectorAll('input, textarea').forEach(input => {
        input.value = ''; input.defaultValue = ''; input.removeAttribute('value')
      })
      // Preserve native/Vue nodes while synchronously retiring private text.
      pageRoot.value?.querySelectorAll('[data-recharge-private], .ant-table-tbody').forEach(node => {
        const texts = node.ownerDocument.createTreeWalker(node, 4)
        while (texts.nextNode()) texts.currentNode.nodeValue = ''
      })
    }
    const retireView = () => {
      const epoch = ++renderEpoch
      queryEpoch.value += 1; tableLoading.value = false; loadFailure.value = null
      clearData(); resetInputs(); resetStatusReview(); scrubPrivateDom()
      // Drain Antd's accepted controlled input work before disposing its refs.
      nextTick().then(() => nextTick()).then(() => {
        if (!alive || epoch !== renderEpoch) return
        renderKey.value = epoch
        if (mounted && canLoadForCurrentUser()) void handleLoad()
      })
    }
    const handleLoad = async () => {
      if (!canLoadForCurrentUser() || renderKey.value !== renderEpoch) return
      const params = buildSearchParams({ keyword: filters.keyword, status: filters.status, paymentProvider: filters.paymentProvider, userId: filters.userId, createdFrom: filters.createdFrom, createdTo: filters.createdTo, paidFrom: filters.paidFrom, paidTo: filters.paidTo, amountMin: filters.amountMin, amountMax: filters.amountMax }, pagination.current, pagination.pageSize)
      const fingerprint = JSON.stringify(params), sequence = ++queryEpoch.value
      const actor = principal(currentUser.value), location = routeKey(), epoch = renderEpoch
      const logout = getCurrentUserLogoutEpoch()
      const owns = () => pageActive() && epoch === renderEpoch && sequence === queryEpoch.value &&
        actor === principal(currentUser.value) && location === routeKey() && logout === getCurrentUserLogoutEpoch()
      if (loadedQuery !== fingerprint) clearData()
      loadFailure.value = null; tableLoading.value = true
      try {
        const res = await getRechargeOrders(params)
        if (!owns()) return
        const body = res?.data, total = readNonnegativeNumber(body?.total)
        if (res?.status !== 200 || !Array.isArray(body?.data) || total === null || !Number.isInteger(total)) {
          loadFailure.value = ensureRequestFailure(res); return
        }
        const rows = body.data
        // A legacy response without owner metadata is not proof of a foreign row.
        // Explicit foreign ownership must not leak rows OR its aggregate amounts.
        if (rows.some(row => !row || typeof row !== 'object' || Array.isArray(row) ||
          (!isAdmin.value && currentUser.value?.id != null && row.userId != null && String(row.userId) !== String(currentUser.value.id)))) {
          clearData(); loadFailure.value = Object.freeze({ code: 'MALFORMED_RESPONSE' }); return
        }
        dataSource.value = rows.map(row => Object.fromEntries(orderFields.filter(key => Object.hasOwn(row, key)).map(key => [key, row[key]])))
        pagination.total = total
        const page = readNonnegativeNumber(body.page), pageSize = readNonnegativeNumber(body.pageSize)
        pagination.current = Number.isInteger(page) && page > 0 ? page : params.page
        pagination.pageSize = Number.isInteger(pageSize) && pageSize > 0 ? pageSize : params.pageSize
        amountSummary.totalAmount = readNonnegativeNumber(body.summary?.totalAmount)
        amountSummary.currentPageAmount = readNonnegativeNumber(body.summary?.currentPageAmount)
        summaryIncomplete.value = amountSummary.totalAmount === null || amountSummary.currentPageAmount === null
        hasLoaded.value = true; loadedQuery = fingerprint
        if (summaryIncomplete.value) loadFailure.value = Object.freeze({ code: 'MALFORMED_RESPONSE' })
      } catch (error) {
        if (owns()) loadFailure.value = ensureRequestFailure(error)
      } finally {
        if (owns()) tableLoading.value = false
      }
    }
    const applyKeyword = () => {
      filters.keyword = normalizeSearchKeyword(keywordInput.value); keywordInput.value = filters.keyword
      pagination.current = 1; return handleLoad()
    }
    const onFilterChange = () => { pagination.current = 1; return handleLoad() }
    const onProviderEnter = () => {
      providerSubmittedByEnter = true
      lastProviderEnterValue = String(filters.paymentProvider || '').trim()
      return onFilterChange()
    }
    const onProviderBlur = () => {
      const current = String(filters.paymentProvider || '').trim()
      if (providerSubmittedByEnter && current === lastProviderEnterValue) {
        providerSubmittedByEnter = false
        return
      }
      providerSubmittedByEnter = false
      return onFilterChange()
    }
    const resetFilters = () => { resetInputs(); return handleLoad() }
    const handleTableChange = value => {
      const nextSize = Number(value?.pageSize) || pagination.pageSize
      pagination.current = Number(value?.current) || 1
      pagination.pageSize = nextSize
      rechargePagePref.setPageSize(nextSize)
      return handleLoad()
    }
    const renderHandlers = computed(() => {
      const epoch = renderKey.value, query = queryEpoch.value
      const actor = principal(currentUser.value), location = routeKey(), logout = getCurrentUserLogoutEpoch()
      const current = () => canLoadForCurrentUser() && epoch === renderEpoch && query === queryEpoch.value &&
        actor === principal(currentUser.value) && location === routeKey() && logout === getCurrentUserLogoutEpoch()
      const run = action => (...args) => { if (current()) return action(...args) }
      return {
        guardEvent(event) { if (!current()) { event.preventDefault(); event.stopImmediatePropagation() } },
        load: run(handleLoad), applyKeyword: run(applyKeyword), onFilterChange: run(onFilterChange),
        onProviderEnter: run(onProviderEnter), onProviderBlur: run(onProviderBlur),
        resetFilters: run(resetFilters), handleTableChange: run(handleTableChange),
        openStatusModal: run(openStatusModal), submitStatusChange: run(submitStatusChange),
        cancelStatusModal: run(cancelStatusModal), setStatusModalOpen: run(setStatusModalOpen),
        setKeyword: run(value => { keywordInput.value = value }), setStatus: run(value => { filters.status = value }),
        setProvider: run(value => { filters.paymentProvider = value; providerSubmittedByEnter = false }),
        setUserId: run(value => { filters.userId = value }),
        setCreatedFrom: run(value => { filters.createdFrom = value }),
        setCreatedTo: run(value => { filters.createdTo = value }),
        setPaidFrom: run(value => { filters.paidFrom = value }),
        setPaidTo: run(value => { filters.paidTo = value }),
        setAmountMin: run(value => { filters.amountMin = value }),
        setAmountMax: run(value => { filters.amountMax = value }),
        isCurrentFailure: (failure, context) => current() && failure === loadFailure.value && context === queryEpoch.value,
      }
    })
    const applyRouteQueryFilters = () => {
      const q = route()?.query || {}
      if (isAdmin.value && q.userId !== undefined) {
        const parsed = Number(Array.isArray(q.userId) ? q.userId[0] : q.userId)
        if (Number.isInteger(parsed) && parsed > 0) filters.userId = parsed
      }
      if (q.keyword !== undefined) {
        const kw = normalizeSearchKeyword(Array.isArray(q.keyword) ? q.keyword[0] : q.keyword)
        if (kw) {
          filters.keyword = kw
          keywordInput.value = kw
        }
      }
    }
    const columns = computed(() => [
      { title: '订单号', dataIndex: 'orderNo', key: 'orderNo', width: 240 },
      { title: '用户', dataIndex: 'username', key: 'username', width: 230 },
      { title: '金额', dataIndex: 'amount', key: 'amount', width: 120 },
      { title: '支付方式', dataIndex: 'paymentMethodNameSnapshot', key: 'paymentMethodNameSnapshot', width: 150 },
      { title: '状态', dataIndex: 'status', key: 'status', width: 120 },
      { title: '第三方单号', dataIndex: 'thirdPartyOrderNo', key: 'thirdPartyOrderNo', width: 220 },
      { title: '支付时间', dataIndex: 'paidAt', key: 'paidAt', width: 122 },
      { title: '创建时间', dataIndex: 'createdAt', key: 'createdAt', width: 122 },
      ...(canEditStatus.value ? [{ title: '运营核对', key: 'review', width: 120 }] : []),
    ])
    const tablePrefScope = () => buildTablePreferenceScope(currentUser.value)
    const { density: tableDensity, setDensity: setTableDensity } = useTableDensityPreference({
      pageKey: 'RechargeOrderList', scope: tablePrefScope, defaultDensity: 'middle',
    })
    const {
      visibleColumns, selectedKeys: selectedColumnKeys, columnOptions,
      hasCustomOrder: hasCustomColumnOrder, scopeKey: columnScopeKey,
      setSelectedKeys: setSelectedColumnKeys, setOrderedKeys: setOrderedColumnKeys,
      resetColumnOrder, resetColumns,
    } = useTableColumnPreferences({
      pageKey: 'RechargeOrderList', columns, scope: tablePrefScope,
      requiredKeys: ['orderNo', 'amount', 'status'], pinnedEndKeys: ['review'],
    })

    watch(() => [currentUser.value, getCurrentUserLogoutEpoch()], ([user], [previous]) => {
      const logout = getCurrentUserLogoutEpoch()
      const changed = principal(user) !== principal(previous) || logout !== observedLogoutEpoch
      observedLogoutEpoch = logout
      if (changed) retireView()
    }, { flush: 'sync' })
    watch(routeKey, () => {
      retireView()
      applyRouteQueryFilters()
    }, { flush: 'sync' })
  onMounted(() => {
    mounted = true
    applyRouteQueryFilters()
    void handleLoad()
  })
  onBeforeUnmount(() => { alive = false; mounted = false; retireView() })
    const summary = computed(() => ({
      total: hasLoaded.value ? pagination.total : '--',
      currentPageCount: hasLoaded.value ? dataSource.value.length : '--',
      totalAmount: amountSummary.totalAmount ?? '--',
      currentPageAmount: amountSummary.currentPageAmount ?? '--',
    }))

    return {
      filterFieldId,
      formatAdminUserIdentity,
      openOrderInspector,
      tableDensity, setTableDensity,
      columns, visibleColumns, selectedColumnKeys, columnOptions, hasCustomColumnOrder, columnScopeKey,
      setSelectedColumnKeys, setOrderedColumnKeys, resetColumnOrder, resetColumns,
      canLoadForCurrentUser, pageRoot, renderKey, queryEpoch, renderHandlers, hasLoaded, loadFailure,
      handleLoad, applyKeyword, onFilterChange, resetFilters, handleTableChange,
      loadFailureMessage: computed(() => summaryIncomplete.value
        ? '充值记录已读取，但金额统计尚未确认；请重试读取，此处不会创建订单或支付。'
        : hasLoaded.value
        ? '保留上次已读取结果，当前刷新未成功；请重试读取，此处不会创建订单或支付。'
        : '充值记录未加载成功，请核对当前筛选条件后重试读取；此处不会创建订单或支付。'),
      dataSource,
      tableLoading,
      pagination,
      summary,
      isAdmin, filters, keywordInput, sumTableColumnWidths, canEditStatus, statusModalVisible,
      statusSubmitting, statusTarget, statusError, reviewOptions, canReviewOrder,
      activeFilterCount: computed(() => countActiveFilters({ keyword: filters.keyword, status: filters.status, paymentProvider: filters.paymentProvider, userId: filters.userId, createdFrom: filters.createdFrom, createdTo: filters.createdTo, paidFrom: filters.paidFrom, paidTo: filters.paidTo, amountMin: filters.amountMin, amountMax: filters.amountMax })),
      statusOptions: STATUS_OPTIONS,
    }
  },
  methods: {
    formatAmount(value) {
      // 充值金额固定 2 位小数（支付渠道只支持「分」），与余额的 6 位精度区分开。
      const amount = readNonnegativeNumber(value)
      return amount !== null ? amount.toFixed(2) : '--'
    },
    formatDateTime(value) {
      if (!value) {
        return '-'
      }
      const date = new Date(value)
      if (Number.isNaN(date.getTime())) {
        return value
      }
      return new Intl.DateTimeFormat('sv-SE', {
        timeZone: 'Asia/Shanghai', year: 'numeric', month: '2-digit', day: '2-digit',
        hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false,
      }).format(date).replace(' ', '\n')
    },
    buildStatusLabel(value) {
      const normalized = String(value || '').trim().toLowerCase()
      if (normalized === 'paid') return '已支付'
      if (normalized === 'pending') return '待支付'
      if (normalized === 'awaiting_callback') return '已核对，待回调'
      if (normalized === 'refunded') return '已退款'
      if (normalized === 'closed') return '已关闭'
      return value || '-'
    },
    buildStatusColor(value) {
      const normalized = String(value || '').trim().toLowerCase()
      if (normalized === 'paid') return 'green'
      if (normalized === 'pending') return 'gold'
      if (normalized === 'closed') return 'default'
      return 'blue'
    },
  },
})
</script>

<style scoped>
.summary-hint { margin-top: 8px; color: var(--console-muted); font-size: 12px; line-height: 1.6; }
.filter-form { margin: 20px 0; }
.page-alert { margin-bottom: 16px; }
.money-cell, .time-cell { font-variant-numeric: tabular-nums; }
.time-cell { white-space: pre-line; }
@media (max-width: 640px) {
  .filter-form :deep(.ant-form-item) { width: 100%; }
  .filter-form :deep(.ant-form-item-control) { flex: 1; }
  .filter-form :deep(.ant-input-search), .filter-form :deep(.ant-input), .filter-form :deep(.ant-select) { width: 100% !important; }
}
</style>
