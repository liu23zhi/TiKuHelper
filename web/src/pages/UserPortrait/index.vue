<template>
  <div class="console-page user-portrait-page">
    <ConsolePageHeading :title="effectiveUserId ? '用户画像' : '整体用户画像（全站）'" :description="effectiveUserId ? '当前用户的账户、设备、业务域与行为数据，与全站画像使用相同统计口径。' : '全站用户的账户、设备、业务域与行为画像总览。'">
      <template #actions>
        <a-button @click="reload" :loading="loading" :disabled="!canViewPortrait || invalidUserIdQuery">刷新</a-button>
        <a-button v-if="effectiveUserId && !embedded && hasRouter" @click="backToOverview">返回全站画像</a-button>
      </template>
    </ConsolePageHeading>

    <a-alert v-if="!canViewPortrait" type="warning" show-icon class="page-alert" message="用户画像仅管理员可见。" />

    <a-alert
      v-if="canViewPortrait && invalidUserIdQuery"
      type="warning"
      show-icon
      class="page-alert"
      :message="`目标用户参数「${rawQueryUserId}」无效，请传入正整数 userId。`"
    >
      <template #action>
        <a-button v-if="hasRouter" size="small" type="primary" @click="backToOverview">查看全站整体画像</a-button>
      </template>
    </a-alert>

    <template v-else>
      <RequestFailureAlert
        v-if="canViewPortrait && failure"
        :key="failureContextKey"
        :failure="failure"
        :message="effectiveUserId ? '获取用户画像失败' : '获取整体用户画像失败'"
        retryable
        :busy="loading"
        :context-key="failureContextKey"
        @retry="reload"
      />

      <div v-if="canViewPortrait && loading && !portrait" class="portrait-loading" role="status" aria-live="polite">
        <a-spin />
        <span>{{ effectiveUserId ? '正在读取用户画像' : '正在读取全站画像' }}</span>
      </div>
      <a-empty
        v-else-if="canViewPortrait && !portrait && !failure"
        :description="effectiveUserId ? '暂无用户画像数据' : '暂无全站画像数据'"
        class="portrait-empty"
      />

      <template v-if="canViewPortrait && portrait">
      <PortraitAccountHeader
        v-if="effectiveUserId && portrait.base"
        :base="portrait.base"
        :embedded="embedded"
        @back-overview="backToOverview"
      />
      <section v-if="effectiveUserId" data-extension-latest class="console-panel extension-latest" aria-label="当前绑定设备的浏览器扩展">
        <strong>浏览器扩展</strong>
        <span>当前绑定设备最近一次上报状态 <a-tag>{{ extensionReport.state }}</a-tag></span>
        <span>服务端接收时间（北京时间）
          <time v-if="extensionReport.receivedAt" :datetime="extensionReport.receivedAt">{{ formatShanghaiLogDate(extensionReport.receivedAt) }}</time>
          <template v-else>—</template>
        </span>
      </section>
      <ConsoleSummaryGrid class="portrait-summary">
        <a-card v-for="tile in visibleTiles" :key="tile.key" :bordered="false" class="summary-card">
          <a-statistic :title="tile.title" :value="tile.missing ? PORTRAIT_EMPTY_HINT : tile.value" />
        </a-card>
      </ConsoleSummaryGrid>

      <section v-if="!effectiveUserId" data-extension-overview class="portrait-section" aria-label="浏览器扩展">
        <div class="portrait-section__heading">
          <h2>浏览器扩展</h2>
          <p>当前数量仅统计仍绑定的扩展设备，每个设备 ID 按最近一次上报的状态计入。<template v-if="extensionSummary && portrait.extensionSwitchTotals.unknown == null">未上报设备数无法统计。</template></p>
        </div>
        <template v-if="extensionSummary">
          <ConsoleSummaryGrid class="extension-counts" aria-label="扩展设备数">
            <a-card v-for="item in extensionSummary.counts" :key="item.title" :bordered="false">
              <a-statistic :title="item.title + '设备数'" :value="item.value" />
            </a-card>
          </ConsoleSummaryGrid>
          <div class="extension-period">
            <a-radio-group v-model:value="extensionRange" name="extension-range" role="radiogroup"
              aria-label="扩展开启时段统计范围" button-style="solid">
              <a-radio-button value="recent">近 30 天</a-radio-button>
              <a-radio-button value="all" :disabled="!extensionSummary.all">全部历史</a-radio-button>
            </a-radio-group>
            <span v-if="!extensionSummary.all">暂无全部历史数据。</span>
            <span>已解绑设备仅计入脱敏后的历史时段统计。</span>
          </div>
          <p class="extension-scope-note">浏览器扩展开启时段分布仅统计用户主动从关切到开的操作（默认开启快照只计入上方已开启设备数）。</p>
          <div aria-live="polite" aria-atomic="true">
            <p v-if="extensionPeriod?.series" class="extension-peak">
              <template v-if="extensionPeriod.peaks.length === 24">全天 24 个时段并列</template>
              <template v-else>开启最集中的时段为 <span v-for="(range, index) in extensionPeriod.peaks" :key="range">{{ range }}{{ index + 1 < extensionPeriod.peaks.length ? '、' : '' }}</span></template>，{{ extensionPeriod.peaks.length > 1 ? '各 ' : '' }}{{ displayCell(extensionPeriod.peakCount) }} 台。
            </p>
            <p v-else>{{ extensionRange === 'all' ? '全部历史' : '近 30 天' }}{{ extensionPeriod?.empty ? '暂无开启记录。' : '暂无开启时段分布数据。' }}</p>
          </div>
          <PortraitChart
            v-if="extensionPeriod?.series"
            :title="(extensionRange === 'all' ? '全部历史' : '近 30 个自然日') + '开启时段分布（北京时间）'"
            hint="仅统计实际开启操作。同一设备在同一时段内只计一次，即使跨天重复开启。"
            :options="extensionHours"
            :aria-label="'北京时间从 0 时到 23 时的开启设备数依次为 ' + extensionPeriod.series.values.join('、')"
          />
        </template>
        <p v-else>暂无扩展设备统计数据。</p>
      </section>

      <PortraitDomainPanels :portrait="portrait" :is-single-user="Boolean(effectiveUserId)" />

      <section class="portrait-section" aria-labelledby="portrait-activity-title">
        <div class="portrait-section__heading portrait-section__heading--row">
          <div>
            <h2 id="portrait-activity-title">使用与账单分布</h2>
            <p>基于服务端账单记录聚合；免费额度内未产生账单的调用不计入时段与区域统计。</p>
          </div>
          <a-radio-group
            v-model:value="billingTrendRange"
            name="billing-trend-range"
            role="radiogroup"
            aria-label="账单趋势统计范围"
            button-style="solid"
            size="small"
          >
            <a-radio-button value="daily">近 30 天（按日）</a-radio-button>
            <a-radio-button value="monthly">全部历史（按月）</a-radio-button>
          </a-radio-group>
        </div>
        <div class="portrait-charts">
          <PortraitChart
            v-for="chart in chartList"
            :key="chart.key"
            :title="chart.title"
            :hint="chart.hint"
            :options="chart.options"
            :aria-label="chart.ariaLabel"
          />
        </div>
      </section>

      <section class="portrait-section" aria-labelledby="portrait-breakdown-title">
        <div class="portrait-section__heading">
          <h2 id="portrait-breakdown-title">{{ effectiveUserId ? '用户分布明细' : '全站分布明细' }}</h2>
          <p>区域为账单 IP 的本地归属地聚合；注册地区与注册来源按用户记录统计。</p>
        </div>
        <div class="portrait-tables">
          <section v-for="table in tableViewList" :key="table.key" class="portrait-table-panel">
            <h3>{{ table.title }}</h3>
            <a-empty v-if="table.empty" :description="PORTRAIT_EMPTY_HINT" />
            <div v-else class="portrait-table-scroll">
              <table class="portrait-table">
                <thead>
                  <tr>
                    <th v-for="column in table.columns" :key="column.key" :class="{ 'is-right': column.align === 'right' }" scope="col">
                      {{ column.title }}
                    </th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-for="(row, index) in table.rows" :key="`${table.key}-${index}`">
                    <td v-for="column in table.columns" :key="column.key" :class="{ 'is-right': column.align === 'right' }">
                      {{ column.money && row[column.key] !== null && row[column.key] !== undefined ? formatMoneyValue(row[column.key]) : displayCell(row[column.key]) }}
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
          </section>
        </div>
      </section>

      <section v-if="notes.length" class="portrait-section portrait-notes" aria-labelledby="portrait-notes-title">
        <h2 id="portrait-notes-title">数据口径说明</h2>
        <ul>
          <li v-for="(note, index) in notes" :key="index">{{ note }}</li>
        </ul>
      </section>

      <p class="portrait-generated-at">生成时间：{{ generatedAt }}</p>
      </template>
    </template>
  </div>
