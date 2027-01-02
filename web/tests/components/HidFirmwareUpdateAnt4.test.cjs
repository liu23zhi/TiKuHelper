const { test, afterEach } = require('node:test')
const assert = require('node:assert/strict')
const fs = require('node:fs')
const path = require('node:path')
require('../helpers/vue-dom.cjs')
const { mount, flushPromises } = require('@vue/test-utils')
const Antd = require('ant-design-vue')

const Modal = require('../../src/pages/ScriptManagement/FirmwareUpdateModal.vue')
const { crc16Ccitt, HID_FIRMWARE_LAYOUT } = require('../../src/utils/hidFirmwareImage.mjs')
const { CH552_HID_FILTER, CH552_OBJ, CH552_OP } = require('../../src/utils/hidKeyboardUpdater.mjs')

const pubDir = path.resolve(__dirname, '../../public/firmware/ch552-webhid')
const manifestText = fs.readFileSync(path.join(pubDir, 'manifest.json'), 'utf8')
const manifest = JSON.parse(manifestText)
const boot0Bin = fs.readFileSync(path.join(pubDir, 'Boot0.bin'))
const onlyABin = fs.readFileSync(path.join(pubDir, 'OnlyA.bin'))
const copierBin = fs.readFileSync(path.join(pubDir, 'Boot0Copier.bin'))

const put16 = (b, at, v) => { b[at] = v & 0xff; b[at + 1] = (v >>> 8) & 0xff }
const u16 = (b, at) => b[at] | (b[at + 1] << 8)

function makeV2Cmd(entryUrl, kind = 'http') {
  const dl = kind === 'curl' ? 'curl.exe -fsSL -o $t $u;' : '(New-Object Net.WebClient).DownloadFile($u,$t);'
  return `powershell -NoProfile -ExecutionPolicy Bypass -Command "$e='TikuBootstrap.exe';${dl}& $e --entry '${entryUrl}'"`
}

const sampleScripts = [
  {
    id: 1,
    name: '脚本一',
    longCommands: {
      defaultFormat: 'bootstrapHttp',
      bootstrapHttp: makeV2Cmd('https://long1.example.test', 'http'),
      bootstrapHttps: makeV2Cmd('https://long1.example.test', 'https'),
      bootstrapCurl: makeV2Cmd('https://long1.example.test', 'curl'),
    },
    longGrant: { status: 'active', maxUses: 10, usedCount: 2, expiresAt: '2027-06-01T00:00:00Z' },
    shortCommands: {
      defaultFormat: 'bootstrapHttp',
      bootstrapHttp: makeV2Cmd('https://s1.example.test', 'http'),
      bootstrapHttps: makeV2Cmd('https://s1.example.test', 'https'),
      bootstrapCurl: makeV2Cmd('https://s1.example.test', 'curl'),
    },
    shortGrant: { status: 'active', maxUses: 3, usedCount: 1, expiresAt: '2027-02-01T00:00:00Z' },
  },
  {
    id: 2,
    name: '仅长命令脚本',
    longCommands: {
      defaultFormat: 'bootstrapHttp',
      bootstrapHttp: makeV2Cmd('https://long2.example.test', 'http'),
      bootstrapHttps: '',
      bootstrapCurl: '',
    },
    longGrant: { status: 'active', maxUses: 0, usedCount: 0, expiresAt: null },
    shortCommands: { defaultFormat: 'bootstrapHttp', bootstrapHttp: '', bootstrapHttps: '', bootstrapCurl: '' },
    shortGrant: null,
  },
]

let wrapper
function restoreBrowser() {
  if (wrapper) {
    wrapper.unmount()
    wrapper = undefined
  }
  Antd.Modal.destroyAll()
  document.body.replaceChildren()
  delete navigator.hid
  delete window.isSecureContext
  delete globalThis.fetch
}

function installFirmwareFetch({ allowDevice = true } = {}) {
  const calls = []
  globalThis.fetch = async (url, init) => {
    const u = String(url)
    calls.push({ url: u, method: init?.method || 'GET', body: init?.body })
    if (u.startsWith('/api/aux-firmware/current/file/')) {
      const name = decodeURIComponent(u.split('/file/')[1].split('?')[0])
      const map = { 'Boot0.bin': boot0Bin, 'OnlyA.bin': onlyABin, 'Boot0Copier.bin': copierBin }
      const buf = map[name]
      if (!buf) return { ok: false, status: 403, async json() { return { message: 'forbidden' } } }
      return {
        ok: true,
        status: 200,
        async arrayBuffer() { return buf.buffer.slice(buf.byteOffset, buf.byteOffset + buf.byteLength) },
      }
    }
    if (u.startsWith('/api/aux-firmware/current')) {
      return {
        ok: true,
        status: 200,
        async json() {
          return {
            source: 'embedded',
            version: manifest.version,
            boot0Version: manifest.boot0Version,
            boot0Abi: manifest.boot0Abi,
            boot1Version: manifest.boot1Version,
            appVersion: manifest.appVersion,
            copierVersion: manifest.copierVersion,
            manifest,
          }
        },
      }
    }
    if (u === '/api/aux-devices/authorize') {
      if (!allowDevice) {
        return { ok: false, status: 403, async json() { return { allowed: false, reason: '该设备已被加入黑名单' } } }
      }
      return { ok: true, status: 200, async json() { return { allowed: true, sn: '1A2B3C4D' } } }
    }
    return { ok: false, status: 404, async json() { return { message: 'not found' } } }
  }
  return calls
}

