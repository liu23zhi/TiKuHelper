import request from '../utils/request'

export function getExtensionUpdateConfig() {
  return request({ url: '/api/extensions/config', method: 'get' })
}

export function saveExtensionUpdateConfig(data) {
  return request({ url: '/api/extensions/config', method: 'put', data })
}

export function refreshExtensionUpdate(source) {
  if (!['edge', 'chrome'].includes(source)) throw new Error('扩展来源无效')
  return request({ url: `/api/extensions/${source}/refresh`, method: 'post', timeout: 120_000 })
}

const testURL = '/api/admin/extension-test'
const testRequest = config => request({ url: testURL, retryPolicy: 'single', errorFeedback: 'local', ...config })

export function getExtensionTest(signal) {
  return testRequest({ method: 'get', signal })
}

export function uploadExtensionTest(file, signal) {
  const data = new FormData()
  data.append('file', file)
  return testRequest({ method: 'post', data, timeout: 120_000, signal })
}

export function setExtensionTestEnabled(enabled, sha256, signal) {
  if (typeof enabled !== 'boolean' || typeof sha256 !== 'string' || !/^[a-f0-9]{64}$/.test(sha256)) {
    throw new Error('请重新核对测试包')
  }
  return testRequest({ method: 'put', data: { enabled, sha256 }, signal })
}

export function deleteExtensionTest(signal) {
  return testRequest({ method: 'delete', signal })
}
