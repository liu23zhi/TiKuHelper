<template>
  <div class="console-page user-level-page">
    <ConsolePageHeading
      title="等级与充值阶梯"
      description="等级按「有效充值 + 有效消费」两个门槛判定，达标即取最高级（允许跳级，级数无上限）。退款会让累计充值回落并自动降级。充值阶梯决定充多少送多少；没有可用档位时不发放赠金。"
    >
      <template #actions>
        <a-button :loading="loading" :disabled="!canManage() || busy()" @click="load()">刷新</a-button>
      </template>
    </ConsolePageHeading>

    <a-alert
      v-if="!canManage()"
      type="warning"
      show-icon
      class="page-alert"
      message="当前身份无等级管理权限，请使用管理员账号登录。"
    />

    <template v-if="canManage()">
      <a-alert
        v-if="actionWarning"
        type="error"
        show-icon
        closable
        class="page-alert"
        :message="actionWarning"
        @close="actionWarning = ''"
      />
      <a-alert
        v-if="actionNotice"
        type="success"
        show-icon
        closable
        class="page-alert"
        :message="actionNotice"
        @close="actionNotice = ''"
      />

      <!-- ───────────── 等级定义 ───────────── -->
      <ConsolePanel title="等级定义" description="排序号决定高低（必须唯一；0 保留给「无等级」）。两个门槛同时满足才算达到该级。设备上限直接用于客户端设备准入，0 表示该等级不限设备数。">
        <template #actions>
          <a-button type="primary" :disabled="!levelsLoaded || busy()" @click="openCreate">新增等级</a-button>
          <a-button :loading="reevaluating" :disabled="!levelsLoaded || busy() || rebuildDone" @click="runReevaluate(false)">预览本批等级重评</a-button>
        </template>

        <p>历史等级不会在启动时批量重写。按用户编号分页核对，每批最多 100 人；已确认重评后，设备上限随新等级生效，个人覆盖值不变。</p>
        <section v-if="rebuildPreview">
          <p>本批 {{ rebuildPreview.examined }} 人，预计变更 {{ rebuildPreview.changed }} 人，证据不足跳过 {{ rebuildPreview.skipped }} 人。</p>
          <label v-if="rebuildPreview.examined">重评原因 <input v-model.trim="rebuildReason" maxlength="255"></label>
          <a-button v-if="rebuildPreview.examined" :disabled="busy() || !rebuildReason" @click="runReevaluate(true)">确认并记录本批重评</a-button>
        </section>
        <p v-if="rebuildDone">已到最后一批。<a-button @click="restartRebuild">从头核对</a-button></p>
        <a-table
          :columns="levelColumns"
          :data-source="levels"
          :pagination="false"
          :loading="loading"
          row-key="id"
          size="middle"
          :scroll="{ x: 900 }"
        >
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'rank'">{{ record.rank }}</template>
            <template v-else-if="column.key === 'recharge'">{{ formatMoney(record.minRechargeExact ?? record.minRechargeTotal) }}</template>
            <template v-else-if="column.key === 'consumption'">{{ formatMoney(record.minConsumptionExact ?? record.minConsumptionTotal) }}</template>
            <template v-else-if="column.key === 'deviceLimit'">
              <!-- ⚠️ 0 = 「不限」，不是「不限制（未启用）」（138 §10.4）。
                   旧文案把两件事合并成一个比喻：「未启用」让人以为功能坏了/没配，
                   而实际语义是「这一档不限设备数」。
                   走 buildDeviceLimitText 而不是就地写三元：设备上限的取值语义
                   （0=不限 / 负数与脏数据=—）已经在 helper 里定死并被单测钉住，
                   两处各写一遍必然漂移。 -->
              {{ formatDeviceLimit(record.deviceLimit) }}
            </template>
            <template v-else-if="column.key === 'enabled'">
              <a-tag :color="record.enabled ? 'green' : 'default'">{{ record.enabled ? '启用' : '停用' }}</a-tag>
            </template>
            <template v-else-if="column.key === 'actions'">
              <a-space>
                <a-button size="small" :disabled="busy()" @click="openEdit(record)">编辑</a-button>
                <a-popconfirm
                  title="删除后，仍指向该等级的用户会回落为「无等级」，并留一条变更记录。确定删除？"
                  ok-text="删除"
                  cancel-text="取消"
                  :disabled="busy()"
                  @confirm="removeLevel(record)"
                >
                  <a-button size="small" danger :disabled="busy()">删除</a-button>
                </a-popconfirm>
              </a-space>
            </template>
          </template>
          <template #emptyText>
            <a-empty v-if="levelsLoaded && !loading && levels.length === 0" description="还没有等级。新增一个「基础会员」（排序号 1、两个门槛都填 0）作为兜底级。" />
          </template>
        </a-table>
      </ConsolePanel>

      <!-- ───────────── 充值阶梯 ───────────── -->
      <ConsolePanel title="充值阶梯赠送档位" description="取不高于本笔实付金额的最高门槛，整笔按该档比例赠送。同一门槛不允许配两个不同比例（那会让选档结果不确定）。清空并保存 = 停止充值赠送。">
        <template #actions>
          <a-button :disabled="!canEditTiers()" @click="addTierRow">加一档</a-button>
          <a-button type="primary" :loading="savingTiers" :disabled="!canEditTiers()" @click="saveTiers">保存档位</a-button>
        </template>

        <a-alert
          v-if="tiersLoaded && tierSource === 'unavailable'"
          type="warning"
          show-icon
          class="tier-source-alert"
          message="充值赠送档位配置当前不可用，系统不会发放赠金。请确认服务端已完成数据库迁移后再配置档位。"
        />
        <a-alert
          v-else-if="tiersLoaded && tierSource === 'empty'"
          type="warning"
          show-icon
          class="tier-source-alert"
          message="当前没有可用充值赠送档位，充值不会发放赠金。添加并启用档位后才会恢复赠送。"
        />

        <a-table
          :columns="tierColumns"
          :data-source="tierRows"
          :pagination="false"
          row-key="uid"
          size="middle"
          :scroll="{ x: 760 }"
        >
          <template #bodyCell="{ column, record }">
            <template v-if="column.key === 'threshold'">
              <a-input-number
                :value="record.threshold"
                :min="0"
                :step="0.1"
                :precision="2"
                :disabled="!canEditTiers()"
                addon-before="¥"
                @update:value="value => updateTierRow(record, 'threshold', value)"
              />
            </template>
            <template v-else-if="column.key === 'rate'">
              <a-input-number
                :value="record.ratePercent"
                :min="0"
                :step="1"
                :precision="4"
                :disabled="!canEditTiers()"
                addon-after="%"
                @update:value="value => updateTierRow(record, 'ratePercent', value)"
              />
            </template>
            <template v-else-if="column.key === 'enabled'">
              <a-switch
                :checked="record.enabled"
                :disabled="!canEditTiers()"
                checked-children="启用"
                un-checked-children="停用"
                @update:checked="value => updateTierRow(record, 'enabled', value)"
              />
            </template>
            <template v-else-if="column.key === 'preview'">
              <span class="tier-preview">{{ previewText(record) }}</span>
            </template>
            <template v-else-if="column.key === 'actions'">
              <a-button size="small" danger :disabled="!canEditTiers()" @click="removeTierRow(record)">移除</a-button>
            </template>
          </template>
          <template #emptyText>
            <a-empty v-if="tiersLoaded && tierSource !== 'unavailable' && tierRows.length === 0" description="没有配置任何档位，保存后不会发放充值赠送。" />
          </template>
        </a-table>

        <div class="tier-preview-box">
          <a-form layout="inline" @submit="runTierPreview">
            <a-form-item label="试算充值金额" :html-for="fieldId('preview-amount')">
              <a-input-number
                :id="fieldId('preview-amount')"
                :value="previewAmount"
                :min="0"
                :step="1"
                :precision="2"
                :disabled="!canEditTiers()"
                @update:value="value => (previewAmount = value)"
              />
            </a-form-item>
            <a-form-item>
              <a-button html-type="submit" :loading="previewLoading" :disabled="!canEditTiers()">按当前未保存的档位试算</a-button>
            </a-form-item>
          </a-form>
          <p v-if="previewError" class="filter-error" role="alert">{{ previewError }}</p>
          <p v-if="previewResult" class="preview-result">
            充 ¥{{ formatMoney(previewAmount) }}：{{ previewResult.matched
              ? `命中门槛 ¥${formatMoney(previewResult.threshold)}（${formatPercent(previewResult.rate)}），送 ¥${formatMoney(previewResult.gift)}`
              : '低于最低门槛，不参与赠送' }}
          </p>
        </div>
      </ConsolePanel>

      <!-- ───────────── 快捷金额与赠送标签（与充值阶梯联动） ───────────── -->
      <ConsolePanel
        title="充值快捷金额与赠送标签"
        description="统一配置「账户余额与充值」的快捷金额按钮，并与上方「充值阶梯赠送档位」实时联动；管理员可按全局或单项设置不显示、自动按比例/金额显示（如「赠送 50%」「赠送 10元」），或填写自定义爆炸 HOT 标签文本。"
      >
        <template #actions>
          <a-button :disabled="!canEditQuickAmounts() || !hasEnabledDraftTiers" @click="fillQuickAmountsFromTiers">按赠送档位填充</a-button>
          <a-button :disabled="!canEditQuickAmounts() || quickRows.length >= maxQuickAmounts" @click="addQuickAmountRow">新增金额</a-button>
          <a-button :disabled="!canEditQuickAmounts()" @click="resetQuickAmountsDefault">恢复默认</a-button>
          <a-button type="primary" :loading="savingQuickAmounts" :disabled="!canEditQuickAmounts()" @click="saveQuickAmounts">保存快捷金额</a-button>
        </template>

        <div class="quick-global-bar">
          <div class="quick-global-item">
            <span class="quick-global-label">右上角爆炸 HOT 赠送标签</span>
            <a-switch
              :checked="quickShowBonusBadge"
              :disabled="!canEditQuickAmounts()"
              checked-children="开启"
              un-checked-children="关闭"
              @update:checked="value => updateQuickGlobal('showBonusBadge', value)"
            />
          </div>
          <div class="quick-global-item">
            <span class="quick-global-label">默认标签文案</span>
            <a-radio-group
              :value="quickBadgeDisplayMode"
              option-type="button"
              button-style="solid"
              size="small"
              :disabled="!canEditQuickAmounts()"
              @update:value="value => updateQuickGlobal('badgeDisplayMode', value)"
            >
              <a-radio-button value="percent">按比例（如 赠送 50%）</a-radio-button>
              <a-radio-button value="amount">按金额（如 赠送 10元）</a-radio-button>
            </a-radio-group>
          </div>
        </div>

        <a-alert
          v-if="tiersLoaded && !hasEnabledDraftTiers"
          type="info"
          show-icon
          class="tier-source-alert"
          message="当前上方没有启用的充值赠送档位，自动按比例/金额模式暂不会显示赠送标签；如需单独展示仍可选择「自定义文本」，或在上方添加并保存赠送档位后自动联动。"
        />

        <p v-if="quickError" class="filter-error quick-feedback" role="alert">{{ quickError }}</p>
        <p v-if="quickNotice" class="quick-notice" role="status">{{ quickNotice }}</p>

        <div v-if="quickRows.length" class="quick-editor-list" data-user-level-quick-editor>
          <div class="quick-editor-head">
            <span>顺序</span>
            <span>快捷金额（元）</span>
            <span>联动赠送档位结果</span>
            <span>右上角标签</span>
            <span>标签内容</span>
            <span>操作</span>
          </div>
          <div v-for="(row, index) in quickRows" :key="row.uid" class="quick-editor-row">
            <div class="quick-order-actions">
              <a-button size="small" :disabled="!canEditQuickAmounts() || index === 0" @click="moveQuickAmountRow(index, -1)">上移</a-button>
              <a-button size="small" :disabled="!canEditQuickAmounts() || index === quickRows.length - 1" @click="moveQuickAmountRow(index, 1)">下移</a-button>
            </div>
            <div>
              <a-input-number
                :value="row.amount"
                :min="0.01"
                :max="maxQuickAmountValue"
                :step="10"
                :precision="2"
                :disabled="!canEditQuickAmounts()"
                addon-before="¥"
                @update:value="value => updateQuickAmountRow(row, 'amount', value)"
              />
            </div>
            <div class="quick-linkage-cell">
              <template v-if="describeQuickLinkage(row).matched">
                <a-tag color="green">
                  满 ¥{{ formatCompactNumber(describeQuickLinkage(row).threshold, 2) }} 送 {{ formatCompactNumber(describeQuickLinkage(row).rate * 100, 4) }}%
                </a-tag>
                <span class="quick-linkage-gift">赠 ¥{{ formatCompactNumber(describeQuickLinkage(row).gift, 2) }}</span>
              </template>
              <span v-else class="tier-preview">
                {{ row.badgeDisplayMode === 'custom' && row.showBonusBadge && quickShowBonusBadge
                  ? '未命中赠送档位（按自定义文本显示）'
                  : '未命中赠送档位（自动模式不显示）' }}
              </span>
            </div>
            <div>
              <a-switch
                :checked="row.showBonusBadge"
                :disabled="!canEditQuickAmounts() || !quickShowBonusBadge"
                checked-children="显示"
                un-checked-children="不显示"
                @update:checked="value => updateQuickAmountRow(row, 'showBonusBadge', value)"
              />
            </div>
            <div class="quick-badge-mode-cell">
              <a-select
                :value="row.badgeDisplayMode"
                size="small"
                style="width: 100%"
                :disabled="!canEditQuickAmounts() || !quickShowBonusBadge || !row.showBonusBadge"
                :options="quickBadgeModeOptions"
                @update:value="value => updateQuickAmountRow(row, 'badgeDisplayMode', value)"
              />
              <a-input
                v-if="row.badgeDisplayMode === 'custom'"
                :value="row.customBadgeText"
                size="small"
                :maxlength="maxQuickBadgeTextLength"
                :disabled="!canEditQuickAmounts() || !quickShowBonusBadge || !row.showBonusBadge"
                placeholder="自定义文本，如：超值推荐 / 赠送 10元"
                @update:value="value => updateQuickAmountRow(row, 'customBadgeText', value)"
              />
            </div>
            <div>
              <a-button size="small" danger :disabled="!canEditQuickAmounts()" @click="removeQuickAmountRow(row)">移除</a-button>
            </div>
          </div>
        </div>
        <div v-else class="quick-empty-hint">
          当前没有配置快捷金额，保存后「账户余额与充值」页面将隐藏快捷金额按钮；可点击「按赠送档位填充」「新增金额」或「恢复默认」重新添加。
        </div>

        <div class="quick-preview-box" data-user-level-quick-preview>
          <div class="quick-preview-header">
            <span class="quick-preview-title">「账户余额与充值」快捷金额实时预览</span>
            <span class="quick-preview-sub">联动上方当前档位实时渲染；若调整了上方档位，请记得一并点击「保存档位」。</span>
          </div>
          <div v-if="quickPreviewOptions.length" class="recharge-quick-amounts">
            <a-button
              v-for="item in quickPreviewOptions"
              :key="item.amount"
              class="recharge-quick-amount"
              :class="{ 'recharge-quick-amount--has-badge': item.showBonusBadge && item.badgeText }"
              :title="buildQuickAmountTooltip(item)"
            >
              <span class="recharge-quick-amount__value">¥{{ formatCompactNumber(item.amount, 2) }}</span>
              <RechargeQuickBonusBadge v-if="item.showBonusBadge && item.badgeText" :text="item.badgeText" />
            </a-button>
          </div>
          <p v-else class="tier-preview">暂无可展示的快捷金额按钮。</p>
        </div>
      </ConsolePanel>
    </template>

    <!-- ───────────── 等级编辑弹窗 ───────────── -->
    <a-modal
      :open="editor.open"
      :title="editor.id ? '编辑等级' : '新增等级'"
      :confirm-loading="editor.saving"
      ok-text="保存"
      cancel-text="取消"
      :width="560"
      @ok="submitEditor"
      @cancel="closeEditor"
    >
      <a-form layout="vertical" class="level-form" :disabled="editor.saving">
        <a-form-item label="等级名称" :html-for="fieldId('level-name')" required>
          <a-input :id="fieldId('level-name')" :value="editor.name" :maxlength="64" @update:value="value => (editor.name = value)" />
        </a-form-item>
        <a-form-item label="排序号（越大越高，必须唯一）" :html-for="fieldId('level-rank')" required>
          <a-input-number :id="fieldId('level-rank')" :value="editor.rank" :min="1" :precision="0" @update:value="value => (editor.rank = value)" />
        </a-form-item>
        <a-form-item label="有效充值门槛（元）" :html-for="fieldId('level-recharge')">
          <a-input-number :id="fieldId('level-recharge')" :value="editor.minRechargeTotal" :min="0" :precision="6" @update:value="value => (editor.minRechargeTotal = value)" />
        </a-form-item>
        <a-form-item label="有效消费门槛（元）" :html-for="fieldId('level-consumption')">
          <a-input-number :id="fieldId('level-consumption')" :value="editor.minConsumptionTotal" :min="0" :precision="6" @update:value="value => (editor.minConsumptionTotal = value)" />
        </a-form-item>
        <a-form-item label="设备上限（0 表示不限）" :html-for="fieldId('level-device')">
          <a-input-number :id="fieldId('level-device')" :value="editor.deviceLimit" :min="0" :precision="0" @update:value="value => (editor.deviceLimit = value)" />
        </a-form-item>
        <a-form-item label="备注">
          <a-input :value="editor.description" :maxlength="255" @update:value="value => (editor.description = value)" />
        </a-form-item>
        <a-form-item label="启用">
          <a-switch :checked="editor.enabled" checked-children="启用" un-checked-children="停用" @update:checked="value => (editor.enabled = value)" />
        </a-form-item>
        <p v-if="editor.error" class="filter-error" role="alert">{{ editor.error }}</p>
      </a-form>
    </a-modal>
  </div>
