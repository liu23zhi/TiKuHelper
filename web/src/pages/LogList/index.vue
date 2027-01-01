<template>
  <div class="console-page log-page">
    <ConsolePageHeading title="操作日志" description="按关键词、模块和操作类型查看操作记录。">
      <template #actions><a-space wrap><a-button type="primary" :loading="tabLoading" :disabled="!isAdmin" @click="handleLogList">刷新</a-button></a-space></template>
    </ConsolePageHeading>
    <ConsolePanel class="filter-panel">
      <a-form layout="inline" class="filter-form">
        <a-form-item label="关键词" :html-for="filterFieldId('keyword')">
          <a-input-search
            :id="filterFieldId('keyword')"
            v-model:value="keywordInput"
            placeholder="说明 / 用户名 / IP"
            allow-clear
            style="width: 240px"
            @search="applyKeyword"
            @press-enter="applyKeyword"
          />
        </a-form-item>
        <a-form-item label="模块" :html-for="filterFieldId('module')">
          <a-select
            :id="filterFieldId('module')"
            v-model:value="filters.module"
            allow-clear
            placeholder="全部模块"
            style="width: 160px"
            :options="moduleOptions"
            @change="onFilterChange"
          />
        </a-form-item>
        <a-form-item label="操作类型" :html-for="filterFieldId('action')">
          <a-select
            :id="filterFieldId('action')"
            v-model:value="filters.action"
            allow-clear
            placeholder="全部操作"
            style="width: 160px"
            :options="actionOptions"
            @change="onFilterChange"
          />
        </a-form-item>
        <a-form-item label="用户 ID">
          <a-input-number v-model:value="filters.userId" :min="1" placeholder="精确用户" style="width: 130px" @change="onFilterChange" />
        </a-form-item>
        <a-form-item label="题目 ID">
          <a-input-number v-model:value="filters.qid" :min="1" placeholder="精确题目" style="width: 130px" @change="onFilterChange" />
        </a-form-item>
        <a-form-item label="请求 ID">
          <a-input v-model:value="filters.requestId" allow-clear placeholder="精确请求 ID" style="width: 210px" @press-enter="onFilterChange" @blur="onTextFilterBlur('requestId')" />
        </a-form-item>
        <a-form-item label="客户端 IP">
          <a-input v-model:value="filters.clientIp" allow-clear placeholder="精确 IP" style="width: 160px" @press-enter="onFilterChange" @blur="onTextFilterBlur('clientIp')" />
        </a-form-item>
        <a-form-item label="开始日期">
          <a-input v-model:value="filters.createdFrom" type="date" style="width: 160px" @change="onFilterChange" aria-label="创建日期起始" />
        </a-form-item>
        <a-form-item label="结束日期">
          <a-input v-model:value="filters.createdTo" type="date" style="width: 160px" @change="onFilterChange" aria-label="创建日期截止" />
        </a-form-item>
        <a-form-item>
          <a-space>
            <a-button @click="resetFilters">重置筛选</a-button>
            <a-tag v-if="activeFilterCount > 0" color="blue">已启用 {{ activeFilterCount }} 个筛选条件</a-tag>
          </a-space>
        </a-form-item>
      </a-form>
      <a-alert
        type="info"
        show-icon
        class="page-alert"
        :message="isAdmin ? '当前显示全站审计日志，可按关键词（说明 / 用户名 / 客户端 IP）、模块与操作类型筛选。搜题日志会拆分展示请求接口、请求参数、请求 ID、命中渠道及错误原因、计费渠道以及原始请求 / 响应快照。' : '当前账号无日志管理权限。'"
      />
    </ConsolePanel>

    <ConsolePanel class="table-card">
      <RequestFailureAlert v-if="listFailure" :failure="listFailure"
        message="获取操作日志失败，请重试。" :retryable="true" :busy="tabLoading"
        :context-key="listFailureContext" :is-current="isCurrentListFailure" @retry="guardedRetryListFailure" />
      <a-alert v-else-if="loadError" class="log-read-error" type="error" show-icon :message="loadError" />
      <ConsoleTableToolbar :density="tableDensity" @update:density="setTableDensity">
        <template #left>
          <span class="table-view-hint">默认展示核心列，完整请求/响应快照可在右侧「详情」抽屉查看，或在列设置中自由勾选与拖拽排序。</span>
        </template>
        <TableColumnSettings :model-value="selectedColumnKeys" :options="columnOptions"
          :context-key="columnScopeKey" :priority-keys="columnPriorityKeys"
          :has-custom-order="hasCustomColumnOrder" :show-all-button="true" reset-label="恢复默认"
          @update:model-value="setSelectedColumnKeys" @update:order="setOrderedColumnKeys"
          @reset-order="resetColumnOrder" @show-all="showAllColumns" @reset="resetColumns" />
      </ConsoleTableToolbar>
      <ConsoleTableShell label="操作日志记录">
        <a-table
          class="desktop-log-table"
          bordered
          :size="tableDensity"
          :data-source="dataSource"
          :columns="visibleColumns"
          :loading="tabLoading"
          :pagination="pagination"
          row-key="id"
          table-layout="fixed"
          :scroll="{ x: tableScrollX }"
          :row-class-name="record => selectedLogRecord?.id === record.id && logDetailOpen ? 'log-row-active' : ''"
          @change="handleTableChange"
        >
          <template #bodyCell="{ column, record, text }">
            <template v-if="column.key === 'module'">
              <a-tag color="blue" class="filterable-tag" title="点击按此模块筛选" @click="filterByModule(record.module)">{{ buildModuleLabel(record.module) }}</a-tag>
            </template>
            <template v-else-if="column.key === 'status'">
              <a-tag :color="buildStatusColor(record)">
                {{ buildStatusLabel(record) }}
              </a-tag>
            </template>
            <template v-else-if="column.key === 'sensitiveFlag'">
              <!-- 只打标记：命中显示红色徽章 + tooltip 明细；检测通过显示弱化徽章；
                   未检测不显示任何标签（后端不下发字段）。 -->
              <a-tooltip v-if="buildSensitiveBadge(record).label" :title="buildSensitiveBadge(record).title">
                <a-tag :color="buildSensitiveBadge(record).color">{{ buildSensitiveBadge(record).label }}</a-tag>
              </a-tooltip>
              <span v-else class="log-sensitive-empty">-</span>
            </template>
            <template v-else-if="column.key === 'username'">
              <UserEntityLink
                v-if="buildLogUsername(record)"
                :user-id="record.userId"
                :username="record.username"
                :clickable="isAdmin"
              />
              <span v-else>-</span>
            </template>
            <template v-else-if="column.key === 'summary'">
              <SensitiveText
                :text="sensitiveTextFor(record.id, 'summary', buildStructuredFields(record).summary)"
                :is-sensitive="isSensitiveRow(record)"
                :server-masked="isServerMaskedRow(record)"
                :can-reveal="isAdmin"
                :revealed="isRevealed(record.id, 'summary')"
                v-on="{ 'update:revealed': (value) => setRevealed(record.id, 'summary', value) }"
              />
            </template>
            <template v-else-if="column.key === 'project'">
              <OverflowTableText
                :text="buildProjectText(record)"
                :expanded="isSnapshotExpanded(record.id, 'project')"
                @toggle="toggleSnapshotExpanded(record.id, 'project')"
              />
            </template>
            <template v-else-if="column.key === 'detail'">
              <!-- 详情列是**派生结果**（答案文本）：服务端已遮挡时它就是占位，
                   不能再交给 OverflowTableText 当原文处理。 -->
              <SensitiveText
                v-if="isSensitiveRow(record)"
                :text="sensitiveTextFor(record.id, 'detail', buildTableDetail(record))"
                :is-sensitive="true"
                :server-masked="isServerMaskedRow(record)"
                :can-reveal="isAdmin"
                :revealed="isRevealed(record.id, 'detail')"
                v-on="{ 'update:revealed': (value) => setRevealed(record.id, 'detail', value) }"
              />
              <OverflowTableText
                v-else
                :text="buildTableDetail(record)"
                :expanded="isSnapshotExpanded(record.id, 'detail')"
                @toggle="toggleSnapshotExpanded(record.id, 'detail')"
              />
            </template>
            <template v-else-if="column.key === 'requestId'">
              <CopyableIdentifier
                :value="buildStructuredFields(record).requestId"
                label="请求 ID"
                :clickable="isAdmin"
                @inspect="openRequestTrace"
              />
            </template>
            <template v-else-if="column.key === 'mode'">
              <span class="log-params-cell">{{ buildStructuredFields(record, '\n').mode }}</span>
            </template>
            <template v-else-if="column.key === 'requestSource'">
              <span>{{ buildStructuredFields(record).requestSource }}</span>
            </template>
            <template v-else-if="column.key === 'answerCount'">
              <span>{{ buildStructuredFields(record).answerCount }}</span>
            </template>
            <template v-else-if="column.key === 'hitProvider'">
              <div class="log-channel-cell">
                <span class="log-channel-name">{{ buildStructuredFields(record).hitProvider }}</span>
                <OverflowTableText
                  v-if="buildStructuredFields(record).failureReasons.length"
                  class="log-channel-error"
                  :text="buildStructuredFields(record).failureReasons.join('\n')"
                  :expanded="isSnapshotExpanded(record.id, 'hitProvider')"
                  @toggle="toggleSnapshotExpanded(record.id, 'hitProvider')"
                />
              </div>
            </template>
            <template v-else-if="column.key === 'billingProvider'">
              <span>{{ buildStructuredFields(record).billingProvider }}</span>
            </template>
            <template v-else-if="column.key === 'requestSnapshot'">
              <SensitiveText
                v-if="isSensitiveRow(record)"
                :text="sensitiveTextFor(record.id, 'requestSnapshot', buildStructuredFields(record).requestSnapshot)"
                :is-sensitive="true"
                :server-masked="isServerMaskedRow(record)"
                :can-reveal="isAdmin"
                :revealed="isRevealed(record.id, 'requestSnapshot')"
                v-on="{ 'update:revealed': (value) => setRevealed(record.id, 'requestSnapshot', value) }"
              />
              <OverflowTableText
                v-else
                :text="buildStructuredFields(record).requestSnapshot"
                :expanded="isSnapshotExpanded(record.id, 'requestSnapshot')"
                @toggle="toggleSnapshotExpanded(record.id, 'requestSnapshot')"
              />
            </template>
            <template v-else-if="column.key === 'responseSnapshot'">
              <SensitiveText
                v-if="isSensitiveRow(record)"
                :text="sensitiveTextFor(record.id, 'responseSnapshot', buildStructuredFields(record).responseSnapshot)"
                :is-sensitive="true"
                :server-masked="isServerMaskedRow(record)"
                :can-reveal="isAdmin"
                :revealed="isRevealed(record.id, 'responseSnapshot')"
                v-on="{ 'update:revealed': (value) => setRevealed(record.id, 'responseSnapshot', value) }"
              />
              <OverflowTableText
                v-else
                :text="buildStructuredFields(record).responseSnapshot"
                :expanded="isSnapshotExpanded(record.id, 'responseSnapshot')"
                @toggle="toggleSnapshotExpanded(record.id, 'responseSnapshot')"
              />
            </template>
            <template v-else-if="column.key === 'clientIp'">
              <IpEntityCell
                :ip="record.clientIp"
                :location="ipLocations[normalizeLocationKey(record.clientIp)]"
                :is-admin="isAdmin"
                @filter="filterByIp"
              />
            </template>
            <template v-else-if="column.key === 'qid'">
              <button
                v-if="isAdmin && Number(record.qid) > 0"
                type="button"
                class="entity-pill-btn"
                @click="openQuestion(record.qid)"
              >#{{ record.qid }}</button>
              <span v-else>{{ buildLogLocalQuestionId(record) }}</span>
            </template>
            <template v-else-if="column.key === 'billingIds'">
              <span v-if="isAdmin && record.billingIds?.length" class="log-billing-pills">
                <button
                  v-for="billId in record.billingIds.slice(0, 2)"
                  :key="billId"
                  type="button"
                  class="entity-pill-btn"
                  @click="openBilling(billId)"
                >#{{ billId }}</button>
                <a-button v-if="record.billingIds.length > 2" type="link" size="small" style="padding: 0; height: auto" @click="openLogDetail(record)">+{{ record.billingIds.length - 2 }}</a-button>
              </span>
              <span v-else class="log-billing-ids">{{ record.billingIds?.length ? record.billingIds.join('\n') : '-' }}</span>
            </template>
            <template v-else-if="column.key === 'createTime'">
              <span class="log-time-cell">{{ formatDateForTable(text || record.createTime) }}</span>
            </template>
            <template v-else-if="column.key === 'action'">
              <a-button type="link" size="small" style="padding: 0" @click="openLogDetail(record)">详情</a-button>
            </template>
            <template v-else>{{ text }}</template>
          </template>
          <template #emptyText>
            <a-empty v-if="!tabLoading && !loadError" description="当前还没有日志记录" />
            <span v-else>{{ loadError ? (isAdmin ? '加载未完成，请重试。' : '当前账号无日志管理权限。') : '正在加载操作日志…' }}</span>
          </template>
        </a-table>
      </ConsoleTableShell>
      <div class="mobile-log-list">
        <article v-for="record in dataSource" :key="record.id" class="mobile-log-card">
          <header class="mobile-log-card__header">
            <a-tag color="blue">{{ buildModuleLabel(record.module) }}</a-tag>
            <a-tag :color="buildStatusColor(record)">{{ buildStatusLabel(record) }}</a-tag>
          </header>
          <strong>{{ buildStructuredFields(record).summary }}</strong>
          <dl class="mobile-log-card__meta">
            <div><dt>项目</dt><dd>{{ buildProjectText(record) }}</dd></div>
            <div><dt>操作人</dt><dd>{{ buildLogUsername(record) }}</dd></div>
            <div><dt>时间</dt><dd class="mobile-log-time">{{ formatDateForTable(record.createTime) }}</dd></div>
            <div><dt>IP</dt><dd>{{ record.clientIp || '-' }}</dd></div>
          </dl>
          <p class="mobile-log-card__detail">
            <SensitiveText
              :text="sensitiveTextFor(record.id, 'mobileDetail', buildRowDetail(record))"
              :is-sensitive="isSensitiveRow(record)"
              :server-masked="isServerMaskedRow(record)"
              :can-reveal="isAdmin"
              :revealed="isRevealed(record.id, 'mobileDetail')"
              v-on="{ 'update:revealed': (value) => setRevealed(record.id, 'mobileDetail', value) }"
            />
          </p>
          <p v-if="buildSensitiveBadge(record).label" class="mobile-log-card__sensitive">
            <a-tag :color="buildSensitiveBadge(record).color">{{ buildSensitiveBadge(record).label }}</a-tag>
            <span>{{ buildSensitiveBadge(record).title }}</span>
          </p>
        </article>
        <p v-if="tabLoading" role="status">正在加载操作日志…</p>
        <a-empty v-if="!dataSource.length && !tabLoading && !loadError" description="当前还没有日志记录" />
      </div>
      <div class="mobile-log-pagination">
        <a-pagination :current="pagination.current" :page-size="pagination.pageSize" :total="pagination.total" size="small" show-less-items @change="handleMobilePageChange" />
      </div>
    </ConsolePanel>
    <AdminDataTransfer v-if="isAdmin" resource="logs" title="操作日志" />
    <LogDetailDrawer
      v-if="selectedLogRecord"
      v-model:open="logDetailOpen"
      :record="selectedLogRecord"
      :is-admin="isAdmin"
      :module-label="buildModuleLabel(selectedLogRecord.module)"
      :status-label="buildStatusLabel(selectedLogRecord)"
      :status-color="buildStatusColor(selectedLogRecord)"
      :sensitive-badge="buildSensitiveBadge(selectedLogRecord)"
      :formatted-time="formatDateForTable(selectedLogRecord.createTime)"
      :ip-location="ipLocations[normalizeLocationKey(selectedLogRecord.clientIp)] || ''"
      :structured="buildStructuredFields(selectedLogRecord, '\n')"
      :project-text="buildProjectText(selectedLogRecord)"
      :summary-text="sensitiveTextFor(selectedLogRecord.id, 'summary', buildStructuredFields(selectedLogRecord).summary)"
      :detail-text="sensitiveTextFor(selectedLogRecord.id, 'detail', buildTableDetail(selectedLogRecord))"
      :request-snapshot-text="sensitiveTextFor(selectedLogRecord.id, 'requestSnapshot', buildStructuredFields(selectedLogRecord).requestSnapshot)"
      :response-snapshot-text="sensitiveTextFor(selectedLogRecord.id, 'responseSnapshot', buildStructuredFields(selectedLogRecord).responseSnapshot)"
      :is-sensitive="isSensitiveRow(selectedLogRecord)"
      :is-server-masked="isServerMaskedRow(selectedLogRecord)"
      :is-revealed="field => isRevealed(selectedLogRecord.id, field)"
      :has-prev="selectedLogIndex > 0"
      :has-next="selectedLogIndex >= 0 && selectedLogIndex < dataSource.length - 1"
      @prev="stepLogDetail(-1)"
      @next="stepLogDetail(1)"
      @toggle-reveal="(field, value) => setRevealed(selectedLogRecord.id, field, value)"
      @filter-ip="filterByIp"
    />

  </div>
