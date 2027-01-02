import request from '../utils/request'
import { requireTicketResponse } from '../utils/ticketHelpers.mjs'
import { buildDeleteQuestionParams } from '../utils/questionArchiveReason.mjs'


export function login(params) {
  return request({
    url: `/api/user/login`,
    method: 'post',
    data: params
  });
}

export function getAdminLoginSettings() {
  return request({ url: '/api/admin-login', method: 'get', errorFeedback: 'local', retryPolicy: 'single' })
}

export function adminLogin(data) {
  return request({ url: '/api/admin-login', method: 'post', data, errorFeedback: 'local', retryPolicy: 'single' })
}

export function logout(adminEntry = false, options = {}) {
  return request({
    url: adminEntry ? '/api/admin/logout' : `/api/user/logout`,
    method: 'post',
    ...(options?.errorFeedback === 'local' ? { errorFeedback: 'local' } : {}),
  });
}

export function checkUserSession(signal, adminEntry = false) {
  return request({
    url: adminEntry ? '/api/admin/session' : '/api/user/session',
    method: 'get',
    timeout: 10_000,
    retryPolicy: 'single',
    signal,
  })
}

export function registerUser(data) {
  return request({
    url: `/api/user/register`,
    method: 'post',
    data
  })
}

export function getPublicRegisterStatus({ forRegistration = false, errorFeedback } = {}) {
  return request({
    url: forRegistration ? '/api/user/register/status' : '/api/public/register-status',
    method: 'get',
    ...(errorFeedback === 'local' ? { errorFeedback } : {})
  })
}

export function sendPublicSMSCode(data) {
  return request({
    url: `/api/public/sms-code`,
    method: 'post',
    data
  })
}

export function createCaptchaChallenge(data) {
  return request({
    url: `/api/public/captcha/challenge`,
    method: 'post',
    data
  })
}

export function verifyCaptchaChallenge(data) {
  return request({
    url: `/api/public/captcha/verify`,
    method: 'post',
    data
  })
}

export function verifyRemoteCaptcha(data) {
  return request({
    url: `/api/public/captcha/remote-token`,
    method: 'post',
    data
  })
}

export function createWechatRegisterSession(data = {}) {
  return request({
    url: `/api/public/wechat-register/session`,
    method: 'post',
    data,
  })
}

export function createWechatRegisterQRCode(data) {
  return request({
    url: `/api/public/wechat-register/qrcode`,
    method: 'post',
    data,
  })
}

export function getWechatRegisterStatus(params) {
  return request({
    url: `/api/public/wechat-register/status`,
    method: 'get',
    params,
  })
}

export function stageWechatRegisterCode(data) {
  return request({
    url: `/api/public/wechat-register/code`,
    method: 'post',
    data,
  })
}

export function releaseWechatRegisterFlow(data) {
  return request({
    url: `/api/public/wechat-register/release`,
    method: 'post',
    data,
  })
}

export function createWechatLoginQRCode(feedback) {
  const config = {
    url: `/api/public/wechat-login/qrcode`,
    method: 'post'
  }
  // Only this narrow caller option is accepted; zero-argument consumers stay unchanged.
  if (feedback?.errorFeedback === 'local') config.errorFeedback = 'local'
  return request(config)
}

export function getWechatLoginStatus(params) {
  return request({
    url: `/api/public/wechat-login/status`,
    method: 'get',
    params
  })
}

export function loginWechatByCode(data) {
  return request({
    url: `/api/public/wechat-login/code`,
    method: 'post',
    data
  })
}

export function bindWechatLogin(data) {
  return request({
    url: `/api/public/wechat-login/bind`,
    method: 'post',
    data
  })
}

export function loginBySMS(data) {
  return request({
    url: `/api/user/login/sms`,
    method: 'post',
    data
  })
}


export function getCourses(params) {
  return request({
    url: `/api/courses`,
    method: 'get',
    params
  })
}

/**
 * 批量查询手机号归属地（管理员）。
 *
 * 密钥保存在服务端设置里，由后端携带，前端不接触密钥。
 * 返回 `{ data: { "<phone>": { address, province, city, sp, areaCode } } }`。
 */
export function getPhoneLocations(params) {
  return request({
    url: `/api/uapi/phoneinfo`,
    method: 'get',
    params,
    timeout: 0
  })
}

/**
 * 批量查询 IP 归属地（管理员）。
 *
 * 返回 `{ data: { "<ip>": { address, region, isp, llc, asn } } }`。
 */
export function getIpLocations(params) {
  return request({
    url: `/api/uapi/ipinfo`,
    method: 'get',
    params,
    timeout: 0
  })
}

export function getMyLocations(params = {}) {
  return request({
    url: `/api/uapi/my-locations`,
    method: 'get',
    params,
    timeout: 0
  })
}

export function getLocationCacheList(params) {
  return request({
    url: `/api/location-cache`,
    method: 'get',
    params
  })
}

