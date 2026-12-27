import { HID_FIRMWARE_LAYOUT } from './hidFirmwareImage.mjs'

const CMD = Object.freeze({
  IDENTIFY: 0xa1,
  ISP_END: 0xa2,
  ISP_KEY: 0xa3,
  ERASE: 0xa4,
  PROGRAM: 0xa5,
  VERIFY: 0xa6,
  READ_CONFIG: 0xa7,
})

const SECTOR_SIZE = 1024
const FLASH_CHUNK = 56
const KEY_SEED_LENGTH = 30
const CFG_MASK_ALL = 0x1f
const USB_TIMEOUT_MS = 5000

function u16le(value) {
  return [value & 0xff, (value >>> 8) & 0xff]
}

function u32le(value) {
  return [value & 0xff, (value >>> 8) & 0xff, (value >>> 16) & 0xff, (value >>> 24) & 0xff]
}

export function checksum8(bytes) {
  let sum = 0
  for (const byte of bytes) sum = (sum + byte) & 0xff
  return sum
}

export function makeXorKey(uid, chipId) {
  const sum = checksum8(uid)
  const key = new Uint8Array(8).fill(sum)
  key[7] = (sum + (chipId & 0xff)) & 0xff
  return key
}

function xorWithKey(data, key) {
  const out = new Uint8Array(data.length)
  for (let index = 0; index < data.length; index += 1) out[index] = data[index] ^ key[index & 7]
  return out
}

function randomByte() {
  const bytes = new Uint8Array(1)
  if (globalThis.crypto?.getRandomValues) globalThis.crypto.getRandomValues(bytes)
  else bytes[0] = Math.floor(Math.random() * 256)
  return bytes[0]
}

export function buildIdentifyCommand(deviceId = 0, deviceType = 0) {
  const magic = new TextEncoder().encode('MCU ISP & WCH.CN')
  const command = new Uint8Array(5 + magic.length)
  command[0] = CMD.IDENTIFY
  command[1] = 0x12
  command[2] = 0
  command[3] = deviceId & 0xff
  command[4] = deviceType & 0xff
  command.set(magic, 5)
  return command
}

export function buildIspEndCommand(reason = 1) {
  return Uint8Array.from([CMD.ISP_END, 1, 0, reason & 0xff])
}

export function buildIspKeyCommand(seedLength = KEY_SEED_LENGTH) {
  return Uint8Array.from([CMD.ISP_KEY, seedLength & 0xff, 0, ...new Uint8Array(seedLength)])
}

export function buildEraseCommand(sectors) {
  return Uint8Array.from([CMD.ERASE, 4, 0, ...u32le(sectors >>> 0)])
}

export function buildReadConfigCommand(mask = CFG_MASK_ALL) {
  return Uint8Array.from([CMD.READ_CONFIG, 2, 0, mask & 0xff, 0])
}

function buildAddressCommand(command, address, data, padding) {
  const payloadSize = 4 + 1 + data.length
  const buffer = new Uint8Array(3 + payloadSize)
  buffer[0] = command
  const length = u16le(payloadSize)
  buffer[1] = length[0]
  buffer[2] = length[1]
  const location = u32le(address >>> 0)
  buffer.set(location, 3)
  buffer[7] = padding & 0xff
  buffer.set(data, 8)
  return buffer
}

export function buildProgramCommand(address, data, padding) {
  return buildAddressCommand(CMD.PROGRAM, address, data, padding)
}

export function buildVerifyCommand(address, data, padding) {
  return buildAddressCommand(CMD.VERIFY, address, data, padding)
}

export function parseIspResponse(raw) {
  if (!raw || raw.length < 4) throw new Error('WCH ISP 响应过短')
  const command = raw[0]
  const status = raw[1]
  const length = raw[2] | (raw[3] << 8)
  if (raw.length < 4 + length) throw new Error('WCH ISP 响应长度不符')
  const payload = raw.slice(4, 4 + length)
  if (status !== 0x00 && status !== 0x82 && status !== 0x14) {
    throw new Error(`WCH ISP 响应失败，status=0x${status.toString(16)}`)
  }
  return { command, status, ok: true, payload, raw }
}

function padToSector(image) {
  const remainder = image.length % SECTOR_SIZE
  if (remainder === 0) return image.slice()
  const padded = new Uint8Array(image.length + SECTOR_SIZE - remainder)
  padded.set(image)
  return padded
}

function defaultSleep(milliseconds) {
  return new Promise(resolve => setTimeout(resolve, milliseconds))
}

