import test from 'node:test'
import assert from 'node:assert/strict'
import {
  buildEraseCommand,
  buildIdentifyCommand,
  buildIspEndCommand,
  buildIspKeyCommand,
  buildProgramCommand,
  buildReadConfigCommand,
  buildVerifyCommand,
  checksum8,
  makeXorKey,
  parseIspResponse,
  programCh552,
  WebUsbIspTransport,
} from './ch552Isp.mjs'

function response(command, payload = [], status = 0) {
  return Uint8Array.from([command, status, payload.length & 0xff, (payload.length >> 8) & 0xff, ...payload])
}

function configPayload(uid = [0x1f, 0x7b, 0x00, 0x00]) {
  const payload = new Uint8Array(22)
  payload[2] = 0xa5
  payload.set([0x02, 0x50, 0x00, 0x00], 14)
  payload.set(uid, 18)
  return payload
}

class FakeTransport {
  constructor(options = {}) {
    this.calls = []
    this.chipId = options.chipId ?? 0x52
    this.verifyOk = options.verifyOk ?? true
    this.uid = options.uid ?? [0x1f, 0x7b, 0x00, 0x00]
    this.status = 0x14
  }
  async transfer(command) {
    this.calls.push(Uint8Array.from(command))
    switch (command[0]) {
      case 0xa1: return parseIspResponse(response(0xa1, [this.chipId, 0x11, 0, 0, 0], this.status))
      case 0xa7: return parseIspResponse(response(0xa7, configPayload(this.uid), this.status))
      case 0xa3: {
        const key = makeXorKey(this.uid, this.chipId)
        return parseIspResponse(response(0xa3, [checksum8(key)], this.status))
      }
      case 0xa4: return parseIspResponse(response(0xa4, [0, 0], this.status))
      case 0xa5: return parseIspResponse(response(0xa5, command[1] === 5 ? [0xfe, 0] : [0, 0], this.status))
      case 0xa6: return parseIspResponse(response(0xa6, [this.verifyOk ? 0 : 1, 0], this.status))
      case 0xa2: return parseIspResponse(response(0xa2, [0, 0], this.status))
      default: throw new Error(`unexpected command ${command[0]}`)
    }
  }
}

test('WCH command builders use the little-endian CH55x wire format', () => {
  assert.equal(buildIdentifyCommand().length, 21)
  assert.equal(new TextDecoder().decode(buildIdentifyCommand().subarray(5)), 'MCU ISP & WCH.CN')
  assert.deepEqual([...buildReadConfigCommand(0x1f)], [0xa7, 2, 0, 0x1f, 0])
  assert.deepEqual([...buildIspKeyCommand()].slice(0, 3), [0xa3, 0x1e, 0])
  assert.equal(buildIspKeyCommand().length, 33)
  assert.deepEqual([...buildEraseCommand(0x12345678)], [0xa4, 4, 0, 0x78, 0x56, 0x34, 0x12])
  assert.deepEqual([...buildProgramCommand(0x12345678, [0xaa, 0xbb], 0x7f)], [0xa5, 7, 0, 0x78, 0x56, 0x34, 0x12, 0x7f, 0xaa, 0xbb])
  assert.deepEqual([...buildVerifyCommand(0x12345678, [0xaa], 0x10)], [0xa6, 6, 0, 0x78, 0x56, 0x34, 0x12, 0x10, 0xaa])
  assert.deepEqual([...buildIspEndCommand(1)], [0xa2, 1, 0, 1])
})

test('response parser rejects short, mismatched and error status responses', () => {
  assert.throws(() => parseIspResponse(new Uint8Array([0xa1, 0, 0])), /短/)
  assert.throws(() => parseIspResponse(response(0xa1, [0x52], 0x40)), /status|失败/)
  assert.equal(parseIspResponse(response(0xa5, [0])).ok, true)
  assert.equal(parseIspResponse(response(0xa5, [0])).payload[0], 0)
  assert.equal(parseIspResponse(response(0xa5, [0, 0], 0x14)).ok, true, 'CH552 bootloader 2.50 uses 0x14 for success')
})

test('XOR key derivation follows the chip UID and chip id', () => {
  const uid = [0x1f, 0x7b, 0x00, 0x00]
  const key = makeXorKey(uid, 0x52)
  assert.equal(key.length, 8)
  assert.equal(checksum8(uid), 0x9a)
  assert.deepEqual([...key], [0x9a, 0x9a, 0x9a, 0x9a, 0x9a, 0x9a, 0x9a, 0xec])
})

