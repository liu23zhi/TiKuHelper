export async function requestWebAgreement(scope, signal, payload) {
  const path = scope === 'account' ? '/api/user/agreement' : '/api/agreements/web-consent'
  const response = await fetch(path, {
    method: payload ? 'POST' : 'GET',
    credentials: 'same-origin',
    cache: 'no-store',
    redirect: 'error',
    signal,
    ...(payload ? { headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(payload) } : {}),
  })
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
