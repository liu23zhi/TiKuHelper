import test from 'node:test'
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import {
  HID_FIRMWARE_LAYOUT,
  crc16Ccitt,
  encodeConfigV2,
  encodeUsbProductName,
  fletcher16,
  verifyFirmwareManifest,
} from './hidFirmwareImage.mjs'

const testDir = dirname(fileURLToPath(import.meta.url))
const manifestPath = resolve(testDir, '../../public/firmware/ch552-webhid/manifest.json')

async function loadManifest() {
  return JSON.parse(await readFile(manifestPath, 'utf8'))
}

test('verifyFirmwareManifest validates CH552 v3 manifest and rejects layout or protocol mismatches', async () => {
  const manifest = await loadManifest()
  assert.equal(verifyFirmwareManifest(manifest), true)
  assert.throws(() => verifyFirmwareManifest({ ...manifest, protocol: 0x21 }), /协议不一致/)
  assert.throws(() => verifyFirmwareManifest({ ...manifest, schemaVersion: 2 }), /协议不一致/)
  assert.throws(() => verifyFirmwareManifest({
    ...manifest,
    partitions: { ...manifest.partitions, onlyA: { ...manifest.partitions.onlyA, sha256: 'bad' } },
  }), /SHA-256/)
})

test('encodeConfigV2 encodes Config v2 header with maxUses, CRC-16, and 0xA55A commit marker', async () => {
  const manifest = await loadManifest()
  const cmd = 'powershell -NoProfile -ExecutionPolicy Bypass -Command "echo ok"'
  const encoded = encodeConfigV2(manifest, {
    action: 'script',
    format: 'bootstrapHttp',
    command: cmd,
    maxUses: 5,
  })
  const b = encoded.bytes
  assert.equal(b.length, 16 + cmd.length)
  assert.equal(Buffer.from(b.subarray(0, 4)).toString('ascii'), 'TKHW')
  assert.equal(b[4], 2)
  assert.equal(b[5], HID_FIRMWARE_LAYOUT.actions.script)
  assert.equal(b[6], HID_FIRMWARE_LAYOUT.formats.bootstrapHttp)
  assert.equal(b[8] | (b[9] << 8), cmd.length)
  assert.equal(b[10] | (b[11] << 8), 5)
  assert.equal(b[14] | (b[15] << 8), 0xa55a)
  const crcInput = new Uint8Array(12 + cmd.length)
  crcInput.set(b.subarray(0, 12), 0)
  crcInput.set(b.subarray(16), 12)
  assert.equal(b[12] | (b[13] << 8), crc16Ccitt(crcInput))
  assert.equal(encoded.crc, crc16Ccitt(crcInput))
  assert.equal(Buffer.from(b.subarray(16)).toString('ascii'), cmd)

  // Default URL mode encodes 0 command bytes and unlimited (0) uses.
  const urlEnc = encodeConfigV2(manifest, { action: 'url', format: 'url', command: '', maxUses: 0 })
  assert.equal(urlEnc.bytes.length, 16)
  assert.equal(urlEnc.bytes[5], 0)
  assert.equal(urlEnc.bytes[6], 0)
  assert.equal(urlEnc.maxUses, 0)

  // Non-ASCII, oversized, or out-of-range maxUses rejected.
  assert.throws(() => encodeConfigV2(manifest, { action: 'script', format: 'bootstrapHttp', command: 'echo 中文', maxUses: 0 }), /ASCII/)
  assert.throws(() => encodeConfigV2(manifest, { action: 'script', format: 'bootstrapHttp', command: 'a'.repeat(2033), maxUses: 0 }), /上限/)
  assert.throws(() => encodeConfigV2(manifest, { action: 'script', format: 'bootstrapHttp', command: 'echo ok', maxUses: 65536 }), /本地使用次数/)
  assert.throws(() => encodeConfigV2(manifest, { action: 'script', format: 'bootstrapHttp', command: 'echo ok', maxUses: -1 }), /本地使用次数/)
})

test('encodeUsbProductName encodes UTF-16LE and rejects control characters or >32 chars', () => {
  const ok = encodeUsbProductName('测试设备-01')
  assert.equal(ok.bytes.length, '测试设备-01'.length * 2)
  assert.equal(new TextDecoder('utf-16le').decode(ok.bytes), '测试设备-01')
  assert.throws(() => encodeUsbProductName('a'.repeat(33)), /最多 32/)
  assert.throws(() => encodeUsbProductName('bad\x00name'), /非法/)
  assert.ok(fletcher16(ok.bytes) >= 0)
})
