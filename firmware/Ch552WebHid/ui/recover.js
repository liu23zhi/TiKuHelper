'use strict'
;(() => {
  const $ = id => document.getElementById(id)
  function browserAPI(name) {
    try { return window.isSecureContext ? navigator[name] : null }
    catch { return null }
  }
  const hid = browserAPI('hid')
  // Optional enumeration only. Never open, claim or write an ISP device.
  const usb = browserAPI('usb')
  const old = { vendorId: 0x1209, productId: 0xc55d }
  const isp = [0x4348, 0x1a86].map(vendorId => ({ vendorId, productId: 0x55e0 }))
  const matches = (d, f) => d.vendorId === f.vendorId && d.productId === f.productId
  const isIsp = device => device && isp.some(f => matches(device, f))
  const signature = new TextEncoder().encode('CH552ISP')
  const fallback = '请按板卡说明用 BOOT 进入原厂 ISP。'
  let selected = null
  let busy = false
  let watch = null
  let observed = null

  function report(text, tone = 'info') {
    $('rescueStatus').textContent = text
    $('rescueStatus').dataset.tone = tone
    const item = document.createElement('li')
    item.textContent = new Date().toTimeString().slice(0, 8) + '  ' + text
    const log = $('rescueLog')
    log.append(item)
    if (log.children.length > 40) log.firstElementChild.remove()
    log.scrollTop = log.scrollHeight
  }

  function lock(value) {
    busy = value
    $('probeOld').disabled = busy || !hid?.requestDevice
    $('enterIsp').disabled = busy || !selected
    $('checkIsp').disabled = busy || !usb?.requestDevice
    $('tabVerify').disabled = $('goVerify').disabled = busy
  }

  function stopWatching() {
    clearTimeout(watch?.timer)
    watch = null
  }

  function showVerify(verify) {
    if (busy || verify === $('recovery').hidden) return
    // Do not leave a connection alive behind the other panel.
    if (['busy', 'connecting'].includes(document.body.dataset.state)) return
    if (document.body.dataset.state === 'online') $('connect').click()
    stopWatching()
    selected = observed = null
    $('oldState').textContent = '未检查'
    $('ispState').textContent = '未查看'
    $('workbench').hidden = !verify
    $('recovery').hidden = verify
    for (const tab of [$('tabRecover'), $('tabVerify')]) {
      const active = (tab.id === 'tabVerify') === verify
      tab.setAttribute('aria-selected', String(active))
      tab.dataset.selected = String(active)
      tab.tabIndex = active ? 0 : -1
    }
    if (!verify) report('请先准备好恢复固件和 WCHISPStudio，再检查旧设备。')
    lock(false)
    $(verify ? 'tabVerify' : 'tabRecover').focus({ preventScroll: true })
    window.scrollTo(0, 0)
  }

  $('tabRecover').onclick = () => showVerify(false)
  $('tabVerify').onclick = $('goVerify').onclick = () => showVerify(true)
  for (const tab of [$('tabRecover'), $('tabVerify')]) {
    tab.onkeydown = e => {
      if (!['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(e.key)) return
      e.preventDefault()
      showVerify(e.key === 'End' || (e.key !== 'Home' && tab === $('tabRecover')))
    }
  }
  new MutationObserver(() => {
    $('tabRecover').disabled = ['busy', 'connecting'].includes(document.body.dataset.state)
  }).observe(document.body, { attributes: true, attributeFilter: ['data-state'] })

  async function bounded(action, ms, message) {
    let timer
    try {
      return await Promise.race([
        action, new Promise((_, reject) => { timer = setTimeout(() => reject(new Error(message)), ms) })
      ])
    } finally { clearTimeout(timer) }
  }

  async function release(device) {
    if (device?.opened) await bounded(device.close(), 1000, '关闭超时').catch(() => {})
  }

  async function identify(device) {
    if (selected !== device) throw new Error('设备已断开，请重新检查。')
    if (!matches(device, old)) throw new Error('所选 HID 的设备标识不符。')
    const collections = device.collections || []
    if (collections.some(c => c.usagePage === 0xff52 && c.usage === 1))
      throw new Error('发现新版 WebHID 接口。请直接进入「验证新固件」连接并确认版本。')
    // The old vendor feature lives INSIDE a Generic Desktop / Keyboard collection.
    if (!collections.some(c => c.usagePage === 1 && c.usage === 6 &&
        c.featureReports?.some(f => f.reportId === 0)))
      throw new Error('未找到旧版键盘的无编号 Feature 报告。' + fallback)
    if (!device.opened) {
      const opening = device.open()
      try { await bounded(opening, 3000, '打开 HID 超时。' + fallback) }
      catch (e) {
        opening.then(() => release(device), () => {})
        throw e
      }
    }
    const raw = await bounded(device.receiveFeatureReport(0), 2500, '读取特征超时。' + fallback)
    const bytes = new Uint8Array(raw.buffer, raw.byteOffset, raw.byteLength)
    // Some Windows builds include the leading zero for an unnumbered report.
    const payload = bytes.length === 9 && !bytes[0] ? bytes.subarray(1) : bytes
    if (payload.length !== signature.length || !signature.every((v, i) => payload[i] === v))
      throw new Error('设备未返回完整的 CH552ISP 签名，已停止。' + fallback)
    if (selected !== device || !device.opened) throw new Error('设备已断开，请重新检查。')
  }

  function describe(error) {
    if (error.name === 'NotFoundError' || error.name === 'AbortError') return '未选择设备。'
    if (error.name === 'SecurityError') return '浏览器或系统策略限制访问。请用桌面 Chrome 或 Edge 打开本地文件或 HTTPS 页面。'
    if (error.name === 'Error') return error.message
    return '无法打开 HID 或读取特征，请关闭占用设备的程序。' + fallback
  }

  $('probeOld').onclick = async () => {
    if (busy) return
    stopWatching()
    selected = observed = null
    lock(true)
    $('oldState').textContent = '检查中'
    $('ispState').textContent = '未查看'
    let device
    try {
      const devices = await hid.requestDevice({ filters: [old] })
      if (!devices.length) throw new Error('未选择旧设备。若已在引导模式，可直接用 WCHISPStudio 识别。')
      if (devices.length !== 1) throw new Error('请只选择一个目标设备。')
      device = selected = devices[0]
      await identify(device)
      $('oldState').textContent = '签名匹配'
      report('已读到 CH552ISP。请准备好 WCHISPStudio，再点击进入 ISP。', 'ok')
    } catch (error) {
      selected = null
      $('oldState').textContent = '未确认'
      report(describe(error), 'warn')
    } finally {
      await release(device)
      lock(false)
    }
  }

  function found(device) {
    if (!isIsp(device)) return
    stopWatching()
    observed = device
    const id = device.vendorId === 0x4348 ? '4348:55E0' : '1A86:55E0'
    $('ispState').textContent = id
    report('已看到 ' + id + ' 引导设备。请立即用 WCHISPStudio 核对型号并写入 HEX。枚举结果不能证明已烧录。', 'ok')
  }

  async function pairedIsp() {
    if (!usb?.getDevices) return []
    try {
      const devices = await bounded(usb.getDevices(), 450, '枚举超时')
      return devices.filter(isIsp)
    } catch { return [] }
  }

  // Only paired USB devices may be visible. A missing event is inconclusive.
  async function observe(attempt) {
    const devices = await pairedIsp()
    if (watch !== attempt) return
    if (devices.length === 1) return found(devices[0])
    if (devices.length > 1) {
      stopWatching()
      $('ispState').textContent = '多台设备'
      report('发现多个引导设备，无法确认目标。请只保留一块待修复板。', 'warn')
    } else if (Date.now() < attempt.deadline && usb?.getDevices) {
      attempt.timer = setTimeout(() => observe(attempt), 250)
    } else {
      stopWatching()
      $('ispState').textContent = '待确认'
      report('网页未确认引导设备。请以 WCHISPStudio 的识别结果为准。若原厂工具也找不到，' + fallback, 'warn')
    }
  }

  $('enterIsp').onclick = async () => {
    if (busy || !selected) return
    lock(true)
    const device = selected
    let attempt
    try {
      // The user may have changed boards while preparing the HEX. Read again
      // on the very same HID handle immediately before the single trigger.
      if ((await pairedIsp()).length) throw new Error('已有引导设备在线，请核对目标板并只保留一台。')
      await identify(device)
      selected = null
      observed = null
      attempt = watch = { device, deadline: Date.now() + 5000 }
      $('ispState').textContent = '等待枚举'
      $('oldState').textContent = '请求中'
      await bounded(device.sendFeatureReport(0, signature), 2000, '请求超时')
      if (!attempt.disconnected) $('oldState').textContent = '已发请求'
      if (watch === attempt) report('引导请求已发送，请立即查看 WCHISPStudio。无需等待网页确认。')
    } catch (error) {
      selected = null
      if (!attempt) {
        $('oldState').textContent = '未确认'
        report(describe(error), 'warn')
      } else {
        if (!attempt.disconnected) $('oldState').textContent = '结果未知'
        if (watch === attempt)
          report('请求期间连接中断或未收到应答，设备可能已切换。先查看 WCHISPStudio，不要重复发送。', 'warn')
      }
    } finally {
      if (attempt && watch === attempt) void observe(attempt)
      await release(device)
      lock(false)
    }
  }

  hid?.addEventListener?.('disconnect', ({ device }) => {
    if (selected === device) {
      selected = null
      $('oldState').textContent = '已断开'
      report('刚才选择的 HID 已断开，原选择已失效。', 'warn')
      lock(busy)
    } else if (watch?.device === device) {
      watch.disconnected = true
      $('oldState').textContent = '已断开'
      report('旧 HID 已断开，请查看原厂工具是否出现 CH552。')
    }
  })

  usb?.addEventListener?.('connect', ({ device }) => {
    if (watch && isIsp(device)) found(device)
  })
  usb?.addEventListener?.('disconnect', ({ device }) => {
    if (observed !== device) return
    observed = null
    $('ispState').textContent = '已离线'
    report('引导设备已离线。请查看原厂工具的校验结果，正常启动后可验证新固件。')
  })

  $('checkIsp').onclick = async () => {
    if (busy) return
    lock(true)
    stopWatching()
    observed = null
    $('ispState').textContent = '待选择'
    try {
      const device = await usb.requestDevice({ filters: isp })
      if (!isIsp(device)) throw new Error('设备标识不符，无法确认引导设备。')
      selected = null
      found(device)
    } catch {
      $('ispState').textContent = '未确认'
      report('未选到引导设备。网页只查看 USB 枚举，可直接在 WCHISPStudio 中检查。', 'warn')
    } finally { lock(false) }
  }

  async function prepareHex() {
    const embedded = $('embeddedHex')
    const bytes = new TextEncoder().encode(embedded.textContent)
    $('saveHex').disabled = true
    try {
      const hash = new Uint8Array(await crypto.subtle.digest('SHA-256', bytes))
      const actual = Array.from(hash, b => b.toString(16).padStart(2, '0')).join('')
      if (actual !== embedded.dataset.sha256) throw new Error()
      $('hexDigest').textContent = actual
      $('saveHex').onclick = () => {
        const a = document.createElement('a')
        a.href = URL.createObjectURL(new Blob([bytes], { type: 'application/octet-stream' }))
        a.download = 'Ch552WebHid.hex'
        a.click()
        setTimeout(() => URL.revokeObjectURL(a.href), 30000)
        report('已请求保存 Ch552WebHid.hex。请在原厂工具中选择下载的文件。')
      }
      $('saveHex').disabled = false
    } catch {
      $('hexDigest').textContent = '无法校验'
      report('无法校验内置 HEX，已禁用下载。请用桌面 Chrome 或 Edge 重新打开完整的本地 HTML。', 'warn')
    }
  }

  window.addEventListener('pagehide', () => {
    stopWatching()
    selected = observed = null
    lock(false)
  })
  $('tabVerify').tabIndex = -1
  lock(false)
  if (!hid?.requestDevice)
    report('此环境缺少 WebHID。请用桌面 Chrome 或 Edge，或通过 BOOT 进入原厂 ISP。', 'warn')
  void prepareHex()
})()
