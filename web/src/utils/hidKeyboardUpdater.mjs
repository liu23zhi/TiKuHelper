// Unified CH552 WebHID Protocol v3 (0x30) client for script & firmware flashing.
// Matches firmware/Ch552WebHid/v2/Layout.h and firmware/Ch552WebHid/ui/client.js.
// Supports:
//   - Reading unique 8-hex CH552 chip SN & version info via OP_INFO
//   - Automatic detection of whether Boot0 and/or OnlyA needs upgrade
//   - Zero-reprompt automatic Boot0 self-upgrade via staging + Boot0Copier
//   - OnlyA WDT trial & confirmation
//   - Config v2 (command + finite/infinite local usage limit) & UTF-16LE USB name
//   - Soft reboot so changes take effect cleanly

import {
  HID_FIRMWARE_LAYOUT,
  crc16Ccitt,
  encodeConfigV2,
  encodeUsbProductName,
  fletcher16,
  verifySegmentHeader,
} from './hidFirmwareImage.mjs'

export const CH552_HID_FILTER = Object.freeze({
  vendorId: HID_FIRMWARE_LAYOUT.usb.hid.vendorId,
  productId: HID_FIRMWARE_LAYOUT.usb.hid.productId,
  usagePage: HID_FIRMWARE_LAYOUT.usb.hid.usagePage,
  usage: HID_FIRMWARE_LAYOUT.usb.hid.usage,
})

export const CH552_OP = Object.freeze({
  INFO: 1,
  HOLD: 2,
  ENTER_BOOT0: 3,
  BEGIN: 4,
  DATA: 5,
  COMMIT: 6,
  CONFIRM_TRIAL: 7,
  READ: 8,
  CANCEL: 9,
  START_APP: 10,
  TRY_APP: 11,
  APPLY_BOOT0: 12,
  REBOOT: 13,
  WIPE_DATA: 14,
})

export const CH552_OBJ = Object.freeze({
  ONLYA: 1,
  CONFIG: 2,
  NAME: 3,
  BOOT0_STAGE: 4,
  BOOT0_COPIER: 5,
  IDENTITY: 6,
})

const ROLE_NAMES = Object.freeze(['recovery', 'trial', 'normal'])
const PROTOCOL = HID_FIRMWARE_LAYOUT.protocol
const BOARD_ID = HID_FIRMWARE_LAYOUT.boardId
const LAYOUT_ID = HID_FIRMWARE_LAYOUT.layoutId

const REASONS = Object.freeze([
  '',
  '报告帧或校验损坏',
  '设备标识、板型或对象不匹配',
  '事务不匹配、顺序错误或设备忙',
  '需要确认 5V 供电',
  'Flash/DataFlash 写入或读回失败',
  '固件校验不通过或签名头损坏',
  '版本一致无需重复写入',
  '当前模式不允许此操作',
])

const u16 = (b, at) => b[at] | (b[at + 1] << 8)
const put16 = (b, at, v) => { b[at] = v & 0xff; b[at + 1] = (v >>> 8) & 0xff }
const toHex = bytes => Array.from(bytes, v => v.toString(16).padStart(2, '0')).join('')
const fromHex = s => Uint8Array.from(s.match(/../g) || [], x => Number.parseInt(x, 16))
const defaultSleep = ms => new Promise(resolve => setTimeout(resolve, ms))

function randomNonceStart(cryptoImpl = globalThis.crypto) {
  if (cryptoImpl?.getRandomValues) {
    const arr = new Uint16Array(1)
    cryptoImpl.getRandomValues(arr)
    return arr[0] || 1
  }
  return (Math.floor(Math.random() * 65534) + 1) & 0xffff
}

export function matchesCh552Device(device) {
  if (!device) return false
  if (device.vendorId !== CH552_HID_FILTER.vendorId || device.productId !== CH552_HID_FILTER.productId) {
    return false
  }
  if (!Array.isArray(device.collections) || !device.collections.length) return true
  return device.collections.some(c => c.usagePage === CH552_HID_FILTER.usagePage && c.usage === CH552_HID_FILTER.usage)
}

