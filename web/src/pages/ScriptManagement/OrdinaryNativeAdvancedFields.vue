<template>
  <fieldset class="advanced-native-fields" data-native-advanced>
    <legend>普通浏览器会话偏好</legend>
    <p>只写入原生 JSON；「沿用客户端设置」不会写入该参数，也不会改变现有默认值或授权。</p>
    <div class="native-preference-grid">
      <label v-for="{ key, label, choices } in advancedFields" :key="key">
        {{ label }}
        <select class="ant-input" :name="key" :value="String(settings[key] ?? '')" @change="update(key, choices, $event.target.value)">
          <option value="">沿用客户端设置</option>
          <option v-for="[value, text] in choices" :key="String(value)" :value="String(value)">{{ text }}</option>
        </select>
      </label>
    </div>
  </fieldset>
</template>

<script setup>
import { advancedFields } from './ordinaryNativePresetExports.mjs'

const props = defineProps({ settings: { type: Object, required: true } })
const emit = defineEmits(['update:settings'])

function update(key, choices, input) {
  const settings = { ...props.settings }
  if (input === '') delete settings[key]
  else {
    const choice = choices.find(([value]) => String(value) === input)
    if (!choice) return
    settings[key] = choice[0]
  }
  emit('update:settings', settings)
}
</script>

<style scoped>
.advanced-native-fields { min-width: 0; display: grid; gap: 8px; width: 100%; }
.advanced-native-fields legend { float: none; width: auto; margin: 0; padding: 0 4px; font-size: 1em; font-weight: 600; }
.advanced-native-fields p { margin: 0; font-size: .875em; }
.native-preference-grid { display: grid; gap: 8px; grid-template-columns: repeat(auto-fit, minmax(min(9rem, 100%), 1fr)); }
.native-preference-grid select { display: block; width: 100%; color: inherit; background: var(--console-surface); }
</style>
