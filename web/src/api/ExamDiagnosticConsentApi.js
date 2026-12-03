import request from '@/utils/request'

const endpoint = '/api/user/diagnostic-agreements'

export function listExamDiagnosticConsents(signal) {
  return request({ url: endpoint, method: 'get', signal, errorFeedback: 'local', retryPolicy: 'single' })
}

export function withdrawExamDiagnosticConsent(consentRef, epoch, signal) {
  // Only the session cookie authenticates this action. The opaque row reference
  // is not an authorization token and never enters a URL, DOM attribute or cache.
  return request({
    url: endpoint + '/withdraw', method: 'post', data: { consentRef, epoch },
    signal, errorFeedback: 'local', retryPolicy: 'single',
  })
}
