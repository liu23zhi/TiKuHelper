import request from '@/utils/request'

const endpoint = '/api/admin/agreements/diagnostic-consents'

export function listExamDiagnosticConsents(params, signal) {
  return request({ url: endpoint, method: 'get', params, signal, errorFeedback: 'local', retryPolicy: 'single' })
}

export function withdrawExamDiagnosticConsent(consentRef, epoch, signal) {
  // Only the session cookie authenticates this action. The opaque row reference
  // is not an authorization token and never enters a URL, DOM attribute or cache.
  return request({
    url: endpoint + '/withdraw', method: 'post', data: { consentRef, epoch },
    signal, errorFeedback: 'local', retryPolicy: 'single',
  })
}