function normalizeDigestHex(raw) {
  const s = String(raw || '').trim().toUpperCase()
  return /^[0-9A-F]{16}$/.test(s) && s !== 'FFFFFFFFFFFFFFFF' ? s : ''
}

export function detectCh552UpgradePlan(info, manifest) {
  if (!info || !manifest) {
    return { needBoot0: false, needOnlyA: false, reasonBoot0: '', reasonOnlyA: '' }
  }
  const targetBoot0Digest = normalizeDigestHex(manifest.boot0DigestHex || manifest.partitions?.boot0?.digestHex)
  const targetOnlyADigest = normalizeDigestHex(manifest.onlyADigestHex || manifest.partitions?.onlyA?.digestHex)
  const deviceBoot0Digest = normalizeDigestHex(info.boot0DigestHex)
  const deviceOnlyADigest = normalizeDigestHex(info.onlyADigestHex)

  const boot0VersionOlder = Number(info.boot0Version) < Number(manifest.boot0Version)
  const boot0AbiMismatch = Number(info.boot0Abi) !== Number(manifest.boot0Abi)
  const boot0DigestMismatch = Boolean(targetBoot0Digest)
    && Number(info.boot0Version) === Number(manifest.boot0Version)
    && deviceBoot0Digest !== targetBoot0Digest
  const needBoot0 = boot0VersionOlder || boot0AbiMismatch || boot0DigestMismatch

  const onlyAVersionOlder = Number(info.appVersion) < Number(manifest.appVersion)
    || (Number(manifest.boot1Version) > 0 && Number(info.boot1Version) < Number(manifest.boot1Version))
  const onlyADigestMismatch = Boolean(targetOnlyADigest)
    && Number(info.appVersion) === Number(manifest.appVersion)
    && deviceOnlyADigest !== targetOnlyADigest
  const needOnlyA = needBoot0
    || !info.appValid
    || !info.confirmed
    || Boolean(info.wiped)
    || onlyAVersionOlder
    || onlyADigestMismatch

  const reasonBoot0 = boot0AbiMismatch
    ? 'abi-mismatch'
    : boot0VersionOlder
      ? 'version-older'
      : boot0DigestMismatch
        ? 'digest-changed'
        : ''
  const reasonOnlyA = needBoot0
    ? 'boot0-upgraded'
    : (!info.appValid || !info.confirmed || Boolean(info.wiped))
      ? 'app-invalid'
      : onlyAVersionOlder
        ? 'version-older'
        : onlyADigestMismatch
          ? 'digest-changed'
          : ''

  return { needBoot0, needOnlyA, reasonBoot0, reasonOnlyA }
}

export class Ch552V3Session {
  constructor(device, options = {}) {
    this.device = device
    this.id = options.id || ''
    this.sequence = Number(options.sequence) || 0
    this.counter = Number(options.nonceStart) || randomNonceStart()
    this.timeoutMs = options.timeoutMs ?? 2500
    this.commitTimeoutMs = options.commitTimeoutMs ?? 18000
    this.activeStop = null
  }

  nextNonce() {
    this.counter = (this.counter % 65535) + 1
    return this.counter
  }

  async open() {
    if (!this.device.opened) await this.device.open()
  }

  async close() {
    const stop = this.activeStop
    this.activeStop = null
    stop?.()
    if (this.device?.opened) {
      await this.device.close?.().catch(() => {})
    }
  }