</template>

<script>
import { getLogList, getIpLocations, getLogSensitiveOriginal } from '@/api/TikuComponentApi';
import { message } from 'ant-design-vue';
import { defineComponent, ref, reactive, computed, getCurrentInstance, inject, shallowRef, markRaw, useId, watch } from 'vue';
import { routeLocationKey } from 'vue-router';
import RequestFailureAlert from '@/components/RequestFailureAlert.vue'
import { ensureRequestFailure } from '@/utils/requestFailureView.mjs'
import TableColumnSettings from '@/components/TableColumnSettings.vue'
import ConsoleTableToolbar from '@/components/ConsoleTableToolbar.vue'
import UserEntityLink from '@/components/UserEntityLink.vue'
import IpEntityCell from '@/components/IpEntityCell.vue'
import CopyableIdentifier from '@/components/CopyableIdentifier.vue'
import LogDetailDrawer from './LogDetailDrawer.vue'
import { useTableColumnPreferences } from '@/composables/useTableColumnPreferences.mjs'
import { useTableDensityPreference, useTablePaginationPreferences } from '@/composables/useTablePreferences.mjs'
import { openBillingInspector, openQuestionInspector, openRequestTraceInspector } from '@/composables/useAdminEntityInspector.mjs'
import OverflowTableText from '@/components/OverflowTableText.vue';
import SensitiveText from '@/components/SensitiveText.vue';
import AdminDataTransfer from '@/components/AdminDataTransfer.vue';
import { useTableExpansion } from '@/composables/useTableExpansion.mjs';
import { sumTableColumnWidths } from '@/utils/tableLayout.mjs';
import { useCurrentUserDisplay, isAdminUser } from '@/utils/currentUser';
import { useCurrentUserRequestScope } from '@/utils/currentUserScope';
import { buildSearchParams, countActiveFilters, normalizeSearchKeyword } from '@/utils/listSearchHelpers.mjs';
import {
  collectLocationKeys,
  lookupLocationAddresses,
  normalizeLocationKey,
  formatValueWithLocation as formatValueWithLocationBase,
} from '@/utils/locationHelpers.mjs';
import {
  LOG_MODULE_OPTIONS,
  LOG_ACTION_OPTIONS,
  buildLogModuleLabel,
  buildLogUsername,
  buildLogLocalQuestionId,
  buildLogQidLabel,
  buildLogRowDetail,
  buildLogTableDetail,
  buildLogStatusColor,
  buildLogStatusLabel,
  buildLogStructuredFields,
  buildLogProjectText,
  buildSensitiveBadge,
  formatShanghaiLogDate,
} from '@/utils/logListHelpers.mjs';
function formatValueWithLocation(rawValue, address) {
  return formatValueWithLocationBase(rawValue, address)
}

