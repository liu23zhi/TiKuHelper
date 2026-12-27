<template>
  <div class="command-variants">
    <div v-for="variant in variants" :key="variant.format" class="command-variant"
      :data-script-command-variant="modal ? undefined : kind + '-' + variant.format"
      :data-script-auth-variant="modal ? variant.format : undefined">
      <div class="command-platform">
        {{ variant.system }}（{{ variant.format.toUpperCase() }}）
        <span v-if="variant.plaintext" class="hta-http-badge" data-script-hta-http-badge>明文 HTTP</span>
      </div>
      <div class="command-line">
        <code v-if="variant.command" :class="{ 'short-command': modal }">{{ variant.command }}</code>
        <span v-else class="unavailable">暂无可用指令</span>
        <a-button size="small" v-bind="variant.copyAttribute"
          :aria-label="'复制' + label + '（' + variant.system + ' ' + variant.format.toUpperCase() + '，' + scriptName + '）'"
          :disabled="busy || !variant.command" @click="emit('copyCommand', variant.format)">
          复制{{ label }}{{ admin ? '（' + variant.format.toUpperCase() + '）' : '' }}
        </a-button>
      </div>
      <a-alert v-if="variant.plaintext && modal" type="warning" show-icon role="alert"
        class="hta-http-modal-alert" message="当前 HTA 命令使用明文 HTTP，存在网络劫持风险，仅限不支持 TLS 1.2 的旧版 Windows 使用。" />
      <p v-else-if="variant.plaintext" class="hta-http-hint" role="status">明文 HTTP 存在网络劫持风险，仅限不支持 TLS 1.2 的旧版 Windows 使用。</p>
    </div>
    <p v-if="!admin && ps1 && !hta && !modal" class="unavailable">
      Windows 7（HTA）暂不可用。{{ canRegenerate ? '可重新生成' + label + '后获取。' : '服务器未提供可用的 HTA 指令。' }}
    </p>
  </div>
</template>

<script setup>
import { computed } from 'vue'
import { isPlaintextHTACommand } from '@/utils/scriptManagementHelpers.mjs'

const props = defineProps({
  kind: { type: String, required: true },
  scriptName: { type: String, required: true },
  ps1: { type: String, default: '' },
  hta: { type: String, default: '' },
  admin: Boolean,
  modal: Boolean,
  busy: Boolean,
  canRegenerate: Boolean,
})
const emit = defineEmits(['copyCommand'])
const label = computed(() => (props.kind === 'long' ? '长' : '短') + (props.admin ? '命令' : '地址'))
const variants = computed(() => {
  const prefix = props.modal ? 'data-script-auth-copy-' : 'data-script-copy-' + props.kind + '-'
  return [
    { format: 'ps1', system: 'Windows 8 及以上', command: props.ps1, copyAttribute: { [prefix + 'ps1']: '' } },
    { format: 'hta', system: 'Windows 7', command: props.hta, copyAttribute: { [prefix + 'hta']: '' },
      plaintext: isPlaintextHTACommand(props.hta) },
  ].filter(variant => variant.command || (!props.modal && variant.format === 'ps1'))
})
</script>

<style scoped>
.command-variants { display: grid; gap: 12px; min-width: 0; text-align: start; container-type: inline-size; }
.command-variant { display: grid; grid-template-columns: minmax(0, 1fr) auto; align-items: center; gap: 6px 12px; min-width: 0; }
.command-platform { display: flex; flex-wrap: wrap; grid-column: 1 / -1; align-items: center; gap: 6px; font-size: 13px; font-weight: 600; color: var(--text-muted); }
.command-line { display: contents; }
.command-line code, .command-line .unavailable { min-width: 0; }
.command-line code {
  display: block;
  padding: 8px 10px;
  border: 1px solid var(--border);
  border-radius: var(--radius-control);
  background: var(--surface-subtle);
  color: var(--text);
  font: 13px/1.55 var(--console-mono, monospace);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  user-select: all;
}
.command-line button { grid-column: 2; grid-row: 2; }
.hta-http-hint, .hta-http-modal-alert { grid-column: 1 / -1; }
@container (max-width: 360px) {
  .command-platform { grid-column: 1; }
  .command-line button { grid-row: 1; }
  .command-line code, .command-line .unavailable { grid-column: 1 / -1; }
}
.unavailable { margin: 0; color: var(--text-muted); font-size: 12px; line-height: 1.6; }
.hta-http-badge, .hta-http-hint { border: 1px solid var(--warning-border); border-radius: var(--radius-chip); background: var(--warning-bg); color: var(--warning-fg); }
.hta-http-badge { padding: 1px 6px; font-size: 11px; font-weight: 600; }
.hta-http-hint { margin: 0; padding: 6px 8px; font-size: 12px; line-height: 1.5; overflow-wrap: anywhere; }
</style>