  exchange(op, obj = 0, tx = 0, pos = 0, count = 0, payload = null, c0 = 0, c1 = 0) {
    const device = this.device
    if (!device?.opened || this.activeStop) {
      return Promise.reject(new Error('CH552 设备未连接或正忙'))
    }
    const seq = (this.sequence = (this.sequence + 1) & 0xffff)
    const packet = new Uint8Array(32)
    packet.set([0x54, 0x4b, PROTOCOL, op]) // 'T','K', 0x30, op
    put16(packet, 4, seq)
    packet[6] = obj
    packet[7] = count
    put16(packet, 8, pos)
    put16(packet, 10, tx)
    if (op === CH552_OP.DATA) {
      if (payload) packet.set(payload, 12)
    } else if (op !== CH552_OP.INFO) {
      if (!this.id) return Promise.reject(new Error('尚未读取到 CH552 芯片 SN'))
      packet.set(fromHex(this.id), 12)
      if (op === CH552_OP.BEGIN) {
        put16(packet, 16, c0)
        put16(packet, 18, c1)
      } else if (payload) {
        packet.set(payload, 16)
      }
    }
    put16(packet, 30, crc16Ccitt(packet.subarray(0, 30)))

    return new Promise((resolve, reject) => {
      let settled = false
      const finish = (err, val) => {
        if (settled) return
        settled = true
        clearTimeout(expiry)
        device.removeEventListener('inputreport', onReport)
        if (this.activeStop === cancel) this.activeStop = null
        if (err) reject(err)
        else resolve(val)
      }
      const cancel = () => finish(new Error('CH552 连接中断，正在等待自动重连或请重试'))
      const onReport = ev => {
        if (ev.reportId !== 0 || !ev.data || ev.data.byteLength !== 32) return
        const p = new Uint8Array(ev.data.buffer, ev.data.byteOffset, 32).slice()
        if (
          u16(p, 0) !== u16(packet, 0)
          || p[2] !== PROTOCOL
          || p[3] !== (op | 0x80)
          || u16(p, 4) !== seq
          || (op !== CH552_OP.INFO && u16(p, 10) !== tx)
        ) {
          return
        }
        if (u16(p, 30) !== crc16Ccitt(p.subarray(0, 30))) {
          return finish(new Error('CH552 应答 CRC-16 校验失败'))
        }
        if (p[6]) {
          const err = new Error(REASONS[p[6]] || `设备拒绝请求 (${p[6]})`)
          err.rejected = true
          err.code = p[6]
          return finish(err)
        }
        finish(null, p)
      }
      const isLongOp = op === CH552_OP.COMMIT || op === CH552_OP.WIPE_DATA || op === CH552_OP.APPLY_BOOT0
      const expiry = setTimeout(
        () => finish(new Error('CH552 应答超时，请检查 USB 连接后重试')),
        isLongOp ? this.commitTimeoutMs : this.timeoutMs,
      )
      this.activeStop = cancel
      device.addEventListener('inputreport', onReport)
      try {
        Promise.resolve(device.sendReport(0, packet)).catch(cancel)
      } catch {
        cancel()
      }
    })
  }

