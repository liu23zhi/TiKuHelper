// Offline legacy handoff test. Browser APIs are replaced before any USB request.
const { chromium } = require('playwright')
const assert = require('node:assert/strict')
const { createHash } = require('node:crypto')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const { pathToFileURL } = require('node:url')

function mock(usbUnavailable = false) {
  const hid = new EventTarget()
  const usb = new EventTarget()
  const state = window.fake = { mode: '', reads: 0, writes: [], opens: 0, closes: 0, ispOpens: 0, seen: [] }
  const isp = {
    vendorId: 0x4348, productId: 0x55e0,
    open() { state.ispOpens++; throw Error('ISP must only be observed') }
  }
  const legacy = {
    vendorId: 0x1209, productId: 0xc55d, productName: 'CH55xduino', opened: false,
    async open() {
      if (state.mode === 'denied') throw new DOMException('Access denied', 'NotAllowedError')
      state.opens++
      this.opened = true
    },
    async close() { this.opened = false; state.closes++ },
    async receiveFeatureReport(...args) {
      if (!this.opened || args.length !== 1 || args[0] !== 0) throw Error('Incorrect read API')
      state.reads++
      if (state.mode === 'timeout') return new Promise(() => {})
      const data = new Uint8Array(13)
      data.set(new TextEncoder().encode('CH552ISP'), 3)
      if (state.mode === 'wrong') data[10] ^= 1
      if (state.mode === 'nonzero') data[2] = 1
      // All views start at a nonzero offset. The old report has no ID.
      if (state.mode === 'short') return new DataView(data.buffer, 2, 8)
      if (['prefix', 'nonzero'].includes(state.mode)) return new DataView(data.buffer, 2, 9)
      return new DataView(data.buffer, 3, 8)
    },
    async sendFeatureReport(id, payload) {
      if (!this.opened) throw Error('Unopened write')
      state.writes.push([id, ...payload])
      if (state.mode === 'race') {
        state.remove()
        state.appear()
        throw new DOMException('Device vanished', 'InvalidStateError')
      }
      if (state.mode === 'disconnect') {
        state.remove()
        throw new DOMException('Device vanished', 'InvalidStateError')
      }
      if (state.mode === 'poll') state.seen = [isp]
    }
  }
  state.remove = () => hid.dispatchEvent(Object.assign(new Event('disconnect'), { device: legacy }))
  state.appear = () => usb.dispatchEvent(Object.assign(new Event('connect'), { device: isp }))
  state.other = () => hid.dispatchEvent(Object.assign(new Event('disconnect'), { device: {} }))
  hid.requestDevice = async ({ filters }) => {
    if (filters.length !== 1 || filters[0].vendorId !== 0x1209 ||
        filters[0].productId !== 0xc55d || filters[0].usagePage) throw Error('Bad legacy filter')
    const c = { usagePage: 1, usage: 6, featureReports: [{ reportId: 0 }] }
    legacy.collections = [c]
    if (state.mode === 'hidden') c.featureReports = []
    if (state.mode === 'modern') legacy.collections = [{ usagePage: 0xff52, usage: 1 }]
    if (state.mode === 'cancel') return []
    if (state.mode === 'multiple') return [legacy, legacy]
    if (state.mode === 'foreign') return [{ ...legacy, productId: 0xdead }]
    return [legacy]
  }
  usb.getDevices = async () => state.seen
  usb.requestDevice = async ({ filters }) => {
    if (filters.map(f => f.vendorId).join() !== [0x4348, 0x1a86].join() ||
        filters.some(f => f.productId !== 0x55e0)) throw Error('Wrong ISP filter')
    if (state.mode === 'cancel') throw new DOMException('Cancelled', 'NotFoundError')
    if (state.mode === 'foreign') return { ...isp, productId: 0x9999 }
    return { ...isp, vendorId: 0x1a86 }
  }
  Object.defineProperties(navigator, {
    hid: { value: hid }, usb: { value: usbUnavailable ? undefined : usb }
  })
}

