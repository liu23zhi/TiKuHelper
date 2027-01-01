<template>
  <a-popover v-model:open="open" trigger="click" :placement="popoverPlacement">
    <template #content>
      <section
        :id="panelId"
        ref="panelRef"
        class="column-settings-panel"
        :style="{ maxHeight: `${panelMaxHeight}px` }"
        aria-label="显示列与顺序设置"
        @keydown.esc="dismissPanel"
        @keydown.tab="handleTab"
      >
        <div class="column-settings-actions">
          <a-button v-if="priorityKeys.length" size="small" @click="choosePriority">常用列</a-button>
          <a-button v-if="showAllButton" size="small" @click="chooseAll">全部列</a-button>
          <a-button v-if="canReorder" size="small" :disabled="!hasCustomOrder" @click="resetOrder">重置顺序</a-button>
          <a-button size="small" @click="reset">{{ resetLabel }}</a-button>
        </div>

        <div v-for="section in visibleSections" :key="section.bucket" class="column-settings-section">
          <div v-if="showSectionHeaders" class="column-settings-section__title">{{ section.title }}</div>
          <ol class="column-settings-list column-settings-options" :aria-label="section.title">
            <li
              v-for="(option, index) in section.items"
              :key="option.key"
              :data-column-key="option.key"
              :data-column-bucket="section.bucket"
              class="column-settings-row"
              :class="{
                'is-sortable': canDragRow(section),
                'is-hidden': !selectedSet.has(option.key),
                'is-dragging': draggingKey === option.key,
                'is-drop-target': dropTargetKey === option.key && draggingKey !== option.key,
              }"
              :draggable="canDragRow(section)"
              @dragstart="startDrag($event, section.bucket, option.key)"
              @dragenter.prevent="dragOver($event, section.bucket, option.key)"
              @dragover.prevent="dragOver($event, section.bucket, option.key)"
              @drop.prevent="drop(section.bucket, option.key)"
              @dragend="clearDrag"
            >
              <button
                v-if="canReorder"
                type="button"
                class="column-settings-handle"
                :disabled="!canDragRow(section)"
                :aria-label="`拖动${option.label}调整顺序，也可使用上下方向键`"
                :title="canDragRow(section) ? '拖动调整左右顺序' : '固定位置不可拖动'"
                @pointerdown="startPointerDrag($event, section.bucket, option.key, canDragRow(section))"
                @pointermove="pointerMove"
                @pointerup="finishPointerDrag"
                @pointercancel="clearDrag"
                @keydown.up.prevent="moveInBucket(section.bucket, index, index - 1, $event)"
                @keydown.down.prevent="moveInBucket(section.bucket, index, index + 1, $event)"
              >⋮⋮</button>
              <a-checkbox
                class="column-settings-checkbox"
                :checked="selectedSet.has(option.key)"
                :value="option.key"
                :disabled="option.disabled"
                @change="toggleKey(option.key, $event?.target?.checked)"
              >{{ option.label }}</a-checkbox>
              <span v-if="option.disabled" class="column-settings-tag">必需</span>
              <span v-else-if="option.fixed" class="column-settings-tag">固定</span>
              <span v-if="canDragRow(section)" class="column-settings-step">
                <button
                  type="button"
                  class="column-settings-step-btn"
                  :disabled="index === 0"
                  :aria-label="`${option.label}左移一位`"
                  title="左移一位"
                  @click="moveInBucket(section.bucket, index, index - 1, $event)"
                >↑</button>
                <button
                  type="button"
                  class="column-settings-step-btn"
                  :disabled="index === section.items.length - 1"
                  :aria-label="`${option.label}右移一位`"
                  title="右移一位"
                  @click="moveInBucket(section.bucket, index, index + 1, $event)"
                >↓</button>
              </span>
            </li>
          </ol>
        </div>

        <p class="column-settings-hint">{{ canReorder ? '勾选控制显隐，拖动或按上下键调整表格左右顺序；必需列与固定列受保护，原始数据和权限不变。' : '仅调整表格显示；必需列保留，原始数据和权限不变。' }}</p>
        <span class="sr-only" role="status" aria-live="polite">{{ announcement }}</span>
      </section>
    </template>
    <a-button
      ref="triggerRef"
      class="table-column-settings"
      :aria-controls="panelId"
      :aria-expanded="open"
      aria-label="列设置"
      @pointerdown="updatePopoverViewportPlacement"
      @click="updatePopoverViewportPlacement"
      @keydown.enter="updatePopoverViewportPlacement"
      @keydown.space="updatePopoverViewportPlacement"
      @keydown.esc="dismissPanel"
      @keydown.tab="handleTab"
    >
      <SettingOutlined aria-hidden="true" /><span>列设置</span>
    </a-button>
  </a-popover>
