<template>
  <a-drawer
    v-if="isAdmin && inspector.open"
    :open="inspector.open"
    :title="drawerTitle"
    :width="drawerWidth"
    :content-wrapper-style="{ maxWidth: '100vw' }"
    :z-index="1050"
    placement="right"
    destroy-on-close
    root-class-name="entity-inspector-drawer"
    class="entity-inspector-drawer"
    @close="closeEntityInspector"
  >
    <template #extra>
      <a-button size="small" :loading="loading" @click="reload">刷新</a-button>
    </template>

    <a-spin :spinning="loading">
      <a-alert v-if="error" type="error" show-icon :message="error" style="margin-bottom: 14px" />

      <!-- 1. User Quick View -->
      <div v-if="inspector.kind === 'user' && userSummary" class="inspector-stack">
        <section class="inspector-hero">
          <div class="inspector-hero__title">
            <strong>{{ userSummary.username || `用户 #${userSummary.id}` }}</strong>
            <code class="inspector-id-pill">#{{ userSummary.id }}</code>
            <a-tag :color="userSummary.role === 'admin' ? 'purple' : 'blue'">
              {{ userSummary.role === 'admin' ? '管理员' : '普通用户' }}
            </a-tag>
            <a-tag :color="userStatusColor(userSummary)">{{ userStatusText(userSummary) }}</a-tag>
            <a-tag v-if="userSummary.banned && userSummary.status !== 'banned'" color="red">已封禁</a-tag>
            <a-tag v-if="userSummary.archived" color="orange">已归档</a-tag>
          </div>
          <p v-if="userSummary.banned" class="inspector-ban-note">
            <template v-if="userSummary.banSource === 'legacy_status'">
              封禁来源：历史账号状态（users.status = banned，无封禁记录明细）
            </template>
            <template v-else>
              封禁原因：{{ userSummary.banReason || '未填写' }} · 到期：{{ userSummary.banExpiresAt ? formatTime(userSummary.banExpiresAt) : '永久' }}
            </template>
          </p>
          <p v-if="userSummary.archived" class="inspector-ban-note">
            归档原因：{{ archivedReasonText(userSummary.archivedReason) }} · 归档时间：{{ formatTime(userSummary.archivedAt) }}
          </p>
        </section>

        <section class="inspector-kpi-grid">
          <div class="inspector-kpi-card">
            <span class="inspector-kpi-card__label">总可用余额</span>
            <strong class="inspector-kpi-card__value">¥ {{ formatMoney(userSummary.totalBalance) }}</strong>
            <span class="inspector-kpi-card__sub">本金 ¥{{ formatMoney(userSummary.balance) }} · 赠金 ¥{{ formatMoney(userSummary.giftBalance) }}</span>
          </div>
          <div class="inspector-kpi-card">
            <span class="inspector-kpi-card__label">等级与设备</span>
            <strong class="inspector-kpi-card__value">{{ userSummary.levelName || '无等级' }}</strong>
            <span class="inspector-kpi-card__sub">在线设备 {{ userSummary.activeDeviceCount }} / {{ deviceLimitText(userSummary.deviceLimit) }}（历史 {{ userSummary.totalDeviceCount }}）</span>
          </div>
          <div class="inspector-kpi-card">
            <span class="inspector-kpi-card__label">业务概览</span>
            <strong class="inspector-kpi-card__value">{{ userSummary.billingCount }} 笔账单</strong>
            <span class="inspector-kpi-card__sub">进行中工单 {{ userSummary.openTicketCount }} · 冻结金 {{ userSummary.scriptEscrowBalance ? `¥${userSummary.scriptEscrowBalance}` : '¥0' }}</span>
          </div>
        </section>

        <section class="inspector-links">
          <div class="inspector-section-label">快捷关联查询</div>
          <div class="inspector-link-grid">
            <a-button size="small" @click="navigate('/billing-admin', { userId: userSummary.id })">账单明细</a-button>
            <a-button size="small" @click="navigate('/loglist', { userId: userSummary.id })">操作日志</a-button>
            <a-button size="small" @click="navigate('/recharge-orders', { userId: userSummary.id })">充值记录</a-button>
            <a-button size="small" @click="navigate('/device-admin', { userId: userSummary.id })">设备管理</a-button>
            <a-button size="small" @click="navigate('/user-portrait', { userId: userSummary.id })">用户画像</a-button>
            <a-button size="small" @click="navigate('/referral-rebates', { userId: userSummary.id })">赠送与返佣</a-button>
            <a-button size="small" @click="navigate('/user-bans', { userId: userSummary.id })">账号封禁</a-button>
            <a-button v-if="userSummary.archived" size="small" type="primary" ghost @click="navigate('/archived-users', { keyword: userSummary.username || String(userSummary.id) })">查看归档账号</a-button>
            <a-button v-else size="small" type="primary" ghost @click="navigate('/userlist', { keyword: userSummary.username || String(userSummary.id) })">去用户管理定位</a-button>
          </div>
        </section>

        <a-descriptions :column="2" size="small" bordered title="账号资料">
          <a-descriptions-item label="昵称">{{ userSummary.nickname || '—' }}</a-descriptions-item>
          <a-descriptions-item label="注册来源">{{ buildRegisterSourceLabel(userSummary.registerSource) || '—' }}</a-descriptions-item>
          <a-descriptions-item label="手机号">{{ userSummary.phone || '未绑定' }}</a-descriptions-item>
          <a-descriptions-item label="手机绑定时间">{{ formatTime(userSummary.phoneBoundAt) }}</a-descriptions-item>
          <a-descriptions-item label="微信标识">{{ userSummary.wechatId || '未绑定' }}</a-descriptions-item>
          <a-descriptions-item label="微信绑定时间">{{ formatTime(userSummary.wechatBoundAt) }}</a-descriptions-item>
          <a-descriptions-item label="注册时间">{{ formatTime(userSummary.createdAt) }}</a-descriptions-item>
          <a-descriptions-item label="最近登录">{{ formatTime(userSummary.lastLoginAt) }}</a-descriptions-item>
          <a-descriptions-item label="注册 IP"><code>{{ userSummary.registerIp || '—' }}</code></a-descriptions-item>
          <a-descriptions-item label="最近登录 IP"><code>{{ userSummary.lastLoginIp || '—' }}</code></a-descriptions-item>
          <a-descriptions-item label="邀请人" :span="2">
            <UserEntityLink v-if="userSummary.invitedByUserId" :user-id="userSummary.invitedByUserId" :username="userSummary.invitedByUsername" />
            <span v-else>无</span>
          </a-descriptions-item>
        </a-descriptions>
      </div>

      <!-- 2. Request Trace View -->
      <div v-else-if="inspector.kind === 'request'" class="inspector-stack">
        <section class="inspector-hero">
          <div class="inspector-hero__title">
            <CopyableIdentifier :value="inspector.id" label="请求 ID" :max-length="48" />
          </div>
          <div class="inspector-link-grid" style="margin-top: 10px">
            <a-button size="small" @click="navigate('/loglist', { requestId: inspector.id })">在操作日志中筛选</a-button>
            <a-button size="small" @click="navigate('/billing-admin', { requestId: inspector.id })">在账单明细中筛选</a-button>
          </div>
        </section>

        <section>
          <h3 class="inspector-sub-title">关联扣费账单（{{ traceBills.length }} 笔）</h3>
          <a-empty v-if="!loading && !traceBills.length" description="未找到该请求 ID 关联的账单" />
          <div v-else class="inspector-card-list">
            <article v-for="bill in traceBills" :key="bill.id" class="inspector-item-card">
              <div class="inspector-item-card__head">
                <a-space wrap size="small">
                  <a-tag :color="bill.direction === 'income' ? 'green' : 'blue'">{{ buildBillingRecordTypeText(bill) }}</a-tag>
                  <code>#{{ bill.id }}</code>
                  <UserEntityLink :user-id="bill.userId || bill.adminUserId" :username="bill.username" />
                </a-space>
                <strong class="inspector-money">{{ buildBillingRecordAmountText(bill) }}</strong>
              </div>
              <div class="inspector-item-card__body">{{ buildBillingRecordListSubjectText(bill) }}</div>
              <div class="inspector-item-card__meta">
                <span>渠道：{{ buildBillingRecordSourceText(bill) }}</span>
                <span>模式：{{ buildBillingRecordModeText(bill) }}</span>
                <span>时间：{{ formatTime(bill.createdAt) }}</span>
                <a-button type="link" size="small" @click="openBillingInspector(bill.id)">查看账单详情</a-button>
              </div>
            </article>
          </div>
        </section>

        <section>
          <h3 class="inspector-sub-title">关联操作日志（{{ traceLogs.length }} 条）</h3>
          <a-empty v-if="!loading && !traceLogs.length" description="未找到该请求 ID 关联的操作日志" />
          <div v-else class="inspector-card-list">
            <article v-for="log in traceLogs" :key="log.id" class="inspector-item-card">
              <div class="inspector-item-card__head">
                <a-space wrap size="small">
                  <a-tag color="blue">{{ buildLogModuleLabel(log.module) }}</a-tag>
                  <code>#{{ log.id }}</code>
                  <UserEntityLink :user-id="log.userId" :username="log.username" />
                </a-space>
                <span class="inspector-time">{{ formatTime(log.createTime) }}</span>
              </div>
              <div class="inspector-item-card__body">{{ log.project || log.description || '—' }}</div>
              <div class="inspector-item-card__meta">
                <span v-if="log.qid > 0">题目：<a-button type="link" size="small" @click="openQuestionInspector(log.qid)">#{{ log.qid }}</a-button></span>
                <span v-if="log.clientIp">IP：<code>{{ log.clientIp }}</code></span>
              </div>
            </article>
          </div>
        </section>
      </div>

      <!-- 3. Question Quick View -->
      <div v-else-if="inspector.kind === 'question' && questionDetail" class="inspector-stack">
        <section class="inspector-hero">
          <div class="inspector-hero__title">
            <code>题目 #{{ questionDetail.id }}</code>
            <a-tag color="blue">{{ questionTypeLabel(questionDetail.type) }}</a-tag>
            <a-tag v-if="questionDetail.archived" color="orange">已归档</a-tag>
            <a-tag v-if="questionDetail.sourceName">{{ questionDetail.sourceName }}</a-tag>
          </div>
          <div class="inspector-link-grid" style="margin-top: 10px">
            <a-button size="small" type="primary" ghost @click="navigate('/component', { qid: questionDetail.id })">前往题库总览</a-button>
            <a-button size="small" @click="navigate('/loglist', { qid: questionDetail.id })">查看此题日志</a-button>
          </div>
        </section>
        <a-descriptions :column="1" size="small" bordered>
          <a-descriptions-item label="课程">{{ questionDetail.courseName || '—' }}</a-descriptions-item>
          <a-descriptions-item label="题干"><div class="inspector-pre-wrap">{{ questionDetail.question || '—' }}</div></a-descriptions-item>
          <a-descriptions-item label="选项">
            <ul v-if="parsedQuestionOptions.length" class="inspector-list">
              <li v-for="(opt, idx) in parsedQuestionOptions" :key="idx">{{ opt }}</li>
            </ul>
            <span v-else>{{ questionDetail.options || '—' }}</span>
          </a-descriptions-item>
          <a-descriptions-item label="答案"><div class="inspector-pre-wrap inspector-answer">{{ parsedQuestionAnswer }}</div></a-descriptions-item>
          <a-descriptions-item v-if="questionDetail.extra" label="拓展参数"><div class="inspector-pre-wrap">{{ questionDetail.extra }}</div></a-descriptions-item>
        </a-descriptions>
      </div>

      <!-- 4. Billing Quick View -->
      <div v-else-if="inspector.kind === 'billing' && billingDetailModel" class="inspector-stack">
        <section class="inspector-hero">
          <div class="inspector-hero__title">
            <a-tag :color="billingDetailModel.direction === 'income' ? 'green' : 'blue'">{{ billingDetailModel.directionLabel }}</a-tag>
            <strong>{{ billingDetailModel.typeLabel }}</strong>
            <code>#{{ billingRecord.id }}</code>
            <UserEntityLink :user-id="billingRecord.userId || billingRecord.adminUserId" :username="billingRecord.username" />
          </div>
          <div class="inspector-pre-wrap" style="margin-top: 8px; font-weight: 600">{{ billingDetailModel.subject }}</div>
          <div v-if="billingRecord.referenceNo" style="margin-top: 8px">
            <a-button size="small" @click="openRequestTraceInspector(billingRecord.referenceNo)">查看同请求链路（日志与拆单）</a-button>
          </div>
        </section>

        <section>
          <h3 class="inspector-sub-title">费用明细（{{ billingDetailModel.items.length }} 项）</h3>
          <div class="inspector-card-list">
            <article v-for="item in billingDetailModel.items" :key="item.key" class="inspector-item-card">
              <div class="inspector-item-card__head">
                <strong>{{ item.title }}</strong>
                <strong class="inspector-money">{{ item.amount }}</strong>
              </div>
              <dl v-if="item.metadata.length" class="inspector-kv-grid">
                <div v-for="entry in item.metadata" :key="entry.label">
                  <dt>{{ entry.label }}</dt><dd>{{ entry.value }}</dd>
                </div>
              </dl>
            </article>
          </div>
          <div class="inspector-total-row">
            <strong>合计</strong>
            <strong class="inspector-money">{{ billingDetailModel.amount }}</strong>
          </div>
        </section>

        <a-descriptions v-if="billingDetailModel.metadata.length" :column="1" size="small" bordered title="账单元数据">
          <a-descriptions-item v-for="entry in billingDetailModel.metadata" :key="entry.label" :label="entry.label">
            <span class="inspector-pre-wrap">{{ entry.value }}</span>
          </a-descriptions-item>
        </a-descriptions>
      </div>

      <!-- 5. Device Quick View -->
      <div v-else-if="inspector.kind === 'device'" class="inspector-stack">
        <section class="inspector-hero">
          <div class="inspector-hero__title">
            <CopyableIdentifier :value="inspector.id" label="设备 ID" :max-length="44" />
          </div>
          <div class="inspector-link-grid" style="margin-top: 10px">
            <a-button size="small" @click="navigate('/device-admin', { keyword: inspector.id })">前往设备管理</a-button>
            <a-button size="small" @click="navigate('/extension-logs', { device: inspector.id })">查看客户端诊断日志</a-button>
          </div>
        </section>
        <a-empty v-if="!loading && !deviceRows.length" description="暂无该设备的绑定记录" />
        <div v-else class="inspector-card-list">
          <article v-for="row in deviceRows" :key="row.id" class="inspector-item-card">
            <div class="inspector-item-card__head">
              <UserEntityLink :user-id="row.userId" :username="row.username" />
              <a-tag :color="deviceStatusColor(row)">{{ deviceStatusText(row) }}</a-tag>
            </div>
            <div class="inspector-item-card__meta">
              <span>设备名：{{ row.deviceLabel || '—' }}</span>
              <span>最近 IP：<code>{{ row.lastIp || '—' }}</code></span>
              <span>最近活跃：{{ formatTime(row.lastSeenAt) }}</span>
            </div>
          </article>
        </div>
      </div>

      <!-- 6. Order Quick View -->
      <div v-else-if="inspector.kind === 'order'" class="inspector-stack">
        <section class="inspector-hero">
          <div class="inspector-hero__title">
            <CopyableIdentifier :value="inspector.id" label="订单号" :max-length="44" />
          </div>
          <div class="inspector-link-grid" style="margin-top: 10px">
            <a-button size="small" @click="navigate('/recharge-orders', { keyword: inspector.id })">前往充值记录</a-button>
            <a-button size="small" @click="navigate('/billing-admin', { keyword: inspector.id })">查看关联账单</a-button>
          </div>
        </section>
        <a-empty v-if="!loading && !orderRow" description="未找到该充值订单" />
        <a-descriptions v-else-if="orderRow" :column="1" size="small" bordered>
          <a-descriptions-item label="用户">
            <UserEntityLink :user-id="orderRow.userId" :username="orderRow.username" />
          </a-descriptions-item>
          <a-descriptions-item label="实付金额">¥ {{ formatMoney(orderRow.amount) }}</a-descriptions-item>
          <a-descriptions-item label="支付方式">{{ orderRow.paymentMethodNameSnapshot || orderRow.paymentMethodName || orderRow.paymentProvider || '—' }}</a-descriptions-item>
          <a-descriptions-item label="订单状态">
            <a-space size="small" wrap>
              <a-tag :color="orderStatusColor(orderRow.status)">{{ orderStatusText(orderRow.status) }}</a-tag>
              <a-tag v-if="orderRow.settlementNeedsReview" color="orange">历史入账待核对</a-tag>
            </a-space>
          </a-descriptions-item>
          <a-descriptions-item label="第三方单号"><code>{{ orderRow.thirdPartyOrderNo || orderRow.tradeNo || '—' }}</code></a-descriptions-item>
          <a-descriptions-item label="创建时间">{{ formatTime(orderRow.createdAt) }}</a-descriptions-item>
          <a-descriptions-item label="支付时间">{{ formatTime(orderRow.paidAt) }}</a-descriptions-item>
        </a-descriptions>
      </div>
    </a-spin>
  </a-drawer>
