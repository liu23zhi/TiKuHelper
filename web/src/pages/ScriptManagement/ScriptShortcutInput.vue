<template>
  <div class="script-shortcut">
    <div class="script-shortcut-row">
      <input
        :id="id" :data-script-shortcut="field" :value="modelValue" :required="required" :disabled="disabled"
        :aria-describedby="hintId" :placeholder="recording ? '请按下快捷键' : '点击录制快捷键'"
        readonly autocomplete="off" class="ant-input"
        @click="start" @keydown="onKeydown" @blur="stop"
      >
      <a-button v-if="clearable" :data-script-shortcut-clear="field" :disabled="disabled || !modelValue" @click="clear">清空</a-button>
    </div>
    <small :id="hintId" aria-live="polite">{{ error || (recording ? '请按下快捷键；按 Esc 取消。' : '支持单键及组合键。') }}</small>
  </div>
</template>

<script setup>
import { ref, useId } from 'vue'
import { interactionShortcutFromKey } from '@/utils/scriptInteraction.mjs'

const props = defineProps({
  id: { type: String, required: true },
  field: { type: String, required: true },
  modelValue: { type: String, default: '' },
  disabled: Boolean,
  required: Boolean,
  clearable: Boolean,
})
const emit = defineEmits(['update:modelValue'])
const hintId = useId()
const recording = ref(false)
const error = ref('')
function start() {
  if (!props.disabled) {
    recording.value = true
    error.value = ''
  }
}
function stop() {
  recording.value = false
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
  if (event.repeat || ['Control', 'Alt', 'Shift', 'Meta', 'AltGraph'].includes(event.key)) return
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
.script-shortcut-row { display: flex; align-items: center; gap: 8px; }
input { min-width: 0; cursor: pointer; }
small { display: block; margin-top: 4px; color: var(--console-muted); }
</style>
