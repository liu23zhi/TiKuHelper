<template>
  <section class="portrait-account-header" aria-label="用户账户与状态概览">
    <div class="portrait-hero">
      <div class="portrait-hero__identity">
        <strong class="portrait-hero__name">{{ formatAdminUserIdentity(base.username, base.userId) }}</strong>
        <a-tag :color="base.role === 'admin' ? 'purple' : 'blue'">
          {{ base.role === 'admin' ? '管理员' : '普通用户' }}
        </a-tag>
        <a-tag :color="statusMeta.color">{{ statusMeta.text }}</a-tag>
        <a-tag v-if="base.banned && effectiveStatus !== 'banned'" color="red">已封禁</a-tag>
        <a-tag v-if="base.archived" color="orange">已归档</a-tag>
        <a-tag v-if="base.levelName" color="geekblue">{{ base.levelName }}<template v-if="base.levelRank > 0">（Lv.{{ base.levelRank }}）</template></a-tag>
      </div>

      <div v-if="hasRouter" class="portrait-hero__actions">
        <a-button size="small" :danger="Boolean(base.banned)" @click="go('/user-bans', { userId: base.userId })">账号封禁</a-button>
        <a-button v-if="base.archived" size="small" @click="go('/archived-users', { keyword: base.username || String(base.userId) })">归档管理</a-button>
        <a-button v-else size="small" @click="go('/userlist', { keyword: base.username || String(base.userId) })">用户管理</a-button>
        <a-button size="small" @click="go('/billing-admin', { userId: base.userId })">账单明细</a-button>
        <a-button size="small" @click="go('/recharge-orders', { userId: base.userId })">充值记录</a-button>
        <a-button size="small" @click="go('/device-admin', { userId: base.userId })">设备管理</a-button>
        <a-button size="small" @click="go('/extension-logs', { userId: base.userId })">诊断日志</a-button>
        <a-button size="small" @click="go('/loglist', { userId: base.userId })">操作日志</a-button>
        <a-button size="small" @click="go('/referral-rebates', { userId: base.userId })">赠送与返佣</a-button>
      </div>
    </div>

    <a-alert
      v-if="base.banned"
      type="error"
      show-icon
      class="portrait-status-alert"
      :message="banBannerTitle"
      :description="banBannerDescription"
    />
    <a-alert
      v-else-if="base.banHistoryCount > 0"
      type="info"
      show-icon
      class="portrait-status-alert"
      :message="`当前未封禁，历史共有 ${base.banHistoryCount} 条封禁记录（已到期或已解封）。`"
    />

    <a-alert
      v-if="base.archived"
      type="warning"
      show-icon
      class="portrait-status-alert"
      :message="`该账号已归档（原因：${archivedReasonText}）`"
      :description="`归档时间：${formatTime(base.archivedAt)} · 操作人：${archivedByText}`"
    />

    <a-descriptions :column="{ xs: 1, sm: 2, lg: 3 }" bordered size="small" class="portrait-summary">
      <a-descriptions-item label="用户">{{ formatAdminUserIdentity(base.username, base.userId) }}</a-descriptions-item>
      <a-descriptions-item label="昵称">{{ base.nickname || '—' }}</a-descriptions-item>
      <a-descriptions-item label="角色与状态">
        {{ base.role === 'admin' ? '管理员' : '普通用户' }} · {{ statusMeta.text }}<template v-if="base.banned && effectiveStatus !== 'banned'"> · 已封禁</template><template v-if="base.archived"> · 已归档</template>
      </a-descriptions-item>
      <a-descriptions-item label="可用总余额">¥ {{ formatMoneyValue(totalBalance) }}</a-descriptions-item>
      <a-descriptions-item label="充值本金">¥ {{ formatMoneyValue(base.balance) }}</a-descriptions-item>
      <a-descriptions-item label="赠送余额">¥ {{ formatMoneyValue(base.giftBalance) }}</a-descriptions-item>
      <a-descriptions-item label="托管冻结余额">¥ {{ formatMoneyValue(base.scriptEscrowBalance || 0) }}</a-descriptions-item>
      <a-descriptions-item label="等级与设备槽位">
        {{ base.levelName || '无等级' }} · 在线 {{ base.activeDeviceCount ?? 0 }} / {{ deviceLimitText }}<template v-if="base.userBlockedDeviceCount > 0">（自拉黑 {{ base.userBlockedDeviceCount }} 台）</template>
      </a-descriptions-item>
      <a-descriptions-item label="注册来源">{{ buildRegisterSourceLabel(base.registerSource) }}</a-descriptions-item>
      <template v-if="base.ledger">
        <a-descriptions-item label="当前有效充值">¥ {{ formatMoneyValue(base.ledger.exact?.recharge ?? base.ledger.rechargeTotal) }}</a-descriptions-item>
        <a-descriptions-item label="历史累计到账本金">¥ {{ formatMoneyValue(base.ledger.exact?.historicalRecharge ?? base.ledger.historicalRecharge) }}</a-descriptions-item>
        <a-descriptions-item label="当前有效消费">¥ {{ formatMoneyValue(base.ledger.exact?.consumption ?? base.ledger.consumptionTotal) }}</a-descriptions-item>
        <a-descriptions-item label="历史累计支出">¥ {{ formatMoneyValue(base.ledger.exact?.historicalConsumption ?? base.ledger.historicalConsumption) }}</a-descriptions-item>
        <a-descriptions-item v-if="base.ledger.issues" label="历史待核">
          有效额尚待完整核对<span v-if="base.ledger.refundEstimateUpper">；未证实退款上界 ¥ {{ formatMoneyValue(base.ledger.exact?.refundEstimateUpper ?? base.ledger.refundEstimateUpper) }}（非实退）</span>
        </a-descriptions-item>
      </template>
      <a-descriptions-item label="手机号（脱敏）">{{ base.phoneMasked || '未绑定' }}</a-descriptions-item>
      <a-descriptions-item label="微信绑定">{{ base.wechatBound ? (base.wechatMasked || '已绑定') : '未绑定' }}</a-descriptions-item>
      <a-descriptions-item label="绑定历史">
        <template v-if="base.bindingStats">活跃 {{ base.bindingStats.active }} · 已释放 {{ base.bindingStats.released }} · 已作废 {{ base.bindingStats.voided }}</template>
        <template v-else>—</template>
      </a-descriptions-item>
      <a-descriptions-item label="邀请人">
        <template v-if="base.invitedByUserId > 0">{{ formatAdminUserIdentity(base.invitedByUsername, base.invitedByUserId) }}</template>
        <template v-else>无</template>
      </a-descriptions-item>
      <a-descriptions-item label="邀请码 / 已邀人数">{{ base.inviteCode || '未生成' }} / {{ base.invitedCount ?? 0 }} 人</a-descriptions-item>
      <a-descriptions-item label="注册时间">{{ formatTime(base.createdAt) }}</a-descriptions-item>
      <a-descriptions-item label="上次登录">{{ formatTime(base.lastLoginAt) }}</a-descriptions-item>
      <a-descriptions-item label="注册 IP 与地区">{{ formatIpRegion(base.registerIp, base.registerRegion) }}</a-descriptions-item>
      <a-descriptions-item label="最近登录 IP 与地区">{{ formatIpRegion(base.lastLoginIp, base.lastLoginRegion) }}</a-descriptions-item>
    </a-descriptions>

    <div v-if="recentBans.length" class="portrait-ban-history">
      <h3>最近封禁记录（共 {{ base.banHistoryCount }} 条）</h3>
      <div class="portrait-table-scroll">
        <table class="portrait-table">
          <thead>
            <tr>
              <th scope="col">状态</th>
              <th scope="col">封禁原因</th>
              <th scope="col">生效时间</th>
              <th scope="col">到期时间</th>
              <th scope="col">操作人</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="ban in recentBans" :key="ban.id">
              <td><a-tag :color="ban.active ? 'red' : 'default'">{{ ban.active ? '生效中' : '已解除/过期' }}</a-tag></td>
              <td>{{ ban.reason || '—' }}</td>
              <td>{{ formatTime(ban.bannedAt) }}</td>
              <td>{{ ban.expiresAt ? formatTime(ban.expiresAt) : '永久' }}</td>
              <td>{{ ban.bannedBy > 0 ? formatAdminUserIdentity(ban.bannedByUsername, ban.bannedBy) : '系统' }}</td>
            </tr>
          </tbody>
        </table>
      </div>
    </div>
  </section>