export function deleteLocationCache(params) {
  return request({
    url: `/api/location-cache`,
    method: 'delete',
    params
  })
}

export function deleteLocationCacheBatch(data) {
  return request({
    url: `/api/location-cache/batch-delete`,
    method: 'post',
    data,
  })
}

export function refreshLocationCacheBatch(data) {
  return request({
    url: `/api/location-cache/batch-refresh`,
    method: 'post',
    data,
    timeout: 0
  })
}

export function refreshLocationCache(data) {
  return request({
    url: `/api/location-cache/refresh`,
    method: 'post',
    data,
    timeout: 0
  })
}

export function manualLookupLocationCache(data) {
  return request({
    url: `/api/location-cache/manual`,
    method: 'post',
    data,
    timeout: 0
  })
}

export function getUAPISearchEngines() {
  return request({
    url: `/api/uapi/search/engines`,
    method: 'get'
  })
}

// UAPI status/usage returns endpoint-level usage statistics. Keep the raw
// response in the page so both aggregate and single-endpoint responses can be
// displayed without losing fields added by the upstream API.
export function getUAPIUsageStatus(params) {
  return request({
    url: `/api/uapi/status/usage`,
    method: 'get',
    params
  })
}

export function searchUAPIAggregate(data) {
  return request({
    url: `/api/uapi/search/aggregate`,
    method: 'post',
    data,
    timeout: 65000
  })
}

export function getQuestions(data) {
  return request({
    url: `/api/questions/search`,
    method: 'post',
    data
  })
}

export function updateQuestions(data) {
  return request({
    url: `/api/questions/${data.id}`,
    method: 'put',
    data
  })
}

// delQuestions 删除（= 归档）一道题目。
//
// ⚠️ reason 走 **query 参数**，必须放在 config 的 `params` 里：
// 后端是 `reason := c.Query("reason")`（internal/controller/tiku.go:303），
// 而 axios 的 delete 第二个参数是 **config** ——
// 写成 `{ reason }` 会被当成未知 config 键静默丢弃，请求到后端 reason 为空 → 400，
// 症状是「管理员点了删除，前端只显示删除失败」，且没有任何网络层报错。
//
// reason 必填是 Q77-1 §11.8 的定案（后端 archiveReasonMinLength = 2），
// 缺省时这里不抛错、让后端统一回 400 —— 校验提示由页面提前拦截。
export function delQuestions(data, reason) {
  return request({
    url: `/api/questions/${data.id}`,
    method: 'delete',
    params: buildDeleteQuestionParams(reason)
  })
}

export function createQuestions(data) {
  return request({
    url: `/api/questions`,
    method: 'post',
    data
  })
}

export function importQuestions(data) {
  return request({
    url: `/api/questions/import`,
    method: 'post',
    data
  })
}
// 获取当前登录用户信息
export function getCurrentUser(feedback) {
  const config = {
    url: `/api/user/info`,
    method: 'get'
  }
  if (feedback?.errorFeedback === 'local') config.errorFeedback = 'local'
  return request(config)
}

export function updateCurrentUserProfile(data) {
  return request({
    url: `/api/user/profile`,
    method: 'put',
    data,
  })
}

export function sendUserPhoneChangeSMSCode(data) {
  return request({
    url: `/api/user/phone/sms-code`,
    method: 'post',
    data
  })
}

export function updateCurrentUserPhone(data) {
  return request({
    url: `/api/user/phone`,
    method: 'put',
    data
  })
}

export function bindCurrentUserWechat(data) {
  return request({
    url: `/api/user/wechat/bind`,
    method: 'post',
    data
  })
}

export function bindCurrentUserWechatByCode(data) {
  return request({
    url: `/api/user/wechat/bind-code`,
    method: 'post',
    data
  })
}

export function resolveAdminWechatIDByScan(params) {
  return request({
    errorFeedback: 'local',
    url: `/api/user/wechat/scan-id`,
    method: 'get',
    params
  })
}

export function resolveAdminWechatIDByCode(data) {
  return request({
    errorFeedback: 'local',
    url: `/api/user/wechat/code-id`,
    method: 'post',
    data
  })
}

export function unbindCurrentUserWechat() {
  return request({
    url: `/api/user/wechat`,
    method: 'delete'
  })
}

// ─────────────── 自助注销（closure-request / cancel / status）───────────────
//
// 后端三条路由**早已存在**（internal/api/router.go:309-311 →
// internal/controller/closure.go），但前端一直是零实现，所以用户根本用不到
// 自助注销，只能提工单。这里补的就是这一半。
//
// 三个必须照抄后端语义的点：
//
//  1. **closure-request 必须带 password 与 acknowledge**，缺任一项后端直接 400。
//     acknowledge 是「已知晓注销后果」的知情确认，不能由前端默默代填 ——
//     这是不可撤销操作。
//  2. **closure-cancel 没有入参**（后端只看当前登录态与状态机前置条件），
//     所以这里不传 data；传了也没人读。
//  3. **closure-status 是 GET**，用于查询剩余天数与是否具备自助注销资格，
//     页面进入时先查它，再决定显示「申请」还是「撤销」。
//
// 状态视图字段（closureStatusView）：status / pending / waitDays / requestedAt /
// remainingDays / balanceTotal / requiresTicket / ticketId / phoneBound /
// eligible / ineligibleReason。