function notify(progress, phase, done, total) {
  if (typeof progress === 'function') progress({ phase, done, total })
}

function requireOkResponse(response, label) {
  if (!response || response.ok !== true) throw new Error(`${label} 响应失败`)
  return response
}

export async function programCh552(transport, firmware, options = {}) {
  if (!transport || typeof transport.transfer !== 'function') throw new Error('缺少 USB 传输对象')
  if (!(firmware instanceof Uint8Array) || firmware.length === 0) throw new Error('固件镜像为空')
  const maxImageSize = options.maxImageSize ?? HID_FIRMWARE_LAYOUT.imageSize
  if (firmware.length > maxImageSize) throw new Error('固件镜像超过设备容量')
  const sleep = options.sleep || defaultSleep
  const progress = options.onProgress

  notify(progress, 'identify', 0, 1)
  const identify = requireOkResponse(await transport.transfer(buildIdentifyCommand(0, 0), 2000), '识别')
  if (identify.payload.length < 2) throw new Error('芯片识别响应过短')
  const chipId = identify.payload[0]
  const deviceType = identify.payload[1]
  if (chipId !== 0x52 || deviceType !== 0x11) {
    throw new Error(`目标芯片不是 CH552（chip=0x${chipId.toString(16)}, type=0x${deviceType.toString(16)}）`)
  }
  notify(progress, 'identify', 1, 1)

  notify(progress, 'read-config', 0, 1)
  const config = requireOkResponse(await transport.transfer(buildReadConfigCommand(CFG_MASK_ALL), 2000), '读取配置')
  if (config.payload.length < 22) throw new Error('CH552 配置响应过短，缺少 UID')
  const bootloaderVersion = Array.from(config.payload.slice(14, 18))
  const uid = Array.from(config.payload.slice(18, 22))
  notify(progress, 'read-config', 1, 1)

  const padded = padToSector(firmware)
  // CH55x erases at least 8 sectors. Never ask for one extra 1 KiB sector:
  // the 14 KiB CH552 image ends exactly at 0x3800.
  const sectors = Math.max(8, Math.ceil(padded.length / SECTOR_SIZE))

  notify(progress, 'erase', 0, sectors)
  requireOkResponse(await transport.transfer(buildEraseCommand(sectors), 10000), '擦除')
  notify(progress, 'erase', sectors, sectors)
  await sleep(1000)

  const key = makeXorKey(uid, chipId)
  const expectedKeyChecksum = checksum8(key)
  async function sendKey() {
    const response = requireOkResponse(await transport.transfer(buildIspKeyCommand(), 2000), '设置密钥')
    if (response.payload[0] !== expectedKeyChecksum) {
      throw new Error(`WCH ISP 密钥校验失败：期望 0x${expectedKeyChecksum.toString(16)}`)
    }
  }

  await sendKey()
  notify(progress, 'write', 0, padded.length)
  let address = 0
  for (let offset = 0; offset < padded.length; offset += FLASH_CHUNK) {
    const chunk = padded.slice(offset, offset + FLASH_CHUNK)
    const encrypted = xorWithKey(chunk, key)
    const result = requireOkResponse(await transport.transfer(buildProgramCommand(address, encrypted, randomByte()), 300), '写入固件')
    if (result.payload[0] !== 0) throw new Error(`BootROM 未接受写入地址 0x${address.toString(16)}`)
    address += chunk.length
    notify(progress, 'write', address, padded.length)
  }
  const finalResult = requireOkResponse(await transport.transfer(buildProgramCommand(address, new Uint8Array(0), randomByte()), 300), '结束写入')
  // CH552 bootloader 2.50 acknowledges the terminating empty write with 0xFE.
  if (finalResult.payload[0] !== 0 && finalResult.payload[0] !== 0xfe) throw new Error('BootROM 未接受写入收尾命令')
  await sleep(500)

  if (options.verify !== false) {
    await sendKey()
    notify(progress, 'verify', 0, padded.length)
    let verifyAddress = 0
    for (let offset = 0; offset < padded.length; offset += FLASH_CHUNK) {
      const chunk = padded.slice(offset, offset + FLASH_CHUNK)
      const encrypted = xorWithKey(chunk, key)
      const result = requireOkResponse(await transport.transfer(buildVerifyCommand(verifyAddress, encrypted, randomByte()), 1000), '校验固件')
      if (result.payload[0] !== 0) throw new Error(`固件校验失败：地址 0x${verifyAddress.toString(16)}`)
      verifyAddress += chunk.length
      notify(progress, 'verify', verifyAddress, padded.length)
    }
  }

  if (options.reset !== false) {
    notify(progress, 'reset', 0, 1)
    try {
      requireOkResponse(await transport.transfer(buildIspEndCommand(1), 1000), '复位')
    } catch {
      // The device normally disconnects as soon as it accepts ISP_END.
    }
    notify(progress, 'reset', 1, 1)
  }

  return { chipId, deviceType, uid, bootloaderVersion, paddedLength: padded.length, sectors }
}