/**
 * 展开状态的键：一条日志的某个字段。
 *
 * 用「:」分隔而不是只按 id，是因为同一条日志有 5 个可展开字段
 * （说明 / 详情 / 原始请求 / 原始响应 / 移动端详情），
 * 只按 id 会让「展开详情」顺带把「原始响应」也展开。
 */
function revealKey(id, field) {
  return `${id}:${field}`
}

/** 行是否命中敏感词。判据只有后端下发的 sensitiveFlag。 */
function isSensitiveRow(record) {
  return record?.sensitiveFlag === true
}

/** 后端是否已经遮挡了这行（此时拿到的 text 本身就是占位）。 */
function isServerMaskedRow(record) {
  return record?.sensitiveMasked === true
}

/**
 * 该字段当前该显示的文本。
 *
 * 展开且原文已取回 → 原文；否则 → 列表接口给的值（服务端已遮挡，或占位）。
 * 这样模板不必关心「展开后从哪拿」，只需一处集中判断。
 */
function revealedTextFor(state, id, field, fallback) {
  const key = revealKey(id, field)
  if (state?.revealedFields?.[key] !== true) {
    return fallback
  }
  const original = state?.revealedOriginals?.[key]
  return typeof original === 'string' && original !== '' ? original : fallback
}

/**
 * 从原文接口响应里挑出该字段的原文。
 *
 * 原文接口一次返回全部三段（description / oldAnswer / newAnswer），
 * 这里按字段映射，避免每个字段都发一次请求。
 */