  async queryInfo(expectedId = '') {
    const p = await this.exchange(CH552_OP.INFO)
    const id = toHex(p.subarray(12, 16)).toUpperCase()
    const flags = p[7]
    const role = ROLE_NAMES[flags & 3]
    if (!role || p[16] !== BOARD_ID || p[17] !== LAYOUT_ID || /^(00000000|FFFFFFFF)$/.test(id)) {
      const err = new Error('所选设备不是新版 CH552 Boot0+OnlyA 协议设备，或芯片 SN 异常；若为未烧录新 BootLoader 的设备，请管理员在「CH552 WebHID 维护台」下载完整镜像通过 WCHISPStudio 恢复。')
      err.mismatch = true
      throw err
    }
    const target = expectedId || this.id
    if (target && id !== target) {
      const err = new Error(`设备 SN 不匹配（期望 ${target}，实际 ${id}）`)
      err.mismatch = true
      throw err
    }
    this.id = id
    const jrnState = p[22] & 0x0f
    const activeObj = (p[22] >> 4) & 0x0f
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
      configLength: role === 'recovery' ? 0xffff : u16(p, 24),
      maxUses: role === 'recovery' ? 0 : u16(p, 26),
      remainingUses: role === 'recovery' ? 0xffff : u16(p, 28),
      boot0DigestHex: '',
      onlyADigestHex: '',
    }
    try {
      const idPkt = await this.exchange(CH552_OP.READ, CH552_OBJ.IDENTITY, this.nextNonce(), 0, 16)
      const b0Hex = normalizeDigestHex(toHex(idPkt.subarray(12, 20)))
      const oaHex = normalizeDigestHex(toHex(idPkt.subarray(20, 28)))
      info.boot0DigestHex = b0Hex
      info.onlyADigestHex = oaHex
    } catch (error) {
      if (!error?.rejected) throw error
    }
    return info
  }

  async holdBoot0(info) {
    if (info.role !== 'recovery') throw new Error('设备尚未进入 Boot0 恢复模式')
    await this.exchange(CH552_OP.HOLD, 0, this.nextNonce())
    const checked = await this.queryInfo(this.id)
    if (checked.role !== 'recovery' || checked.windowTicks) {
      throw new Error('未能锁定 Boot0 恢复窗口，请重试')
    }
    return checked
  }

  async sendObject(obj, bytes, tx, c0, c1, onChunk) {
    await this.exchange(CH552_OP.BEGIN, obj, tx, bytes.length, 5, null, c0, c1)
    try {
      for (let pos = 0; pos < bytes.length; pos += 16) {
        const chunk = bytes.subarray(pos, pos + 16)
        const ack = await this.exchange(CH552_OP.DATA, obj, tx, pos, chunk.length, chunk)
        if (u16(ack, 8) !== pos + chunk.length) {
          throw new Error('写入偏移校验失败，请重试')
        }
        onChunk?.(pos + chunk.length, bytes.length)
      }
    } catch (error) {
      await this.exchange(CH552_OP.CANCEL, obj, tx).catch(() => {})
      throw error
    }
  }
}

export async function requestCh552Device(hid = globalThis.navigator?.hid) {
  if (!hid || typeof hid.requestDevice !== 'function') {
    throw new Error('当前浏览器没有 WebHID，请使用桌面版 Chrome 或 Edge')
  }
  let list
  try {
    list = await hid.requestDevice({ filters: [CH552_HID_FILTER] })
  } catch (error) {
    const detail = String(error?.message || '')
    if (/no device selected/i.test(detail)) throw new Error('未选择辅助设备', { cause: error })
    if (/no compatible devices/i.test(detail)) {
      throw new Error('浏览器未找到新版 CH552 WebHID 辅助设备，请确认设备已插入且已烧录新版 BootLoader 固件', { cause: error })
    }
    throw error
  }
  const devices = Array.isArray(list) ? list : (list ? [list] : [])
  if (devices.length === 0) throw new Error('未选择辅助设备')
  if (devices.length > 1) throw new Error('请只选择一台 CH552 辅助设备')
  const device = devices[0]
  if (!matchesCh552Device(device)) {
    throw new Error('所选设备不是 CH552 WebHID 接口')
  }
  const session = new Ch552V3Session(device)
  try {
    await session.open()
    const info = await session.queryInfo()
    return { session, info }
  } catch (error) {
    await session.close()
    throw error
  }
}

// Lightweight helper for admin「辅助设备管理」"读取当前 CH552 SN" button.
export async function readCh552DeviceSn(hid = globalThis.navigator?.hid) {
  const { session, info } = await requestCh552Device(hid)
  try {
    return {
      sn: info.id,
      role: info.role,
      boot0Version: info.boot0Version,
      boot0Abi: info.boot0Abi,
      boot1Version: info.boot1Version,
      appVersion: info.appVersion,
      maxUses: info.maxUses,
      remainingUses: info.remainingUses,
    }
  } finally {
    await session.close()
  }
}

