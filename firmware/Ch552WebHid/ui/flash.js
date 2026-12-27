'use strict'
;(() => {
  const images = /*__IMAGES__*/{}
  const [INFO, BEGIN, DATA, COMMIT, CANCEL] = [1, 2, 3, 4, 5]
  const filter = { vendorId: 0x1209, productId: 0xc55d, usagePage: 0xff52, usage: 1 }
  const messages = [
    '', '设备拒绝了损坏的报告', '不支持该应用版本', '另一个写入会话尚未结束，请等待 10 秒',
    '传输顺序错误或会话已超时', '应用内容与固件不匹配', '芯片写入或读回校验失败',
    '尚未确认芯片使用 5 V 供电', '芯片型号不符', '当前已运行此版本'
  ]
  const $ = id => document.getElementById(id)
  const target = () => $('v1').checked ? 1 : 2
  const wait = ms => new Promise(resolve => setTimeout(resolve, ms))
  const random16 = () => crypto.getRandomValues(new Uint16Array(1))[0] || 1
  let current = null
  let sequence = random16()
  let pulseTimer

  function log(text) {
    const li = document.createElement('li')
    li.textContent = new Date().toTimeString().slice(0, 8) + '  ' + text
    const list = $('log')
    list.append(li)
    if (list.children.length > 60) list.firstElementChild.remove()
    list.scrollTop = list.scrollHeight
  }

  function progress(value, text) {
    $('status').textContent = text
    $('progress').value = value
    $('percent').textContent = value + '%'
  }

  function controls() {
    const state = document.body.dataset.state
    const busy = state === 'busy'
    const ready = state === 'online'
    const same = current?.info?.version === target()
    $('connect').disabled = busy || state === 'connecting'
    $('connect').textContent = ready || busy ? '断开连接' : state === 'connecting' ? '正在连接…' :
      state === 'error' ? '重新连接' : '连接设备'
    $('supply').disabled = !ready
    $('v1').disabled = $('v2').disabled = busy
    $('flash').disabled = !ready || same || Boolean(current?.info?.target) || !$('supply').checked
    $('flash').textContent = busy ? '正在烧录…' : same ? '已是当前版本' : '烧录 v' + target()
  }

  function state(value) {
    document.body.dataset.state = value
    $('connection').textContent = {
      offline: '未连接', connecting: '连接中', online: '已连接', busy: '烧录中', error: '连接已关闭'
    }[value]
    controls()
  }

  function readings(session, info) {
    if (current !== session) return
    const last = session.info
    session.info = info
    $('version').textContent = info.version ? 'v' + info.version : '维护模式'
    $('slot').textContent = ['—', 'A', 'B'][info.slot]
    $('beat').textContent = info.version ? String(info.beats) : '—'
    $('period').textContent = info.version ? info.period + ' ms' : '—'
    if (last?.version === info.version && last.beats !== info.beats) {
      clearTimeout(pulseTimer)
      $('pulse').classList.add('tick')
      pulseTimer = setTimeout(() => $('pulse').classList.remove('tick'), 125)
    }
    controls()
  }

  function close(session, reason, failed = true) {
    if (session !== current) return
    current = null
    clearTimeout(session.timer)
    session.cancel?.(new Error(reason))
    const device = session.device
    if (device?.opened) device.close().catch(() => {})
    $('supply').checked = false
    for (const key of ['version', 'slot', 'beat', 'period']) $(key).textContent = '—'
    $('pulse').classList.remove('tick')
    state(failed ? 'error' : 'offline')
    progress(0, reason)
    log(reason)
  }

  function crc16(bytes) {
    let crc = 0xffff
    for (const byte of bytes) {
      crc ^= byte << 8
      for (let i = 0; i < 8; ++i)
        crc = ((crc << 1) ^ ((crc & 0x8000) ? 0x1021 : 0)) & 0xffff
    }
    return crc
  }

  function decode(bytes) {
    const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength)
    const word = offset => view.getUint16(offset, true)
    if (bytes[0] !== 85 || bytes[1] !== 82 || bytes[2] !== 1 ||
        word(30) !== crc16(bytes.subarray(0, 30))) throw new Error('应答格式或校验错误')
    if (bytes[6]) throw new Error(messages[bytes[6]] || '设备拒绝了请求')
    if (bytes[23] !== 0x52 || word(26) !== images[1].crc || word(28) !== images[2].crc)
      throw new Error('设备或应用目录不匹配，请使用同一套 HEX 和 HTML')
    const version = bytes[7]
    const slot = bytes[8]
    const period = word(18)
    if (version > 2 || slot > 2 || bytes[9] > 2 || Boolean(version) !== Boolean(slot) ||
        period !== [0, 1000, 250][version] || word(20) !== (images[version]?.crc || 0) ||
        word(24) !== (images[version]?.data.length || 0)) throw new Error('设备运行信息与镜像不符')
    return { version, slot, period, target: bytes[9], received: word(10),
      generation: word(12), beats: view.getUint32(14, true), words: bytes[22] }
  }

  // One in-flight command per device. Install the listener before sending to catch fast replies.
  function exchange(session, op, version = 0, token = 0, offset = 0, data = []) {
    if (current !== session || !session.device.opened) return Promise.reject(new Error('设备已断开'))
    if (session.cancel) return Promise.reject(new Error('设备正忙'))
    const device = session.device
    const frame = new Uint8Array(32)
    const view = new DataView(frame.buffer)
    const put = (at, value) => view.setUint16(at, value, true)
    frame.set([85, 82, 1, op])
    put(4, ++sequence)
    frame[6] = version
    frame[7] = op === BEGIN ? 5 : data.length
    put(8, offset)
    put(10, token)
    frame.set(data, 12)
    if (op === BEGIN) put(28, images[version].crc)
    put(30, crc16(frame.subarray(0, 30)))
    return new Promise((resolve, reject) => {
      function finish(err, value) {
        if (session.cancel !== finish) return
        clearTimeout(timeout)
        session.cancel = null
        device.removeEventListener('inputreport', receive)
        if (err) reject(err)
        else resolve(value)
      }
      function receive(e) {
        if (e.reportId !== 0 || e.data.byteLength !== 32) return
        const bytes = new Uint8Array(e.data.buffer, e.data.byteOffset, e.data.byteLength)
        if (bytes[3] !== (op | 128) || bytes[4] !== frame[4] || bytes[5] !== frame[5]) return
        try { finish(null, decode(bytes)) } catch (err) { finish(err) }
      }
      session.cancel = finish
      const timeout = setTimeout(() => finish(new Error('应答超时，请重新连接并核对设备版本')),
        op === COMMIT ? 8000 : 2000)
      device.addEventListener('inputreport', receive)
      device.sendReport(0, frame).catch(() => finish(new Error('HID 发送失败，请检查连接和设备占用')))
    })
  }

  function poll(session) {
    if (current !== session || session.busy) return
    session.timer = setTimeout(async () => {
      if (current !== session || session.busy) return
      try {
        session.poll = exchange(session, INFO)
        const info = await session.poll
        if (current !== session) return
        if (!session.busy && session.info.target !== info.target) {
          progress(0, info.target ? '设备有其他传输，请等待会话结束。' : '设备已就绪。')
        }
        readings(session, info)
        poll(session)
      } catch (err) { close(session, err.message) }
      finally { session.poll = null }
    }, 160)
  }

  async function connect() {
    if (current) return close(current, '已断开连接。', false)
    const session = {}
    current = session
    state('connecting')
    progress(0, '请选择 CH552 WebHID 设备。')
    try {
      const devices = await navigator.hid.requestDevice({ filters: [filter] })
      if (current !== session) return
      if (!devices.length) return close(session, '未选择设备。', false)
      const [device] = devices
      if (devices.length !== 1 || device.vendorId !== filter.vendorId ||
          device.productId !== filter.productId || !device.collections.some(
            c => c.usagePage === filter.usagePage && c.usage === filter.usage))
        throw new Error('请选择一个已安装配套固件的 CH552 WebHID 设备')
      session.device = device
      if (!device.opened) await device.open()
      if (current !== session) return device.close().catch(() => {})
      const info = await exchange(session, INFO)
      if (current !== session) return
      readings(session, info)
      state('online')
      const label = info.target ? '设备有其他传输，闲置 10 秒后可重试' :
        info.version ? '设备正在运行 v' + info.version : '已进入维护模式，可以安装首个应用'
      progress(0, label + '。')
      log('已连接 CH552 WebHID。' + label + '。')
      poll(session)
    } catch (err) {
      if (err.name === 'NotFoundError') close(session, '未选择设备。', false)
      else close(session, err.name === 'Error' ? err.message : '无法打开 HID，请关闭占用设备的程序并检查首刷固件。')
    }
  }

  async function flash() {
    const session = current
    const id = target()
    if (!session?.info || session.info.target || session.busy ||
        !$('supply').checked || session.info.version === id) return
    session.busy = true
    clearTimeout(session.timer)
    state('busy')
    const token = random16()
    const image = images[id]
    let started = false
    let committing = false
    try {
      await session.poll
      const before = await exchange(session, INFO)
      if (before.version === id) throw new Error('该版本已经在运行，请重新连接')
      if (crc16(image.data) !== image.crc) throw new Error('内置镜像已损坏')
      if (session !== current) return
      progress(5, '正在准备 v' + id + '…')
      log('准备安装 v' + id + '，镜像 ' + image.data.length + ' 字节。')
      await exchange(session, BEGIN, id, token, image.data.length)
      started = true
      for (let i = 0; i < image.data.length; i += 16) {
        const part = image.data.slice(i, i + 16)
        const ack = await exchange(session, DATA, id, token, i, part)
        if (ack.target !== id || ack.received !== i + part.length) throw new Error('设备接收长度异常')
        progress(10 + Math.round(50 * ack.received / image.data.length), '正在传输应用…')
      }
      progress(65, '正在写入并读回校验，请勿拔出设备。')
      committing = true
      const installed = await exchange(session, COMMIT, id, token)
      if (installed.version !== id || installed.slot === before.slot ||
          installed.generation !== ((before.generation + 1) & 65535)) throw new Error('提交信息与预期不一致')
      readings(session, installed)
      progress(90, '已读回校验，正在确认新版本心跳…')
      log(installed.words ? '程序区已写入 ' + installed.words * 2 + ' 字节并校验。' :
        '备用分区已有相同代码，已校验并切换，未重写应用代码。')
      const deadline = Date.now() + installed.period + 2500
      while (Date.now() < deadline) {
        await wait(150)
        const info = await exchange(session, INFO)
        if (info.version !== id || info.generation !== installed.generation ||
            info.slot !== installed.slot) throw new Error('运行版本发生变化')
        readings(session, info)
        if (info.beats === installed.beats) continue
        if (current !== session) return
        const message = 'v' + id + ' 已运行，设备心跳已确认。'
        progress(100, message)
        log(message)
        return
      }
      throw new Error('未检测到新版本心跳')
    } catch (err) {
      if (started && !committing && current === session)
        await exchange(session, CANCEL, id, token).catch(() => {})
      const hint = committing && !err.message.includes('重新连接') ? '。请重新连接核对实际版本。' : ''
      close(session, err.message + hint)
    } finally {
      if (current === session) {
        session.busy = false
        $('supply').checked = false
        state('online')
        poll(session)
      }
    }
  }

  $('connect').addEventListener('click', connect)
  $('flash').addEventListener('click', flash)
  $('clear').addEventListener('click', () => $('log').replaceChildren())
  $('supply').addEventListener('change', controls)
  for (const id of ['v1', 'v2']) $(id).addEventListener('change', () => {
    controls()
    if (current?.info && !current.info.target && !current.busy) progress(0, current.info.version === target()
      ? '当前版本相同，无需重复写入。' : '请确认芯片供电后开始烧录。')
  })
  addEventListener('pagehide', () => {
    if (current) close(current, '连接已关闭。', false)
  })
  $('supply').checked = false
  state('offline')
  if (!window.isSecureContext || !navigator.hid?.requestDevice) {
    const reason = !window.isSecureContext ? '请使用 HTTPS 或 localhost 打开本页。' :
      '此浏览器不支持 WebHID，请使用桌面版 Chrome 或 Edge。'
    progress(0, reason)
    $('connect').disabled = true
    log(reason)
  } else {
    navigator.hid.addEventListener('disconnect', e => {
      if (current?.device === e.device)
        close(current, '设备已断开，请重新连接核对实际版本。')
    })
  }
})()
