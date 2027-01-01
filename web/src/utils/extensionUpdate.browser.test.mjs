import test from 'node:test'
import assert from 'node:assert/strict'
import { createRequire } from 'node:module'
import path from 'node:path'
import { startExtensionUpdateFixture } from '../../scripts/extension-update-fixture.mjs'

test('extension update UI saves validated settings, refreshes once, retains failed cache and fits mobile', {
  skip: !process.env.TIKU_BROWSER_MODULE_ROOT,
  timeout: 90_000,
}, async () => {
  const require = createRequire(path.join(path.resolve(process.env.TIKU_BROWSER_MODULE_ROOT), 'package.json'))
  const puppeteer = require('puppeteer')
  const fixture = await startExtensionUpdateFixture()
  let browser
  try {
    browser = await puppeteer.launch({ headless: true, args: ['--no-sandbox', '--disable-gpu'] })
    const page = await browser.newPage(), errors = []
    page.on('pageerror', error => errors.push(error.message))
    await page.setViewport({ width: 1440, height: 1100 })
    await page.goto(fixture.url, { waitUntil: 'networkidle0' })
    await page.waitForSelector('#extension-edge-id')
    assert.deepEqual(await page.$eval('#extension-interval', element => element.value), '10')
    assert.match(await page.$eval('.interval-unit-select .ant-select-selection-item', element => element.textContent), /天/)
    assert.equal(await page.$eval('#extension-edge-id', element => element.value), 'lcmeenlnjihhjcjoakekikoaldigonac')
    const button = async text => {
      const handle = await page.evaluateHandle(value => Array.from(document.querySelectorAll('button')).find(element => element.textContent.trim() === value), text)
      assert.ok(handle.asElement(), `button ${text} exists`)
      return handle.asElement()
    }
    assert.equal(await (await button('保存配置')).evaluate(element => element.disabled), true)
    assert.equal(await page.$eval('button[aria-label="检查 Google Chrome 更新"]', element => element.disabled), true)
    await page.click('.interval-unit-select')
    await page.evaluate(() => Array.from(document.querySelectorAll('.ant-select-item-option')).find(element => element.textContent.trim() === '周').click())
    await page.$eval('#extension-interval', element => element.focus())
    await page.keyboard.down('Control'); await page.keyboard.press('A'); await page.keyboard.up('Control'); await page.keyboard.type('2'); await page.keyboard.press('Tab')
    await page.click('#extension-auto-update')
    assert.equal(await page.$eval('button[aria-label="检查 Microsoft Edge 更新"]', element => element.disabled), true, 'dirty settings cannot check an old source')
    await (await button('保存配置')).click()
    await page.waitForFunction(() => document.body.textContent.includes('扩展更新配置已保存'))
    const saves = fixture.requests.filter(request => request.method === 'PUT')
    assert.deepEqual(saves.map(request => request.body), [{ autoUpdate: false, intervalMinutes: 20160, edgeId: 'lcmeenlnjihhjcjoakekikoaldigonac', chromeId: '' }])
    await page.click('button[aria-label="检查 Microsoft Edge 更新"]')
    await page.waitForFunction(() => document.querySelector('.release-details').textContent.includes('1.2.4'))
    fixture.setRefreshFailure(true)
    await page.click('button[aria-label="检查 Microsoft Edge 更新"]')
    await page.waitForFunction(() => document.body.textContent.includes('检查更新失败，已有缓存保留'))
    assert.match(await page.$eval('.release-details', element => element.textContent), /1\.2\.4/)
    assert.doesNotMatch(await page.$eval('body', element => element.textContent), /private|secret\.key/)
    assert.equal(fixture.requests.filter(request => request.url.endsWith('/refresh')).length, 2, 'each manual check sends one POST even on failure')
    assert.equal(await page.$eval('[data-edge-native]', node => node.textContent), '不支持')
    const testReads = () => fixture.requests.filter(request => request.url === '/api/admin/extension-test')
    assert.equal(testReads().length, 0, 'the closed panel never requests package state')
    // The collapsed admin rail shows group icons. Its leaf links are in a popup.
    await page.setViewport({ width: 820, height: 1024 })
    const collapsed = '.layout-sider--collapsed .ant-menu-inline-collapsed'
    const selectedGroup = collapsed + ' [data-menu-group="client"].ant-menu-submenu-selected > .ant-menu-submenu-title'
    await page.waitForSelector(selectedGroup, { visible: true })
    await page.waitForFunction(selector => {
      const nav = document.querySelector(selector)
      const items = Array.from(nav.querySelectorAll('.ant-menu-submenu-title'))
      return items.length > 0 && items.every(item => {
        const row = item.getBoundingClientRect()
        const icon = item.querySelector('.ant-menu-item-icon')?.getBoundingClientRect()
        return icon?.width > 0 && Math.abs((row.left + row.right - icon.left - icon.right) / 2) < 1
      })
    }, { timeout: 5000 }, collapsed)
    await page.hover(selectedGroup)
    const selectedLink = '.ant-menu-submenu-popup .ant-menu-item-selected a[href="/extension-updates"]'
    await page.waitForSelector(selectedLink, { visible: true })
    assert.equal(await page.$eval(selectedLink, link => link.tabIndex === 0 && !link.closest('[aria-hidden="true"]')), true)
    await page.focus(selectedLink)
    assert.equal(await page.$eval(selectedLink, link => link === document.activeElement && link.pathname === '/extension-updates'), true)
    await page.setViewport({ width: 320, height: 732 })
    await page.waitForSelector('.mobile-menu-button', { visible: true })
    await page.evaluate(() => window.scrollTo(0, 0))
    const entry = '[data-test-read]'
    assert.equal(await page.$eval(entry, el => el.getBoundingClientRect().bottom <= innerHeight), true)
    await page.focus(entry)
    await page.keyboard.press('Enter')
    await page.waitForSelector('[data-test-sha256]', { visible: true })
    assert.equal(await page.$eval(entry, el => document.activeElement === el), true)
    assert.equal(await page.$eval('[data-test-native]', node => node.textContent), '支持')
    assert.equal(await page.$eval('[data-test-sha256]', node => node.textContent), 'c'.repeat(64))
    await page.keyboard.press('Space')
    await page.waitForSelector('[data-test-sha256]', { hidden: true })
    assert.equal(await page.$eval(entry, el => el.getAttribute('aria-expanded')), 'false')
    assert.deepEqual(testReads().map(item => item.method), ['GET'])
    await page.keyboard.press('Enter')
    await page.waitForSelector('[data-test-sha256]', { visible: true })
    await page.keyboard.press('Tab')
    assert.equal(await page.$eval('[data-test-refresh]', el => el === document.activeElement), true)
    assert.equal(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), true)
    await page.setViewport({ width: 390, height: 844 })
    await page.waitForSelector('.mobile-menu-button', { visible: true })
    await page.screenshot({ path: process.env.TIKU_EXTENSION_SCREENSHOT || path.join(process.env.TEMP || '.', 'tiku-extension-mobile.png'), fullPage: true })
    const layout = await page.$eval('.extension-updates-page', element => ({ width: element.clientWidth, scroll: element.scrollWidth }))
    assert.ok(layout.scroll <= layout.width + 1, `mobile content must fit ${JSON.stringify(layout)}`)
    assert.deepEqual(errors, [])
  } finally {
    if (browser) await browser.close()
    await fixture.close()
  }
})

