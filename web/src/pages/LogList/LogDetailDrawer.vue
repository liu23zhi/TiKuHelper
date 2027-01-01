<template>
  <a-drawer
    :open="open"
    :width="680"
    :content-wrapper-style="{ maxWidth: '100vw' }"
    placement="right"
    destroy-on-close
    root-class-name="log-detail-drawer"
    class="log-detail-drawer"
    @close="$emit('update:open', false)"
  >
    <template #title>
      <div class="log-drawer-title">
        <span>操作日志详情</span>
        <code v-if="record?.id" class="log-drawer-id">#{{ record.id }}</code>
      </div>
    </template>
    <template #extra>
      <a-space size="small">
        <a-button size="small" :disabled="!hasPrev" @click="$emit('prev')">上一条</a-button>
        <a-button size="small" :disabled="!hasNext" @click="$emit('next')">下一条</a-button>
      </a-space>
    </template>

    <div v-if="record" class="log-drawer-body">
      <section class="log-drawer-hero">
        <div class="log-drawer-badges">
          <a-tag color="blue">{{ moduleLabel }}</a-tag>
          <a-tag :color="statusColor">{{ statusLabel }}</a-tag>
          <a-tag v-if="sensitiveBadge.label" :color="sensitiveBadge.color" :title="sensitiveBadge.title">
            {{ sensitiveBadge.label }}
          </a-tag>
          <span class="log-drawer-time">{{ formattedTime }}</span>
        </div>

        <div class="log-drawer-entities">
          <div class="log-drawer-entity">
            <span class="log-drawer-entity__label">用户</span>
            <UserEntityLink :user-id="record.userId" :username="record.username" :clickable="isAdmin" />
          </div>
          <div class="log-drawer-entity">
            <span class="log-drawer-entity__label">来源 IP</span>
            <IpEntityCell :ip="record.clientIp" :location="ipLocation" :is-admin="isAdmin" @filter="$emit('filter-ip', $event)" />
          </div>
          <div v-if="structured.requestId && structured.requestId !== '-'" class="log-drawer-entity">
            <span class="log-drawer-entity__label">请求 ID</span>
            <CopyableIdentifier
              :value="structured.requestId"
              label="请求 ID"
              :clickable="isAdmin"
              :max-length="32"
              @inspect="openRequestTrace"
            />
          </div>
          <div v-if="record.qid > 0" class="log-drawer-entity">
            <span class="log-drawer-entity__label">本地题库 ID</span>
            <a-button type="link" size="small" style="padding: 0; height: auto" @click="openQuestion">
              #{{ record.qid }}（查看题目）
            </a-button>
          </div>
          <div v-if="record.billingIds?.length" class="log-drawer-entity">
            <span class="log-drawer-entity__label">关联账单</span>
            <a-space wrap size="small">
              <a-button
                v-for="billId in record.billingIds"
                :key="billId"
                size="small"
                @click="openBilling(billId)"
              >#{{ billId }}</a-button>
            </a-space>
          </div>
        </div>
      </section>

      <a-descriptions :column="2" size="small" bordered>
        <a-descriptions-item label="说明" :span="2">
          <SensitiveText
            :text="summaryText"
            :is-sensitive="isSensitive"
            :server-masked="isServerMasked"
            :can-reveal="isAdmin"
            :revealed="isRevealed('summary')"
            @update:revealed="$emit('toggle-reveal', 'summary', $event)"
          />
        </a-descriptions-item>
        <a-descriptions-item label="项目" :span="2">
          <div class="log-pre-wrap">{{ projectText }}</div>
        </a-descriptions-item>
        <a-descriptions-item label="命中渠道">{{ structured.hitProvider || '-' }}</a-descriptions-item>
        <a-descriptions-item label="计费渠道 / 耗时">{{ structured.billingProvider || '-' }}</a-descriptions-item>
        <a-descriptions-item label="请求接口">{{ structured.requestSource || '-' }}</a-descriptions-item>
        <a-descriptions-item label="答案数">{{ structured.answerCount ?? '-' }}</a-descriptions-item>
        <a-descriptions-item label="请求参数" :span="2">
          <div class="log-pre-wrap log-mono">{{ structured.mode || '-' }}</div>
        </a-descriptions-item>
        <a-descriptions-item v-if="structured.failureReasons?.length" label="错误原因" :span="2">
          <div class="log-pre-wrap log-error-text">{{ structured.failureReasons.join('\n') }}</div>
        </a-descriptions-item>
      </a-descriptions>

      <section class="log-drawer-block">
        <header class="log-drawer-block__head">
          <h4>结果详情</h4>
        </header>
        <div class="log-drawer-code-box">
          <SensitiveText
            v-if="isSensitive"
            :text="detailText"
            :is-sensitive="true"
            :server-masked="isServerMasked"
            :can-reveal="isAdmin"
            :revealed="isRevealed('detail')"
            @update:revealed="$emit('toggle-reveal', 'detail', $event)"
          />
          <pre v-else class="log-json-pre">{{ formatMaybeJson(detailText) }}</pre>
        </div>
      </section>

      <section v-if="hasRequestSnapshot" class="log-drawer-block">
        <header class="log-drawer-block__head">
          <h4>原始请求快照</h4>
          <a-button size="small" type="link" @click="copyText(requestSnapshotText)">复制</a-button>
        </header>
        <div class="log-drawer-code-box">
          <SensitiveText
            v-if="isSensitive"
            :text="requestSnapshotText"
            :is-sensitive="true"
            :server-masked="isServerMasked"
            :can-reveal="isAdmin"
            :revealed="isRevealed('requestSnapshot')"
            @update:revealed="$emit('toggle-reveal', 'requestSnapshot', $event)"
          />
          <pre v-else class="log-json-pre">{{ formatMaybeJson(requestSnapshotText) }}</pre>
        </div>
      </section>

      <section v-if="hasResponseSnapshot" class="log-drawer-block">
        <header class="log-drawer-block__head">
          <h4>原始响应快照</h4>
          <a-button size="small" type="link" @click="copyText(responseSnapshotText)">复制</a-button>
        </header>
        <div class="log-drawer-code-box">
          <SensitiveText
            v-if="isSensitive"
            :text="responseSnapshotText"
            :is-sensitive="true"
            :server-masked="isServerMasked"
            :can-reveal="isAdmin"
            :revealed="isRevealed('responseSnapshot')"
            @update:revealed="$emit('toggle-reveal', 'responseSnapshot', $event)"
          />
          <pre v-else class="log-json-pre">{{ formatMaybeJson(responseSnapshotText) }}</pre>
        </div>
      </section>
    </div>
  </a-drawer>
