<template>
  <div class="console-page review-rebate-page">
    <ConsolePageHeading title="评价返现" description="请通过下方正式商店链接发表真实评价。审核通过后按活动规则发放赠金。扩展测试模式不影响申请、审核或赠金发放。">
      <template #actions>
        <a-button :loading="loading" :disabled="loading || submitting" @click="loadAll">刷新</a-button>
      </template>
    </ConsolePageHeading>

    <section v-if="programFailure" class="page-alert">
      <RequestFailureAlert
        :key="programFailureContextKey"
        :failure="programFailure"
        :message="loaded ? '活动信息刷新失败，页面显示的仍是上次读取的结果。' : '活动信息尚未加载成功，请重试读取。'"
        :retryable="true"
        :busy="loading"
        :context-key="programFailureContextKey"
        :is-current="isCurrentProgramFailure"
        @retry="loadAll"
      />
    </section>

    <!--
      总开关关闭：**仍然渲染提交入口**，只是把它整体禁用并说明原因。

      ⚠️ 2026-11-15 用户实测报出的缺陷（「没有申请按钮」）：原实现在这里
      `v-if="loaded && !enabled"` 只渲染一句提示、再用 `<template v-if="loaded && enabled">`
      把规则表与提交表单**整块隐藏**。后果是「未开放」与「功能不存在」在界面上完全同形 ——
      用户看到的是"这个站点没有评价返现"，而真相是"有，只是没开"，两者的下一步
      动作完全相反（等开放 vs 去找客服要功能）。所以关闭态必须让入口可见。

      判据见 reviewRebateClosedEntry.test.mjs：关闭态下提交入口存在但 disabled、
      且给出明确原因文案。
    -->
    <a-alert
      v-if="loaded && !enabled"
      type="info"
      show-icon
      class="page-alert"
      :message="closedTitle"
      data-closed-reason
    >
      <template #description>
        <p class="hint" data-closed-reason-text>{{ closedReason }}</p>
      </template>
    </a-alert>

    <ConsolePanel v-if="loaded && enabled" title="活动说明与商店选择"
      :description="storeCards.length > 1 ? '每个账号在 Edge 和 Chrome 各可领取 1 次。两家商店分别提交、独立审核，互不占用领取次数。' : '每个账号在本商店最多领取 1 次。'">
      <div class="store-grid" role="group" aria-label="选择提交截图的商店" data-store-entry>
        <section v-for="store in storeCards" :key="store.source" :data-store="store.source"
          class="store-card" :class="{ 'is-selected': store.selected }">
          <label class="store-choice">
            <span class="store-heading">
              <input type="radio" :name="fieldId('store')" :value="store.source" :checked="store.selected"
                :aria-label="storeLabel(store.source)" :aria-describedby="fieldId(store.source + '-progress')"
                :disabled="submitting || (loading && !store.selected)" @change="selectSource(store.source)" />
              <strong>{{ storeLabel(store.source) }}</strong>
              <span v-if="store.selected" class="selected-label">已选</span>
            </span>
            <span v-if="store.name" class="activity-name">{{ store.name }}</span>
            <span :id="fieldId(store.source + '-progress')" class="store-progress" data-store-progress>
              <a-tag :data-tone="store.tone">{{ store.status }}</a-tag>
              <span v-if="store.count !== null">已领 {{ store.count }} / 1 次</span>
              <span v-if="store.rejected">已拒绝 {{ store.rejected }} 条</span>
            </span>
          </label>
          <a :href="store.storeUrl" target="_blank" rel="noopener noreferrer" class="store-link"
            :aria-disabled="!store.selected && (loading || submitting)"
            @click="openStore($event, store.source)">前往 {{ storeLabel(store.source) }}</a>
        </section>
      </div>
    </ConsolePanel>

    <!--
      提交入口：**只要活动信息加载完成就渲染**，与总开关无关。

      这是本轮的核心修法。活动规则、汇总数字这些「没开放就没意义」的内容仍留在
      enabled 分支里（见上下两个 template），但「提交截图」这个面板必须始终可见 ——
      它是用户寻找的那个入口本身。关闭态下逐项 disabled + 顶部原因说明，
      用户能明确区分「有这个功能但没开放」与「这个站点没有这个功能」。
    -->
    <template v-if="loaded">
      <ConsolePanel
        :title="enabled ? '提交截图 · ' + storeLabel(chosenSource) : '提交截图'"
        :description="entryDescription"
        :data-submit-store="enabled ? chosenSource : undefined"
        data-submit-entry
      >
        <!-- 关闭态下在面板内部再放一条就地说明：用户滚到这里时不必回顶部找原因。 -->
        <a-alert
          v-if="!enabled"
          type="warning"
          show-icon
          class="status-alert"
          :message="closedReason"
          data-entry-closed-notice
        />

        <p v-if="switchingSource && !programFailure" class="hint" role="status">正在确认所选商店的提交资格…</p>
        <p v-else-if="programFailure && enabled" class="form-error" role="alert">未能确认当前商店的提交资格，请刷新后重试。</p>
        <p v-else-if="blockedByPending && enabled" class="hint" role="status">该商店已有一条提交正在审核，请等待审核结果。</p>
        <p v-else-if="limitReached && enabled" class="hint" role="status">{{ limitMessage }}</p>

        <a-form layout="vertical" :model="form" @finish="submit">
          <a-form-item label="评价截图" :html-for="fieldId('screenshot')" required>
            <a-upload
              :key="pickerVersion"
              accept="image/png,image/jpeg"
              :disabled="entryDisabled"
              :before-upload="selectFile"
              :show-upload-list="false"
              :file-list="[]"
            >
              <a-button :id="fieldId('screenshot')" :disabled="entryDisabled">选择截图</a-button>
            </a-upload>
            <div class="hint" role="status">
              <template v-if="form.file">
                <bdi>{{ form.file.name }}</bdi>（{{ formatSize(form.file.size) }}）
                <span v-if="storeCards.length > 1">切换商店会清除已选截图。</span>
              </template>
              <span v-else>请选择 1 张 PNG 或 JPEG 截图，大小不超过 5 MB，星级和评价正文需清晰可见。</span>
            </div>
          </a-form-item>

          <!--
            2026-12-06 用户定：删除「评价链接（可选）」输入。该字段本来就是可选项，
            留着只会让人以为不填不能提交，实际核对也不依赖它。
            后端仍接受 claimedReviewUrl（老客户端兼容），只是本页不再发送。
          -->

          <p v-if="formError" class="form-error" role="alert">{{ formError }}</p>

          <a-space wrap>
            <a-button
              type="primary"
              html-type="submit"
              :loading="submitting"
              :aria-label="enabled ? storeLabel(chosenSource) + '提交审核' : undefined"
              :disabled="entryDisabled || !form.file"
              data-submit-button
            >
              提交审核
            </a-button>
            <!--
              「清空」只在「关闭态」或「提交中」禁用，**不**受 limitReached 影响。
              原实现是 `:disabled="submitting"` —— 达到上限时用户仍能清掉已选文件；
              若这里直接用 entryDisabled（含 limitReached），开启态的行为就被改了。
              关闭态下禁用是因为本来就没有可提交的内容。
            -->
            <a-button :disabled="!enabled || submitting" @click="resetForm">清空</a-button>
            <a-button
              v-if="canRemind"
              html-type="button"
              :loading="reminderSending"
              :disabled="loading || reminderSending || Boolean(reminderReceipt)"
              data-remind-button
              @click="sendReminder"
            >{{ reminderReceipt ? '已催审' : '催审' }}</a-button>
          </a-space>
          <p v-if="reminderReceipt" class="hint" role="status">
            {{ reminderReceipt.sent ? '已在工单发送催审。' : '这条提交已催审，无需重复发送。' }}
            <router-link :to="{ name: 'tickets', params: { id: reminderReceipt.ticketId } }" data-reminder-ticket>
              查看工单 #{{ reminderReceipt.ticketId }}
            </router-link>
          </p>
          <p v-if="reminderError" class="form-error reminder-error" role="alert">{{ reminderError }}</p>
        </a-form>

        <a-alert
          v-if="submitWarning"
          type="warning"
          show-icon
          class="status-alert"
          :message="submitWarning"
        />
        <section v-if="submitFailure" class="status-alert">
          <RequestFailureAlert
            :key="submitFailureContextKey"
            :failure="submitFailure"
            message="提交结果未确认，请先刷新下面的列表核对，勿重复提交。"
            :busy="submitting"
            :context-key="submitFailureContextKey"
            :is-current="isCurrentSubmitFailure"
          />
        </section>
      </ConsolePanel>
    </template>

    <template v-if="loaded && enabled">
      <ConsolePanel title="我的提交" :description="storeCards.length > 1 ? '这里列出各商店的提交记录。' : undefined">
        <section v-if="claimsFailure" class="status-alert">
          <RequestFailureAlert
            :key="claimsFailureContextKey"
            :failure="claimsFailure"
            :message="claimsLoaded ? '提交记录刷新失败，页面显示的仍是上次读取的结果。' : '提交记录尚未加载成功，请重试读取。'"
            :retryable="true"
            :busy="loadingClaims"
            :context-key="claimsFailureContextKey"
            :is-current="isCurrentClaimsFailure"
            @retry="loadClaims"
          />
        </section>

        <ConsoleTableShell v-if="claims.length" label="我的评价返现提交">
          <a-table
            table-layout="fixed"
            :data-source="claims"
            :columns="claimColumns"
            :loading="loadingClaims"
            :pagination="false"
            row-key="id"
            size="small"
          >
            <template #bodyCell="{ column, record }">
              <span v-if="column.key === 'id'">{{ record.id ?? '-' }}</span>
              <template v-else-if="column.key === 'source'">
                <span>{{ storeLabel(record.source) }}</span>
                <span class="compact-details">提交号 #{{ record.id ?? '-' }}<br />{{ formatDateTime(record.createdAt) }}</span>
              </template>
              <a-tag v-else-if="column.key === 'status'" :color="claimStatusColor(record.status)">{{ claimStatusLabel(record.status) }}</a-tag>
              <span v-else-if="column.key === 'createdAt'" class="time-cell">{{ formatDateTime(record.createdAt) }}</span>
            </template>
          </a-table>
        </ConsoleTableShell>
        <a-empty v-else-if="claimsLoaded && !loadingClaims" description="还没有提交过评价" />
      </ConsolePanel>
    </template>
  </div>
