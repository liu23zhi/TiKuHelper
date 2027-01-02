// Shared firmware contract for unified firmware/Ch552WebHid (Protocol v3 / 0x30,
// Boot0 + OnlyA + Boot0Copier + Config v2 with local finite usage limit & auto-wipe).
// Keep byte offsets, magic values, and checksums in sync with firmware/Ch552WebHid/v2/Layout.h.

export const HID_FIRMWARE_LAYOUT = Object.freeze({
  schemaVersion: 3,
  board: 'CH552',
  boardId: 0x52,
  protocol: 0x30,
  layoutId: 1,
  layout: 'CH552-Boot0-OnlyA-v3',
  flashSize: 14336,
  commitMark: 0xa55a,
  partitions: Object.freeze({
    boot0: Object.freeze({ base: 0x0000, size: 6656, headerAddr: 0x0040, file: 'Boot0.bin' }),
    onlyA: Object.freeze({ base: 0x1a00, size: 5632, trailerAddr: 0x2fe0, file: 'OnlyA.bin' }),
    config: Object.freeze({
      base: 0x3000,
      size: 2048,
      headerSize: 16,
      recordVersion: 2,
      magic: Object.freeze([0x54, 0x4b, 0x48, 0x57]), // 'TKHW'
      maxCommandBytes: 2032,
      maxUsesLimit: 65535,
    }),
    copier: Object.freeze({ base: 0x3400, size: 1024, trailerAddr: 0x37e0, file: 'Boot0Copier.bin' }),
  }),
  actions: Object.freeze({ url: 0, script: 1 }),
  formats: Object.freeze({
    url: 0,
    bootstrapHttp: 1,
    bootstrapHttps: 2,
    bootstrapCurl: 3,
    short: 4,
  }),
  defaultUrl: 'https://tiku.zelly.cn',
  defaultName: 'ChaoXing-Plus-Tools',
  maxNameChars: 32,
  usb: Object.freeze({
    hid: Object.freeze({
      vendorId: 0x1209,
      productId: 0xc55d,
      usagePage: 0xff52,
      usage: 2,
      reportId: 0,
      reportSize: 32,
      protocol: 0x30,
    }),
  }),
})

const PART = HID_FIRMWARE_LAYOUT.partitions
const CFG = PART.config
const ACTION = HID_FIRMWARE_LAYOUT.actions
const FORMAT = HID_FIRMWARE_LAYOUT.formats
const SHA256_RE = /^[a-f0-9]{64}$/

function firmwareError(message) {
  return new Error(message)
}

function u16(bytes, offset) {
  return bytes[offset] | (bytes[offset + 1] << 8)
}

function put16(bytes, offset, value) {
  bytes[offset] = value & 0xff
  bytes[offset + 1] = (value >>> 8) & 0xff
}

/** CRC-16/CCITT-FALSE (poly 0x1021, init 0xFFFF). */
export function crc16Ccitt(bytes, initial = 0xffff) {
  let crc = initial & 0xffff
  for (let i = 0; i < bytes.length; i += 1) {
    crc ^= (bytes[i] & 0xff) << 8
    for (let bit = 0; bit < 8; bit += 1) {
      crc = (crc & 0x8000) ? ((crc << 1) ^ 0x1021) & 0xffff : (crc << 1) & 0xffff
    }
  }
  return crc
}

/** Fletcher-16 matching firmware/Ch552WebHid/v2/Layout.h & ui/client.js. */
export function fletcher16(bytes) {
  let s1 = 0xff
  let s2 = 0xff
  for (let i = 0; i < bytes.length; i += 1) {
    s1 = (s1 + (bytes[i] & 0xff)) & 0xff
    s2 = (s2 + s1) & 0xff
  }
  return s1 | (s2 << 8)
}

export async function sha256Hex(bytes) {
  const digest = await globalThis.crypto.subtle.digest('SHA-256', bytes)
  return Array.from(new Uint8Array(digest), byte => byte.toString(16).padStart(2, '0')).join('')
}