async function main() {
  const browser = await chromium.launch({ channel: process.env.BROWSER_CHANNEL || undefined })
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'ch552-standalone-'))
  const html = path.join(dir, 'recover.html')
  const hex = fs.readFileSync(path.resolve(__dirname, '../Ch552WebHid.hex'))
  const digest = createHash('sha256').update(hex).digest('hex')
  // Keep only the offline HTML in this directory. No sibling firmware assets.
  fs.copyFileSync(path.resolve(__dirname, '../recover.html'), html)
  const url = pathToFileURL(html).href
  const errors = []
  try {
    const page = await browser.newPage({ viewport: { width: 1366, height: 768 } })
    page.setDefaultTimeout(6000)
    page.on('pageerror', e => errors.push(e.message))
    page.on('request', r => { if (!r.url().startsWith('file:') && !r.url().startsWith('blob:')) errors.push(r.url()) })
    page.on('console', m => { if (m.type() === 'error') errors.push(m.text()) })
    await page.addInitScript(mock)
    const mode = v => page.evaluate(x => { fake.mode = x }, v)
    const click = id => page.click('#' + id)
    const text = id => page.textContent('#' + id)
    const wait = () => page.waitForFunction(() => !document.querySelector('#probeOld').disabled)
    const probe = async value => {
      await mode(value)
      await click('probeOld')
      await wait()
    }
    const send = async () => { await click('enterIsp'); await wait() }
    const writes = () => page.evaluate(() => fake.writes)
    const trigger = [0, ...Buffer.from('CH552ISP')]
    const screen = async name => {
      if (process.env.SCREENSHOTS) await page.screenshot({
        path: path.join(process.env.SCREENSHOTS, name + '.png'), fullPage: true
      })
    }
    await page.goto(url)
    await page.waitForFunction(() => !document.querySelector('#saveHex').disabled)
    assert.equal(await text('hexDigest'), digest)
    assert.ok(await page.isHidden('#workbench'))
    assert.ok(await page.isDisabled('#enterIsp'))
    await screen('recover')
    const [download] = await Promise.all([page.waitForEvent('download'), click('saveHex')])
    assert.equal(download.suggestedFilename(), 'Ch552WebHid.hex')
    assert.deepEqual(fs.readFileSync(await download.path()), hex)
    for (const problem of ['cancel', 'multiple', 'hidden', 'foreign', 'modern', 'denied',
                           'short', 'nonzero', 'wrong', 'timeout']) {
      await probe(problem)
      assert.ok(await page.isDisabled('#enterIsp'), problem)
      assert.notEqual(await text('oldState'), '签名匹配')
      if (problem === 'modern') assert.match(await text('rescueStatus'), /验证新固件/)
    }
    await probe('')
    await page.evaluate(() => fake.other())
    assert.ok(await page.isEnabled('#enterIsp'))
    await page.evaluate(() => fake.remove())
    assert.ok(await page.isDisabled('#enterIsp'))
    await probe('')
    await mode('wrong')
    await send()
    assert.match(await text('rescueStatus'), /签名/)
    await probe('')
    await page.evaluate(() => { fake.seen = [{ vendorId: 0x4348, productId: 0x55e0 }] })
    await send()
    assert.match(await text('rescueStatus'), /已有引导设备/)
    await page.evaluate(() => { fake.seen = [] })
    assert.deepEqual(await writes(), [])
    await probe('prefix')
    await send()
    assert.deepEqual(await writes(), [trigger])
    assert.ok(await page.isDisabled('#enterIsp'))
    await page.evaluate(() => fake.appear())
    assert.equal(await text('ispState'), '4348:55E0')
    await probe('race')
    await send()
    assert.equal(await text('ispState'), '4348:55E0')
    assert.equal(await text('oldState'), '已断开')
    await screen('handoff')
    await probe('disconnect')
    await send()
    assert.equal(await text('oldState'), '已断开')
    assert.doesNotMatch(await text('rescueStatus'), /已看到|恢复成功/)
    await mode('cancel')
    await click('checkIsp')
    await wait()
    assert.equal(await text('ispState'), '未确认')
    await mode('foreign')
    await click('checkIsp')
    await wait()
    assert.equal(await text('ispState'), '未确认')
    await mode('')
    await click('checkIsp')
    await wait()
    assert.equal(await text('ispState'), '1A86:55E0')
    await probe('poll')
    await send()
    await page.waitForFunction(() => document.querySelector('#ispState').textContent === '4348:55E0')
    assert.deepEqual(await writes(), Array(4).fill(trigger))
    const stats = await page.evaluate(() => [fake.opens, fake.closes, fake.ispOpens])
    assert.equal(stats[0], stats[1])
    assert.equal(stats[2], 0)
    await click('goVerify')
    assert.ok(await page.isHidden('#recovery') && await page.isVisible('#workbench'))
    await click('tabRecover')
    assert.ok(await page.isDisabled('#enterIsp') && await page.isVisible('#recovery'))
    for (const width of [1024, 900, 768, 390, 320]) {
      await page.setViewportSize({ width, height: 844 })
      assert.ok(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), 'width ' + width)
      if (width === 390) await screen('recover-mobile')
    }
    // The old HID handoff also works when the browser has no USB API at all.
    const noUsb = await browser.newPage()
    await noUsb.addInitScript(mock, true)
    await noUsb.goto(url)
    assert.ok(await noUsb.isDisabled('#checkIsp'))
    await noUsb.click('#probeOld')
    await noUsb.click('#enterIsp')
    await noUsb.waitForFunction(() => document.querySelector('#ispState').textContent === '待确认')
    assert.deepEqual(await noUsb.evaluate(() => fake.writes), [trigger])
    await noUsb.close()

    // A damaged embedded HEX must never produce a download.
    const original = fs.readFileSync(html, 'utf8')
    fs.writeFileSync(html, original.replace(hex.toString('ascii').slice(0, 17), ':10000000FFFFFFFF'))
    await page.reload()
    await page.waitForFunction(() => document.querySelector('#hexDigest').textContent === '无法校验')
    assert.ok(await page.isDisabled('#saveHex'))
    assert.deepEqual(errors, [])
    console.log((process.env.BROWSER_CHANNEL || 'Chromium') + ' ' + browser.version() +
      ' legacy recovery passed. Exact HEX, signatures, races, filters, cleanup and navigation verified.')
  } finally {
    await browser.close()
    fs.rmSync(dir, { recursive: true, force: true })
  }
}
main().catch(err => { console.error(err); process.exitCode = 1 })