// getAccountClosureStatus 查询当前账号的注销状态与剩余天数。
export function getAccountClosureStatus() {
  return request({
    url: `/api/user/closure-status`,
    method: 'get'
  })
}

// requestAccountClosure 申请注销账号。
//
// data: { password: string, acknowledge: true } —— 两项都是后端硬要求。
export function requestAccountClosure(data) {
  return request({
    url: `/api/user/closure-request`,
    method: 'post',
    data
  })
}

// cancelAccountClosure 撤销注销申请（无入参，后端只看当前登录态）。
export function cancelAccountClosure() {
  return request({
    url: `/api/user/closure-cancel`,
    method: 'post'
  })
}

// 获取用户列表（支持关键词 / 角色 / 状态筛选与分页）
export function getUserList(params) {
  return request({
    errorFeedback: 'local',
    url: `/api/user`,
    method: 'get',
    params
  })
}
// 删除用户
export function delUser(data) {
  return request({
    errorFeedback: 'local',
    url: `/api/user/${data.id}`,
    method: 'delete'
  })
}

// 新增用户
export function addUser(data) {
  return request({
    errorFeedback: 'local',
    url: `/api/user`,
    method: 'post',
    data
  })
}

// 更新用户
export function updateUser(data) {
  return request({
    errorFeedback: 'local',
    url: `/api/user/${data.id}`,
    method: 'put',
    data
  })
}

export function resetUserPassword(data) {
  return request({
    errorFeedback: 'local',
    url: `/api/user/${data.id}/reset-password`,
    method: 'put',
    data: {
      password: data.password,
    }
  })
}

export function adjustUserBalance(data) {
  return request({
    errorFeedback: 'local',
    url: `/api/user/${data.id}/balance`,
    method: 'post',
    // bucket 必须透传：管理员可选「充值本金 / 赠送金额」两个桶，
    // 漏掉它会让后端永远按默认本金桶处理（选赠金也不生效）。
    data: { mode: data.mode, amount: data.amount, bucket: data.bucket, showInStatement: data.showInStatement },
  })
}

export function updateBillingStatementVisibility(id, showInStatement) {
  return request({
    errorFeedback: 'local',
    url: `/api/billing-records/${id}/statement-visibility`,
    method: 'put',
    data: { showInStatement },
  })
}

export function getLogList(params) {
  return request({
    url: `/api/logs`,
    method: 'get',
    params
  })
}

/**
 * 取单条日志的敏感原文（仅管理员；路由挂 Auth + RequireAdmin）。
 *
 * 列表接口对非管理员只下发遮挡文本，原文只能走这里 ——
 * 「管理员有按钮可以显示原文」对应的就是这个请求。
 *
 * 响应：{ id, sensitiveFlag, sensitiveWords, sensitiveCheckedAt,
 *        originalDescription, originalOldAnswer, originalNewAnswer,
 *        maskedDescription, maskedOldAnswer, maskedNewAnswer }
 */
export function getLogSensitiveOriginal(id, signal) {
  return request({
    errorFeedback: 'local',
    retryPolicy: 'single',
    url: `/api/logs/${encodeURIComponent(id)}/sensitive-original`,
    method: 'get',
    timeout: 15_000,
    signal,
  })
}

export function getBillingRecords(params, options) {
  return request({
    errorFeedback: 'local',
    url: `/api/billing-records`,
    method: 'get',
    signal: options?.signal,
    params: options?.includeSummary === false ? { ...params, includeSummary: false } : params
  })
}

export function getBillingRecordsSummary(params, signal) {
  return request({
    errorFeedback: 'local',
    url: `/api/billing-records/summary`,
    method: 'get',
    params,
    signal
  })
}

export function createRechargeOrder(data) {
  return request({
    errorFeedback: 'local',
    url: `/api/recharge-orders`,
    method: 'post',
    data
  })
}

export function getRechargeOrders(params) {
  return request({
    url: `/api/recharge-orders`,
    method: 'get',
    params
  })
}

// getRefundAgreement 读取退款收款码使用承诺书全文（2026-11-19）。
// 协议文本存在 system_settings，管理员可改，所以不能写死在前端。
export function getRefundAgreement() {
  return request({
    errorFeedback: 'local',
    url: '/api/refund-agreement',
    method: 'get',
  }).then(requireTicketResponse)
}

// updateRefundAgreement 修改承诺书全文（仅管理员）。
export function updateRefundAgreement(text) {
  return request({
    errorFeedback: 'local',
    url: '/api/refund-agreement',
    method: 'put',
    data: { text },
  })
}