export function verifyFirmwareManifest(manifest) {
  if (!manifest || typeof manifest !== 'object') throw firmwareError('固件清单格式无效')
  const parts = manifest.partitions
  if (!parts || typeof parts !== 'object') throw firmwareError('固件清单缺少分区布局信息')
  if (
    manifest.schemaVersion !== HID_FIRMWARE_LAYOUT.schemaVersion
    || manifest.board !== HID_FIRMWARE_LAYOUT.board
    || manifest.protocol !== HID_FIRMWARE_LAYOUT.protocol
    || manifest.layoutId !== HID_FIRMWARE_LAYOUT.layoutId
    || manifest.flashSize !== HID_FIRMWARE_LAYOUT.flashSize
    || manifest.configVersion !== CFG.recordVersion
    || manifest.vid !== HID_FIRMWARE_LAYOUT.usb.hid.vendorId
    || manifest.pid !== HID_FIRMWARE_LAYOUT.usb.hid.productId
    || manifest.usagePage !== HID_FIRMWARE_LAYOUT.usb.hid.usagePage
    || manifest.usage !== HID_FIRMWARE_LAYOUT.usb.hid.usage
    || parts.boot0?.base !== PART.boot0.base
    || parts.boot0?.size !== PART.boot0.size
    || parts.onlyA?.base !== PART.onlyA.base
    || parts.onlyA?.size !== PART.onlyA.size
    || parts.config?.base !== CFG.base
    || parts.config?.size !== CFG.size
    || parts.config?.headerSize !== CFG.headerSize
    || parts.config?.maxCommandBytes !== CFG.maxCommandBytes
    || parts.copier?.base !== PART.copier.base
    || parts.copier?.size !== PART.copier.size
  ) {
    throw firmwareError('固件清单布局与当前 CH552 v3 协议不一致，请刷新页面后重试')
  }
  for (const key of ['boot0', 'onlyA', 'copier']) {
    if (!SHA256_RE.test(String(parts[key]?.sha256 || ''))) {
      throw firmwareError(`固件清单缺少有效的 ${key} SHA-256 摘要`)
    }
  }
  if (
    !Number.isInteger(manifest.boot0Version) || manifest.boot0Version < 0 || manifest.boot0Version > 255
    || !Number.isInteger(manifest.boot0Abi) || manifest.boot0Abi < 1 || manifest.boot0Abi > 255
    || !Number.isInteger(manifest.appVersion) || manifest.appVersion < 0 || manifest.appVersion > 255
  ) {
    throw firmwareError('固件清单版本号无效')
  }
  return true
}

export function verifySegmentHeader(segment, magic) {
  if (!(segment instanceof Uint8Array)) throw firmwareError(`${magic} 固件段格式无效`)
  let expectedSize, hdrOff, bodyOff, bodyLen
  if (magic === 'CXB0') {
    expectedSize = PART.boot0.size
    hdrOff = PART.boot0.headerAddr
    bodyOff = hdrOff + 32
    bodyLen = expectedSize - bodyOff
  } else if (magic === 'CXA1') {
    expectedSize = PART.onlyA.size
    hdrOff = expectedSize - 32
    bodyOff = 0
    bodyLen = expectedSize - 32
  } else if (magic === 'CXCP') {
    expectedSize = PART.copier.size
    hdrOff = expectedSize - 32
    bodyOff = 0
    bodyLen = expectedSize - 32
  } else {
    throw firmwareError(`不支持的固件段标识 ${magic}`)
  }
  if (segment.length !== expectedSize) {
    throw firmwareError(`${magic} 固件长度异常（期望 ${expectedSize} B，实际 ${segment.length} B）`)
  }
  const header = segment.subarray(hdrOff, hdrOff + 32)
  const actualMagic = String.fromCharCode(header[0], header[1], header[2], header[3])
  if (actualMagic !== magic) {
    throw firmwareError(`未检测到有效 ${magic} 固件头（读取到 ${actualMagic}）`)
  }
  if (
    header[4] !== HID_FIRMWARE_LAYOUT.boardId
    || header[5] !== HID_FIRMWARE_LAYOUT.protocol
    || header[6] !== HID_FIRMWARE_LAYOUT.layoutId
  ) {
    throw firmwareError(`${magic} 板型、协议或分区布局不兼容`)
  }
  if (u16(header, 30) !== HID_FIRMWARE_LAYOUT.commitMark) {
    throw firmwareError(`${magic} 提交标记无效`)
  }
  if (crc16Ccitt(header.subarray(0, 20)) !== u16(header, 20) || fletcher16(header.subarray(0, 20)) !== u16(header, 22)) {
    throw firmwareError(`${magic} 头部双校验失败`)
  }
  const body = segment.subarray(bodyOff, bodyOff + bodyLen)
  if (crc16Ccitt(body) !== u16(header, 16) || fletcher16(body) !== u16(header, 18)) {
    throw firmwareError(`${magic} 代码区双校验失败`)
  }
  if (magic === 'CXB0' && (u16(segment, 0) !== 0x0102 || u16(segment, 2) !== 0x0000)) {
    throw firmwareError('Boot0 复位向量不是合法的 LJMP 0x0100')
  }
  return {
    magic,
    version: header[7],
    abi: header[8],
    subver: header[9],
    codeBytes: u16(header, 10),
    segBase: u16(header, 12),
    segSize: u16(header, 14),
  }
}

