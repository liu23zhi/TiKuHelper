// Local Chromium -> packaged UI -> WebHID transport stand-in -> actual Boot0/Boot1 C.
// No device, local server, or outside network is used.
const assert = require('node:assert/strict')
const { spawn } = require('node:child_process')
const fs = require('node:fs')
const path = require('node:path')
const { createInterface } = require('node:readline')
const { pathToFileURL } = require('node:url')
const { chromium } = require('playwright')

const root = path.resolve(__dirname, '..')
const binary = path.resolve(process.argv.slice(2).find(arg => !arg.startsWith('--')) || path.join(root, 'build/v2_device'))
const html = process.argv.includes('--recovery') ? 'recover.html' : 'flash.html'
const image = fs.readFileSync(path.join(root, 'system.bin'))
const recovery = fs.readFileSync(path.join(root, 'recovery.json'))
const manifest = JSON.parse(recovery).manifest

function installBus() {
  const bus = new EventTarget(), device = new EventTarget()
  const test = window.fixture = { fault: '', swapped: false }
  Object.assign(device, {
    vendorId: 0x1209, productId: 0xc55d, productName: 'CH552 Recovery', opened: false,
    collections: [{ usagePage: 0xff52, usage: 2 }],
    async open() {
      if (test.fault === 'denied') throw new DOMException('Permission denied', 'NotAllowedError')
      this.opened = true
    },
    async close() { this.opened = false },
    async sendReport(reportId, data) {
      const frame = new Uint8Array(data.buffer || data, data.byteOffset || 0, data.byteLength)
      if (!this.opened || reportId !== 0 || frame.length !== 32) throw Error('Unexpected HID report')
      if (test.fault === 'lost-request' && frame[3] === 7) {
        test.fault = ''
        this.opened = false
        bus.dispatchEvent(Object.assign(new Event('disconnect'), { device }))
        return
      }
      const out = await window.deviceExchange([...frame], test.swapped, test.fault)
      const drop = test.fault === 'drop-confirm' && frame[3] === 7
      if (drop || (test.fault === 'detach' && frame[3] === 5)) {
        // The device has already committed before this transport interruption.
        if (drop) test.fault = 'stale-tx'
        this.opened = false
        bus.dispatchEvent(Object.assign(new Event('disconnect'), { device }))
        return
      }
      if (test.fault === 'swap' && frame[3] === 6 && frame[6] === 1) test.swapped = true
      // A nonzero view offset catches decoders that accidentally parse the entire backing array.
      const bytes = new Uint8Array(36)
      bytes.set(out, 2)
      this.dispatchEvent(Object.assign(new Event('inputreport'),
        { device, reportId: 0, data: new DataView(bytes.buffer, 2, 32) }))
    },
  })
  bus.requestDevice = async ({ filters }) => {
    if (!filters.some(f => f.vendorId === device.vendorId && f.productId === device.productId &&
      f.usagePage === 0xff52 && f.usage === 2)) throw Error('Missing v2 device filter')
    if (test.fault === 'multiple') return [device, { ...device }]
    if (test.fault === 'legacy') return [{ ...device, collections: [{ usagePage: 0xff52, usage: 1 }] }]
    return test.fault === 'cancel' ? [] : [device]
  }
  bus.getDevices = async () => test.fault === 'ambiguous' ? [device, { ...device }] : [device]
  Object.defineProperty(navigator, 'hid', { value: bus })
  Object.defineProperty(navigator, 'usb', { get() { throw Error('Unexpected WebUSB call') } })
}

// Fault injection on INFO only. Exercise the identity check, not a malformed CRC.
function changeIdentity(reply, offset) {
  reply[offset] ^= 0x80
  let crc = 0xffff
  for (const byte of reply.subarray(0, 30)) {
    crc ^= byte << 8
    for (let n = 0; n < 8; n++) crc = (crc & 0x8000 ? (crc << 1) ^ 0x1021 : crc << 1) & 0xffff
  }
  reply.writeUInt16LE(crc, 30)
}