// 仅返回服务端生成的模糊缩略图，原图恢复需要密码。
export function previewTicketRefundPayoutQr() {
  return request({
    errorFeedback: 'local',
    url: '/api/ticket-refunds/payout-qr/preview',
    method: 'get',
  }).then(requireTicketResponse)
}

// recoverTicketRefundPayoutQr 用当前密码取回「上次用过的收款码」（2026-11-19）。
//
// 只在「换设备 / 清过本地缓存」时被调用一次：同一台设备曾上传过
// 收款码时，前端已从 localStorage 直接带出，不需要密码。
// 刷新不走密码 —— 手上就有新图，没有验证的必要。
export function recoverTicketRefundPayoutQr(password) {
  return request({
    errorFeedback: 'local',
    url: `/api/ticket-refunds/payout-qr/recover`,
    method: 'post',
    data: { password },
  }).then(requireTicketResponse)
}

export function getRefundPhoneVerification() {
  return request({ errorFeedback: 'local', url: '/api/ticket-refunds/phone-verification', method: 'get' }).then(requireTicketResponse)
}

export function sendRefundPhoneSMSCode() {
  return request({ errorFeedback: 'local', url: '/api/ticket-refunds/phone-verification/sms-code', method: 'post', data: {} }).then(requireTicketResponse)
}

// 人工核对仅改运营标记；旧版的 paid 请求在待支付订单上也只表示等待渠道回调。
export function updateRechargeOrderStatus(id, status) {
  return request({
    errorFeedback: 'local',
    url: `/api/recharge-orders/${id}/status`,
    method: 'patch',
    data: { status }
  })
}

export function getPaymentMethods(feedback) {
  const config = {
    url: `/api/payment-methods`,
    method: 'get'
  }
  if (feedback?.errorFeedback === 'local') config.errorFeedback = 'local'
  return request(config)
}

export function createPaymentMethod(data, feedback) {
  const config = {
    url: `/api/payment-methods`,
    method: 'post',
    data
  }
  if (feedback?.errorFeedback === 'local') config.errorFeedback = 'local'
  return request(config)
}

export function updatePaymentMethod(data, feedback) {
  const config = {
    url: `/api/payment-methods/${data.id}`,
    method: 'put',
    data
  }
  if (feedback?.errorFeedback === 'local') config.errorFeedback = 'local'
  return request(config)
}

export function deletePaymentMethod(data, feedback) {
  const config = {
    url: `/api/payment-methods/${data.id}`,
    method: 'delete'
  }
  const reason = typeof data?.reason === 'string' ? data.reason.trim() : ''
  if (reason) config.params = { reason }
  if (feedback?.errorFeedback === 'local') config.errorFeedback = 'local'
  return request(config)
}

export function getSearchAccountConfigs(feedback) {
  const config = {
    url: `/api/search-account-configs`,
    method: 'get'
  }
  if (feedback?.errorFeedback === 'local') config.errorFeedback = 'local'
  return request(config)
}

export function updateSearchAccountConfig(provider, data, feedback) {
  const config = {
    url: `/api/search-account-configs/${provider}`,
    method: 'put',
    data
  }
  if (feedback?.errorFeedback === 'local') config.errorFeedback = 'local'
  return request(config)
}

export function createSearchAccountConfig(data) {
  return request({ url: '/api/search-account-configs', method: 'post', data, errorFeedback: 'local' })
}

export function deleteSearchAccountConfig(provider) {
  return request({ url: `/api/search-account-configs/${encodeURIComponent(provider)}`, method: 'delete', errorFeedback: 'local' })
}

export function probeSearchAccountConfig(provider, data) {
  return request({ url: `/api/search-account-configs/${encodeURIComponent(provider)}/test`, method: 'post', data, errorFeedback: 'local' })
}

export function getAISearchConfig() {
  return request({
    url: `/api/ai-search-config`,
    method: 'get'
  })
}

export function getAIModelPrices() {
  return request({
    url: `/api/ai-model-prices`,
    method: 'get'
  })
}

export function getAISearchConfigPricingStatus() {
  return request({
    url: `/api/ai-search-config/pricing-status`,
    method: 'get'
  })
}

export function getAIOCRCacheStatus(feedback) {
  const config = {
    url: `/api/ai-search-config/ocr-cache`,
    method: 'get'
  }
  if (feedback?.errorFeedback === 'local') config.errorFeedback = 'local'
  return request(config)
}

export function getAIOCRCacheEntries(params, feedback) {
  const config = {
    url: `/api/ai-search-config/ocr-cache/entries`,
    method: 'get',
    params,
  }
  if (feedback?.errorFeedback === 'local') config.errorFeedback = 'local'
  return request(config)
}

export function getAIOCRCacheImage(urlHash) {
  return request({
    errorFeedback: 'local',
    retryPolicy: 'single',
    url: `/api/ai-search-config/ocr-cache/entries/${encodeURIComponent(urlHash)}/image`,
    method: 'get',
    responseType: 'blob',
    timeout: 20 * 1000,
  })
}

