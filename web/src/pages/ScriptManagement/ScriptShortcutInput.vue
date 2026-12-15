<template>
  <div class="script-shortcut" :class="{ 'is-recording': recording, 'has-error': error }">
    <div class="script-shortcut-row">
      <input
        :id="id" :data-script-shortcut="field" :value="modelValue" :required="required" :disabled="disabled"
        :aria-describedby="hintId" :placeholder="recording ? '请按下快捷键' : '点击录制快捷键'"
        readonly autocomplete="off" class="ant-input"
        @click="start" @keydown="onKeydown" @keyup="showModifiers" @blur="stop"
      >
      <a-button v-if="clearable" :data-script-shortcut-clear="field" :disabled="disabled || !modelValue" @click="clear">清空</a-button>
    </div>
    <small :id="hintId" aria-live="polite">{{ error || (recording ? recordingHint : hint) }}</small>
  </div>
</template>

<script setup>
import { computed, ref, useId } from 'vue'
import { interactionShortcutFromKey } from '@/utils/scriptInteraction.mjs'

const props = defineProps({
  id: { type: String, required: true },
  field: { type: String, required: true },
  modelValue: { type: String, default: '' },
  hint: { type: String, default: '支持单键及组合键。' },
  disabled: Boolean,
  required: Boolean,
  clearable: Boolean,
})
const emit = defineEmits(['update:modelValue'])
const hintId = useId()
const recording = ref(false)
const error = ref('')
const modifiers = ref('')
const recordingHint = computed(() => modifiers.value
  ? '已按住 ' + modifiers.value + '，请继续按主键。按 Esc 取消。'
  : '正在录制，请按下快捷键。按 Esc 取消。')

function showModifiers(event) {
  if (!recording.value || props.disabled) return
  modifiers.value = [event.ctrlKey && 'Ctrl', event.altKey && 'Alt', event.shiftKey && 'Shift'].filter(Boolean).join(' + ')
}
function start() {
  if (!props.disabled) {
    recording.value = true
    modifiers.value = ''
    error.value = ''
  }
}
function stop() {
  recording.value = false
  modifiers.value = ''
  error.value = ''
}
function clear() {
  stop()
  emit('update:modelValue', '')
}
function onKeydown(event) {
  if (props.disabled || event.isComposing) return
  if (!recording.value) {
    if (event.key !== 'Enter' && event.key !== ' ') return
    event.preventDefault()
    event.stopPropagation()
    start()
    return
  }
  if (event.key === 'Tab') return stop()
  event.preventDefault()
  event.stopPropagation()
  if (event.key === 'Escape') return stop()
  if (event.repeat) return
  if (event.key === 'AltGraph' || event.getModifierState?.('AltGraph')) {
    error.value = '此键是 AltGr。若要录制含 Alt 的组合，请改用左 Alt。'
    return
  }
  if (['Control', 'Alt', 'Shift', 'Meta'].includes(event.key)) {
    error.value = ''
    showModifiers(event)
    return
  }
  const shortcut = interactionShortcutFromKey(event)
  if (!shortcut) {
    error.value = '此快捷键不受支持，请重试或按 Esc 取消。'
    return
  }
  stop()
  emit('update:modelValue', shortcut)
}
</script>

<style scoped>
.script-shortcut-row { display: flex; align-items: center; gap: 8px; max-width: 24rem; }
input {
  flex: 1;
  min-width: 0;
  padding: 7px 12px;
  color: var(--console-text);
  background: var(--console-surface);
  font: 500 14px/1.5 var(--console-font);
  border: 1px solid var(--console-border);
  border-radius: var(--radius-control, 8px);
  cursor: pointer;
}
input:disabled { cursor: not-allowed; opacity: .65; }
.is-recording input { border-color: var(--console-primary); background: var(--console-selected); }
small { display: block; margin-top: 6px; color: var(--console-muted); }
.is-recording small { color: var(--console-primary); }
.has-error small { color: var(--console-danger); }
</style>
