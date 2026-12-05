<template>
  <a-popover title="余额组成" :trigger="['hover', 'focus', 'click']">
    <template #content>
      <dl class="wallet-breakdown" data-admin-balance-breakdown>
        <dt>普通余额（充值本金）</dt><dd>{{ amounts.ordinary }}</dd>
        <dt>赠送余额</dt><dd>{{ amounts.gift }}</dd>
        <dt>脚本冻结余额</dt><dd>{{ amounts.frozen }}</dd>
      </dl>
    </template>
    <button
      type="button"
      class="wallet-total"
      data-admin-balance-total
      :aria-label="`总余额 ${amounts.total}，查看余额组成`"
    >{{ amounts.total }}</button>
  </a-popover>
</template>

<script setup>
import { computed } from 'vue'
import { buildAdminUserBalance } from '@/utils/adminUserBalance.mjs'

const props = defineProps({ account: { type: Object, required: true } })
const amounts = computed(() => buildAdminUserBalance(props.account))
</script>

<style scoped>
.wallet-total { padding: 0; max-width: 100%; background: none; color: inherit; font: inherit; border: 0; cursor: pointer; overflow-wrap: anywhere; text-align: left; text-decoration: underline dotted; }
.wallet-total:focus-visible { outline: 2px solid var(--focus); outline-offset: 3px; }
.wallet-breakdown { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, auto); gap: 6px 14px; margin: 0; }
.wallet-breakdown dd { margin: 0; font-weight: 600; text-align: end; overflow-wrap: anywhere; }
</style>