test('programming flow identifies CH552, erases, writes every chunk, verifies and resets', async () => {
  const transport = new FakeTransport()
  const phases = []
  const image = new Uint8Array(100).fill(0x11)
  const result = await programCh552(transport, image, {
    sleep: async () => {},
    onProgress: (event) => phases.push(event.phase),
  })
  assert.equal(result.chipId, 0x52)
  assert.equal(result.deviceType, 0x11)
  assert.deepEqual([...result.uid], [0x1f, 0x7b, 0x00, 0x00])
  assert.deepEqual([...result.bootloaderVersion], [0x02, 0x50, 0x00, 0x00])
  const phaseOrder = phases.filter((phase, index) => phase !== phases[index - 1])
  assert.deepEqual(phaseOrder, ['identify', 'read-config', 'erase', 'write', 'verify', 'reset'])
  assert.ok(phases.filter(phase => phase === 'write').length > 1)
  const commands = transport.calls.map(bytes => bytes[0])
  assert.equal(commands[0], 0xa1)
  const erase = transport.calls.find(bytes => bytes[0] === 0xa4)
  assert.equal(erase[3], 8, 'small images still use the CH55x minimum of 8 sectors')
  assert.ok(commands.includes(0xa5))
  assert.ok(commands.includes(0xa6))
  assert.equal(commands.at(-1), 0xa2)
  const programs = transport.calls.filter(bytes => bytes[0] === 0xa5)
  assert.equal(programs.at(-1).length, 8, 'the bootloader needs a final empty program command')
  assert.equal(programs.at(-1)[3] | (programs.at(-1)[4] << 8), 1024)
  const pad = programs[0][7]
  assert.equal(programs[0][8], 0x11 ^ 0x9a)
})

test('a full 14 KiB CH552 image erases exactly fourteen sectors', async () => {
  const transport = new FakeTransport()
  await programCh552(transport, new Uint8Array(14336), { verify: false, reset: false, sleep: async () => {} })
  const erase = transport.calls.find(bytes => bytes[0] === 0xa4)
  assert.equal(erase[3], 14)
  assert.equal(transport.calls.some(bytes => bytes[0] === 0xa6), false)
})

test('WebUSB transport validates endpoints and returns parsed ISP responses', async () => {
  let sent = null
  const device = {
    opened: false,
    configuration: null,
    async open() { this.opened = true },
    async selectConfiguration(value) {
      this.configuration = {
        configurationValue: value,
        interfaces: [{
          interfaceNumber: 0,
          alternates: [{ endpoints: [
            { direction: 'out', endpointNumber: 2 },
            { direction: 'in', endpointNumber: 2 },
          ] }],
        }],
      }
    },
    async claimInterface(interfaceNumber) { this.claimed = interfaceNumber },
    async transferOut(endpoint, bytes) {
      assert.equal(endpoint, 2)
      sent = bytes
      return { status: 'ok' }
    },
    async transferIn(endpoint) {
      assert.equal(endpoint, 2)
      const data = response(0xa1, [0x52, 0x11], 0x14)
      return { status: 'ok', data: new DataView(data.buffer) }
    },
    async releaseInterface() { this.released = true },
    async close() { this.opened = false },
  }
  const transport = new WebUsbIspTransport(device)
  await transport.open()
  assert.equal(device.claimed, 0)
  const result = await transport.transfer(buildIdentifyCommand(), 500)
  assert.equal(sent[0], 0xa1)
  assert.equal(result.payload[0], 0x52)
  assert.equal(result.payload[1], 0x11)
  await transport.close()
  assert.equal(device.released, true)
})

test('wrong chips and verification mismatches stop the flow', async () => {
  const wrong = new FakeTransport({ chipId: 0x54 })
  await assert.rejects(programCh552(wrong, new Uint8Array(100), { sleep: async () => {} }), /CH552|芯片/)
  assert.equal(wrong.calls.some(command => command[0] === 0xa4), false)

  const mismatch = new FakeTransport({ verifyOk: false })
  await assert.rejects(programCh552(mismatch, new Uint8Array(100), { sleep: async () => {} }), /校验/)
  assert.equal(mismatch.calls.at(-1)[0], 0xa6)
})