function pickOriginalField(payload, field) {
  const mapping = {
    summary: payload.originalDescription,
    mobileDetail: payload.originalNewAnswer || payload.originalDescription,
    detail: payload.originalNewAnswer,
    requestSnapshot: payload.originalOldAnswer,
    responseSnapshot: payload.originalNewAnswer,
  }
  const value = mapping[field]
  return typeof value === 'string' ? value : ''
}

// Live data and query state belong to one mounted log view, not the module cache.
function createLogListState() {
  const dataSource = ref([])
  const tabLoading = ref(true)
  const loadError = ref('')

  // 归属地映射：key 为归一化后的 IP，value 为展示文本。
  // 渲染时按行取值，无需改写 dataSource 的行对象。
  const ipLocations = reactive({})

  // enrichClientIps 批量拉取本页来源 IP 的归属地。
  //
  // 失败静默：归属地只是展示增强，未配置密钥或上游异常时对应列退化为只显示原始 IP。
  function enrichClientIps(rows, owns = () => true) {
    const ips = collectLocationKeys(rows, 'clientIp')
    if (!ips.length) {
      return
    }
    lookupLocationAddresses('ip', ips, getIpLocations)
      .then((addresses) => {
        if (!owns()) return
        Object.keys(addresses).forEach((key) => {
          ipLocations[normalizeLocationKey(key)] = addresses[key]
        })
      })
  }
  const filters = reactive({
    keyword: '',
    module: undefined,
    action: undefined,
    userId: undefined,
    qid: undefined,
    requestId: '',
    clientIp: '',
    createdFrom: '',
    createdTo: '',
  })
  const lastAppliedTextFilters = { requestId: '', clientIp: '' }
  // 关键词输入框的即时值：只有点「搜索」或回车才生效，避免每敲一个字就请求一次。
  const keywordInput = ref('')
  // 敏感原文的展开状态与已取回的原文（按 `${id}:${field}` 索引）。
  //
  // 默认空 = 全部遮挡。管理员点「显示原文」才会往这里写，
  // 换个筛选或换页时由 resetRevealed 清空 —— 否则上一页展开过的行
  // 会在新结果里「继承」展开状态（同一个 id 复用时尤其危险）。
  const revealedFields = reactive({})
  const revealedOriginals = reactive({})
  const revealLoading = reactive({})
  const pagination = reactive({
    current: 1,
    pageSize: 10,
    total: 0,
    showSizeChanger: true,
    showQuickJumper: true,
    showTotal: (total) => `共 ${total} 条`,
    pageSizeOptions: ['10', '20', '50', '100']
  })
  function resetRevealed() {
    Object.keys(revealedFields).forEach((key) => { delete revealedFields[key] })
    Object.keys(revealedOriginals).forEach((key) => { delete revealedOriginals[key] })
    Object.keys(revealLoading).forEach((key) => { delete revealLoading[key] })
  }
  return {
    dataSource, tabLoading, loadError, ipLocations, filters, lastAppliedTextFilters, keywordInput, pagination, enrichClientIps,
    revealedFields, revealedOriginals, revealLoading, resetRevealed,
  }
}