</template>

<script>
import { computed, defineComponent, inject, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { routerKey } from 'vue-router'
import { Alert, Button, Descriptions, Drawer, Empty, Space, Spin, Tag } from 'ant-design-vue'
import { useCurrentUserDisplay, isAdminUser } from '@/utils/currentUser'
import { currentUserIdentity } from '@/utils/currentUserScope'
import { formatMoneyValue } from '@/utils/moneyFormat.mjs'
import { buildLogModuleLabel } from '@/utils/logListHelpers.mjs'
import {
  buildBillingDetailViewModel,
  buildBillingRecordAmountText,
  buildBillingRecordListSubjectText,
  buildBillingRecordModeText,
  buildBillingRecordSourceText,
  buildBillingRecordTypeText,
  buildRegisterSourceLabel,
} from '@/utils/userPortalHelpers.mjs'
import { getAdminUserSummary, getBillingRecordById, getQuestionById } from '@/api/AdminEntityLookupApi'
import { getBillingRecords, getLogList, getRechargeOrders } from '@/api/TikuComponentApi'
import { getAdminDevices } from '@/api/DeviceAdminApi'
import {
  closeEntityInspector,
  openBillingInspector,
  openQuestionInspector,
  openRequestTraceInspector,
  resetEntityInspector,
  useAdminEntityInspector,
} from '@/composables/useAdminEntityInspector.mjs'
import CopyableIdentifier from '@/components/CopyableIdentifier.vue'
import UserEntityLink from '@/components/UserEntityLink.vue'

const QUESTION_TYPES = { '-4': '大作业', 0: '单选题', 1: '多选题', 2: '填空题', 3: '判断题', 4: '简答题', 15: '阅读理解' }
const ORDER_STATUS_LABELS = { paid: '已支付', pending: '待支付', awaiting_callback: '已核对，待回调', refunded: '已退款', closed: '已关闭' }
const ORDER_STATUS_COLORS = { paid: 'green', pending: 'gold', awaiting_callback: 'blue', refunded: 'blue', closed: 'default' }

export default defineComponent({
  name: 'AdminEntityInspectorHost',
  components: {
    AAlert: Alert, AButton: Button, ADescriptions: Descriptions, ADescriptionsItem: Descriptions.Item,
    ADrawer: Drawer, AEmpty: Empty, ASpace: Space, ASpin: Spin, ATag: Tag,
    CopyableIdentifier, UserEntityLink,
  },
  setup() {
    const router = inject(routerKey, null)
    const { currentUser } = useCurrentUserDisplay()
    const isAdmin = computed(() => isAdminUser(currentUser.value))
    const { inspector } = useAdminEntityInspector()

    const loading = ref(false)
    const error = ref('')
    const userSummary = shallowRef(null)
    const traceBills = shallowRef([])
    const traceLogs = shallowRef([])
    const questionDetail = shallowRef(null)
    const billingRecord = shallowRef(null)
    const deviceRows = shallowRef([])
    const orderRow = shallowRef(null)
    let activeController = null
    let loadTicket = 0

    const clearPayloads = () => {
      userSummary.value = null
      traceBills.value = []
      traceLogs.value = []
      questionDetail.value = null
      billingRecord.value = null
      deviceRows.value = []
      orderRow.value = null
      error.value = ''
    }

    const abortInflight = () => {
      activeController?.abort()
      activeController = null
    }

    watch(() => [currentUserIdentity(currentUser.value), isAdmin.value], () => {
      abortInflight()
      loadTicket += 1
      clearPayloads()
      resetEntityInspector()
    }, { flush: 'sync' })

    onBeforeUnmount(() => {
      abortInflight()
      loadTicket += 1
      resetEntityInspector()
    })

    const load = async () => {
      if (!inspector.open || !isAdmin.value || !inspector.kind || !inspector.id) return
      abortInflight()
      clearPayloads()
      const ticket = ++loadTicket
      const controller = new AbortController()
      activeController = controller
      loading.value = true
      try {
        if (inspector.kind === 'user') {
          const res = await getAdminUserSummary(inspector.id, controller.signal)
          if (ticket !== loadTicket) return
          if (res?.status !== 200 || !res.data) throw new Error(res?.data?.message || '读取用户详情失败')
          userSummary.value = res.data
        } else if (inspector.kind === 'request') {
          const [billRes, logRes] = await Promise.all([
            getBillingRecords({ requestId: inspector.id, page: 1, pageSize: 50 }, { includeSummary: false, signal: controller.signal }),
            getLogList({ requestId: inspector.id, page: 1, pageSize: 20 }),
          ])
          if (ticket !== loadTicket) return
          traceBills.value = billRes?.status === 200 && Array.isArray(billRes.data?.data) ? billRes.data.data : []
          traceLogs.value = logRes?.status === 200 && Array.isArray(logRes.data?.data) ? logRes.data.data : []
        } else if (inspector.kind === 'question') {
          const res = await getQuestionById(inspector.id, controller.signal)
          if (ticket !== loadTicket) return
          if (res?.status !== 200 || !res.data) throw new Error(res?.data?.message || '读取题目详情失败')
          questionDetail.value = res.data
        } else if (inspector.kind === 'billing') {
          const res = await getBillingRecordById(inspector.id, controller.signal)
          if (ticket !== loadTicket) return
          if (res?.status !== 200 || !res.data) throw new Error(res?.data?.message || '读取账单详情失败')
          billingRecord.value = res.data
        } else if (inspector.kind === 'device') {
          const res = await getAdminDevices({ keyword: inspector.id, page: 1, pageSize: 20 })
          if (ticket !== loadTicket) return
          deviceRows.value = res?.status === 200 && Array.isArray(res.data?.data) ? res.data.data : []
        } else if (inspector.kind === 'order') {
          const res = await getRechargeOrders({ keyword: inspector.id, page: 1, pageSize: 5 })
          if (ticket !== loadTicket) return
          const rows = res?.status === 200 && Array.isArray(res.data?.data) ? res.data.data : []
          orderRow.value = rows.find(item => item.orderNo === inspector.id) || rows[0] || null
        }
      } catch (err) {
        if (ticket === loadTicket && err?.name !== 'CanceledError') {
          error.value = err?.response?.data?.message || err?.message || '读取关联信息失败，请稍后重试。'
        }
      } finally {
        if (ticket === loadTicket) loading.value = false
      }
    }

    watch(() => [inspector.open, inspector.kind, inspector.id, inspector.revision], ([open]) => {
      if (open) void load()
      else abortInflight()
    })

    const drawerTitle = computed(() => {
      const titles = {
        user: '用户速览',
        request: '请求链路追踪',
        question: '题目速览',
        billing: '账单详情',
        device: '设备速览',
        order: '充值订单速览',
      }
      return titles[inspector.kind] || '关联详情'
    })
    const drawerWidth = computed(() => (inspector.kind === 'request' ? 700 : 620))

    const billingDetailModel = computed(() => (
      billingRecord.value
        ? buildBillingDetailViewModel(billingRecord.value, { viewerScope: 'admin', canEditStatement: false })
        : null
    ))

    const parsedQuestionOptions = computed(() => {
      const raw = questionDetail.value?.options
      if (!raw) return []
      try {
        const parsed = JSON.parse(raw)
        return Array.isArray(parsed) ? parsed.map(String) : []
      } catch {
        return []
      }
    })

    const parsedQuestionAnswer = computed(() => {
      const raw = questionDetail.value?.answer
      if (!raw) return '—'
      try {
        const parsed = JSON.parse(raw)
        if (Array.isArray(parsed)) return parsed.join('；')
        return String(parsed)
      } catch {
        return String(raw)
      }
    })

    const formatTime = value => {
      if (!value) return '—'
      const d = new Date(value)
      return Number.isNaN(d.getTime()) ? String(value) : d.toLocaleString('zh-CN', { timeZone: 'Asia/Shanghai', hour12: false })
    }
    const formatMoney = value => formatMoneyValue(Number(value || 0))
    const userStatusText = u => ({ enabled: '启用', disabled: '禁用', banned: '已封禁', closure_pending: '注销冷静期' })[u?.status] || u?.status || '—'
    const userStatusColor = u => ({ enabled: 'green', disabled: 'default', banned: 'red', closure_pending: 'orange' })[u?.status] || 'default'
    const deviceLimitText = limit => {
      const n = Number(limit)
      if (Number.isFinite(n) && n < 0) return '已禁用设备绑定'
      if (Number.isFinite(n) && n > 0) return String(n)
      return '不限'
    }
    const deviceStatusText = row => {
      if (row?.banned) return '已拉黑'
      if (row?.accountBlocked) return '已拉黑（仅此账号）'
      if (row?.status === 'active') return '使用中'
      return '已移除'
    }
    const deviceStatusColor = row => {
      if (row?.banned || row?.accountBlocked) return 'red'
      if (row?.status === 'active') return 'green'
      return 'default'
    }
    const orderStatusText = status => ORDER_STATUS_LABELS[String(status || '').trim().toLowerCase()] || status || '—'
    const orderStatusColor = status => ORDER_STATUS_COLORS[String(status || '').trim().toLowerCase()] || 'default'
    const archivedReasonText = reason => ({ admin_delete: '管理员删除', user_closure: '用户注销' })[reason] || reason || '—'
    const questionTypeLabel = type => QUESTION_TYPES[String(type ?? '')] || QUESTION_TYPES[Number(type)] || `类型 ${type}`

    const navigate = (path, query) => {
      closeEntityInspector()
      if (router) Promise.resolve(router.push({ path, query })).catch(() => {})
    }

    return {
      isAdmin, inspector, loading, error, reload: load,
      drawerTitle, drawerWidth,
      userSummary, traceBills, traceLogs, questionDetail, billingRecord, billingDetailModel, deviceRows, orderRow,
      parsedQuestionOptions, parsedQuestionAnswer,
      formatTime, formatMoney, userStatusText, userStatusColor, deviceLimitText, deviceStatusText, deviceStatusColor, orderStatusText, orderStatusColor, archivedReasonText, questionTypeLabel,
      buildRegisterSourceLabel, buildLogModuleLabel,
      buildBillingRecordTypeText, buildBillingRecordAmountText, buildBillingRecordListSubjectText,
      buildBillingRecordSourceText, buildBillingRecordModeText,
      closeEntityInspector, openBillingInspector, openQuestionInspector, openRequestTraceInspector,
      navigate,
    }
  },
})
</script>

<style scoped>
.inspector-stack { display: flex; flex-direction: column; gap: 16px; }
.inspector-hero { padding: 14px 16px; border: 1px solid var(--console-border, #e5e7eb); border-radius: 10px; background: var(--console-subtle, rgba(0, 0, 0, 0.02)); }
.inspector-hero__title { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; font-size: 15px; }
.inspector-id-pill { padding: 1px 6px; border-radius: 4px; font-size: 12px; background: var(--console-surface, #fff); border: 1px solid var(--console-border, #e5e7eb); }
.inspector-ban-note { margin: 8px 0 0; font-size: 12px; color: var(--console-danger, #c13e41); }
.inspector-kpi-grid { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: 10px; }
.inspector-kpi-card { display: flex; flex-direction: column; gap: 4px; padding: 12px; border: 1px solid var(--console-border, #e5e7eb); border-radius: 8px; }
.inspector-kpi-card__label { font-size: 12px; color: var(--console-muted, #64748b); }
.inspector-kpi-card__value { font-size: 16px; font-variant-numeric: tabular-nums; }
.inspector-kpi-card__sub { font-size: 11px; color: var(--console-muted, #64748b); line-height: 1.4; }
.inspector-section-label { margin-bottom: 8px; font-size: 12px; font-weight: 600; color: var(--console-muted, #64748b); }
.inspector-link-grid { display: flex; flex-wrap: wrap; gap: 6px; }
.inspector-sub-title { margin: 0 0 8px; font-size: 14px; font-weight: 600; }
.inspector-card-list { display: flex; flex-direction: column; gap: 10px; }
.inspector-item-card { padding: 12px; border: 1px solid var(--console-border, #e5e7eb); border-radius: 8px; display: grid; gap: 6px; }
.inspector-item-card__head { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 8px; }
.inspector-item-card__body { font-size: 13px; overflow-wrap: anywhere; }
.inspector-item-card__meta { display: flex; flex-wrap: wrap; align-items: center; gap: 6px 14px; font-size: 12px; color: var(--console-muted, #64748b); }
.inspector-money { font-variant-numeric: tabular-nums; font-size: 14px; }
.inspector-time { font-size: 12px; color: var(--console-muted, #64748b); font-variant-numeric: tabular-nums; }
.inspector-pre-wrap { white-space: pre-wrap; overflow-wrap: anywhere; }
.inspector-answer { font-weight: 600; color: var(--console-success, #15803d); }
.inspector-list { margin: 0; padding-left: 18px; }
.inspector-kv-grid { display: flex; flex-wrap: wrap; gap: 6px 16px; margin: 4px 0 0; font-size: 12px; }
.inspector-kv-grid > div { display: flex; gap: 4px; }
.inspector-kv-grid dt { color: var(--console-muted, #64748b); }
.inspector-kv-grid dt::after { content: '：'; }
.inspector-kv-grid dd { margin: 0; overflow-wrap: anywhere; }
.inspector-total-row { display: flex; justify-content: space-between; align-items: center; padding: 10px 12px; margin-top: 8px; border-top: 1px solid var(--console-border, #e5e7eb); font-size: 15px; }
@media (max-width: 600px) { .inspector-kpi-grid { grid-template-columns: 1fr; } }
</style>
