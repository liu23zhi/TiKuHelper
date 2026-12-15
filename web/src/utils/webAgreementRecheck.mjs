// The gate fetches the current notice itself. A rejected business request
// must not be retained or automatically replayed after consent.
const rechecks = new Set()
export function onWebAgreementRequired(listener) {
  rechecks.add(listener)
  return () => rechecks.delete(listener)
}

export function notifyWebAgreementRequired() {
  let handled = false
  for (const listener of rechecks) if (listener()) handled = true
  return handled
}
