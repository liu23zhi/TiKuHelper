import { computed, ref, unref, watch } from 'vue'

const TABLE_PREF_VERSION = 2
const TABLE_PREF_PREFIX = 'tikuhelper:table:v2:'
const LEGACY_COLUMN_PREF_PREFIX = 'tikuhelper:columns:v1:'
const MAX_STORED_BYTES = 16384
const ALLOWED_DENSITIES = new Set(['middle', 'small'])

export function valueOf(value) {
  return typeof value === 'function' ? value() : unref(value)
}

export function browserLocalStorage() {
  try {
    return typeof window === 'undefined' ? null : window.localStorage
  } catch {
    return null
  }
}

export function buildTablePreferenceScope(user, suffix = '') {
  const rawId = user?.id
  if (typeof rawId !== 'number' && (typeof rawId !== 'string' || !/^[0-9]+$/.test(rawId.trim()))) {
    return ''
  }
  const id = Number(rawId)
  if (!Number.isSafeInteger(id) || id <= 0 || id > 2147483647) {
    return ''
  }
  const role = String(user?.role || '').trim().toLowerCase() === 'admin' ? 'admin' : 'user'
  const extra = String(suffix || '').trim()
  return extra ? `id:${id}:role:${role}:${extra}` : `id:${id}:role:${role}`
}

export function buildTablePreferenceStorageKey(pageKey, scope) {
  const identity = String(scope || '').trim()
  const key = String(pageKey || '').trim()
  if (!identity || !key) return ''
  return `${TABLE_PREF_PREFIX}${key}:${encodeURIComponent(identity)}`
}

export function buildLegacyColumnStorageKey(pageKey, scope) {
  const identity = String(scope || '').trim()
  const key = String(pageKey || '').trim()
  if (!identity || !key) return ''
  return `${LEGACY_COLUMN_PREF_PREFIX}${key}:${encodeURIComponent(identity)}`
}

function sanitizeKeyArray(value) {
  if (!Array.isArray(value) || value.length > 256) return null
  if (!value.every(item => typeof item === 'string' && item.length > 0 && item.length <= 128)) return null
  return [...new Set(value)]
}

function parseTablePreferenceRecord(raw) {
  if (!raw || typeof raw !== 'string' || raw.length > MAX_STORED_BYTES) return null
  try {
    const saved = JSON.parse(raw)
    if (!saved || typeof saved !== 'object' || Array.isArray(saved)) return null
    if (saved.version === 1) {
      const selectedKeys = sanitizeKeyArray(saved.selectedKeys)
      return selectedKeys ? { version: TABLE_PREF_VERSION, selectedKeys } : null
    }
    if (saved.version !== TABLE_PREF_VERSION) return null
    const record = { version: TABLE_PREF_VERSION }
    if (Number.isInteger(saved.pageSize) && saved.pageSize > 0 && saved.pageSize <= 1000) {
      record.pageSize = saved.pageSize
    }
    if (typeof saved.density === 'string' && ALLOWED_DENSITIES.has(saved.density)) {
      record.density = saved.density
    }
    const selectedKeys = sanitizeKeyArray(saved.selectedKeys)
    if (selectedKeys) record.selectedKeys = selectedKeys
    const orderedKeys = sanitizeKeyArray(saved.orderedKeys)
    if (orderedKeys) record.orderedKeys = orderedKeys
    return record
  } catch {
    return null
  }
}

export function readTablePreferenceRecord({ pageKey, scope, storage = browserLocalStorage(), legacyPageKey = '' }) {
  const v2Key = buildTablePreferenceStorageKey(pageKey, scope)
  if (!v2Key || !storage) return null
  try {
    const rawV2 = storage.getItem(v2Key)
    const parsedV2 = parseTablePreferenceRecord(rawV2)
    if (parsedV2) return parsedV2
  } catch {
    return null
  }
  const legacyKey = buildLegacyColumnStorageKey(legacyPageKey || pageKey, scope)
  if (!legacyKey) return null
  try {
    const rawLegacy = storage.getItem(legacyKey)
    return parseTablePreferenceRecord(rawLegacy)
  } catch {
    return null
  }
}

export function patchTablePreferenceRecord({ pageKey, scope, patch, storage = browserLocalStorage() }) {
  const v2Key = buildTablePreferenceStorageKey(pageKey, scope)
  if (!v2Key || !storage) return
  const existing = readTablePreferenceRecord({ pageKey, scope, storage }) || { version: TABLE_PREF_VERSION }
  const next = { ...existing, version: TABLE_PREF_VERSION }
  for (const [field, value] of Object.entries(patch || {})) {
    if (value === undefined || value === null) {
      delete next[field]
    } else if (field === 'pageSize') {
      if (Number.isInteger(value) && value > 0 && value <= 1000) next.pageSize = value
    } else if (field === 'density') {
      if (typeof value === 'string' && ALLOWED_DENSITIES.has(value)) next.density = value
    } else if (field === 'selectedKeys' || field === 'orderedKeys') {
      const sanitized = sanitizeKeyArray(value)
      if (sanitized) next[field] = sanitized
    }
  }
  const meaningfulKeys = Object.keys(next).filter(key => key !== 'version')
  const legacyKey = buildLegacyColumnStorageKey(pageKey, scope)
  try {
    if (meaningfulKeys.length === 0) {
      storage.removeItem(v2Key)
    } else {
      storage.setItem(v2Key, JSON.stringify(next))
    }
    if (legacyKey && (Object.hasOwn(patch || {}, 'selectedKeys') || Object.hasOwn(patch || {}, 'orderedKeys'))) {
      storage.removeItem(legacyKey)
    }
  } catch {
    // Storage may be unavailable or quota-limited; keep the active session usable.
  }
}

