<template>
  <span v-if="!cleanIp" class="ip-entity-empty">{{ emptyText }}</span>
  <a-popover
    v-else-if="isAdmin"
    v-model:open="open"
    trigger="click"
    placement="bottomLeft"
    @open-change="onOpenChange"
  >
    <template #content>
      <div class="ip-popover">
        <div class="ip-popover__head">
          <code class="ip-popover__ip">{{ cleanIp }}</code>
          <a-button size="small" type="link" @click="copyIp">复制 IP</a-button>
        </div>
        <dl class="ip-popover__meta">
          <div><dt>归属地</dt><dd>{{ locationText || '暂无缓存' }}</dd></div>
          <div v-if="segmentLoading"><dt>所属网段</dt><dd>查询中…</dd></div>
          <template v-else-if="segmentInfo">
            <div><dt>所属网段</dt><dd><code>{{ segmentInfo.cidr || segmentInfo.range || '—' }}</code></dd></div>
            <div v-if="segmentInfo.isp || segmentInfo.operator"><dt>运营商</dt><dd>{{ segmentInfo.isp || segmentInfo.operator }}</dd></div>
            <div v-if="segmentInfo.asn"><dt>ASN</dt><dd><code>{{ segmentInfo.asn }}</code></dd></div>
          </template>
          <div v-else-if="segmentChecked"><dt>所属网段</dt><dd>未命中网段表</dd></div>
        </dl>
        <div class="ip-popover__actions">
          <a-button v-if="filterable" size="small" type="primary" ghost @click="triggerFilter">按此 IP 筛选当前表</a-button>
          <a-button size="small" @click="goTo('/loglist', { clientIp: cleanIp })">查操作日志</a-button>
          <a-button size="small" @click="goTo('/billing-admin', { clientIp: cleanIp })">查账单明细</a-button>
          <a-button size="small" danger ghost @click="goTo('/blacklist', { prefillIp: cleanIp })">去黑名单处置</a-button>
          <a-button size="small" @click="goTo('/whitelist', { prefillIp: cleanIp })">去白名单放行</a-button>
        </div>
      </div>
    </template>
    <button type="button" class="ip-entity-trigger" :title="`${cleanIp}${locationText ? ' · ' + locationText : ''}`">
      <code class="ip-entity-trigger__ip">{{ cleanIp }}</code>
      <span v-if="locationText" class="ip-entity-trigger__loc">（{{ locationText }}）</span>
    </button>
  </a-popover>
  <span v-else class="ip-entity-plain">
    <code class="ip-entity-trigger__ip">{{ cleanIp }}</code>
    <span v-if="locationText" class="ip-entity-trigger__loc">（{{ locationText }}）</span>
  </span>
</template>

<script>
import { computed, defineComponent, getCurrentInstance, inject, ref } from 'vue'
import { Button, Popover, message } from 'ant-design-vue'
import { routerKey } from 'vue-router'
import { lookupIPSegment } from '@/api/IpSegmentApi'

export default defineComponent({
  name: 'IpEntityCell',
  components: { AButton: Button, APopover: Popover },
  props: {
    ip: { type: String, default: '' },
    location: { type: String, default: '' },
    isAdmin: { type: Boolean, default: false },
    emptyText: { type: String, default: '-' },
  },
  emits: ['filter'],
  setup(props, { emit }) {
    const router = inject(routerKey, null)
    const instance = getCurrentInstance()
    const open = ref(false)
    const segmentLoading = ref(false)
    const segmentChecked = ref(false)
    const segmentInfo = ref(null)

    const cleanIp = computed(() => String(props.ip || '').trim())
    const locationText = computed(() => String(props.location || '').trim())
    const filterable = computed(() => typeof instance?.vnode?.props?.onFilter === 'function')

    const onOpenChange = async visible => {
      if (!visible || !cleanIp.value || segmentChecked.value || segmentLoading.value) return
      segmentLoading.value = true
      try {
        const res = await lookupIPSegment(cleanIp.value)
        if (res?.status === 200 && res.data && (res.data.found || res.data.segment || res.data.cidr)) {
          segmentInfo.value = res.data.segment || res.data
        }
      } catch {
        // Optional lookup enrichment.
      } finally {
        segmentLoading.value = false
        segmentChecked.value = true
      }
    }

    const copyIp = async () => {
      try {
        await navigator?.clipboard?.writeText?.(cleanIp.value)
        message.success('已复制 IP')
      } catch {
        message.error('复制失败')
      }
    }

    const triggerFilter = () => {
      open.value = false
      emit('filter', cleanIp.value)
    }

    const goTo = (path, query) => {
      open.value = false
      if (router) Promise.resolve(router.push({ path, query })).catch(() => {})
    }

    return {
      open, cleanIp, locationText, filterable,
      segmentLoading, segmentChecked, segmentInfo,
      onOpenChange, copyIp, triggerFilter, goTo,
    }
  },
})
</script>

<style scoped>
.ip-entity-empty { color: var(--console-muted, #8c8c8c); }
.ip-entity-trigger,
.ip-entity-plain {
  display: inline-flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 2px;
  max-width: 100%;
  min-width: 0;
  text-align: left;
}
.ip-entity-trigger {
  padding: 2px 4px;
  margin: -2px -4px;
  border: 0;
  border-radius: 4px;
  background: transparent;
  cursor: pointer;
  transition: background-color 0.15s ease;
}
.ip-entity-trigger:hover,
.ip-entity-trigger:focus-visible {
  background: var(--console-selected, rgba(22, 119, 255, 0.08));
}
.ip-entity-trigger__ip {
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  font-size: 12px;
  font-variant-numeric: tabular-nums;
  color: var(--console-primary, #1677ff);
  overflow-wrap: anywhere;
}
.ip-entity-plain .ip-entity-trigger__ip {
  color: var(--console-text, inherit);
}
.ip-entity-trigger__loc {
  font-size: 11px;
  line-height: 1.35;
  color: var(--console-muted, #64748b);
  overflow-wrap: anywhere;
}
.ip-popover {
  width: min(330px, calc(100vw - 48px));
  display: grid;
  gap: 10px;
}
.ip-popover__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}
.ip-popover__ip {
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  font-size: 13px;
  font-weight: 600;
}
.ip-popover__meta {
  display: grid;
  gap: 4px;
  margin: 0;
  font-size: 12px;
}
.ip-popover__meta > div {
  display: flex;
  gap: 8px;
}
.ip-popover__meta dt {
  flex: 0 0 60px;
  color: var(--console-muted, #64748b);
}
.ip-popover__meta dd {
  margin: 0;
  flex: 1;
  min-width: 0;
  overflow-wrap: anywhere;
}
.ip-popover__actions {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  padding-top: 6px;
  border-top: 1px solid var(--console-border, #e5e7eb);
}
</style>
