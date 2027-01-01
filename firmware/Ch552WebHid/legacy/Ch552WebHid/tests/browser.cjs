// Requires Node 20+, Playwright Chromium and the native device.c test executable.
// No real WebHID calls. Every simulated reply comes from the actual C state machine.
const assert = require('node:assert/strict')
const { spawn } = require('node:child_process')
const path = require('node:path')
const { createInterface } = require('node:readline')
const { pathToFileURL } = require('node:url')
const { chromium } = require('playwright')

const recovery = process.argv.includes('--recovery')
const html = pathToFileURL(path.resolve(__dirname, recovery ? '../recover.html' : '../flash.html')).href
const bin = process.argv[2]
if (!bin) throw Error('Usage: node tests/browser.cjs PATH_TO_DEVICE_TEST_BINARY')

function installMock() {
  const bus = new EventTarget()
  const device = new EventTarget()
  const control = window.fake = { fault: '', ops: [] }
  const usage = { usagePage: 0xff52, usage: 1 }
  Object.assign(device, {
    vendorId: 0x1209, productId: 0xc55d, collections: [usage], opened: false,
    async open() {
      if (control.fault === 'denied') throw new DOMException('Access denied.', 'NotAllowedError')
      this.opened = true
    },
    async close() { this.opened = false },
    async sendReport(id, frame) {
      if (id !== 0 || !this.opened || frame.length !== 32) throw Error('Bad HID transfer')
      control.ops.push(frame[3])
      if (control.fault === 'silence') return
      const reply = Uint8Array.from(await window.deviceExchange(Array.from(frame)))
      if ((control.fault === 'disconnect' && frame[3] === 4) ||
          (control.fault === 'interrupted' && frame[3] === 3)) {
        this.opened = false
        bus.dispatchEvent(Object.assign(new Event('disconnect'), { device }))
        return
      }
      const send = bytes => {
        const buf = new Uint8Array(34)
        buf.set(bytes, 1)
        this.dispatchEvent(Object.assign(new Event('inputreport'),
          { device, reportId: 0, data: new DataView(buf.buffer, 1, 32) }))
      }
      if (control.fault === 'badCrc' && frame[3] === 3) reply[30] ^= 1
      const stale = reply.slice()
      stale[4] ^= 1
      send(stale)
      send(reply)
    }
  })
  bus.requestDevice = async ({ filters: [f] }) => {
    if (f.usagePage !== 0xff52 || f.usage !== 1 ||
        device.vendorId !== f.vendorId || device.productId !== f.productId)
      throw Error('Wrong selector')
    if (control.fault === 'cancel') return []
    if (control.fault === 'multiple') return [device, device]
    device.collections = control.fault === 'keyboard' ? [{ usagePage: 1, usage: 6 }] : [usage]
    return [device]
  }
  Object.defineProperty(navigator, 'hid', { value: bus })
  Object.defineProperty(navigator, 'usb', { get() { throw Error('Unexpected WebUSB request') } })
}

