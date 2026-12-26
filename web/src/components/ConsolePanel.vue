<template>
  <section class="console-panel">
    <header v-if="title || description || $slots.actions || $slots.heading" class="console-panel__heading">
      <div><slot name="heading"><h2 v-if="title">{{ title }}</h2><p v-if="description">{{ description }}</p></slot></div>
      <div v-if="$slots.actions" class="console-panel__actions"><slot name="actions" /></div>
    </header>
    <div class="console-panel__body"><slot /></div>
  </section>
</template>

<script>
export default {
  name: 'ConsolePanel',
  props: { title: { type: String, default: '' }, description: { type: String, default: '' } },
}
</script>

<style scoped>
.console-panel__heading {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 12px 20px;
  padding: 17px var(--panel-padding);
  border-bottom: 1px solid var(--border);
}
.console-panel__heading > div:first-child { min-width: 0; flex: 1 1 240px; overflow-wrap: anywhere; }
.console-panel__heading h2 { margin: 0; font-size: 17px; font-weight: 650; line-height: 1.5; color: var(--text); }
.console-panel__heading p { margin: 4px 0 0; color: var(--text-muted); font-size: 13px; line-height: 1.7; }
.console-panel__actions { display: flex; align-items: center; min-width: 0; gap: 8px; flex-wrap: wrap; }
.console-panel__body { min-width: 0; padding: var(--panel-padding); }
</style>
