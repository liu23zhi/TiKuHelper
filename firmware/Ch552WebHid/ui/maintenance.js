;(() => {
  'use strict'
  const client = deviceClient
  const $ = id => document.getElementById(id)
  const text = (id, v) => { const el = $(id); if (el && el.textContent !== String(v)) el.textContent = String(v) }
  const show = (id, v) => { const el = $(id); if (el) el.hidden = !v }
  const supported = window.isSecureContext && typeof navigator.hid?.requestDevice === 'function'
  const release = client.release

  let state = {}
  let localMessage = '', localError = false, lastLog = '', busyLocal = false

  text('targetVersion', `v${release.version} (Boot0 v${release.boot0Version} ABI ${release.boot0Abi} / OnlyA v${release.appVersion})`)
  text('fullSha', release.fullImage.sha256)
  text('boot0Sha', release.partitions.boot0.sha256)
  text('onlyASha', release.partitions.onlyA.sha256)
  text('copierSha', release.partitions.copier.sha256)

  function log(msg) {
    if (!msg || msg === lastLog) return
    lastLog = msg
    const list = $('log')
    const li = document.createElement('li')
    const t = document.createElement('time')
    t.className = 'mono'
    t.textContent = new Date().toTimeString().slice(0, 8)
    const span = document.createElement('span')
    span.textContent = msg
    li.append(t, span)
    list.prepend(li)
    while (list.children.length > 50) list.lastElementChild.remove()
    text('logCount', `(${list.children.length})`)
  }

  function feedback(msg, isError = false) {
    localMessage = msg
    localError = isError
    announce()
  }

  function announce() {
    const unsupported = window.isSecureContext
      ? '当前浏览器不支持 WebHID，请使用桌面版 Chrome 或 Edge。'
      : '请通过 HTTPS 或 localhost 打开维护台以启用 WebHID。'
    const msg = !supported ? unsupported : state.error ? state.message : localMessage || state.message
    const err = !supported || state.error || Boolean(localMessage && localError)
    const prog = !err && state.busy && Number.isFinite(state.progress)
    show('feedback', Boolean(msg || prog))
    $('feedback').dataset.tone = err ? 'error' : state.pending ? 'warn' : 'info'
    text('status', msg || '')
    show('progress', prog)
    show('percent', prog)
    if (prog) {
      const pct = Math.round(Math.min(100, Math.max(0, state.progress)))
      $('progress').value = pct
      text('percent', `${pct}%`)
    }
    if (msg && (err || !state.busy)) log(msg)
  }

  async function act(fn) {
    if (state.busy || busyLocal) return
    busyLocal = true
    localMessage = ''
    localError = false
    render(state)
    try {
      await fn()
    } catch (e) {
      feedback(e?.message || '操作未完成，请核对设备状态。', true)
    } finally {
      busyLocal = false
      render(state)
    }
  }

  function render(next) {
    state = next
    const info = state.info
    const locked = Boolean(state.busy || busyLocal)
    const online = Boolean(info)
    const normal = Boolean(info && info.role === 'normal' && info.confirmed)
    const recovery = Boolean(info && info.role === 'recovery')
    const targetBoot0Digest = String(release.boot0DigestHex || release.partitions?.boot0?.digestHex || '').toUpperCase()
    const boot0DigestDiff = Boolean(
      info && targetBoot0Digest
      && info.boot0Version === release.boot0Version
      && info.boot0DigestHex !== targetBoot0Digest,
    )
    const needsBoot0 = Boolean(
      info && (info.boot0Version < release.boot0Version || info.boot0Abi !== release.boot0Abi || boot0DigestDiff),
    )

    document.body.dataset.state = state.pending ? 'pending' : locked ? 'busy' : info?.role || 'offline'
    text('roleBadge', !info ? '未连接' : recovery ? 'Boot0 恢复模式' : normal ? 'OnlyA 正常模式' : 'OnlyA 试运行')
    text('deviceTitle', !info ? '连接 CH552 辅助设备' : recovery ? `CH552 Boot0 (${info.id})` : `${info.name || release.defaultName} (${info.id})`)
    text('deviceSub', !info
      ? '请插入 CH552 并点击“连接设备”。此维护台仅限管理员，支持自动升级 Boot0、测试自定义固件以及下载 14 KiB 完整镜像。'
      : recovery
        ? (info.wiped ? '设备数据区已因次数耗尽或手动清空而擦除，仅保留 BootLoader，可直接重新烧录 OnlyA。'
          : '已锁定 Boot0 恢复窗口，可直接升级 Boot0 或烧录 OnlyA 固件。')
        : `Boot0 v${info.boot0Version} (ABI ${info.boot0Abi}) · OnlyA v${info.appVersion} · ${info.maxUses ? `剩余 ${info.remainingUses}/${info.maxUses} 次` : '使用次数不限'}`)

    show('btnConnect', !online)
    $('btnConnect').disabled = locked || !supported
    show('btnRefresh', online)
    $('btnRefresh').disabled = locked
    show('btnEnterBoot0', online && !recovery)
    $('btnEnterBoot0').disabled = locked
    show('btnStartApp', recovery && info.confirmed)
    $('btnStartApp').disabled = locked
    show('btnReboot', online)
    $('btnReboot').disabled = locked
    show('btnDisconnect', online)
    $('btnDisconnect').disabled = locked

    show('readings', online)
    if (info) {
      text('valSn', info.id)
      text('valBoot0', `v${info.boot0Version} / ABI ${info.boot0Abi}`)
      text('valOnlyA', info.appValid ? `v${info.appVersion} (${info.confirmed ? '已确认' : '试运行'})` : (info.wiped ? '已清空' : '无有效应用'))
      text('valUses', info.role === 'recovery' ? '—' : (info.maxUses ? `${info.remainingUses} / ${info.maxUses}` : '无限'))
      text('valCfg', info.role === 'recovery' ? '—' : (info.configValid ? `${info.configAction === 1 ? '命令模式' : '默认网址'} (${info.configLength} B)` : '未初始化'))
      text('valName', info.name || release.defaultName)
    }

    const ok5v = $('confirm5v').checked
    text('officialPlanHint', !info
      ? '连接设备后将自动检测是否需要先暂存升级 Boot0，再烧录 OnlyA。'
      : needsBoot0
        ? (boot0DigestDiff
          ? `检测到设备 Boot0 内容摘要与目标镜像不一致（版本号同为 v${info.boot0Version}），将自动通过临时暂存区 + Boot0Copier 更新 Boot0，再烧录 OnlyA。`
          : `检测到设备 Boot0 v${info.boot0Version} 低于目标 v${release.boot0Version}，将自动通过临时暂存区 + Boot0Copier 升级 Boot0，再烧录 OnlyA。`)
        : `设备 Boot0 v${info.boot0Version} 内容与目标一致；可直接更新 OnlyA v${release.appVersion}，也可勾选下方强制刷新 Boot0（测试模式不限版本号）。`)
    $('btnInstallOfficial').disabled = !online || locked || !ok5v
    $('btnWipeData').disabled = !online || locked || !ok5v

    // Custom test firmware panel
    const c = state.custom
    show('customMeta', Boolean(c))
    if (c) {
      text('customFileName', c.fileName)
      text('customKind', c.kind === 'full' ? '完整 14 KiB 镜像 (Boot0 + OnlyA)' : c.kind === 'boot0' ? '仅 Boot0 (6656 B)' : '仅 OnlyA (5632 B)')
      text('customVers', `Boot0 ${c.boot0Version !== null ? 'v' + c.boot0Version : '—'} / ABI ${c.boot0Abi ?? '—'} / OnlyA ${c.appVersion !== null ? 'v' + c.appVersion : '—'}`)
      text('customSha', c.sha256)
      show('customIncludeBoot0Wrap', c.kind === 'full')
    }
    $('btnFlashCustom').disabled = !online || locked || !ok5v || !c

    // Settings panel (OnlyA normal mode)
    $('nameInput').disabled = !normal || locked
    $('cfgAction').disabled = !normal || locked
    $('cfgCmd').disabled = !normal || locked || $('cfgAction').value === '0'
    $('cfgMaxUses').disabled = !normal || locked
    $('btnSaveName').disabled = !normal || locked || !ok5v
    $('btnResetName').disabled = !normal || locked || !ok5v
    $('btnSaveCfg').disabled = !normal || locked || !ok5v
    if (normal && info.settingsKnown) {
      if (!$('nameInput').dataset.dirty) $('nameInput').value = info.name || ''
      if (!$('cfgCmd').dataset.dirty) {
        $('cfgAction').value = String(info.configAction || 0)
        $('cfgCmd').value = info.configText || ''
        $('cfgMaxUses').value = String(info.maxUses || 0)
      }
    }
    text('cfgBytes', `${$('cfgCmd').value.length} / 2032 B`)
    announce()
  }

  $('btnConnect').onclick = () => act(() => client.connect())
  $('btnRefresh').onclick = () => act(() => client.refresh())
  $('btnEnterBoot0').onclick = () => act(() => client.enterBoot0())
  $('btnStartApp').onclick = () => act(() => client.startApp())
  $('btnReboot').onclick = () => act(() => client.reboot())
  $('btnDisconnect').onclick = () => client.disconnect()

  $('confirm5v').onchange = () => render(state)
  $('btnInstallOfficial').onclick = () => act(() => client.installOfficial({ forceBoot0: $('forceBoot0').checked }))
  $('btnWipeData').onclick = () => act(() => client.wipeData())

  $('btnPickCustom').onclick = () => $('customFile').click()
  $('customFile').onchange = () => {
    const file = $('customFile').files[0]
    $('customFile').value = ''
    if (!file) return
    act(async () => {
      const meta = await client.inspectCustomFirmware(file)
      feedback(`自定义固件「${meta.fileName}」头校验与双摘要通过，可开始测试烧录。`)
    })
  }
  $('btnClearCustom').onclick = () => { client.clearCustomFirmware(); feedback('已清除自定义测试固件。') }
  $('btnFlashCustom').onclick = () => act(() => client.flashCustomFirmware({ includeBoot0: $('customIncludeBoot0').checked }))

  $('nameInput').oninput = () => { $('nameInput').dataset.dirty = '1' }
  $('cfgAction').onchange = () => { $('cfgCmd').dataset.dirty = '1'; render(state) }
  $('cfgCmd').oninput = () => { $('cfgCmd').dataset.dirty = '1'; render(state) }
  $('cfgMaxUses').oninput = () => { $('cfgCmd').dataset.dirty = '1' }

  $('btnSaveName').onclick = () => act(async () => {
    await client.saveName($('nameInput').value)
    delete $('nameInput').dataset.dirty
  })
  $('btnResetName').onclick = () => act(async () => {
    await client.saveName('')
    delete $('nameInput').dataset.dirty
  })
  $('btnSaveCfg').onclick = () => act(async () => {
    const action = Number($('cfgAction').value)
    await client.saveConfig({
      action,
      format: action === 1 ? 1 : 0,
      command: $('cfgCmd').value,
      maxUses: Number($('cfgMaxUses').value) || 0,
    })
    delete $('cfgCmd').dataset.dirty
  })

  $('btnDownloadBin').onclick = () => {
    client.downloadFullBin()
    feedback('已导出完整 14 KiB Ch552WebHid.bin（可用于 WCHISPStudio 极端救砖）。')
  }
  $('btnDownloadHex').onclick = () => {
    client.downloadFullHex()
    feedback('已导出完整 Intel HEX 固件。')
  }
  $('btnClearLog').onclick = () => { lastLog = ''; $('log').replaceChildren(); text('logCount', '') }

  client.subscribe(render)
})()
