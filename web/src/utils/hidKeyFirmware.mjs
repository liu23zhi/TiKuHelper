import { HID_FIRMWARE_LAYOUT } from './hidFirmwareImage.mjs'

const HID = HID_FIRMWARE_LAYOUT.usb.hid

function bytesOf(value) {
  if (value instanceof DataView) return new Uint8Array(value.buffer, value.byteOffset, value.byteLength)
  if (value instanceof ArrayBuffer) return new Uint8Array(value)
  if (ArrayBuffer.isView(value)) return new Uint8Array(value.buffer, value.byteOffset, value.byteLength)
  return Uint8Array.from(value || [])
}

function ascii(bytes) {
  return Array.from(bytes, byte => String.fromCharCode(byte)).join('')
}

async function ensureOpen(device) {
  if (!device) throw new Error('没有选择辅助设备')
  if (!device.opened) await device.open()
}

export async function requestCh552HidDevice(hid = globalThis.navigator?.hid) {
  if (!hid) throw new Error('当前浏览器没有 WebHID，请使用桌面版 Chrome 或 Edge')
  const selected = await hid.requestDevice({
    filters: [{ vendorId: HID.vendorId, productId: HID.productId }],
  })
  // WebHID returns HIDDevice[]; WebUSB returns a single USBDevice. Accept a
  // single object too so older test doubles and wrappers keep working.
  const device = Array.isArray(selected) ? selected[0] : selected
  if (!device) throw new Error('没有选择辅助设备')
  await ensureOpen(device)
  return device
}

export async function readCh552Signature(device) {
  await ensureOpen(device)
  const report = await device.getFeatureReport(HID.featureReportId, HID.featureSignature.length)
  const bytes = bytesOf(report)
  let text = ascii(bytes)
  if (bytes.length === HID.featureSignature.length + 1 && bytes[0] === 0) {
    text = ascii(bytes.subarray(1))
  }
  if (text !== HID.featureSignature) {
    throw new Error('读取到的 HID 签名与 CH552ISP 不符，已停止操作')
  }
  return text
}

/** Ask the current HID firmware to reboot into the WCH USB ISP bootloader. */
export async function enterCh552Bootloader(device) {
  await readCh552Signature(device)
  await device.sendFeatureReport(HID.featureReportId, new TextEncoder().encode(HID.featureSignature))
}
