import request from '../utils/request'

const endpoint = '/api/admin/extension-logs'

export const listExtensionLogs = (filters, cursor = '') => request({
  url: endpoint, method: 'get', params: { limit: 50, ...filters, ...(cursor ? { cursor } : {}) },
  retryPolicy: 'single', errorFeedback: 'local',
})
export const listDiagnosticReceipts = (filters, cursor = '') => request({
  url: endpoint + '/receipts', method: 'get', params: { limit: 50, ...filters, ...(cursor ? { cursor } : {}) },
  retryPolicy: 'single', errorFeedback: 'local',
})
export const exportDiagnosticReceipts = (filters, snapshot = '') => request({
  url: endpoint + '/receipts/export', method: 'get', params: { ...filters, ...(snapshot ? { snapshot } : {}) }, responseType: 'blob',
  retryPolicy: 'single', errorFeedback: 'local',
})
export const listClientRunLogs = (filters, cursor = '') => request({
  url: endpoint + '/run-logs', method: 'get', params: { limit: 50, ...filters, ...(cursor ? { cursor } : {}) },
  retryPolicy: 'single', errorFeedback: 'local',
})
export const getClientRunLog = id => request({
  url: endpoint + '/run-logs/' + encodeURIComponent(id), method: 'get',
  retryPolicy: 'single', errorFeedback: 'local',
})
export async function getDiagnosticDeviceStatus(userId, signal) {
  if (!Number.isInteger(userId) || userId < 1 || userId > 2147483647) throw new TypeError('Invalid diagnostics owner')
  return request({
    url: endpoint + '/receipts/device-status', method: 'get', params: { user_id: userId }, signal,
    retryPolicy: 'single', errorFeedback: 'local',
  })
}
export const getExtensionLogPolicy = () => request({
  url: endpoint + '/settings', method: 'get', retryPolicy: 'single', errorFeedback: 'local',
})
export const saveExtensionLogPolicy = data => request({
  url: endpoint + '/settings', method: 'put', data, retryPolicy: 'single', errorFeedback: 'local',
})
