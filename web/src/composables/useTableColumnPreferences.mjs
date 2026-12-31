import { computed, ref, watch } from 'vue'
import {
  browserLocalStorage,
  buildTablePreferenceStorageKey,
  patchTablePreferenceRecord,
  readTablePreferenceRecord,
  valueOf,
} from './useTablePreferences.mjs'

const keyOf = column => {
  const key = column?.key ?? column?.dataIndex
  return Array.isArray(key) ? key.join('.') : key === undefined || key === null ? null : String(key)
}

function columnBucketOf(column, pinnedEndSet) {
  const key = keyOf(column)
  if (column?.fixed === 'left' || column?.fixed === true) return 'leftFixed'
  if (column?.fixed === 'right' || (key !== null && pinnedEndSet.has(key))) return 'rightFixed'
  return 'scrollable'
}

// Persist non-sensitive UI column display & order keys only. Available columns
// (including role filtering) stay authoritative. Stored in localStorage under
// id:role scope and retained across logout/relogin for the same account+role.
export function useTableColumnPreferences({
  pageKey,
  columns,
  scope,
  requiredKeys = [],
  priorityKeys = [],
  defaultVisibleKeys = null,
  pinnedEndKeys = [],
  storage = browserLocalStorage(),
}) {
  const selectedChoice = ref(null)
  const orderChoice = ref(null)

  const allColumns = computed(() => Array.isArray(valueOf(columns)) ? valueOf(columns) : [])
  const columnMap = computed(() => {
    const map = new Map()
    for (const column of allColumns.value) {
      const key = keyOf(column)
      if (key !== null && !map.has(key)) map.set(key, column)
    }
    return map
  })
  const sourceKeys = computed(() => [...columnMap.value.keys()])
  const pinnedEndSet = computed(() => {
    const requested = valueOf(pinnedEndKeys)
    return new Set((Array.isArray(requested) ? requested : []).map(String))
  })
  const required = computed(() => {
    const requested = valueOf(requiredKeys)
    const available = sourceKeys.value.filter(key => (Array.isArray(requested) ? requested : []).map(String).includes(key))
    return available.length ? available : sourceKeys.value.slice(0, 1)
  })
  const defaultSelected = computed(() => {
    const configured = valueOf(defaultVisibleKeys)
    if (!Array.isArray(configured) || !configured.length) return sourceKeys.value
    const set = new Set(configured.map(String))
    required.value.forEach(key => set.add(key))
    const matched = sourceKeys.value.filter(key => set.has(key))
    return matched.length ? matched : sourceKeys.value
  })
  const resolvedScope = computed(() => String(valueOf(scope) || '').trim())
  const scopeKey = computed(() => buildTablePreferenceStorageKey(pageKey, resolvedScope.value))

  const sourceBuckets = computed(() => {
    const buckets = { leftFixed: [], scrollable: [], rightFixed: [] }
    for (const key of sourceKeys.value) {
      const column = columnMap.value.get(key)
      buckets[columnBucketOf(column, pinnedEndSet.value)].push(key)
    }
    return buckets
  })

  const normalizeOrder = rawOrder => {
    const buckets = sourceBuckets.value
    if (!Array.isArray(rawOrder) || !rawOrder.length) {
      return [...buckets.leftFixed, ...buckets.scrollable, ...buckets.rightFixed]
    }
    const saved = rawOrder.map(String)
    const orderBucket = bucketKeys => {
      const bucketSet = new Set(bucketKeys)
      const placed = []
      const seen = new Set()
      for (const key of saved) {
        if (bucketSet.has(key) && !seen.has(key)) {
          placed.push(key)
          seen.add(key)
        }
      }
      for (const key of bucketKeys) {
        if (!seen.has(key)) placed.push(key)
      }
      return placed
    }
    return [
      ...orderBucket(buckets.leftFixed),
      ...orderBucket(buckets.scrollable),
      ...orderBucket(buckets.rightFixed),
    ]
  }

  const orderedKeys = computed(() => normalizeOrder(orderChoice.value))
  const defaultOrderedKeys = computed(() => normalizeOrder(null))
  const hasCustomOrder = computed(() => (
    orderedKeys.value.length === defaultOrderedKeys.value.length
    && orderedKeys.value.some((key, index) => key !== defaultOrderedKeys.value[index])
  ))

  const normalizeSelection = selection => {
    const base = Array.isArray(selection) ? selection : defaultSelected.value
    const selected = new Set(base.map(String))
    required.value.forEach(key => selected.add(key))
    return orderedKeys.value.filter(key => selected.has(key))
  }

  watch(resolvedScope, nextScope => {
    selectedChoice.value = null
    orderChoice.value = null
    if (!nextScope) return
    const saved = readTablePreferenceRecord({ pageKey, scope: nextScope, storage })
    if (!saved) return
    if (Array.isArray(saved.selectedKeys)) selectedChoice.value = saved.selectedKeys
    if (Array.isArray(saved.orderedKeys)) orderChoice.value = saved.orderedKeys
  }, { immediate: true, flush: 'sync' })

  const selectedKeys = computed(() => normalizeSelection(selectedChoice.value))

  const visibleColumns = computed(() => {
    const selected = new Set(selectedKeys.value)
    const keyedByKey = columnMap.value
    const orderedVisible = []
    for (const key of orderedKeys.value) {
      if (selected.has(key)) {
        const col = keyedByKey.get(key)
        if (col) orderedVisible.push(col)
      }
    }
    // Preserve unkeyed columns (e.g. anonymous action/expand columns) at their source relative positions.
    const unkeyed = allColumns.value.filter(column => keyOf(column) === null)
    if (!unkeyed.length) return orderedVisible
    const result = [...orderedVisible]
    for (const column of unkeyed) {
      const sourceIndex = allColumns.value.indexOf(column)
      const insertAt = Math.min(sourceIndex, result.length)
      result.splice(insertAt, 0, column)
    }
    return result
  })

  const buildOption = key => {
    const column = columnMap.value.get(key)
    const bucket = columnBucketOf(column, pinnedEndSet.value)
    return {
      key,
      label: typeof column?.title === 'string' ? column.title : column?.columnLabel || key,
      disabled: required.value.includes(key),
      bucket,
      fixed: bucket !== 'scrollable',
    }
  }

  const columnOptions = computed(() => orderedKeys.value.map(buildOption))
  const columnGroups = computed(() => {
    const groups = { leftFixed: [], scrollable: [], rightFixed: [] }
    for (const option of columnOptions.value) {
      groups[option.bucket].push(option)
    }
    return groups
  })

  const persistPatch = patch => {
    if (!resolvedScope.value) return
    patchTablePreferenceRecord({ pageKey, scope: resolvedScope.value, patch, storage })
  }

  const setSelectedKeys = selection => {
    const normalized = normalizeSelection(selection)
    selectedChoice.value = normalized
    persistPatch({ selectedKeys: normalized })
  }

  const setOrderedKeys = nextOrder => {
    const normalized = normalizeOrder(nextOrder)
    orderChoice.value = normalized
    persistPatch({ orderedKeys: normalized })
  }

  const moveColumn = (key, deltaOrTargetKey) => {
    const target = String(key)
    const buckets = {
      leftFixed: columnGroups.value.leftFixed.map(item => item.key),
      scrollable: columnGroups.value.scrollable.map(item => item.key),
      rightFixed: columnGroups.value.rightFixed.map(item => item.key),
    }
    const bucketName = Object.keys(buckets).find(name => buckets[name].includes(target))
    if (!bucketName) return
    const list = [...buckets[bucketName]]
    const from = list.indexOf(target)
    let to = from
    if (typeof deltaOrTargetKey === 'number') {
      to = from + deltaOrTargetKey
    } else if (typeof deltaOrTargetKey === 'string') {
      to = list.indexOf(deltaOrTargetKey)
    }
    if (from < 0 || to < 0 || to >= list.length || from === to) return
    const [moved] = list.splice(from, 1)
    list.splice(to, 0, moved)
    buckets[bucketName] = list
    setOrderedKeys([...buckets.leftFixed, ...buckets.scrollable, ...buckets.rightFixed])
  }

  const resetColumnOrder = () => {
    orderChoice.value = null
    persistPatch({ orderedKeys: null })
  }

  const showAllColumns = () => {
    setSelectedKeys(orderedKeys.value)
  }

  const resetColumns = () => {
    selectedChoice.value = null
    orderChoice.value = null
    persistPatch({ selectedKeys: null, orderedKeys: null })
  }

  const showPriorityColumns = () => {
    const preferred = valueOf(priorityKeys)
    if (Array.isArray(preferred) && preferred.length) setSelectedKeys(preferred)
    else resetColumns()
  }

  return {
    visibleColumns,
    selectedKeys,
    orderedKeys,
    columnOptions,
    columnGroups,
    hasCustomOrder,
    scopeKey,
    setSelectedKeys,
    setOrderedKeys,
    moveColumn,
    resetColumnOrder,
    showAllColumns,
    resetColumns,
    showPriorityColumns,
  }
}
