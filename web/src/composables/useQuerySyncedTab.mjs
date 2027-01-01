import { computed, inject, ref, unref, watch } from 'vue'
import { routeLocationKey, routerKey } from 'vue-router'

const resolveKeys = validKeys => {
  const raw = typeof validKeys === 'function' ? validKeys() : unref(validKeys)
  return Array.isArray(raw) ? raw.map(String).filter(Boolean) : []
}

/**
 * Tab state synchronized with URL `?tab=<key>` via router.replace (without polluting history).
 * Safely degrades to local reactive state without Vue warnings when rendered without Vue Router.
 */
export function useQuerySyncedTab(validKeysOrOptions, defaultKey = '', queryKey = 'tab') {
  let validKeys = validKeysOrOptions
  if (
    validKeysOrOptions
    && typeof validKeysOrOptions === 'object'
    && !Array.isArray(validKeysOrOptions)
    && !('value' in validKeysOrOptions)
  ) {
    validKeys = validKeysOrOptions.validTabs ?? validKeysOrOptions.validKeys ?? []
    defaultKey = validKeysOrOptions.defaultTab ?? validKeysOrOptions.defaultKey ?? ''
    queryKey = validKeysOrOptions.queryKey ?? 'tab'
  }
  const route = inject(routeLocationKey, null)
  const router = inject(routerKey, null)

  const keys = computed(() => resolveKeys(validKeys))
  const fallbackKey = computed(() => {
    const preferred = String(typeof defaultKey === 'function' ? defaultKey() : unref(defaultKey) || '')
    if (preferred && keys.value.includes(preferred)) return preferred
    return keys.value[0] || preferred
  })

  const readFromRoute = () => {
    const raw = route?.query?.[queryKey]
    const value = Array.isArray(raw) ? String(raw[0] || '') : String(raw || '')
    return value && keys.value.includes(value) ? value : ''
  }

  const activeTab = ref(readFromRoute() || fallbackKey.value)

  watch(
    () => [route?.query?.[queryKey], keys.value.join(',')],
    () => {
      const fromUrl = readFromRoute()
      if (fromUrl) {
        if (activeTab.value !== fromUrl) activeTab.value = fromUrl
        return
      }
      if (!keys.value.includes(activeTab.value)) {
        activeTab.value = fallbackKey.value
      }
    },
    { flush: 'sync' },
  )

  const setActiveTab = nextKey => {
    const normalized = String(nextKey || '')
    if (!normalized || (keys.value.length && !keys.value.includes(normalized))) return
    activeTab.value = normalized
    if (router && route) {
      const currentRaw = route.query?.[queryKey]
      const current = Array.isArray(currentRaw) ? String(currentRaw[0] || '') : String(currentRaw || '')
      if (current !== normalized) {
        const nextQuery = { ...(route.query || {}), [queryKey]: normalized }
        Promise.resolve(router.replace({ query: nextQuery })).catch(() => {})
      }
    }
  }

  return { activeTab, setActiveTab }
}