</template>

<script>
import { Button, Checkbox, Popover } from 'ant-design-vue'
import { SettingOutlined } from '@ant-design/icons-vue'
import { computed, defineComponent, getCurrentInstance, nextTick, onBeforeUnmount, ref, useId, watch } from 'vue'

const SECTION_TITLES = {
  leftFixed: '固定在左侧',
  scrollable: '可调序业务列',
  rightFixed: '固定在右侧',
}

export default defineComponent({
  name: 'TableColumnSettings',
  components: { AButton: Button, ACheckbox: Checkbox, APopover: Popover, SettingOutlined },
  props: {
    modelValue: { type: Array, default: () => [] },
    options: { type: Array, default: () => [] },
    contextKey: { type: String, default: '' },
    priorityKeys: { type: Array, default: () => [] },
    sortable: { type: Boolean, default: true },
    hasCustomOrder: { type: Boolean, default: false },
    showAllButton: { type: Boolean, default: false },
    resetLabel: { type: String, default: '恢复全部列' },
  },
  emits: ['update:modelValue', 'update:order', 'reset', 'reset-order', 'show-all'],
  setup(props, { emit }) {
    const open = ref(false)
    const triggerRef = ref(null)
    const panelRef = ref(null)
    const popoverPlacement = ref('bottomRight')
    const panelMaxHeight = ref(520)
    const panelId = 'column-settings-' + useId()
    const draggingKey = ref('')
    const draggingBucket = ref('')
    const dropTargetKey = ref('')
    const announcement = ref('')
    let pointerActive = false
    let alive = true
    let openedContext = null

    const updatePopoverViewportPlacement = () => {
      if (typeof window === 'undefined') return
      const raw = triggerRef.value
      const triggerEl = raw?.$el instanceof Element ? raw.$el : (raw instanceof Element ? raw : null)
      const viewportHeight = Number(window.innerHeight || 0)
      if (!triggerEl || viewportHeight <= 0) {
        popoverPlacement.value = 'bottomRight'
        panelMaxHeight.value = 520
        return
      }
      const rect = triggerEl.getBoundingClientRect()
      const chromePadding = 48
      const spaceBelow = Math.max(0, viewportHeight - rect.bottom - chromePadding)
      const spaceAbove = Math.max(0, rect.top - chromePadding)
      const preferredHeight = Math.min(520, Math.floor(viewportHeight * 0.65))
      const above = spaceBelow < Math.min(360, preferredHeight) && spaceAbove > spaceBelow
      popoverPlacement.value = above ? 'topRight' : 'bottomRight'
      panelMaxHeight.value = Math.min(preferredHeight, Math.floor(above ? spaceAbove : spaceBelow))
    }

    watch(open, (value, _, onCleanup) => {
      openedContext = value ? props.contextKey : null
      if (!value) return
      updatePopoverViewportPlacement()
      window.addEventListener('resize', updatePopoverViewportPlacement)
      window.addEventListener('scroll', updatePopoverViewportPlacement, { passive: true })
      onCleanup(() => {
        window.removeEventListener('resize', updatePopoverViewportPlacement)
        window.removeEventListener('scroll', updatePopoverViewportPlacement)
      })
    }, { flush: 'sync' })
    watch(() => props.contextKey, () => { open.value = false; openedContext = null; clearDrag() }, { flush: 'sync' })
    onBeforeUnmount(() => { alive = false; open.value = false; openedContext = null; clearDrag() })

    const owns = () => alive && open.value && openedContext === props.contextKey
    const dismissPanel = event => {
      if (!owns()) return
      event.stopPropagation()
      open.value = false
      triggerRef.value?.focus()
    }
    // The popover is teleported to body. Preserve the trigger's place in the
    // page's Tab order without trapping focus in the column list.
    const handleTab = event => {
      if (!owns()) return
      const controls = panelRef.value?.querySelectorAll('button:enabled, input:enabled')
      if (!controls?.length) return
      if (event.currentTarget !== panelRef.value) {
        if (event.shiftKey) open.value = false
        else {
          event.preventDefault()
          controls[0].focus()
        }
      } else if (event.target === controls[event.shiftKey ? 0 : controls.length - 1]) {
        if (event.shiftKey) event.preventDefault()
        dismissPanel(event)
      }
    }
    const selectedSet = computed(() => new Set((Array.isArray(props.modelValue) ? props.modelValue : []).map(String)))

    const normalizedOptions = computed(() => (Array.isArray(props.options) ? props.options : []).map(option => ({
      ...option,
      key: String(option.key),
      bucket: option.bucket || (option.fixed ? 'rightFixed' : 'scrollable'),
      fixed: Boolean(option.fixed || (option.bucket && option.bucket !== 'scrollable')),
    })))

    const visibleSections = computed(() => {
      const grouped = { leftFixed: [], scrollable: [], rightFixed: [] }
      for (const option of normalizedOptions.value) {
        const bucket = grouped[option.bucket] ? option.bucket : 'scrollable'
        grouped[bucket].push(option)
      }
      return ['leftFixed', 'scrollable', 'rightFixed']
        .filter(bucket => grouped[bucket].length > 0)
        .map(bucket => ({ bucket, title: SECTION_TITLES[bucket], items: grouped[bucket] }))
    })

    const instance = getCurrentInstance()
    const showSectionHeaders = computed(() => visibleSections.value.length > 1)
    const hasOrderHandler = computed(() => {
      const vnodeProps = instance?.vnode?.props || {}
      return typeof vnodeProps['onUpdate:order'] === 'function' || typeof vnodeProps.onUpdateOrder === 'function'
    })
    const canReorder = computed(() => props.sortable && (hasOrderHandler.value || props.hasCustomOrder))
    const canDragRow = section => canReorder.value && section.items.length > 1

    const clearDrag = () => {
      draggingKey.value = ''
      draggingBucket.value = ''
      dropTargetKey.value = ''
      pointerActive = false
    }

    const update = keys => { if (owns()) emit('update:modelValue', keys) }
    const toggleKey = (key, checked) => {
      if (!owns()) return
      const next = new Set(selectedSet.value)
      if (checked) next.add(key)
      else next.delete(key)
      const ordered = normalizedOptions.value.map(item => item.key).filter(item => next.has(item))
      emit('update:modelValue', ordered)
    }

    const emitBucketOrder = (bucket, nextBucketKeys) => {
      if (!owns()) return
      const buckets = { leftFixed: [], scrollable: [], rightFixed: [] }
      for (const section of visibleSections.value) {
        buckets[section.bucket] = section.bucket === bucket
          ? nextBucketKeys
          : section.items.map(item => item.key)
      }
      emit('update:order', [...buckets.leftFixed, ...buckets.scrollable, ...buckets.rightFixed])
    }

    const moveInBucket = (bucket, from, to, event) => {
      if (!owns()) return
      const section = visibleSections.value.find(item => item.bucket === bucket)
      if (!section || from === to || from < 0 || to < 0 || from >= section.items.length || to >= section.items.length) return
      const keys = section.items.map(item => item.key)
      const movedOption = section.items[from]
      const [moved] = keys.splice(from, 1)
      keys.splice(to, 0, moved)
      const focusTarget = event?.currentTarget
      const ownsFocus = focusTarget && document.activeElement === focusTarget
      emitBucketOrder(bucket, keys)
      announcement.value = `${movedOption.label}已移到第 ${to + 1} 列`
      if (ownsFocus) {
        nextTick(() => {
          if (alive && focusTarget.isConnected && (document.activeElement === focusTarget || document.activeElement === document.body)) {
            focusTarget.focus()
          }
        })
      }
    }

    const startDrag = (event, bucket, key) => {
      if (!canReorder.value || pointerActive) { event.preventDefault(); return }
      draggingKey.value = key
      draggingBucket.value = bucket
      if (event.dataTransfer) {
        event.dataTransfer.effectAllowed = 'move'
        event.dataTransfer.setData('text/plain', key)
      }
    }

    const dragOver = (event, bucket, key) => {
      if (!draggingKey.value || draggingBucket.value !== bucket) return
      dropTargetKey.value = key
      if (event.dataTransfer) event.dataTransfer.dropEffect = 'move'
    }

    const drop = (bucket, targetKey) => {
      if (!draggingKey.value || draggingBucket.value !== bucket) { clearDrag(); return }
      const section = visibleSections.value.find(item => item.bucket === bucket)
      if (section) {
        const from = section.items.findIndex(item => item.key === draggingKey.value)
        const to = section.items.findIndex(item => item.key === targetKey)
        moveInBucket(bucket, from, to)
      }
      clearDrag()
    }

    const startPointerDrag = (event, bucket, key, allowed) => {
      if (!allowed || event.button !== 0) return
      event.preventDefault()
      draggingKey.value = key
      draggingBucket.value = bucket
      pointerActive = true
      event.currentTarget.setPointerCapture?.(event.pointerId)
    }

    const pointerMove = event => {
      if (!pointerActive) return
      const row = document.elementFromPoint?.(event.clientX, event.clientY)?.closest('.column-settings-row')
      if (row && row.dataset.columnBucket === draggingBucket.value) {
        dropTargetKey.value = row.dataset.columnKey || ''
      } else {
        dropTargetKey.value = ''
      }
    }

    const finishPointerDrag = event => {
      if (!pointerActive) return
      pointerMove(event)
      if (dropTargetKey.value && draggingBucket.value) {
        drop(draggingBucket.value, dropTargetKey.value)
      } else {
        clearDrag()
      }
    }

    const reset = () => { if (owns()) emit('reset') }
    const resetOrder = () => { if (owns()) emit('reset-order') }
    const chooseAll = () => {
      if (!owns()) return
      const vnodeProps = instance?.vnode?.props || {}
      if (typeof vnodeProps.onShowAll === 'function' || typeof vnodeProps['onShow-all'] === 'function') emit('show-all')
      else emit('update:modelValue', normalizedOptions.value.map(item => item.key))
    }
    const choosePriority = () => {
      if (!owns()) return
      const required = normalizedOptions.value.filter(option => option.disabled).map(option => option.key)
      emit('update:modelValue', [...new Set([...props.priorityKeys, ...required])])
    }

    return {
      open, triggerRef, panelRef, popoverPlacement, panelMaxHeight, updatePopoverViewportPlacement, dismissPanel, handleTab,
      panelId, selectedSet, visibleSections, showSectionHeaders, canReorder, canDragRow,
      draggingKey, dropTargetKey, announcement,
      update, toggleKey, moveInBucket, startDrag, dragOver, drop, clearDrag,
      startPointerDrag, pointerMove, finishPointerDrag,
      reset, resetOrder, chooseAll, choosePriority,
    }
  },
})
</script>

