<template>
  <a-card :bordered="false" class="balance-card"
    @pointerenter="onBalancePointerEnter" @pointerleave="onBalancePointerLeave"
  >
    <button type="button" class="balance-trigger" :aria-expanded="balanceDetailsOpen"
      :aria-controls="id('balance-details')" :aria-labelledby="id('balance-label')"
      :aria-describedby="id('balance-value') + ' ' + id('balance-hint')"
      @focus="onBalanceFocus" @blur="closeBalanceDetails" @click="toggleBalanceDetails"
    >
      <span :id="id('balance-label')" class="summary-label">账户余额合计</span>
      <span :id="id('balance-value')" data-profile-private class="summary-value" aria-live="polite">{{ display.total }}</span>
      <span :id="id('balance-hint')" class="summary-hint">充值本金与赠送余额合计</span>
      <span class="balance-chevron" aria-hidden="true">{{ balanceDetailsOpen ? '▴' : '▾' }}</span>
    </button>
    <dl v-show="balanceDetailsOpen" :id="id('balance-details')" ref="balanceDetails" class="balance-details"
      :class="{ 'balance-details--overlay': !balanceDetailsPinned, 'balance-details--below': !balanceDetailsPinned && balancePreviewBelow }"
    >
      <dt>充值本金（可退款）</dt>
      <dd data-profile-private>{{ display.principal }}</dd>
      <dt>赠送余额（不可退款）</dt>
      <dd data-profile-private>{{ display.gift }}</dd>
      <template v-if="showScriptEscrow">
        <dt>脚本指令冻结余额</dt>
        <dd data-profile-private>{{ display.scriptEscrow }}</dd>
      </template>
    </dl>
  </a-card>
</template>

<script setup>
import { nextTick, onBeforeUnmount, ref, useId } from 'vue'

defineProps({
  display: { type: Object, required: true },
  showScriptEscrow: { type: Boolean, default: false },
})

const prefix = `balance-summary-${useId()}`
const id = name => `${prefix}-${name}`
const balanceDetailsOpen = ref(false), balanceDetailsPinned = ref(false), balanceDetails = ref(null)
const balancePreviewBelow = ref(false)
const pageRoot = () => {
  const card = balanceDetails.value?.closest('.balance-card')
  return card?.closest('.console-page') || card
}
let balanceMouseInside = false
let balanceEscapeDocument = null
const onBalanceEscape = event => {
  if (event.key !== 'Escape' || event.defaultPrevented || event.isComposing) return
  const root = pageRoot()
  const target = event.target
  if (!root || (target !== root.ownerDocument.body && !root.contains(target))) return
  // A dialog may render inside the page. Let it handle its own dismissal.
  if (target?.closest?.('dialog, [role="dialog"], [role="alertdialog"], [aria-modal="true"]')) return
  closeBalanceDetails()
}
const closeBalanceDetails = () => {
  balanceDetailsPinned.value = false
  balanceDetailsOpen.value = false
  balancePreviewBelow.value = false
  balanceEscapeDocument?.removeEventListener('keydown', onBalanceEscape)
  balanceEscapeDocument = null
}
const placeBalancePreview = () => {
  const details = balanceDetails.value
  if (!balanceDetailsOpen.value || balanceDetailsPinned.value || !details) return
  const card = details.closest('.balance-card')?.getBoundingClientRect()
  if (!card) return
  const viewportWindow = details.ownerDocument.defaultView
  const viewport = viewportWindow.visualViewport
  const top = viewport?.offsetTop ?? 0
  const bottom = top + (viewport?.height ?? viewportWindow.innerHeight)
  const height = details.getBoundingClientRect().height
  const gap = Number.parseFloat(viewportWindow.getComputedStyle(details).getPropertyValue('--balance-overlay-gap')) || 0
  const above = card.top - top
  const below = bottom - card.bottom
  balancePreviewBelow.value = above < height + gap && below > above
}
const openBalanceDetails = () => {
  if (balanceDetailsOpen.value) return
  balanceDetailsOpen.value = true
  // Hover can open the details without bringing focus to the trigger.
  balanceEscapeDocument = pageRoot()?.ownerDocument
  balanceEscapeDocument?.addEventListener('keydown', onBalanceEscape)
  nextTick(placeBalancePreview)
}
const revealPinnedBalanceDetails = () => {
  if (!balanceDetailsPinned.value || !balanceDetails.value) return
  // Only explicit expansion may scroll; a floating preview leaves the page in place.
  const viewportWindow = balanceDetails.value.ownerDocument.defaultView
  const viewport = viewportWindow.visualViewport
  const bottom = (viewport?.offsetTop ?? 0) + (viewport?.height ?? viewportWindow.innerHeight)
  const rect = balanceDetails.value.getBoundingClientRect()
  if (rect.bottom > bottom) viewportWindow.scrollBy({ top: Math.ceil(rect.bottom - bottom), behavior: 'instant' })
}
const onBalancePointerEnter = event => {
  if (event.pointerType !== 'mouse') return
  balanceMouseInside = true
  openBalanceDetails()
}
const onBalancePointerLeave = event => {
  if (event.pointerType !== 'mouse') return
  balanceMouseInside = false
  if (!balanceDetailsPinned.value) closeBalanceDetails()
}
const onBalanceFocus = event => { if (event.currentTarget.matches(':focus-visible')) openBalanceDetails() }
const toggleBalanceDetails = event => {
  const mouseClick = event.pointerType === 'mouse' ||
    (!event.pointerType && event.detail > 0 && balanceMouseInside)
  balanceDetailsPinned.value = !balanceDetailsPinned.value
  if (balanceDetailsPinned.value) {
    openBalanceDetails()
    nextTick(revealPinnedBalanceDetails)
  } else if (!mouseClick || !balanceMouseInside) {
    closeBalanceDetails()
  } else {
    nextTick(placeBalancePreview)
  }
}
const reset = () => {
  balanceMouseInside = false
  closeBalanceDetails()
}
defineExpose({ reset })
onBeforeUnmount(reset)
</script>

