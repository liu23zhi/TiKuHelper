import { HID_FIRMWARE_LAYOUT } from './hidFirmwareImage.mjs'

const HID = HID_FIRMWARE_LAYOUT.usb.hid
const FEATURE_REPORT_ID = HID.featureReportId
const FEATURE_REPORT_SIZE = HID.featureReportSize
const PROTOCOL_VERSION = HID.protocolVersion
const CONFIG = HID_FIRMWARE_LAYOUT.config

const OPS = Object.freeze({ info: 1, begin: 2, data: 3, commit: 4, cancel: 5 })
const STATUS = Object.freeze({
  ok: 0,
  frame: 1,
  busy: 2,
  order: 3,
  content: 4,
  flash: 5,
  power: 6,
  chip: 7,
})

const STATUS_MESSAGES = Object.freeze({
  [STATUS.frame]: 'HID 更新帧无效',
  [STATUS.busy]: '另一项配置写入仍在进行，请稍候重试',
  [STATUS.order]: '配置写入顺序错误或会话已超时',
  [STATUS.content]: '配置内容校验未通过',
  [STATUS.flash]: '配置写入或读回校验失败',
  [STATUS.power]: '尚未确认芯片供电为 5V',
  [STATUS.chip]: '芯片型号不是 CH552，已停止写入',
})

function bytesOf(value) {
  if (value instanceof DataView) return new Uint8Array(value.buffer, value.byteOffset, value.byteLength)
  if (value instanceof ArrayBuffer) return new Uint8Array(value)
  if (ArrayBuffer.isView(value)) return new Uint8Array(value.buffer, value.byteOffset, value.byteLength)
  return Uint8Array.from(value || [])
}

function normalizeFeatureReport(report) {
  let bytes = bytesOf(report)
  if (bytes.length === FEATURE_REPORT_SIZE + 1 && bytes[0] === 0) {
    bytes = bytes.subarray(1)
  }
  if (bytes.length !== FEATURE_REPORT_SIZE) {
    throw new Error('HID 应答长度异常')
  }
  return bytes
}

function parseResponse(bytes) {
  return {
    status: bytes[0],
    seq: bytes[1],
    token: bytes[2] | (bytes[3] << 8),
    received: bytes[4] | (bytes[5] << 8),
    op: bytes[6],
    protocol: bytes[7],
  }
}

function statusError(status) {
  const error = new Error(STATUS_MESSAGES[status] || `配置更新失败（状态 ${status}）`)
  error.status = status
  return error
}

function random16(cryptoImpl = globalThis.crypto) {
  if (cryptoImpl && typeof cryptoImpl.getRandomValues === 'function') {
    const value = new Uint16Array(1)
    cryptoImpl.getRandomValues(value)
    if (value[0]) return value[0]
  }
  return (Math.floor(Math.random() * 0xffff) + 1) & 0xffff
}

function delay(milliseconds, environment = globalThis) {
  return new Promise(resolve => environment.setTimeout(resolve, milliseconds))
}

async function ensureOpen(device) {
  if (!device) throw new Error('没有选择辅助设备')
  if (!device.opened) await device.open()
}

export async function requestKeyboardUpdater(hid = globalThis.navigator?.hid) {
  if (!hid || typeof hid.requestDevice !== 'function') {
    throw new Error('当前浏览器没有 WebHID，请使用桌面版 Chrome 或 Edge')
  }
  let selected
  try {
    selected = await hid.requestDevice({
      filters: [{
        vendorId: HID.vendorId,
        productId: HID.productId,
        usagePage: HID.usagePage,
        usage: HID.usage,
      }],
    })
  } catch (error) {
    const detail = String(error?.message || '')
    if (/no device selected/i.test(detail)) throw new Error('没有选择辅助设备', { cause: error })
    if (/no compatible devices/i.test(detail)) {
      throw new Error('浏览器没有找到带 WebHID 更新接口的 CH552，请先用最新 BIN 固件完成首次烧录', { cause: error })
    }
    throw error
  }
  const device = Array.isArray(selected) ? selected[0] : selected
  if (!device) throw new Error('没有选择辅助设备')
  const hasUpdaterCollection = Array.isArray(device.collections) && device.collections.some(collection =>
    collection.usagePage === HID.usagePage && collection.usage === HID.usage)
  if (!hasUpdaterCollection) {
    throw new Error('所选设备未提供 WebHID 配置更新接口，请先用最新 BIN 固件完成首次烧录')
  }
  await ensureOpen(device)
  return device
}