</template>

<script>
import { computed, onBeforeUnmount, reactive, ref, shallowRef, useId, watch } from 'vue'
import { useRoute } from 'vue-router'
import ConsolePageHeading from '@/components/ConsolePageHeading.vue'
import ConsolePanel from '@/components/ConsolePanel.vue'
import RechargeQuickBonusBadge from '@/components/RechargeQuickBonusBadge.vue'
import { getCurrentUserLogoutEpoch, isAdminUser, useCurrentSessionRevision, useCurrentUserDisplay } from '@/utils/currentUser'
import { formatMoneyValue } from '@/utils/moneyFormat.mjs'
// 设备上限的取值语义（0=不限）只由 helper 定义，避免本页另写一套三元。
import { buildDeviceLimitText } from '@/utils/userLevelHelpers.mjs'
import {
  BADGE_DISPLAY_MODE_AMOUNT,
  BADGE_DISPLAY_MODE_CUSTOM,
  BADGE_DISPLAY_MODE_INHERIT,
  BADGE_DISPLAY_MODE_PERCENT,
  MAX_RECHARGE_QUICK_AMOUNTS,
  MAX_RECHARGE_QUICK_AMOUNT_VALUE,
  MAX_RECHARGE_QUICK_BADGE_TEXT_LENGTH,
  buildQuickAmountItemsFromTiers,
  buildQuickAmountTooltip,
  buildRechargeQuickAmountOptions,
  defaultRechargeQuickAmountsConfig,
  formatCompactNumber,
  normalizeItemBadgeDisplayMode,
  normalizeRechargeQuickAmountsConfig,
  selectMatchedPromotionTier,
  validateRechargeQuickAmountsConfig,
} from '@/utils/rechargeQuickAmountsHelpers.mjs'
import {
  createUserLevel,
  deleteUserLevel,
  getRechargePromotionTiers,
  getUserLevels,
  previewRechargePromotionTier,
  rebuildEffectiveLevels,
  replaceRechargePromotionTiers,
  saveRechargeQuickAmounts,
  updateUserLevel,
} from '@/api/UserLevelApi'