</template>

<script>
import { computed, onBeforeUnmount, onMounted, ref, shallowReactive, shallowRef, useId, watch } from 'vue'
import { useRoute } from 'vue-router'
import ConsolePageHeading from '@/components/ConsolePageHeading.vue'
import ConsolePanel from '@/components/ConsolePanel.vue'
import ConsoleTableShell from '@/components/ConsoleTableShell.vue'
import RequestFailureAlert from '@/components/RequestFailureAlert.vue'
import {
  getReviewRebateProgram,
  getMyReviewRebateClaims,
  remindReviewRebateClaim,
  submitReviewRebateClaim,
} from '@/api/ReviewRebateApi'
import { getCurrentUserLogoutEpoch, useCurrentUserDisplay } from '@/utils/currentUser'
import { currentUserIdentity } from '@/utils/currentUserScope'
import { ensureRequestFailure } from '@/utils/requestFailureView.mjs'
import { reviewRebateStoreLabel } from '@/utils/reviewRebateStoreLabel.js'

const MAX_UPLOAD_BYTES = 5 * 1024 * 1024
const ACCEPTED_TYPES = ['image/png', 'image/jpeg']
const ACCEPTED_EXTENSIONS = /\.(png|jpe?g)$/i
// 商店全名只有一份事实来源（utils/reviewRebateStoreLabel.js）：
// 列表、切换器、「前往 …」按钮三处都从这里取，避免同一商店出现两个名字。
const storeLabel = reviewRebateStoreLabel

