const { createHash } = require('node:crypto')

// These protected-route tests start with a previously signed WebUI receipt.
// No other account, network request or consent write is allowed.
function signedWebAgreementRead(getUser, actors, deny) {
  const body = '合成网页协议'
  const agreement = { version: 'v1.0', summary: '合成测试条款', body, content_hash: createHash('sha256').update(body).digest('hex') }
  return async (url, init) => {
    const actor = getUser()
    if (url !== '/api/user/agreement' || init?.method !== 'GET' || init.body != null ||
        init.credentials !== 'same-origin' || init.cache !== 'no-store' || init.redirect !== 'error' ||
        !actors.some(known => known.id === actor?.id && known.role === actor.role)) return deny('fetch')
    return { status: 200, json: async () => ({ userId: actor.id, accepted: true, agreement }) }
  }
}

module.exports = { signedWebAgreementRead }
