const { test, afterEach } = require('node:test')
const assert = require('node:assert/strict')
const fs = require('node:fs')
const path = require('node:path')
require('../helpers/vue-dom.cjs')
const { mount, flushPromises } = require('@vue/test-utils')
const Antd = require('ant-design-vue')

const Modal = require('../../src/pages/ScriptManagement/FirmwareUpdateModal.vue')
const { encodeFirmwareRecord, patchFirmwareImage } = require('../../src/utils/hidFirmwareImage.mjs')
const manifestText = fs.readFileSync(path.resolve(__dirname, '../../public/firmware/hid-keyboard/manifest.json'), 'utf8')
const image = fs.readFileSync(path.resolve(__dirname, '../../public/firmware/hid-keyboard/HidKeyboard.bin'))
const manifest = JSON.parse(manifestText)

let wrapper
function restoreBrowser() {
  if (wrapper) {
    wrapper.unmount()
    wrapper = undefined
  }
  Antd.Modal.destroyAll()
  document.body.replaceChildren()
  delete navigator.hid
  delete navigator.usb
  delete window.isSecureContext
  delete globalThis.fetch
}

function installFirmwareFetch() {
  globalThis.fetch = async (url) => {
    if (String(url).endsWith('/manifest.json')) {
      return { ok: true, async json() { return JSON.parse(manifestText) } }
    }
    if (String(url).includes('/HidKeyboard.bin')) {
      const data = image.buffer.slice(image.byteOffset, image.byteOffset + image.byteLength)
      return { ok: true, async arrayBuffer() { return data.slice(0) } }
    }
    return { ok: false, status: 404 }
  }
}

function installBrowserHid(hid = {}) {
  window.isSecureContext = true
  Object.defineProperty(navigator, 'hid', { configurable: true, value: hid })
}

function makeUpdaterDevice() {
  const frames = []
  const record = new Uint8Array(5120)
  let active = false
  let token = 0
  let target = 0
  let received = 0
  let response = new Uint8Array(8)
  const device = {
    opened: false,
    closed: false,
    collections: [{ usagePage: manifest.usb.hid.usagePage, usage: manifest.usb.hid.usage }],
    async open() { this.opened = true },
    async close() { this.closed = true },
    async sendFeatureReport(reportId, bytes) {
      assert.equal(reportId, manifest.usb.hid.featureReportId)
      const frame = Uint8Array.from(bytes)
      frames.push(frame)
      const op = frame[0]
      const seq = frame[1]
      const frameToken = frame[2] | (frame[3] << 8)
      let status = 0
      if (op === 2) {
        target = frame[4] | (frame[5] << 8)
        token = frameToken
        active = true
        received = 0
      } else if (op === 3) {
        if (!active || frameToken !== token) status = 3
        else {
          record.set(frame.subarray(4, 8), received)
          received += 4
        }
      } else if (op === 4) {
        if (!active || frameToken !== token || received !== target) status = 3
        else { active = false; received = 0 }
      }
      response = Uint8Array.from([
        status, seq, frameToken & 0xff, (frameToken >> 8) & 0xff,
        received & 0xff, (received >> 8) & 0xff,
        op, manifest.usb.hid.protocolVersion,
      ])
    },
    async receiveFeatureReport() {
      return new DataView(response.slice().buffer)
    },
    frames,
    record,
  }
  return device
}

async function settle() {
  await flushPromises()
  await new Promise(resolve => setTimeout(resolve, 0))
  await flushPromises()
}

async function openModal(scripts) {
  wrapper = mount(Modal, {
    attachTo: document.body,
    props: { open: true, scripts },
    global: { plugins: [Antd] },
  })
  await settle()
}

const scripts = [
  {
    id: 1,
    name: '脚本一',
    ps1: 'powershell -EncodedCommand ZgA=',
    hta: 'mshta https://fixture.example.test/payload.hta',
  },
  {
    id: 2,
    name: '脚本二',
    ps1: '',
    hta: 'mshta https://fixture.example.test/second.hta',
  },
]

afterEach(restoreBrowser)

test('script mode offers both Windows formats and keeps the chosen long command', async () => {
  installBrowserHid()
  installFirmwareFetch()
  await openModal(scripts)

  assert.equal(document.querySelector('[data-firmware-mode="script"]').getAttribute('aria-checked'), 'true')
  assert.equal(document.querySelector('[data-firmware-format="ps1"]').getAttribute('aria-checked'), 'true')
  assert.match(document.querySelector('[data-firmware-format="ps1"]').textContent, /Windows 8 及以上/)
  assert.match(document.querySelector('[data-firmware-format="hta"]').textContent, /Windows 7/)
  assert.match(document.querySelector('.firmware-command').textContent, /powershell -EncodedCommand ZgA=/)
  const primary = document.querySelector('[data-firmware-primary]')
  assert.equal(primary.disabled, true)
  const supply = document.querySelector('[data-firmware-supply]')
  supply.click()
  await settle()
  assert.equal(primary.disabled, false)
  const imeSelect = document.querySelector('[data-firmware-ime]')
  assert.equal(imeSelect.value, 'altCode')
  assert.match(document.body.textContent, /Alt 码兼容（默认，完全绕过输入法）/)
  assert.match(document.body.textContent, /CapsLock 快速（依赖输入法支持）/)
  imeSelect.value = 'capsLock'
  imeSelect.dispatchEvent(new Event('change', { bubbles: true }))
  await settle()
  assert.equal(document.querySelector('[data-firmware-ime]').value, 'capsLock')
  assert.equal(primary.disabled, true, 'changing the input method requires confirming 5V again')

  const select = document.querySelector('#firmware-script-select')
  select.value = '2'
  select.dispatchEvent(new Event('change', { bubbles: true }))
  await settle()
  assert.equal(document.querySelector('[data-firmware-format="hta"]').getAttribute('aria-checked'), 'true')
  assert.equal(document.querySelector('[data-firmware-format="ps1"]').disabled, true)
  assert.match(document.querySelector('.firmware-command').textContent, /second\.hta/)
  assert.equal(document.body.textContent.includes('macOS'), false)
  assert.equal(document.body.textContent.includes('Linux'), false)
})

