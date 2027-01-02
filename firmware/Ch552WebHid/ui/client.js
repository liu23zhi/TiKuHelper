'use strict'

// Admin-only offline CH552 WebHID Protocol v3 (0x30) maintenance client.
// Supports Boot0 self-upgrade via staging + Boot0Copier, OnlyA WDT trial/confirm,
// custom firmware test flashing (.bin / .hex / .json), Config v2 + usage limits,
// UTF-16LE product names, data wipe, and offline 14 KiB BIN/HEX export for WCHISPStudio.
const deviceClient = (() => {
  const bundle = /*__PACKAGE__*/{}
  const release = Object.freeze(bundle.manifest)
  const bus = navigator.hid
  const filter = { vendorId: release.vid, productId: release.pid, usagePage: release.usagePage, usage: release.usage }

  const OP = Object.freeze({
    INFO: 1, HOLD: 2, ENTER_BOOT0: 3, BEGIN: 4, DATA: 5, COMMIT: 6,
    CONFIRM_TRIAL: 7, READ: 8, CANCEL: 9, START_APP: 10, TRY_APP: 11,
    APPLY_BOOT0: 12, REBOOT: 13, WIPE_DATA: 14,
  })
  const OBJ = Object.freeze({
    ONLYA: 1, CONFIG: 2, NAME: 3, BOOT0_STAGE: 4, BOOT0_COPIER: 5, IDENTITY: 6,
  })
  const ROLE_NAMES = ['recovery', 'trial', 'normal']
  const REASONS = [
    '', '报告帧或校验损坏', '设备标识、板型或对象不匹配', '事务不匹配、顺序错误或设备忙',
    '需要确认 5V 供电', 'Flash/DataFlash 写入或读回失败', '固件校验不通过或签名头损坏',
    '版本一致无需重复写入', '当前模式不允许此操作',
  ]

  const BOOT0_SIZE = 6656
  const ONLYA_SIZE = 5632
  const COPIER_SIZE = 1024
  const FULL_SIZE = 14336
  const CFG_MAX_CMD = 2032
  const CFG_HDR_SIZE = 16
  const COMMIT_MARK = 0xA55A

  const sleep = ms => new Promise(resolve => setTimeout(resolve, ms))
  const toHex = bytes => Array.from(bytes, v => v.toString(16).padStart(2, '0')).join('')
  const fromHex = s => Uint8Array.from(s.match(/../g) || [], x => parseInt(x, 16))
  const fromBase64 = s => Uint8Array.from(atob(s), c => c.charCodeAt(0))
  const u16 = (b, at) => b[at] | (b[at + 1] << 8)
  const put16 = (b, at, v) => { b[at] = v & 0xFF; b[at + 1] = (v >>> 8) & 0xFF }

  function crc16(bytes) {
    let c = 0xFFFF
    for (let i = 0; i < bytes.length; i++) {
      c ^= bytes[i] << 8
      for (let b = 0; b < 8; b++) c = ((c << 1) ^ ((c & 0x8000) ? 0x1021 : 0)) & 0xFFFF
    }
    return c
  }

  function fletcher16(bytes) {
    let s1 = 0xFF, s2 = 0xFF
    for (let i = 0; i < bytes.length; i++) {
      s1 = (s1 + bytes[i]) & 0xFF
      s2 = (s2 + s1) & 0xFF
    }
    return s1 | (s2 << 8)
  }

  async function sha256Hex(bytes) {
    const digest = await crypto.subtle.digest('SHA-256', bytes)
    return toHex(new Uint8Array(digest))
  }

  function toIntelHex(bytes) {
    const lines = []
    for (let addr = 0; addr < bytes.length; addr += 16) {
      const chunk = bytes.subarray(addr, Math.min(bytes.length, addr + 16))
      const row = new Uint8Array(4 + chunk.length)
      row[0] = chunk.length
      row[1] = (addr >> 8) & 0xFF
      row[2] = addr & 0xFF
      row[3] = 0
      row.set(chunk, 4)
      let sum = 0
      for (const b of row) sum = (sum + b) & 0xFF
      const cs = (-sum) & 0xFF
      lines.push(':' + toHex(row).toUpperCase() + cs.toString(16).padStart(2, '0').toUpperCase())
    }
    lines.push(':00000001FF')
    return lines.join('\n') + '\n'
  }

  function parseIntelHex(text, expectedSize) {
    const out = new Uint8Array(expectedSize).fill(0xFF)
    let eof = false, maxAddr = 0, any = false
    for (const raw of text.split(/\r?\n/)) {
      const line = raw.trim()
      if (!line) continue
      if (eof || !line.startsWith(':')) throw new Error('Intel HEX 格式无效。')
      const blob = fromHex(line.slice(1))
      if (blob.length < 5 || blob[0] + 5 !== blob.length) throw new Error('Intel HEX 记录长度错误。')
      let sum = 0
      for (const b of blob) sum = (sum + b) & 0xFF
      if (sum !== 0) throw new Error('Intel HEX 校验和失败。')
      const len = blob[0], addr = (blob[1] << 8) | blob[2], type = blob[3]
      if (type === 1) { eof = true; continue }
      if (type !== 0) throw new Error('仅支持扁平 16 位地址 Intel HEX。')
      for (let i = 0; i < len; i++) {
        if (addr + i >= expectedSize) throw new Error('Intel HEX 地址超出 CH552 14 KiB 范围。')
        out[addr + i] = blob[4 + i]
        any = true
        if (addr + i + 1 > maxAddr) maxAddr = addr + i + 1
      }
    }
    if (!eof || !any) throw new Error('Intel HEX 缺少数据或 EOF 记录。')
    return out
  }

  function verifySegmentHeader(seg, magic, hdrOff, bodyOff, bodyLen) {
    const p = seg.subarray(hdrOff, hdrOff + 32)
    const m = String.fromCharCode(p[0], p[1], p[2], p[3])
    if (m !== magic) throw new Error(`未检测到有效 ${magic} 固件头（读取到 ${m}）。`)
    if (p[4] !== 0x52 || p[5] !== release.protocol || p[6] !== release.layoutId)
      throw new Error(`${magic} 板型、协议或分区布局不兼容。`)
    if (u16(p, 30) !== COMMIT_MARK) throw new Error(`${magic} 提交标记无效。`)
    if (crc16(p.subarray(0, 20)) !== u16(p, 20) || fletcher16(p.subarray(0, 20)) !== u16(p, 22))
      throw new Error(`${magic} 头部双校验失败。`)
    const body = seg.subarray(bodyOff, bodyOff + bodyLen)
    if (crc16(body) !== u16(p, 16) || fletcher16(body) !== u16(p, 18))
      throw new Error(`${magic} 代码区双校验失败。`)
    if (magic === 'CXB0' && (u16(seg, 0) !== 0x0102 || u16(seg, 2) !== 0x0000))
      throw new Error('Boot0 复位向量不是合法的 LJMP 0x0100。')
    return {
      magic,
      version: p[7],
      abi: p[8],
      subver: p[9],
      codeBytes: u16(p, 10),
      segBase: u16(p, 12),
      segSize: u16(p, 14),
    }
  }

  const builtIn = {
    boot0: fromBase64(bundle.boot0),
    onlyA: fromBase64(bundle.onlyA),
    copier: fromBase64(bundle.copier),
    fullImage: fromBase64(bundle.fullImage),
  }

  let customTarget = null // { label, kind: 'onlya'|'full'|'boot0', boot0, onlyA, copier, meta }
  let counter = crypto.getRandomValues(new Uint16Array(1))[0]
  const nonce = () => (counter = (counter % 65535) + 1)
  const listeners = new Set()
  let current = null, pending = null, polling = null, timer = null, sequence = 0, epoch = 0
  let state = { info: null, message: '', busy: false, progress: null, error: false, pending: false, custom: null }

  const notify = changes => {
    state = { ...state, ...changes, pending: Boolean(pending), custom: customTarget?.meta || null }
    for (const fn of listeners) fn(state)
  }

  function fail(msg) { throw new Error(msg) }

  function matches(device) {
    return device.vendorId === filter.vendorId && device.productId === filter.productId &&
      device.collections?.some(c => c.usagePage === filter.usagePage && c.usage === filter.usage)
  }

  function close() {
    const prev = current
    current = null
    clearTimeout(timer)
    prev?.stop?.()
    if (prev?.device.opened) prev.device.close().catch(() => {})
  }

  function live(s) {
    if (!s || current !== s || s.epoch !== epoch) fail('设备连接已变更，请重新核对状态。')
  }

  function exchange(s, op, obj = 0, tx = 0, pos = 0, count = 0, payload = null, c0 = 0, c1 = 0) {
    live(s)
    const { device } = s
    if (!device.opened || s.stop) fail('设备忙或已断开。')
    const packet = new Uint8Array(32)
    packet.set([84, 75, release.protocol, op])
    put16(packet, 4, ++sequence)
    packet[6] = obj
    packet[7] = count
    put16(packet, 8, pos)
    put16(packet, 10, tx)
    if (op === OP.DATA) {
      packet.set(payload, 12)
    } else if (op !== OP.INFO) {
      packet.set(fromHex(s.id), 12)
      if (op === OP.BEGIN) {
        put16(packet, 16, c0)
        put16(packet, 18, c1)
      } else if (payload) {
        packet.set(payload, 16)
      }
    }
    put16(packet, 30, crc16(packet.subarray(0, 30)))

    return new Promise((resolve, reject) => {
      function finish(err, val) {
        if (s.stop !== cancel) return
        clearTimeout(expiry)
        device.removeEventListener('inputreport', onReport)
        s.stop = null
        if (err) reject(err)
        else resolve(val)
      }
      const cancel = () => finish(new Error('设备连接中断，正在等待重新连接或请刷新状态。'))
      function onReport(ev) {
        if (s !== current || ev.reportId !== 0 || ev.data.byteLength !== 32) return
        const p = new Uint8Array(ev.data.buffer, ev.data.byteOffset, 32).slice()
        if (u16(p, 0) !== u16(packet, 0) || p[2] !== release.protocol || p[3] !== (op | 0x80) ||
            u16(p, 4) !== u16(packet, 4) || (op !== OP.INFO && u16(p, 10) !== tx)) return
        if (u16(p, 30) !== crc16(p.subarray(0, 30))) return finish(new Error('设备应答 CRC-16 校验失败。'))
        if (p[6]) return finish(Object.assign(new Error(REASONS[p[6]] || `设备拒绝请求 (${p[6]})`), { rejected: true, code: p[6] }))
        finish(null, p)
      }
      const timeoutMs = (op === OP.COMMIT || op === OP.WIPE_DATA || op === OP.APPLY_BOOT0) ? 18000 : 2500
      const expiry = setTimeout(() => finish(new Error('设备应答超时，请重新核对状态。')), timeoutMs)
      s.stop = cancel
      device.addEventListener('inputreport', onReport)
      try { device.sendReport(0, packet).catch(cancel) } catch { cancel() }
    })
  }

  async function query(s) {
    const p = await exchange(s, OP.INFO)
    live(s)
    const id = toHex(p.subarray(12, 16)).toUpperCase()
    const flags = p[7]
    const role = ROLE_NAMES[flags & 3]
    if (!role || p[16] !== 0x52 || p[17] !== release.layoutId || /^(00000000|FFFFFFFF)$/.test(id))
      throw Object.assign(new Error('非本协议 CH552 设备或芯片 SN 异常。'), { mismatch: true })
    if ((s.id && id !== s.id) || (pending?.id && id !== pending.id))
      throw Object.assign(new Error(`设备 SN 不匹配（期望 ${pending?.id || s.id}，实际 ${id}）。`), { mismatch: true })
    s.id = id
    const jrnState = p[22] & 0x0F
    const activeObj = (p[22] >> 4) & 0x0F
    const info = {
      id,
      role,
      flags,
      appValid: Boolean(flags & 0x04),
      configValid: Boolean(flags & 0x08),
      wiped: Boolean(flags & 0x10),
      wipePending: Boolean(flags & 0x20),
      stagedReady: Boolean(flags & 0x40),
      actionDone: Boolean(flags & 0x80),
      generation: u16(p, 8),
      tx: u16(p, 10),
      boot0Version: p[18],
      boot1Version: p[19],
      boot0Abi: p[20],
      appVersion: p[21],
      jrnState,
      confirmed: Boolean((flags & 0x04) && jrnState === 3),
      activeObj,
      nameLength: role === 'recovery' ? 0 : p[23],
      windowTicks: role === 'recovery' ? u16(p, 24) : 0,
      stagedFlags: role === 'recovery' ? u16(p, 28) : 0,
      configLength: role === 'recovery' ? 0xFFFF : u16(p, 24),
      maxUses: role === 'recovery' ? 0 : u16(p, 26),
      remainingUses: role === 'recovery' ? 0xFFFF : u16(p, 28),
      settingsKnown: false,
      name: '',
      configAction: 0,
      configFormat: 0,
      configText: '',
      boot0DigestHex: '',
      onlyADigestHex: '',
    }
    try {
      const idPkt = await exchange(s, OP.READ, OBJ.IDENTITY, nonce(), 0, 16)
      const b0Hex = toHex(idPkt.subarray(12, 20)).toUpperCase()
      const oaHex = toHex(idPkt.subarray(20, 28)).toUpperCase()
      if (/^[0-9A-F]{16}$/.test(b0Hex) && b0Hex !== 'FFFFFFFFFFFFFFFF') info.boot0DigestHex = b0Hex
      if (/^[0-9A-F]{16}$/.test(oaHex) && oaHex !== 'FFFFFFFFFFFFFFFF') info.onlyADigestHex = oaHex
    } catch (e) {
      if (!e?.rejected) throw e
    }
    return info
  }

  async function readObj(s, obj, len) {
    if (!len) return new Uint8Array(0)
    const tx = nonce(), out = new Uint8Array(len)
    for (let pos = 0; pos < len; pos += 16) {
      const n = Math.min(16, len - pos)
      const p = await exchange(s, OP.READ, obj, tx, pos, n)
      out.set(p.subarray(12, 12 + n), pos)
    }
    return out
  }

  async function readSettings(s, info) {
    if (info.role === 'recovery' || info.activeObj) return info
    const nameBytes = await readObj(s, OBJ.NAME, info.nameLength)
    info.name = nameBytes.length ? new TextDecoder('utf-16le', { fatal: true }).decode(nameBytes) : release.defaultName
    if (info.configValid && info.configLength !== 0xFFFF) {
      const raw = await readObj(s, OBJ.CONFIG, CFG_HDR_SIZE + info.configLength)
      info.configAction = raw[5]
      info.configFormat = raw[6]
      info.maxUses = u16(raw, 10)
      info.configText = info.configLength ? new TextDecoder('ascii').decode(raw.subarray(CFG_HDR_SIZE)) : ''
    }
    info.settingsKnown = true
    return info
  }

  async function identify(device, ticket) {
    if (!matches(device)) fail('所选设备不是 CH552 WebHID 接口。')
    if (ticket !== epoch) fail('已取消当前操作。')
    const s = current = { device, epoch: ticket }
    try {
      if (!device.opened) await device.open()
      live(s)
      const info = await query(s)
      return { s, info }
    } catch (e) {
      if (s === current) close()
      throw e
    }
  }

  async function choose(ticket) {
    if (!bus?.requestDevice || !window.isSecureContext) fail('请在 HTTPS 或 localhost 的桌面 Chrome/Edge 中使用。')
    const list = await bus.requestDevice({ filters: [filter] })
    if (list.length !== 1) fail(list.length ? '请只选择一台目标 CH552 设备。' : '未选择设备。')
    return identify(list[0], ticket)
  }

  async function holdBoot0(s, info) {
    if (info.role !== 'recovery') fail('设备尚未进入 Boot0 恢复模式。')
    await exchange(s, OP.HOLD, 0, nonce())
    const checked = await query(s)
    if (checked.role !== 'recovery' || checked.windowTicks) fail('未能锁定 Boot0 恢复窗口，请重试。')
    return checked
  }

  async function sendObject(s, obj, bytes, tx, c0, c1, label, pStart = 5, pSpan = 75) {
    await exchange(s, OP.BEGIN, obj, tx, bytes.length, 5, null, c0, c1)
    try {
      for (let pos = 0; pos < bytes.length; pos += 16) {
        const chunk = bytes.subarray(pos, pos + 16)
        const ack = await exchange(s, OP.DATA, obj, tx, pos, chunk.length, chunk)
        if (u16(ack, 8) !== pos + chunk.length) fail(`${label} 写入偏移校验失败。`)
        if (!(pos % 128) || pos + chunk.length === bytes.length) {
          notify({ message: `${label}（${pos + chunk.length}/${bytes.length} B）…`, progress: pStart + pSpan * (pos + chunk.length) / bytes.length })
        }
      }
    } catch (err) {
      if (s === current) await exchange(s, OP.CANCEL, obj, tx).catch(() => {})
      throw err
    }
  }

  // Zero-reprompt automatic reconnection to the EXACT same ChipSN after soft reboot / mode switch.
  async function waitSameDevice(targetId, predicate, ticket, label, timeoutMs = 18000) {
    close()
    pending = { id: targetId }
    notify({ info: null, message: label, progress: null })
    const deadline = Date.now() + timeoutMs
    while (ticket === epoch && Date.now() < deadline) {
      await sleep(300)
      if (ticket !== epoch) break
      const granted = (await bus.getDevices()).filter(matches)
      for (const dev of granted) {
        try {
          const { s, info } = await identify(dev, ticket)
          if (info.id === targetId && predicate(info)) {
            pending = null
            return { s, info }
          }
          close()
        } catch {
          close()
        }
      }
    }
    fail('等待同一台 CH552 自动重连超时，请检查 USB 连接后点击“连接设备”核对状态。')
  }

  async function enterBoot0Auto(s, info, ticket) {
    if (info.role === 'recovery') return { s, info: await holdBoot0(s, info) }
    const id = info.id
    notify({ message: '正在切换到 Boot0 恢复模式并自动重连…', progress: 5 })
    try { await exchange(s, OP.ENTER_BOOT0, 0, nonce()) } catch (e) { if (e.rejected) throw e }
    const pair = await waitSameDevice(id, i => i.role === 'recovery', ticket, '等待 CH552 重启进入 Boot0 恢复模式…')
    return { s: pair.s, info: await holdBoot0(pair.s, pair.info) }
  }

  async function flashBoot0ViaStaging(s, info, boot0Bytes, copierBytes, ticket) {
    verifySegmentHeader(boot0Bytes, 'CXB0', 0x40, 0x60, BOOT0_SIZE - 0x60)
    verifySegmentHeader(copierBytes, 'CXCP', COPIER_SIZE - 32, 0, COPIER_SIZE - 32)
    const id = info.id
    const tx1 = nonce()
    await sendObject(s, OBJ.BOOT0_STAGE, boot0Bytes, tx1, crc16(boot0Bytes), fletcher16(boot0Bytes),
      '正在暂存新版 Boot0 至数据区', 8, 34)
    notify({ message: '正在校验已暂存的新版 Boot0…', progress: 44 })
    await exchange(s, OP.COMMIT, OBJ.BOOT0_STAGE, tx1)

    const tx2 = nonce()
    await sendObject(s, OBJ.BOOT0_COPIER, copierBytes, tx2, crc16(copierBytes), fletcher16(copierBytes),
      '正在写入防断电 Boot0Copier', 46, 12)
    notify({ message: '正在校验 Boot0Copier…', progress: 60 })
    await exchange(s, OP.COMMIT, OBJ.BOOT0_COPIER, tx2)

    notify({ message: '正在触发原子向量切换并自动更新 Boot0（切勿断电）…', progress: 64 })
    try { await exchange(s, OP.APPLY_BOOT0, 0, nonce(), 0, 5) } catch (e) { if (e.rejected) throw e }

    const pair = await waitSameDevice(id, i => i.role === 'recovery', ticket,
      'Boot0Copier 正在原子迁移 Boot0 并重启，请勿拔出…', 25000)
    const held = await holdBoot0(pair.s, pair.info)
    const expectVer = boot0Bytes[0x40 + 7]
    const expectDigest = toHex(boot0Bytes.subarray(0x40 + 16, 0x40 + 24)).toUpperCase()
    if (held.boot0Version !== expectVer) fail(`Boot0 升级后版本不符（期望 v${expectVer}，实际 v${held.boot0Version}）。`)
    if (held.boot0DigestHex && held.boot0DigestHex !== expectDigest) {
      fail(`Boot0 升级后内容摘要不符（期望 ${expectDigest}，实际 ${held.boot0DigestHex}）。`)
    }
    return { s: pair.s, info: held }
  }

  async function flashOnlyAWithTrial(s, info, onlyABytes, ticket, pStart = 15, pSpan = 70) {
    const hdr = verifySegmentHeader(onlyABytes, 'CXA1', ONLYA_SIZE - 32, 0, ONLYA_SIZE - 32)
    if (hdr.abi !== info.boot0Abi)
      fail(`OnlyA ABI (v${hdr.abi}) 与设备 Boot0 ABI (v${info.boot0Abi}) 不兼容，请先升级 Boot0。`)
    const id = info.id
    const tx = nonce()
    await sendObject(s, OBJ.ONLYA, onlyABytes, tx, crc16(onlyABytes), fletcher16(onlyABytes),
      '正在烧录 OnlyA 固件', pStart, pSpan)
    notify({ message: '正在校验 OnlyA 并进入 45 秒 WDT 试运行…', progress: pStart + pSpan + 4 })
    try { await exchange(s, OP.COMMIT, OBJ.ONLYA, tx) } catch (e) { if (e.rejected) throw e }

    const pair = await waitSameDevice(id, i => i.role !== 'recovery', ticket,
      '等待 OnlyA 试运行重新枚举（同一 SN 自动重连）…', 18000)
    let curInfo = pair.info
    if (curInfo.role === 'trial') {
      notify({ message: 'OnlyA 试运行通信正常，正在提交确认…', progress: 95 })
      await exchange(pair.s, OP.CONFIRM_TRIAL, OBJ.ONLYA, curInfo.tx, 0, 5)
      curInfo = await readSettings(pair.s, await query(pair.s))
    }
    if (curInfo.role !== 'normal' || !curInfo.confirmed) fail('OnlyA 试运行确认未完成，请重新核对状态。')
    return { s: pair.s, info: curInfo }
  }

  function encodeConfigV2({ action, format, command, maxUses }) {
    const isScript = action === 1
    const cmdStr = isScript ? String(command || '') : ''
    if (isScript) {
      if (!cmdStr.length || cmdStr.length > CFG_MAX_CMD) fail(`命令长度需在 1..${CFG_MAX_CMD} 字节之间。`)
      for (let i = 0; i < cmdStr.length; i++) {
        const ch = cmdStr.charCodeAt(i)
        if (ch < 0x20 || ch > 0x7E) fail('命令仅允许可打印 ASCII 字符（0x20..0x7E）。')
      }
    }
    const uses = Math.max(0, Math.min(65535, Number(maxUses) || 0))
    const out = new Uint8Array(CFG_HDR_SIZE + cmdStr.length)
    out.set([84, 75, 72, 87, 2, isScript ? 1 : 0, isScript ? (format || 1) : 0, 0])
    put16(out, 8, cmdStr.length)
    put16(out, 10, uses)
    for (let i = 0; i < cmdStr.length; i++) out[CFG_HDR_SIZE + i] = cmdStr.charCodeAt(i)
    const crcBuf = new Uint8Array(12 + cmdStr.length)
    crcBuf.set(out.subarray(0, 12), 0)
    crcBuf.set(out.subarray(CFG_HDR_SIZE), 12)
    const cfgCrc = crc16(crcBuf)
    put16(out, 12, cfgCrc)
    put16(out, 14, COMMIT_MARK)
    return { bytes: out, cfgCrc }
  }

  async function writeConfigDirect(s, cfgPayload) {
    const { bytes, cfgCrc } = encodeConfigV2(cfgPayload)
    const tx = nonce()
    await sendObject(s, OBJ.CONFIG, bytes, tx, cfgCrc, 0, '正在写入配置与次数策略', 15, 70)
    await exchange(s, OP.COMMIT, OBJ.CONFIG, tx)
    return readSettings(s, await query(s))
  }

  async function writeNameDirect(s, text) {
    const trimmed = String(text || '').trim()
    if (/[\u0000-\u001f\u007f-\u009f\u2028\u2029\ud800-\udfff]/u.test(trimmed) || trimmed.length > 32)
      fail('USB 名称无效（最多 32 个有效 UTF-16 码元）。')
    const bytes = new Uint8Array(trimmed.length * 2)
    for (let i = 0; i < trimmed.length; i++) put16(bytes, i * 2, trimmed.charCodeAt(i))
    const tx = nonce()
    await sendObject(s, OBJ.NAME, bytes, tx, crc16(bytes), 0, '正在写入 USB 显示名称', 20, 65)
    await exchange(s, OP.COMMIT, OBJ.NAME, tx)
    return readSettings(s, await query(s))
  }

  function done(s, info, message) {
    live(s)
    pending = null
    notify({ info, message, progress: null, error: false })
  }

  function watch(s) {
    clearTimeout(timer)
    if (!s || state.busy || pending) return
    timer = setTimeout(async () => {
      if (s !== current || state.busy) return
      polling = (async () => {
        const latest = await query(s)
        if (s !== current) return
        const info = latest.role === 'recovery' ? latest : await readSettings(s, latest)
        if (s === current) notify({ info })
      })()
      try { await polling } catch (e) {
        if (s === current) { close(); notify({ info: null, error: true, message: e.message }) }
      } finally { polling = null; if (s === current) watch(s) }
    }, 1500)
  }

  async function run(fn) {
    if (state.busy) return
    clearTimeout(timer)
    const ticket = ++epoch
    if (current) current.epoch = ticket
    notify({ busy: true, error: false, message: '正在执行操作…', progress: null })
    try {
      if (polling) await polling
      if (ticket === epoch) await fn(ticket)
    } catch (e) {
      if (ticket !== epoch) return
      close()
      notify({ info: null, message: e.message || '操作失败', error: true, progress: null })
      throw e
    } finally {
      if (ticket === epoch) { notify({ busy: false, progress: null }); watch(current) }
    }
  }

  bus?.addEventListener?.('disconnect', ev => {
    if (!current || current.device !== ev.device) return
    close()
    if (!pending) notify({ info: null, error: true, message: 'CH552 已断开连接。' })
  })

  function disconnect() {
    ++epoch
    pending = null
    close()
    notify({ info: null, message: '已断开连接。', busy: false, error: false, progress: null })
  }
  window.addEventListener('pagehide', disconnect)

  function downloadBlob(bytes, filename, mime = 'application/octet-stream') {
    const url = URL.createObjectURL(new Blob([bytes], { type: mime }))
    const a = document.createElement('a')
    a.href = url
    a.download = filename
    a.click()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
  }

  return {
    release,
    disconnect,
    subscribe(fn) { listeners.add(fn); fn(state); return () => listeners.delete(fn) },

    connect: () => run(async ticket => {
      const { s, info } = await choose(ticket)
      const ready = info.role === 'recovery' ? await holdBoot0(s, info) : await readSettings(s, info)
      done(s, ready, `已连接设备 SN ${ready.id}（${ready.role === 'recovery' ? 'Boot0 恢复模式' : ready.role === 'trial' ? '试运行待确认' : '正常模式'}）。`)
    }),

    refresh: () => run(async () => {
      const s = current
      const info = await query(s)
      const ready = info.role === 'recovery' ? info : await readSettings(s, info)
      done(s, ready, '已刷新设备实时状态。')
    }),

    enterBoot0: () => run(async ticket => {
      const s = current
      const info = await query(s)
      const res = await enterBoot0Auto(s, info, ticket)
      done(res.s, res.info, '已切换到 Boot0 恢复模式并锁定窗口。')
    }),

    startApp: () => run(async ticket => {
      const s = current, info = await query(s)
      const id = info.id
      try { await exchange(s, OP.START_APP, 0, nonce()) } catch (e) { if (e.rejected) throw e }
      const pair = await waitSameDevice(id, i => i.role !== 'recovery', ticket, '等待返回正常模式…')
      done(pair.s, await readSettings(pair.s, pair.info), '已返回正常模式。')
    }),

    reboot: () => run(async ticket => {
      const s = current, info = await query(s)
      const id = info.id
      try { await exchange(s, OP.REBOOT, 0, nonce()) } catch (e) { if (e.rejected) throw e }
      const pair = await waitSameDevice(id, () => true, ticket, '设备正在软重启，等待自动重连…')
      const ready = pair.info.role === 'recovery' ? pair.info : await readSettings(pair.s, pair.info)
      done(pair.s, ready, '设备软重启完成并已重新连接。')
    }),

    wipeData: () => run(async ticket => {
      const s = current, info = await query(s)
      const id = info.id
      notify({ message: '正在清空所有非 BootLoader 分区（OnlyA + 配置）…', progress: 30 })
      try { await exchange(s, OP.WIPE_DATA, 0, nonce(), 0, 5) } catch (e) { if (e.rejected) throw e }
      const pair = await waitSameDevice(id, i => i.role === 'recovery' && i.wiped, ticket, '等待清空完成并重连 Boot0…', 20000)
      const held = await holdBoot0(pair.s, pair.info)
      done(pair.s, held, '已清空数据与 OnlyA 分区，仅保留 BootLoader。')
    }),

    // Auto one-click install of built-in official firmware (automatically detects whether Boot0 needs upgrade).
    installOfficial: ({ forceBoot0 = false } = {}) => run(async ticket => {
      let s = current, info = await query(s)
      let savedCfg = null
      if (info.role === 'normal' && info.confirmed) {
        info = await readSettings(s, info)
        if (info.configValid) {
          savedCfg = { action: info.configAction, format: info.configFormat, command: info.configText, maxUses: info.maxUses }
        }
      }
      const targetBoot0Digest = String(release.boot0DigestHex || release.partitions?.boot0?.digestHex || '').toUpperCase()
      const boot0DigestDiff = Boolean(targetBoot0Digest)
        && info.boot0Version === release.boot0Version
        && info.boot0DigestHex !== targetBoot0Digest
      const needBoot0 = forceBoot0
        || info.boot0Version < release.boot0Version
        || info.boot0Abi !== release.boot0Abi
        || boot0DigestDiff
      let step = await enterBoot0Auto(s, info, ticket)
      if (needBoot0) {
        step = await flashBoot0ViaStaging(step.s, step.info, builtIn.boot0, builtIn.copier, ticket)
      }
      step = await flashOnlyAWithTrial(step.s, step.info, builtIn.onlyA, ticket, needBoot0 ? 68 : 15, needBoot0 ? 24 : 70)
      if (needBoot0 && savedCfg) {
        notify({ message: '正在回写升级前的配置…', progress: 96 })
        step.info = await writeConfigDirect(step.s, savedCfg)
      }
      done(step.s, step.info, needBoot0
        ? `已完成 Boot0 v${release.boot0Version} + OnlyA v${release.appVersion} 全自动升级并确认试运行。`
        : `已完成 OnlyA v${release.appVersion} 更新并确认试运行。`)
    }),

    // Parse admin custom test firmware (.bin / .hex / .json) before flashing.
    async inspectCustomFirmware(file) {
      if (!file || file.size > 256 * 1024) fail('固件文件过大或无效（上限 256 KiB）。')
      const lower = file.name.toLowerCase()
      let boot0 = null, onlyA = null, copier = builtIn.copier, kind = ''
      let b0Meta = null, oaMeta = null, cpMeta = null
      if (lower.endsWith('.json')) {
        const parsed = JSON.parse(await file.text())
        if (parsed.boot0) {
          boot0 = fromBase64(parsed.boot0)
          b0Meta = verifySegmentHeader(boot0, 'CXB0', 0x40, 0x60, BOOT0_SIZE - 0x60)
        }
        if (parsed.onlyA) {
          onlyA = fromBase64(parsed.onlyA)
          oaMeta = verifySegmentHeader(onlyA, 'CXA1', ONLYA_SIZE - 32, 0, ONLYA_SIZE - 32)
        }
        if (parsed.copier) {
          copier = fromBase64(parsed.copier)
          cpMeta = verifySegmentHeader(copier, 'CXCP', COPIER_SIZE - 32, 0, COPIER_SIZE - 32)
        }
        kind = (boot0 && onlyA) ? 'full' : onlyA ? 'onlya' : boot0 ? 'boot0' : fail('JSON 中未找到有效固件段。')
      } else {
        const bytes = lower.endsWith('.hex')
          ? parseIntelHex(await file.text(), FULL_SIZE)
          : new Uint8Array(await file.arrayBuffer())
        if (bytes.length === ONLYA_SIZE) {
          onlyA = bytes
          oaMeta = verifySegmentHeader(onlyA, 'CXA1', ONLYA_SIZE - 32, 0, ONLYA_SIZE - 32)
          kind = 'onlya'
        } else if (bytes.length === BOOT0_SIZE) {
          boot0 = bytes
          b0Meta = verifySegmentHeader(boot0, 'CXB0', 0x40, 0x60, BOOT0_SIZE - 0x60)
          kind = 'boot0'
        } else if (bytes.length === FULL_SIZE) {
          boot0 = bytes.slice(0, BOOT0_SIZE)
          onlyA = bytes.slice(BOOT0_SIZE, BOOT0_SIZE + ONLYA_SIZE)
          b0Meta = verifySegmentHeader(boot0, 'CXB0', 0x40, 0x60, BOOT0_SIZE - 0x60)
          oaMeta = verifySegmentHeader(onlyA, 'CXA1', ONLYA_SIZE - 32, 0, ONLYA_SIZE - 32)
          kind = 'full'
        } else {
          fail(`不支持的固件长度 ${bytes.length} B（仅支持 5632 B OnlyA、6656 B Boot0 或 14336 B 完整镜像）。`)
        }
      }
      const sha = await sha256Hex(kind === 'full' ? new Uint8Array([...boot0, ...onlyA]) : (onlyA || boot0))
      const meta = {
        fileName: file.name,
        kind,
        boot0Version: b0Meta?.version ?? null,
        boot0Abi: b0Meta?.abi ?? oaMeta?.abi ?? null,
        appVersion: oaMeta?.version ?? null,
        boot1Version: oaMeta?.subver ?? null,
        copierVersion: cpMeta?.version ?? release.copierVersion,
        sha256: sha,
      }
      customTarget = { kind, boot0, onlyA, copier, meta }
      notify({})
      return meta
    },

    clearCustomFirmware() {
      customTarget = null
      notify({})
    },

    flashCustomFirmware: ({ includeBoot0 = false } = {}) => run(async ticket => {
      if (!customTarget) fail('请先选择并解析自定义固件文件。')
      let step = await enterBoot0Auto(current, await query(current), ticket)
      const doBoot0 = customTarget.kind === 'boot0' || (customTarget.kind === 'full' && includeBoot0)
      if (doBoot0) {
        step = await flashBoot0ViaStaging(step.s, step.info, customTarget.boot0, customTarget.copier, ticket)
      }
      const targetOnlyA = customTarget.onlyA || (doBoot0 ? builtIn.onlyA : null)
      if (targetOnlyA) {
        step = await flashOnlyAWithTrial(step.s, step.info, targetOnlyA, ticket, doBoot0 ? 68 : 15, doBoot0 ? 24 : 70)
      }
      done(step.s, step.info, `自定义测试固件「${customTarget.meta.fileName}」烧录并校验完成。`)
    }),

    saveName: text => run(async () => {
      const s = current
      const info = await writeNameDirect(s, text)
      done(s, info, 'USB 显示名称已写入并读回校验（重新插拔或软重启后生效）。')
    }),

    saveConfig: cfgPayload => run(async () => {
      const s = current
      const info = await writeConfigDirect(s, cfgPayload)
      done(s, info, '配置与使用次数策略已写入并读回校验。')
    }),

    downloadFullBin() {
      downloadBlob(builtIn.fullImage, `Ch552WebHid-v${release.version}.bin`, 'application/octet-stream')
    },

    downloadFullHex() {
      downloadBlob(new TextEncoder().encode(toIntelHex(builtIn.fullImage)), `Ch552WebHid-v${release.version}.hex`, 'text/plain')
    },
  }
})()
