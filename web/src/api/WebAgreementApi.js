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

export function isWebAgreementRelease(data) {
  return typeof data?.version === 'string' && Boolean(data.version.trim()) &&
    typeof data.body === 'string' && Boolean(data.body.trim()) &&
    typeof data.summary === 'string' &&
    typeof data.content_hash === 'string' && /^[a-f0-9]{64}$/.test(data.content_hash)
}
