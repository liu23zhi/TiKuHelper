import axios from 'axios';
import { notifyWebAgreementRequired } from './webAgreementRecheck.mjs'
import { clearStoredCurrentUser, setStoredCurrentUser, getStoredCurrentUser, captureCurrentUserLease, getCurrentSessionRevision, advanceCurrentSessionRevision } from './currentUser'
import { message } from 'ant-design-vue';
import { buildAuthFailureHandling, buildResponsePayload, isPublicWechatRegisterRequest, captureTransportRequestError } from './requestHelpers.mjs'
import { executeWithRetry, toUserRequestError } from './requestRetry.mjs'

// 创建axios实例
const service = axios.create({
  baseURL: "/",
  timeout: 60 * 1000,
  withCredentials: true,
  validateStatus: function (status) {
    return status >= 200 && status < 600
  }
});
const responseInterceptor = (response, lease, config, sessionRevision) => {
  if (response.status === 200 && typeof response.data?.jwt === 'string' && response.data.jwt.trim()
    && !lease.isRetired() && sessionRevision === getCurrentSessionRevision()) {
    advanceCurrentSessionRevision()
  }
  switch (response.status) {
    case 200:
      break;
    case 401:
    case 403: {
      if (response.status === 401 && isPublicWechatRegisterRequest(response?.config?.url)) {
        break
      }
      // Deliver the original payload/diagnostic ID, but never affect a later login.
      if (!lease.isCurrent() || sessionRevision !== getCurrentSessionRevision()) break
      // Anonymous requests (no stored logged-in user when dispatched) must not
      // trigger forced logout/reload on 401 — e.g. post-login profile confirmation.
      if (response.status === 401 && !lease.hasStoredSession()) break
      if (response.status === 403 && response.data?.code === 'agreement_required' && response.data.clientKind === 'webui') {
        notifyWebAgreementRequired()
        break
      }
      if (response.status === 403 && response.data?.code === 'ACCOUNT_BANNED') {
        const user = getStoredCurrentUser()
        if (user) setStoredCurrentUser({ ...user, status: 'banned' })
      }
      const handling = buildAuthFailureHandling(response)
      // A caller with owned persistent feedback suppresses only this toast.
      // Authentication, cleanup, lease checks and the original payload remain.
      if (config?.errorFeedback !== 'local') message.error(handling.userMessage)
      if (handling.shouldLogout) {
        const adminEntry = getStoredCurrentUser()?.adminEntry === true || config.url === '/api/admin/session'
        clearStoredCurrentUser()
        window.location.href = adminEntry ? '/admin-login' : '/login'
      }
      break;
    }
    default:
      break;
  }
  return buildResponsePayload(response);
};

// Expose lease-guarded auth handling for secondary same-origin Axios clients (e.g. /sqp/api)
// without introducing extra module imports into isolated transport tests.
globalThis[Symbol.for('tiku.authBridge')] = {
  captureLease: captureCurrentUserLease,
  getSessionRevision: getCurrentSessionRevision,
  handleAuthResponse(response, lease, config, sessionRevision) {
    if (!lease || (response?.status !== 401 && response?.status !== 403)) return
    responseInterceptor(response, lease, config, sessionRevision)
  },
}

export default async function request(config) {
  const lease = captureCurrentUserLease()
  const sessionRevision = getCurrentSessionRevision()
  let dispatched = false
  try {
    const response = await executeWithRetry((attemptConfig) => {
      // Never replay A's intent with B's cookie after an observed ownership change.
      // Unknown storage does not block the first dispatch or imply retirement.
      if (dispatched && lease.isRetired()) {
        const error = new Error('请求归属已变更，已停止旧请求重试。')
        error.name = 'AbortError'
        error.code = 'ERR_CANCELED'
        throw error
      }
      dispatched = true
      return service.request(attemptConfig)
    }, config)
    return responseInterceptor(response, lease, config, sessionRevision)
  } catch (error) {
    throw captureTransportRequestError(toUserRequestError(config, error))
  } finally {
    lease.release()
  }
}
