;(() => {
  'use strict'
  const client = deviceClient
  const $ = id => document.getElementById(id)
  function text(id, value) {
    const node = $(id)
    if (node.textContent !== String(value)) node.textContent = value
  }
  const show = (id, visible) => { $(id).hidden = !visible }
  const encoder = new TextEncoder()
  const supported = window.isSecureContext && typeof navigator.hid?.requestDevice === 'function'
  const release = client.release
  const pair = item => item.boot1 && item.app ? 'v' + item.boot1 + ' / v' + item.app : '—'
  const seconds = release.windowMs / 1000
  const unsupported = window.isSecureContext
    ? '此浏览器无法使用 WebHID。请用桌面版 Chrome 或 Edge 打开。'
    : '当前页面不在安全环境中，请用 HTTPS 或 localhost 打开。'
  let state = {}
  let panel = ''
  let packageRejected = false
  let pendingChange = null
  let identity = ''
  let lastName, lastConfig, lastBeat, pulseTimer
  let action = ''
  let localMessage = ''
  let localError = false
  let lastLog = ''

  text('board', release.board)
  text('target', 'v' + release.version)
  text('targetVersions', pair(release))
  text('bytes', release.bytes.toLocaleString() + ' B')
  text('layout', release.layout)
  text('hash', release.sha256)
  text('releaseHint', '安装 v' + release.version + ' · Boot1 与心跳应用')
  text('windowHelp', '如正常模式没有响应，请点「修复设备」，按网页提示重新插拔。上电后约 ' + seconds + ' 秒内选择 CH552 Recovery。若错过窗口，可重新尝试。')

  function log(message) {
    if (!message || message === lastLog) return
    lastLog = message
    const list = $('log'), li = document.createElement('li'), time = document.createElement('time')
    time.className = 'mono'
    time.textContent = new Date().toTimeString().slice(0, 8)
    const detail = document.createElement('span')
    detail.textContent = message
    li.append(time, detail)
    list.prepend(li)
    while (list.children.length > 40) list.lastElementChild.remove()
    text('logCount', list.children.length)
    $('clearLog').disabled = false
  }

  function announce() {
    const message = !supported ? unsupported : state.error ? state.message : localMessage || state.message
    const error = !supported || state.error || (localMessage && localError)
    const progressing = !error && state.busy && Number.isFinite(state.progress)
    show('feedback', Boolean(message || progressing))
    $('feedback').dataset.tone = error ? 'error' : state.pending ? 'warn' : 'info'
    text('status', message || '')
    show('progress', progressing)
    show('percent', progressing)
    if (progressing) {
      const value = Math.round(Math.min(100, Math.max(0, state.progress)))
      $('progress').value = value
      text('percent', value + '%')
    }
    if (error || !state.busy) log(message)
  }

  function resetChecks() {
    $('single').checked = false
    $('supply').checked = false
    $('settingsSupply').checked = false
  }

  function cancelChange() {
    pendingChange = null
    $('settingsSupply').checked = false
    show('savePanel', false)
  }

  const locked = () => Boolean(state.busy || action)
  const ready = () => supported && !locked() && !state.pending
  const canStart = () => state.info?.role === 'recovery' && state.info.valid && state.info.confirmed
  const canEdit = () => ready() && state.info?.role === 'normal' && state.info.confirmed && state.info.valid && state.info.settingsKnown
  const canInstall = () => ready() && state.info?.canInstall && state.info.role !== 'trial' && !packageRejected

  function validate(id, error) {
    $(id).setAttribute('aria-invalid', String(Boolean(error)))
    text(id + 'Error', error)
    show(id + 'Error', Boolean(error))
  }

  function controls() {
    const info = state.info
    const busy = locked()
    const pending = state.pending
    const online = Boolean(info)
    const editing = canEdit()
    show('connect', !online || pending)
    text('connect', pending ? '重新选择同一设备' : '连接设备')
    $('connect').disabled = busy || !supported
    show('start', canStart() && !pending)
    $('start').disabled = !ready()
    show('disconnect', online || pending)
    $('disconnect').disabled = busy && !pending
    text('disconnect', pending ? '取消等待' : '断开连接')
    show('refresh', online && !pending)
    $('refresh').disabled = busy
    for (const id of ['update', 'repair', 'openPackage', 'savePackage', 'builtIn']) $(id).disabled = busy || pending
    $('recover').disabled = !ready()
    show('consent', Boolean(canInstall()))
    $('install').disabled = !canInstall() || !$('supply').checked || !$('single').checked
    $('name').disabled = $('config').disabled = !editing
    const rawName = $('name').value
    const name = rawName.trim()
    const config = $('config').value
    const count = encoder.encode(config).length
    text('nameMeter', name.length + ' / 32')
    text('configMeter', count + ' / ' + release.maxConfig + ' B')
    const nameError = !name ? '请填写名称，或点「恢复默认名称」。'
      : /[\u0000-\u001f\u007f-\u009f\u2028\u2029\ud800-\udfff]/u.test(rawName) ? '名称含有控制字符或不完整的字符。'
      : name.length > 32 ? '名称超过 32 个 UTF-16 码元，请缩短。' : ''
    const configError = count > release.maxConfig ? '超出 ' + (count - release.maxConfig) + ' 字节，请缩短文本。'
      : /[\ud800-\udfff]/u.test(config) ? '诊断文本中有不完整的字符。' : ''
    validate('name', nameError)
    validate('config', configError)
    $('saveName').disabled = !editing || Boolean(nameError) || name === lastName
    $('defaultName').disabled = !editing || lastName === release.defaultName
    $('saveConfig').disabled = !editing || Boolean(configError) || (info.configValid && config === lastConfig)
    $('commitSettings').disabled = !editing || !pendingChange || !$('settingsSupply').checked
  }

  function render(next) {
    state = next
    const info = state.info
    const recovery = info?.role === 'recovery'
    const normal = info?.role === 'normal' && info.confirmed && info.valid
    const identityKey = info && [info.id, info.role, info.generation, info.version,
      info.valid, info.confirmed, info.settingsKnown, info.configValid, info.canInstall].join('/')
    if (identity !== identityKey) {
      identity = identityKey
      cancelChange()
      resetChecks()
      lastName = lastConfig = lastBeat = undefined
      $('name').value = $('config').value = ''
      text('currentName', '')
      text('currentConfig', '')
      localMessage = ''
    }

    document.body.dataset.state = state.pending ? 'pending' : state.busy ? 'busy' : info?.role || 'offline'
    text('role', state.pending ? '等待重新连接' : !info ? '未连接' : recovery ? 'Boot0 恢复模式' :
      normal ? (info.configValid ? '正常模式' : '配置待修复') : '试运行待确认')
    text('device', state.pending ? '请核对原设备' : !info ? '连接你的 CH552' :
      recovery ? 'CH552 Recovery' : info.name || release.defaultName)
    text('intro', state.pending ? '模式切换后，请重新授权同一台设备。核对完成前不要重复写入。'
      : !info ? '用 USB 数据线接入设备，在浏览器弹窗中选择对应的 CH552。连接不会写入固件或配置。'
      : recovery ? (info.valid ? '已连接固定恢复程序，请先核对设备标识与版本。' : '当前应用不可用，请在此模式安装配套整包。')
      : !normal ? '完成同机、同版本的通信确认后才能结束试运行。'
      : '整包 v' + info.version + ' 已确认 · 启动记录 ' + info.generation)
    show('readings', Boolean(info))
    if (info) {
      text('uid', info.id)
      text('versions', pair(info))
      text('beat', normal && info.configValid ? info.beats : '—')
      text('period', normal && info.configValid && info.period ? info.period + ' ms' : '—')
      if (normal && info.configValid && lastBeat !== undefined && info.beats !== lastBeat) {
        clearTimeout(pulseTimer)
        $('pulse').classList.add('live')
        pulseTimer = setTimeout(() => $('pulse').classList.remove('live'), 180)
      }
      lastBeat = info.beats
    }

    const known = normal && info.settingsKnown
    show('fields', Boolean(known))
    text('settingsHint', !normal ? '连接已确认的正常设备后，可单独修改显示名称和诊断文本。'
      : !known ? '暂未读到设置。请刷新或重新连接后再试。'
      : !info.configValid ? '配置损坏或尚未初始化。请重新写入诊断文本，留空也可以。'
      : '可单独保存各项设置。完成后会自动读回，也可以通过「刷新」再次核对。')
    if (known) {
      const name = info.name || release.defaultName
      const value = info.configValid ? info.config ?? '' : ''
      if (name !== lastName) { lastName = name; $('name').value = name; cancelChange() }
      if (value !== lastConfig) { lastConfig = value; $('config').value = value; cancelChange() }
      text('currentName', name)
      text('currentConfig', info.configValid ? (value || '（空）') : '（无有效配置）')
    }

    text('recover', recovery ? '查看恢复包' : info ? '切换到恢复模式' : '等待修复设备')
    text('repairHelp', recovery ? '已连接固定恢复程序。请检查设备标识和整包版本，再继续修复。'
      : info ? '先向当前设备请求切换模式。如果连接无响应，请断开后按提示重新接入。'
      : '先点下方按钮，再按提示重新插拔目标设备。只连接一台待修复设备，上电后约 ' + seconds + ' 秒内选择 CH552 Recovery。')
    text('install', recovery ? '确认修复' : '确认更新')
    text('installHint', packageRejected ? '导入失败。请重新导入配套包，或明确选择使用内置包。'
      : !info ? '请先连接并识别设备。'
      : state.pending || info.role === 'trial' ? '请先完成当前设备的重新连接与试运行确认。'
      : info.canInstall ? '本次将向设备 ' + info.id + ' 安装整包 v' + release.version + '。'
      : info.valid && info.confirmed && info.version === release.version
        ? '设备已确认此版本，无需重复写入。' : '当前设备不允许安装此包。请核对设备、版本和恢复状态。')
    controls()
    announce()
  }

  function selectPanel(id) {
    panel = id
    show('repairPanel', id === 'repair')
    show('firmware', id === 'update')
    $('update').setAttribute('aria-expanded', String(id === 'update'))
    $('repair').setAttribute('aria-expanded', String(id === 'repair'))
    cancelChange()
    resetChecks()
    controls()
    if (id) {
      $(id + 'Title').focus({ preventScroll: true })
      $(id === 'update' ? 'firmware' : 'repairPanel').scrollIntoView({ block: 'nearest' })
    }
  }

  function feedback(message, isError) {
    localMessage = message
    localError = isError
    announce()
    if (message) $('feedback').scrollIntoView({ block: 'nearest' })
  }

  async function perform(name, fn) {
    if (locked()) return
    action = name
    resetChecks()
    cancelChange()
    feedback('', false)
    controls()
    try {
      await fn()
    } catch (err) {
      feedback(err.message || '操作未完成。请重新连接并核对状态。', true)
    } finally {
      action = ''
      render(state)
      if (name !== 'package' && (state.error || state.pending || state.message)) $('feedback').scrollIntoView({ block: 'nearest' })
    }
  }

  $('connect').onclick = () => perform('connect', () => state.pending ? client.resume() : client.connect())
  $('start').onclick = () => {
    if (ready() && canStart()) perform('start', () => client.start())
  }
  $('disconnect').onclick = async () => {
    if (!state.pending) return perform('disconnect', () => client.disconnect())
    try { await client.disconnect() } catch (err) { feedback(err.message, true) }
  }
  $('refresh').onclick = () => perform('refresh', () => client.refresh())
  for (const id of ['update', 'repair']) {
    $(id).onclick = () => selectPanel(panel === id ? '' : id)
  }
  for (const button of document.querySelectorAll('[data-close]')) {
    button.onclick = () => {
      const previous = panel
      selectPanel('')
      $(previous).focus()
    }
  }
  $('recover').onclick = async () => {
    if (state.info?.role !== 'recovery') await perform('repair', () => client.repair())
    if (state.info?.role === 'recovery' && !state.pending) selectPanel('update')
  }
  for (const id of ['supply', 'single', 'settingsSupply']) $(id).onchange = controls
  $('install').onclick = () => {
    if (!canInstall() || !$('supply').checked || !$('single').checked || panel !== 'update') return
    selectPanel('')
    perform('install', () => client.install())
  }

  $('savePackage').onclick = () => perform('package', async () => {
    await client.savePackage()
    feedback('已请求保存离线恢复包，请检查浏览器下载记录。', false)
  })
  $('openPackage').onclick = () => { resetChecks(); controls(); $('packageFile').click() }
  $('packageFile').onchange = () => {
    const file = $('packageFile').files[0]
    $('packageFile').value = ''
    if (!file || locked() || state.pending) return
    perform('package', async () => {
      packageRejected = true
      try {
        await client.importPackage(file)
        packageRejected = false
        feedback('离线包校验通过，请核对目标设备与版本。', false)
      } finally {
        show('builtIn', packageRejected)
      }
    })
  }
  $('builtIn').onclick = () => {
    client.useBuiltIn()
    packageRejected = false
    resetChecks()
    feedback('已选择当前页面内置的配套恢复包。', false)
    render(state)
    show('builtIn', false)
  }

  for (const id of ['name', 'config']) $(id).oninput = () => { cancelChange(); controls() }
  function planChange(field, value, trigger) {
    if (!canEdit() || $(trigger).disabled) return
    selectPanel('')
    pendingChange = { identity, field, value, trigger }
    text('change', '设备 ' + state.info.id + ' · ' + (field === 'name' ?
      value ? '将显示名称改为“' + value + '”' : '将恢复默认显示名称。' :
      '将替换诊断文本，共 ' + encoder.encode(value).length + ' 字节。'))
    show('savePanel', true)
    $('saveTitle').focus({ preventScroll: true })
    $('savePanel').scrollIntoView({ block: 'nearest' })
  }
  $('saveName').onclick = () => planChange('name', $('name').value.trim(), 'saveName')
  $('defaultName').onclick = () => planChange('name', '', 'defaultName')
  $('saveConfig').onclick = () => planChange('config', $('config').value, 'saveConfig')
  $('cancelSettings').onclick = () => {
    const trigger = pendingChange?.trigger
    cancelChange()
    if (trigger) $(trigger).focus()
  }
  $('commitSettings').onclick = () => {
    const change = pendingChange
    if (!change || change.identity !== identity || !canEdit() || !$('settingsSupply').checked) return
    perform('save', () => change.field === 'name' ? client.saveName(change.value) : client.saveConfig(change.value))
  }
  $('settings').ontoggle = () => { if (!$('settings').open) cancelChange() }
  $('clearLog').onclick = () => {
    lastLog = ''
    $('log').replaceChildren()
    text('logCount', '')
    $('clearLog').disabled = true
  }
  $('clearLog').disabled = true
  client.subscribe(render)
  if (document.body.dataset.repair === 'true') selectPanel('repair')
})()
