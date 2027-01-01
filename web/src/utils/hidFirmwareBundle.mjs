import {
  sha256Hex,
  verifyFirmwareManifest,
  verifySegmentHeader,
} from './hidFirmwareImage.mjs'

export const AUX_FIRMWARE_CURRENT_ENDPOINT = '/api/aux-firmware/current'
export const AUX_DEVICE_AUTHORIZE_ENDPOINT = '/api/aux-devices/authorize'

// Strictly allowlisted segments for WebHID flashing. Ordinary users NEVER download
// full 14 KiB Ch552WebHid.bin / .hex factory images.
const ALLOWED_WEBHID_PARTS = Object.freeze({
  'Boot0.bin': { key: 'boot0', magic: 'CXB0' },
  'OnlyA.bin': { key: 'onlyA', magic: 'CXA1' },
  'Boot0Copier.bin': { key: 'copier', magic: 'CXCP' },
})

function buildFetchContext(options = {}) {
  const externalSignal = options.signal
  const timeoutMs = Number(options.timeoutMs)
  const useAbort = Boolean(externalSignal) || (Number.isFinite(timeoutMs) && timeoutMs > 0)
  let controller = null
  let timeoutId = null
  let timedOut = false
  const onExternalAbort = () => controller?.abort()
  if (useAbort && typeof AbortController !== 'undefined') {
    controller = new AbortController()
    if (externalSignal) {
      if (externalSignal.aborted) controller.abort()
      else externalSignal.addEventListener('abort', onExternalAbort, { once: true })
    }
    if (Number.isFinite(timeoutMs) && timeoutMs > 0) {
      timeoutId = setTimeout(() => { timedOut = true; controller.abort() }, timeoutMs)
    }
  }
  return {
    signal: controller?.signal,
    isTimedOut: () => timedOut,
    cleanup() {
      if (timeoutId !== null) clearTimeout(timeoutId)
      if (externalSignal) externalSignal.removeEventListener('abort', onExternalAbort)
    },
  }
}

async function readErrorMessage(response, fallback) {
  try {
    const data = await response.json()
    const msg = String(data?.message || data?.reason || '').trim()
    if (msg) return msg
  } catch {
    // Ignore non-JSON bodies
  }
  return fallback
}

export async function loadCurrentFirmwareInfo(fetchImpl = globalThis.fetch, options = {}) {
  if (typeof fetchImpl !== 'function') throw new Error('当前环境缺少固件读取能力')
  const endpoint = String(options.endpoint || AUX_FIRMWARE_CURRENT_ENDPOINT).replace(/\/+$/, '')
  const sn = String(options.sn || '').trim().toUpperCase()
  const url = sn ? `${endpoint}?sn=${encodeURIComponent(sn)}` : endpoint
  const ctx = buildFetchContext(options)
  try {
    const fetchOptions = {
      cache: 'no-store',
      credentials: 'include',
      ...(ctx.signal ? { signal: ctx.signal } : {}),
    }
    const response = await fetchImpl(url, fetchOptions)
    if (!response.ok) {
      const fallback = response.status === 403
        ? '当前辅助设备未获授权，请检查白名单/黑名单策略'
        : '读取服务端当前 CH552 固件清单失败，请稍后重试'
      throw new Error(await readErrorMessage(response, fallback))
    }
    const data = await response.json()
    const manifest = data?.manifest || data
    verifyFirmwareManifest(manifest)
    return {
      source: String(data?.source || 'embedded'),
      id: Number(data?.id) || 0,
      version: String(data?.version || manifest.version || ''),
      boot0Version: Number(data?.boot0Version ?? manifest.boot0Version),
      boot0Abi: Number(data?.boot0Abi ?? manifest.boot0Abi),
      boot1Version: Number(data?.boot1Version ?? manifest.boot1Version ?? 1),
      appVersion: Number(data?.appVersion ?? manifest.appVersion),
      copierVersion: Number(data?.copierVersion ?? manifest.copierVersion ?? 1),
      manifest,
    }
  } catch (error) {
    if (ctx.isTimedOut()) throw new Error('读取固件清单超时，请检查网络后重试', { cause: error })
    throw error
  } finally {
    ctx.cleanup()
  }
}

