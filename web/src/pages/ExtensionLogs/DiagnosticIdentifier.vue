<template>
  <details v-if="long" :key="value" class="log-id">
    <summary :title="value" :aria-label="label + ' ' + shortDeviceId(value)">
      <code>{{ shortDeviceId(value) }}</code>
    </summary>
    <code class="full-id">{{ value }}</code>
  </details>
  <code v-else>{{ value || empty }}</code>
</template>

<script setup>
import { computed } from 'vue'
import { shortDeviceId } from '@/utils/deviceAdminHelpers.mjs'

const props = defineProps({
  label: { type: String, required: true },
  value: String,
  empty: { type: String, default: '—' },
})
const long = computed(() => props.value && props.value.length > 20)
</script>

<style scoped>
code { font-size: 13px; }
.log-id summary { cursor: pointer; color: var(--console-primary); }
.log-id summary:hover code { text-decoration: underline; }
.full-id { display: block; width: 20ch; white-space: normal; overflow-wrap: anywhere; user-select: all; margin-top: .35rem; line-height: 1.45; }
</style>