test('oversized or unavailable long commands explain the limit and disable the primary action', async () => {
  installBrowserHid()
  installFirmwareFetch()
  await openModal([
    { id: 3, name: '超长脚本', ps1: 'powershell ' + 'a'.repeat(5104), hta: 'mshta https://fixture.example.test/ok.hta' },
  ])
  assert.match(document.querySelector('[role="alert"]').textContent, /超过设备可写入上限/)
  assert.equal(document.querySelector('[data-firmware-primary]').disabled, true)
  assert.equal(document.querySelector('[data-firmware-download]').disabled, true)
})

test('default website mode clears the script requirement and uses the bundled URL', async () => {
  installBrowserHid()
  installFirmwareFetch()
  await openModal([])
  assert.equal(document.querySelector('[data-firmware-mode="url"]').getAttribute('aria-checked'), 'true')
  assert.match(document.querySelector('.firmware-command').textContent, /https:\/\/tiku\.zelly\.cn/)
  assert.equal(document.querySelector('[data-firmware-primary]').disabled, true)
  document.querySelector('[data-firmware-supply]').click()
  await settle()
  assert.equal(document.querySelector('[data-firmware-primary]').disabled, false)
  assert.equal(document.querySelector('[data-firmware-download]').disabled, false)
  assert.equal(document.querySelector('[data-firmware-ime]').value, 'altCode')
})

test('unsupported browsers show a WebHID explanation instead of enabling the action', async () => {
  installFirmwareFetch()
  await openModal(scripts)
  assert.match(document.body.textContent, /当前浏览器没有 WebHID|当前浏览器或页面环境/)
  assert.match(document.body.textContent, /当前浏览器或页面环境缺少直接连接辅助设备的能力/)
  assert.equal(document.querySelector('[data-firmware-primary]').disabled, true)
})

test('the primary action writes the selected record through WebHID and asks for a replug', async () => {
  const device = makeUpdaterDevice()
  installBrowserHid({
    async requestDevice(options) {
      assert.equal(options.filters[0].usagePage, manifest.usb.hid.usagePage)
      assert.equal(options.filters[0].usage, manifest.usb.hid.usage)
      return [device]
    },
  })
  installFirmwareFetch()
  await openModal(scripts)
  document.querySelector('[data-firmware-supply]').click()
  await settle()

  document.querySelector('[data-firmware-primary]').click()
  await settle()
  await settle()

  const expectedRecord = encodeFirmwareRecord(manifest, {
    action: 'script',
    format: 'ps1',
    command: scripts[0].ps1,
    imeMode: 'altCode',
  })
  assert.deepEqual(device.record.subarray(0, expectedRecord.length), expectedRecord)
  assert.equal(device.frames[0][0], 1, 'the updater starts with INFO')
  assert.equal(device.frames[1][0], 2, 'then BEGIN')
  assert.equal(device.frames.at(-1)[0], 4, 'and finishes with COMMIT')
  assert.equal(device.closed, true)
  assert.match(document.body.textContent, /配置已写入；请重新插拔辅助设备/)
  assert.equal(document.querySelector('[data-firmware-primary]').disabled, true)
})

test('the image download works without a HID connection and contains the selected long command', async () => {
  installFirmwareFetch()
  await openModal(scripts)
  document.querySelector('[data-firmware-format="hta"]').click()
  await settle()
  const imeSelect = document.querySelector('[data-firmware-ime]')
  imeSelect.value = 'capsLock'
  imeSelect.dispatchEvent(new Event('change', { bubbles: true }))
  await settle()

  const button = document.querySelector('[data-firmware-download]')
  assert.ok(button)
  assert.equal(button.disabled, false)

  const originalClick = window.HTMLAnchorElement.prototype.click
  const originalCreate = URL.createObjectURL
  const originalRevoke = URL.revokeObjectURL
  let createdBlob
  let clicked
  try {
    window.HTMLAnchorElement.prototype.click = function clickDownload() {
      clicked = { download: this.download, href: this.href }
    }
    URL.createObjectURL = blob => {
      createdBlob = blob
      return 'blob:firmware-download'
    }
    URL.revokeObjectURL = () => {}
    button.click()
    await settle()
  } finally {
    window.HTMLAnchorElement.prototype.click = originalClick
    URL.createObjectURL = originalCreate
    URL.revokeObjectURL = originalRevoke
  }

  assert.deepEqual(clicked, { download: 'HidKeyboard.bin', href: 'blob:firmware-download' })
  const expected = patchFirmwareImage(
    image,
    manifest,
    { action: 'script', format: 'hta', command: scripts[0].hta, imeMode: 'capsLock' },
  )
  assert.equal(expected[manifest.config.address + 7], 1, 'the downloaded image carries the selected input-method mode')
  assert.equal(createdBlob.size, expected.length)
  assert.deepEqual(Buffer.from(await createdBlob.arrayBuffer()), Buffer.from(expected))
})