export async function authorizeAuxDeviceSn(info, fetchImpl = globalThis.fetch, options = {}) {
  if (typeof fetchImpl !== 'function') throw new Error('当前环境缺少网络请求能力')
  const sn = String(info?.id || info?.sn || '').trim().toUpperCase()
  if (!/^[0-9A-F]{8}$/.test(sn)) {
    throw new Error('CH552 芯片唯一标识（SN）无效')
  }
  const endpoint = String(options.endpoint || AUX_DEVICE_AUTHORIZE_ENDPOINT)
  const ctx = buildFetchContext(options)
  try {
    const response = await fetchImpl(endpoint, {
      method: 'POST',
      cache: 'no-store',
      credentials: 'include',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        sn,
        boot0Version: Number(info?.boot0Version) || 0,
        boot0Abi: Number(info?.boot0Abi) || 0,
        boot1Version: Number(info?.boot1Version) || 0,
        appVersion: Number(info?.appVersion) || 0,
        forFlash: options.forFlash !== false,
      }),
      ...(ctx.signal ? { signal: ctx.signal } : {}),
    })
    let data = null
    try { data = await response.json() } catch { data = null }
    if (!response.ok || data?.allowed === false) {
      const msg = String(data?.reason || data?.message || '').trim()
        || (response.status === 403 ? `设备 SN ${sn} 未通过授权校验（请确认白名单/黑名单策略）` : '辅助设备授权核验失败，请稍后重试')
      const err = new Error(msg)
      err.status = response.status
      err.authResult = data
      throw err
    }
    return data || { allowed: true, sn }
  } catch (error) {
    if (ctx.isTimedOut()) throw new Error('核验辅助设备授权超时，请稍后重试', { cause: error })
    throw error
  } finally {
    ctx.cleanup()
  }
}

export async function downloadAuxFirmwarePart(name, manifest, options = {}) {
  verifyFirmwareManifest(manifest)
  const spec = ALLOWED_WEBHID_PARTS[name]
  if (!spec) {
    throw new Error(`不允许通过 WebHID 下载的固件文件：${name}`)
  }
  const fetchImpl = options.fetchImpl || globalThis.fetch
  if (typeof fetchImpl !== 'function') throw new Error('当前环境缺少固件下载能力')
  const sn = String(options.sn || '').trim().toUpperCase()
  if (!/^[0-9A-F]{8}$/.test(sn)) {
    throw new Error('下载固件段前必须先读取有效的 CH552 芯片 SN')
  }
  const partMeta = manifest.partitions[spec.key]
  const baseEndpoint = String(options.endpoint || AUX_FIRMWARE_CURRENT_ENDPOINT).replace(/\/+$/, '')
  const url = `${baseEndpoint}/file/${encodeURIComponent(name)}?sn=${encodeURIComponent(sn)}`
  const ctx = buildFetchContext(options)
  try {
    const response = await fetchImpl(url, {
      cache: 'no-store',
      credentials: 'include',
      ...(ctx.signal ? { signal: ctx.signal } : {}),
    })
    if (!response.ok) {
      const fallback = response.status === 403
        ? `设备 SN ${sn} 未获授权，拒绝下载 ${name}`
        : `下载固件段 ${name} 失败，请稍后重试`
      throw new Error(await readErrorMessage(response, fallback))
    }
    const bytes = new Uint8Array(await response.arrayBuffer())
    if (bytes.length !== partMeta.size) {
      throw new Error(`${name} 长度异常（期望 ${partMeta.size} B，实际 ${bytes.length} B）`)
    }
    const actualSha = await sha256Hex(bytes)
    if (actualSha !== partMeta.sha256) {
      throw new Error(`${name} SHA-256 摘要校验失败`)
    }
    verifySegmentHeader(bytes, spec.magic)
    return bytes
  } catch (error) {
    if (ctx.isTimedOut()) throw new Error(`下载固件段 ${name} 超时，请稍后重试`, { cause: error })
    throw error
  } finally {
    ctx.cleanup()
  }
}