const CLAIM_STATUS = {
  submitted: { label: '已提交', color: 'blue' },
  scraping: { label: '待审核', color: 'blue' },
  scored: { label: '待审核', color: 'blue' },
  pending_review: { label: '待人工复核', color: 'gold' },
  approved: { label: '已通过', color: 'green' },
  rejected: { label: '已拒绝', color: 'red' },
  below_threshold: { label: '待审核', color: 'blue' },
  clawed_back: { label: '已追缴', color: 'default' },
  duplicate: { label: '疑似重复', color: 'orange' },
  limit_reached: { label: '超出上限', color: 'orange' },
}

function readNonnegativeNumber(value) {
  if (!['number', 'string'].includes(typeof value) || String(value).trim() === '') return null
  const number = Number(value)
  return Number.isFinite(number) && number >= 0 ? number : null
}

// 后端在总开关关闭 / 活动被禁用时返回 400 + message「评价返现未启用」(service.ErrReviewRebateDisabled)。
// 判据用 message 而不是状态码：400 也可能来自参数错误，那时应该显示失败态。
function isReviewRebateDisabledResponse(res) {
  const message = String(res?.message || res?.data?.message || '')
  return message.includes('未启用')
}

export default {
  name: 'ReviewRebatePage',
  components: { ConsolePageHeading, ConsolePanel, ConsoleTableShell, RequestFailureAlert },
  setup() {
    const route = useRoute()
    const prefix = 'review-rebate-' + useId()
    const fieldId = field => `${prefix}-${field}`
    const mountedPath = route.path
    const { currentUser } = useCurrentUserDisplay()

    const loaded = ref(false)
    const program = ref({})
    const stores = ref([])
    // openStores 是「当前可评价的商店」：未开放或没有条目地址的商店不提供入口。
    // 后端只回开放商店，前端仍要守一道 —— 列表里出现 enabled=false 时不能渲染入口。
    // 兼容老响应：没有 stores 数组时退回单条 program.storeUrl。
    const openStores = computed(() => {
      if (stores.value.length) return stores.value.filter(store => store && store.enabled !== false &&
        ['edge', 'chrome'].includes(store.source) && String(store.storeUrl || '').trim())
      const storeUrl = String(program.value?.storeUrl || '').trim()
      return storeUrl ? [{ source: program.value?.source || 'edge', storeUrl, name: program.value.name }] : []
    })
    const canClaim = ref(null)
    // blockedByPending：当前商店已有一条「未被明确拒绝」的提交在审核中。
    // 由后端 body.blockedByPending 下发（前端无法从分页列表可靠推断）。
    const blockedByPending = ref(false)
    const pendingClaimId = ref(0)
    const reminderSending = ref(false)
    const reminderFailure = shallowRef(null)
    const reminderReceipts = shallowRef({})
    const selectedSource = ref('')
    const chosenSource = computed(() => selectedSource.value || program.value.source || 'edge')
    const usage = ref({})
    const enabled = ref(false)

    const loadingClaims = ref(false)
    const loadingAll = ref(false)
    const claimsLoaded = ref(false)
    const claims = ref([])

    const form = shallowReactive({ file: null })
    const pickerVersion = ref(0)
    const submitting = ref(false)
    const formError = ref('')
    const submitWarning = ref('')

    const programFailure = shallowRef(null)
    const programFailureContextKey = ref(0)
    let programFailureOwner = () => false
    const claimsFailure = shallowRef(null)
    const claimsFailureContextKey = ref(0)
    let claimsFailureOwner = () => false
    const submitFailure = shallowRef(null)
    const submitFailureContextKey = ref(0)
    let submitFailureOwner = () => false

    let alive = true
    let mounted = false
    let programVersion = 0
    let claimsVersion = 0
    let submitVersion = 0
    let reminderVersion = 0
    const mountedLogoutEpoch = getCurrentUserLogoutEpoch()
    let observedLogout = mountedLogoutEpoch

    const pageActive = () => alive && route.path === mountedPath
    const canLoad = () => pageActive() && getCurrentUserLogoutEpoch() === mountedLogoutEpoch
      && Boolean(currentUserIdentity(currentUser.value))

    const maxClaims = computed(() => readNonnegativeNumber(program.value.maxClaimsPerUser))

    const claimUsage = computed(() => {
      const approvedCount = readNonnegativeNumber(usage.value.approvedCount)
      const approvedAmount = readNonnegativeNumber(usage.value.approvedAmount)
      const list = claims.value.filter(item => item.source
        ? item.source === (program.value.source || 'edge')
        : openStores.value.length < 2)
      // 后端的 usage 是权威来源；缺失时才按本地列表兜底统计，避免把「已通过」的实际发放看漏。
      const approved = list.filter(item => String(item?.status || '').toLowerCase() === 'approved')
      const fallbackAmount = approved.reduce((total, item) => total + (readNonnegativeNumber(item?.awardAmount) || 0), 0)
      // claimedCount 是额度口径的历史名字，approvedCount 是同一份数据的另一个键；两个都认。
      const countFallback = readNonnegativeNumber(usage.value.claimedCount) ?? approved.length
      return {
        count: approvedCount ?? countFallback,
        amount: approvedAmount ?? fallbackAmount,
      }
    })
    const amountLimited = computed(() => {
      const limit = readNonnegativeNumber(program.value.maxAmountPerUser)
      return limit !== null && limit > 0 && claimUsage.value.amount >= limit
    })
    const countLimited = computed(() => maxClaims.value !== null && maxClaims.value > 0 && claimUsage.value.count >= maxClaims.value)
    const limitReached = computed(() => canClaim.value === null ? (countLimited.value || amountLimited.value) : !canClaim.value)
    const limitMessage = computed(() => claimUsage.value.count > 0
      ? '本商店的赠金已领取，已达到领取上限。'
      : '本商店暂不可提交，请刷新核对审核进度和领取上限。')

    // 提交列表按所有商店分页。旧响应只有 canClaim 时，不能猜另一家是待审还是已领取。
    const storeCards = computed(() => openStores.value.map(store => {
      const current = store.source === (program.value.source || 'edge')
      const selected = store.source === chosenSource.value
      const progress = current ? usage.value : store.usage
      const count = readNonnegativeNumber(progress?.approvedCount ?? progress?.claimedCount)
      const rejected = readNonnegativeNumber(current ? usage.value.rejectedCount : store.usage?.rejectedCount)
      const pending = current ? blockedByPending.value : store.blockedByPending === true
      const pendingCount = readNonnegativeNumber(progress?.pendingCount)
      const eligible = current ? !limitReached.value : store.canClaim === true
      let status = '进度待确认'
      let tone = 'default'
      if (selected && programFailure.value) return { ...store, selected, count: null, rejected: null, status, tone }
      if (pending) {
        status = pendingCount ? `待审核 ${pendingCount} 条` : '待审核'
        tone = 'warning'
      } else if (count > 0) {
        status = '已领取'
        tone = 'success'
      } else if (eligible) {
        status = rejected ? '可重新提交' : '可提交'
        tone = 'info'
      } else if (count !== null && store.blockedByPending === false) {
        status = '暂不可提交'
      }
      return { ...store, selected, count, rejected, status, tone }
    }))

    // ───────────── 关闭态文案与入口禁用 ─────────────
    //
    // The API has no schedule fields. A disabled switch cannot establish that
    // an activity has not started or has ended; describe only the actual state.
    const programReadable = computed(() => Boolean(
      String(program.value?.name || '').trim() || String(program.value?.storeUrl || '').trim(),
    ))
    const closedReason = computed(() => (programReadable.value
      ? '当前评价返现活动已暂停，暂时无法提交。管理员重新开放后，点击刷新即可继续。'
      : '当前站点未开放评价返现。活动开放后，点击刷新即可在下方提交。'))
    const closedTitle = computed(() => (programReadable.value ? '评价返现活动已暂停' : '评价返现尚未开放'))

    // entryDisabled：关闭态、「提交中」、「达上限」三者之一即禁用。
    // 关闭态**优先**：它是最根本的原因，不该被「已上限」之类的文案盖住。
    const switchingSource = computed(() => Boolean(selectedSource.value && selectedSource.value !== program.value.source))
    const canRemind = computed(() => enabled.value && blockedByPending.value && !switchingSource.value && !programFailure.value && pendingClaimId.value > 0)
    const reminderReceipt = computed(() => canRemind.value ? reminderReceipts.value[pendingClaimId.value] : null)
    const reminderError = computed(() => canRemind.value && reminderFailure.value?.claimId === pendingClaimId.value ? reminderFailure.value.message : '')
    const entryDisabled = computed(() => !enabled.value || loadingAll.value || submitting.value || limitReached.value ||
      blockedByPending.value || switchingSource.value || !!programFailure.value ||
      !openStores.value.some(store => store.source === chosenSource.value))
    const entryDescription = computed(() => (enabled.value
      ? '每个商店同时只能有一条待审核申请。申请被拒绝后可以重新提交。'
      : '当前不可提交。开放后本区域即为提交入口，无需重新进入本页。'))

    const claimColumns = [
      { title: '商店', dataIndex: 'source', key: 'source' },
      { title: '状态', dataIndex: 'status', key: 'status', width: 104 },
      { title: '提交号', dataIndex: 'id', key: 'id', width: '20%', responsive: ['md'] },
      { title: '提交时间', dataIndex: 'createdAt', key: 'createdAt', width: '32%', responsive: ['md'] },
    ]

    const formatSize = bytes => {
      const value = Number(bytes)
      if (!Number.isFinite(value) || value <= 0) return '—'
      if (value < 1024) return `${value} B`
      if (value < 1024 * 1024) return `${(value / 1024).toFixed(1)} KB`
      return `${(value / (1024 * 1024)).toFixed(2)} MB`
    }
    const formatDateTime = value => {
      if (!value) return '—'
      const date = new Date(value)
      return Number.isFinite(date.getTime())
        ? date.toLocaleString('zh-CN', { hour12: false, timeZone: 'Asia/Shanghai' })
        : '—'
    }
    function claimStatusLabel(value) {
      const key = String(value || '').trim().toLowerCase()
      return CLAIM_STATUS[key]?.label || value || '-'
    }
    function claimStatusColor(value) {
      const key = String(value || '').trim().toLowerCase()
      return CLAIM_STATUS[key]?.color || 'default'
    }

    const clearProgramFailure = () => {
      programFailure.value = null; programFailureOwner = () => false; programFailureContextKey.value += 1
    }
    const clearClaimsFailure = () => {
      claimsFailure.value = null; claimsFailureOwner = () => false; claimsFailureContextKey.value += 1
    }
    const clearSubmitFailure = () => {
      submitFailure.value = null; submitFailureOwner = () => false; submitFailureContextKey.value += 1
    }
    const isCurrentProgramFailure = (source, context) => programFailureOwner() && Boolean(source)
      && source === programFailure.value && context === programFailureContextKey.value
    const isCurrentClaimsFailure = (source, context) => claimsFailureOwner() && Boolean(source)
      && source === claimsFailure.value && context === claimsFailureContextKey.value
    const isCurrentSubmitFailure = (source, context) => submitFailureOwner() && Boolean(source)
      && source === submitFailure.value && context === submitFailureContextKey.value

    const loadProgram = async () => {
      if (!canLoad()) return false
      const ticket = ++programVersion
      const owns = () => canLoad() && ticket === programVersion
      clearProgramFailure()
      const context = programFailureContextKey.value
      const ownsFailure = () => owns() && context === programFailureContextKey.value
      try {
        let res = await getReviewRebateProgram(selectedSource.value || 'active')
        if (!ownsFailure()) return false
        if (selectedSource.value && res?.status === 400 && isReviewRebateDisabledResponse(res)) {
          selectedSource.value = ''
          clearForm()
          res = await getReviewRebateProgram('active')
        }
        if (!ownsFailure()) return false
        // 总开关关闭（或活动被禁用）时后端返回 400「评价返现未启用」。
        // 这不是"加载失败"，而是**正常的未开放状态**：必须落成 enabled=false 的
        // 「功能未开启」提示，否则用户看到的是一个红色失败告警 + 重试按钮，
        // 点多少次都不会好 —— 那才是真的让人以为站点坏了。
        if (res?.status === 400 && isReviewRebateDisabledResponse(res)) {
          program.value = {}
          usage.value = {}
          stores.value = []
          canClaim.value = null
          blockedByPending.value = false
          pendingClaimId.value = 0
          enabled.value = false
          loaded.value = true
          return true
        }
        if (res?.status !== 200 || !res.data || typeof res.data !== 'object') {
          programFailureOwner = ownsFailure
          programFailure.value = ensureRequestFailure(res)
          return false
        }
        const body = res.data
        // 后端可能返回 { program, rules, usage } 或直接把 program 平铺在顶层。
        const programBody = body.program && typeof body.program === 'object' ? body.program : body
        if (selectedSource.value && selectedSource.value !== programBody.source) throw new Error('Unconfirmed review store')
        if (programBody.id !== program.value.id || programBody.source !== program.value.source ||
          programBody.storeUrl !== program.value.storeUrl || !programBody.enabled) clearForm()
        program.value = programBody
        selectedSource.value = programBody.source || ''
        stores.value = Array.isArray(body.stores) ? body.stores : []
        const currentStore = stores.value.find(store => store?.source === programBody.source)
        const eligible = body.canClaim ?? currentStore?.canClaim
        canClaim.value = typeof eligible === 'boolean' ? eligible : null
        blockedByPending.value = (body.blockedByPending ?? currentStore?.blockedByPending) === true
        pendingClaimId.value = Number.isSafeInteger(body.pendingClaimId) && body.pendingClaimId > 0 ? body.pendingClaimId : 0
        const counts = body.usage ?? currentStore?.usage ?? programBody.usage
        usage.value = counts && typeof counts === 'object' ? counts : {}
        enabled.value = programBody.enabled === true
        loaded.value = true
        return true
      } catch (error) {
        if (ownsFailure()) { programFailureOwner = ownsFailure; programFailure.value = ensureRequestFailure(error) }
        return false
      }
    }

    const loadClaims = async () => {
      if (!canLoad()) return false
      const ticket = ++claimsVersion
      const owns = () => canLoad() && ticket === claimsVersion
      clearClaimsFailure()
      const context = claimsFailureContextKey.value
      const ownsFailure = () => owns() && context === claimsFailureContextKey.value
      loadingClaims.value = true
      try {
        const res = await getMyReviewRebateClaims()
        if (!ownsFailure()) return false
        const body = res?.data
        const list = Array.isArray(body) ? body : body?.data
        if (res?.status !== 200 || !Array.isArray(list)) {
          claimsFailureOwner = ownsFailure
          claimsFailure.value = ensureRequestFailure(res)
          return false
        }
        claims.value = list.filter(item => item && typeof item === 'object').map(item => ({ ...item }))
        claimsLoaded.value = true
        return true
      } catch (error) {
        if (ownsFailure()) { claimsFailureOwner = ownsFailure; claimsFailure.value = ensureRequestFailure(error) }
        return false
      } finally {
        if (owns()) loadingClaims.value = false
      }
    }

    let activeRefresh
    const loadAll = (afterCurrent) => {
      if (!canLoad()) return
      if (activeRefresh) {
        if (typeof afterCurrent !== 'function') return activeRefresh
        const previous = activeRefresh
        return previous.then(() => { if (afterCurrent()) return loadAll() })
      }
      const refresh = async () => {
        await loadProgram()
        if (!canLoad() || activeRefresh !== task) return
        if (loaded.value && enabled.value) await loadClaims()
      }
      loadingAll.value = true
      const task = refresh().finally(() => {
        if (activeRefresh !== task) return
        activeRefresh = undefined
        loadingAll.value = false
      })
      activeRefresh = task
      return task
    }

    // 文件选择器的回调可能在切换商店、账号或活动条目之后才到达。
    const selectFile = computed(() => {
      const version = pickerVersion.value
      return file => {
        if (version === pickerVersion.value && canLoad() && !entryDisabled.value) validateFile(file)
        return false
      }
    })
    function validateFile(file) {
      formError.value = ''
      form.file = null
      const typeOk = ACCEPTED_TYPES.includes(String(file.type || '').toLowerCase())
        || ACCEPTED_EXTENSIONS.test(String(file.name || ''))
      if (!typeOk) {
        formError.value = '只支持 PNG / JPEG 截图'
      } else if (!(file.size > 0)) {
        formError.value = '截图内容为空，请重新选择'
      } else if (file.size > MAX_UPLOAD_BYTES) {
        formError.value = '截图超过 5 MB，无法提交'
      } else {
        form.file = file
      }
    }

    // 清空表单内容本身不加锁：提交成功后要在 submitting 仍为 true 时复位。
    function clearForm() {
      pickerVersion.value += 1
      form.file = null
      formError.value = ''
      submitWarning.value = ''
      clearSubmitFailure()
    }
    function resetForm() {
      if (submitting.value) return
      clearForm()
    }

    function selectSource(source) {
      if (!canLoad() || loadingAll.value || submitting.value || chosenSource.value === source) return
      if (!openStores.value.some(store => store.source === source)) return
      selectedSource.value = source
      clearForm()
      void loadAll()
    }
    function openStore(event, source) {
      if (source === chosenSource.value) return
      if (loadingAll.value || submitting.value) event.preventDefault()
      else selectSource(source)
    }

    const submit = async () => {
      if (!canLoad() || entryDisabled.value) return
      if (!form.file) { formError.value = '请先选择评价截图'; return }
      const ticket = ++submitVersion
      const owns = () => canLoad() && ticket === submitVersion
      clearSubmitFailure()
      const context = submitFailureContextKey.value
      const ownsFailure = () => owns() && context === submitFailureContextKey.value
      formError.value = ''
      submitWarning.value = ''
      submitting.value = true
      let reloadAfter = false
      try {
        const res = await submitReviewRebateClaim(form.file, '', program.value.source)
        if (!ownsFailure()) return
        if (res?.status === 200 || res?.status === 201) {
          clearForm()
          reloadAfter = true
        } else if (res?.status === 413) {
          formError.value = '截图超过服务端允许的大小'
        } else if (res?.status === 400) {
          formError.value = res?.message || res?.data?.message || '提交内容不符合要求，请核对后重试'
        } else if (res?.status === 409) {
          submitWarning.value = res?.message || '该商店已有一条提交在审核中，或被判定为重复，请先在下方列表核对，勿重复提交。'
          reloadAfter = true
        } else {
          submitFailureOwner = ownsFailure
          submitFailure.value = ensureRequestFailure(res)
        }
      } catch (error) {
        if (ownsFailure()) { submitFailureOwner = ownsFailure; submitFailure.value = ensureRequestFailure(error) }
      } finally {
        if (owns()) submitting.value = false
      }
      // loadAll/loadClaims 在提交锁释放后再刷新，避免与提交态互相阻塞。
      if (reloadAfter && owns()) await loadAll(owns)
    }

    const sendReminder = async () => {
      if (!canLoad() || !canRemind.value || loadingAll.value || reminderSending.value || reminderReceipt.value) return
      const claimId = pendingClaimId.value
      const version = ++reminderVersion
      const owns = () => canLoad() && version === reminderVersion
      reminderFailure.value = null
      reminderSending.value = true
      try {
        const res = await remindReviewRebateClaim(claimId)
        if (!owns()) return
        const ticketId = res?.data?.ticketId
        if (res?.status === 200 && Number.isSafeInteger(ticketId) && ticketId > 0) {
          reminderReceipts.value = { ...reminderReceipts.value, [claimId]: { ticketId, sent: res.data.sent === true } }
        } else {
          const message = [404, 409].includes(res?.status)
            ? '这条提交已不在待审核状态，请刷新后查看最新结果。'
            : '催审发送失败，请稍后重试。'
          reminderFailure.value = { claimId, message }
        }
      } catch {
        if (owns()) reminderFailure.value = { claimId, message: '催审发送失败，请稍后重试。' }
      } finally {
        if (owns()) reminderSending.value = false
      }
    }

    const retire = () => {
      programVersion += 1; claimsVersion += 1; submitVersion += 1; reminderVersion += 1
      activeRefresh = undefined
      program.value = {}; usage.value = {}; enabled.value = false; loaded.value = false
      stores.value = []; canClaim.value = null; blockedByPending.value = false; selectedSource.value = ''
      pendingClaimId.value = 0; reminderSending.value = false; reminderFailure.value = null; reminderReceipts.value = {}
      claims.value = []; claimsLoaded.value = false; loadingClaims.value = false
      pickerVersion.value += 1
      form.file = null; formError.value = ''
      submitWarning.value = ''; submitting.value = false; loadingAll.value = false
      clearProgramFailure(); clearClaimsFailure(); clearSubmitFailure()
    }

    watch(() => currentUser.value?.id, () => {
      retire()
      if (mounted && canLoad()) void loadAll()
    }, { flush: 'sync' })
    watch(() => getCurrentUserLogoutEpoch(), value => {
      if (value === observedLogout) return
      observedLogout = value
      retire()
    }, { flush: 'sync' })
    watch(() => route.path, retire, { flush: 'sync' })

    onMounted(() => {
      mounted = true
      if (canLoad()) void loadAll()
    })
    onBeforeUnmount(() => {
      alive = false; mounted = false
      retire()
    })

    return {
      fieldId, loading: computed(() => loadingAll.value),
      loaded, enabled, storeCards, chosenSource, switchingSource, openStore, selectSource, storeLabel, loadingClaims, claimsLoaded, claims,
      form, submitting, formError, submitWarning,
      programFailure, programFailureContextKey, isCurrentProgramFailure,
      claimsFailure, claimsFailureContextKey, isCurrentClaimsFailure,
      submitFailure, submitFailureContextKey, isCurrentSubmitFailure,
      pickerVersion, limitMessage, limitReached, blockedByPending,
      canRemind, reminderSending, reminderReceipt, reminderError, sendReminder,
      programReadable, closedReason, closedTitle, entryDisabled, entryDescription,
      claimColumns, formatSize, formatDateTime, claimStatusLabel, claimStatusColor,
      loadAll, loadClaims, selectFile, resetForm, submit,
    }
  },
}
</script>

