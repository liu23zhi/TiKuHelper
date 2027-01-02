import test from 'node:test'
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { crc16Ccitt, HID_FIRMWARE_LAYOUT } from './hidFirmwareImage.mjs'
import {
  CH552_HID_FILTER,
  CH552_OBJ,
  CH552_OP,
  detectCh552UpgradePlan,
  readCh552DeviceSn,
  updateCh552Device,
} from './hidKeyboardUpdater.mjs'

const testDir = dirname(fileURLToPath(import.meta.url))
const pubDir = resolve(testDir, '../../public/firmware/ch552-webhid')

const put16 = (b, at, v) => { b[at] = v & 0xff; b[at + 1] = (v >>> 8) & 0xff }
const u16 = (b, at) => b[at] | (b[at + 1] << 8)

class FakeCh552Device {
  constructor({
    sn = '1A2B3C4D',
    role = 'normal',
    boot0Version = 1,
    boot0Abi = 1,
    boot1Version = 1,
    appVersion = 1,
    boot0DigestHex = '1122334455667788',
    onlyADigestHex = 'AABBCCDDEEFF0011',
    supportIdentity = true,
  } = {}) {
    this.vendorId = CH552_HID_FILTER.vendorId
    this.productId = CH552_HID_FILTER.productId
    this.collections = [{ usagePage: CH552_HID_FILTER.usagePage, usage: CH552_HID_FILTER.usage }]
    this.opened = false
    this.sn = sn
    this.role = role
    this.boot0Version = boot0Version
    this.boot0Abi = boot0Abi
    this.boot1Version = boot1Version
    this.appVersion = appVersion
    this.boot0DigestHex = boot0DigestHex
    this.onlyADigestHex = onlyADigestHex
    this.supportIdentity = supportIdentity
    this.appValid = true
    this.confirmed = true
    this.windowTicks = role === 'recovery' ? 2500 : 0
    this.tx = 0
    this.listeners = new Set()
    this.ops = []
    this.activeObj = 0
    this.activeBuf = null
    this.writtenObjects = new Map()
  }

  async open() { this.opened = true }
  async close() { this.opened = false }
  addEventListener(type, fn) { if (type === 'inputreport') this.listeners.add(fn) }
  removeEventListener(type, fn) { if (type === 'inputreport') this.listeners.delete(fn) }

  emitReply(pkt) {
    put16(pkt, 30, crc16Ccitt(pkt.subarray(0, 30)))
    const view = new DataView(pkt.buffer, pkt.byteOffset, pkt.byteLength)
    queueMicrotask(() => {
      for (const fn of [...this.listeners]) fn({ reportId: 0, data: view })
    })
  }

