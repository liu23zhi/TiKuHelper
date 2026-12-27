// Shared firmware-image contract for firmware/HidKeyboard and the web flasher.
// Keep this in sync with the generated firmware header; the build tool checks it.

export const HID_FIRMWARE_LAYOUT = Object.freeze({
  schema: 1,
  imageSize: 0x3800,
  codeLimit: 0x2400,
  runCommandLimit: 255,
  config: Object.freeze({
    address: 0x2400,
    slotSize: 0x1400,
    headerSize: 16,
    recordVersion: 1,
    magic: Object.freeze([0x54, 0x4b, 0x48, 0x57]),
    maxCommandBytes: 0x1400 - 16,
  }),
  actions: Object.freeze({ url: 0, script: 1 }),
  formats: Object.freeze({ url: 0, ps1: 1, hta: 2 }),
  // Byte 7 of the record header was reserved before this field existed.
  // Keeping altCode at 0 makes old records select the IME-independent default.
  imeModes: Object.freeze({ altCode: 0, capsLock: 1 }),
  defaultImeMode: 'altCode',
  defaultUrl: 'https://tiku.zelly.cn',
  usb: Object.freeze({
    hid: Object.freeze({
      vendorId: 0x1209,
      productId: 0xc55d,
      // Feature-field usage inside the single keyboard top-level collection;
      // this is not a WebHID top-level collection filter.
      usagePage: 0xff52,
      usage: 1,
      featureReportId: 0,
      featureReportSize: 8,
      protocolVersion: 1,
    }),
  }),
})

const CONFIG = HID_FIRMWARE_LAYOUT.config
const ACTION = HID_FIRMWARE_LAYOUT.actions
const FORMAT = HID_FIRMWARE_LAYOUT.formats
const IME_MODE = HID_FIRMWARE_LAYOUT.imeModes

function firmwareError(message) {
  return new Error(message)
}

function assertManifest(manifest) {
  if (!manifest || typeof manifest !== 'object') throw firmwareError('固件清单格式无效')
  const config = manifest.config
  if (!config || typeof config !== 'object') throw firmwareError('固件清单缺少布局信息')
  if (
    manifest.schema !== HID_FIRMWARE_LAYOUT.schema
    || manifest.imageSize !== HID_FIRMWARE_LAYOUT.imageSize
    || manifest.codeLimit !== HID_FIRMWARE_LAYOUT.codeLimit
    || manifest.runCommandLimit !== HID_FIRMWARE_LAYOUT.runCommandLimit
    || config.address !== CONFIG.address
    || config.slotSize !== CONFIG.slotSize
    || config.headerSize !== CONFIG.headerSize
    || config.recordVersion !== CONFIG.recordVersion
    || config.maxCommandBytes !== CONFIG.maxCommandBytes
    || !Array.isArray(config.magic)
    || config.magic.length !== 4
    || config.magic.some((value, index) => value !== CONFIG.magic[index])
    || manifest.actions?.url !== ACTION.url
    || manifest.actions?.script !== ACTION.script
    || manifest.formats?.url !== FORMAT.url
    || manifest.formats?.ps1 !== FORMAT.ps1
    || manifest.formats?.hta !== FORMAT.hta
    || manifest.imeModes?.altCode !== IME_MODE.altCode
    || manifest.imeModes?.capsLock !== IME_MODE.capsLock
    || manifest.defaultImeMode !== HID_FIRMWARE_LAYOUT.defaultImeMode
    || manifest.usb?.hid?.vendorId !== HID_FIRMWARE_LAYOUT.usb.hid.vendorId
    || manifest.usb?.hid?.productId !== HID_FIRMWARE_LAYOUT.usb.hid.productId
    || manifest.usb?.hid?.usagePage !== HID_FIRMWARE_LAYOUT.usb.hid.usagePage
    || manifest.usb?.hid?.usage !== HID_FIRMWARE_LAYOUT.usb.hid.usage
    || manifest.usb?.hid?.featureReportId !== HID_FIRMWARE_LAYOUT.usb.hid.featureReportId
    || manifest.usb?.hid?.featureReportSize !== HID_FIRMWARE_LAYOUT.usb.hid.featureReportSize
    || manifest.usb?.hid?.protocolVersion !== HID_FIRMWARE_LAYOUT.usb.hid.protocolVersion
  ) {
    throw firmwareError('固件清单布局与当前网页版本不一致，请刷新页面后重试')
  }
  if (!/^[a-f0-9]{64}$/.test(String(manifest.imageSha256 || ''))) {
    throw firmwareError('固件清单镜像摘要无效')
  }
  if (!/^[A-Za-z0-9._-]+$/.test(String(manifest.imageFile || ''))) {
    throw firmwareError('固件清单镜像文件名无效')
  }
}

export function verifyFirmwareManifest(manifest) {
  assertManifest(manifest)
  return true
}

/** CRC-16/CCITT-FALSE, optionally continuing an existing CRC. */
export function crc16Ccitt(bytes, initial = 0xffff) {
  let crc = initial & 0xffff
  for (const byte of bytes) {
    crc ^= (byte & 0xff) << 8
    for (let bit = 0; bit < 8; bit += 1) {
      crc = (crc & 0x8000) ? ((crc << 1) ^ 0x1021) & 0xffff : (crc << 1) & 0xffff
    }
  }
  return crc
}

