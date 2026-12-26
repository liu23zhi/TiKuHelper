export async function requestWebAgreement(scope, signal, payload, adminEntry = false) {
  const accountPath = adminEntry ? '/api/admin/web-agreement' : '/api/user/agreement'
  const path = scope === 'account' ? accountPath : '/api/agreements/web-consent'
  const response = await fetch(path, {
    method: payload ? 'POST' : 'GET',
    credentials: 'same-origin',
    cache: 'no-store',
    redirect: 'error',
    signal,
    ...(payload ? { headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(payload) } : {}),
  })
  // Keep the classified network restriction only. Never relay 403 bodies
  // (application denials and upstream pages can contain unrelated text).
  if (response.status === 403 && scope === 'account' && !adminEntry) {
    let restricted = false
    try { restricted = (await response.json())?.code === 403 } catch { /* generic refusal */ }
    return { status: response.status, data: restricted ? { code: 403 } : null }
  }
  return { status: response.status, data: response.status === 200 ? await response.json() : null }
}

export function isWebAgreementRelease(data, expectedScope = 'webui') {
  return (data?.scope === undefined || data.scope === expectedScope) &&
    typeof data?.version === 'string' && Boolean(data.version.trim()) &&
    typeof data.body === 'string' && Boolean(data.body.trim()) &&
    typeof data.summary === 'string' &&
    typeof data.content_hash === 'string' && /^[a-f0-9]{64}$/.test(data.content_hash)
}

// Passed within the authenticated Web gate subtree, never persisted in the
// shared current-user snapshot. The review can refresh it with its own GET.
export const webAgreementAccountConsentKey = Symbol('web-agreement-account-consent')

export function readWebAgreementAccountConsent(data) {
  const userId = data?.userId
  if (!Number.isSafeInteger(userId) || userId <= 0 || typeof data.accepted !== 'boolean') return null
  const version = data.agreement?.version ?? data.version
  const acceptedAt = typeof data.acceptedAt === 'string' && Number.isFinite(Date.parse(data.acceptedAt)) ? data.acceptedAt : ''
  return {
    userId, accepted: data.accepted,
    version: typeof version === 'string' ? version : '',
    acceptedAt: data.accepted ? acceptedAt : '',
    acceptedIp: data.accepted && typeof data.acceptedIp === 'string' ? data.acceptedIp.trim() : '',
  }
}