  async sendReport(reportId, packet) {
    assert.equal(reportId, 0)
    const p = Uint8Array.from(packet)
    assert.equal(p.length, 32)
    assert.equal(u16(p, 30), crc16Ccitt(p.subarray(0, 30)))
    const op = p[3]
    const seq = u16(p, 4)
    const obj = p[6]
    const count = p[7]
    const pos = u16(p, 8)
    const tx = u16(p, 10)
    this.ops.push({ op, obj })

    const reply = new Uint8Array(32)
    reply.set([0x54, 0x4b, HID_FIRMWARE_LAYOUT.protocol, op | 0x80])
    put16(reply, 4, seq)
    reply[6] = 0
    put16(reply, 10, tx)

    if (op === CH552_OP.INFO) {
      const roleCode = this.role === 'recovery' ? 0 : this.role === 'trial' ? 1 : 2
      const flags = roleCode | (this.appValid ? 0x04 : 0) | 0x08
      reply[7] = flags
      put16(reply, 10, this.tx)
      const snBytes = Uint8Array.from(this.sn.match(/../g), h => Number.parseInt(h, 16))
      reply.set(snBytes, 12)
      reply[16] = 0x52
      reply[17] = 1
      reply[18] = this.boot0Version
      reply[19] = this.boot1Version
      reply[20] = this.boot0Abi
      reply[21] = this.appVersion
      reply[22] = this.confirmed ? 3 : 2
      if (this.role === 'recovery') put16(reply, 24, this.windowTicks)
    } else if (op === CH552_OP.READ && obj === CH552_OBJ.IDENTITY) {
      if (!this.supportIdentity) {
        reply[6] = 2 // ST_TARGET (older firmware without OBJ_IDENTITY)
      } else {
        const b0 = Uint8Array.from((this.boot0DigestHex || 'FFFFFFFFFFFFFFFF').match(/../g), h => Number.parseInt(h, 16))
        const oa = Uint8Array.from((this.onlyADigestHex || 'FFFFFFFFFFFFFFFF').match(/../g), h => Number.parseInt(h, 16))
        reply.set(b0, 12)
        reply.set(oa, 20)
      }
    } else if (op === CH552_OP.HOLD) {
      this.windowTicks = 0
    } else if (op === CH552_OP.ENTER_BOOT0) {
      this.role = 'recovery'
      this.windowTicks = 2500
    } else if (op === CH552_OP.BEGIN) {
      this.activeObj = obj
      this.activeBuf = new Uint8Array(pos)
      this.tx = tx
    } else if (op === CH552_OP.DATA) {
      this.activeBuf.set(p.subarray(12, 12 + count), pos)
      put16(reply, 8, pos + count)
    } else if (op === CH552_OP.COMMIT) {
      this.writtenObjects.set(obj, this.activeBuf.slice())
      if (obj === CH552_OBJ.ONLYA) {
        const trl = this.activeBuf.length - 32
        this.appVersion = this.activeBuf[trl + 7]
        this.onlyADigestHex = Array.from(this.activeBuf.subarray(trl + 16, trl + 24), b => b.toString(16).padStart(2, '0')).join('').toUpperCase()
        this.role = 'trial'
        this.confirmed = false
      }
    } else if (op === CH552_OP.APPLY_BOOT0) {
      const staged = this.writtenObjects.get(CH552_OBJ.BOOT0_STAGE)
      this.boot0Version = staged[0x40 + 7]
      this.boot0Abi = staged[0x40 + 8]
      this.boot0DigestHex = Array.from(staged.subarray(0x40 + 16, 0x40 + 24), b => b.toString(16).padStart(2, '0')).join('').toUpperCase()
      this.supportIdentity = true
      this.role = 'recovery'
      this.windowTicks = 2500
    } else if (op === CH552_OP.CONFIRM_TRIAL) {
      this.role = 'normal'
      this.confirmed = true
    } else if (op === CH552_OP.REBOOT) {
      // Soft reboot acknowledged.
    }
    this.emitReply(reply)
  }
}

