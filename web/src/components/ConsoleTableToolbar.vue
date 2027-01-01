<template>
  <div class="console-table-toolbar">
    <div class="console-table-toolbar__left">
      <slot name="left" />
    </div>
    <div class="console-table-toolbar__right">
      <slot name="before" />
      <a-radio-group
        v-if="showDensity"
        size="small"
        :value="density"
        aria-label="表格显示密度"
        @update:value="$emit('update:density', $event)"
      >
        <a-radio-button value="middle">标准</a-radio-button>
        <a-radio-button value="small">紧凑</a-radio-button>
      </a-radio-group>
      <slot />
    </div>
  </div>
</template>

<script>
import { defineComponent } from 'vue'
import { RadioGroup, RadioButton } from 'ant-design-vue'

export default defineComponent({
  name: 'ConsoleTableToolbar',
  components: { ARadioGroup: RadioGroup, ARadioButton: RadioButton },
  props: {
    density: { type: String, default: 'middle' },
    showDensity: { type: Boolean, default: true },
  },
  emits: ['update:density'],
})
</script>

<style scoped>
.console-table-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px 12px;
  margin-bottom: 10px;
}
.console-table-toolbar__left,
.console-table-toolbar__right {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  min-width: 0;
}
</style>