export function clearAIOCRCache(params, feedback) {
  const config = {
    url: `/api/ai-search-config/ocr-cache`,
    method: 'delete',
    params,
  }
  if (feedback?.errorFeedback === 'local') config.errorFeedback = 'local'
  return request(config)
}

export function deleteAIOCRCacheBatch(data) {
  return request({
    errorFeedback: 'local',
    url: `/api/ai-search-config/ocr-cache/batch-delete`,
    method: 'post',
    data,
  })
}

export function createAIModelPrice(data) {
  return request({
    url: `/api/ai-model-prices`,
    method: 'post',
    data
  })
}

export function updateAIModelPrice(data) {
  return request({
    url: `/api/ai-model-prices/${data.id}`,
    method: 'put',
    data
  })
}

export function deleteAIModelPrice(data) {
  return request({
    url: `/api/ai-model-prices/${data.id}`,
    method: 'delete'
  })
}

export function resetAIModelPrices() {
  return request({
    url: `/api/ai-model-prices/reset`,
    method: 'post'
  })
}

export function getAccessTokens(params = {}, signal) {
  return request({
    errorFeedback: 'local',
    url: `/api/access-tokens`,
    method: 'get',
    params,
    signal
  })
}

export function getAccessTokensSummary(params = {}, signal) {
  return request({ errorFeedback: 'local', url: '/api/access-tokens/summary', method: 'get', params, signal })
}

export function createAccessToken(data) {
  return request({
    errorFeedback: 'local',
    url: `/api/access-tokens`,
    method: 'post',
    data
  })
}

export function updateAccessToken(data) {
  return request({
    errorFeedback: 'local',
    url: `/api/access-tokens/${data.id}`,
    method: 'put',
    data
  })
}

export function deleteAccessToken(data) {
  return request({
    errorFeedback: 'local',
    url: `/api/access-tokens/${data.id}`,
    method: 'delete'
  })
}

// Script management is available to every authenticated user. The backend
// applies the owner/admin scope; the UI only uses `scope=all` for admins.
export function getScripts(params = {}, signal) {
  return request({
    errorFeedback: 'local',
    url: `/api/scripts`,
    method: 'get',
    params,
    signal
  })
}

export function getScriptsSummary(params = {}, signal) {
  return request({ errorFeedback: 'local', url: '/api/scripts/summary', method: 'get', params, signal })
}

export function getScriptCreationAgreement() {
  return request({ url: '/api/user/agreement', method: 'get', params: { scope: 'exam_client' }, errorFeedback: 'local' })
}

export function createScript(data, idempotencyKey) {
  return request({
    errorFeedback: 'local',
    retryPolicy: 'single',
    ...(idempotencyKey ? { headers: { 'Idempotency-Key': idempotencyKey } } : {}),
    url: `/api/scripts`,
    method: 'post',
    data,
  })
}

export function updateScript(data, idempotencyKey, adminScope = false) {
  if (data.renewal && !idempotencyKey) throw new TypeError('缺少脚本续用请求编号')
  return request({
    errorFeedback: 'local',
    ...(data.renewal ? { retryPolicy: 'single', headers: { 'Idempotency-Key': idempotencyKey } } : {}),
    ...(data.renewal && adminScope ? { params: { scope: 'all' } } : {}),
    url: `/api/scripts/${data.id}`,
    method: 'put',
    data,
  })
}

export function configureScriptShortAuthorization(id, data) {
  return request({
    errorFeedback: 'local',
    retryPolicy: 'single',
    url: `/api/scripts/${id}/short-authorization`,
    method: 'put',
    data,
  })
}

export function configureScriptLauncherAuthorization(id, data) {
  return request({ errorFeedback: 'local', retryPolicy: 'single', url: `/api/scripts/${id}/launcher-authorization`, method: 'put', data })
}

export function deleteScript(data) {
  const sessionId = data.confirmActiveSessionId
  if (sessionId !== undefined && (typeof sessionId !== 'string' || !/^[1-9][0-9]{0,18}$/.test(sessionId))) {
    throw new TypeError('客户端会话确认无效，请刷新后重新确认。')
  }
  return request({
    errorFeedback: 'local',
    retryPolicy: 'single',
    url: `/api/scripts/${data.id}`,
    method: 'delete',
    ...(sessionId === undefined ? {} : { params: { confirmActiveSessionId: sessionId } }),
  })
}

// 远程自毁（2026-12-06）：销毁「使用该脚本 URL 激活的客户端」。
// 注意语义：服务端只下发指令，删除发生在客户端下一次心跳 —— 回执里的
// destroyed 是本次「被转入待处理状态的客户端数」，pending 是仍待客户端处理的
// 请求数；二者都不是「已删除数」。客户端只接受激活时绑定源上的有效指令。
export function destroyScriptClients(id) {
  return request({ errorFeedback: 'local', retryPolicy: 'single', url: `/api/scripts/${id}/destroy-clients`, method: 'post' })
}