<style scoped>
.page-alert, .status-alert { margin-bottom: 16px; }
.store-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(min(100%, 310px), 1fr)); gap: 14px; }
.store-card { display: flex; flex-direction: column; min-width: 0; border: 1px solid var(--console-border); border-radius: var(--radius-control); overflow-wrap: anywhere; }
.store-card.is-selected { border-color: var(--console-primary); background: var(--console-selected); }
.store-choice { display: flex; flex-direction: column; gap: 6px; padding: 16px 16px 8px; flex: 1; cursor: pointer; }
.store-heading, .store-progress { display: flex; align-items: center; flex-wrap: wrap; gap: 6px 10px; }
.store-heading { font-size: 16px; color: var(--console-text); }
.store-heading input { margin: 0; width: 16px; height: 16px; accent-color: var(--console-primary); }
.selected-label { margin-left: auto; color: var(--console-primary); font-size: 13px; font-weight: 600; }
.activity-name, .store-progress { color: var(--console-muted); font-size: 13px; }
.store-progress { margin-top: auto; padding-top: 4px; font-variant-numeric: tabular-nums; }
.store-progress .ant-tag { margin: 0; }
.store-progress [data-tone="info"] { color: var(--info-fg); background: var(--info-bg); border-color: var(--info-border); }
.store-progress [data-tone="warning"] { color: var(--warning-fg); background: var(--warning-bg); border-color: var(--warning-border); }
.store-progress [data-tone="success"] { color: var(--success-fg); background: var(--success-bg); border-color: var(--success-border); }
.store-link { align-self: flex-start; padding: 8px 16px 14px; }
.store-link[aria-disabled="true"] { color: var(--console-muted); cursor: wait; }
.hint { overflow-wrap: anywhere; margin: 8px 0 0; color: var(--console-muted); font-size: 13px; line-height: 1.7; }
.hint + form { margin-top: 16px; }
.form-error { margin: 0 0 16px; color: var(--console-danger, #c13e41); font-size: 13px; }
.reminder-error { margin: 8px 0 0; }
.time-cell { font-variant-numeric: tabular-nums; }
.compact-details { display: none; }
@media (max-width: 767px) {
  .compact-details { display: block; margin-top: 4px; font-size: 12px; color: var(--console-muted); }
}
@media (max-width: 480px) {
  .store-grid { gap: 10px; }
  .store-choice { padding: 12px 12px 4px; }
  .store-heading { font-size: 14px; gap: 6px; }
  .store-link { padding: 8px 12px 12px; }
}
</style>
