import test from 'node:test'
import assert from 'node:assert/strict'
import {
  HID_FIRMWARE_LAYOUT,
  buildFirmwareManifest,
  patchFirmwareImage,
  sha256Hex,
} from './hidFirmwareImage.mjs'
import { loadFirmwareBundle } from './hidFirmwareBundle.mjs'

async function fixture() {
  const empty = patchFirmwareImage(
    new Uint8Array(HID_FIRMWARE_LAYOUT.imageSize).fill(0xff),
    buildFirmwareManifest({ imageSha256: 'a'.repeat(64) }),
    { action: 'url', format: 'url', command: '' },
  )
  const manifest = buildFirmwareManifest({ firmwareVersion: 'test', imageSha256: await sha256Hex(empty) })
  return { manifest, image: empty }
}

function fakeFetch(manifest, image, calls = []) {
  return async (url, options) => {
    calls.push([url, options])
    if (url.endsWith('/manifest.json')) {
      return { ok: true, async json() { return manifest } }
    }
    if (url.includes(manifest.imageFile)) {
      return { ok: true, async arrayBuffer() { return image.buffer.slice(image.byteOffset, image.byteOffset + image.byteLength) } }
    }
    return { ok: false, status: 404 }
  }
}

test('firmware bundle fetches a cache-busted image and checks its SHA-256', async () => {
  const { manifest, image } = await fixture()
  const calls = []
  const loaded = await loadFirmwareBundle(fakeFetch(manifest, image, calls), { basePath: '/firmware/hid-keyboard' })
  assert.equal(loaded.manifest.imageSha256, manifest.imageSha256)
  assert.equal(loaded.image.length, image.length)
  assert.deepEqual(calls[0], ['/firmware/hid-keyboard/manifest.json', { cache: 'no-store' }])
  assert.equal(calls[1][0], `/firmware/hid-keyboard/${manifest.imageFile}?v=${manifest.imageSha256.slice(0, 12)}`)
  assert.deepEqual(calls[1][1], { cache: 'no-store' })
})

test('firmware bundle rejects changed image bytes and failed downloads', async () => {
  const { manifest, image } = await fixture()
  const changed = image.slice()
  changed[10] ^= 0xff
  await assert.rejects(loadFirmwareBundle(fakeFetch(manifest, changed)), /摘要/)
  await assert.rejects(loadFirmwareBundle(async () => ({ ok: false, status: 500 })), /清单/)
})