export function normalizeConfigFormat(format, action = 'script') {
  if (action === 'url') return FORMAT.url
  if (typeof format === 'number' && format >= FORMAT.bootstrapHttp && format <= FORMAT.short) {
    return format
  }
  if (Object.hasOwn(FORMAT, String(format)) && format !== 'url') {
    return FORMAT[String(format)]
  }
  throw firmwareError('不支持的命令下载格式')
}

export function encodeConfigV2(manifest, selection = {}) {
  verifyFirmwareManifest(manifest)
  const actionStr = String(selection.action || '')
  const isScript = actionStr === 'script'
  if (actionStr !== 'url' && !isScript) {
    throw firmwareError('未知的辅助设备写入动作')
  }
  const command = isScript ? String(selection.command ?? '') : ''
  const formatCode = isScript ? normalizeConfigFormat(selection.format, 'script') : FORMAT.url
  if (!isScript && command) {
    throw firmwareError('打开默认网站模式仅接受空命令')
  }
  if (isScript) {
    if (!command.length) throw firmwareError('命令为空，已取消写入')
    if (command.length > CFG.maxCommandBytes) {
      throw firmwareError(`命令长度 ${command.length} 字节，超过设备可写入上限 ${CFG.maxCommandBytes} 字节`)
    }
    for (let i = 0; i < command.length; i += 1) {
      const code = command.charCodeAt(i)
      if (code < 0x20 || code > 0x7e) {
        throw firmwareError('命令仅允许可打印 ASCII 字符（0x20..0x7E），请重新生成后再写入')
      }
    }
  }
  const rawMaxUses = selection.maxUses === undefined || selection.maxUses === null || selection.maxUses === ''
    ? 0
    : Number(selection.maxUses)
  if (!Number.isInteger(rawMaxUses) || rawMaxUses < 0 || rawMaxUses > CFG.maxUsesLimit) {
    throw firmwareError(`本地使用次数须为 0（无限）至 ${CFG.maxUsesLimit} 的整数`)
  }

  const bytes = new Uint8Array(CFG.headerSize + command.length)
  bytes.set(CFG.magic, 0)
  bytes[4] = CFG.recordVersion
  bytes[5] = isScript ? ACTION.script : ACTION.url
  bytes[6] = formatCode
  bytes[7] = 0
  put16(bytes, 8, command.length)
  put16(bytes, 10, rawMaxUses)
  for (let i = 0; i < command.length; i += 1) {
    bytes[CFG.headerSize + i] = command.charCodeAt(i)
  }
  const crcBuf = new Uint8Array(12 + command.length)
  crcBuf.set(bytes.subarray(0, 12), 0)
  crcBuf.set(bytes.subarray(CFG.headerSize), 12)
  const crc = crc16Ccitt(crcBuf)
  put16(bytes, 12, crc)
  put16(bytes, 14, HID_FIRMWARE_LAYOUT.commitMark)

  return {
    bytes,
    crc,
    action: isScript ? 'script' : 'url',
    formatCode,
    maxUses: rawMaxUses,
    commandLength: command.length,
  }
}

export function encodeUsbProductName(text) {
  const trimmed = String(text ?? '').trim()
  for (let i = 0; i < trimmed.length; i += 1) {
    const code = trimmed.charCodeAt(i)
    if (
      code <= 0x1f
      || (code >= 0x7f && code <= 0x9f)
      || code === 0x2028
      || code === 0x2029
      || (code >= 0xd800 && code <= 0xdfff)
    ) {
      throw firmwareError('USB 显示名称包含非法控制字符或代理项')
    }
  }
  if (trimmed.length > HID_FIRMWARE_LAYOUT.maxNameChars) {
    throw firmwareError(`USB 显示名称最多 ${HID_FIRMWARE_LAYOUT.maxNameChars} 个字符`)
  }
  const bytes = new Uint8Array(trimmed.length * 2)
  for (let i = 0; i < trimmed.length; i += 1) {
    put16(bytes, i * 2, trimmed.charCodeAt(i))
  }
  return {
    text: trimmed,
    bytes,
    crc: crc16Ccitt(bytes),
  }
}
