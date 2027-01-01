import request from '../utils/request'

// ── 用户 / 管理员共用：辅助设备鉴权与固件元数据 ─────────────────────────────

export const authorizeAuxDevice = (data) => request({
  url: '/api/aux-devices/authorize',
  method: 'post',
  data,
  retryPolicy: 'single',
  errorFeedback: 'local',
})

export const getCurrentAuxFirmware = (sn = '') => request({
  url: '/api/aux-firmware/current',
  method: 'get',
  params: sn ? { sn } : undefined,
  retryPolicy: 'single',
  errorFeedback: 'local',
})

// ── 管理员：辅助设备授权策略与设备清单 ───────────────────────────────────────

export const getAuxDevicePolicy = () => request({
  url: '/api/admin/aux-devices/policy',
  method: 'get',
  retryPolicy: 'single',
  errorFeedback: 'local',
})

export const updateAuxDevicePolicy = (authMode) => request({
  url: '/api/admin/aux-devices/policy',
  method: 'put',
  data: { authMode },
  retryPolicy: 'single',
  errorFeedback: 'local',
})

export const listAuxDevices = (params = {}) => request({
  url: '/api/admin/aux-devices',
  method: 'get',
  params,
  retryPolicy: 'single',
  errorFeedback: 'local',
})

export const createAuxDevice = (data) => request({
  url: '/api/admin/aux-devices',
  method: 'post',
  data,
  retryPolicy: 'single',
  errorFeedback: 'local',
})

export const updateAuxDevice = (id, data) => request({
  url: `/api/admin/aux-devices/${encodeURIComponent(id)}`,
  method: 'put',
  data,
  retryPolicy: 'single',
  errorFeedback: 'local',
})

export const deleteAuxDevice = (id) => request({
  url: `/api/admin/aux-devices/${encodeURIComponent(id)}`,
  method: 'delete',
  retryPolicy: 'single',
  errorFeedback: 'local',
})

export const listAuxDeviceUsageLogs = (params = {}) => request({
  url: '/api/admin/aux-devices/usage-logs',
  method: 'get',
  params,
  retryPolicy: 'single',
  errorFeedback: 'local',
})

// ── 管理员：CH552 固件版本管理 ───────────────────────────────────────────────

export const listAuxFirmwareVersions = () => request({
  url: '/api/admin/aux-firmware',
  method: 'get',
  retryPolicy: 'single',
  errorFeedback: 'local',
})

export const uploadAuxFirmwareVersion = (file, { version = '', remark = '', publish = true } = {}) => {
  const form = new FormData()
  form.append('file', file)
  if (version) form.append('version', version)
  if (remark) form.append('remark', remark)
  form.append('publish', publish ? 'true' : 'false')
  return request({
    url: '/api/admin/aux-firmware/upload',
    method: 'post',
    data: form,
    headers: { 'Content-Type': 'multipart/form-data' },
    retryPolicy: 'single',
    errorFeedback: 'local',
  })
}

export const publishAuxFirmwareVersion = (id) => request({
  url: `/api/admin/aux-firmware/${encodeURIComponent(id)}/publish`,
  method: 'post',
  retryPolicy: 'single',
  errorFeedback: 'local',
})

export const deleteAuxFirmwareVersion = (id) => request({
  url: `/api/admin/aux-firmware/${encodeURIComponent(id)}`,
  method: 'delete',
  retryPolicy: 'single',
  errorFeedback: 'local',
})

// ── 管理员：TikuBootstrap 启动器发布目录 ─────────────────────────────────────

export const getScriptBootstrapReleases = () => request({
  url: '/api/admin/script-bootstrap-releases',
  method: 'get',
  retryPolicy: 'single',
  errorFeedback: 'local',
})

export const updateScriptBootstrapReleases = (data) => request({
  url: '/api/admin/script-bootstrap-releases',
  method: 'put',
  data,
  retryPolicy: 'single',
  errorFeedback: 'local',
})

export const uploadScriptBootstrapArtifact = (file, { arch, version }) => {
  const form = new FormData()
  form.append('file', file)
  form.append('arch', arch)
  form.append('version', version)
  return request({
    url: '/api/admin/script-bootstrap-releases/upload',
    method: 'post',
    data: form,
    headers: { 'Content-Type': 'multipart/form-data' },
    retryPolicy: 'single',
    errorFeedback: 'local',
  })
}
