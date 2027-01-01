import test from 'node:test'
import assert from 'node:assert/strict'
import {
  KeyboardUpdaterSession,
  requestKeyboardUpdater,
  writeKeyboardRecord,
} from './hidKeyboardUpdater.mjs'
import { HID_FIRMWARE_LAYOUT } from './hidFirmwareImage.mjs'

const HID = HID_FIRMWARE_LAYOUT.usb.hid
const OPS = { info: 1, begin: 2, data: 3, commit: 4, cancel: 5 }
const STATUS = { ok: 0, frame: 1, busy: 2, order: 3, content: 4, flash: 5, power: 6, chip: 7 }

function dataView(bytes) {
  return new DataView(Uint8Array.from(bytes).buffer)
}

class FakeUpdater {
  constructor() {
    this.opened = false
    this.collections = [{ usagePage: 0x01, usage: 0x06, collectionType: 1 }]
    this.record = new Uint8Array(5120)
    this.frames = []
    this.response = Uint8Array.from([STATUS.ok, 0, 0, 0, 0, 0, 0, HID.protocolVersion])
    this.active = false
    this.targetLength = 0
    this.received = 0
    this.token = 0
    this.forceStatus = null
    this.protocol = HID.protocolVersion
  }

  async open() {
    this.opened = true
  }

  async sendFeatureReport(reportId, bytes) {
    assert.equal(reportId, HID.featureReportId)
    const frame = Uint8Array.from(bytes)
    assert.equal(frame.length, HID.featureReportSize)
    this.frames.push(frame)
    this.handle(frame)
  }

  async receiveFeatureReport(reportId) {
    assert.equal(reportId, HID.featureReportId)
    return dataView(this.response)
  }

  handle(frame) {
    const op = frame[0]
    const seq = frame[1]
    const token = frame[2] | (frame[3] << 8)
    let status = STATUS.ok
    if (this.forceStatus !== null) {
      status = this.forceStatus
      this.forceStatus = null
    } else if (op === OPS.info) {
      status = STATUS.ok
    } else if (op === OPS.begin) {
      const length = frame[4] | (frame[5] << 8)
      if (this.active) status = STATUS.busy
      else if (!(frame[6] & 1)) status = STATUS.power
      else if (!token || length < 16 || (length & 3) || length > 5120) status = STATUS.content
      else {
        this.active = true
        this.token = token
        this.targetLength = length
        this.received = 0
      }
    } else if (op === OPS.data) {
      if (!this.active || token !== this.token || this.received >= this.targetLength) status = STATUS.order
      else {
        this.record.set(frame.subarray(4, 8), this.received)
        this.received += 4
      }
    } else if (op === OPS.commit) {
      if (!this.active || token !== this.token || this.received !== this.targetLength) status = STATUS.order
      else {
        this.active = false
        this.received = 0
      }
    } else if (op === OPS.cancel) {
      if (this.active && token === this.token) {
        this.active = false
        this.received = 0
      } else status = STATUS.order
    } else {
      status = STATUS.frame
    }
    this.response = Uint8Array.from([
      status, seq, token & 0xff, (token >> 8) & 0xff,
      this.received & 0xff, (this.received >> 8) & 0xff,
      op, this.protocol,
    ])
  }
}

test('WebHID updater selection uses the CH552 VID/PID filter and the single returned device', async () => {
  const device = new FakeUpdater()
  const hid = {
    async requestDevice(options) {
      assert.deepEqual(options.filters, [{
        vendorId: HID.vendorId,
        productId: HID.productId,
      }])
      return [device]
    },
  }
  assert.equal(await requestKeyboardUpdater(hid), device)
  assert.equal(device.opened, true)
})

