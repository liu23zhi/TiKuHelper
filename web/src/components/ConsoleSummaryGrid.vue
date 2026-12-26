<template><section class="console-summary-grid" aria-label="汇总"><slot /></section></template>
<script>export default { name: 'ConsoleSummaryGrid' }</script>
<style scoped>
.console-summary-grid {
  --cell-padding: 14px clamp(16px, 1.5vw, 24px);
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 190px), 1fr));
  gap: 12px;
  min-width: 0;
}
.console-summary-grid :deep(> *) { min-width: 0; overflow-wrap: anywhere; }
.console-summary-grid :deep(> :not(.ant-card)) {
  padding: var(--panel-padding);
  border: 1px solid var(--border);
  border-radius: var(--radius-card);
  background: var(--surface);
}
.console-summary-grid :deep(.summary-label) { color: var(--text-muted); line-height: 1.6; }
.console-summary-grid :deep(.summary-value) { font-variant-numeric: tabular-nums; }
.console-summary-grid :deep(.summary-hint) { margin-bottom: 0; color: var(--text-muted); }

/* Regular summary measures share a surface. Detailed diagnostic articles,
   image retention policies and larger collections keep the grid above.
   The balance preview can extend beyond the strip. */
.console-summary-grid:has(> div):not(.cache-summary, .portrait-summary, .extension-counts) {
  display: flex;
  flex-wrap: wrap;
  gap: 0;
  padding-block: 6px;
  border: 1px solid var(--border);
  border-radius: var(--radius-card);
  background: var(--surface);
  box-shadow: var(--shadow-1);
}
.console-summary-grid:has(> div):not(.cache-summary, .portrait-summary, .extension-counts) :deep(> *) {
  position: relative;
  flex: 1 1 var(--measure-basis, 0%);
  padding: 0;
  background: transparent;
  border: 0;
  box-shadow: none;
}
.console-summary-grid:has(> div):not(.cache-summary, .portrait-summary, .extension-counts) :deep(> :not(.ant-card)),
.console-summary-grid:has(> div):not(.cache-summary, .portrait-summary, .extension-counts) :deep(> .ant-card > .ant-card-body) {
  padding: var(--cell-padding);
  min-height: 0;
}
@media (min-width: 1100px) {
  .console-summary-grid:has(> div):not(.cache-summary, .portrait-summary, .extension-counts) :deep(> * + *::before) {
    content: '';
    position: absolute;
    inset: 16px auto 16px 0;
    width: 1px;
    background: var(--border);
    pointer-events: none;
  }
}
@media (min-width: 741px) and (max-width: 1540px) {
  .console-summary-grid:has(> :nth-child(6):last-child) { --measure-basis: 33.33%; }
  .console-summary-grid:has(> :nth-child(6):last-child) :deep(> :nth-child(4)::before) { display: none; }
}
@media (min-width: 741px) and (max-width: 1099px) {
  .console-summary-grid:has(> :nth-child(5):last-child) { --measure-basis: 33.33%; }
}
@media (max-width: 740px) {
  .console-summary-grid { --measure-basis: 50%; --cell-padding: 11px 14px; }
  .console-summary-grid :deep(.ant-tag) { max-width: 100%; white-space: normal; overflow-wrap: anywhere; }
  .console-summary-grid :deep(.ant-statistic-content),
  .console-summary-grid :deep(.summary-value:not(.summary-value--small)) { font-size: 20px; }
  .console-summary-grid :deep(.ant-statistic-title), .console-summary-grid :deep(.summary-label) { font-size: 12px; }
  .console-summary-grid :deep(.balance-card) { --measure-basis: 100%; }
}
</style>
