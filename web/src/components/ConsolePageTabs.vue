<template>
  <div class="console-page-tabs-wrap">
    <a-tabs
      :active-key="activeKey"
      type="line"
      class="console-page-tabs"
      :aria-label="ariaLabel"
      @change="onTabChange"
    >
      <a-tab-pane v-for="tab in tabs" :key="tab.key" :disabled="Boolean(tab.disabled)">
        <template #tab>
          <span class="console-page-tab-label" :data-console-tab="tab.key" v-bind="tab.attrs || {}">
            <span>{{ tab.label }}</span>
            <span
              v-if="tab.dirty"
              class="console-page-tab-dirty"
              aria-label="有未保存更改"
              title="该标签页有未保存的更改"
            />
            <span
              v-if="tab.tag"
              class="console-page-tab-tag"
              :class="tab.tagTone ? `console-page-tab-tag--${tab.tagTone}` : ''"
            >{{ tab.tag }}</span>
            <span v-if="tab.count !== undefined && tab.count !== null" class="console-page-tab-count">{{ tab.count }}</span>
          </span>
        </template>
      </a-tab-pane>
    </a-tabs>
  </div>
</template>

<script>
import { computed, defineComponent } from 'vue'
import { Tabs, TabPane } from 'ant-design-vue'

export default defineComponent({
  name: 'ConsolePageTabs',
  components: { ATabs: Tabs, ATabPane: TabPane },
  props: {
    modelValue: { type: String, required: true },
    tabs: { type: Array, default: () => [] },
    ariaLabel: { type: String, default: '页面分区切换' },
  },
  emits: ['update:modelValue', 'change'],
  setup(props, { emit }) {
    const activeKey = computed(() => props.modelValue)
    const onTabChange = key => {
      const next = String(key || '')
      if (!next || next === props.modelValue) return
      emit('update:modelValue', next)
      emit('change', next)
    }
    return { activeKey, onTabChange }
  },
})
</script>

<style scoped>
.console-page-tabs-wrap {
  margin-bottom: 16px;
}
.console-page-tabs :deep(.ant-tabs-nav) {
  margin-bottom: 0;
}
/* 溢出菜单按需挂载。为它留位，避免同一帧内反复改变被观察的标签栏宽度。 */
@media (hover: hover) {
  .console-page-tabs :deep(.ant-tabs-nav) { padding-inline-end: var(--control-touch-min); }
  .console-page-tabs :deep(.ant-tabs-nav-operations) { position: absolute; inset-block: 0; inset-inline-end: 0; }
  .console-page-tabs :deep(.ant-tabs-nav-more) { width: var(--control-touch-min); padding-inline: 0; }
}
@media (max-width: 1024px) {
  .console-page-tabs :deep(.ant-tabs-tab + .ant-tabs-tab) { margin-inline-start: 16px; }
}
.console-page-tabs :deep(.ant-tabs-content-holder) {
  display: none;
}
.console-page-tab-label {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}
.console-page-tab-dirty {
  display: inline-block;
  width: 6px;
  height: 6px;
  border-radius: 999px;
  background: var(--warning-fg, #d97706);
}
.console-page-tab-tag {
  padding: 0 6px;
  border-radius: 999px;
  font-size: 11px;
  line-height: 18px;
  color: var(--console-muted, #64748b);
  background: var(--console-subtle, rgba(0, 0, 0, 0.05));
}
.console-page-tab-tag--accent {
  color: var(--console-primary, #1677ff);
  background: var(--console-selected, rgba(22, 119, 255, 0.1));
}
.console-page-tab-count {
  padding: 0 6px;
  border-radius: 999px;
  font-size: 11px;
  line-height: 18px;
  font-variant-numeric: tabular-nums;
  color: var(--console-muted, #64748b);
  background: var(--console-subtle, rgba(0, 0, 0, 0.05));
}
</style>