// 普通金额仍显示两位，等级门槛与试算赠金保留服务端返回的微元。
function formatMoney(value) {
  const [whole, fraction = ''] = formatMoneyValue(value).split('.')
  return whole + '.' + fraction.padEnd(2, '0')
}

// 比例在服务端是六位小数，换算为百分数后仍需四位。
const toPercent = rate => Number((rate * 100).toFixed(4))

function formatPercent(rate) {
  return formatMoney(toPercent(rate)) + '%'
}

// request.js 会正常返回 4xx/5xx。只有状态和响应结构都符合该操作的约定才能更新表单。
function checkedData(response, validate) {
  if (response?.status !== 200) {
    const message = response?.data?.message
    const known = [400, 404, 409, 422, 503].includes(response?.status)
    throw new Error(known && typeof message === 'string' ? message : '')
  }
  if (!validate(response.data)) throw new Error('服务端返回内容不完整，请刷新核对。')
  return response.data
}

function isLevel(row) {
  return Number.isInteger(row?.id) && row.id > 0 && typeof row.name === 'string' && Number.isInteger(row.rank)
}

function isTierList(payload) {
  return ['table', 'empty', 'unavailable'].includes(payload?.source) && Array.isArray(payload.rows)
    && (payload.source !== 'table' || payload.rows.length > 0)
    && payload.rows.every(row => Number.isFinite(row?.threshold) && Number.isFinite(row.rate) && typeof row.enabled === 'boolean')
}