// 一键销毁：scope 必须显式给出 —— 这是删别人机器上痕迹的操作，
// 后端同样拒绝缺省值；'account' = 本账号脚本的客户端（「我的脚本」），
// 'all' = 全站（「脚本管理」，仅管理员，后端校验角色）。
export function destroyAllScriptClients(scope) {
  const value = String(scope || '')
  if (value !== 'account' && value !== 'all') {
    throw new TypeError('一键销毁范围必须是 account 或 all。')
  }
  return request({ errorFeedback: 'local', retryPolicy: 'single', url: '/api/scripts/destroy-clients', method: 'post', data: { scope: value } })
}

export function getScriptVersions() {
  return request({
    errorFeedback: 'local',
    retryPolicy: 'single',
    url: `/api/script-versions`,
    method: 'get',
  })
}

export function deleteScriptUploadRecord(id) {
  return request({ errorFeedback: 'local', retryPolicy: 'single', url: `/api/script-versions/${id}`, method: 'delete' })
}

export function clearScriptUploadHistory() {
  return request({ errorFeedback: 'local', retryPolicy: 'single', url: '/api/script-versions', method: 'delete' })
}

export function uploadScriptVersion(file, version, nativeLeaseProtocol = false) {
  const formData = new FormData()
  formData.append('version', String(version || ''))
  formData.append('file', file)
  if (nativeLeaseProtocol === true) formData.append('nativeLeaseProtocol', 'true')
  return request({
    errorFeedback: 'local',
    url: `/api/script-versions/upload`,
    method: 'post',
    data: formData,
    timeout: 120 * 1000,
  })
}

export function getScriptInteractionDefaults() {
  return request({ errorFeedback: 'local', retryPolicy: 'single', url: '/api/script-interaction-defaults', method: 'get' })
}

export function updateScriptInteractionDefaults(data) {
  return request({ errorFeedback: 'local', url: '/api/admin/script-interaction-defaults', method: 'put', data })
}

export function getScriptDomainSettings() {
  return request({
    errorFeedback: 'local',
    retryPolicy: 'single',
    url: `/api/script-domain-settings`,
    method: 'get',
  })
}

export function updateScriptDomainSettings(data) {
  return request({
    errorFeedback: 'local',
    url: `/api/script-domain-settings`,
    method: 'put',
    data,
  })
}

// 用户侧只读：管理员配置的域名格式模板列表（诉求 ⑤）。
// 单独一个端点而不是复用 getScriptDomainSettings —— 后者带 RequireAdmin，
// 普通用户读不到，而「用户只能选择管理员配的格式」要求他能读到可选项。
export function getScriptDomainFormats() {
  return request({
    errorFeedback: 'local',
    retryPolicy: 'single',
    url: `/api/script-domain-formats`,
    method: 'get',
  })
}

export function getScriptEscrowPolicy() {
  return request({ errorFeedback: 'local', retryPolicy: 'single', url: `/api/script-escrow-policy`, method: 'get' })
}

export function updateScriptEscrowPolicy(data) {
  return request({ errorFeedback: 'local', retryPolicy: 'single', url: `/api/script-escrow-policy`, method: 'put', data })
}

export function getScriptActivationCodePrice() {
  return request({ errorFeedback: 'local', retryPolicy: 'single', url: `/api/script-activation-code-price`, method: 'get' })
}

export function updateScriptActivationCodePrice(data) {
  return request({ errorFeedback: 'local', retryPolicy: 'single', url: `/api/script-activation-code-price`, method: 'put', data })
}

export function purchaseScriptActivationCode(idempotencyKey, quotedPrice) {
  return request({
    errorFeedback: 'local',
    retryPolicy: 'single',
    headers: { 'Idempotency-Key': idempotencyKey },
    url: `/api/script-activation-codes/purchase`,
    method: 'post',
    ...(quotedPrice ? { data: { quotedPrice } } : {}),
  })
}

export function redeemScriptActivationCode(data) {
  return request({
    errorFeedback: 'local',
    retryPolicy: 'single',
    url: `/api/script-activation-codes/redeem`,
    method: 'post',
    data,
  })
}

export function getScriptActivationCodePurchases(params = {}) {
  return request({ errorFeedback: 'local', retryPolicy: 'single', url: '/api/script-activation-codes/purchases', method: 'get', params })
}

export function getScriptActivationCodeRecords(params) {
  return request({ errorFeedback: 'local', retryPolicy: 'single', url: '/api/script-activation-codes/records', method: 'get', params })
}

// A diagnostic snapshot is explicit-only: one request per mount or manual refresh.
export function getSystemMetrics() {
  return request({
    url: `/api/system-metrics`,
    method: 'get',
    retryPolicy: 'single',
  })
}

export function getSystemSettings(feedback) {
  const config = {
    url: `/api/system-settings`,
    method: 'get'
  }
  if (feedback?.errorFeedback === 'local') config.errorFeedback = 'local'
  return request(config)
}

