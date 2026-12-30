import { reactive, readonly } from 'vue'

const state = reactive({
  open: false,
  kind: '', // 'user' | 'request' | 'question' | 'billing' | 'device' | 'order'
  id: '',
  meta: null,
  revision: 0,
})

export function openUserInspector(userId, meta = null) {
  const id = Number(userId)
  if (!Number.isSafeInteger(id) || id <= 0) return false
  state.kind = 'user'
  state.id = String(id)
  state.meta = meta && typeof meta === 'object' ? { ...meta } : null
  state.revision += 1
  state.open = true
  return true
}

export function openRequestTraceInspector(requestId, meta = null) {
  const value = String(requestId || '').trim()
  if (!value || value === '-') return false
  state.kind = 'request'
  state.id = value
  state.meta = meta && typeof meta === 'object' ? { ...meta } : null
  state.revision += 1
  state.open = true
  return true
}

export function openQuestionInspector(qid, meta = null) {
  const id = Number(qid)
  if (!Number.isSafeInteger(id) || id <= 0) return false
  state.kind = 'question'
  state.id = String(id)
  state.meta = meta && typeof meta === 'object' ? { ...meta } : null
  state.revision += 1
  state.open = true
  return true
}

export function openBillingInspector(billingId, meta = null) {
  const id = Number(billingId)
  if (!Number.isSafeInteger(id) || id <= 0) return false
  state.kind = 'billing'
  state.id = String(id)
  state.meta = meta && typeof meta === 'object' ? { ...meta } : null
  state.revision += 1
  state.open = true
  return true
}

export function openDeviceInspector(deviceId, meta = null) {
  const value = String(deviceId || '').trim()
  if (!value || value === '—' || value === '-') return false
  state.kind = 'device'
  state.id = value
  state.meta = meta && typeof meta === 'object' ? { ...meta } : null
  state.revision += 1
  state.open = true
  return true
}

export function openOrderInspector(orderNo, meta = null) {
  const value = String(orderNo || '').trim()
  if (!value || value === '—' || value === '-') return false
  state.kind = 'order'
  state.id = value
  state.meta = meta && typeof meta === 'object' ? { ...meta } : null
  state.revision += 1
  state.open = true
  return true
}

export function closeEntityInspector() {
  state.open = false
}

export function resetEntityInspector() {
  state.open = false
  state.kind = ''
  state.id = ''
  state.meta = null
  state.revision += 1
}

export function useAdminEntityInspector() {
  return {
    inspector: readonly(state),
    openUserInspector,
    openRequestTraceInspector,
    openQuestionInspector,
    openBillingInspector,
    openDeviceInspector,
    openOrderInspector,
    closeEntityInspector,
    resetEntityInspector,
  }
}