const moduleLabels = LOG_MODULE_OPTIONS.map((option) => option.label)
const logColumnWidths = {
  createTime: 190,
  module: Math.max(...moduleLabels.map((label) => [...label].reduce((width, character) => width + (character.codePointAt(0) > 127 ? 13 : 7), 0))) + 48,
  status: 76,
  // 敏感词徽章：两字标签 + 内边距
  sensitiveFlag: 96,
  username: 230,
  clientIp: 262, // （中国 新疆 乌鲁木齐 中国教育网）
  qid: 104,
  billingIds: 104,
  summary: 156, // 远程验证码二验成功
  project: 170, // 「搜索答案，题目：…」等派生文本，超长走 OverflowTableText 展开
  hitProvider: 170,
  billingProvider: 170,
  detail: 170,
  requestId: 310, // UUID request ID
  mode: 160, // deepThinking=true
  requestSource: 124,
  answerCount: 76,
  requestSnapshot: 170,
  responseSnapshot: 170,
  action: 88,
}
export default defineComponent({
  name: 'LogList',
  components: { RequestFailureAlert, TableColumnSettings, ConsoleTableToolbar, UserEntityLink, IpEntityCell, CopyableIdentifier, LogDetailDrawer, OverflowTableText, SensitiveText, AdminDataTransfer },
  setup() {
    const filterIdPrefix = 'log-list-' + useId()
    const filterFieldId = field => filterIdPrefix + '-' + field
    const logState = markRaw(createLogListState())
    const { dataSource, tabLoading, loadError, ipLocations, filters, keywordInput, pagination } = logState
    const { currentUser } = useCurrentUserDisplay()
    const snapshots = useTableExpansion(dataSource)
    const selectedLogRecord = ref(null)
    const logDetailOpen = ref(false)
    let listRequestVersion = 0
    const listFailure = shallowRef(null)
    const listFailureContext = ref(0)
    const instance = getCurrentInstance()
    const { captureDataOwner, canLoadForCurrentUser } = useCurrentUserRequestScope(currentUser, {
      clear() {
        listRequestVersion += 1
        listFailure.value = null
        listFailureContext.value += 1
        dataSource.value = []
        tabLoading.value = false
        loadError.value = currentUser.value && !isAdminUser(currentUser.value) ? '当前账号无日志管理权限。' : ''
        pagination.total = 0
        Object.keys(ipLocations).forEach(key => { delete ipLocations[key] })
        logState.lastAppliedTextFilters.requestId = ''
        logState.lastAppliedTextFilters.clientIp = ''
        logDetailOpen.value = false
        selectedLogRecord.value = null
        logState.resetRevealed()
        snapshots.clear()
      },
      reset() {
        filters.keyword = ''
        keywordInput.value = ''
        filters.module = undefined
        filters.action = undefined
        pagination.current = 1
      },
      reload() { instance.proxy.handleLogList() },
    })
    const isCurrentListFailure = (failure, contextKey) => canLoadForCurrentUser()
      && Boolean(failure) && failure === listFailure.value && contextKey === listFailureContext.value
    const captureListRequest = () => {
      const requestVersion = ++listRequestVersion
      listFailure.value = null
      listFailureContext.value += 1
      const ownsData = captureDataOwner()
      return () => ownsData() && requestVersion === listRequestVersion
    }
    const expandedColumnWidth = (field) => snapshots.columnWidth(field, logColumnWidths[field], 236)

    // fetchOriginal 按需取一条日志的原文（仅管理员；服务端还有 RequireAdmin）。
    //
    // 失败静默保留遮挡：拿不到原文就维持现状是最安全的方向 ——
    // 反过来「请求失败就显示原文」等于把权限判断交给网络。
    const fetchOriginal = (id, field) => {
      const key = revealKey(id, field)
      const owns = captureDataOwner()
      const requestVersion = listRequestVersion
      const isCurrent = () => owns() && requestVersion === listRequestVersion
      logState.revealLoading[key] = true
      getLogSensitiveOriginal(id).then((res) => {
        delete logState.revealLoading[key]
        if (!isCurrent()) return
        // 请求期间可能已收起或换页：只在仍处于展开态时回填。
        if (logState.revealedFields[key] !== true) return
        if (res?.status !== 200 || !res?.data) {
          delete logState.revealedFields[key]
          message.error(String(res?.message || res?.data?.message || '').trim() || '读取敏感原文失败，请重试')
          return
        }
        const original = pickOriginalField(res.data, field)
        if (original) {
          logState.revealedOriginals[key] = original
        } else {
          delete logState.revealedFields[key]
          message.error('未能获取该字段的敏感原文，请重试')
        }
      }).catch(() => {
        delete logState.revealLoading[key]
        if (!isCurrent()) return
        if (logState.revealedFields[key] === true) {
          delete logState.revealedFields[key]
          message.error('读取敏感原文失败，请重试')
        }
      })
    }
    const columns = computed(() => [
        {
          title: '时间',
          dataIndex: 'createTime',
          key: 'createTime',
          width: logColumnWidths.createTime,
        },
        {
          title: '模块',
          dataIndex: 'module',
          key: 'module',
          width: logColumnWidths.module,
        },
        {
          title: '状态',
          dataIndex: 'status',
          key: 'status',
          width: logColumnWidths.status,
        },
        {
          // 紧跟「状态」：命中敏感词时第一眼能看到，但它只是**标记**，
          // 不参与状态判定、也不改写任何原文（详见 logListHelpers 的 buildSensitiveBadge）。
          title: '敏感词',
          dataIndex: 'sensitiveFlag',
          key: 'sensitiveFlag',
          width: logColumnWidths.sensitiveFlag,
        },
        {
          title: '用户',
          dataIndex: 'username',
          key: 'username',
          width: logColumnWidths.username,
        },
        {
          title: '来源 IP',
          dataIndex: 'clientIp',
          key: 'clientIp',
          width: logColumnWidths.clientIp,
        },
        {
          title: '本地题库 ID',
          dataIndex: 'qid',
          key: 'qid',
          width: logColumnWidths.qid,
        },
        {
          title: '账单 ID',
          dataIndex: 'billingIds',
          key: 'billingIds',
          width: logColumnWidths.billingIds,
        },
        {
          title: '说明',
          dataIndex: 'summary',
          key: 'summary',
          width: logColumnWidths.summary,
        },
        {
          // 紧跟「说明」：值由后端读取时派生（不落库），前端只负责渲染。
          title: '项目',
          dataIndex: 'project',
          key: 'project',
          width: expandedColumnWidth('project'),
        },
        {
          // 紧跟「说明」：搜题失败时的原因必须第一眼看到（详见 logListHelpers 的 buildHitProviderFields）。
          title: '命中渠道 / 错误原因',
          dataIndex: 'hitProvider',
          key: 'hitProvider',
          width: expandedColumnWidth('hitProvider'),
        },
        {
          title: '计费渠道 / 耗时',
          dataIndex: 'billingProvider',
          key: 'billingProvider',
          width: logColumnWidths.billingProvider,
        },
        {
          // 详情列直接给「结果」（答案），不再放错误原因。
          title: '详情',
          dataIndex: 'detail',
          key: 'detail',
          width: expandedColumnWidth('detail'),
        },
        {
          title: '请求 ID',
          dataIndex: 'requestId',
          key: 'requestId',
          width: logColumnWidths.requestId,
        },
        {
          title: '请求参数',
          dataIndex: 'mode',
          key: 'mode',
          width: logColumnWidths.mode,
        },
        {
          title: '请求接口',
          dataIndex: 'requestSource',
          key: 'requestSource',
          width: logColumnWidths.requestSource,
        },
        {
          title: '答案数',
          dataIndex: 'answerCount',
          key: 'answerCount',
          width: logColumnWidths.answerCount,
        },
        {
          title: '原始请求',
          dataIndex: 'requestSnapshot',
          key: 'requestSnapshot',
          width: expandedColumnWidth('requestSnapshot'),
        },
        {
          title: '原始响应',
          dataIndex: 'responseSnapshot',
          key: 'responseSnapshot',
          width: expandedColumnWidth('responseSnapshot'),
        },
        {
          title: '操作',
          key: 'action',
          fixed: 'right',
          width: logColumnWidths.action,
        },
      ])
    const columnPriorityKeys = ['createTime', 'module', 'status', 'sensitiveFlag', 'username', 'summary', 'project', 'hitProvider', 'clientIp', 'action']
    const logPreferenceScope = () => currentUser.value?.id ? `id:${currentUser.value.id}:role:${currentUser.value.role}:view:logs` : ''
    const { visibleColumns, selectedKeys: selectedColumnKeys, columnOptions, hasCustomOrder: hasCustomColumnOrder, scopeKey: columnScopeKey,
      setSelectedKeys: setSelectedColumnKeys, setOrderedKeys: setOrderedColumnKeys, resetColumnOrder, showAllColumns, resetColumns } = useTableColumnPreferences({
      pageKey: 'LogList', columns,
      scope: logPreferenceScope,
      requiredKeys: ['createTime', 'status', 'summary', 'project', 'hitProvider', 'action'],
      priorityKeys: columnPriorityKeys,
      defaultVisibleKeys: columnPriorityKeys,
    })
    useTablePaginationPreferences({
      pageKey: 'LogList', scope: logPreferenceScope, pagination, defaultPageSize: 10,
    })
    const { density: tableDensity, setDensity: setTableDensity } = useTableDensityPreference({
      pageKey: 'LogList', scope: logPreferenceScope, defaultDensity: 'middle',
    })
    const selectedLogIndex = computed(() => selectedLogRecord.value ? dataSource.value.findIndex(item => item.id === selectedLogRecord.value.id) : -1)
    const route = inject(routeLocationKey, null)
    const applyRouteQueryFilters = () => {
      const q = route?.query || {}
      let changed = false
      if (q.userId !== undefined) {
        const parsed = Number(Array.isArray(q.userId) ? q.userId[0] : q.userId)
        if (Number.isInteger(parsed) && parsed > 0 && filters.userId !== parsed) { filters.userId = parsed; changed = true }
      }
      if (q.qid !== undefined) {
        const parsed = Number(Array.isArray(q.qid) ? q.qid[0] : q.qid)
        if (Number.isInteger(parsed) && parsed > 0 && filters.qid !== parsed) { filters.qid = parsed; changed = true }
      }
      if (q.clientIp !== undefined) {
        const val = String(Array.isArray(q.clientIp) ? q.clientIp[0] : q.clientIp).trim()
        if (val && filters.clientIp !== val) { filters.clientIp = val; changed = true }
      }
      if (q.requestId !== undefined) {
        const val = String(Array.isArray(q.requestId) ? q.requestId[0] : q.requestId).trim()
        if (val && filters.requestId !== val) { filters.requestId = val; changed = true }
      }
      if (q.module !== undefined) {
        const val = String(Array.isArray(q.module) ? q.module[0] : q.module).trim()
        if (val && filters.module !== val) { filters.module = val; changed = true }
      }
      return changed
    }
    applyRouteQueryFilters()
    if (route) {
      watch(() => [route.query?.userId, route.query?.qid, route.query?.clientIp, route.query?.requestId, route.query?.module], () => {
        if (applyRouteQueryFilters()) {
          pagination.current = 1
          instance?.proxy?.handleLogList?.()
        }
      })
    }
    const tableScrollX = computed(() => sumTableColumnWidths(visibleColumns.value))

    return {
      filterFieldId,
      logState,
      captureListRequest, canLoadForCurrentUser,
      listFailure, listFailureContext, isCurrentListFailure,
      loadError,
      dataSource,
      // 归属地展示：映射 + 取值/格式化函数（模板按行取值）。
      ipLocations,
      normalizeLocationKey,
      formatValueWithLocation,
      tabLoading,
      pagination,
      filters,
      keywordInput,
      activeFilterCount: computed(() => countActiveFilters({ keyword: filters.keyword, module: filters.module, action: filters.action, userId: filters.userId, qid: filters.qid, requestId: filters.requestId, clientIp: filters.clientIp, createdFrom: filters.createdFrom, createdTo: filters.createdTo })),
      isSnapshotExpanded: snapshots.isExpanded,
      toggleSnapshotExpanded: snapshots.toggle,
      // 敏感文本：默认遮挡，管理员点按钮才展开（取原文走单独的管理员接口）。
      isSensitiveRow,
      isServerMaskedRow,
      isRevealed(id, field) {
        return logState.revealedFields[revealKey(id, field)] === true
      },
      revealLoadingFor(id, field) {
        return logState.revealLoading[revealKey(id, field)] === true
      },
      revealedOriginalFor(id, field) {
        const value = logState.revealedOriginals[revealKey(id, field)]
        return typeof value === 'string' ? value : ''
      },
      // 该字段当前该显示的文本：展开且原文已到 → 原文，否则 → 列表值。
      sensitiveTextFor(id, field, fallback) {
        return revealedTextFor(logState, id, field, fallback)
      },
      setRevealed(id, field, next) {
        if (!next) {
          // 收起：连取回的原文一起丢掉，避免它在内存里留到下一次展开。
          delete logState.revealedFields[revealKey(id, field)]
          delete logState.revealedOriginals[revealKey(id, field)]
          return
        }
        if (!isAdminUser(currentUser.value)) {
          // 非管理员即使误触发也不会请求原文接口（服务端还会再拦一次）。
          return
        }
        logState.revealedFields[revealKey(id, field)] = true
        if (logState.revealedOriginals[revealKey(id, field)]) {
          return
        }
        fetchOriginal(id, field)
      },
      tableScrollX,
      isAdmin: computed(() => isAdminUser(currentUser.value)),
      moduleOptions: LOG_MODULE_OPTIONS,
      actionOptions: LOG_ACTION_OPTIONS,
      columns, visibleColumns, selectedColumnKeys, columnOptions, hasCustomColumnOrder, columnScopeKey,
      columnPriorityKeys, setSelectedColumnKeys, setOrderedColumnKeys, resetColumnOrder, showAllColumns, resetColumns,
      tableDensity, setTableDensity,
      selectedLogRecord, logDetailOpen, selectedLogIndex,
      openRequestTrace: id => openRequestTraceInspector(id),
      openQuestion: id => openQuestionInspector(id),
      openBilling: id => openBillingInspector(id),

    };
  },
  mounted() {
    this.handleLogList()
  },
  methods: {
    guardedRetryListFailure(failure, contextKey) {
      if (this.isCurrentListFailure(failure, contextKey)) this.handleLogList()
    },
    buildLogUsername,
    buildModuleLabel(value) {
      return buildLogModuleLabel(value)
    },
    buildStatusLabel(record) {
      return buildLogStatusLabel(record)
    },
    buildStatusColor(record) {
      return buildLogStatusColor(record)
    },
    // 敏感词徽章：只做标记展示，不参与状态判定、不改写原文。
    buildSensitiveBadge(record) {
      return buildSensitiveBadge(record)
    },
    buildStructuredFields(record, separator = ' ') {
      return buildLogStructuredFields(record, separator)
    },
    buildRowDetail(record) {
      return buildLogRowDetail(record)
    },
    buildTableDetail(record) {
      return buildLogTableDetail(record)
    },
    buildProjectText(record) {
      return buildLogProjectText(record)
    },
    buildLogQidLabel(value) {
      return buildLogQidLabel(value)
    },
    buildLogLocalQuestionId(record) {
      return buildLogLocalQuestionId(record)
    },
    // 点「搜索」或回车时才把输入框内容变成生效的筛选条件。
    applyKeyword() {
      const { filters, keywordInput, pagination } = this.logState
      filters.keyword = normalizeSearchKeyword(keywordInput.value)
      keywordInput.value = filters.keyword
      pagination.current = 1
      this.handleLogList()
    },
    handleLogList() {
      const { dataSource, tabLoading, loadError, filters, lastAppliedTextFilters, pagination, enrichClientIps } = this.logState
      if (!this.canLoadForCurrentUser() || !this.isAdmin) return
      lastAppliedTextFilters.requestId = String(filters.requestId || '').trim()
      lastAppliedTextFilters.clientIp = String(filters.clientIp || '').trim()
      const owns = this.captureListRequest()
      loadError.value = ''
      tabLoading.value = true
      getLogList(buildSearchParams({ keyword: filters.keyword, module: filters.module, action: filters.action, userId: filters.userId, qid: filters.qid, requestId: filters.requestId, clientIp: filters.clientIp, createdFrom: filters.createdFrom, createdTo: filters.createdTo }, pagination.current, pagination.pageSize)).then(res => {
        if (!owns()) return
        if (res?.status == 200) {
          dataSource.value = Array.isArray(res?.data?.data) ? res.data.data : []
          pagination.total = res?.data?.total || 0
          pagination.current = res?.data?.page || 1
          const responseSize = Number(res?.data?.pageSize)
          if (Number.isInteger(responseSize) && responseSize > 0) {
            pagination.pageSize = responseSize
          }
          // 来源 IP 归属地单独批量拉取（失败静默）。
          enrichClientIps(dataSource.value, owns)
        } else {
          // Keep the original object: transport diagnostics are held in a WeakMap.
          dataSource.value = []
          pagination.total = 0
          this.listFailure = ensureRequestFailure(res)
          loadError.value = '获取操作日志失败，请重试。'
        }
      }).catch((error) => {
        if (!owns()) return
        // Rows from a previous filter must not masquerade as this failed result.
        dataSource.value = []
        pagination.total = 0
        loadError.value = '获取操作日志失败，请重试。'
        this.listFailure = ensureRequestFailure(error)
      }).finally(() => {
        if (!owns()) return
        tabLoading.value = false
      })
    },
    onFilterChange() {
      const { pagination } = this.logState
      pagination.current = 1
      this.handleLogList()
    },
    onTextFilterBlur(field) {
      const { filters, lastAppliedTextFilters } = this.logState
      const next = String(filters[field] || '').trim()
      if (next === lastAppliedTextFilters[field]) return
      this.onFilterChange()
    },
    resetFilters() {
      const { filters, keywordInput, pagination } = this.logState
      filters.keyword = ''
      keywordInput.value = ''
      filters.module = undefined
      filters.action = undefined
      filters.userId = undefined
      filters.qid = undefined
      filters.requestId = ''
      filters.clientIp = ''
      filters.createdFrom = ''
      filters.createdTo = ''
      pagination.current = 1
      this.handleLogList()
    },
    openLogDetail(record) {
      this.selectedLogRecord = record
      this.logDetailOpen = true
    },
    stepLogDetail(delta) {
      const idx = this.selectedLogIndex
      const next = this.dataSource[idx + delta]
      if (next) this.selectedLogRecord = next
    },
    filterByIp(ip) {
      this.logState.filters.clientIp = String(ip || '').trim()
      this.logState.pagination.current = 1
      this.logDetailOpen = false
      this.handleLogList()
    },
    filterByModule(moduleValue) {
      if (!moduleValue) return
      this.logState.filters.module = moduleValue
      this.logState.pagination.current = 1
      this.handleLogList()
    },
    handleTableChange(paginationData) {
      const { pagination } = this.logState
      const nextSize = Number(paginationData?.pageSize) || pagination.pageSize
      pagination.current = nextSize !== pagination.pageSize ? 1 : (Number(paginationData?.current) || 1)
      pagination.pageSize = nextSize
      this.handleLogList()
    },
    handleMobilePageChange(current, pageSize) {
      const { pagination } = this.logState
      pagination.current = Number(current) || 1
      pagination.pageSize = Number(pageSize) || pagination.pageSize
      this.handleLogList()
    },
    formatDateForTable(dateString) {
      return formatShanghaiLogDate(dateString)
    }
  }
});