export function getTrustedProxiesStatus(signal) {
  return request({
    url: '/api/system-settings?view=trusted-proxies-status',
    method: 'get',
    retryPolicy: 'single',
    errorFeedback: 'local',
    timeout: 5000,
    signal,
  })
}

export function updateSystemSettings(data, feedback) {
  const config = {
    url: `/api/system-settings`,
    method: 'put',
    data
  }
  if (feedback?.errorFeedback === 'local') config.errorFeedback = 'local'
  return request(config)
}

export function getGatewayCertificatePasswordState(feedback) {
  const config = {
    url: `/api/admin/system-settings/certificate-passwords`,
    method: 'get',
  }
  if (feedback?.errorFeedback === 'local') config.errorFeedback = 'local'
  return request(config)
}

export function updateGatewayCertificatePasswords(passwords, feedback) {
  const config = {
    url: `/api/admin/system-settings/certificate-passwords`,
    method: 'put',
    data: { passwords },
  }
  if (feedback?.errorFeedback === 'local') config.errorFeedback = 'local'
  return request(config)
}

export function getAISearchModels(params) {
  return request({
    url: `/api/ai-search-config/models`,
    method: 'get',
    params
  })
}

export function testAISearchConfig(data) {
  return request({
    url: `/api/ai-search-config/test`,
    method: 'post',
    data,
    timeout: 0
  })
}

export function testAIToolCall(data, feedback) {
  const config = {
    url: `/api/ai-search-config/tool-test`,
    method: 'post',
    data,
    timeout: 0
  }
  if (feedback?.errorFeedback === 'local') config.errorFeedback = 'local'
  return request(config)
}

export function updateAISearchConfig(data) {
  return request({
    url: `/api/ai-search-config`,
    method: 'put',
    data
  })
}

const ticketRefundBase = '/api/ticket-refunds'

export function getRefundPayoutQrStatus() {
  return ticketRefundRequest({ url: ticketRefundBase + '/payout-qr/status', method: 'get' }).then(requireTicketResponse)
}

export function registerRefundPayoutQr(data) {
  return ticketRefundRequest({ url: ticketRefundBase + '/payout-qr/register', method: 'post', data }).then(requireTicketResponse)
}

export function challengeRefundPayoutQr() {
  return ticketRefundRequest({ url: ticketRefundBase + '/payout-qr/challenge', method: 'post', data: {} }).then(requireTicketResponse)
}

export function unlockRefundPayoutQrDevice(data) {
  return ticketRefundRequest({ url: ticketRefundBase + '/payout-qr/device-unlock', method: 'post', data }).then(requireTicketResponse)
}

export function deleteRefundPayoutQr() {
  return ticketRefundRequest({ url: ticketRefundBase + '/payout-qr', method: 'delete' }).then(requireTicketResponse)
}

function ticketRefundRequest(config) {
  return request({ errorFeedback: 'local', retryPolicy: 'single', ...config })
}

function ticketRefundItem(id, action) {
  return ticketRefundBase + '/' + encodeURIComponent(id) + '/' + action
}

export function getEligibleTicketRefundOrders(signal) {
  return ticketRefundRequest({ url: ticketRefundBase + '/eligible-orders', method: 'get', signal }).then(requireTicketResponse)
}

export function getTicketRefundSummary() {
  return ticketRefundRequest({ url: ticketRefundBase + '/summary', method: 'get' }).then(requireTicketResponse)
}

export function listTicketRefunds(signal) {
  return ticketRefundRequest({ url: ticketRefundBase, method: 'get', signal })
}

export function getTicketRefundDetail(id, signal) {
  return ticketRefundRequest({ url: ticketRefundBase + '/' + encodeURIComponent(id), method: 'get', signal }).then(requireTicketResponse)
}

export function getTicketRefundRechargeOrders(id, manage, signal) {
  return ticketRefundRequest({ url: ticketRefundItem(id, 'recharge-orders'), method: 'get', params: { manage }, signal }).then(requireTicketResponse)
}

export function updateTicketRefund(id, data, signal) {
  return ticketRefundRequest({ url: ticketRefundBase + '/' + encodeURIComponent(id), method: 'patch', data, signal })
}

export function createTicketRefund(data, signal) {
  return ticketRefundRequest({ url: ticketRefundBase, method: 'post', data, signal })
}

export function reviewTicketRefund(id, data, signal) {
  return ticketRefundRequest({ url: ticketRefundItem(id, 'decision'), method: 'post', data, signal })
}

export function processTicketRefund(id, data, signal) {
  return ticketRefundRequest({ url: ticketRefundItem(id, 'process'), method: 'post', data, signal })
}

export function reconcileTicketRefund(id, data, signal) {
  return ticketRefundRequest({ url: ticketRefundItem(id, 'reconcile'), method: 'post', data, signal })
}

