<template>
  <div class="console-page script-activation-code-page">
    <ConsolePageHeading
      title="脚本一次性激活码"
      description="管理员预生成的一次性脚本激活码。列表只显示后 4 位；详情显示全码与兑换、绑定和运行记录。兑换后 30 分钟内未绑定脚本可重新使用。"
    >
      <template #actions>
        <a-button :loading="loading" :disabled="!canManage() || loading || writing" @click="loadCodes">刷新</a-button>
      </template>
    </ConsolePageHeading>

    <a-alert
      v-if="!canManage()"
      type="warning"
      show-icon
      class="page-alert"
      message="当前身份无脚本激活码管理权限，请使用管理员账号登录。"
    />

    <template v-if="canManage()">
      <ConsolePanel title="生成激活码" :description="`每次最多生成 ${batchLimit} 个，可在生成后批量复制。有效期留空表示永不过期。`">
        <a-form layout="vertical" :model="createForm" @finish="submitCreate">
          <a-row :gutter="16" align="bottom">
            <a-col :xs="24" :md="5">
              <a-form-item label="生成数量">
                <a-input-number
                  :value="createForm.count"
                  :min="1"
                  :max="batchLimit"
                  :precision="0"
                  style="width: 100%"
                  @update:value="value => (createForm.count = value)"
                />
              </a-form-item>
            </a-col>
            <a-col :xs="24" :md="10">
              <a-form-item label="备注 / 用途">
                <a-input
                  :value="createForm.remark"
                  :maxlength="255"
                  placeholder="例如：工单 2024-0413 补偿"
                  @update:value="value => (createForm.remark = value)"
                />
              </a-form-item>
            </a-col>
            <a-col :xs="24" :md="9">
              <a-form-item label="有效期（北京时间）">
                <a-input
                  :value="createForm.expiresAt"
                  placeholder="YYYY-MM-DD HH:mm:ss"
                  @update:value="value => (createForm.expiresAt = value)"
                />
              </a-form-item>
            </a-col>
          </a-row>
          <a-button type="primary" html-type="submit" :loading="writing" :disabled="writing">生成</a-button>
        </a-form>

        <a-alert v-if="createError" type="error" show-icon :message="createError" class="created-block" />

        <div v-if="createdCodes.length > 0" class="created-block">
          <a-alert type="success" show-icon :message="`已生成 ${createdCodes.length} 个激活码，请立即复制保存`" />
          <a-textarea
            :value="createdCodes.map(item => item.code).join('\n')"
            :auto-size="{ minRows: 1, maxRows: 8 }"
            aria-label="本次生成的激活码"
            readonly
            class="created-codes"
          />
        </div>
      </ConsolePanel>

      <ConsolePanel title="激活码列表" description="只显示后 4 位；点击「详情」查看全码与使用记录。">
        <div class="filter-bar">
          <a-select
            :value="filters.status"
            class="filter-status"
            aria-label="激活码状态"
            :options="statusOptions"
            @update:value="value => { filters.status = value; searchCodes() }"
          />
          <a-input
            :value="filters.usedBy"
            aria-label="使用者 ID"
            placeholder="按使用者 ID 筛选"
            @update:value="value => (filters.usedBy = value)"
            @press-enter="searchCodes"
          />
          <a-button :loading="loading" @click="searchCodes">查询</a-button>
        </div>

        <a-alert v-if="loadError" type="error" show-icon :message="loadError" class="page-alert">
          <template #action>
            <a-button size="small" :loading="loading" @click="loadCodes">重试</a-button>
          </template>
        </a-alert>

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

        <ConsoleTableShell label="激活码列表">
          <a-table
            table-layout="fixed"
            :columns="visibleColumns"
            :data-source="codes"
            :loading="loading"
            :pagination="pagination"
            :size="tableDensity"
            row-key="id"
            :scroll="{ x: sumTableColumnWidths(visibleColumns) }"
            @change="handleTableChange"
          >
            <template #bodyCell="{ column, record }">
              <code v-if="column.key === 'codeMask'" class="code-mask" :title="masksCode(record) ? '仅显示后 4 位' : undefined">{{ record.codeMask }}</code>
              <a-tag v-else-if="column.key === 'status'" :color="statusMeta(record.status).color">{{ statusMeta(record.status).label }}</a-tag>
              <span v-else-if="column.key === 'remark'" class="remark-preview" :title="record.remark">{{ record.remark || '—' }}</span>
              <UserEntityLink v-else-if="column.key === 'usedBy' && record.usedBy" :user-id="record.usedBy" :username="record.usedByUsername" />
              <span v-else-if="column.key === 'usedBy'">—</span>
              <span v-else-if="column.key === 'usedAt'">{{ formatTime(record.usedAt) || '未使用' }}</span>
              <span v-else-if="column.key === 'expiresAt'">{{ formatTime(record.expiresAt) || '永不过期' }}</span>
              <a-space v-else-if="column.key === 'actions'">
                <a-button size="small" @click="openDetail(record)">详情</a-button>
                <a-tooltip :title="getToggleDisabledReason(record.status) || undefined">
                  <span class="action-tooltip-wrap" :title="getToggleDisabledReason(record.status) || undefined">
                    <a-button
                      size="small"
                      data-activation-toggle-status
                      :loading="writing && togglingId === record.id"
                      :disabled="isStatusToggleDisabled(record.status) || writing"
                      @click="toggleDisabled(record)"
                    >{{ record.status === 'disabled' ? '启用' : '禁用' }}</a-button>
                  </span>
                </a-tooltip>
              </a-space>
            </template>
          </a-table>
        </ConsoleTableShell>
      </ConsolePanel>
    </template>

    <a-modal
      v-if="detailOpen"
      :open="detailOpen"
      :width="720"
      title="激活码详情"
      :footer="null"
      @cancel="closeDetail"
    >
      <a-spin :spinning="detailLoading">
        <a-alert v-if="detailError" type="error" show-icon :message="detailError" class="page-alert">
          <template #action>
            <a-button v-if="detailRecordId" size="small" :loading="detailLoading" @click="openDetail({ id: detailRecordId })">重试</a-button>
          </template>
        </a-alert>

        <template v-if="detail">
          <a-alert
            :type="summary.tone || (summary.used ? 'info' : 'success')"
            show-icon
            :message="summary.text"
            class="page-alert"
            data-activation-summary-alert
          />

          <a-descriptions :column="1" size="small" bordered class="detail-descriptions">
            <a-descriptions-item label="激活码">
              <code class="code-full">{{ detail.code.code }}</code>
            </a-descriptions-item>
            <a-descriptions-item label="状态">
              <a-tag :color="statusMeta(detail.code.status).color">{{ statusMeta(detail.code.status).label }}</a-tag>
            </a-descriptions-item>
            <a-descriptions-item label="备注">{{ detail.code.remark || '—' }}</a-descriptions-item>
            <a-descriptions-item label="有效期">{{ formatTime(detail.code.expiresAt) || '永不过期' }}</a-descriptions-item>
            <a-descriptions-item label="创建时间">{{ formatTime(detail.code.createdAt) || '—' }}</a-descriptions-item>
          </a-descriptions>

          <h3 class="section-title">使用记录</h3>
          <a-empty v-if="timeline.length === 0" :description="detail.code.status === 'unused' ? '该激活码尚未被使用' : '暂无使用记录'" />
          <a-timeline v-else>
            <a-timeline-item v-for="(item, index) in timeline" :key="index">
              <div class="timeline-title">
                <strong>{{ item.label }}</strong>
                <span class="hint"> {{ formatTime(item.at) }}</span>
              </div>
              <div class="hint">
                <span v-if="item.username || item.userId">用户：{{ formatAdminUserIdentity(item.username, item.userId) }}</span>
                <span v-if="item.scriptName"> · 脚本：{{ item.scriptName }}</span>
                <span v-if="item.detail"> · {{ item.detail }}</span>
              </div>
            </a-timeline-item>
          </a-timeline>
        </template>
      </a-spin>
    </a-modal>
  </div>