export class KeyboardUpdaterSession {
  constructor(device, options = {}) {
    this.device = device
    this.token = options.token ?? random16()
    this.sequence = (options.sequence ?? random16()) & 0xff
    this.timeoutMs = options.timeoutMs ?? 2500
    this.commitTimeoutMs = options.commitTimeoutMs ?? 8000
    this.pollMs = options.pollMs ?? 4
    this.now = options.now ?? (() => Date.now())
    this.wait = options.wait ?? (ms => delay(ms))
    this.environment = options.environment ?? globalThis
  }

  nextSequence() {
    this.sequence = (this.sequence + 1) & 0xff
    return this.sequence
  }

  async exchange(op, payload, options = {}) {
    const token = options.token ?? this.token
    const seq = this.nextSequence()
    const frame = new Uint8Array(FEATURE_REPORT_SIZE)
    frame[0] = op
    frame[1] = seq
    frame[2] = token & 0xff
    frame[3] = (token >> 8) & 0xff
    frame.set(payload, 4)
    await this.device.sendFeatureReport(FEATURE_REPORT_ID, frame)

    const deadline = this.now() + (options.timeoutMs ?? this.timeoutMs)
    for (;;) {
      const responseBytes = normalizeFeatureReport(
        await this.device.receiveFeatureReport(FEATURE_REPORT_ID),
      )
      const response = parseResponse(responseBytes)
      if (response.seq !== seq || response.token !== token || response.op !== op) {
        if (this.now() >= deadline) {
          throw new Error('HID 应答超时，请重新插拔辅助设备后再试')
        }
        await this.wait(this.pollMs)
        continue
      }
      if (response.protocol !== PROTOCOL_VERSION) {
        throw new Error('设备固件不支持当前配置更新协议，请先烧录最新 BIN 固件')
      }
      if (response.status !== STATUS.ok) {
        throw statusError(response.status)
      }
      if (options.expectedReceived !== undefined && response.received !== options.expectedReceived) {
        throw new Error('设备接收长度与发送进度不一致，请重试')
      }
      return response
    }
  }

  async info() {
    return this.exchange(OPS.info, new Uint8Array(4), { token: 0, timeoutMs: this.timeoutMs })
  }

  async begin(paddedLength, supplyConfirmed) {
    if (!supplyConfirmed) throw new Error('请先确认板卡 CH552 的 VCC 实际为 5V')
    const payload = new Uint8Array(4)
    payload[0] = paddedLength & 0xff
    payload[1] = (paddedLength >> 8) & 0xff
    payload[2] = 1
    return this.exchange(OPS.begin, payload, { expectedReceived: 0, timeoutMs: this.timeoutMs })
  }

  async data(chunk, expectedReceived) {
    const payload = new Uint8Array(4)
    for (let index = 0; index < 4; index += 1) payload[index] = chunk[index] ?? 0xff
    return this.exchange(OPS.data, payload, { expectedReceived, timeoutMs: this.timeoutMs })
  }

  async commit() {
    return this.exchange(OPS.commit, new Uint8Array(4), { timeoutMs: this.commitTimeoutMs })
  }

  async cancel() {
    return this.exchange(OPS.cancel, new Uint8Array(4), { timeoutMs: this.timeoutMs })
  }
}

export async function writeKeyboardRecord(device, record, options = {}) {
  if (!(record instanceof Uint8Array)) throw new Error('配置记录格式无效')
  const maxRecordLength = CONFIG.headerSize + CONFIG.maxCommandBytes
  if (record.length < CONFIG.headerSize || record.length > maxRecordLength) {
    throw new Error('配置记录长度超出设备容量')
  }
  if (options.supplyConfirmed !== true) {
    throw new Error('请先确认板卡 CH552 的 VCC 实际为 5V')
  }
  const paddedLength = (record.length + 3) & ~3
  const padded = new Uint8Array(paddedLength).fill(0xff)
  padded.set(record)

  const session = new KeyboardUpdaterSession(device, options)
  let begun = false
  const notify = event => {
    if (typeof options.onProgress === 'function') options.onProgress(event)
  }
  try {
    await session.info()
    await session.begin(paddedLength, true)
    begun = true
    notify({ phase: 'begin', done: 0, total: paddedLength })
    for (let offset = 0; offset < paddedLength; offset += 4) {
      await session.data(padded.subarray(offset, offset + 4), offset + 4)
      notify({ phase: 'write', done: offset + 4, total: paddedLength })
    }
    notify({ phase: 'verify', done: paddedLength, total: paddedLength })
    await session.commit()
    notify({ phase: 'complete', done: paddedLength, total: paddedLength })
    return { bytes: paddedLength }
  } catch (error) {
    if (begun) await session.cancel().catch(() => {})
    throw error
  }
}
