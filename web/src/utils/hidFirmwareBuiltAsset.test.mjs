import test from 'node:test'
import assert from 'node:assert/strict'
import { access, readFile } from 'node:fs/promises'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import {
  HID_FIRMWARE_LAYOUT,
  encodeConfigV2,
  sha256Hex,
  verifyFirmwareManifest,
  verifySegmentHeader,
} from './hidFirmwareImage.mjs'

const testDir = dirname(fileURLToPath(import.meta.url))
const repoRoot = resolve(testDir, '../../..')

test('legacy firmware/HidKeyboard directory and web/public/firmware/hid-keyboard are removed', async () => {
  await assert.rejects(() => access(resolve(repoRoot, 'firmware/HidKeyboard')))
  await assert.rejects(() => access(resolve(repoRoot, 'web/public/firmware/hid-keyboard')))
})

test('published unified CH552 v3 assets match Layout.h constants and verify segment headers', async () => {
  const dir = resolve(repoRoot, 'web/public/firmware/ch552-webhid')
  const [manifestText, boot0Buf, onlyABuf, copierBuf, fullBuf, layoutHeader] = await Promise.all([
    readFile(resolve(dir, 'manifest.json'), 'utf8'),
    readFile(resolve(dir, 'Boot0.bin')),
    readFile(resolve(dir, 'OnlyA.bin')),
    readFile(resolve(dir, 'Boot0Copier.bin')),
    readFile(resolve(dir, 'Ch552WebHid.bin')),
    readFile(resolve(repoRoot, 'firmware/Ch552WebHid/v2/Layout.h'), 'utf8'),
  ])
  const manifest = JSON.parse(manifestText)
  verifyFirmwareManifest(manifest)

  const define = name => {
    const match = layoutHeader.match(new RegExp(`#define\\s+${name}\\s+(0x[0-9A-Fa-f]+|\\d+)u?\\b`))
    assert.ok(match, `missing ${name} in Layout.h`)
    return Number.parseInt(match[1], match[1].startsWith('0x') ? 16 : 10)
  }
  assert.equal(define('CFG_ACTION_URL'), HID_FIRMWARE_LAYOUT.actions.url)
  assert.equal(define('CFG_ACTION_SCRIPT'), HID_FIRMWARE_LAYOUT.actions.script)
  assert.equal(define('CFG_FMT_URL'), HID_FIRMWARE_LAYOUT.formats.url)
  assert.equal(define('CFG_FMT_HTTP'), HID_FIRMWARE_LAYOUT.formats.bootstrapHttp)
  assert.equal(define('CFG_FMT_HTTPS'), HID_FIRMWARE_LAYOUT.formats.bootstrapHttps)
  assert.equal(define('CFG_FMT_CURL'), HID_FIRMWARE_LAYOUT.formats.bootstrapCurl)
  assert.equal(define('CFG_FMT_SHORT'), HID_FIRMWARE_LAYOUT.formats.short)

  const boot0 = new Uint8Array(boot0Buf)
  const onlyA = new Uint8Array(onlyABuf)
  const copier = new Uint8Array(copierBuf)
  const full = new Uint8Array(fullBuf)

  verifySegmentHeader(boot0, 'CXB0')
  verifySegmentHeader(onlyA, 'CXA1')
  verifySegmentHeader(copier, 'CXCP')
  assert.equal(await sha256Hex(boot0), manifest.partitions.boot0.sha256)
  assert.equal(await sha256Hex(onlyA), manifest.partitions.onlyA.sha256)
  assert.equal(await sha256Hex(copier), manifest.partitions.copier.sha256)
  assert.equal(await sha256Hex(full), manifest.fullImage.sha256)

  // Default Config v2 in full image matches encodeConfigV2 for default URL & unlimited uses.
  const expected = encodeConfigV2(manifest, { action: 'url', format: 'url', command: '', maxUses: 0 })
  assert.deepEqual(
    full.subarray(HID_FIRMWARE_LAYOUT.partitions.config.base, HID_FIRMWARE_LAYOUT.partitions.config.base + expected.bytes.length),
    expected.bytes,
  )
})
