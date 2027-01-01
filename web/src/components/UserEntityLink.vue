<template>
  <button
    v-if="canInspect"
    type="button"
    class="user-entity-link"
    :title="`查看用户详情：${formatted}`"
    :aria-label="`查看用户 ${formatted} 详情`"
    @click.stop="handleInspect"
  >
    <span class="user-entity-link__name">{{ displayName }}</span><span v-if="normalizedId" class="user-entity-link__id">（用户id：{{ normalizedId }}）</span>
  </button>
  <span v-else class="user-entity-plain">{{ formatted }}</span>
</template>

<script>
import { computed, defineComponent } from 'vue'
import { formatAdminUserIdentity } from '@/utils/adminUserIdentity.mjs'
import { openUserInspector } from '@/composables/useAdminEntityInspector.mjs'

export default defineComponent({
  name: 'UserEntityLink',
  props: {
    userId: { type: [Number, String], default: null },
    username: { type: String, default: '' },
    clickable: { type: Boolean, default: true },
    emptyText: { type: String, default: '-' },
  },
  emits: ['inspect'],
  setup(props, { emit }) {
    const normalizedId = computed(() => {
      const value = Number(props.userId)
      return Number.isSafeInteger(value) && value > 0 ? value : 0
    })
    const cleanName = computed(() => String(props.username || '').trim())
    const formatted = computed(() => {
      if (!normalizedId.value && !cleanName.value) return props.emptyText
      return formatAdminUserIdentity(cleanName.value, normalizedId.value || undefined)
    })
    const displayName = computed(() => cleanName.value || (normalizedId.value ? '未知用户' : props.emptyText))
    const canInspect = computed(() => props.clickable && normalizedId.value > 0)

    const handleInspect = () => {
      if (!canInspect.value) return
      openUserInspector(normalizedId.value, { username: cleanName.value })
      emit('inspect', { userId: normalizedId.value, username: cleanName.value })
    }

    return { normalizedId, formatted, displayName, canInspect, handleInspect }
  },
})
</script>

<style scoped>
.user-entity-link {
  display: inline-flex;
  align-items: baseline;
  flex-wrap: wrap;
  gap: 0;
  max-width: 100%;
  padding: 1px 4px;
  margin: -1px -4px;
  border: 0;
  border-radius: 4px;
  background: transparent;
  color: var(--console-primary, #1677ff);
  font: inherit;
  cursor: pointer;
  text-align: left;
  transition: background-color 0.15s ease;
}
.user-entity-link:hover,
.user-entity-link:focus-visible {
  background: var(--console-selected, rgba(22, 119, 255, 0.08));
}
.user-entity-link:hover .user-entity-link__name {
  text-decoration: underline;
}
.user-entity-link__name {
  font-weight: 500;
  overflow-wrap: anywhere;
}
.user-entity-link__id {
  font-size: 12px;
  font-variant-numeric: tabular-nums;
  color: var(--console-muted, #64748b);
  overflow-wrap: anywhere;
}
.user-entity-plain {
  overflow-wrap: anywhere;
}
</style>