</template>

<script>
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { message } from 'ant-design-vue'
import ConsolePageHeading from '@/components/ConsolePageHeading.vue'
import ConsolePanel from '@/components/ConsolePanel.vue'
import ConsoleTableShell from '@/components/ConsoleTableShell.vue'
import ConsoleTableToolbar from '@/components/ConsoleTableToolbar.vue'
import TableColumnSettings from '@/components/TableColumnSettings.vue'
import UserEntityLink from '@/components/UserEntityLink.vue'
import { isAdminUser, useCurrentUserDisplay } from '@/utils/currentUser'
import { buildTablePreferenceScope, useTableDensityPreference, useTablePaginationPreferences } from '@/composables/useTablePreferences.mjs'
import { useTableColumnPreferences } from '@/composables/useTableColumnPreferences.mjs'
import { formatAdminUserIdentity } from '@/utils/adminUserIdentity.mjs'
import { sumTableColumnWidths } from '@/utils/tableLayout.mjs'
import {
  createScriptActivationCodes,
  getScriptActivationCodes,
  getScriptActivationCodeDetail,
  updateScriptActivationCode,
} from '@/api/ScriptActivationCodeApi'
import {
  BATCH_LIMIT,
  statusMeta,
  normalizeBatchCount,
  masksCode,
  buildUsageTimeline,
  summarizeUsage,
  parseExpiryInput,
  isStatusToggleDisabled,
  getToggleDisabledReason,
} from '@/utils/scriptActivationCodes.mjs'