async function test() {
  const browser = await chromium.launch({ channel: process.env.BROWSER_CHANNEL || undefined })
  const chip = spawn(path.resolve(bin), ['--pipe'], { stdio: ['pipe', 'pipe', 'inherit'] })
  const lines = createInterface({ input: chip.stdout })[Symbol.asyncIterator]()
  const errors = []
  const ops = []
  let freeze = false
  let elapsed = 0
  const t0 = Date.now()
  try {
    const probe = await browser.newPage()
    await probe.goto(html)
    const api = await probe.evaluate(() => ({
      secure: isSecureContext, select: typeof navigator.hid?.requestDevice,
      send: typeof globalThis.HIDDevice?.prototype.sendReport
    }))
    assert.deepEqual(api, { secure: true, select: 'function', send: 'function' })
    await probe.close()
    const page = await browser.newPage({ viewport: { width: 1366, height: 768 } })
    page.setDefaultTimeout(6500)
    page.on('pageerror', e => errors.push(e.message))
    page.on('request', r => { if (!r.url().startsWith('file:')) errors.push(r.url()) })
    page.on('console', msg => { if (msg.type() === 'error') errors.push(msg.text()) })
    await page.exposeFunction('deviceExchange', async bytes => {
      ops.push(bytes[3])
      chip.stdin.write((freeze ? 42 : Date.now() - t0 + elapsed) + ' ' + Buffer.from(bytes).toString('hex') + '\n')
      const { value } = await lines.next()
      assert.match(value, /^[0-9a-f]{64}$/)
      return [...Buffer.from(value, 'hex')]
    })
    await page.addInitScript(installMock)
    await page.goto(html)
    if (recovery) await page.click('#tabVerify')
    const click = id => page.locator('#' + id).click()
    const wait = state => page.waitForSelector('body[data-state="' + state + '"]')
    const text = id => page.locator('#' + id).textContent()
    const fault = value => page.evaluate(v => { fake.fault = v }, value)
    const disabled = async id => assert.ok(await page.locator('#' + id).isDisabled(), id)
    const install = async v => {
      await page.locator('#v' + v).check()
      await disabled('flash')
      await page.locator('#supply').check()
      await click('flash')
    }
    const success = async (v, slot) => {
      await page.waitForFunction(() => document.querySelector('#progress').value === 100)
      await wait('online')
      assert.equal(await text('slot'), slot)
      assert.equal(await text('version'), 'v' + v)
      assert.equal(await text('period'), (v === 1 ? '1000' : '250') + ' ms')
      assert.ok(Number(await text('beat')) > 0)
      assert.ok(!await page.isChecked('#supply'))
      await disabled('flash')
    }
    await disabled('flash')
    for (const problem of ['cancel', 'multiple', 'keyboard', 'denied', 'silence']) {
      await fault(problem)
      await click('connect')
      await wait(problem === 'cancel' ? 'offline' : 'error')
      await disabled('flash')
    }
    assert.equal(ops.length, 0)
    await fault('')
    await click('connect')
    await wait('online')
    assert.equal(await text('version'), '维护模式')
    await install(1)
    if (recovery) {
      await wait('busy')
      assert.ok(await page.isDisabled('#tabRecover'))
    }
    await success(1, 'A')
    await page.waitForFunction(() => Number(document.querySelector('#beat').textContent) >= 2)
    if (process.env.SCREENSHOTS)
      await page.screenshot({ path: path.join(process.env.SCREENSHOTS, 'online.png'), fullPage: true })
    await fault('badCrc')
    await install(2)
    await wait('error')
    assert.match(await text('status'), /校验/)
    assert.ok(ops.includes(5))
    await fault('')
    await click('connect')
    await wait('online')
    assert.equal(await text('version'), 'v1')
    await fault('interrupted')
    await install(2)
    await wait('error')
    await fault('')
    await click('connect')
    await wait('online')
    assert.match(await text('status'), /其他传输/)
    await page.locator('#supply').check()
    await disabled('flash')
    elapsed += 11000
    await page.waitForFunction(() => !document.querySelector('#flash').disabled)
    await page.locator('#supply').uncheck()
    await install(2)
    await success(2, 'B')
    await fault('disconnect')
    await install(1)
    await wait('error')
    assert.equal(await text('percent'), '0%')
    await disabled('flash')
    await fault('')
    await click('connect')
    await wait('online')
    assert.equal(await text('version'), 'v1')
    await install(2)
    await success(2, 'B')
    assert.match(await text('log'), /未重写/)
    await page.setViewportSize({ width: 390, height: 844 })
    await click('clear')
    assert.equal(await text('log'), '')
    assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
    if (process.env.SCREENSHOTS)
      await page.screenshot({ path: path.join(process.env.SCREENSHOTS, 'mobile.png'), fullPage: true })
    freeze = true
    await install(1)
    await wait('error')
    assert.match(await text('status'), /心跳/)
    assert.equal(await text('percent'), '0%')
    assert.ok(ops.filter(op => op === 4).length === 5)
    await page.close()
    const unsupported = await browser.newPage()
    await unsupported.addInitScript(() => Object.defineProperty(navigator, 'hid', { value: null }))
    await unsupported.goto(html)
    if (recovery) await unsupported.click('#tabVerify')
    assert.ok(await unsupported.isDisabled('#connect'))
    assert.match(await unsupported.textContent('#status'), /WebHID/)
    assert.deepEqual(errors, [])
    console.log('Offline ' + (process.env.BROWSER_CHANNEL || 'Chromium') + ' ' + browser.version() + ' ↔ native C updater passed, ' +
      ops.length + ' HID reports, no page errors or network requests')
  } finally {
    chip.stdin.end()
    await browser.close()
  }
}
test().catch(error => { console.error(error); process.exitCode = 1 })
