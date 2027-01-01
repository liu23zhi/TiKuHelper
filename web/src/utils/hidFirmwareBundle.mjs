import {
  sha256Hex,
  verifyFirmwareManifest,
} from './hidFirmwareImage.mjs'

// The web app is served at the site root; keep this path independent of the
// page route so the manifest and firmware image are shared by every user.
export const HID_FIRMWARE_BASE_PATH = '/firmware/hid-keyboard'

export async function loadFirmwareBundle(fetchImpl = globalThis.fetch, options = {}) {
  if (typeof fetchImpl !== 'function') throw new Error('当前环境缺少固件下载能力')
  const basePath = String(options.basePath || HID_FIRMWARE_BASE_PATH).replace(/\/+$/, '')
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
  const fetchOptions = controller ? { cache: 'no-store', signal: controller.signal } : { cache: 'no-store' }
  try {
    const manifestResponse = await fetchImpl(`${basePath}/manifest.json`, fetchOptions)
    if (!manifestResponse.ok) throw new Error('读取固件清单失败，请稍后重试')
    const manifest = await manifestResponse.json()
    verifyFirmwareManifest(manifest)
    const imageUrl = `${basePath}/${manifest.imageFile}?v=${encodeURIComponent(manifest.imageSha256.slice(0, 12))}`
    const imageResponse = await fetchImpl(imageUrl, fetchOptions)
    if (!imageResponse.ok) throw new Error('读取固件镜像失败，请稍后重试')
    const image = new Uint8Array(await imageResponse.arrayBuffer())
    if (image.length !== manifest.imageSize) throw new Error('固件镜像长度与清单不一致')
    if (await sha256Hex(image) !== manifest.imageSha256) throw new Error('固件镜像摘要校验失败')
    return { manifest, image }
  } catch (error) {
    if (timedOut) throw new Error('读取固件超时，请检查网络后重试', { cause: error })
    throw error
  } finally {
    if (timeoutId !== null) clearTimeout(timeoutId)
    if (externalSignal) externalSignal.removeEventListener('abort', onExternalAbort)
  }
}