test('extension update UI locks environment fields and preserves their database fallback when saving', {
  skip: !process.env.TIKU_BROWSER_MODULE_ROOT,
  timeout: 90_000,
}, async () => {
  const require = createRequire(path.join(path.resolve(process.env.TIKU_BROWSER_MODULE_ROOT), 'package.json'))
  const puppeteer = require('puppeteer')
  const databaseConfig = { autoUpdate: true, intervalMinutes: 360, chromeId: 'b'.repeat(32) }
  const fixture = await startExtensionUpdateFixture({ databaseConfig, environment: { autoUpdate: false, intervalMinutes: 30, chromeId: '' } })
  let browser
  try {
    browser = await puppeteer.launch({ headless: true, args: ['--no-sandbox', '--disable-gpu'] })
    const page = await browser.newPage(), errors = []
    page.on('pageerror', error => errors.push(error.message))
    await page.goto(fixture.url, { waitUntil: 'networkidle0' })
    await page.waitForSelector('#extension-edge-id')
    assert.deepEqual(await page.$eval('#extension-auto-update', element => ({ disabled: element.disabled, checked: element.getAttribute('aria-checked') })), { disabled: true, checked: 'false' })
    assert.deepEqual(await page.$eval('#extension-interval', element => ({ disabled: element.disabled, value: element.value })), { disabled: true, value: '30' })
    assert.deepEqual(await page.$eval('.interval-unit-select', element => ({ disabled: element.classList.contains('ant-select-disabled'), value: element.querySelector('.ant-select-selection-item').textContent.trim() })), { disabled: true, value: '分钟' })
    assert.deepEqual(await page.$eval('#extension-chrome-id', element => ({ disabled: element.disabled, value: element.value })), { disabled: true, value: '' })
    assert.equal(await page.$eval('#extension-edge-id', element => element.disabled), false)
    assert.match(await page.$eval('body', element => element.textContent), /由环境变量 EXTENSION_CHROME_ID 控制/)
    await page.focus('#extension-edge-id')
    await page.keyboard.down('Control'); await page.keyboard.press('A'); await page.keyboard.up('Control'); await page.keyboard.type('c'.repeat(32)); await page.keyboard.press('Tab')
    await page.evaluate(() => Array.from(document.querySelectorAll('button')).find(element => element.textContent.trim() === '保存配置').click())
    await page.waitForFunction(() => document.body.textContent.includes('扩展更新配置已保存'))
    assert.deepEqual(fixture.requests.filter(request => request.method === 'PUT').map(request => request.body), [{ ...databaseConfig, edgeId: 'c'.repeat(32) }])
    await page.reload({ waitUntil: 'networkidle0' })
    await page.waitForSelector('#extension-edge-id')
    assert.equal(await page.$eval('#extension-edge-id', element => element.value), 'c'.repeat(32))
    assert.equal(await page.$eval('#extension-interval', element => element.value), '30')
    assert.equal(await page.$eval('.interval-unit-select .ant-select-selection-item', element => element.textContent.trim()), '分钟')
    assert.equal(await page.$eval('#extension-chrome-id', element => element.value), '')
    assert.equal(await page.$eval('button[aria-label="检查 Google Chrome 更新"]', element => element.disabled), true)
    assert.deepEqual(errors, [])
  } finally {
    if (browser) await browser.close()
    await fixture.close()
  }
})