/**
 * 设备上限展示直接复用 userLevelHelpers.buildDeviceLimitText。
 *
 * 为什么不在模板里就地写 `deviceLimit > 0 ? … : '不限'`：
 *   设备上限的取值语义（0=不限 / 负数与脏数据=— / 未加载=—）已在 helper 里定死
 *   并被 userLevelHelpers.test.mjs 逐条钉住。两处各写一遍三元，必然出现
 *   「这里显示不限、个人使用页显示 —」这类漂移（同一个字段两个说法）。
 *   `—` 与「不限」必须可区分：前者是「没读到」，后者是「这一档真的不限」。
 */
function formatDeviceLimit(value) {
  return buildDeviceLimitText(value)
}

let tierRowSeed = 0
let quickRowSeed = 0

export default {
  name: 'UserLevelPage',
  components: { ConsolePageHeading, ConsolePanel, RechargeQuickBonusBadge },
  setup() {
    const route = useRoute()
    const prefix = 'user-level-' + useId()
    const fieldId = field => prefix + '-' + field
    const mountedPath = route.path
    const { currentUser } = useCurrentUserDisplay()

    const loading = ref(false)
    const mutating = ref(false)
    const reevaluating = ref(false)
    const rebuildCursor=ref(0), rebuildPreview=shallowRef(null), rebuildReason=ref(''), rebuildDone=ref(false)
    const savingTiers = ref(false)
    const savingQuickAmounts = ref(false)
    const levelsLoaded = ref(false)
    const tiersLoaded = ref(false)
    const hasLoaded = computed(() => levelsLoaded.value || tiersLoaded.value)
    const actionWarning = ref('')
    const actionNotice = ref('')

    const levels = ref([])
    const tierRows = ref([])
    const tierSource = ref('unavailable')

    const initialQuick = defaultRechargeQuickAmountsConfig()
    const quickShowBonusBadge = ref(initialQuick.showBonusBadge)
    const quickBadgeDisplayMode = ref(initialQuick.badgeDisplayMode)
    const quickRows = ref(initialQuick.items.map(item => ({
      uid: 'quick-' + (++quickRowSeed),
      amount: item.amount,
      showBonusBadge: item.showBonusBadge,
      badgeDisplayMode: item.badgeDisplayMode,
      customBadgeText: item.customBadgeText || '',
    })))
    const quickError = ref('')
    const quickNotice = ref('')

    const previewAmount = ref(100)
    const previewLoading = ref(false)
    const previewError = ref('')
    const previewResult = shallowRef(null)

    const emptyEditor = () => ({
      open: false, id: 0, saving: false, error: '',
      name: '', rank: 1, minRechargeTotal: 0, minConsumptionTotal: 0,
      deviceLimit: 0, description: '', enabled: true,
    })
    const editor = reactive(emptyEditor())

    let alive = true
    let generation = 0
    const mountedLogoutEpoch = getCurrentUserLogoutEpoch()
    const sessionRevision = useCurrentSessionRevision()

    const validAdmin = () => {
      const user = currentUser.value
      const id = Number(user?.id)
      return Number.isSafeInteger(id) && id > 0 && id <= 2147483647 && isAdminUser(user)
        && !['banned', 'disabled', '0'].includes(String(user?.status ?? 'enabled'))
    }
    const canManage = () => alive && route.path === mountedPath
      && getCurrentUserLogoutEpoch() === mountedLogoutEpoch && validAdmin()
    const busy = () => loading.value || mutating.value || reevaluating.value
    const canEditTiers = () => canManage() && tiersLoaded.value && tierSource.value !== 'unavailable' && !busy()
    const canEditQuickAmounts = () => canManage() && tiersLoaded.value && !busy()
    const maxQuickAmounts = MAX_RECHARGE_QUICK_AMOUNTS
    const maxQuickAmountValue = MAX_RECHARGE_QUICK_AMOUNT_VALUE
    const maxQuickBadgeTextLength = MAX_RECHARGE_QUICK_BADGE_TEXT_LENGTH
    const quickBadgeModeOptions = [
      { label: '跟随默认', value: BADGE_DISPLAY_MODE_INHERIT },
      { label: '按比例（如 赠送 50%）', value: BADGE_DISPLAY_MODE_PERCENT },
      { label: '按金额（如 赠送 10元）', value: BADGE_DISPLAY_MODE_AMOUNT },
      { label: '自定义文本', value: BADGE_DISPLAY_MODE_CUSTOM },
    ]
    const hasEnabledDraftTiers = computed(() => buildQuickAmountItemsFromTiers(tierRows.value).length > 0)
    const quickPreviewOptions = computed(() => buildRechargeQuickAmountOptions(
      {
        showBonusBadge: quickShowBonusBadge.value,
        badgeDisplayMode: quickBadgeDisplayMode.value,
        items: quickRows.value,
      },
      tierRows.value,
    ))

    function decodeQuickRow(item) {
      return {
        uid: 'quick-' + (++quickRowSeed),
        amount: Number(item?.amount ?? 0),
        showBonusBadge: item?.showBonusBadge !== false,
        badgeDisplayMode: normalizeItemBadgeDisplayMode(item?.badgeDisplayMode),
        customBadgeText: typeof item?.customBadgeText === 'string' ? item.customBadgeText.trim() : '',
      }
    }

    function applyQuickConfig(raw) {
      const normalized = normalizeRechargeQuickAmountsConfig(raw)
      quickShowBonusBadge.value = normalized.showBonusBadge
      quickBadgeDisplayMode.value = normalized.badgeDisplayMode
      quickRows.value = normalized.items.map(decodeQuickRow)
      quickError.value = ''
      quickNotice.value = ''
    }

    function describeQuickLinkage(row) {
      return selectMatchedPromotionTier(tierRows.value, row?.amount)
    }

    function updateQuickGlobal(key, value) {
      if (!canEditQuickAmounts()) return
      quickError.value = ''
      quickNotice.value = ''
      if (key === 'showBonusBadge') quickShowBonusBadge.value = Boolean(value)
      if (key === 'badgeDisplayMode') quickBadgeDisplayMode.value = value
    }

    function addQuickAmountRow() {
      if (!canEditQuickAmounts() || quickRows.value.length >= MAX_RECHARGE_QUICK_AMOUNTS) return
      quickError.value = ''
      quickNotice.value = ''
      const maxExisting = quickRows.value.reduce((max, item) => Math.max(max, Number(item.amount) || 0), 0)
      const step = maxExisting >= 100 ? 100 : 10
      const nextAmount = maxExisting > 0 ? Math.min(MAX_RECHARGE_QUICK_AMOUNT_VALUE, Number((maxExisting + step).toFixed(2))) : 10
      quickRows.value = [
        ...quickRows.value,
        decodeQuickRow({ amount: nextAmount, showBonusBadge: true, badgeDisplayMode: BADGE_DISPLAY_MODE_INHERIT }),
      ]
    }

    function removeQuickAmountRow(row) {
      if (!canEditQuickAmounts()) return
      quickError.value = ''
      quickNotice.value = ''
      quickRows.value = quickRows.value.filter(item => item.uid !== row.uid)
    }

    function moveQuickAmountRow(index, delta) {
      if (!canEditQuickAmounts()) return
      const target = index + delta
      if (index < 0 || target < 0 || index >= quickRows.value.length || target >= quickRows.value.length) return
      quickError.value = ''
      quickNotice.value = ''
      const next = quickRows.value.slice()
      const [moved] = next.splice(index, 1)
      next.splice(target, 0, moved)
      quickRows.value = next
    }

    function updateQuickAmountRow(row, key, value) {
      if (!canEditQuickAmounts()) return
      quickError.value = ''
      quickNotice.value = ''
      quickRows.value = quickRows.value.map(item => (item.uid === row.uid ? { ...item, [key]: value } : item))
    }

    function fillQuickAmountsFromTiers() {
      if (!canEditQuickAmounts()) return
      quickError.value = ''
      quickNotice.value = ''
      const synced = buildQuickAmountItemsFromTiers(tierRows.value, quickRows.value)
      if (!synced.length) {
        quickError.value = '当前上方没有启用的有效赠送档位，请先添加并启用档位。'
        return
      }
      quickRows.value = synced.map(decodeQuickRow)
      quickNotice.value = '已按当前启用赠送档位填充快捷金额，确认效果后请点击「保存快捷金额」。'
    }

    function resetQuickAmountsDefault() {
      if (!canEditQuickAmounts()) return
      const defaults = defaultRechargeQuickAmountsConfig()
      quickShowBonusBadge.value = defaults.showBonusBadge
      quickBadgeDisplayMode.value = defaults.badgeDisplayMode
      quickRows.value = defaults.items.map(decodeQuickRow)
      quickError.value = ''
      quickNotice.value = '已恢复默认 6 档快捷金额（尚未保存，请点击「保存快捷金额」生效）。'
    }

    async function saveQuickAmounts() {
      if (!canEditQuickAmounts()) return
      quickError.value = ''
      quickNotice.value = ''
      const check = validateRechargeQuickAmountsConfig({
        showBonusBadge: quickShowBonusBadge.value,
        badgeDisplayMode: quickBadgeDisplayMode.value,
        items: quickRows.value,
      })
      if (!check.valid) {
        quickError.value = check.message
        return
      }
      const current = captureOwner()
      savingQuickAmounts.value = true
      mutating.value = true
      actionNotice.value = actionWarning.value = ''
      try {
        const res = await saveRechargeQuickAmounts(check.payload)
        if (!current()) return
        const body = checkedData(res, data => Boolean(data?.config) && Array.isArray(data.config.items))
        applyQuickConfig(body.config)
        actionNotice.value = body.config.items.length
          ? '快捷金额与赠送标签已保存，已在「账户余额与充值」生效'
          : '快捷金额已清空，充值页不再显示快捷金额按钮'
      } catch (error) {
        if (current()) quickError.value = readErrorMessage(error, '保存快捷金额失败')
      } finally {
        if (current()) savingQuickAmounts.value = mutating.value = false
      }
    }
    const captureOwner = () => {
      const owner = generation
      return () => owner === generation && canManage()
    }

    const levelColumns = [
      { title: '名称', dataIndex: 'name', key: 'name' },
      { title: '排序号', key: 'rank', width: 90 },
      { title: '有效充值门槛', key: 'recharge', width: 140 },
      { title: '有效消费门槛', key: 'consumption', width: 140 },
      { title: '设备上限', key: 'deviceLimit', width: 150 },
      { title: '状态', key: 'enabled', width: 90 },
      { title: '备注', dataIndex: 'description', key: 'description' },
      { title: '操作', key: 'actions', width: 150 },
    ]

    const tierColumns = [
      { title: '门槛（元）', key: 'threshold', width: 180 },
      { title: '赠送比例', key: 'rate', width: 180 },
      { title: '状态', key: 'enabled', width: 120 },
      { title: '说明', key: 'preview' },
      { title: '操作', key: 'actions', width: 100 },
    ]

    function previewText(row) {
      const threshold = Number(row.threshold)
      if (!Number.isFinite(threshold) || threshold <= 0) return '门槛必须为正'
      return `充满 ¥${formatMoney(threshold)} 按 ${formatMoney(row.ratePercent)}% 赠送`
    }

    function decodeTierRow(row) {
      return {
        uid: 'tier-' + (++tierRowSeed),
        threshold: Number(row?.threshold ?? 0),
        // 后端是 0.10 = 10%，界面上按百分数编辑更直观（管理员不会把 10% 填成 0.1）。
        ratePercent: toPercent(row.rate),
        enabled: row?.enabled !== false,
        sortOrder: Number(row?.sortOrder ?? 0),
      }
    }

    function encodeTierRow(row) {
      return {
        threshold: Number(row.threshold ?? 0),
        rate: Number(((Number(row.ratePercent ?? 0)) / 100).toFixed(6)),
        enabled: row.enabled !== false,
        sortOrder: Number(row.sortOrder ?? 0),
      }
    }

    async function load(levelsOnly = false) {
      if (!canManage() || loading.value || (!levelsOnly && busy())) return
      const current = captureOwner()
      loading.value = true
      actionWarning.value = ''
      if (!levelsOnly) actionNotice.value = ''
      try {
        const [levelSettled, tierSettled] = await Promise.allSettled([
          getUserLevels(),
          levelsOnly ? Promise.resolve(null) : getRechargePromotionTiers(),
        ])
        if (!current()) return
        const warnings = []
        if (levelSettled.status === 'fulfilled') {
          try {
            const list = checkedData(levelSettled.value, body => Array.isArray(body?.data) && body.data.every(isLevel))
            levels.value = list.data
            levelsLoaded.value = true
          } catch (error) {
            warnings.push(readErrorMessage(error, levelsOnly ? '刷新等级失败' : '加载等级失败'))
          }
        } else {
          warnings.push(readErrorMessage(levelSettled.reason, levelsOnly ? '刷新等级失败' : '加载等级失败'))
        }
        // 保存等级只刷新等级列表，避免覆盖尚未保存的充值档位与快捷金额。
        if (!levelsOnly) {
          if (tierSettled.status === 'fulfilled') {
            try {
              const tiers = checkedData(tierSettled.value, isTierList)
              tierSource.value = tiers.source
              tierRows.value = tiers.rows.map(decodeTierRow)
              if (tiers.quickAmounts && typeof tiers.quickAmounts === 'object') {
                applyQuickConfig(tiers.quickAmounts)
              }
              tiersLoaded.value = true
            } catch (error) {
              warnings.push(readErrorMessage(error, '加载充值档位失败'))
            }
          } else {
            warnings.push(readErrorMessage(tierSettled.reason, '加载充值档位失败'))
          }
        }
        if (warnings.length) actionWarning.value = warnings.join('；')
      } catch (error) {
        if (current()) actionWarning.value = readErrorMessage(error, levelsOnly ? '刷新等级失败' : '加载等级与档位失败')
      } finally {
        if (current()) loading.value = false
      }
    }

    function readErrorMessage(error, fallback) {
      if (typeof error?.message === 'string' && error.message.trim()) return error.message
      return fallback
    }

    function openCreate() {
      if (!canManage() || busy() || !levelsLoaded.value) return
      // 新等级的排序号默认排在现有最高级之后（管理员最常做的就是这个）。
      const maxRank = levels.value.reduce((max, level) => Math.max(max, Number(level.rank) || 0), 0)
      Object.assign(editor, emptyEditor(), { open: true, rank: maxRank + 1 })
    }

    function openEdit(record) {
      if (!canManage() || busy() || !levels.value.includes(record)) return
      editor.open = true
      editor.id = Number(record.id)
      editor.error = ''
      editor.name = String(record.name ?? '')
      editor.rank = Number(record.rank ?? 1)
      editor.minRechargeTotal = Number(record.minRechargeTotal ?? 0)
      editor.minConsumptionTotal = Number(record.minConsumptionTotal ?? 0)
      editor.deviceLimit = Number(record.deviceLimit ?? 0)
      editor.description = String(record.description ?? '')
      editor.enabled = record.enabled !== false
    }

    function closeEditor() {
      if (editor.saving) return
      editor.open = false
    }

    async function submitEditor() {
      if (!canManage() || !editor.open || busy()) return
      if (!String(editor.name).trim()) {
        editor.error = '等级名称不能为空'
        return
      }
      const current = captureOwner()
      editor.saving = true
      editor.error = ''
      mutating.value = true
      actionNotice.value = actionWarning.value = ''
      try {
        const payload = {
          name: editor.name,
          rank: Number(editor.rank),
          minRechargeTotal: Number(editor.minRechargeTotal ?? 0),
          minConsumptionTotal: Number(editor.minConsumptionTotal ?? 0),
          deviceLimit: Number(editor.deviceLimit ?? 0),
          description: editor.description,
          enabled: Boolean(editor.enabled),
        }
        const id = editor.id
        const result = await (id > 0 ? updateUserLevel(id, payload) : createUserLevel(payload))
        if (!current()) return
        checkedData(result, body => isLevel(body?.data) && (!id || body.data.id === id))
        editor.open = false
        actionNotice.value = id > 0 ? '等级已保存' : '等级已新增'
        await load(true)
      } catch (error) {
        // 冲突类错误（排序号被占用）必须留在弹窗里显示：关掉弹窗等于让管理员
        // 丢掉刚填的整张表单重来。
        if (current()) editor.error = readErrorMessage(error, '保存等级失败')
      } finally {
        if (current()) editor.saving = mutating.value = false
      }
    }

    async function removeLevel(record) {
      if (!canManage() || busy() || !levels.value.includes(record)) return
      const current = captureOwner()
      mutating.value = true
      actionNotice.value = actionWarning.value = ''
      try {
        const result = await deleteUserLevel(record.id)
        if (!current()) return
        checkedData(result, body => body === null || body === undefined || (typeof body === 'object' && !Array.isArray(body)))
        actionNotice.value = `等级「${record.name}」已删除`
        await load(true)
      } catch (error) {
        if (current()) actionWarning.value = readErrorMessage(error, '删除等级失败')
      } finally {
        if (current()) mutating.value = false
      }
    }

    function restartRebuild() {
      rebuildCursor.value = 0
      rebuildPreview.value = null
      rebuildDone.value = false
      rebuildReason.value = ''
    }

    async function runReevaluate(apply = false) {
      if (!canManage() || busy() || !levelsLoaded.value || rebuildDone.value) return
      if (apply && (!rebuildPreview.value?.examined || !rebuildReason.value.trim())) return
      const current = captureOwner()
      reevaluating.value = true
      actionNotice.value = actionWarning.value = ''
      try {
        const res = await rebuildEffectiveLevels({
          afterId: rebuildCursor.value, limit: 100,
          applyDigest: apply ? rebuildPreview.value.digest : '', reason: apply ? rebuildReason.value : '',
        })
        if (!current()) return
        const { data: result } = checkedData(res, body => {
          const data = body?.data
          return typeof data?.digest === 'string' && data.digest.length > 0 && typeof data.hasMore === 'boolean'
            && [data.nextId, data.examined, data.changed, data.skipped].every(n => Number.isSafeInteger(n) && n >= 0)
            && (!apply || (Number.isSafeInteger(data.auditId) && data.auditId > 0))
        })
        if (apply) {
          rebuildCursor.value = result.nextId
          rebuildDone.value = !result.hasMore
          rebuildPreview.value = null
          rebuildReason.value = ''
          actionNotice.value = `已记录重评 #${result.auditId}，本批已变更 ${result.changed} 人，跳过 ${result.skipped} 人。`
        } else {
          rebuildPreview.value = result
          rebuildDone.value = result.examined === 0
          actionNotice.value = '预览未修改数据。'
        }
      } catch (error) {
        if (!current()) return
        rebuildPreview.value = null
        actionWarning.value = readErrorMessage(error, '重评失败，请重新预览')
      } finally {
        if (current()) reevaluating.value = false
      }
    }

    function addTierRow() {
      if (!canEditTiers()) return
      tierRows.value = [...tierRows.value, decodeTierRow({ threshold: 0, rate: 0 })]
    }

    function removeTierRow(row) {
      if (!canEditTiers()) return
      tierRows.value = tierRows.value.filter(item => item.uid !== row.uid)
    }

    function updateTierRow(row, key, value) {
      if (!canEditTiers()) return
      tierRows.value = tierRows.value.map(item => (item.uid === row.uid ? { ...item, [key]: value } : item))
    }

    async function saveTiers() {
      if (!canEditTiers()) return
      const current = captureOwner()
      savingTiers.value = true
      mutating.value = true
      actionNotice.value = actionWarning.value = ''
      try {
        const submitted = tierRows.value.map(encodeTierRow)
        const res = await replaceRechargePromotionTiers(submitted)
        if (!current()) return
        // 后端可合并重复档位。只有明确提交空表且回执也为空，才能确认清空。
        const payload = checkedData(res, body => isTierList(body) && body.source !== 'unavailable'
          && (body.rows.length === 0) === (submitted.length === 0))
        tierSource.value = payload.source
        tierRows.value = payload.rows.map(decodeTierRow)
        if (!payload.rows.length) actionNotice.value = '档位表已清空，充值赠送已停止'
        else actionNotice.value = payload.source === 'table' ? '档位已保存，此后按表发放' : '档位已保存，当前没有可用赠送档位'
      } catch (error) {
        // 「同门槛不同比例」的冲突文案带具体门槛与两个比例，必须原样展示。
        if (current()) actionWarning.value = readErrorMessage(error, '保存档位失败')
      } finally {
        if (current()) savingTiers.value = mutating.value = false
      }
    }

    let previewVersion = 0
    watch([previewAmount, tierRows], () => {
      previewVersion++
      previewResult.value = null
      previewError.value = ''
      previewLoading.value = false
    }, { flush: 'sync' })

    async function runTierPreview() {
      if (!canEditTiers() || previewLoading.value) return
      const owner = captureOwner()
      const ticket = ++previewVersion
      const current = () => owner() && ticket === previewVersion
      previewLoading.value = true
      previewError.value = ''
      try {
        const res = await previewRechargePromotionTier(Number(previewAmount.value), tierRows.value.map(encodeTierRow))
        if (!current()) return
        previewResult.value = checkedData(res, data => typeof data?.matched === 'boolean'
          && [data.threshold, data.rate, data.gift].every(Number.isFinite))
      } catch (error) {
        if (!current()) return
        previewResult.value = null
        previewError.value = readErrorMessage(error, '试算失败')
      } finally {
        if (current()) previewLoading.value = false
      }
    }

    watch([() => currentUser.value?.id, canManage, sessionRevision], () => {
      generation++
      loading.value = mutating.value = savingTiers.value = savingQuickAmounts.value = reevaluating.value = false
      actionNotice.value = actionWarning.value = ''
      levelsLoaded.value = false
      tiersLoaded.value = false
      levels.value = []
      tierRows.value = []
      tierSource.value = 'unavailable'
      applyQuickConfig(null)
      previewAmount.value = 100
      Object.assign(editor, emptyEditor())
      restartRebuild()
      if (canManage()) void load()
    }, { immediate: true, flush: 'sync' })
    onBeforeUnmount(() => { alive = false })

    return {
      rebuildPreview, rebuildReason, rebuildDone, restartRebuild, loading, mutating, reevaluating, savingTiers, savingQuickAmounts, levelsLoaded, tiersLoaded, hasLoaded,
      actionWarning, actionNotice,
      levels, tierRows, tierSource,
      quickShowBonusBadge, quickBadgeDisplayMode, quickRows, quickError, quickNotice,
      quickBadgeModeOptions, quickPreviewOptions, hasEnabledDraftTiers,
      maxQuickAmounts, maxQuickAmountValue, maxQuickBadgeTextLength,
      previewAmount, previewLoading, previewError, previewResult,
      editor,
      levelColumns, tierColumns,
      canManage, canEditTiers, canEditQuickAmounts, busy, fieldId, load,
      openCreate, openEdit, closeEditor, submitEditor, removeLevel, runReevaluate,
      addTierRow, removeTierRow, updateTierRow, saveTiers, runTierPreview,
      updateQuickGlobal, addQuickAmountRow, removeQuickAmountRow, moveQuickAmountRow, updateQuickAmountRow,
      fillQuickAmountsFromTiers, resetQuickAmountsDefault, saveQuickAmounts,
      describeQuickLinkage, buildQuickAmountTooltip, formatCompactNumber,
      previewText, formatMoney, formatPercent, formatDeviceLimit,
    }
  },
}
</script>

