<template>
  <nav v-if="page > 1 || hasNext" class="console-page-controls" :aria-label="label">
    <a-button :disabled="busy || page <= 1" @click="$emit('change', page - 1)">上一页</a-button>
    <span aria-live="polite">第 {{ page }} 页</span>
    <a-button :disabled="busy || !hasNext" @click="$emit('change', page + 1)">下一页</a-button>
  </nav>
</template>

<script setup>
defineProps({ label: { type: String, required: true }, page: { type: Number, required: true }, hasNext: Boolean, busy: Boolean })
defineEmits(['change'])
</script>

<style scoped>
.console-page-controls {
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  align-items: center;
  gap: 12px;
  padding-top: 12px;
}
</style>