<style scoped>
.column-settings-panel { width: min(360px, calc(100vw - 40px)); max-height: min(65vh, 520px); overflow: auto; color: var(--console-text); }
.column-settings-actions { display: flex; flex-wrap: wrap; gap: 6px; margin-bottom: 10px; }
.column-settings-section + .column-settings-section { margin-top: 10px; padding-top: 8px; border-top: 1px dashed var(--console-border, #e5e7eb); }
.column-settings-section__title { margin-bottom: 6px; font-size: 11px; font-weight: 600; color: var(--console-muted); letter-spacing: 0.03em; }
.column-settings-list { display: flex; flex-direction: column; gap: 4px; margin: 0; padding: 0; list-style: none; }
.column-settings-row { display: flex; align-items: center; gap: 6px; min-height: 32px; padding: 3px 6px; border: 1px solid transparent; border-radius: 6px; transition: background-color 0.15s ease, border-color 0.15s ease; }
.column-settings-row.is-sortable { user-select: none; }
.column-settings-row:hover { background: var(--console-subtle, rgba(0, 0, 0, 0.03)); }
.column-settings-row.is-hidden { opacity: 0.65; }
.column-settings-row.is-dragging { opacity: 0.45; }
.column-settings-row.is-drop-target { border-color: var(--console-primary, #1677ff); background: var(--console-selected, rgba(22, 119, 255, 0.08)); }
.column-settings-handle { flex: 0 0 22px; width: 22px; height: 24px; padding: 0; border: 0; border-radius: 4px; background: transparent; color: var(--console-muted); font-size: 13px; line-height: 1; cursor: grab; touch-action: none; user-select: none; }
.column-settings-handle:disabled { cursor: default; opacity: 0.35; }
.column-settings-handle:active:not(:disabled) { cursor: grabbing; }
.column-settings-checkbox { flex: 1; min-width: 0; }
.column-settings-checkbox :deep(.ant-checkbox-wrapper) { margin-inline-start: 0; }
.column-settings-tag { flex: 0 0 auto; padding: 0 5px; border-radius: 4px; font-size: 11px; line-height: 18px; color: var(--console-muted); background: var(--console-subtle, rgba(0, 0, 0, 0.05)); }
.column-settings-step { display: inline-flex; gap: 2px; flex: 0 0 auto; }
.column-settings-step-btn { width: 22px; height: 22px; padding: 0; border: 1px solid var(--console-border, #d9d9d9); border-radius: 4px; background: var(--console-surface, #fff); color: var(--console-text); font-size: 11px; line-height: 1; cursor: pointer; }
.column-settings-step-btn:disabled { opacity: 0.35; cursor: not-allowed; }
.column-settings-hint { margin: 10px 0 0; color: var(--console-muted); font-size: 12px; line-height: 1.5; }
.sr-only { position: absolute; width: 1px; height: 1px; padding: 0; margin: -1px; overflow: hidden; clip: rect(0, 0, 0, 0); white-space: nowrap; border: 0; }
</style>