export default {
  name: 'ScriptActivationCodePage',
  components: { ConsolePageHeading, ConsolePanel, ConsoleTableShell, ConsoleTableToolbar, TableColumnSettings, UserEntityLink },
  setup() {
    const route = useRoute()
    const { currentUser, captureUpdateGuard } = useCurrentUserDisplay()
    let alive = true, detailVersion = 0, listVersion = 0, writeVersion = 0
    // 用 route.name 白名单判「是否仍属本页」，不用挂载时快照 route.path。
    //
    // 原写法 `const mountedPath = route.path` + `route.path === mountedPath` 有两个问题：
    //   ① 它是**一次性快照**：组件实例被 Vue 复用到另一条路由时（拆路由后很常见），
    //      route.path 变了而 mountedPath 不变 → canManage 恒 false → 页面所有按钮静默禁用；
    //   ② route.path 不含 query，所以带 ?userId=1 不会误判，但 `:id?` 这类动态段会。
    //
    // 仓库里已经踩过一次同一个坑并改好了：ScriptManagement/index.vue 的
    // OWN_ROUTE_NAMES + stillOwnRoute()。这里照搬那套，保持两页判据一致。
    //
    // 本页当前只有一条路由（router.js 的 script-activation-codes），所以**现状不会误判**；
    // 改它是为了「将来给它加第二条路由时不会静默失效」——那种失效表现为按钮全灰，
    // 没有任何报错，极难定位。
    const OWN_ROUTE_NAMES = Object.freeze(['script-activation-codes'])

    // route.name 为空（未命名路由/初次解析中）时退回 matched 比对：
    // 当前匹配链里是否还挂着本页的路由记录。
    const stillOwnRoute = () => {
      const name = String(route?.name || '')
      if (name) return OWN_ROUTE_NAMES.includes(name)
      const matched = route?.matched || []
      return matched.some(record => OWN_ROUTE_NAMES.includes(String(record?.name || '')))
    }

    // 与其它管理页一致：路由、角色、状态任一变化都不再允许操作。
    const canManage = () => alive && stillOwnRoute() && isAdminUser(currentUser.value)
      && !['disabled', '0'].includes(String(currentUser.value?.status ?? 'enabled'))

    const batchLimit = BATCH_LIMIT
    const loading = ref(false)
    const writing = ref(false)
    const togglingId = ref(null)
    const loadError = ref('')
    const createError = ref('')
    const codes = ref([])
    const total = ref(0)
    const createdCodes = ref([])

    const createForm = reactive({ count: 1, remark: '', expiresAt: null })
    const filters = reactive({ status: '', usedBy: '', page: 1, pageSize: 20 })

    const detailOpen = ref(false)
    const detailRecordId = ref(null)
    const detailLoading = ref(false)
    const detailError = ref('')
    const detail = ref(null)
    const summary = computed(() => summarizeUsage(detail.value))
    const timeline = computed(() => buildUsageTimeline(detail.value?.usages))

    const statusOptions = [
      { label: '全部状态', value: '' },
      { label: '未使用', value: 'unused' },
      { label: '已兑换，待绑定', value: 'frozen' },
      { label: '已使用', value: 'used' },
      { label: '已禁用', value: 'disabled' },
      { label: '已过期', value: 'expired' },
    ]

    const columns = [
      { title: '激活码', key: 'codeMask', dataIndex: 'codeMask', width: 100 },
      { title: '状态', key: 'status', dataIndex: 'status', width: 124 },
      { title: '备注', key: 'remark', dataIndex: 'remark', width: 140 },
      { title: '使用者', key: 'usedBy', dataIndex: 'usedBy', width: 148 },
      { title: '使用时间', key: 'usedAt', dataIndex: 'usedAt', width: 150 },
      { title: '有效期至', key: 'expiresAt', dataIndex: 'expiresAt', width: 150 },
      { title: '操作', key: 'actions', width: 120, fixed: 'right' },
    ]
    const tableScrollX = sumTableColumnWidths(columns)

    const tablePrefScope = () => buildTablePreferenceScope(currentUser.value)
    const pagePref = useTablePaginationPreferences({
      pageKey: 'ScriptActivationCode', scope: tablePrefScope, defaultPageSize: 20,
    })
    filters.pageSize = pagePref.pageSize.value
    watch(() => pagePref.pageSize.value, size => { filters.pageSize = size }, { flush: 'sync' })
    const { density: tableDensity, setDensity: setTableDensity } = useTableDensityPreference({
      pageKey: 'ScriptActivationCode', scope: tablePrefScope, defaultDensity: 'small',
    })
    const {
      visibleColumns, selectedKeys: selectedColumnKeys, columnOptions,
      hasCustomOrder: hasCustomColumnOrder, scopeKey: columnScopeKey,
      setSelectedKeys: setSelectedColumnKeys, setOrderedKeys: setOrderedColumnKeys,
      resetColumnOrder, resetColumns,
    } = useTableColumnPreferences({
      pageKey: 'ScriptActivationCode', columns, scope: tablePrefScope,
      requiredKeys: ['codeMask', 'status', 'actions'], pinnedEndKeys: ['actions'],
    })

    const pagination = computed(() => ({
      current: filters.page,
      pageSize: filters.pageSize,
      total: total.value,
      showSizeChanger: true,
      pageSizeOptions: ['10', '20', '50', '100'],
      showTotal: v => `共 ${v} 条`,
    }))

    // 时间一律用原生 Date + toLocaleString 按上海时区渲染。
    //
    // 不用 dayjs / a-date-picker：本仓没有这两样依赖（见 TikuComponent 里
    // 「本仓没有 dayjs/DatePicker 那套依赖」的注释），引入会改 package.json
    // 并让 CI 的 npm ci 要求 lock 同步。
    const formatTime = value => {
      if (value === null || value === undefined || String(value).trim() === '') return ''
      const date = new Date(value)
      if (!Number.isFinite(date.getTime())) return ''
      return date.toLocaleString('zh-CN', { hour12: false, timeZone: 'Asia/Shanghai' })
    }

    const loadCodes = async () => {
      if (!canManage()) return
      const rawUsedBy = String(filters.usedBy ?? '').trim()
      let parsedUsedBy = 0
      if (rawUsedBy) {
        if (!/^[1-9]\d*$/.test(rawUsedBy) || Number(rawUsedBy) > 2147483647) {
          loadError.value = '使用者 ID 必须是正整数'
          return
        }
        parsedUsedBy = Number(rawUsedBy)
      }
      const version = ++listVersion, guard = captureUpdateGuard()
      const owns = () => alive && version === listVersion && guard() && canManage()
      loading.value = true
      loadError.value = ''
      try {
        const response = await getScriptActivationCodes({
          page: filters.page,
          pageSize: filters.pageSize,
          status: filters.status,
          usedBy: parsedUsedBy,
        })
        if (!owns()) return
        if (response?.status === 200) {
          codes.value = Array.isArray(response.data?.items) ? response.data.items : []
          total.value = Number(response.data?.total) || 0
        } else if (response?.status === 403) {
          loadError.value = '当前账号没有该权限'
        } else {
          loadError.value = response?.data?.message || '读取激活码列表失败'
        }
      } catch {
        if (owns()) loadError.value = '读取激活码列表失败'
      } finally {
        if (owns()) loading.value = false
      }
    }

    const searchCodes = () => {
      filters.page = 1
      return loadCodes()
    }

    const submitCreate = async () => {
      if (!canManage() || writing.value) return
      createError.value = ''
      const checked = normalizeBatchCount(createForm.count)
      if (!checked.ok) {
        createError.value = checked.message
        return
      }
      // 有效期是手填字符串，必须在提交前解析：解析不了就当场报错，
      // 而不是把非法串发给后端再让它 500。
      const expiry = parseExpiryInput(createForm.expiresAt)
      if (!expiry.ok) {
        createError.value = expiry.message
        return
      }
      const version = ++writeVersion, guard = captureUpdateGuard()
      const owns = () => alive && version === writeVersion && guard() && canManage()
      writing.value = true
      try {
        const response = await createScriptActivationCodes({
          count: checked.count,
          remark: createForm.remark,
          expiresAt: expiry.value,
        })
        if (!owns()) return
        if (response?.status === 200) {
          createdCodes.value = response.data?.items || []
          message.success(`已生成 ${createdCodes.value.length} 个激活码`)
          createForm.remark = ''
          await loadCodes()
        } else {
          createError.value = response?.data?.message || '生成失败'
        }
      } catch {
        if (owns()) createError.value = '生成失败'
      } finally {
        if (owns()) writing.value = false
      }
    }

    const openDetail = async record => {
      if (!canManage()) return
      const version = ++detailVersion, guard = captureUpdateGuard()
      const owns = () => alive && version === detailVersion && detailOpen.value && guard() && canManage()
      detailRecordId.value = record?.id ?? null
      detailOpen.value = true
      detailLoading.value = true
      detailError.value = ''
      detail.value = null
      try {
        const response = await getScriptActivationCodeDetail(record.id)
        if (!owns()) return
        if (response?.status === 200) {
          detail.value = response.data
        } else {
          detailError.value = response?.data?.message || '读取详情失败'
        }
      } catch (error) {
        if (owns()) detailError.value = error?.response?.data?.message || '读取详情失败'
      } finally {
        if (owns()) detailLoading.value = false
      }
    }

    const closeDetail = () => {
      detailVersion++
      detailOpen.value = false
      detailRecordId.value = null
      detail.value = null
      detailError.value = ''
    }

    const toggleDisabled = async record => {
      if (!canManage() || writing.value || isStatusToggleDisabled(record?.status)) return
      const version = ++writeVersion, guard = captureUpdateGuard()
      const owns = () => alive && version === writeVersion && guard() && canManage()
      writing.value = true
      togglingId.value = record?.id ?? null
      try {
        const nextStatus = record.status === 'disabled' ? 'unused' : 'disabled'
        const response = await updateScriptActivationCode(record.id, { status: nextStatus })
        if (!owns()) return
        if (response?.status === 200) {
          message.success(nextStatus === 'disabled' ? '已禁用' : '已启用')
          await loadCodes()
        } else {
          message.error(response?.data?.message || '操作失败')
        }
      } catch {
        if (owns()) message.error('操作失败')
      } finally {
        if (owns()) { writing.value = false; togglingId.value = null }
      }
    }

    const handleTableChange = page => {
      const nextSize = Number(page?.pageSize) || filters.pageSize
      filters.page = nextSize !== filters.pageSize ? 1 : (page?.current || 1)
      filters.pageSize = pagePref.setPageSize(nextSize)
      loadCodes()
    }

    onMounted(() => { loadCodes() })
    watch([() => currentUser.value?.id, () => currentUser.value?.role, () => currentUser.value?.status], () => {
      listVersion++; writeVersion++; loading.value = false; writing.value = false; togglingId.value = null
      closeDetail(); codes.value = []; total.value = 0; createdCodes.value = []; loadError.value = ''; createError.value = ''
      if (canManage()) void loadCodes()
    }, { flush: 'sync' })
    onBeforeUnmount(() => { listVersion++; writeVersion++; closeDetail(); alive = false })

    return {
      canManage, batchLimit, loading, writing, togglingId, loadError, createError,
      codes, total, createdCodes, createForm, filters, statusOptions, columns, visibleColumns, tableScrollX,
      tableDensity, setTableDensity, sumTableColumnWidths,
      selectedColumnKeys, columnOptions, hasCustomColumnOrder, columnScopeKey,
      setSelectedColumnKeys, setOrderedColumnKeys, resetColumnOrder, resetColumns,
      pagination, detailOpen, detailRecordId, detailLoading, detailError, detail, summary, timeline,
      loadCodes, searchCodes, submitCreate, openDetail, closeDetail, toggleDisabled,
      handleTableChange, formatTime, statusMeta, masksCode,
      isStatusToggleDisabled, getToggleDisabledReason,
      formatAdminUserIdentity,
    }
  },
}
</script>

<style scoped>
.page-alert { margin-bottom: 16px; }
.filter-bar {
  display: grid;
  grid-template-columns: minmax(0, 160px) minmax(0, 180px) auto;
  justify-content: start;
  align-items: center;
  gap: 12px;
  margin-bottom: 16px;
}
@media (max-width: 560px) {
  .filter-bar { grid-template-columns: minmax(0, 1fr) auto; }
  .filter-status { grid-column: 1 / -1; }
}
.remark-preview { display: block; overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
.created-block { margin-top: 16px; }
.created-codes { margin-top: 8px; font-family: monospace; }
.code-mask, .code-full { font-family: monospace; }
.code-full { font-size: 14px; word-break: break-all; }
.detail-descriptions { margin-bottom: 16px; }
.detail-descriptions :deep(.ant-descriptions-item-label) { width: 92px; white-space: nowrap; }
.section-title { font-size: 14px; font-weight: 600; margin: 16px 0 8px; }
.action-tooltip-wrap { display: inline-block; }
.timeline-title { display: flex; flex-wrap: wrap; align-items: baseline; gap: 4px 8px; }
.hint { color: var(--text-muted); font-size: 12px; }
</style>