<style scoped>
.page-alert { margin-bottom: 12px; }
.tier-source-alert { margin-bottom: 12px; }
.tier-preview { color: var(--console-muted); }
.tier-preview-box { margin-top: 16px; padding-top: 16px; border-top: 1px solid var(--console-border); }
.tier-preview-box :deep(.ant-form-inline) { gap: 12px; }
.tier-preview-box :deep(.ant-form-item) { min-width: 0; max-width: 100%; margin: 0; }
.tier-preview-box :deep(.ant-input-number) { width: 10rem; }
.user-level-page :deep(.ant-input-number-group-wrapper),
.level-form :deep(.ant-input-number) { width: 100%; font-variant-numeric: tabular-nums; }
@media (max-width: 575px) {
  .tier-preview-box :deep(.ant-form-item), .tier-preview-box :deep(.ant-btn) { width: 100%; }
}
.preview-result { margin: 8px 0 0; color: var(--console-text); }
.filter-error { margin: 8px 0 0; color: var(--console-danger); }
.level-form { max-width: 100%; }
.quick-global-bar { display: flex; flex-wrap: wrap; align-items: center; gap: 14px 24px; margin-bottom: 14px; padding: 12px 14px; border-radius: 10px; background: var(--console-subtle); border: 1px solid var(--console-border); }
.quick-global-item { display: inline-flex; flex-wrap: wrap; align-items: center; gap: 10px; }
.quick-global-label { font-size: 13px; font-weight: 600; color: var(--console-text); }
.quick-feedback { margin-bottom: 12px; }
.quick-notice { margin: 0 0 12px; color: var(--console-success); font-size: 13px; }
.quick-editor-list { display: grid; gap: 8px; }
.quick-editor-head,
.quick-editor-row { display: grid; grid-template-columns: 112px 152px minmax(170px, 1fr) 92px minmax(190px, 230px) 72px; align-items: center; gap: 10px; }
.quick-editor-head { padding: 8px 12px; border-radius: 8px; background: var(--table-header, var(--console-subtle)); color: var(--console-muted); font-size: 12px; font-weight: 600; }
.quick-editor-row { padding: 10px 12px; border-radius: 8px; border: 1px solid var(--console-border); background: var(--console-surface); }
.quick-badge-mode-cell { display: grid; gap: 6px; min-width: 0; }
.quick-order-actions { display: inline-flex; gap: 6px; }
.quick-linkage-cell { display: flex; flex-wrap: wrap; align-items: center; gap: 6px; min-width: 0; }
.quick-linkage-gift { color: var(--console-success); font-size: 12px; font-weight: 600; font-variant-numeric: tabular-nums; }
.quick-empty-hint { padding: 16px; border-radius: 8px; border: 1px dashed var(--console-border); color: var(--console-muted); text-align: center; font-size: 13px; }
.quick-preview-box { margin-top: 16px; padding: 16px; border-radius: 10px; border: 1px solid var(--console-border); background: var(--console-subtle); }
.quick-preview-header { display: flex; flex-wrap: wrap; align-items: baseline; justify-content: space-between; gap: 6px 12px; margin-bottom: 12px; }
.quick-preview-title { font-size: 13px; font-weight: 600; color: var(--console-text); }
.quick-preview-sub { font-size: 12px; color: var(--console-muted); }
.recharge-quick-amounts { display: flex; flex-wrap: wrap; gap: 18px 18px; padding-top: 12px; }
.recharge-quick-amount { position: relative; overflow: visible; min-width: 98px; height: 42px; padding: 0 18px; font-weight: 600; font-variant-numeric: tabular-nums; }
.recharge-quick-amount--has-badge { padding-inline: 20px; }
.recharge-quick-amount__value { position: relative; z-index: 1; }
@media (max-width: 920px) {
  .quick-editor-head { display: none; }
  .quick-editor-row { grid-template-columns: 1fr 1fr; }
}
@media (max-width: 575px) {
  .quick-editor-row { grid-template-columns: 1fr; }
}
</style>