test('detectCh552UpgradePlan identifies version, ABI, and same-version digest upgrades accurately', () => {
  const target = {
    boot0Version: 2,
    boot0Abi: 1,
    boot1Version: 1,
    appVersion: 3,
    boot0DigestHex: '1122334455667788',
    onlyADigestHex: 'AABBCCDDEEFF0011',
  }
  assert.deepEqual(
    detectCh552UpgradePlan({
      boot0Version: 2, boot0Abi: 1, boot1Version: 1, appVersion: 3, appValid: true, confirmed: true,
      boot0DigestHex: '1122334455667788', onlyADigestHex: 'AABBCCDDEEFF0011',
    }, target),
    { needBoot0: false, needOnlyA: false, reasonBoot0: '', reasonOnlyA: '' },
  )
  assert.deepEqual(
    detectCh552UpgradePlan({
      boot0Version: 1, boot0Abi: 1, boot1Version: 1, appVersion: 3, appValid: true, confirmed: true,
      boot0DigestHex: '1122334455667788', onlyADigestHex: 'AABBCCDDEEFF0011',
    }, target),
    { needBoot0: true, needOnlyA: true, reasonBoot0: 'version-older', reasonOnlyA: 'boot0-upgraded' },
  )
  assert.deepEqual(
    detectCh552UpgradePlan({
      boot0Version: 2, boot0Abi: 1, boot1Version: 1, appVersion: 2, appValid: true, confirmed: true,
      boot0DigestHex: '1122334455667788', onlyADigestHex: 'AABBCCDDEEFF0011',
    }, target),
    { needBoot0: false, needOnlyA: true, reasonBoot0: '', reasonOnlyA: 'version-older' },
  )
  // Same Boot0 version number, but binary digest changed (forgot to bump BOOT0_VERSION) -> STILL auto-upgrades Boot0 + OnlyA!
  assert.deepEqual(
    detectCh552UpgradePlan({
      boot0Version: 2, boot0Abi: 1, boot1Version: 1, appVersion: 3, appValid: true, confirmed: true,
      boot0DigestHex: '9988776655443322', onlyADigestHex: 'AABBCCDDEEFF0011',
    }, target),
    { needBoot0: true, needOnlyA: true, reasonBoot0: 'digest-changed', reasonOnlyA: 'boot0-upgraded' },
  )
  // Same OnlyA version number, but binary digest changed (forgot to bump APP_VERSION) -> STILL auto-upgrades OnlyA!
  assert.deepEqual(
    detectCh552UpgradePlan({
      boot0Version: 2, boot0Abi: 1, boot1Version: 1, appVersion: 3, appValid: true, confirmed: true,
      boot0DigestHex: '1122334455667788', onlyADigestHex: '0011223344556677',
    }, target),
    { needBoot0: false, needOnlyA: true, reasonBoot0: '', reasonOnlyA: 'digest-changed' },
  )
  // Legacy device without OBJ_IDENTITY (empty digest) at same version -> upgrades to digest-capable firmware!
  assert.deepEqual(
    detectCh552UpgradePlan({
      boot0Version: 2, boot0Abi: 1, boot1Version: 1, appVersion: 3, appValid: true, confirmed: true,
      boot0DigestHex: '', onlyADigestHex: '',
    }, target),
    { needBoot0: true, needOnlyA: true, reasonBoot0: 'digest-changed', reasonOnlyA: 'boot0-upgraded' },
  )
})

test('readCh552DeviceSn queries chip SN via WebHID and closes device cleanly', async () => {
  const dev = new FakeCh552Device({ sn: 'CAFEBABE', boot0Version: 1, appVersion: 1 })
  const res = await readCh552DeviceSn({
    async requestDevice(opts) {
      assert.deepEqual(opts.filters[0], CH552_HID_FILTER)
      return [dev]
    },
  })
  assert.equal(res.sn, 'CAFEBABE')
  assert.equal(dev.opened, false)
})

