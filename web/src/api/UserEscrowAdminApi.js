import request from '@/utils/request'

export function getAdminUserScriptEscrows(userId) {
  return request({ url: `/api/user/${userId}/script-escrows`, method: 'get', retryPolicy: 'single', errorFeedback: 'local' })
}

export function transferAdminUserScriptEscrow(userId, scriptId, data, key) {
  return request({
    url: `/api/user/${userId}/script-escrows/${scriptId}/transfer`,
    method: 'post',
    data,
    headers: { 'Idempotency-Key': key },
    retryPolicy: 'single',
    errorFeedback: 'local',
  })
}
