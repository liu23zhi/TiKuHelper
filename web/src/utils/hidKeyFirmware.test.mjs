import test from 'node:test'
import assert from 'node:assert/strict'
import {
  enterCh552Bootloader,
  readCh552Signature,
  requestCh552HidDevice,
} from './hidKeyFirmware.mjs'
import { HID_FIRMWARE_LAYOUT } from './hidFirmwareImage.mjs'

function view(bytes) {
  return new DataView(Uint8Array.from(bytes).buffer)
}

test('HID request uses the CH552 keyboard VID/PID and opens the selected device', async () => {
  const device = { opened: false, async open() { this.opened = true } }
  const hid = {
    async requestDevice(options) {
      assert.deepEqual(options.filters, [{
        vendorId: HID_FIRMWARE_LAYOUT.usb.hid.vendorId,
        productId: HID_FIRMWARE_LAYOUT.usb.hid.productId,
      }])
      return [device]
    },
  }
  assert.equal(await requestCh552HidDevice(hid), device)
  assert.equal(device.opened, true)
})

test('WebHID requestDevice returns an array and the first selected device is used', async () => {
  const first = { opened: true }
  const second = { opened: true }
  const hid = { async requestDevice() { return [first, second] } }
  assert.equal(await requestCh552HidDevice(hid), first)
})

test('the CH552ISP feature report is verified before triggering the bootloader', async () => {
  const events = []
  const device = {
    opened: false,
    async open() { this.opened = true; events.push('open') },
    async getFeatureReport(reportId, length) {
      events.push(['get', reportId, length])
      return view(Uint8Array.from(new TextEncoder().encode('CH552ISP')))
    },
    async sendFeatureReport(reportId, data) {
      events.push(['send', reportId, new TextDecoder().decode(data)])
    },
  }
  const signature = await readCh552Signature(device)
  assert.equal(signature, 'CH552ISP')
  await enterCh552Bootloader(device)
  assert.deepEqual(events.slice(0, 2), ['open', ['get', 0, 8]])
  assert.deepEqual(events.at(-1), ['send', 0, 'CH552ISP'])
})

test('a non-CH552 feature response or missing WebHID is reported', async () => {
  const device = {
    opened: true,
    async getFeatureReport() { return view(new Uint8Array([0, 1, 2, 3, 4, 5, 6, 7])) },
  }
  await assert.rejects(readCh552Signature(device), /CH552/)
  await assert.rejects(requestCh552HidDevice(undefined), /WebHID/)
})