/** WebUSB transport for the CH55x factory bootloader (VID 4348/1a86, PID 55e0). */
export class WebUsbIspTransport {
  constructor(device, options = {}) {
    this.device = device
    this.interfaceNumber = options.interfaceNumber ?? HID_FIRMWARE_LAYOUT.usb.bootloader.interfaceNumber
    this.endpointOut = options.endpointOut ?? HID_FIRMWARE_LAYOUT.usb.bootloader.endpointOut
    this.endpointIn = options.endpointIn ?? HID_FIRMWARE_LAYOUT.usb.bootloader.endpointIn
  }

  async open() {
    if (!this.device) throw new Error('没有可用的 WCH USB 设备')
    if (!this.device.opened) await this.device.open()
    if (!this.device.configuration || this.device.configuration.configurationValue !== 1) {
      await this.device.selectConfiguration(1)
    }
    const intf = this.device.configuration?.interfaces?.find(item => item.interfaceNumber === this.interfaceNumber)
    const endpoints = intf?.alternates?.flatMap(alternate => alternate.endpoints) || []
    const hasOut = endpoints.some(endpoint => endpoint.direction === 'out' && endpoint.endpointNumber === (this.endpointOut & 0x0f))
    const hasIn = endpoints.some(endpoint => endpoint.direction === 'in' && endpoint.endpointNumber === (this.endpointIn & 0x0f))
    if (!hasOut || !hasIn) throw new Error('未找到 CH552 引导模式所需的 USB 端点')
    await this.device.claimInterface(this.interfaceNumber)
  }

  async sendRaw(command) {
    const result = await this.device.transferOut(this.endpointOut & 0x0f, command)
    if (result.status !== 'ok') throw new Error(`USB 写入失败：${result.status}`)
  }

  async recvRaw(timeoutMs = USB_TIMEOUT_MS) {
    let timer
    try {
      const result = await Promise.race([
        this.device.transferIn(this.endpointIn & 0x0f, 64),
        new Promise((_, reject) => { timer = setTimeout(() => reject(new Error('USB 读取超时')), timeoutMs) }),
      ])
      if (result.status !== 'ok' || !result.data) throw new Error(`USB 读取失败：${result.status}`)
      return new Uint8Array(result.data.buffer, result.data.byteOffset, result.data.byteLength).slice()
    } finally {
      clearTimeout(timer)
    }
  }

  async transfer(command, timeoutMs = 1000) {
    await this.sendRaw(command)
    const raw = await this.recvRaw(timeoutMs)
    if (raw[0] !== command[0]) {
      throw new Error(`WCH ISP 命令回显不符：0x${command[0].toString(16)} / 0x${raw[0]?.toString(16)}`)
    }
    return parseIspResponse(raw)
  }

  async resetDevice() {
    try { await this.device.reset() } catch {}
  }

  async close() {
    try { await this.device.releaseInterface(this.interfaceNumber) } catch {}
    try { await this.device.close() } catch {}
  }
}

export async function requestBootloaderTransport(usb = globalThis.navigator?.usb, options = {}) {
  if (!usb) throw new Error('当前浏览器没有 WebUSB，请使用桌面版 Chrome 或 Edge')
  const vendorIds = options.vendorIds || HID_FIRMWARE_LAYOUT.usb.bootloader.vendorIds
  const productId = options.productId ?? HID_FIRMWARE_LAYOUT.usb.bootloader.productId
  const device = await usb.requestDevice({
    filters: vendorIds.map(vendorId => ({ vendorId, productId })),
  })
  const transport = new WebUsbIspTransport(device, options)
  await transport.open()
  return transport
}

export async function authorizedBootloaderDevices(usb = globalThis.navigator?.usb, options = {}) {
  if (!usb) return []
  const vendorIds = options.vendorIds || HID_FIRMWARE_LAYOUT.usb.bootloader.vendorIds
  const productId = options.productId ?? HID_FIRMWARE_LAYOUT.usb.bootloader.productId
  const devices = await usb.getDevices()
  return devices.filter(device => vendorIds.includes(device.vendorId) && device.productId === productId)
}