</script>

<style scoped>
.log-read-error { margin-bottom: 16px; }
.filter-form { display: flex; flex-wrap: wrap; gap: 12px 0; }
.filter-form :deep(.ant-form-item) { margin-bottom: 0; }
.filter-panel :deep(.ant-alert) { margin-top: 16px; }
.log-params-cell, .log-billing-ids, .location-value { white-space: pre-wrap; overflow-wrap: anywhere; }
.log-time-cell { white-space: nowrap; }
.log-time-cell { font-variant-numeric: tabular-nums; }
.log-channel-cell { display: grid; gap: 8px; text-align: center; }
.log-channel-name { white-space: pre-wrap; overflow-wrap: anywhere; }
.log-channel-error { color: var(--console-danger, #c13e41); }
.log-sensitive-empty { color: var(--console-muted); }
.table-view-hint { font-size: 12px; color: var(--console-muted); }
.filterable-tag { cursor: pointer; }
.entity-pill-btn {
  padding: 1px 6px; border: 1px solid var(--console-border, #d9d9d9); border-radius: 4px;
  background: var(--console-subtle, rgba(22, 119, 255, 0.05)); color: var(--console-primary, #1677ff);
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace; font-size: 12px; cursor: pointer;
}
.entity-pill-btn:hover { background: var(--console-selected, rgba(22, 119, 255, 0.12)); }
.log-billing-pills { display: inline-flex; flex-wrap: wrap; gap: 4px; align-items: center; }
.desktop-log-table :deep(.log-row-active > td) { background: var(--console-selected, rgba(22, 119, 255, 0.08)) !important; }
/* 从手机卡片切回表格时，Ant 首帧的占位行宽度为零，避免空态文案逐字换行。 */
.desktop-log-table :deep(.ant-table-placeholder .ant-table-expanded-row-fixed) { min-width: 220px; }
.mobile-log-card__sensitive { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; margin: 8px 0 0; color: var(--console-muted); }
.mobile-log-list, .mobile-log-pagination { display: none; }
@media (max-width: 640px) {
  .filter-form { display: block; }
  .filter-form :deep(.ant-form-item) { margin: 0 0 12px; }
  .filter-form :deep(.ant-form-item-control), .filter-form :deep(.ant-input-search), .filter-form :deep(.ant-select) { width: 100% !important; }
  .desktop-log-table { display: none; }
  .mobile-log-list { display: grid; gap: 12px; }
  .mobile-log-card { padding: 16px; border: 1px solid var(--console-border); border-radius: 8px; background: var(--console-surface); min-width: 0; }
  .mobile-log-card__header { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
  .mobile-log-card__meta { display: grid; gap: 8px; margin: 16px 0 0; }
  .mobile-log-card__meta > div { display: grid; grid-template-columns: 4em minmax(0, 1fr); gap: 12px; }
  .mobile-log-card__meta dt { color: var(--console-muted); }
  .mobile-log-card__meta dd { margin: 0; white-space: pre-wrap; overflow-wrap: anywhere; }
  .mobile-log-time { white-space: pre-line; }
  .mobile-log-card__detail { margin: 16px 0 0; white-space: pre-wrap; overflow-wrap: anywhere; line-height: 1.7; }
  .mobile-log-pagination { display: flex; justify-content: center; margin-top: 16px; }
}
</style>