</template>

<script>
import { computed, defineComponent } from 'vue'
import { Button, Descriptions, Drawer, Space, Tag, message } from 'ant-design-vue'
import SensitiveText from '@/components/SensitiveText.vue'
import UserEntityLink from '@/components/UserEntityLink.vue'
import IpEntityCell from '@/components/IpEntityCell.vue'
import CopyableIdentifier from '@/components/CopyableIdentifier.vue'
import {
  openBillingInspector,
  openQuestionInspector,
  openRequestTraceInspector,
} from '@/composables/useAdminEntityInspector.mjs'

function formatMaybeJson(raw) {
  const text = String(raw ?? '').trim()
  if (!text || text === '-') return '-'
  if ((text.startsWith('{') && text.endsWith('}')) || (text.startsWith('[') && text.endsWith(']'))) {
    try {
      return JSON.stringify(JSON.parse(text), null, 2)
    } catch {
      return text
    }
  }
  return text
}

export default defineComponent({
  name: 'LogDetailDrawer',
  components: {
    AButton: Button, ADescriptions: Descriptions, ADescriptionsItem: Descriptions.Item,
    ADrawer: Drawer, ASpace: Space, ATag: Tag,
    SensitiveText, UserEntityLink, IpEntityCell, CopyableIdentifier,
  },
  props: {
    open: { type: Boolean, default: false },
    record: { type: Object, default: null },
    isAdmin: { type: Boolean, default: false },
    moduleLabel: { type: String, default: '' },
    statusLabel: { type: String, default: '' },
    statusColor: { type: String, default: 'default' },
    sensitiveBadge: { type: Object, default: () => ({}) },
    formattedTime: { type: String, default: '' },
    ipLocation: { type: String, default: '' },
    structured: { type: Object, default: () => ({}) },
    projectText: { type: String, default: '-' },
    summaryText: { type: String, default: '-' },
    detailText: { type: String, default: '-' },
    requestSnapshotText: { type: String, default: '-' },
    responseSnapshotText: { type: String, default: '-' },
    isSensitive: { type: Boolean, default: false },
    isServerMasked: { type: Boolean, default: false },
    isRevealed: { type: Function, default: () => false },
    hasPrev: { type: Boolean, default: false },
    hasNext: { type: Boolean, default: false },
  },
  emits: ['update:open', 'prev', 'next', 'toggle-reveal', 'filter-ip'],
  setup(props) {
    const hasRequestSnapshot = computed(() => Boolean(props.requestSnapshotText && props.requestSnapshotText !== '-'))
    const hasResponseSnapshot = computed(() => Boolean(props.responseSnapshotText && props.responseSnapshotText !== '-'))

    const openRequestTrace = id => openRequestTraceInspector(id)
    const openQuestion = () => openQuestionInspector(props.record?.qid)
    const openBilling = id => openBillingInspector(id)

    const copyText = async value => {
      try {
        await navigator?.clipboard?.writeText?.(String(value || ''))
        message.success('已复制')
      } catch {
        message.error('复制失败')
      }
    }

    return {
      hasRequestSnapshot, hasResponseSnapshot, formatMaybeJson,
      openRequestTrace, openQuestion, openBilling, copyText,
    }
  },
})
</script>