function installBrowserHid(hid = {}) {
  window.isSecureContext = true
  Object.defineProperty(navigator, 'hid', { configurable: true, value: hid })
}

function makeFakeDevice({
  sn = '1A2B3C4D',
  boot0Version = manifest.boot0Version,
  appVersion = manifest.appVersion,
  boot0DigestHex = manifest.boot0DigestHex,
  onlyADigestHex = manifest.onlyADigestHex,
} = {}) {
  const listeners = new Set()
  const written = new Map()
  let activeBuf = null
  const dev = {
    vendorId: CH552_HID_FILTER.vendorId,
    productId: CH552_HID_FILTER.productId,
    collections: [{ usagePage: CH552_HID_FILTER.usagePage, usage: CH552_HID_FILTER.usage }],
    opened: false,
    written,
    async open() { this.opened = true },
    async close() { this.opened = false },
    addEventListener(type, fn) { if (type === 'inputreport') listeners.add(fn) },
    removeEventListener(type, fn) { if (type === 'inputreport') listeners.delete(fn) },
    async sendReport(reportId, packet) {
      assert.equal(reportId, 0)
      const p = Uint8Array.from(packet)
      const op = p[3]
      const seq = u16(p, 4)
      const obj = p[6]
      const count = p[7]
      const pos = u16(p, 8)
      const tx = u16(p, 10)
      const reply = new Uint8Array(32)
      reply.set([0x54, 0x4b, HID_FIRMWARE_LAYOUT.protocol, op | 0x80])
      put16(reply, 4, seq)
      put16(reply, 10, tx)
      if (op === CH552_OP.INFO) {
        reply[7] = 2 | 0x04 | 0x08
        reply.set(Uint8Array.from(sn.match(/../g), h => Number.parseInt(h, 16)), 12)
        reply[16] = 0x52
        reply[17] = 1
        reply[18] = boot0Version
        reply[19] = manifest.boot1Version
        reply[20] = manifest.boot0Abi
        reply[21] = appVersion
        reply[22] = 3
      } else if (op === CH552_OP.READ && obj === CH552_OBJ.IDENTITY) {
        const identity = new Uint8Array(16)
        identity.set(Uint8Array.from(boot0DigestHex.match(/../g), h => Number.parseInt(h, 16)), 0)
        identity.set(Uint8Array.from(onlyADigestHex.match(/../g), h => Number.parseInt(h, 16)), 8)
        reply[7] = count
        put16(reply, 8, pos)
        reply.set(identity.subarray(pos, pos + count), 12)
      } else if (op === CH552_OP.BEGIN) {
        activeBuf = new Uint8Array(pos)
      } else if (op === CH552_OP.DATA) {
        activeBuf.set(p.subarray(12, 12 + count), pos)
        put16(reply, 8, pos + count)
      } else if (op === CH552_OP.COMMIT) {
        written.set(obj, activeBuf.slice())
      }
      put16(reply, 30, crc16Ccitt(reply.subarray(0, 30)))
      const view = new DataView(reply.buffer, reply.byteOffset, reply.byteLength)
      queueMicrotask(() => {
        for (const fn of [...listeners]) fn({ reportId: 0, data: view })
      })
    },
  }
  return dev
}

async function settle() {
  await flushPromises()
  await new Promise(resolve => setTimeout(resolve, 0))
  await flushPromises()
}

async function openModal(scripts, { isAdmin = false } = {}) {
  wrapper = mount(Modal, {
    attachTo: document.body,
    props: { open: true, scripts, isAdmin },
    global: { plugins: [Antd] },
  })
  await settle()
}

afterEach(restoreBrowser)

