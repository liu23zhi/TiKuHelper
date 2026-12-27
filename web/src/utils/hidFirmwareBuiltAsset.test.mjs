import test from 'node:test'
import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import {
  HID_FIRMWARE_LAYOUT,
  buildFirmwareManifest,
  encodeFirmwareRecord,
  sha256Hex,
  verifyFirmwareManifest,
} from './hidFirmwareImage.mjs'

const testDir = dirname(fileURLToPath(import.meta.url))
const repoRoot = resolve(testDir, '../../..')

test('published web firmware matches its manifest and generated firmware constants', async () => {
  const manifestPath = resolve(repoRoot, 'web/public/firmware/hid-keyboard/manifest.json')
  const imagePath = resolve(repoRoot, 'web/public/firmware/hid-keyboard/HidKeyboard.bin')
  const headerPath = resolve(repoRoot, 'firmware/HidKeyboard/FirmwareGenerated.h')
  const [manifestText, image, header] = await Promise.all([
    readFile(manifestPath, 'utf8'),
    readFile(imagePath),
    readFile(headerPath, 'utf8'),
  ])
  const manifest = JSON.parse(manifestText)
  verifyFirmwareManifest(manifest)
  assert.equal(image.length, HID_FIRMWARE_LAYOUT.imageSize)
  assert.equal(await sha256Hex(image), manifest.imageSha256)
  assert.match(String(manifest.firmwareVersion), /^\d{4}\.\d{2}\.\d{2}\.\d+$/)

  const define = name => {
    const match = header.match(new RegExp(`#define\\s+${name}\\s+(0x[0-9A-Fa-f]+|\\d+)U?\\b`))
    assert.ok(match, `missing ${name}`)
    return Number.parseInt(match[1], match[1].startsWith('0x') ? 16 : 10)
  }
  assert.equal(define('FW_IMAGE_SIZE'), HID_FIRMWARE_LAYOUT.imageSize)
  assert.equal(define('FW_CODE_LIMIT'), HID_FIRMWARE_LAYOUT.codeLimit)
  assert.equal(define('FW_RUN_COMMAND_LIMIT'), HID_FIRMWARE_LAYOUT.runCommandLimit)
  assert.equal(manifest.runCommandLimit, HID_FIRMWARE_LAYOUT.runCommandLimit)
  assert.equal(define('FW_CONFIG_ADDR'), HID_FIRMWARE_LAYOUT.config.address)
  assert.equal(define('FW_CONFIG_SLOT_SIZE'), HID_FIRMWARE_LAYOUT.config.slotSize)
  assert.equal(define('FW_RECORD_HEADER_SIZE'), HID_FIRMWARE_LAYOUT.config.headerSize)
  assert.equal(define('FW_RECORD_VERSION'), HID_FIRMWARE_LAYOUT.config.recordVersion)
  assert.equal(define('FW_MAX_COMMAND_BYTES'), HID_FIRMWARE_LAYOUT.config.maxCommandBytes)
  assert.equal(define('FW_ACTION_URL'), HID_FIRMWARE_LAYOUT.actions.url)
  assert.equal(define('FW_ACTION_SCRIPT'), HID_FIRMWARE_LAYOUT.actions.script)
  assert.equal(define('FW_FORMAT_PS1'), HID_FIRMWARE_LAYOUT.formats.ps1)
  assert.equal(define('FW_FORMAT_HTA'), HID_FIRMWARE_LAYOUT.formats.hta)
  assert.equal(define('FW_IME_MODE_ALT_CODE'), HID_FIRMWARE_LAYOUT.imeModes.altCode)
  assert.equal(define('FW_IME_MODE_CAPS_LOCK'), HID_FIRMWARE_LAYOUT.imeModes.capsLock)
  assert.match(header, /#define FW_IME_MODE_DEFAULT FW_IME_MODE_ALT_CODE/)
  assert.equal(manifest.imeModes.altCode, HID_FIRMWARE_LAYOUT.imeModes.altCode)
  assert.equal(manifest.imeModes.capsLock, HID_FIRMWARE_LAYOUT.imeModes.capsLock)
  assert.equal(manifest.defaultImeMode, HID_FIRMWARE_LAYOUT.defaultImeMode)
})

test('the bundled image contains a valid default Windows website record', async () => {
  const image = new Uint8Array(await readFile(resolve(repoRoot, 'web/public/firmware/hid-keyboard/HidKeyboard.bin')))
  const defaultManifest = buildFirmwareManifest({ imageSha256: 'a'.repeat(64) })
  const expected = encodeFirmwareRecord(defaultManifest, { action: 'url', format: 'url', command: '' })
  const start = HID_FIRMWARE_LAYOUT.config.address
  assert.deepEqual(
    image.subarray(start, start + expected.length),
    expected,
  )
})