</template>

<script>
import { computed, defineComponent, inject } from 'vue'
import { routerKey } from 'vue-router'
import { formatAdminUserIdentity } from '@/utils/adminUserIdentity.mjs'
import { formatMoneyValue } from '@/utils/moneyFormat.mjs'
import { buildRegisterSourceLabel } from '@/utils/userPortalHelpers.mjs'
import {
  formatPortraitTimestamp,
  portraitArchivedReasonText,
  portraitUserStatusMeta,
} from '@/utils/portraitCharts.mjs'

export default defineComponent({
  name: 'PortraitAccountHeader',
  props: {
    base: { type: Object, required: true },
    embedded: { type: Boolean, default: false },
  },
  emits: ['back-overview'],
  setup(props) {
    const router = inject(routerKey, null)
    const hasRouter = computed(() => Boolean(router && typeof router.push === 'function'))
    const effectiveStatus = computed(() => String(props.base?.effectiveStatus || props.base?.status || 'enabled').trim().toLowerCase())
    const statusMeta = computed(() => portraitUserStatusMeta(effectiveStatus.value))
    const totalBalance = computed(() => {
      if (props.base?.totalBalance !== undefined && props.base?.totalBalance !== null) return props.base.totalBalance
      return Number(props.base?.balance || 0) + Number(props.base?.giftBalance || 0)
    })
    const deviceLimitText = computed(() => {
      const limit = Number(props.base?.deviceLimit ?? 0)
      if (limit < 0) return '已禁用设备绑定'
      if (limit > 0) return `${limit} 台`
      return '不限'
    })
    const banBannerTitle = computed(() => {
      if (props.base?.banSource === 'legacy_status') {
        return '当前处于封禁中（历史状态封禁，无独立 user_bans 记录）'
      }
      const expires = props.base?.activeBan?.expiresAt ? formatPortraitTimestamp(props.base.activeBan.expiresAt) : '永久封禁'
      return `当前处于封禁中 · 到期：${expires}`
    })
    const banBannerDescription = computed(() => {
      if (props.base?.banSource === 'legacy_status') {
        return `账号原始状态为 banned，无封禁明细行；历史封禁记录 ${props.base?.banHistoryCount ?? 0} 条。如需解封可前往「账号封禁」或「用户管理」操作。`
      }
      const ban = props.base?.activeBan
      const reason = ban?.reason || '未填写'
      const operator = ban?.bannedBy > 0 ? formatAdminUserIdentity(ban.bannedByUsername, ban.bannedBy) : '系统'
      const since = formatPortraitTimestamp(ban?.bannedAt)
      return `原因：${reason} · 操作人：${operator} · 生效时间：${since} · 历史累计 ${props.base?.banHistoryCount ?? 0} 条封禁记录`
    })
    const archivedReasonText = computed(() => portraitArchivedReasonText(props.base?.archivedReason))
    const archivedByText = computed(() => (
      props.base?.archivedByUserId > 0
        ? formatAdminUserIdentity(props.base.archivedByUsername, props.base.archivedByUserId)
        : '—'
    ))
    const recentBans = computed(() => (Array.isArray(props.base?.recentBans) ? props.base.recentBans : []))

    const formatTime = value => formatPortraitTimestamp(value, '未记录')
    const formatIpRegion = (ip, region) => {
      const cleanIp = String(ip ?? '').trim()
      const cleanRegion = String(region ?? '').trim()
      if (cleanIp && cleanRegion) return `${cleanIp}（${cleanRegion}）`
      if (cleanIp) return `${cleanIp}（未知地区）`
      return cleanRegion || '未记录'
    }
    const go = (path, query) => {
      if (router && typeof router.push === 'function') {
        Promise.resolve(router.push({ path, query })).catch(() => {})
      }
    }

    return {
      hasRouter,
      effectiveStatus,
      statusMeta,
      totalBalance,
      deviceLimitText,
      banBannerTitle,
      banBannerDescription,
      archivedReasonText,
      archivedByText,
      recentBans,
      formatAdminUserIdentity,
      formatMoneyValue,
      buildRegisterSourceLabel,
      formatTime,
      formatIpRegion,
      go,
    }
  },
})
</script>

<style scoped>
.portrait-account-header {
  display: flex;
  flex-direction: column;
  gap: 12px;
  margin-bottom: var(--g-auto, 16px);
}
.portrait-hero {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 10px 16px;
  padding: 14px 16px;
  border: 1px solid var(--border);
  border-radius: 10px;
  background: var(--surface);
}
.portrait-hero__identity {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
.portrait-hero__name {
  font-size: 16px;
  color: var(--text);
}
.portrait-hero__actions {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}
.portrait-status-alert { margin: 0; }
.portrait-summary { margin-bottom: 0; }
.portrait-ban-history h3 {
  margin: 4px 0 8px;
  font-size: 14px;
  font-weight: 600;
  color: var(--text);
}
.portrait-table-scroll { max-height: 220px; overflow: auto; }
.portrait-table {
  width: 100%;
  border-collapse: collapse;
  font-size: 13px;
}
.portrait-table th,
.portrait-table td {
  padding: 7px 10px;
  border-bottom: 1px solid var(--border);
  text-align: left;
  overflow-wrap: anywhere;
}
.portrait-table th { color: var(--text-muted); font-weight: 500; }
</style>
