<template>
  <header class="console-page-heading section-heading page-heading">
    <div class="console-page-heading__text">
      <h1>{{ title }}</h1>
      <p v-if="description" class="page-lead">{{ description }}</p>
      <slot name="description" />
    </div>
    <div v-if="$slots.actions" class="console-page-heading__actions"><slot name="actions" /></div>
  </header>
</template>

<script>
export default {
  name: 'ConsolePageHeading',
  props: { title: { type: String, required: true }, description: { type: String, default: '' } },
}
</script>

<style scoped>
.console-page-heading { display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 12px 20px; }
.console-page-heading__text { min-width: 0; flex: 1 1 260px; overflow-wrap: anywhere; }
.console-page-heading h1 { margin: 0; font-size: clamp(23px, 2vw, 28px); line-height: 1.35; font-weight: 700; color: var(--text); }
.console-page-heading .page-lead { margin: 6px 0 0; color: var(--text-muted); font-size: 14px; line-height: 1.7; }
.console-page-heading__actions { display: flex; min-width: 0; align-items: center; flex-wrap: wrap; gap: 8px; }
@media (max-width: 640px) {
  .console-page-heading__text { flex-basis: 200px; display: var(--heading-text-layout, block); }
  .console-page-heading .page-lead { font-size: 13px; }
  /* A single action can share the title row without squeezing a long description. */
  .console-page-heading:has(.console-page-heading__actions > .ant-btn:only-child, .console-page-heading__actions > .ant-space:only-child > :only-child) {
    --heading-text-layout: contents;
    display: grid;
    grid-template-columns: minmax(0, 1fr) auto;
    gap: 6px 12px;
  }
  .console-page-heading .page-lead { grid-column: 1 / -1; }
  .console-page-heading__actions { grid-column: 2; grid-row: 1; }
}
</style>