async function waitSameCh552Device(hid, targetId, predicate, options = {}) {
  const sleep = options.sleep || defaultSleep
  const now = options.now || (() => Date.now())
  const timeoutMs = options.timeoutMs ?? 20000
  const pollMs = options.pollMs ?? 250
  const deadline = now() + timeoutMs

  while (now() <= deadline) {
    if (options.signal?.aborted) throw new Error('已取消更新操作')
    await sleep(pollMs)
    if (options.signal?.aborted) throw new Error('已取消更新操作')
    if (typeof hid?.getDevices !== 'function') break
    const granted = (await hid.getDevices()).filter(matchesCh552Device)
    for (const dev of granted) {
      const session = new Ch552V3Session(dev, { id: targetId, timeoutMs: options.timeoutMsPerOp })
      try {
        await session.open()
        const info = await session.queryInfo(targetId)
        if (info.id === targetId && predicate(info)) {
          return { session, info }
        }
        await session.close()
      } catch {
        await session.close()
      }
    }
  }
  throw new Error(`等待 CH552（SN ${targetId}）自动重连超时，请检查 USB 连接后重试`)
}

/**
 * Full one-click automatic CH552 update pipeline:
 * 1. Connect via WebHID and query chip SN + Boot0/OnlyA versions
 * 2. Authorize chip SN against server policy (whitelist / blacklist)
 * 3. Automatically determine if Boot0 and/or OnlyA needs upgrade
 * 4. If Boot0 needs upgrade: auto-enter Boot0 -> stage Boot0 + Boot0Copier ->
 *    atomic vector apply -> auto-reconnect same SN without a second prompt
 * 5. If OnlyA needs upgrade: flash OnlyA -> auto-reconnect -> WDT trial confirm
 * 6. Write Config v2 (action, format, command, maxUses) & optional USB product name
 * 7. Soft reboot device so new settings take effect immediately
 */