test('keyboard setup refuses multiple selections and both v2 diagnostic roles before opening', async () => {
  const diagnostic = new FakeUpdater()
  diagnostic.collections = [{ usagePage: 0xff52, usage: 2 }]
  const other = new FakeUpdater()
  await assert.rejects(requestKeyboardUpdater({ requestDevice: async () => [diagnostic] }), /维护台/)
  await assert.rejects(requestKeyboardUpdater({ requestDevice: async () => [other, diagnostic] }), /只选择一台/)
  assert.equal(diagnostic.opened, false)
  assert.equal(other.opened, false)
})

test('WebHID updater selection does not require a top-level vendor collection', async () => {
  const device = { opened: false, collections: [], async open() { this.opened = true } }
  const hid = { async requestDevice() { return [device] } }
  assert.equal(await requestKeyboardUpdater(hid), device)
  assert.equal(device.opened, true)
})

test('WebHID updater selection explains missing compatible firmware and user cancellation', async () => {
  const missing = {
    async requestDevice() { throw new Error('No compatible devices found.') },
  }
  await assert.rejects(requestKeyboardUpdater(missing), /首次烧录/)
  const cancelled = {
    async requestDevice() { throw new Error('No device selected.') },
  }
  await assert.rejects(requestKeyboardUpdater(cancelled), /没有选择辅助设备/)
})

test('writeKeyboardRecord sends padded 4-byte data frames and commits the session', async () => {
  const device = new FakeUpdater()
  const record = Uint8Array.from({ length: 18 }, (_, index) => index)
  const progress = []
  const result = await writeKeyboardRecord(device, record, {
    token: 0x1234,
    sequence: 7,
    onProgress: event => progress.push(event.phase),
  })

  assert.deepEqual(result, { bytes: 20 })
  assert.deepEqual(device.record.subarray(0, 20), Uint8Array.from([
    0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 0xff, 0xff,
  ]))
  const ops = device.frames.map(frame => frame[0])
  assert.deepEqual(ops, [OPS.info, OPS.begin, OPS.data, OPS.data, OPS.data, OPS.data, OPS.data, OPS.commit])
  assert.equal(device.frames[1][6], 1)
  assert.deepEqual(progress, ['begin', 'write', 'write', 'write', 'write', 'write', 'verify', 'complete'])
  assert.equal(device.active, false)
})

test('writeKeyboardRecord handles the maximum 5,120-byte padded configuration record', async () => {
  const device = new FakeUpdater()
  const length = HID_FIRMWARE_LAYOUT.config.headerSize + HID_FIRMWARE_LAYOUT.config.maxCommandBytes
  const record = new Uint8Array(length).fill(0x41)
  const result = await writeKeyboardRecord(device, record, {
    token: 0x4242,
    sequence: 1,
  })
  assert.deepEqual(result, { bytes: 5120 })
  assert.deepEqual(device.record.subarray(0, length), record)
  assert.equal(device.frames.filter(frame => frame[0] === OPS.data).length, 1280)
  assert.equal(device.frames.at(-1)[0], OPS.commit)
})

test('writeKeyboardRecord maps device write-refused and protocol errors', async () => {
  const device = new FakeUpdater()
  device.forceStatus = STATUS.power
  await assert.rejects(
    writeKeyboardRecord(device, new Uint8Array(16), { token: 9, sequence: 1 }),
    /设备未接受配置写入/,
  )
  const old = new FakeUpdater()
  old.protocol = 0
  await assert.rejects(
    writeKeyboardRecord(old, new Uint8Array(16), { token: 9, sequence: 1 }),
    /协议/,
  )
})

test('a stale HID feature response times out instead of matching a new request', async () => {
  const device = new FakeUpdater()
  device.receiveFeatureReport = async () => dataView([STATUS.ok, 255, 0, 0, 0, 0, OPS.info, HID.protocolVersion])
  const session = new KeyboardUpdaterSession(device, {
    now: () => 0,
    timeoutMs: 0,
    pollMs: 0,
    wait: async () => {},
  })
  await assert.rejects(session.info(), /应答超时/)
})