export function uploadTicketRefundProof(id, file, signal) {
  const data = new FormData()
  data.append('file', file)
  return ticketRefundRequest({ url: ticketRefundItem(id, 'proof'), method: 'post', data, signal })
}

export function getTicketRefundProof(id, signal) {
  return ticketRefundRequest({
    url: ticketRefundItem(id, 'proof'), method: 'get', responseType: 'blob', timeout: 20_000, signal,
  })
}

// ─────────────────── 「我的设备」用户端（137 §8.1 / 批次 A2） ───────────────────
//
// 六条全部只要求登录（后端 controller.Auth），恒取当前登录用户 —— 没有 userId 参数。
// 路径与 internal/api/router.go 里注册的六条逐字对应，改动请同步 device_user_router_test.go。
//
// 三条纪律：
//  1. **不传 userId**。传了也没用，但传了就会给后来的人一个「这里能指定账号」的错觉。
//  2. 移除/拉黑/解除拉黑都用 `encodeURIComponent` 包 id：它们是路径段，
//     传进奇怪字符时不能让 URL 变形（后端解析失败会返回 404，看起来像「记录不存在」）。
//  3. `errorFeedback: 'local'`：本页自己渲染错误横幅，不让全局拦截器再弹一个 toast
//     （同 ticketRefundRequest 的做法）。401/403 的会话处理仍由 request.js 负责。

function myDeviceRequest(config) {
  return request({ errorFeedback: 'local', retryPolicy: 'single', ...config })
}

export function listMyDevices(signal) {
  return myDeviceRequest({ url: '/api/user/devices', method: 'get', signal })
}

export function removeMyDevice(id, signal) {
  return myDeviceRequest({
    url: '/api/user/devices/' + encodeURIComponent(id) + '/remove',
    method: 'post',
    signal,
  })
}

export function deleteMyRemovedDevice(id, signal) {
  return myDeviceRequest({
    url: '/api/user/devices/' + encodeURIComponent(id),
    method: 'delete',
    signal,
  })
}

export function getMyDeviceExpiry(signal) {
  return myDeviceRequest({ url: '/api/user/device-expiry', method: 'get', signal })
}

export function updateMyDeviceExpiry(days, signal) {
  return myDeviceRequest({ url: '/api/user/device-expiry', method: 'put', data: { days: Number(days) }, signal })
}

export function renameMyDevice(id, label, signal) {
  return myDeviceRequest({
    url: '/api/user/devices/' + encodeURIComponent(id) + '/label',
    method: 'put',
    // 后端读的是 {"label":"..."}。空串是**合法**输入（= 恢复「未命名的设备」显示），
    // 所以不能像 blockMyDevice 那样写成 `label ? {...} : {}` —— 那会让「清空名字」
    // 变成「没传 label」，后端 bind 到零值空串，行为恰好一致但语义含混。
    // 显式传空串让意图可读。
    data: { label: String(label === null || label === undefined ? '' : label) },
    signal,
  })
}

export function blockMyDevice(id, reason, signal) {
  const data = reason ? { reason: String(reason) } : {}
  return myDeviceRequest({
    url: '/api/user/devices/' + encodeURIComponent(id) + '/block',
    method: 'post',
    data,
    signal,
  })
}

export function unblockMyDevice(blockId, signal) {
  return myDeviceRequest({
    url: '/api/user/devices/blocks/' + encodeURIComponent(blockId),
    method: 'delete',
    signal,
  })
}

export function getMyDeviceLimit(signal) {
  return myDeviceRequest({ url: '/api/user/device-limit', method: 'get', signal })
}

export function updateMyDeviceLimit(limit, signal) {
  return myDeviceRequest({
    url: '/api/user/device-limit',
    method: 'put',
    // 必须显式序列化成一个**对象**（不是裸数字）：后端读的是 {"limit":N}，
    // 传裸数字会 bind 失败并返回 400「请提供要设置的设备上限」。
    data: { limit: Number(limit) },
    signal,
  })
}

export function rotateJWTSecret() {
  return request({ url: '/api/admin/system-settings/rotate-jwt-secret', method: 'post', retryPolicy: 'single', errorFeedback: 'local' })
}

export function checkSiteHostConflicts(siteHosts) {
  return request({ url: '/api/admin/system-settings/site-host-conflicts', method: 'post', data: { siteHosts }, retryPolicy: 'single', errorFeedback: 'local' })
}

export function getInitialPasswordPrompt() {
  return request({ url: '/api/admin/security-status?prompt=1', method: 'get', retryPolicy: 'single', errorFeedback: 'local' })
}

export function answerInitialPasswordPrompt(data) {
  return request({ url: '/api/admin/initial-password', method: 'post', data, retryPolicy: 'single', errorFeedback: 'local' })
}

export function replaceScriptLink(id, data) {
  return request({ url: '/api/scripts/' + id + '/replace-link', method: 'post', data, retryPolicy: 'single', errorFeedback: 'local' })
}