export async function updateCh552Device({
  manifest,
  config,
  productName = '',
  hid = globalThis.navigator?.hid,
  authorizeDevice,
  downloadPart,
  onProgress,
  signal,
  sleep = defaultSleep,
  now = () => Date.now(),
  reconnectTimeoutMs = 25000,
  reconnectPollMs = 250,
} = {}) {
  if (!manifest) throw new Error('固件清单尚未加载')
  if (typeof authorizeDevice !== 'function') throw new Error('缺少设备授权校验器')
  if (typeof downloadPart !== 'function') throw new Error('缺少固件段下载器')

  // Validate config and optional name BEFORE opening WebHID device picker.
  const encodedConfig = encodeConfigV2(manifest, config)
  const encodedName = productName && String(productName).trim()
    ? encodeUsbProductName(productName)
    : null

  const emit = (phase, percent, message, extra = {}) => {
    onProgress?.({ phase, percent, message, ...extra })
  }

  emit('connecting', 3, '请在浏览器弹窗中选择 CH552 辅助设备…')
  let { session, info } = await requestCh552Device(hid)
  const sn = info.id
  let upgradedBoot0 = false
  let upgradedOnlyA = false

  try {
    emit('authorizing', 8, `已连接设备 SN ${sn}，正在核验授权状态…`, { sn, info })
    const authResult = await authorizeDevice(info)
    if (signal?.aborted) throw new Error('已取消更新操作')

    const plan = detectCh552UpgradePlan(info, manifest)
    emit('planning', 12, plan.needBoot0
      ? (plan.reasonBoot0 === 'digest-changed'
        ? `检测到 BootLoader 内容摘要已变更（版本号同为 v${info.boot0Version}），将自动升级 Boot0 及应用固件，升级期间请勿拔出…`
        : `检测到需要升级 BootLoader（v${info.boot0Version} → v${manifest.boot0Version}）及应用固件，升级期间请勿拔出…`)
      : plan.needOnlyA
        ? (plan.reasonOnlyA === 'digest-changed'
          ? `检测到 OnlyA 固件内容已变更（版本号同为 v${info.appVersion}），正在自动更新…`
          : `检测到需要更新 OnlyA 固件（v${info.appVersion} → v${manifest.appVersion}）…`)
        : '设备固件已是最新版本，将直接写入配置…', { sn, info, plan })

    let boot0Bytes = null
    let copierBytes = null
    let onlyABytes = null

    if (plan.needBoot0 || plan.needOnlyA) {
      emit('downloading', 15, '正在从服务端获取并校验所需固件段…', { sn, info, plan })
      if (plan.needBoot0) {
        const [b0, cp] = await Promise.all([
          downloadPart('Boot0.bin', sn),
          downloadPart('Boot0Copier.bin', sn),
        ])
        boot0Bytes = b0
        copierBytes = cp
        verifySegmentHeader(boot0Bytes, 'CXB0')
        verifySegmentHeader(copierBytes, 'CXCP')
      }
      onlyABytes = await downloadPart('OnlyA.bin', sn)
      verifySegmentHeader(onlyABytes, 'CXA1')
    }

    if (plan.needBoot0 || plan.needOnlyA) {
      if (info.role !== 'recovery') {
        emit('enter_boot0', 20, '正在自动切换到 Boot0 恢复模式并重连…', { sn, info })
        try { await session.exchange(CH552_OP.ENTER_BOOT0, 0, session.nextNonce()) } catch (e) { if (e.rejected) throw e }
        await session.close()
        const pair = await waitSameCh552Device(hid, sn, i => i.role === 'recovery', {
          sleep, now, signal, timeoutMs: reconnectTimeoutMs, pollMs: reconnectPollMs,
        })
        session = pair.session
        info = pair.info
      }
      info = await session.holdBoot0(info)

      if (plan.needBoot0) {
        const txStage = session.nextNonce()
        await session.sendObject(
          CH552_OBJ.BOOT0_STAGE,
          boot0Bytes,
          txStage,
          crc16Ccitt(boot0Bytes),
          fletcher16(boot0Bytes),
          (done, total) => emit('upgrading_boot0', 22 + Math.round((done / total) * 20), `正在暂存新版 Boot0（${done}/${total} B）…`, { sn }),
        )
        emit('upgrading_boot0', 44, '正在校验暂存的 Boot0…', { sn })
        await session.exchange(CH552_OP.COMMIT, CH552_OBJ.BOOT0_STAGE, txStage)

        const txCopier = session.nextNonce()
        await session.sendObject(
          CH552_OBJ.BOOT0_COPIER,
          copierBytes,
          txCopier,
          crc16Ccitt(copierBytes),
          fletcher16(copierBytes),
          (done, total) => emit('upgrading_boot0', 45 + Math.round((done / total) * 7), `正在写入防断电 Boot0Copier（${done}/${total} B）…`, { sn }),
        )
        emit('upgrading_boot0', 53, '正在触发 Boot0 原子迁移并自动重启（切勿拔出设备）…', { sn })
        await session.exchange(CH552_OP.COMMIT, CH552_OBJ.BOOT0_COPIER, txCopier)
        try { await session.exchange(CH552_OP.APPLY_BOOT0, 0, session.nextNonce(), 0, 5) } catch (e) { if (e.rejected) throw e }
        await session.close()

        const pair = await waitSameCh552Device(hid, sn, i => i.role === 'recovery', {
          sleep, now, signal, timeoutMs: reconnectTimeoutMs, pollMs: reconnectPollMs,
        })
        session = pair.session
        info = await session.holdBoot0(pair.info)
        if (info.boot0Version !== manifest.boot0Version || info.boot0Abi !== manifest.boot0Abi) {
          throw new Error(`Boot0 升级后版本不符（期望 v${manifest.boot0Version}/ABI v${manifest.boot0Abi}，实际 v${info.boot0Version}/ABI v${info.boot0Abi}）`)
        }
        const targetBoot0Digest = normalizeDigestHex(manifest.boot0DigestHex || manifest.partitions?.boot0?.digestHex)
        if (targetBoot0Digest && info.boot0DigestHex && info.boot0DigestHex !== targetBoot0Digest) {
          throw new Error(`Boot0 升级后内容摘要不符（期望 ${targetBoot0Digest}，实际 ${info.boot0DigestHex}）`)
        }
        upgradedBoot0 = true
      }

      const onlyAStart = plan.needBoot0 ? 58 : 26
      const onlyASpan = plan.needBoot0 ? 22 : 48
      const txOnlyA = session.nextNonce()
      await session.sendObject(
        CH552_OBJ.ONLYA,
        onlyABytes,
        txOnlyA,
        crc16Ccitt(onlyABytes),
        fletcher16(onlyABytes),
        (done, total) => emit('flashing_onlya', onlyAStart + Math.round((done / total) * onlyASpan), `正在烧录 OnlyA 固件（${done}/${total} B）…`, { sn }),
      )
      emit('confirming_trial', 82, '正在校验 OnlyA 并进入 45 秒 WDT 试运行…', { sn })
      try { await session.exchange(CH552_OP.COMMIT, CH552_OBJ.ONLYA, txOnlyA) } catch (e) { if (e.rejected) throw e }
      await session.close()

      const pair = await waitSameCh552Device(hid, sn, i => i.role !== 'recovery', {
        sleep, now, signal, timeoutMs: reconnectTimeoutMs, pollMs: reconnectPollMs,
      })
      session = pair.session
      info = pair.info
      if (info.role === 'trial') {
        emit('confirming_trial', 86, 'OnlyA 试运行通信正常，正在提交确认…', { sn })
        await session.exchange(CH552_OP.CONFIRM_TRIAL, CH552_OBJ.ONLYA, info.tx, 0, 5)
        info = await session.queryInfo(sn)
      }
      if (info.role !== 'normal' || !info.confirmed) {
        throw new Error('OnlyA 试运行确认未完成，请重试')
      }
      upgradedOnlyA = true
    } else if (info.role === 'recovery') {
      emit('starting_app', 35, '设备处于恢复模式，正在切换到正常模式…', { sn })
      try { await session.exchange(CH552_OP.START_APP, 0, session.nextNonce()) } catch (e) { if (e.rejected) throw e }
      await session.close()
      const pair = await waitSameCh552Device(hid, sn, i => i.role !== 'recovery', {
        sleep, now, signal, timeoutMs: reconnectTimeoutMs, pollMs: reconnectPollMs,
      })
      session = pair.session
      info = pair.info
    }

    const txCfg = session.nextNonce()
    await session.sendObject(
      CH552_OBJ.CONFIG,
      encodedConfig.bytes,
      txCfg,
      encodedConfig.crc,
      0,
      (done, total) => emit('writing_config', 88 + Math.round((done / total) * 6), `正在写入命令配置与使用次数策略（${done}/${total} B）…`, { sn }),
    )
    await session.exchange(CH552_OP.COMMIT, CH552_OBJ.CONFIG, txCfg)

    if (encodedName) {
      const txName = session.nextNonce()
      await session.sendObject(
        CH552_OBJ.NAME,
        encodedName.bytes,
        txName,
        encodedName.crc,
        0,
        () => emit('writing_name', 95, '正在写入 USB 显示名称…', { sn }),
      )
      await session.exchange(CH552_OP.COMMIT, CH552_OBJ.NAME, txName)
    }

    emit('rebooting', 97, '写入校验完成，正在软重启设备使其立即生效…', { sn })
    try { await session.exchange(CH552_OP.REBOOT, 0, session.nextNonce()) } catch (e) { if (e.rejected) throw e }
    await session.close()

    emit('complete', 100, upgradedBoot0
      ? `已完成 Boot0 v${manifest.boot0Version} + OnlyA v${manifest.appVersion} 全自动升级并写入配置，设备已重启生效。`
      : upgradedOnlyA
        ? `已完成 OnlyA v${manifest.appVersion} 升级并写入配置，设备已重启生效。`
        : '配置已写入并校验完成，设备已重启生效。', { sn, info, upgradedBoot0, upgradedOnlyA })

    return {
      sn,
      info,
      authResult,
      upgradedBoot0,
      upgradedOnlyA,
      maxUses: encodedConfig.maxUses,
    }
  } finally {
    await session.close()
  }
}
