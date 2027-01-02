<template>
  <section v-if="hasAnyDomain" class="portrait-section portrait-domains" aria-labelledby="portrait-domains-title">
    <div class="portrait-section__heading">
      <h2 id="portrait-domains-title">{{ isSingleUser ? '业务域全景明细' : '全站业务域概览' }}</h2>
      <p>覆盖 CH552 辅助设备、脚本托管与远程自毁、四类用户协议签收、诊断日志、返佣返现及风控安全记录。</p>
    </div>

    <div class="domain-grid">
      <!-- 1. 四类 v1.0 用户协议签收 -->
      <article v-if="agreements" class="domain-card">
        <header class="domain-card__header">
          <h3>用户协议签收（四类独立用途）</h3>
          <span class="domain-card__meta">按当前发布版本核验</span>
        </header>
        <div class="domain-table-scroll">
          <table class="domain-table">
            <thead>
              <tr>
                <th scope="col">协议用途</th>
                <th scope="col">当前版本</th>
                <th scope="col">状态</th>
                <th scope="col" class="is-right">签收数</th>
                <th scope="col" class="is-right">撤回数</th>
                <th scope="col">最近记录</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="item in agreements.scopes" :key="item.scope">
                <td>{{ item.label }}</td>
                <td><code>{{ item.currentVersion || '—' }}</code></td>
                <td><a-tag :color="agreementStatusColor(item.status)">{{ item.statusLabel }}</a-tag></td>
                <td class="is-right">{{ formatCount(item.acceptedCount) }}</td>
                <td class="is-right">{{ formatCount(item.withdrawnCount) }}</td>
                <td>{{ formatTime(item.latestAt) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </article>

      <!-- 2. 脚本与托管会话 -->
      <article v-if="scriptSummary" class="domain-card">
        <header class="domain-card__header">
          <h3>脚本与托管会话</h3>
          <span class="domain-card__meta">脚本 {{ formatCount(scriptSummary.scriptTotal) }} 条 · 活跃租约 {{ formatCount(scriptSummary.activeLeaseCount) }}</span>
        </header>
        <dl class="domain-kpi-list">
          <div><dt>启用 / 停用 / 已删</dt><dd>{{ formatCount(scriptSummary.enabledCount) }} / {{ formatCount(scriptSummary.disabledCount) }} / {{ formatCount(scriptSummary.deletedCount) }}</dd></div>
          <div><dt>短授权启用脚本</dt><dd>{{ formatCount(scriptSummary.shortEntryEnabled) }}</dd></div>
          <div><dt>历史运行会话</dt><dd>{{ formatCount(scriptSummary.sessionTotal) }}（含辅助设备 {{ formatCount(scriptSummary.auxSessionCount) }}）</dd></div>
          <div>
            <dt>远程自毁指令</dt>
            <dd>
              <a-tag v-if="scriptSummary.remoteDestructCount > 0" color="red">{{ formatCount(scriptSummary.remoteDestructCount) }} 次</a-tag>
              <span v-else>0 次</span>
              <span v-if="scriptSummary.lastDestructAt" class="domain-sub"> · 最近 {{ formatTime(scriptSummary.lastDestructAt) }}</span>
            </dd>
          </div>
          <div><dt>一次性激活码</dt><dd>购 {{ formatCount(scriptSummary.entitlementTotal) }} · 绑 {{ formatCount(scriptSummary.entitlementBound) }} · 耗 {{ formatCount(scriptSummary.entitlementConsumed) }}</dd></div>
        </dl>
        <div v-if="scriptSummary.revokeReasons?.length" class="domain-tags">
          <span class="domain-tags__label">撤销原因：</span>
          <a-tag v-for="r in scriptSummary.revokeReasons" :key="r.source || r.label" :color="r.source === 'remote_destruct' ? 'red' : r.source === 'heartbeat_timeout' ? 'orange' : 'default'">
            {{ r.label }} {{ formatCount(r.count) }}
          </a-tag>
        </div>
      </article>

      <!-- 3. CH552 辅助设备 -->
      <article v-if="auxDevices" class="domain-card">
        <header class="domain-card__header">
          <h3>CH552 辅助设备</h3>
          <span class="domain-card__meta">设备 {{ formatCount(auxDevices.deviceTotal) }} 台 · 使用记录 {{ formatCount(auxDevices.usageLogCount) }} 条</span>
        </header>
        <div class="domain-tags">
          <a-tag v-for="s in auxDevices.statusBreakdown" :key="s.source" :color="auxStatusColor(s.source)">
            {{ s.label }} {{ formatCount(s.count) }}
          </a-tag>
          <a-tag color="blue">使用去重 SN {{ formatCount(auxDevices.distinctSnCount) }}</a-tag>
          <a-tag color="cyan">刷写关联 {{ formatCount(auxDevices.flashedCount) }}</a-tag>
        </div>
        <a-empty v-if="!auxDevices.recentDevices?.length" description="暂无辅助设备使用记录" />
        <div v-else class="domain-table-scroll">
          <table class="domain-table">
            <thead>
              <tr>
                <th scope="col">SN</th>
                <th scope="col">状态</th>
                <th scope="col">标签</th>
                <th scope="col" class="is-right">使用次数</th>
                <th scope="col">最近检测</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="dev in auxDevices.recentDevices" :key="dev.sn">
                <td>
                  <a-button v-if="hasRouter" type="link" size="small" class="domain-link-btn" @click="go('/extension-logs', { aux_device_sn: dev.sn })">{{ dev.sn }}</a-button>
                  <code v-else>{{ dev.sn }}</code>
                  <a-tag v-if="dev.flashedByUser" color="cyan" size="small">刷写</a-tag>
                </td>
                <td><a-tag :color="auxStatusColor(dev.status)">{{ dev.statusLabel }}</a-tag></td>
                <td>{{ dev.label || '—' }}</td>
                <td class="is-right">{{ formatCount(dev.usageCount) }}</td>
                <td>{{ formatTime(dev.lastDetectedAt) }}</td>
              </tr>
            </tbody>
          </table>
        </div>
      </article>

      <!-- 4. 客户端诊断运行日志 -->
      <article v-if="clientRunLogs" class="domain-card">
        <header class="domain-card__header">
          <h3>客户端诊断运行日志</h3>
          <span class="domain-card__meta">共 {{ formatCount(clientRunLogs.totalCount) }} 条 · {{ formatPortraitBytes(clientRunLogs.totalBytes) }}</span>
        </header>
        <dl class="domain-kpi-list">
          <div><dt>总行数 / 截断</dt><dd>{{ formatCount(clientRunLogs.totalLines) }} 行 · 截断 {{ formatCount(clientRunLogs.truncatedCount) }} 条</dd></div>
          <div><dt>进行中流式日志</dt><dd>{{ formatCount(clientRunLogs.inProgressCount) }} 条</dd></div>
          <div><dt>最近上传时间</dt><dd>{{ formatTime(clientRunLogs.lastReceivedAt) }}</dd></div>
        </dl>
        <div v-if="clientRunLogs.modes?.length" class="domain-tags">
          <span class="domain-tags__label">运行模式：</span>
          <a-tag v-for="m in clientRunLogs.modes" :key="m.source" color="blue">{{ m.label }} {{ formatCount(m.count) }}</a-tag>
        </div>
        <div v-if="clientRunLogs.versions?.length" class="domain-tags">
          <span class="domain-tags__label">客户端版本：</span>
          <a-tag v-for="v in clientRunLogs.versions" :key="v.source">{{ v.label }} ({{ formatCount(v.count) }})</a-tag>
        </div>
        <div v-if="clientRunLogs.auxDeviceSns?.length" class="domain-tags">
          <span class="domain-tags__label">关联 CH552 SN：</span>
          <a-tag v-for="sn in clientRunLogs.auxDeviceSns" :key="sn" color="purple">{{ sn }}</a-tag>
        </div>
      </article>

      <!-- 5. 邀请返佣与评价返现 -->
      <article v-if="promotions" class="domain-card">
        <header class="domain-card__header">
          <h3>返佣与评价返现</h3>
          <span class="domain-card__meta">返佣 {{ formatCount(promotions.referralRebateTotal) }} 笔 · 评价 {{ formatCount(promotions.reviewClaimTotal) }} 条</span>
        </header>
        <dl class="domain-kpi-list">
          <div><dt>邀请返佣已结算 / 冲回</dt><dd>¥ {{ formatMoneyValue(promotions.referralSettledAmount) }} / ¥ {{ formatMoneyValue(promotions.referralReversedAmount) }}</dd></div>
          <div><dt>评价返现已发放 / 追缴</dt><dd>¥ {{ formatMoneyValue(promotions.reviewApprovedAmount) }} / ¥ {{ formatMoneyValue(promotions.reviewClawbackAmount) }}（{{ formatCount(promotions.reviewClawbackCount) }} 笔）</dd></div>
        </dl>
        <div v-if="promotions.referralStatuses?.length" class="domain-tags">
          <span class="domain-tags__label">返佣状态：</span>
          <a-tag v-for="r in promotions.referralStatuses" :key="r.status">{{ r.label }} {{ formatCount(r.count) }}（¥{{ formatMoneyValue(r.amount) }}）</a-tag>
        </div>
        <div v-if="promotions.reviewStatuses?.length" class="domain-tags">
          <span class="domain-tags__label">评价状态：</span>
          <a-tag v-for="r in promotions.reviewStatuses" :key="r.status">{{ r.label }} {{ formatCount(r.count) }}</a-tag>
        </div>
      </article>

      <!-- 6. 风控告警、登录安全与黑名单核对 -->
      <article v-if="security" class="domain-card">
        <header class="domain-card__header">
          <h3>风控告警与安全核对</h3>
          <span class="domain-card__meta">告警 {{ formatCount(security.riskWarningTotal) }} 条 · 30 天登录失败 {{ formatCount(security.loginFailure30dCount) }} 次</span>
        </header>
        <dl class="domain-kpi-list">
          <div>
            <dt>告警严重度</dt>
            <dd>
              <template v-if="security.riskBySeverity?.length">
                <a-tag v-for="s in security.riskBySeverity" :key="s.source" :color="severityColor(s.source)">{{ s.label }} {{ formatCount(s.count) }}</a-tag>
              </template>
              <span v-else>暂无告警</span>
            </dd>
          </div>
          <div><dt>近 30 天登录失败 / 锁定</dt><dd>{{ formatCount(security.loginFailure30dCount) }} 次 / 触发锁定 {{ formatCount(security.loginLocked30dCount) }} 次</dd></div>
          <div>
            <dt>黑名单总开关</dt>
            <dd><a-tag :color="security.blacklistEnabled ? 'green' : 'default'">{{ security.blacklistEnabled ? '已开启' : '未开启（当前仅匹配不拦截）' }}</a-tag></dd>
          </div>
        </dl>
        <div v-if="security.loginFailureReasons?.length" class="domain-tags">
          <span class="domain-tags__label">登录失败原因：</span>
          <a-tag v-for="r in security.loginFailureReasons" :key="r.source">{{ r.label }} {{ formatCount(r.count) }}</a-tag>
        </div>
        <div v-if="isSingleUser" class="domain-sub-block">
          <h4>当前资料黑名单规则核对</h4>
          <p v-if="!security.blacklistMatches?.length" class="domain-muted">当前手机号、微信标识及登录/注册 IP 未命中启用中的黑名单规则。</p>
          <div v-else class="domain-table-scroll">
            <table class="domain-table">
              <thead>
                <tr>
                  <th scope="col">命中来源</th>
                  <th scope="col">规则类型</th>
                  <th scope="col">脱敏匹配值</th>
                  <th scope="col">拉黑原因</th>
                  <th scope="col">到期</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="m in security.blacklistMatches" :key="m.entryId">
                  <td>{{ m.sourceField }}</td>
                  <td><a-tag color="red">{{ m.kindLabel }}</a-tag></td>
                  <td><code>{{ m.valueMasked }}</code></td>
                  <td>{{ m.reason || '—' }}</td>
                  <td>{{ m.expiresAt ? formatTime(m.expiresAt) : '永久' }}</td>
                </tr>
              </tbody>
            </table>
          </div>
        </div>
        <div v-if="security.recentRiskWarnings?.length" class="domain-sub-block">
          <h4>最近风控告警</h4>
          <div class="domain-table-scroll">
            <table class="domain-table">
              <thead>
                <tr>
                  <th scope="col">级别</th>
                  <th scope="col">规则</th>
                  <th scope="col">来源 IP</th>
                  <th scope="col">时间</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="w in security.recentRiskWarnings" :key="w.id">
                  <td><a-tag :color="severityColor(w.severity)">{{ severityLabel(w.severity) }}</a-tag></td>
                  <td>{{ ruleLabel(w.ruleId) }}</td>
                  <td><code>{{ w.ip || '—' }}</code></td>
                  <td>{{ formatTime(w.createdAt) }}</td>
                </tr>
              </tbody>
            </table>
          </div>
        </div>
      </article>
    </div>
  </section>
</template>

<script>
import { computed, defineComponent, inject } from 'vue'
import { routerKey } from 'vue-router'
import { formatMoneyValue } from '@/utils/moneyFormat.mjs'
import { formatPortraitBytes, formatPortraitTimestamp } from '@/utils/portraitCharts.mjs'

export default defineComponent({
  name: 'PortraitDomainPanels',
  props: {
    portrait: { type: Object, required: true },
    isSingleUser: { type: Boolean, default: false },
  },
  setup(props) {
    const router = inject(routerKey, null)
    const hasRouter = computed(() => Boolean(router && typeof router.push === 'function'))
    const auxDevices = computed(() => props.portrait?.auxDevices || null)
    const scriptSummary = computed(() => props.portrait?.scriptSummary || null)
    const agreements = computed(() => props.portrait?.agreements || null)
    const clientRunLogs = computed(() => props.portrait?.clientRunLogs || null)
    const promotions = computed(() => props.portrait?.promotions || null)
    const security = computed(() => props.portrait?.security || null)
    const hasAnyDomain = computed(() => Boolean(
      auxDevices.value || scriptSummary.value || agreements.value ||
      clientRunLogs.value || promotions.value || security.value
    ))
    const ruleLabelMap = computed(() => {
      const map = {}
      for (const item of security.value?.riskByRule || []) {
        if (item?.source) map[item.source] = item.label || item.source
      }
      return map
    })

    const formatCount = value => Number(value || 0).toLocaleString('zh-CN')
    const formatTime = value => formatPortraitTimestamp(value, '—')
    const agreementStatusColor = status => ({ accepted: 'green', withdrawn: 'orange', unsigned: 'default', published: 'blue', unpublished: 'default' })[status] || 'default'
    const auxStatusColor = status => ({ whitelist: 'green', blacklist: 'red', normal: 'blue' })[status] || 'default'
    const severityColor = sev => ({ high: 'red', medium: 'orange', low: 'blue' })[sev] || 'default'
    const severityLabel = sev => ({ high: '高危', medium: '中危', low: '低危' })[sev] || sev || '—'
    const ruleLabel = ruleId => ruleLabelMap.value[ruleId] || ruleId || '—'
    const go = (path, query) => {
      if (router && typeof router.push === 'function') {
        Promise.resolve(router.push({ path, query })).catch(() => {})
      }
    }

    return {
      hasRouter,
      hasAnyDomain,
      auxDevices,
      scriptSummary,
      agreements,
      clientRunLogs,
      promotions,
      security,
      formatCount,
      formatTime,
      formatMoneyValue,
      formatPortraitBytes,
      agreementStatusColor,
      auxStatusColor,
      severityColor,
      severityLabel,
      ruleLabel,
      go,
    }
  },
})
</script>

<style scoped>
.portrait-section {
  min-width: 0;
  padding: 20px 0;
  border-top: 1px solid var(--border);
}
.portrait-section__heading { margin-bottom: 16px; }
.portrait-section__heading h2 {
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
.domain-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 420px), 1fr));
  gap: 16px 20px;
}
.domain-card {
  min-width: 0;
  padding: 14px 16px;
  border: 1px solid var(--border);
  border-radius: 10px;
  background: var(--surface);
  display: flex;
  flex-direction: column;
  gap: 10px;
}
.domain-card__header {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  justify-content: space-between;
  gap: 6px 12px;
}
.domain-card__header h3 {
  margin: 0;
  font-size: 14px;
  font-weight: 600;
  color: var(--text);
}
.domain-card__meta {
  font-size: 12px;
  color: var(--text-muted);
}
.domain-kpi-list {
  margin: 0;
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 180px), 1fr));
  gap: 8px 14px;
  font-size: 13px;
}
.domain-kpi-list dt {
  font-size: 12px;
  color: var(--text-muted);
}
.domain-kpi-list dd {
  margin: 2px 0 0;
  color: var(--text);
  font-weight: 500;
  overflow-wrap: anywhere;
}
.domain-sub {
  font-size: 12px;
  font-weight: 400;
  color: var(--text-muted);
}
.domain-tags {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  font-size: 12px;
}
.domain-tags__label { color: var(--text-muted); }
.domain-sub-block h4 {
  margin: 4px 0 6px;
  font-size: 13px;
  font-weight: 600;
  color: var(--text);
}
.domain-muted {
  margin: 0;
  font-size: 12px;
  color: var(--text-muted);
}
.domain-table-scroll { max-height: 220px; overflow: auto; }
.domain-table {
  width: 100%;
  border-collapse: collapse;
  font-size: 12px;
}
.domain-table th,
.domain-table td {
  padding: 6px 8px;
  border-bottom: 1px solid var(--border);
  text-align: left;
  overflow-wrap: anywhere;
}
.domain-table th { color: var(--text-muted); font-weight: 500; }
.domain-table .is-right { text-align: right; white-space: nowrap; }
.domain-link-btn { padding: 0; height: auto; font-family: monospace; }
</style>