<style scoped>
.log-drawer-title { display: inline-flex; align-items: center; gap: 8px; }
.log-drawer-id { padding: 1px 6px; border-radius: 4px; font-size: 12px; background: var(--console-subtle, rgba(0, 0, 0, 0.05)); }
.log-drawer-body { display: flex; flex-direction: column; gap: 16px; }
.log-drawer-hero { padding: 14px 16px; border: 1px solid var(--console-border, #e5e7eb); border-radius: 10px; background: var(--console-subtle, rgba(0, 0, 0, 0.02)); display: grid; gap: 12px; }
.log-drawer-badges { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; }
.log-drawer-time { margin-left: auto; font-size: 12px; color: var(--console-muted, #64748b); font-variant-numeric: tabular-nums; }
.log-drawer-entities { display: grid; grid-template-columns: repeat(auto-fit, minmax(220px, 1fr)); gap: 10px 16px; }
.log-drawer-entity { display: flex; flex-direction: column; gap: 3px; min-width: 0; }
.log-drawer-entity__label { font-size: 11px; color: var(--console-muted, #64748b); }
.log-pre-wrap { white-space: pre-wrap; overflow-wrap: anywhere; }
.log-mono { font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace; font-size: 12px; }
.log-error-text { color: var(--console-danger, #c13e41); }
.log-drawer-block { display: grid; gap: 6px; }
.log-drawer-block__head { display: flex; align-items: center; justify-content: space-between; }
.log-drawer-block__head h4 { margin: 0; font-size: 13px; font-weight: 600; }
.log-drawer-code-box { padding: 12px; border: 1px solid var(--console-border, #e5e7eb); border-radius: 8px; background: var(--console-surface-muted, #f8faf9); max-height: 320px; overflow: auto; }
.log-json-pre { margin: 0; font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace; font-size: 12px; line-height: 1.55; white-space: pre-wrap; overflow-wrap: anywhere; }
</style>
