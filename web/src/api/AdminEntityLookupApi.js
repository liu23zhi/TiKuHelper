import request from '@/utils/request'

export function getAdminUserSummary(userId, signal) {
  return request({
    url: `/api/admin/users/${encodeURIComponent(String(userId))}/summary`,
    method: 'get',
    signal,
    errorFeedback: 'local',
  })
}

export function getQuestionById(qid, signal) {
  return request({
    url: `/api/questions/${encodeURIComponent(String(qid))}`,
    method: 'get',
    signal,
    errorFeedback: 'local',
  })
}

export function getBillingRecordById(id, signal) {
  return request({
    url: `/api/billing-records/${encodeURIComponent(String(id))}`,
    method: 'get',
    signal,
    errorFeedback: 'local',
  })
}
