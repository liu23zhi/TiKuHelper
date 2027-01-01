<template>
  <div class="command-variants">
    <div
      v-for="variant in variants"
      :key="variant.format"
      class="command-variant"
      :data-script-command-variant="modal ? undefined : kind + '-' + variant.format"
      :data-script-auth-variant="modal ? variant.format : undefined"
    >
      <div class="command-platform">
        <span>{{ variant.label }}</span>
        <span v-if="variant.isDefault" class="command-default-badge" data-script-default-format-badge>默认 · 最高兼容</span>
        <span v-else class="command-format-badge">{{ variant.badge }}</span>
      </div>
      <div class="command-line">
        <code v-if="variant.command" :class="{ 'short-command': modal }">{{ variant.command }}</code>
        <span v-else class="unavailable">暂无可用指令</span>
        <a-button
          size="small"
          v-bind="variant.copyAttribute"
          :aria-label="'复制' + label + '（' + variant.shortLabel + '，' + scriptName + '）'"
          :disabled="busy || !variant.command"
          @click="emit('copyCommand', variant.format)"
        >
          复制{{ label }}（{{ variant.shortLabel }}）
        </a-button>
      </div>
    </div>
  </div>
</template>

<script setup>
import { computed } from 'vue'
import { DEFAULT_SCRIPT_COMMAND_FORMAT, SCRIPT_COMMAND_FORMATS } from '@/utils/scriptManagementHelpers.mjs'

const props = defineProps({
  kind: { type: String, required: true },
  scriptName: { type: String, required: true },
  commands: { type: Object, default: () => ({}) },
  admin: Boolean,
  modal: Boolean,
  busy: Boolean,
})
const emit = defineEmits(['copyCommand'])

const label = computed(() => (props.kind === 'long' ? '长' : '短') + (props.admin ? '命令' : '地址'))

const variants = computed(() => {
  const prefix = props.modal ? 'data-script-auth-copy-' : 'data-script-copy-' + props.kind + '-'
  const source = props.commands || {}
  const defaultKey = source.defaultFormat || DEFAULT_SCRIPT_COMMAND_FORMAT
  const list = SCRIPT_COMMAND_FORMATS.map((meta) => ({
    format: meta.key,
    label: meta.label,
    shortLabel: meta.shortLabel,
    badge: meta.badge,
    isDefault: meta.key === defaultKey,
    command: typeof source[meta.key] === 'string' ? source[meta.key] : '',
    copyAttribute: { [prefix + meta.key]: '' },
  }))
  const available = list.filter((item) => item.command)
  if (available.length) return available
  return props.modal ? [] : [list[0]]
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
  font: 12px/1.55 var(--console-mono, monospace);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  user-select: all;
}
.command-line button { grid-column: 2; grid-row: 2; }
@container (max-width: 380px) {
  .command-platform { grid-column: 1; }
  .command-line button { grid-row: 1; }
  .command-line code, .command-line .unavailable { grid-column: 1 / -1; }
}
.unavailable { margin: 0; color: var(--text-muted); font-size: 12px; line-height: 1.6; }
.command-default-badge {
  padding: 1px 7px;
  font-size: 11px;
  font-weight: 600;
  border-radius: var(--radius-chip, 999px);
  border: 1px solid var(--success-border, #b7eb8f);
  background: var(--success-bg, #f6ffed);
  color: var(--success-fg, #389e0d);
}
.command-format-badge {
  padding: 1px 7px;
  font-size: 11px;
  font-weight: 600;
  border-radius: var(--radius-chip, 999px);
  border: 1px solid var(--border);
  background: var(--surface-subtle);
  color: var(--text-muted);
}
</style>
