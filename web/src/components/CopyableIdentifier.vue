<template>
  <span v-if="!hasValue" class="copy-id-empty">{{ emptyText }}</span>
  <span v-else class="copy-id-wrap">
    <a-tooltip :title="fullText">
      <button
        v-if="clickable"
        type="button"
        class="copy-id-link"
        :aria-label="`${label || '查看详情'} ${fullText}`"
        @click.stop="$emit('inspect', fullText)"
      >
        <code class="copy-id-code" :class="{ 'copy-id-code--full': maxLength <= 0 }">{{ displayText }}</code>
      </button>
      <code v-else class="copy-id-code" :class="{ 'copy-id-code--full': maxLength <= 0 }">{{ displayText }}</code>
    </a-tooltip>
    <button
      v-if="copyable"
      type="button"
      class="copy-id-btn"
      :aria-label="`复制${label || '标识'}`"
      title="复制"
      @click.stop="copyValue"
    >
      <CheckOutlined v-if="copied" aria-hidden="true" />
      <CopyOutlined v-else aria-hidden="true" />
    </button>
  </span>
</template>

<script>
import { computed, defineComponent, onBeforeUnmount, ref } from 'vue'
import { Tooltip, message } from 'ant-design-vue'
import { CheckOutlined, CopyOutlined } from '@ant-design/icons-vue'

export default defineComponent({
  name: 'CopyableIdentifier',
  components: { ATooltip: Tooltip, CheckOutlined, CopyOutlined },
  props: {
    value: { type: [String, Number], default: '' },
    label: { type: String, default: '' },
    emptyText: { type: String, default: '-' },
    maxLength: { type: Number, default: 18 },
    headChars: { type: Number, default: 8 },
    tailChars: { type: Number, default: 6 },
    clickable: { type: Boolean, default: false },
    copyable: { type: Boolean, default: true },
  },
  emits: ['inspect'],
  setup(props) {
    const copied = ref(false)
    let timer = null
    onBeforeUnmount(() => { if (timer) clearTimeout(timer) })

    const fullText = computed(() => String(props.value ?? '').trim())
    const hasValue = computed(() => Boolean(fullText.value) && fullText.value !== '-' && fullText.value !== '—')
    const displayText = computed(() => {
      const text = fullText.value
      if (props.maxLength <= 0 || text.length <= props.maxLength) return text
      return `${text.slice(0, props.headChars)}…${text.slice(-props.tailChars)}`
    })

    const copyValue = async () => {
      if (!hasValue.value) return
      try {
        if (navigator?.clipboard?.writeText) {
          await navigator.clipboard.writeText(fullText.value)
        } else {
          const input = document.createElement('textarea')
          input.value = fullText.value
          input.setAttribute('readonly', '')
          input.style.position = 'fixed'
          input.style.opacity = '0'
          document.body.appendChild(input)
          input.select()
          document.execCommand?.('copy')
          document.body.removeChild(input)
        }
        copied.value = true
        message.success('已复制')
        if (timer) clearTimeout(timer)
        timer = setTimeout(() => { copied.value = false }, 1500)
      } catch {
        message.error('复制失败，请手动选中复制')
      }
    }

    return { fullText, hasValue, displayText, copied, copyValue }
  },
})
</script>

<style scoped>
.copy-id-empty { color: var(--console-muted, #8c8c8c); }
.copy-id-wrap {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  max-width: 100%;
  min-width: 0;
}
.copy-id-link {
  padding: 0;
  border: 0;
  background: transparent;
  color: var(--console-primary, #1677ff);
  cursor: pointer;
  max-width: 100%;
  min-width: 0;
  text-align: left;
}
.copy-id-link:hover .copy-id-code { text-decoration: underline; }
.copy-id-code {
  font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace;
  font-size: 12px;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.copy-id-code--full {
  white-space: normal;
  overflow-wrap: anywhere;
  overflow: visible;
  text-overflow: unset;
  user-select: all;
}
.copy-id-btn {
  flex: 0 0 auto;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 22px;
  height: 22px;
  padding: 0;
  border: 0;
  border-radius: 4px;
  background: transparent;
  color: var(--console-muted, #8c8c8c);
  cursor: pointer;
  opacity: 0.72;
  transition: opacity 0.15s ease, color 0.15s ease, background-color 0.15s ease;
}
.copy-id-btn:hover,
.copy-id-btn:focus-visible {
  opacity: 1;
  color: var(--console-primary, #1677ff);
  background: var(--console-subtle, rgba(0, 0, 0, 0.05));
}
</style>