</template>

<script>
import { computed, defineComponent, getCurrentInstance, inject, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { routerKey } from 'vue-router'
import { message } from 'ant-design-vue'

import { getPortraitOverview, getUserPortrait } from '@/api/UserPortraitApi'
import ConsoleSummaryGrid from '@/components/ConsoleSummaryGrid.vue'
import ConsolePageHeading from '@/components/ConsolePageHeading.vue'
import RequestFailureAlert from '@/components/RequestFailureAlert.vue'
import PortraitChart from './PortraitChart.vue'
import PortraitAccountHeader from './PortraitAccountHeader.vue'
import PortraitDomainPanels from './PortraitDomainPanels.vue'
import { extensionDeviceSummary, latestExtensionReport } from './extensionSwitch.mjs'
import { formatShanghaiLogDate } from '@/utils/logListHelpers.mjs'
import { ensureRequestFailure } from '@/utils/requestFailureView.mjs'
import { formatMoneyValue } from '@/utils/moneyFormat.mjs'
import { buildRegisterSourceLabel } from '@/utils/userPortalHelpers.mjs'
import { useCurrentUserDisplay, isAdminUser } from '@/utils/currentUser'
import { currentUserIdentity, useCurrentUserRequestScope } from '@/utils/currentUserScope'
import { formatAdminUserIdentity } from '@/utils/adminUserIdentity.mjs'
import { THEME_CONTROLLER_KEY } from '@/utils/themeMode.mjs'
import {
  PORTRAIT_EMPTY_HINT,
  PORTRAIT_OVERALL_ONLY_TILE_KEYS,
  buildPortraitBreakdownTables,
  buildPortraitCharts,
  buildOverallPortraitTiles,
  buildPortraitSeries,
  formatPortraitTimestamp,
} from '@/utils/portraitCharts.mjs'
import {
  PORTRAIT_HOURS_TITLE,
  PORTRAIT_TYPES_TITLE,
  PORTRAIT_WEEKDAYS_TITLE,
  buildPortraitAllOptions,
  buildPortraitHoursOption,
  buildPortraitTypesOption,
  readPortraitPalette,
} from './portraitChartOptions.mjs'

export default defineComponent({
  name: 'UserPortrait',
  components: {
    ConsolePageHeading,
    ConsoleSummaryGrid,
    RequestFailureAlert,
    PortraitChart,
    PortraitAccountHeader,
    PortraitDomainPanels,
  },
  props: { userId: { type: Number, default: 0 }, embedded: Boolean },
  setup(props = {}) {
    const instance = getCurrentInstance()
    const router = inject(routerKey, null)
    const hasRouter = computed(() => Boolean(router && typeof router.push === 'function'))
    const parsePositiveIntId = raw => {
      const first = Array.isArray(raw) ? raw[0] : raw
      const text = String(first ?? '').trim()
      if (!/^[1-9]\d*$/.test(text)) return 0
      const parsed = Number(text)
      return Number.isSafeInteger(parsed) && parsed > 0 && parsed <= 2147483647 ? parsed : 0
    }
    const rawQueryUserId = computed(() => {
      if (props.userId > 0 || props.embedded) return ''
      const raw = instance?.proxy?.$route?.query?.userId
      const first = Array.isArray(raw) ? raw[0] : raw
      return String(first ?? '').trim()
    })
    const effectiveUserId = computed(() => {
      if (props.userId > 0 || props.embedded) return props.userId
      return parsePositiveIntId(rawQueryUserId.value)
    })
    const invalidUserIdQuery = computed(() => (
      !props.embedded && props.userId <= 0 && rawQueryUserId.value !== '' && effectiveUserId.value === 0
    ))
    const { currentUser } = useCurrentUserDisplay()
    const canViewPortrait = computed(() => Boolean(currentUserIdentity(currentUser.value)) && isAdminUser(currentUser.value) &&
      !['0', 'disabled', 'banned'].includes(String(currentUser.value?.status || 'enabled').trim().toLowerCase()))

    const themeController = inject(THEME_CONTROLLER_KEY, null)
    const themeResolved = ref(themeController?.getState().resolved || 'light')
    const unsubscribeTheme = themeController?.subscribe(state => { themeResolved.value = state.resolved })

    const portrait = shallowRef(null)
    const extensionRange = ref('recent')
    const billingTrendRange = ref('daily')
    const loading = ref(false)
    const failure = shallowRef(null)
    const failureContextKey = ref(0)
    let requestVersion = 0

    function clearOwnedData() {
      requestVersion += 1
      extensionRange.value = 'recent'
      billingTrendRange.value = 'daily'
      portrait.value = null
      loading.value = false
      failure.value = null
      failureContextKey.value += 1
    }
    const { captureDataOwner, canLoadForCurrentUser } = useCurrentUserRequestScope(currentUser, {
      clear: clearOwnedData,
      reset: () => {},
      reload: () => { void load() },
    })

    const palette = computed(() => {
      void themeResolved.value
      if (typeof window === 'undefined' || typeof window.getComputedStyle !== 'function') {
        return readPortraitPalette({ element: null })
      }
      const styles = window.getComputedStyle(document.documentElement)
      return readPortraitPalette({
        element: document.documentElement,
        readStyle: (_, prop) => styles.getPropertyValue(prop),
      })
    })

    const notes = computed(() => (Array.isArray(portrait.value?.notes) ? portrait.value.notes : []))
    const tiles = computed(() => buildOverallPortraitTiles(portrait.value || {}, {
      money: value => formatMoneyValue(value),
      count: value => Number(value).toLocaleString('zh-CN'),
    }))
    const visibleTiles = computed(() => {
      const baseList = effectiveUserId.value
        ? tiles.value.filter(tile => !PORTRAIT_OVERALL_ONLY_TILE_KEYS.has(tile.key))
        : tiles.value.slice()
      const totals = portrait.value?.totals
      if (totals && typeof totals === 'object') {
        if (totals.expenseAmount !== null && totals.expenseAmount !== undefined && Number.isFinite(Number(totals.expenseAmount))) {
          baseList.push({ key: 'expenseAmount', title: '支出金额合计', value: formatMoneyValue(totals.expenseAmount), missing: false })
        }
        if (totals.incomeAmount !== null && totals.incomeAmount !== undefined && Number.isFinite(Number(totals.incomeAmount))) {
          baseList.push({ key: 'incomeAmount', title: '收入金额合计', value: formatMoneyValue(totals.incomeAmount), missing: false })
        }
      }
      return baseList
    })
    const extensionReport = computed(() => latestExtensionReport(portrait.value))
    const extensionSummary = computed(() => extensionDeviceSummary(portrait.value?.extensionSwitchTotals))
    const extensionPeriod = computed(() => extensionSummary.value?.[extensionRange.value])
    const extensionHours = computed(() => buildPortraitHoursOption(extensionPeriod.value?.series, palette.value, '开启设备数'))
    const charts = computed(() => buildPortraitCharts(portrait.value || {}))
    const chartOptions = computed(() => buildPortraitAllOptions(charts.value, palette.value))
    const chartList = computed(() => {
      const trendChart = billingTrendRange.value === 'monthly'
        ? {
            key: 'monthly', title: '全部历史账单趋势（按月）', hint: '按北京时间的自然月统计全部历史账单，仅展示有账单的月份。',
            ariaLabel: '全部历史账单记录数量按月趋势', options: chartOptions.value.monthly,
          }
        : {
            key: 'daily', title: '近 30 天账单趋势', hint: '按北京时间的自然日统计，仅展示有账单的日期。',
            ariaLabel: '近三十天账单记录数量趋势', options: chartOptions.value.daily,
          }
      const sharedDistributions = [
        ['regions', '账单来源地区', '按账单 IP 归属地统计记录数，未解析的地址归入未知地区。'],
        ['tickets', '工单处理状态', '全部工单按当前状态统计。'],
      ]
      const overallOnlyDistributions = effectiveUserId.value
        ? []
        : [
            ['registerSources', '账号注册来源', '按未归档账号的注册来源统计用户数。'],
            ['registerRegions', '账号注册地区', '按未归档账号的注册 IP 归属地统计用户数。'],
            ['userStatuses', '账号状态', '按双源有效封禁口径统计未归档账号的当前状态分布。'],
            ['userRoles', '账号角色', '普通用户与管理员均以实际账号记录为准。'],
          ]
      return [
        trendChart,
        {
          key: 'hours', title: PORTRAIT_HOURS_TITLE,
          hint: '只显示有账单记录的小时，不补齐空时段。',
          ariaLabel: '按小时统计的账单记录分布', options: chartOptions.value.hours,
        },
        {
          key: 'types', title: PORTRAIT_TYPES_TITLE,
          hint: '按账单类型展示记录数；金额明细见下方表格。',
          ariaLabel: '账单类型分布环形图', options: chartOptions.value.types,
        },
        {
          key: 'weekdays', title: PORTRAIT_WEEKDAYS_TITLE,
          hint: '只显示出现过账单记录的星期。',
          ariaLabel: '按星期统计的账单记录分布', options: chartOptions.value.weekdays,
        },
        ...[...sharedDistributions, ...overallOnlyDistributions].map(([key, title, hint]) => ({
          key, title, hint, ariaLabel: `${title}分布图`, options: chartOptions.value[key],
        })),
        ...(portrait.value?.insights || []).map(item => ({
          key: item.key,
          title: item.title,
          hint: `当前范围内共 ${item.total} 条记录；历史状态以数据库记录为准。`,
          ariaLabel: item.title,
          options: buildPortraitTypesOption(buildPortraitSeries(item.items), palette.value),
        })),
      ]
    })
    const tableViewList = computed(() => {
      const tables = buildPortraitBreakdownTables(portrait.value || {})
      if (effectiveUserId.value) {
        return tables.filter(table => table.key !== 'registerSources' && table.key !== 'registerRegions')
      }
      return tables
    })
    const generatedAt = computed(() => formatPortraitTimestamp(portrait.value?.generatedAt, '未知'))

    function clearFailure() {
      failure.value = null
      failureContextKey.value += 1
    }

    async function load() {
      if (!canViewPortrait.value || !canLoadForCurrentUser() || invalidUserIdQuery.value) return false
      const version = ++requestVersion
      const owns = captureDataOwner()
      const isCurrent = () => owns() && version === requestVersion && canViewPortrait.value
      loading.value = true
      clearFailure()
      try {
        const target = effectiveUserId.value
        if (!Number.isSafeInteger(target) || target < 0 || target > 2147483647 || (props.embedded && target === 0)) {
          throw new Error('用户参数错误')
        }
        const response = target > 0 ? await getUserPortrait(target) : await getPortraitOverview()
        if (!isCurrent()) return false
        if (target !== effectiveUserId.value || invalidUserIdQuery.value) return false
        const data = response?.data
        const matchesTarget = target > 0
          ? data?.targetUserId === target && (!data.base || data.base.userId === target)
          : !data?.base && (data?.targetUserId ?? 0) === 0
        const scopeMatches = !response?.data?.scope || response.data.scope === (target > 0 ? 'user' : 'overall')
        if (response?.status === 200 && data && matchesTarget && scopeMatches) {
          portrait.value = data
          if (!extensionSummary.value?.all) extensionRange.value = 'recent'
          return true
        }
        failure.value = ensureRequestFailure(response)
        portrait.value = null
        return false
      } catch (error) {
        if (!isCurrent()) return false
        failure.value = ensureRequestFailure(error)
        portrait.value = null
        return false
      } finally {
        if (isCurrent()) loading.value = false
      }
    }

    function reload() {
      return load()
    }

    function backToOverview() {
      if (router && typeof router.push === 'function') {
        Promise.resolve(router.push({ path: '/user-portrait' })).catch(() => {})
      }
    }

    function displayCell(value) {
      if (value === null || value === undefined || value === '') return '—'
      return typeof value === 'number' ? value.toLocaleString('zh-CN') : value
    }
    const displayTime = value => formatPortraitTimestamp(value, '未记录')
    watch(canViewPortrait, allowed => { clearOwnedData(); if (allowed) void load() }, { flush: 'sync' })
    watch([effectiveUserId, invalidUserIdQuery], () => { clearOwnedData(); void load() })

    onMounted(() => {
      if (!canViewPortrait.value) {
        message.warning('用户画像仅管理员可见')
        return
      }
      void load()
    })
    onBeforeUnmount(() => {
      unsubscribeTheme?.()
      clearOwnedData()
    })

    return {
      PORTRAIT_EMPTY_HINT,
      formatAdminUserIdentity,
      hasRouter,
      rawQueryUserId,
      effectiveUserId,
      invalidUserIdQuery,
      canViewPortrait,
      portrait,
      loading,
      failure,
      failureContextKey,
      tiles,
      visibleTiles,
      extensionReport,
      extensionSummary,
      extensionHours,
      extensionPeriod,
      extensionRange,
      billingTrendRange,
      formatShanghaiLogDate,
      chartList,
      tableViewList,
      notes,
      generatedAt,
      reload,
      backToOverview,
      displayCell,
      displayTime,
      buildRegisterSourceLabel,
      formatMoneyValue,
    }
  },
})
</script>

<style scoped>
.page-alert { margin-bottom: var(--g-auto); }
.portrait-loading,
.portrait-empty {
  min-height: 180px;
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 12px;
  color: var(--text-muted);
}
.portrait-summary { margin-bottom: var(--g-auto); }
.extension-latest {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px 20px;
  padding: 16px;
  margin-bottom: var(--g-auto, 16px);
  overflow-wrap: anywhere;
}
.extension-latest time { font-variant-numeric: tabular-nums; }
.portrait-section .extension-counts { grid-template-columns: repeat(auto-fit, minmax(min(100%, 128px), 1fr)); }
.extension-counts :deep(.ant-statistic-content),
.extension-peak { overflow-wrap: anywhere; }
.extension-period {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px 16px;
  margin-top: 16px;
  color: var(--console-muted);
  font-size: 13px;
}
.extension-period :deep(.ant-radio-button-wrapper) { padding-inline: 12px; }
.extension-scope-note {
  margin: 8px 0 0;
  color: var(--text-muted);
  font-size: 12px;
  line-height: 1.6;
}
.extension-peak { margin: 12px 0 16px; line-height: 1.6; }
.extension-peak span { display: inline-block; }
.portrait-section {
  min-width: 0;
  padding: 20px 0;
  border-top: 1px solid var(--border);
}
.portrait-section__heading { margin-bottom: 16px; }
.portrait-section__heading--row {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-start;
  justify-content: space-between;
  gap: 10px 16px;
}
.portrait-section__heading h2,
.portrait-notes h2 {
  margin: 0;
  color: var(--text);
  font-size: 17px;
  font-weight: 600;
}
.portrait-section__heading p {
  margin: 5px 0 0;
  color: var(--text-muted);
  font-size: 13px;
  line-height: 1.6;
}
.portrait-charts,
.portrait-tables {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 320px), 1fr));
  gap: 20px 24px;
}
.portrait-table-panel { min-width: 0; }
.portrait-table-panel h3 {
  margin: 0 0 10px;
  color: var(--text);
  font-size: 14px;
  font-weight: 600;
}
.portrait-table-scroll { max-height: 300px; overflow: auto; }
.portrait-table {
  width: 100%;
  border-collapse: collapse;
  font-size: 13px;
}
.portrait-table th,
.portrait-table td {
  padding: 8px 10px;
  border-bottom: 1px solid var(--border);
  text-align: left;
  overflow-wrap: anywhere;
}
.portrait-table th { color: var(--text-muted); font-weight: 500; }
.portrait-table .is-right { text-align: right; white-space: nowrap; }
.portrait-notes ul {
  margin: 8px 0 0;
  padding-left: 20px;
  color: var(--text-muted);
  font-size: 13px;
  line-height: 1.7;
}
.portrait-generated-at {
  margin: 0;
  padding-top: 12px;
  color: var(--text-muted);
  font-size: 12px;
}
@media (max-width: 480px) {
  .portrait-section { padding: 16px 0; }
  .portrait-table th,
  .portrait-table td { padding: 7px 6px; }
}
</style>