<style scoped>
.summary-label {
  color: var(--console-muted, #62766e);
  font-size: 13px;
}

.summary-value {
  margin-top: 10px;
  color: var(--console-text, #172b27);
  font-size: 21px;
  font-weight: 700;
  overflow-wrap: anywhere;
}

.summary-hint {
  margin-top: 6px;
  color: var(--console-muted, #62766e);
  font-size: 12px;
  line-height: 1.6;
  overflow-wrap: anywhere;
}

.balance-card {
  position: relative;
  min-width: 0;
  border: 1px solid var(--console-border, #dce5e1);
  border-radius: var(--console-radius, 12px);
  box-shadow: none;
}
.balance-card :deep(.ant-card-body) { min-height: 104px; padding: 18px; }
.balance-trigger {
  position: relative;
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  width: 100%;
  margin: 0;
  padding: 0 16px 0 0;
  border: 0;
  background: transparent;
  text-align: left;
  cursor: pointer;
}
.balance-trigger:focus-visible {
  outline: 2px solid currentColor;
  outline-offset: 4px;
  border-radius: 4px;
}
.balance-trigger .summary-value { max-width: 100%; }
.balance-chevron {
  position: absolute;
  inset-inline-end: 0;
  inset-block-start: 0;
  color: var(--console-muted, #62766e);
}
.balance-details {
  display: grid;
  grid-template-columns: minmax(5em, 1fr) minmax(0, auto);
  gap: 8px 10px;
  margin: 12px 0 0;
  padding: 10px;
  border: 1px solid var(--console-border, #dce5e1);
  border-radius: 8px;
  background: var(--console-surface-secondary, #f8faf9);
  font-size: 12px;
}
.balance-details--overlay {
  --balance-overlay-gap: 8px;
  position: absolute;
  z-index: 10;
  inset-block-end: calc(100% + var(--balance-overlay-gap));
  inset-inline: 0;
  margin: 0;
  background: var(--console-surface, #fff);
  box-shadow: 0 8px 28px rgba(0, 0, 0, .12);
}
.balance-details--overlay::before {
  /* Bridge the gap so the preview stays open while the pointer moves into it. */
  content: '';
  position: absolute;
  inset-block-start: 100%;
  inset-inline: 0;
  block-size: var(--balance-overlay-gap);
}
.balance-details--below {
  inset-block-start: calc(100% + var(--balance-overlay-gap));
  inset-block-end: auto;
}
.balance-details--below::before {
  inset-block-start: auto;
  inset-block-end: 100%;
}
.balance-details dd {
  max-width: 100%;
  margin: 0;
  text-align: end;
  font-weight: 600;
  overflow-wrap: anywhere;
}

@media (max-width: 640px) {
  .balance-card :deep(.ant-card-body) { min-height: 0; padding: 14px; }
  .summary-value { margin-top: 6px; }
}
</style>
