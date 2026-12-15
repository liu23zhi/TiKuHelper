import request from '../utils/request'
import { adminAgreementScopes } from '../utils/agreementScopes.mjs'

const BASE = '/api/admin/agreements'
const send = (method, path, { params, data } = {}) => request({
  method, url: BASE + path, params, data, errorFeedback: 'local', retryPolicy: 'single',
})

function scoped(scope, method, path, { params, data } = {}) {
  if (!adminAgreementScopes.some(item => item.value === scope) || (scope === 'legacy' && method !== 'get')) {
    throw new Error('该协议分类不支持此操作。')
  }
  return send(method, path, { data, params: { ...params, scope } })
}
export const listAgreementDrafts = (scope, params) => scoped(scope, 'get', '/drafts', { params })
export const getAgreementDraft = (scope, id) => scoped(scope, 'get', '/drafts/' + id)
export const saveAgreementDraft = (scope, id, data) => scoped(scope, id ? 'put' : 'post', id ? '/drafts/' + id : '/drafts', { data })
export const deleteAgreementDraft = (scope, id) => scoped(scope, 'delete', '/drafts/' + id)
export const deleteAgreementDrafts = (scope, ids) => scoped(scope, 'post', '/drafts/batch-delete', { data: { ids } })
export const publishAgreementDraft = (scope, id, revision) => scoped(scope, 'post', '/drafts/' + id + '/publish', { data: { revision } })
export const listAgreementReleases = (scope, params) => scoped(scope, 'get', '/releases', { params })
export const getAgreementRelease = (scope, id) => scoped(scope, 'get', '/releases/' + id)
export const copyAgreementReleaseToDraft = (scope, id) => scoped(scope, 'post', '/releases/' + id + '/copy-to-draft')
export const listAgreementRecords = (scope, params) => scoped(scope, 'get', '/records', { params })

export const getAgreementContacts = () => send('get', '/contacts')
export const putAgreementContacts = channels => send('put', '/contacts', { data: { channels } })
export const getDiagnosticAgreementTemplate = scope => scoped(scope, 'get', '/templates/diagnostics-v1')