async function test() {
  assert.ok(fs.existsSync(binary), 'build the v2_device test executable first')
  const browser = await chromium.launch({ headless: true, executablePath: process.env.CHROMIUM_PATH })
  const chip = spawn(binary, ['--pipe'], { stdio: ['pipe', 'pipe', 'inherit'] })
  const output = createInterface({ input: chip.stdout })[Symbol.asyncIterator]()
  const errors = [], trace = []
  const count = (op, obj) => trace.filter(r => r.op === op && (obj === undefined || obj === r.obj)).length
  async function command(line) {
    chip.stdin.write(line + '\n')
    const result = await output.next()
    assert.equal(result.done, false, 'device simulator exited early')
    return result.value
  }
  const page = await browser.newPage({ viewport: { width: 1280, height: 880 } })
  page.setDefaultTimeout(15000)
  page.on('pageerror', error => errors.push(error.message))
  page.on('request', req => { if (!req.url().startsWith('file:')) errors.push(req.url()) })
  await page.exposeFunction('deviceExchange', async (data, swapped, fault) => {
    const frame = Buffer.from(data)
    const answer = await command(frame.toString('hex'))
    assert.match(answer, /^[a-f0-9]{64}$/)
    const reply = Buffer.from(answer, 'hex')
    if (frame[3] === 1) {
      if (swapped) changeIdentity(reply, 12)
      else if (fault === 'stale-tx') changeIdentity(reply, 10)
    }
    trace.push({ op: frame[3], obj: frame[6], role: reply[7] & 3, status: reply[6], swapped, fault,
      tx: frame.readUInt16LE(10), data: frame.subarray(12, 12 + frame[7]) })
    return [...reply]
  })
  await page.addInitScript(installBus)
  const $ = id => page.locator('#' + id)
  const click = id => $(id).click()
  const fault = value => page.evaluate(v => { window.fixture.fault = v }, value)
  const state = value => page.waitForSelector('body[data-state="' + value + '"]')
  const ready = id => page.waitForSelector('#' + id + ':enabled')
  const approve = async () => {
    assert.ok(await $('install').isDisabled())
    await $('single').check()
    assert.ok(await $('install').isDisabled())
    await $('supply').check()
    await click('install')
  }
  const writeSetting = async button => {
    await click(button)
    assert.ok(await $('commitSettings').isDisabled())
    await $('settingsSupply').check()
    await click('commitSettings')
    await ready('refresh')
  }
  try {
    await page.goto(pathToFileURL(path.join(root, html)).href)
    assert.equal(await $('repairPanel').isVisible(), html === 'recover.html')
    for (const reason of ['cancel', 'denied', 'multiple', 'legacy']) {
      await fault(reason); await click('connect'); await ready('connect')
      assert.equal(await $('feedback').getAttribute('data-tone'), 'error', reason)
      assert.equal(trace.length, 0, 'no device traffic without one authorized v2 device')
    }
    await fault('')
    await click('connect')
    await state('recovery')
    await click('update')
    assert.equal(await $('hash').textContent(), manifest.sha256)
    const file = page.waitForEvent('download')
    await click('savePackage')
    assert.deepEqual(JSON.parse(fs.readFileSync(await (await file).path())), JSON.parse(recovery))
    const bad = JSON.parse(recovery)
    bad.image = (bad.image[0] === 'A' ? 'B' : 'A') + bad.image.slice(1)
    await $('packageFile').setInputFiles({ name: 'wrong.json', mimeType: 'application/json', buffer: Buffer.from(JSON.stringify(bad)) })
    await $('builtIn').waitFor()
    assert.ok(await $('install').isDisabled())
    await $('packageFile').setInputFiles(path.join(root, 'recovery.json'))
    await $('builtIn').waitFor({ state: 'hidden' })
    assert.equal(count(4), 0, 'package selection never starts programming')

    await fault('detach')
    await approve()
    await state('offline')
    assert.equal(count(5), 1)
    assert.equal(count(6), 0)
    assert.equal(await command('reset'), 'ok')
    await fault('')
    await click('connect')
    await state('recovery')
    await click('update')
    const start = trace.length
    await fault('swap')
    await approve()
    await page.waitForFunction(() => window.fixture.swapped)
    await state('pending')
    await ready('connect')
    const sent = trace.slice(start).filter(r => r.op === 5 && r.obj === 1)
    assert.deepEqual(Buffer.concat(sent.map(r => r.data)), image)
    assert.equal(count(6, 1), 1)
    assert.equal(count(7), 0, 'a different UID must never receive CONFIRM')
    assert.ok(trace.some(r => r.swapped && r.op === 1 && r.role === 1))
    assert.ok(!trace.some(r => r.swapped && [4, 5, 6, 7, 11].includes(r.op)))
    await click('connect')
    await ready('connect')
    assert.equal(count(7), 0, 'explicit reauthorization cannot confirm a different UID')
    await page.evaluate(() => { window.fixture.swapped = false; window.fixture.fault = 'stale-tx' })
    await click('connect')
    await ready('connect')
    assert.ok(trace.some(r => r.fault === 'stale-tx' && r.op === 1 && r.role === 1))
    assert.equal(count(7), 0, 'the correct UID with a stale transaction must not be confirmed')
    // A lost request must allow an explicit retry only after re-reading the same trial.
    await fault('lost-request')
    await click('connect')
    await ready('connect')
    await state('pending')
    assert.equal(count(7), 0, 'never confirm again before the user chooses the device')
    assert.match(await $('status').textContent(), /仍在试运行/)
    // Exercise both complete handshakes: ordinary ACK on recovery, lost ACK on flash.
    const lostAck = html === 'flash.html'
    await fault(lostAck ? 'drop-confirm' : '')
    await click('connect')
    if (lostAck) {
      await ready('connect')
      await state('pending')
      assert.equal(count(7), 1)
      assert.ok(trace.some(r => r.fault === 'stale-tx' && r.op === 1 && r.role === 2))
      assert.equal(await $('feedback').getAttribute('data-tone'), 'error')
      const checkpoint = trace.length
      await fault('')
      await click('connect')
      await state('normal')
      assert.ok(trace.slice(checkpoint).every(r => [1, 8].includes(r.op)), 'after a lost ACK only query the committed state')
    }
    await state('normal')
    await ready('refresh')
    assert.equal(count(7), 1)
    assert.equal(trace.find(r => r.op === 7).tx, trace.slice(start).find(r => r.op === 4).tx)
    assert.ok(trace.some(r => r.op === 1 && r.role === 2))
    assert.equal(await $('versions').textContent(), 'v' + manifest.boot1 + ' / v' + manifest.app)
    await click('update')
    assert.ok(await $('install').isDisabled())
    await click('update')

    await page.locator('#settings summary').click()
    const note = '中'.repeat(848)
    const name = '测'.repeat(30) + '💻'
    await $('config').fill(note + '!')
    assert.ok(await $('saveConfig').isDisabled(), 'reject 2545 bytes')
    await $('config').fill(note)
    await writeSetting('saveConfig')
    assert.equal(await $('currentConfig').textContent(), note)
    await $('name').fill(name + '!')
    assert.ok(await $('saveName').isDisabled(), 'reject 33 UTF-16 units')
    await $('name').fill(name)
    await writeSetting('saveName')
    await page.waitForFunction(n => document.querySelector('#currentName').textContent === n, name)
    assert.equal(count(6, 2), 1)
    assert.equal(count(6, 3), 1)
    assert.ok(count(8, 2) > 0 && count(8, 3) > 0)
    await click('disconnect')
    assert.equal(await command('reset'), 'ok')
    assert.equal(await command('tick ' + (manifest.windowMs / 10 + 100)), 'ok')
    await click('connect'); await state('normal'); await ready('refresh')
    assert.equal(await $('currentName').textContent(), name)
    assert.equal(await $('currentConfig').textContent(), note)
    assert.equal(await $('beat').textContent(), '4')
    const beforeRepair = count(2)
    await fault('ambiguous')
    await click('repair')
    await click('recover')
    await state('pending')
    await ready('connect')
    assert.equal(count(2), beforeRepair, 'multiple devices must not trigger automatic selection')
    await fault('')
    await click('connect')
    await state('recovery')
    await ready('start')
    assert.ok(await $('install').isDisabled())
    await click('start')
    await state('normal')
    await ready('refresh')
    assert.equal(await $('currentConfig').textContent(), note)
    assert.equal(await $('currentName').textContent(), name)
    assert.equal(count(3), 1, 'request maintenance without changing the application')
    assert.equal(count(10), 1, 'resume an already confirmed application')
    // A full reset exposes Boot0 independently, even with a healthy committed application.
    await click('disconnect')
    assert.equal(await command('reset'), 'ok')
    if (!await $('repairPanel').isVisible()) await click('repair')
    await click('recover')
    await state('recovery')
    assert.equal(await command('tick ' + (manifest.windowMs / 10 + 100)), 'ok')
    await click('refresh')
    await ready('refresh')
    assert.equal(await page.locator('body').getAttribute('data-state'), 'recovery')
    assert.equal(count(3), 1, 'Boot0 remains available without an application ENTER request')
    await click('start'); await state('normal')
    assert.equal(count(6, 1), 1, 'no repeat system write')
    for (const width of [320, 390, 768, 1280]) {
      await page.setViewportSize({ width, height: 800 })
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth), 0)
    }
    assert.deepEqual(errors, [])
    console.log(html, 'Chromium + host C verified', sent.length, 'system frames, trial, settings and restart')
  } finally {
    await browser.close()
    chip.stdin.end()
  }
}

test().catch(error => { console.error(error); process.exitCode = 1 })
