<template>
  <div class="theme-controls">
    <label class="theme-control" title="外观">
      <span class="theme-control-icon" aria-hidden="true">{{ state.resolved === 'dark' ? '☾' : '☀' }}</span>
      <span class="theme-control-label">外观</span>
      <select aria-label="外观" :value="state.mode" :disabled="!controller" @change="changeMode">
        <option value="light">亮色</option>
        <option value="dark">夜间</option>
        <option value="system">跟随系统</option>
      </select>
    </label>
    <label class="theme-control" title="动效">
      <span class="theme-control-label">动效</span>
      <select aria-label="动效" :value="motion.mode" :disabled="!controller" @change="changeMotion">
        <option value="auto">跟随系统</option>
        <option value="on">开启</option>
        <option value="off">关闭</option>
      </select>
    </label>
  </div>
</template>

<script>
import { defineComponent, inject, onBeforeUnmount, ref } from 'vue'
import { THEME_CONTROLLER_KEY } from '../../utils/themeMode.mjs'

export default defineComponent({
  name: 'ThemeControl',
  setup() {
    const controller = inject(THEME_CONTROLLER_KEY, null)
    const state = ref(controller?.getState() || { mode: 'system', resolved: 'light' })
    const motion = ref(controller?.getMotionState() || { mode: 'auto', resolved: 'on' })
    const unsubscribe = controller?.subscribe(next => { state.value = next })
    const unsubscribeMotion = controller?.subscribeMotion(next => { motion.value = next })
    onBeforeUnmount(() => { unsubscribe?.(); unsubscribeMotion?.() })
    const changeMode = event => controller?.setMode(event.target.value)
    const changeMotion = event => controller?.setMotion(event.target.value)
    return { controller, state, motion, changeMode, changeMotion }
  },
})
</script>

<style scoped>
.theme-controls, .theme-control { display: inline-flex; align-items: center; }
.theme-controls { flex-wrap: wrap; gap: 4px 16px; }
.theme-control {
  position: relative;
  gap: var(--control-icon-label-gap);
  min-height: var(--control-touch-min);
  margin: 0;
  font-size: 13px;
  color: var(--text-muted);
  white-space: nowrap;
}
.theme-control-icon { font-size: 17px; line-height: 1; color: var(--text); }
.theme-control select {
  appearance: none;
  min-width: 94px;
  min-height: 36px;
  padding: 6px 26px 6px 10px;
  border: 1px solid transparent;
  border-radius: var(--radius-control);
  background: var(--surface-subtle);
  color: var(--text);
  font: inherit;
  cursor: pointer;
}
.theme-control::after {
  content: '';
  position: absolute;
  right: 11px;
  top: calc(50% - 4px);
  width: 6px;
  height: 6px;
  border: solid currentColor;
  border-width: 0 1.5px 1.5px 0;
  transform: rotate(45deg);
  pointer-events: none;
}
.theme-control select:hover { border-color: var(--control-border); }
.theme-control select:focus-visible { outline: var(--focus-outline-width) solid var(--focus); outline-offset: var(--focus-outline-offset); }
@media (max-width: 640px) {
  .theme-controls { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 12px; }
  .theme-control-icon { display: none; }
  .theme-control select { min-width: 0; flex: 1; padding-inline: 8px 22px; }
}
@media (forced-colors: active) {
  .theme-control select { appearance: auto; padding-right: 6px; }
  .theme-control::after { display: none; }
}
</style>
