import test from 'node:test'
import assert from 'node:assert/strict'
import { downloadFirmwareImage } from './firmwareDownload.mjs'

test('downloadFirmwareImage triggers a .bin download with the exact image bytes', () => {
  const events = []
  const revoked = []
  const appended = []
  const blobs = []
  const link = {
    style: {},
    click() {
      events.push({ type: 'click', download: this.download, href: this.href })
    },
    remove() {
      events.push({ type: 'remove' })
    },
  }
  const environment = {
    Blob: class FakeBlob {
      constructor(parts, options) {
        this.bytes = parts[0]
        this.type = options.type
        this.size = parts[0].byteLength
      }
    },
    URL: {
      createObjectURL(blob) {
        blobs.push(blob)
        return 'blob:fixture-image'
      },
      revokeObjectURL(url) {
        revoked.push(url)
      },
    },
    document: {
      createElement(tag) {
        assert.equal(tag, 'a')
        return link
      },
      body: {
        appendChild(node) {
          appended.push(node)
        },
      },
    },
    setTimeout(callback) {
      callback()
    },
  }

  downloadFirmwareImage(new Uint8Array([1, 2, 3, 4]), 'HidKeyboard.bin', environment)

  assert.equal(blobs.length, 1)
  assert.equal(blobs[0].type, 'application/octet-stream')
  assert.deepEqual([...blobs[0].bytes], [1, 2, 3, 4])
  assert.deepEqual(appended, [link])
  assert.deepEqual(events, [
    { type: 'click', download: 'HidKeyboard.bin', href: 'blob:fixture-image' },
    { type: 'remove' },
  ])
  assert.equal(link.href, 'blob:fixture-image')
  assert.equal(link.download, 'HidKeyboard.bin')
  assert.equal(link.style.display, 'none')
  assert.deepEqual(revoked, ['blob:fixture-image'])
})