test('CH552 WebHID maintenance console is strictly admin-only and Download BIN is completely removed', async () => {
  installBrowserHid()
  installFirmwareFetch()

  // Normal user: NO maintenance console link, NO download BIN button, NO WCHISPStudio guide.
  await openModal(sampleScripts, { isAdmin: false })
  assert.equal(document.querySelector('[data-firmware-admin-console]'), null)
  assert.equal(document.querySelector('[data-firmware-download]'), null)
  assert.doesNotMatch(document.body.textContent, /CH552 WebHID 维护台|下载镜像（\.bin）|WCHISPStudio/)

  restoreBrowser()
  installBrowserHid()
  installFirmwareFetch()

  // Admin user: maintenance console link visible, still NO Download BIN button in modal.
  await openModal(sampleScripts, { isAdmin: true })
  const panel = document.querySelector('[data-firmware-admin-console]')
  assert.ok(panel)
  const link = panel.querySelector('a')
  assert.equal(link.getAttribute('href'), '/firmware/ch552-webhid/flash.html')
  assert.equal(link.target, '_blank')
  assert.equal(document.querySelector('[data-firmware-download]'), null)
})

test('modal offers long, short, and default URL modes with all 3 download formats (default highest compatibility) and usage-count reminders', async () => {
  installBrowserHid()
  installFirmwareFetch()
  await openModal(sampleScripts, { isAdmin: false })

  assert.equal(document.querySelector('[data-firmware-mode="long"]').getAttribute('aria-checked'), 'true')
  assert.equal(document.querySelector('[data-firmware-format="bootstrapHttp"]').getAttribute('aria-checked'), 'true')
  assert.ok(document.querySelector('[data-firmware-format="bootstrapHttps"]'))
  assert.ok(document.querySelector('[data-firmware-format="bootstrapCurl"]'))
  assert.match(document.querySelector('[data-firmware-server-uses]').textContent, /长命令服务端授权使用次数提醒：已用 2 \/ 10 次，剩余 8 次/)

  // Switch to short command mode -> displays short command usage reminder & all 3 formats.
  document.querySelector('[data-firmware-mode="short"]').click()
  await settle()
  assert.equal(document.querySelector('[data-firmware-mode="short"]').getAttribute('aria-checked'), 'true')
  assert.match(document.querySelector('.firmware-command').textContent, /s1\.example\.test/)
  assert.match(document.querySelector('[data-firmware-server-uses]').textContent, /短命令服务端授权使用次数提醒：已用 1 \/ 3 次，剩余 2 次/)

  // Switch to finite local device usage limit -> displays wipe warning (keeping only BootLoader).
  assert.equal(document.querySelector('[data-firmware-uses-mode="unlimited"]').getAttribute('aria-checked'), 'true')
  document.querySelector('[data-firmware-uses-mode="limited"]').click()
  await settle()
  assert.ok(document.querySelector('[data-firmware-max-uses]'))
  assert.match(document.querySelector('[data-firmware-wipe-warning]').textContent, /仅保留 BootLoader 分区/)
})

test('primary button authorizes SN, writes Config v2 with local finite maxUses, and surfaces server blacklist rejections', async () => {
  const dev = makeFakeDevice({ sn: '1A2B3C4D' })
  installBrowserHid({
    async requestDevice() { return [dev] },
    async getDevices() { return [dev] },
  })
  const calls = installFirmwareFetch({ allowDevice: true })
  await openModal(sampleScripts, { isAdmin: false })

  // Set local device maxUses = 4
  document.querySelector('[data-firmware-uses-mode="limited"]').click()
  await settle()
  const maxUsesInput = document.querySelector('[data-firmware-max-uses]')
  maxUsesInput.value = '4'
  maxUsesInput.dispatchEvent(new Event('input', { bubbles: true }))
  await settle()

  document.querySelector('[data-firmware-primary]').click()
  await settle()
  await settle()

  assert.ok(calls.some(c => c.url === '/api/aux-devices/authorize'))
  const cfg = dev.written.get(CH552_OBJ.CONFIG)
  assert.ok(cfg, 'Config v2 written to CH552')
  assert.equal(cfg[4], 2, 'Config v2 version')
  assert.equal(cfg[10] | (cfg[11] << 8), 4, 'local maxUses=4 encoded')
  assert.match(document.body.textContent, /配置已写入并校验完成/)

  // Blacklisted SN must be rejected cleanly.
  restoreBrowser()
  const blockedDev = makeFakeDevice({ sn: 'DEADBEEF' })
  installBrowserHid({ async requestDevice() { return [blockedDev] }, async getDevices() { return [blockedDev] } })
  installFirmwareFetch({ allowDevice: false })
  await openModal(sampleScripts, { isAdmin: false })
  document.querySelector('[data-firmware-primary]').click()
  await settle()
  await settle()
  assert.match(document.body.textContent, /黑名单/)
  assert.equal(blockedDev.written.size, 0)
})