test('updateCh552Device auto-upgrades outdated Boot0 via Boot0Copier, flashes OnlyA with trial confirm, writes Config v2 + name, and soft-reboots with zero second prompt', async () => {
  const [manifestText, boot0Buf, onlyABuf, copierBuf] = await Promise.all([
    readFile(resolve(pubDir, 'manifest.json'), 'utf8'),
    readFile(resolve(pubDir, 'Boot0.bin')),
    readFile(resolve(pubDir, 'OnlyA.bin')),
    readFile(resolve(pubDir, 'Boot0Copier.bin')),
  ])
  const manifest = JSON.parse(manifestText)
  // Device currently runs older Boot0 v0 so auto-upgrade triggers full staging flow.
  const dev = new FakeCh552Device({ sn: 'A1B2C3D4', role: 'normal', boot0Version: 0, boot0Abi: 1, appVersion: 0 })
  let pickerCalls = 0
  const hid = {
    async requestDevice() { pickerCalls += 1; return [dev] },
    async getDevices() { return [dev] },
  }
  const downloaded = []
  const result = await updateCh552Device({
    manifest,
    config: { action: 'script', format: 'bootstrapHttp', command: 'powershell -NoProfile -ExecutionPolicy Bypass -Command "echo ok"', maxUses: 7 },
    productName: 'MyTool',
    hid,
    sleep: async () => {},
    authorizeDevice: async (info) => {
      assert.equal(info.id, 'A1B2C3D4')
      return { allowed: true, sn: info.id }
    },
    downloadPart: async (name, sn) => {
      downloaded.push([name, sn])
      if (name === 'Boot0.bin') return new Uint8Array(boot0Buf)
      if (name === 'Boot0Copier.bin') return new Uint8Array(copierBuf)
      if (name === 'OnlyA.bin') return new Uint8Array(onlyABuf)
      throw new Error(`unexpected part ${name}`)
    },
  })

  assert.equal(pickerCalls, 1, 'never prompts WebHID picker a second time across Boot0/OnlyA reboots')
  assert.equal(result.sn, 'A1B2C3D4')
  assert.equal(result.upgradedBoot0, true)
  assert.equal(result.upgradedOnlyA, true)
  assert.equal(result.maxUses, 7)
  assert.deepEqual(downloaded.map(d => d[0]).sort(), ['Boot0.bin', 'Boot0Copier.bin', 'OnlyA.bin'])
  assert.ok(dev.writtenObjects.has(CH552_OBJ.BOOT0_STAGE))
  assert.ok(dev.writtenObjects.has(CH552_OBJ.BOOT0_COPIER))
  assert.ok(dev.writtenObjects.has(CH552_OBJ.ONLYA))
  assert.ok(dev.writtenObjects.has(CH552_OBJ.CONFIG))
  assert.ok(dev.writtenObjects.has(CH552_OBJ.NAME))
  assert.equal(dev.ops.some(x => x.op === CH552_OP.APPLY_BOOT0), true)
  assert.equal(dev.ops.some(x => x.op === CH552_OP.CONFIRM_TRIAL), true)
  assert.equal(dev.ops.at(-1).op, CH552_OP.REBOOT)
  // Verify Config v2 maxUses = 7 was written.
  const cfg = dev.writtenObjects.get(CH552_OBJ.CONFIG)
  assert.equal(cfg[10] | (cfg[11] << 8), 7)
})

test('updateCh552Device auto-upgrades Boot0+OnlyA when content digest differs even if version numbers are identical', async () => {
  const [manifestText, boot0Buf, onlyABuf, copierBuf] = await Promise.all([
    readFile(resolve(pubDir, 'manifest.json'), 'utf8'),
    readFile(resolve(pubDir, 'Boot0.bin')),
    readFile(resolve(pubDir, 'OnlyA.bin')),
    readFile(resolve(pubDir, 'Boot0Copier.bin')),
  ])
  const manifest = JSON.parse(manifestText)
  // Device already claims identical boot0Version & appVersion, but its Boot0 digest differs!
  const dev = new FakeCh552Device({
    sn: 'B1C2D3E4',
    role: 'normal',
    boot0Version: manifest.boot0Version,
    boot0Abi: manifest.boot0Abi,
    boot1Version: manifest.boot1Version,
    appVersion: manifest.appVersion,
    boot0DigestHex: '0000111122223333',
    onlyADigestHex: manifest.onlyADigestHex,
  })
  const hid = {
    async requestDevice() { return [dev] },
    async getDevices() { return [dev] },
  }
  const result = await updateCh552Device({
    manifest,
    config: { action: 'url', format: 'url', command: '', maxUses: 0 },
    hid,
    sleep: async () => {},
    authorizeDevice: async () => ({ allowed: true }),
    downloadPart: async (name) => {
      if (name === 'Boot0.bin') return new Uint8Array(boot0Buf)
      if (name === 'Boot0Copier.bin') return new Uint8Array(copierBuf)
      if (name === 'OnlyA.bin') return new Uint8Array(onlyABuf)
      throw new Error(`unexpected part ${name}`)
    },
  })
  assert.equal(result.upgradedBoot0, true)
  assert.equal(result.upgradedOnlyA, true)
  assert.equal(dev.boot0DigestHex, manifest.boot0DigestHex)
  assert.equal(dev.onlyADigestHex, manifest.onlyADigestHex)
})