export function buildFirmwareManifest({ firmwareVersion = '1.0.0', imageSha256 } = {}) {
  return {
    schema: HID_FIRMWARE_LAYOUT.schema,
    firmwareVersion,
    imageFile: 'HidKeyboard.bin',
    imageSize: HID_FIRMWARE_LAYOUT.imageSize,
    imageSha256: String(imageSha256 || ''),
    codeLimit: HID_FIRMWARE_LAYOUT.codeLimit,
    runCommandLimit: HID_FIRMWARE_LAYOUT.runCommandLimit,
    config: {
      address: CONFIG.address,
      slotSize: CONFIG.slotSize,
      headerSize: CONFIG.headerSize,
      recordVersion: CONFIG.recordVersion,
      magic: [...CONFIG.magic],
      maxCommandBytes: CONFIG.maxCommandBytes,
    },
    actions: { ...ACTION },
    formats: { ...FORMAT },
    imeModes: { ...IME_MODE },
    defaultImeMode: HID_FIRMWARE_LAYOUT.defaultImeMode,
    defaultUrl: HID_FIRMWARE_LAYOUT.defaultUrl,
    usb: {
      hid: { ...HID_FIRMWARE_LAYOUT.usb.hid },
    },
  }
}

function checkedSelection(selection = {}) {
  const action = String(selection.action || '')
  const format = String(selection.format || '')
  const command = String(selection.command ?? '')
  const imeMode = String(selection.imeMode ?? HID_FIRMWARE_LAYOUT.defaultImeMode)
  if (!Object.prototype.hasOwnProperty.call(IME_MODE, imeMode)) {
    throw firmwareError('未知的输入法处理模式')
  }
  if (action === 'url') {
    if (format !== 'url') throw firmwareError('打开网站动作的命令格式必须为 url')
    if (command) throw firmwareError('打开网站动作只接受空命令')
    return { action: ACTION.url, format: FORMAT.url, command, imeMode }
  }
  if (action !== 'script') throw firmwareError('未知的固件动作')
  if (format !== 'ps1' && format !== 'hta') throw firmwareError('长命令格式仅支持 PS1 或 HTA')
  if (!command) throw firmwareError('长命令为空，写入已取消')
  if (![...command].every(char => {
    const code = char.charCodeAt(0)
    return code >= 0x20 && code <= 0x7e
  })) {
    throw firmwareError('长命令包含不支持的字符，请重新生成后再写入')
  }
  if (command.length > CONFIG.maxCommandBytes) {
    throw firmwareError(`长命令超过设备可写入上限（${CONFIG.maxCommandBytes} 字节）`)
  }
  if (format === 'ps1' && !/^powershell(?:\.exe)? /i.test(command)) {
    throw firmwareError('PS1 长命令格式无效')
  }
  if (format === 'hta' && !/^mshta /i.test(command)) {
    throw firmwareError('HTA 长命令格式无效')
  }
  return {
    action: ACTION.script,
    format: format === 'ps1' ? FORMAT.ps1 : FORMAT.hta,
    command,
    imeMode,
  }
}

export function encodeFirmwareRecord(manifest, selection) {
  assertManifest(manifest)
  const { action, format, command, imeMode } = checkedSelection(selection)
  const commandBytes = new TextEncoder().encode(command)
  const record = new Uint8Array(CONFIG.headerSize + commandBytes.length)
  record.set(CONFIG.magic, 0)
  record[4] = CONFIG.recordVersion
  record[5] = action
  record[6] = format
  record[7] = IME_MODE[imeMode]
  record[8] = commandBytes.length & 0xff
  record[9] = (commandBytes.length >>> 8) & 0xff
  record[10] = 0
  record[11] = 0
  record.set(commandBytes, CONFIG.headerSize)
  const crc = crc16Ccitt(commandBytes, crc16Ccitt(record.subarray(0, 12)))
  record[12] = crc & 0xff
  record[13] = (crc >>> 8) & 0xff
  record[14] = 0
  record[15] = 0
  return record
}

/** Return a copy of the base image with one complete firmware record in the reserved slot. */
export function patchFirmwareImage(baseImage, manifest, selection) {
  assertManifest(manifest)
  if (!(baseImage instanceof Uint8Array) || baseImage.byteLength !== manifest.imageSize) {
    throw firmwareError(`固件镜像长度不符：需要 ${manifest.imageSize} 字节`)
  }
  const record = encodeFirmwareRecord(manifest, selection)
  if (record.length > CONFIG.slotSize) throw firmwareError('长命令超过设备可写入上限')
  const image = baseImage.slice()
  image.fill(0xff, CONFIG.address, CONFIG.address + CONFIG.slotSize)
  image.set(record, CONFIG.address)
  return image
}

export async function sha256Hex(bytes) {
  const digest = await globalThis.crypto.subtle.digest('SHA-256', bytes)
  return [...new Uint8Array(digest)].map(byte => byte.toString(16).padStart(2, '0')).join('')
}