function normalizeAllowedSizes(allowedPageSizes, fallback) {
  const list = (Array.isArray(allowedPageSizes) ? allowedPageSizes : [])
    .map(item => Number(item))
    .filter(item => Number.isInteger(item) && item > 0 && item <= 1000)
  if (!list.includes(fallback) && Number.isInteger(fallback) && fallback > 0) {
    list.push(fallback)
  }
  return [...new Set(list)]
}

/**
 * Non-sensitive UI pagination preference (persisted in localStorage, isolated by id:role,
 * retained across logout/relogin for the same account+role).
 */
export function useTablePaginationPreferences({
  pageKey,
  scope,
  pagination = null,
  defaultPageSize = 20,
  allowedPageSizes = [10, 20, 50, 100],
  storage = browserLocalStorage(),
}) {
  const fallbackSize = Number.isInteger(Number(defaultPageSize)) && Number(defaultPageSize) > 0
    ? Number(defaultPageSize)
    : 20
  const allowed = computed(() => normalizeAllowedSizes(valueOf(allowedPageSizes), fallbackSize))
  const resolvedScope = computed(() => String(valueOf(scope) || '').trim())
  const scopeKey = computed(() => buildTablePreferenceStorageKey(pageKey, resolvedScope.value))
  const pageSize = ref(fallbackSize)
  let restoring = false
  let activeScope = ''

  const isAllowedSize = value => {
    const parsed = Number(value)
    return Number.isInteger(parsed) && allowed.value.includes(parsed)
  }

  const restore = () => {
    restoring = true
    activeScope = resolvedScope.value
    try {
      const currentScope = activeScope
      let nextSize = fallbackSize
      if (currentScope) {
        const saved = readTablePreferenceRecord({ pageKey, scope: currentScope, storage })
        if (saved && isAllowedSize(saved.pageSize)) {
          nextSize = saved.pageSize
        }
      }
      pageSize.value = nextSize
      if (pagination && typeof pagination === 'object') {
        pagination.pageSize = nextSize
      }
    } finally {
      restoring = false
    }
  }

  watch(resolvedScope, restore, { immediate: true, flush: 'sync' })

  const setPageSize = nextValue => {
    const parsed = Number(nextValue)
    if (!isAllowedSize(parsed)) return pageSize.value
    pageSize.value = parsed
    if (pagination && typeof pagination === 'object' && pagination.pageSize !== parsed) {
      pagination.pageSize = parsed
    }
    if (activeScope && activeScope === resolvedScope.value) {
      patchTablePreferenceRecord({
        pageKey,
        scope: activeScope,
        patch: { pageSize: parsed },
        storage,
      })
    }
    return parsed
  }

  if (pagination && typeof pagination === 'object') {
    watch(() => pagination.pageSize, next => {
      if (restoring || !activeScope || activeScope !== resolvedScope.value) return
      const parsed = Number(next)
      if (!isAllowedSize(parsed)) return
      if (pageSize.value !== parsed) pageSize.value = parsed
      patchTablePreferenceRecord({
        pageKey,
        scope: activeScope,
        patch: { pageSize: parsed },
        storage,
      })
    }, { flush: 'sync' })
  }

  const applyTableChange = (targetPagination, nextPagination) => {
    const target = targetPagination || pagination
    if (!target || typeof target !== 'object') return { current: 1, pageSize: pageSize.value, sizeChanged: false }
    const requestedSize = Number(nextPagination?.pageSize)
    const nextSize = isAllowedSize(requestedSize) ? requestedSize : target.pageSize
    const sizeChanged = nextSize !== target.pageSize
    const nextCurrent = sizeChanged ? 1 : (Number(nextPagination?.current) || 1)
    target.current = nextCurrent
    target.pageSize = nextSize
    setPageSize(nextSize)
    return { current: nextCurrent, pageSize: nextSize, sizeChanged }
  }

  const syncResponsePageSize = (targetPagination, responsePageSize) => {
    const target = targetPagination || pagination
    if (!target || typeof target !== 'object') return
    const parsed = Number(responsePageSize)
    if (Number.isInteger(parsed) && parsed > 0 && isAllowedSize(parsed)) {
      target.pageSize = parsed
    }
  }

  return {
    pageSize,
    scopeKey,
    setPageSize,
    restore,
    applyTableChange,
    syncResponsePageSize,
  }
}

export function useTableDensityPreference({
  pageKey,
  scope,
  defaultDensity = 'middle',
  storage = browserLocalStorage(),
}) {
  const fallback = ALLOWED_DENSITIES.has(defaultDensity) ? defaultDensity : 'middle'
  const resolvedScope = computed(() => String(valueOf(scope) || '').trim())
  const scopeKey = computed(() => buildTablePreferenceStorageKey(pageKey, resolvedScope.value))
  const density = ref(fallback)

  const restore = () => {
    const currentScope = resolvedScope.value
    if (!currentScope) {
      density.value = fallback
      return
    }
    const saved = readTablePreferenceRecord({ pageKey, scope: currentScope, storage })
    density.value = saved?.density && ALLOWED_DENSITIES.has(saved.density) ? saved.density : fallback
  }

  watch(resolvedScope, restore, { immediate: true, flush: 'sync' })

  const setDensity = next => {
    if (!ALLOWED_DENSITIES.has(next)) return density.value
    density.value = next
    if (resolvedScope.value) {
      patchTablePreferenceRecord({
        pageKey,
        scope: resolvedScope.value,
        patch: { density: next },
        storage,
      })
    }
    return next
  }

  return { density, scopeKey, setDensity, restore }
}
