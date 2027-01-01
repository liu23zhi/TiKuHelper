'use strict'

// Both the local file and the site use the same closed, offline release package.
const deviceClient = (() => {
  const bundle = /*__PACKAGE__*/{}
  const release = Object.freeze(bundle.manifest)
  let selectedPackage = bundle
  const bus = navigator.hid
  const filter = { vendorId: release.vid, productId: release.pid, usagePage: release.usagePage, usage: release.usage }
  const [INFO, HOLD, ENTER, BEGIN, DATA, COMMIT, CONFIRM, READ, CANCEL, START, TRY] = [1,2,3,4,5,6,7,8,9,10,11]
  const SYSTEM = 1, CONFIG = 2, NAME = 3
  const reasons = ['', '报告损坏', '设备、板型或对象不匹配', '事务不匹配、顺序错误或设备忙',
    '需要确认供电', '写入或读回失败', '设备拒绝未批准或损坏的内容', '设备已安装此版本', '当前状态不允许此操作']
  const sleep = ms => new Promise(resolve => setTimeout(resolve, ms))
  const hex = bytes => Array.from(bytes, v => v.toString(16).padStart(2, '0')).join('')
  const fromHex = s => Uint8Array.from(s.match(/../g), x => parseInt(x, 16))
  const word = (p, at) => p[at] | p[at + 1] << 8
  const put = (p, at, v) => { p[at] = v; p[at+1] = v >>> 8 }
  let counter = crypto.getRandomValues(new Uint16Array(1))[0]
  const nonce = () => (counter = counter % 65535 + 1)
  const listeners = new Set()
  let current, pending, polling, timer, sequence = 0, epoch = 0
  let state = { info: null, message: '', busy: false, progress: null, error: false, pending: false }
  const notify = changes => {
    state = { ...state, ...changes, pending: Boolean(pending) }
    for (const fn of listeners) fn(state)
  }
  function fail(message) { throw new Error(message) }
  function crc16(bytes) {
    let sum = 0xffff
    for (const b of bytes) {
      sum ^= b << 8
      for (let n = 0; n < 8; ++n) sum = ((sum << 1) ^ ((sum & 0x8000) ? 0x1021 : 0)) & 65535
    }
    return sum
  }
  function matches(device) {
    return device.vendorId === filter.vendorId && device.productId === filter.productId &&
      device.collections?.some(c => c.usagePage === filter.usagePage && c.usage === filter.usage)
  }
  async function checkedImage(source) {
    if (!source || !source.manifest || Object.keys(source.manifest).length !== Object.keys(release).length ||
        Object.keys(release).some(k => source.manifest[k] !== release[k]) || typeof source.image !== 'string' || source.image.length !== bundle.image.length)
      fail('该包不在本页批准目录中，请使用同板型的配套恢复包。')
    let data
    try { data = Uint8Array.from(atob(source.image), c => c.charCodeAt(0)) }
    catch { fail('恢复包编码错误，未写入。') }
    if (data.length !== release.bytes || hex(new Uint8Array(await crypto.subtle.digest('SHA-256', data))) !== release.sha256)
      fail('整包摘要或长度不符，没有执行写入。')
    return data
  }

  function close() {
    const previous = current
    current = null
    clearTimeout(timer)
    previous?.stop?.()
    if (previous?.device.opened) previous.device.close().catch(() => {})
  }
  function live(s) {
    if (!s || current !== s || s.epoch !== epoch) fail('连接已变更，请重新核对设备。')
  }
  // One in-flight command. Reject old device events, truncated reports and stale ACKs.
  function exchange(s, op, obj=0, tx=0, pos=0, count=0, payload, crc=0) {
    live(s)
    const { device } = s
    if (!device.opened || s.stop) fail('设备忙或已断开。')
    const packet = new Uint8Array(32)
    packet.set([84,75,release.protocol,op])
    put(packet,4,++sequence)
    packet[6] = obj
    packet[7] = count
    put(packet,8,pos)
    put(packet,10,tx)
    if (op === DATA) packet.set(payload,12)
    else if (op !== INFO) {
      packet.set(fromHex(s.id),12)
      if (payload) packet.set(payload,16)
    }
    put(packet,28,crc)
    put(packet,30,crc16(packet.subarray(0,30)))
    return new Promise((resolve,reject) => {
      function finish(error, value) {
        if (s.stop !== cancel) return
        clearTimeout(expiry)
        device.removeEventListener('inputreport', receive)
        s.stop = null
        if (error) reject(error)
        else resolve(value)
      }
      const cancel = () => finish(new Error('设备连接中断，请先重新读取状态。'))
      function receive(event) {
        if (s !== current || event.reportId !== 0 || event.data.byteLength !== 32) return
        const p = new Uint8Array(event.data.buffer,event.data.byteOffset,32).slice()
        if (word(p,0) !== word(packet,0) || p[2] !== release.protocol || p[3] !== (op|128) ||
            word(p,4) !== word(packet,4) || (op !== INFO && word(p,10) !== tx)) return
        if (word(p,30) !== crc16(p.subarray(0,30))) return finish(new Error('设备应答校验失败。'))
        if (p[6]) return finish(Object.assign(new Error(reasons[p[6]] || '设备拒绝请求'), { rejected:true }))
        finish(null,p)
      }
      const expiry = setTimeout(() => finish(new Error('设备未应答，请重新连接确认状态。')),
        op === COMMIT && obj === SYSTEM ? 20000 : 2200)
      s.stop = cancel
      device.addEventListener('inputreport', receive)
      try { device.sendReport(0,packet).catch(cancel) } catch { cancel() }
    })
  }

  async function query(s) {
    const p = await exchange(s, INFO)
    live(s)
    const id = hex(p.slice(12,16)).toUpperCase(), role = ['recovery','trial','normal'][p[7]&3]
    const version = p[21], phase = p[20], generation = word(p,8), tx = word(p,10)
    if (!role || p[23] !== 0x52 || word(p,16) !== release.base || word(p,18) !== release.bytes ||
        /^(00000000|FFFFFFFF)$/.test(id) || (s.id && id !== s.id) || (pending && id !== pending.id))
      throw Object.assign(new Error('设备标识或固件布局不匹配，请重新选择原设备。'), { mismatch:true })
    if (phase > 3 || version > release.version || (role !== 'recovery' && !version) ||
        (role === 'normal' && phase !== 3) || (role === 'trial' && phase !== 2))
      fail('设备报告的版本或启动状态异常。')
    s.id = id
    const valid = version > 0, confirmed = valid && phase === 3
    const boot1 = p[22] >> 4, app = (p[22] >> 2) & 3, active = p[22] & 3
    if (boot1 !== version || app !== version) fail('Boot1 和应用的组合不在批准目录中。')
    const info = {id,role,version,boot1,app,valid,confirmed,generation,tx,
      settingsKnown:false,configValid:false,config:'',name:'',active,
      canInstall:!active && role !== 'trial' && !(confirmed && version === release.version)}
    if (role === 'recovery') {
      if (hex(p.slice(26,30)) !== release.sha256.slice(0,8)) fail('此设备使用另一代恢复目录，请使用原配维护页。')
      info.window = word(p,24)
    } else {
      const nameLength = (p[7] >> 2)*2, configLength = word(p,24)
      if (nameLength > 64 || (configLength !== 65535 && configLength > release.maxConfig)) fail('设置长度不合法。')
      Object.assign(info,{nameLength,configLength,configCrc:word(p,26),configValid:configLength !== 65535,
        beats:word(p,28),period:version === 1 ? 1000 : 250})
    }
    return info
  }
  async function read(s,obj,length) {
    const tx = nonce(), bytes = new Uint8Array(length)
    for (let pos=0; pos<length; pos+=16) {
      const n = Math.min(16,length-pos)
      const p = await exchange(s,READ,obj,tx,pos,n)
      if (word(p,8) !== pos) fail('读取偏移不匹配。')
      bytes.set(p.subarray(12,12+n),pos)
    }
    return bytes
  }
  async function settings(s,info) {
    if (info.role === 'recovery' || info.active) return info
    const name = await read(s,NAME,info.nameLength)
    info.name = name.length ? new TextDecoder('utf-16le',{fatal:true}).decode(name) : release.defaultName
    if (info.configValid) {
      const config = await read(s,CONFIG,info.configLength)
      if (crc16(config) !== info.configCrc) fail('诊断文本读回校验失败。')
      try { info.config = new TextDecoder('utf-8',{fatal:true,ignoreBOM:true}).decode(config) }
      catch { info.configValid = false }
    }
    info.settingsKnown = true
    return info
  }
  function sameSettings(before, after) {
    if (before?.settingsKnown && (!after.settingsKnown || before.name !== after.name ||
        before.configValid !== after.configValid || before.config !== after.config)) fail('用户数据核对不一致，请检查设备设置。')
  }
  async function identify(device,ticket) {
    if (!matches(device) || device.opened) fail('选择的设备不匹配或已被占用。')
    if (ticket !== epoch) fail('已取消等待。')
    const s = current = { device, epoch:ticket }
    try {
      await device.open()
      live(s)
      const info = await query(s)
      return {s,info}
    } catch (e) {
      if (s === current) close()
      else if (device.opened && current?.device !== device) device.close().catch(() => {})
      throw e
    }
  }
  function selected(list) {
    if (list.length !== 1) fail(list.length ? '请只选择一台设备。' : '没有选择设备，未写入。')
    return list[0]
  }
  async function choose(ticket) {
    if (!bus?.requestDevice || !window.isSecureContext) fail('请使用支持 WebHID 的桌面浏览器和安全页面。')
    return identify(selected(await bus.requestDevice({filters:[filter]})),ticket)
  }
  async function hold(s,info) {
    if (info.role !== 'recovery') fail('当前设备还没有进入恢复模式。')
    await exchange(s,HOLD,0,nonce())
    const checked = await query(s)
    if (checked.role !== 'recovery' || checked.window) fail('未能保持恢复模式，请重新插拔。')
    return checked
  }

  async function write(s,obj,bytes,tx) {
    const pin = obj === SYSTEM ? fromHex(release.sha256.slice(0,24)) : undefined
    const begin = await exchange(s,BEGIN,obj,tx,bytes.length,5,pin,crc16(bytes))
    if (word(begin,8) !== 0) fail('起始偏移异常。')
    try {
      for (let pos=0;pos<bytes.length;pos+=16) {
        const chunk = bytes.subarray(pos,pos+16)
        const ack = await exchange(s,DATA,obj,tx,pos,chunk.length,chunk)
        if (word(ack,8) !== pos+chunk.length) fail('写入偏移与设备确认不符。')
        if (!(pos % 128)) notify({progress: 5 + 75*pos/bytes.length})
      }
    } catch (error) {
      if (s === current) await exchange(s,CANCEL,obj,tx).catch(() => {})
      throw error
    }
  }
  function done(s,info,message) {
    live(s)
    pending = null
    notify({info,message,progress:null,error:false})
  }

  // Re-enumeration is expected. No automatic choice when more than one device matches.
  async function reconnect(plan, fromChooser=false) {
    const ticket = epoch
    pending = plan
    close()
    notify({info:null,message:'等待设备重新枚举，正在核对同一台 CH552…',progress:null})
    const end = Date.now()+16000
    while (ticket === epoch && Date.now()<end) {
      let pair
      if (fromChooser) pair = await choose(ticket)
      else {
        await sleep(350)
        if (ticket !== epoch || !bus.getDevices) break
        const list = (await bus.getDevices()).filter(matches)
        if (list.length > 1) break
        if (!list.length) continue
        try { pair = await identify(list[0],ticket) }
        catch (error) {
          if (error.mismatch) throw error
          continue
        }
      }
      const {s,info} = pair
      live(s)
      if (plan.to === 'boot' && info.role === 'recovery') {
        const recovery = await hold(s,info)
        pending = null
        if (plan.update) {
          if (recovery.generation !== plan.before.generation || recovery.version !== plan.before.version)
            fail('切换前后启动记录不一致，请重新核对设备。')
          return program(s,recovery,plan.before,plan.bytes)
        }
        return done(s,recovery,'已与同一台设备的固定恢复层建立连接。')
      }
      if (plan.to === 'trial' && info.role !== 'recovery') return confirmTrial(s,info,plan)
      if (plan.confirmedTx && info.role === 'trial') {
        if (info.tx !== plan.confirmedTx || info.generation !== plan.generation || info.version !== release.version)
          fail('试运行信息与本次安装不匹配，请重新检查设备。')
        // A failed send is not proof of a failed commit. Only the user's next
        // selection may retry confirmation, never the image transfer.
        if (fromChooser) return confirmTrial(s,info,plan)
        close()
        return notify({message:'原设备仍在试运行。请重新选择同一设备继续确认，或取消等待并进入修复。'})
      }
      if (plan.to === 'normal' && info.role === 'normal' && info.confirmed) {
        if (plan.confirmedTx && (plan.confirmedTx !== info.tx || info.version !== release.version ||
            info.generation !== ((plan.generation+1)&65535))) fail('确认回执与本次安装不匹配，请重新检查设备。')
        const after = await settings(s,info)
        sameSettings(plan.before,after)
        return done(s,after,plan.message)
      }
      close()
      if (fromChooser) break
    }
    if (ticket !== epoch) return
    notify({message:'请重新选择原设备完成核对。连接失败时可取消等待，重新插拔后进入修复。'})
  }

  async function transition(s,op,obj,tx,plan,bytes) {
    pending = plan
    try {
      await exchange(s,op,obj,tx,bytes?.length || 0,bytes ? 5 : 0,bytes ? fromHex(release.sha256.slice(0,24)) : undefined)
    } catch (error) {
      if (s.epoch !== epoch) throw error
      if (error.rejected) { pending = null; throw error }
      // The last ACK may be lost during detach. Only read the next state; never replay the write.
    }
    if (s.epoch === epoch) return reconnect(plan)
  }
  async function confirmTrial(s,info,plan) {
    if (info.tx !== plan.tx || info.version !== release.version ||
        info.generation !== ((plan.generation + (info.confirmed ? 1 : 0)) & 65535))
      fail('并非本次试运行，已停止确认。请重新核对设备。')
    sameSettings(plan.before,await settings(s,info))
    if (info.role === 'trial') {
      notify({message:'试运行通信正常，正在确认本次版本…',progress:95})
      try { await exchange(s,CONFIRM,SYSTEM,plan.tx,0,5) }
      catch (error) {
        if (error.rejected || s.epoch !== epoch) throw error
        return reconnect({...plan,to:'normal',confirmedTx:plan.tx,message:'已重新查询确认状态。'})
      }
      try { info = await settings(s,await query(s)) }
      catch (error) {
        if (s.epoch !== epoch || error.mismatch) throw error
        return reconnect({...plan,to:'normal',confirmedTx:plan.tx,message:'已重新查询确认状态。'})
      }
    }
    if (info.role !== 'normal' || !info.confirmed || info.tx !== plan.tx ||
        info.generation !== ((plan.generation+1)&65535) || info.version !== release.version)
      fail('尚未确认成功。请重新连接并检查设备状态。')
    sameSettings(plan.before,info)
    done(s,info,'已确认本次整包，设置读回完成。请断电重插，检查独立启动。')
  }
  async function program(s,info,before,bytes) {
    if (!info.canInstall || info.role !== 'recovery') fail('当前状态不允许安装。请刷新设备信息。')
    let tx = nonce()
    if (tx === info.tx) tx = tx === 65535 ? 1 : tx+1
    const existing = info.version === release.version
    if (!existing) {
      notify({message:'正在安装 Boot1 与应用整包，请勿断电。',progress:5})
      await write(s,SYSTEM,bytes,tx)
    }
    notify({message:existing ? '正在核验已有整包并重建启动记录…' : '设备正在核对批准目录和写入结果…',progress:85})
    const plan = {id:s.id,to:'trial',tx,before,generation:(info.generation+(existing?1:2))&65535}
    return transition(s,existing?TRY:COMMIT,SYSTEM,tx,plan,existing?bytes:null)
  }
  async function readCurrent() {
    const s = current
    const info = await settings(s,await query(s))
    live(s)
    return info
  }
  async function save(obj,text) {
    const s = current, before = await readCurrent()
    if (before.role !== 'normal' || !before.confirmed || before.active) fail('请先连接正常运行的设备。')
    if (/[\ud800-\udfff]/u.test(text)) fail('存在不完整的字符。')
    const name = obj === NAME
    if (name && ((text && !text.trim()) || /[\u0000-\u001f\u007f-\u009f\u2028\u2029]/u.test(text) || text.trim().length > 32))
      fail('名称无效。')
    if (name) text = text.trim()
    const bytes = name ? new Uint8Array(text.length*2) : new TextEncoder().encode(text)
    if (bytes.length > release.maxConfig) fail('诊断文本过长。')
    if (name) for (let i=0;i<text.length;i++) put(bytes,2*i,text.charCodeAt(i))
    const after = {...before}
    if (name) after.name = text || release.defaultName
    else { after.config = text; after.configValid = true }
    if (name ? after.name === before.name && (text || !before.nameLength) : before.configValid && text === before.config)
      return done(s,before,'内容相同，未重复写入。')
    const tx = nonce()
    await write(s,obj,bytes,tx)
    if (name) return transition(s,COMMIT,obj,tx,{id:s.id,to:'normal',before:after,message:'设备已重新连接，名称校验一致。'})
    await exchange(s,COMMIT,obj,tx)
    const verified = await readCurrent()
    sameSettings(after,verified)
    done(s,verified,'配置已写入并读回，内容一致。')
  }
  function watch(s) {
    clearTimeout(timer)
    if (!s || state.busy || pending) return
    timer = setTimeout(async () => {
      if (s !== current || state.busy) return
      polling = (async () => {
        const latest = await query(s)
        if (s !== current) return
        const old = state.info
        if (old && old.role === latest.role && old.generation === latest.generation && old.nameLength === latest.nameLength &&
            old.configLength === latest.configLength && old.configCrc === latest.configCrc && !old.active && !latest.active)
          notify({info:{...old,beats:latest.beats}})
        else {
          const info = await settings(s,latest)
          if (s === current) notify({info})
        }
      })()
      try { await polling } catch (e) {
        if (s === current) { close(); notify({info:null,error:true,message:e.message}) }
      } finally { polling = null; if (s === current) watch(s) }
    },650)
  }
  async function run(fn) {
    if (state.busy) return
    clearTimeout(timer)
    const ticket = ++epoch
    if (current) current.epoch = ticket
    notify({busy:true,error:false,message:'正在核对设备…',progress:null})
    try {
      if (polling) await polling
      if (ticket === epoch) await fn(ticket)
    } catch (e) {
      if (ticket !== epoch) return
      close()
      notify({info:null,message:e.message,error:true,progress:null})
      throw e
    } finally {
      if (ticket === epoch) { notify({busy:false,progress:null}); watch(current) }
    }
  }
  bus?.addEventListener?.('disconnect', event => {
    if (!current || current.device !== event.device) return
    close()
    if (!pending) notify({info:null,error:true,message:'设备已断开。请重新连接核对实际状态。'})
  })
  function disconnect() {
    ++epoch
    pending = null
    close()
    notify({info:null,message:'已断开连接。',busy:false,error:false,progress:null})
  }
  window.addEventListener('pagehide', disconnect)
  return {
    release, disconnect,
    subscribe(fn) { listeners.add(fn); fn(state); return () => listeners.delete(fn) },
    connect: () => run(async ticket => {
      const {s,info} = await choose(ticket)
      const result = info.role === 'recovery' ? await hold(s,info) : await settings(s,info)
      done(s,result,info.role === 'trial' ? '此试运行没有本页发起的事务。请进入修复模式重新核对。' : '已连接，未写入设备。')
    }),
    refresh: () => run(async () => done(current,await readCurrent(),'已重新读取设备状态。')),
    repair: () => run(async ticket => {
      if (!current) {
        notify({message:'请重新插入设备，在选择框中选中 CH552 Recovery。'})
        const {s,info} = await choose(ticket)
        if (info.role !== 'recovery') fail('请选择固定恢复接口，或连接正常设备后再切换。')
        return done(s,await hold(s,info),'已保持恢复模式，可以核对整包。')
      }
      const s = current
      return transition(s,ENTER,0,nonce(),{id:s.id,to:'boot'})
    }),
    start: () => run(async () => transition(current,START,0,nonce(),{id:current.id,to:'normal',message:'已返回已确认的应用。'})),
    resume: () => run(async () => {
      if (!pending) fail('没有待核对的操作。')
      return reconnect(pending,true)
    }),
    install: () => run(async () => {
      const s = current, bytes = await checkedImage(selectedPackage)
      const info = await readCurrent()
      if (!info.canInstall) fail('请核对版本，当前设备无需重复写入。')
      if (info.role === 'recovery') return program(s,info,null,bytes)
      return transition(s,ENTER,0,nonce(),{id:s.id,to:'boot',update:true,before:info,bytes})
    }),
    saveName: text => run(() => save(NAME,text)),
    saveConfig: text => run(() => save(CONFIG,text)),
    async importPackage(file) {
      if (!file || file.size > 20000) fail('请选择配套的离线恢复包。')
      let imported
      try { imported = JSON.parse(await file.text()) }
      catch { fail('无法读取此 JSON 恢复包。') }
      await checkedImage(imported)
      selectedPackage = imported
    },
    useBuiltIn() { selectedPackage = bundle },
    async savePackage() {
      await checkedImage(bundle)
      const link = document.createElement('a')
      link.href = URL.createObjectURL(new Blob([JSON.stringify(bundle)],{type:'application/json'}))
      link.download = 'CH552-' + release.version + '-recovery.json'
      link.click()
      setTimeout(()=>URL.revokeObjectURL(link.href),1000)
    },
  }
})()
