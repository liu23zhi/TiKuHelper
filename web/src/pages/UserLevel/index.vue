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
          <a-button type="primary" :disabled="!hasLoaded || busy()" @click="openCreate">新增等级</a-button>
          <a-button :loading="reevaluating" :disabled="!hasLoaded || busy() || rebuildDone" @click="runReevaluate(false)">预览本批等级重评</a-button>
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
            <a-empty v-if="hasLoaded && !loading && levels.length === 0" description="还没有等级。新增一个「基础会员」（排序号 1、两个门槛都填 0）作为兜底级。" />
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
          v-if="hasLoaded && tierSource === 'unavailable'"
          type="warning"
          show-icon
          class="tier-source-alert"
          message="充值赠送档位配置当前不可用，系统不会发放赠金。请确认服务端已完成数据库迁移后再配置档位。"
        />
        <a-alert
          v-else-if="tierSource === 'empty'"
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
            <a-empty v-if="hasLoaded && tierSource !== 'unavailable' && tierRows.length === 0" description="没有配置任何档位，保存后不会发放充值赠送。" />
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
import { onBeforeUnmount, reactive, ref, shallowRef, useId, watch } from 'vue'
import { useRoute } from 'vue-router'
import ConsolePageHeading from '@/components/ConsolePageHeading.vue'
import ConsolePanel from '@/components/ConsolePanel.vue'
import { getCurrentUserLogoutEpoch, isAdminUser, useCurrentSessionRevision, useCurrentUserDisplay } from '@/utils/currentUser'
import { formatMoneyValue } from '@/utils/moneyFormat.mjs'
// 设备上限的取值语义（0=不限）只由 helper 定义，避免本页另写一套三元。
import { buildDeviceLimitText } from '@/utils/userLevelHelpers.mjs'
import {
  createUserLevel,
  deleteUserLevel,
  getRechargePromotionTiers,
  getUserLevels,
  previewRechargePromotionTier,
  rebuildEffectiveLevels,
  replaceRechargePromotionTiers,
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

export default {
  name: 'UserLevelPage',
  components: { ConsolePageHeading, ConsolePanel },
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
    const hasLoaded = ref(false)
    const actionWarning = ref('')
    const actionNotice = ref('')

    const levels = ref([])
    const tierRows = ref([])
    const tierSource = ref('unavailable')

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
    const canEditTiers = () => canManage() && hasLoaded.value && tierSource.value !== 'unavailable' && !busy()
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
        const [levelRes, tierRes] = await Promise.all([getUserLevels(), levelsOnly ? null : getRechargePromotionTiers()])
        if (!current()) return
        const list = checkedData(levelRes, body => Array.isArray(body?.data) && body.data.every(isLevel))
        // 保存等级只刷新等级列表，避免覆盖尚未保存的充值档位。
        if (!levelsOnly) {
          const tiers = checkedData(tierRes, isTierList)
          tierSource.value = tiers.source
          tierRows.value = tiers.rows.map(decodeTierRow)
        }
        levels.value = list.data
        hasLoaded.value = true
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
      if (!canManage() || busy() || !hasLoaded.value) return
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
        checkedData(result, body => body?.message === '已删除')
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
      if (!canManage() || busy() || !hasLoaded.value || rebuildDone.value) return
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
      loading.value = mutating.value = savingTiers.value = reevaluating.value = false
      actionNotice.value = actionWarning.value = ''
      hasLoaded.value = false
      levels.value = []
      tierRows.value = []
      tierSource.value = 'unavailable'
      previewAmount.value = 100
      Object.assign(editor, emptyEditor())
      restartRebuild()
      if (canManage()) void load()
    }, { immediate: true, flush: 'sync' })
    onBeforeUnmount(() => { alive = false })

    return {
      rebuildPreview, rebuildReason, rebuildDone, restartRebuild, loading, mutating, reevaluating, savingTiers, hasLoaded,
      actionWarning, actionNotice,
      levels, tierRows, tierSource,
      previewAmount, previewLoading, previewError, previewResult,
      editor,
      levelColumns, tierColumns,
      canManage, canEditTiers, busy, fieldId, load,
      openCreate, openEdit, closeEditor, submitEditor, removeLevel, runReevaluate,
      addTierRow, removeTierRow, updateTierRow, saveTiers, runTierPreview,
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
</style>
