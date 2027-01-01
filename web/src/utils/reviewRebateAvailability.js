import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { getReviewRebateAvailability } from '../api/ReviewRebateApi'
import { getCurrentUserLogoutEpoch, isAdminUser, useCurrentUserDisplay } from './currentUser'
import { currentUserIdentity } from './currentUserScope'

const availabilityChanged = 'review-rebate-availability-changed'
const EVENT_COOLDOWN_MS = 5_000
const hubs = new WeakMap()

export function notifyReviewRebateAvailabilityChanged() {
  window.dispatchEvent(new Event(availabilityChanged))
}

function getHub(host) {
  let hub = hubs.get(host)
  if (hub) return hub

  hub = {
    consumers: new Set(),
    pending: null,
    cached: { actor: '', enabled: false, at: 0 },
    lastEventRefreshAt: 0,
    listening: false,
    activeActor() {
      for (const consumer of hub.consumers) {
        const id = consumer.actor()
        if (id) return id
      }
      return ''
    },
    publish(actorId, value) {
      for (const consumer of hub.consumers) {
        if (consumer.actor() === actorId) consumer.setEnabled(value)
      }
    },
    abortPending() {
      hub.pending?.controller.abort()
      hub.pending = null
    },
    resetAll() {
      hub.abortPending()
      hub.cached = { actor: '', enabled: false, at: 0 }
      hub.lastEventRefreshAt = 0
      for (const consumer of hub.consumers) consumer.setEnabled(false)
    },
    async refresh(source = 'mount') {
      const actorId = hub.activeActor()
      if (!actorId) return
      if (hub.pending) {
        if (hub.pending.actor === actorId) return
        hub.abortPending()
      }
      if (source === 'event' && hub.lastEventRefreshAt > 0
        && hub.cached.actor === actorId
        && Date.now() - hub.lastEventRefreshAt < EVENT_COOLDOWN_MS) {
        return
      }
      if (source === 'mount' && hub.cached.actor === actorId && hub.cached.at > 0
        && Date.now() - hub.cached.at < EVENT_COOLDOWN_MS) {
        hub.publish(actorId, hub.cached.enabled)
        return
      }
      const controller = new AbortController()
      const entry = { actor: actorId, controller }
      hub.pending = entry
      try {
        const result = await getReviewRebateAvailability(controller.signal)
        if (hub.pending !== entry) return
        const nextEnabled = result?.status === 200 && result.data?.enabled === true
        const now = Date.now()
        hub.cached = { actor: actorId, enabled: nextEnabled, at: result?.status === 200 ? now : 0 }
        if (source === 'event' && result?.status === 200) hub.lastEventRefreshAt = now
        hub.publish(actorId, nextEnabled)
      } catch {
        if (hub.pending !== entry) return
        hub.cached = { actor: '', enabled: false, at: 0 }
        hub.publish(actorId, false)
      } finally {
        if (hub.pending === entry) hub.pending = null
      }
    },
    onAvailabilityChanged() {
      hub.resetAll()
      void hub.refresh('changed')
    },
    onVisibleOrFocus() {
      if (document.visibilityState !== 'hidden') void hub.refresh('event')
    },
    attach() {
      if (hub.listening) return
      hub.listening = true
      host.addEventListener(availabilityChanged, hub.onAvailabilityChanged)
      host.addEventListener('focus', hub.onVisibleOrFocus)
      document.addEventListener('visibilitychange', hub.onVisibleOrFocus)
    },
    detach() {
      if (!hub.listening) return
      hub.listening = false
      hub.resetAll()
      host.removeEventListener(availabilityChanged, hub.onAvailabilityChanged)
      host.removeEventListener('focus', hub.onVisibleOrFocus)
      document.removeEventListener('visibilitychange', hub.onVisibleOrFocus)
      if (hubs.get(host) === hub) hubs.delete(host)
    },
  }
  hubs.set(host, hub)
  return hub
}

export function useReviewRebateAvailability(getCurrentUser) {
  const enabled = ref(false)
  const { currentUser: storedCurrentUser } = useCurrentUserDisplay()
  const host = window
  let mounted = false

  function canRead(user) {
    const status = String(user?.status ?? '').trim().toLowerCase()
    return !['banned', 'disabled', '0'].includes(status)
  }

  function actor() {
    const user = getCurrentUser()
    const stored = storedCurrentUser.value
    const identity = currentUserIdentity(user)
    return identity && identity === currentUserIdentity(stored) && canRead(user) && canRead(stored) ? identity : ''
  }

  const consumer = {
    actor,
    setEnabled(value) { enabled.value = value },
  }

  function onConsumerIdentityChanged() {
    enabled.value = false
    if (!mounted) return
    const hub = hubs.get(host)
    if (!hub) return
    hub.abortPending()
    hub.cached = { actor: '', enabled: false, at: 0 }
    hub.lastEventRefreshAt = 0
    void hub.refresh('change')
  }

  watch([actor, () => isAdminUser(getCurrentUser()), getCurrentUserLogoutEpoch], onConsumerIdentityChanged, { flush: 'sync' })
  onMounted(() => {
    mounted = true
    const hub = getHub(host)
    hub.consumers.add(consumer)
    hub.attach()
    void hub.refresh('mount')
  })
  onBeforeUnmount(() => {
    mounted = false
    enabled.value = false
    const hub = hubs.get(host)
    if (!hub) return
    hub.consumers.delete(consumer)
    if (hub.consumers.size === 0) hub.detach()
  })
  return enabled
}
