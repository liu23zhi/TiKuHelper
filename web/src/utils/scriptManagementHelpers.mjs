const DEFAULT_SCHEME = 'https'

export function isRedeemableScriptCode(value) {
  const code = String(value ?? '').trim()
  return /^sac_[a-f0-9]{64}$/.test(code) || /^TKA-[a-f0-9]{32}$/.test(code)
}

function text(value) {
  return String(value ?? '').trim()
}

function firstDefined(record, keys, fallback = '') {
  for (const key of keys) {
    if (record?.[key] !== undefined && record?.[key] !== null) return record[key]
  }
  return fallback
}

export function normalizeScriptSlug(value, fallback = 'a') {
  const slug = text(value).toLowerCase().replace(/[^a-z0-9-]/g, '-').replace(/-+/g, '-').replace(/^-|-$/g, '')
  return slug || fallback
}

export function normalizeBaseDomain(value) {
  let domain = text(value).replace(/^https?:\/\//i, '').replace(/\/.*$/, '').replace(/\.+$/, '')
  return domain.toLowerCase()
}

export function parsePresetParams(value) {
  if (!value) return {}
  if (typeof value === 'object' && !Array.isArray(value)) {
    return Object.fromEntries(Object.entries(value).map(([key, entry]) => [text(key), text(entry)]).filter(([key]) => key))
  }
  if (Array.isArray(value)) {
    return Object.fromEntries(value.map((entry) => {
      if (Array.isArray(entry)) return [text(entry[0]), text(entry[1])]
      return [text(entry?.key), text(entry?.value)]
    }).filter(([key]) => key))
  }
  const raw = text(value)
  if (!raw) return {}
  try {
    const parsed = JSON.parse(raw)
    if (parsed && typeof parsed === 'object') return parsePresetParams(parsed)
  } catch {
    // Fall through to the friendly KEY=VALUE editor format.
  }
  return Object.fromEntries(raw.split(/\r?\n|,/).map((line) => {
    const index = line.indexOf('=')
    if (index < 1) return ['', '']
    return [text(line.slice(0, index)), text(line.slice(index + 1))]
  }).filter(([key]) => key))
}

export function formatPresetParams(value) {
  return Object.entries(parsePresetParams(value)).map(([key, entry]) => `${key}=${entry}`).join('\n')
}

export function normalizeScriptRecord(record = {}) {
  const useWildcardDomain = firstDefined(record, ['useWildcardDomain', 'wildcardDomain', 'wildcard'], true) !== false
  const billingEnabled = firstDefined(record, ['billingEnabled', 'enableBilling'], true) !== false
  const billingUseTikuPrice = firstDefined(record, ['billingUseTikuPrice', 'useTikuPrice', 'useTikuBilling', 'tikuBilling'], true) !== false
  const multiplierRaw = Number(firstDefined(record, ['priceMultiplier', 'answerPriceMultiplier', 'answer_multiplier'], 1))
  const rawParameters = firstDefined(record, ['parameterSnapshot', 'presetParams', 'parameters', 'configParams'], {})
  const parameterSnapshot = typeof rawParameters === 'object' && !Array.isArray(rawParameters) ? rawParameters : parsePresetParams(rawParameters)
  const answerPriceRaw = Number(firstDefined(record, ['answerPrice', 'scriptAnswerPrice', 'questionPrice'], 0))
  return {
    ...record,
    id: firstDefined(record, ['id', 'ID'], undefined),
    name: text(firstDefined(record, ['name', 'scriptName'], '未命名脚本')) || '未命名脚本',
    description: text(firstDefined(record, ['description', 'remark'], '')),
    fileKey: text(firstDefined(record, ['fileKey', 'objectKey', 'packageKey'], '')),
    fileName: text(firstDefined(record, ['fileName', 'filename'], '')),
    versionId: firstDefined(record, ['versionId', 'versionID'], undefined),
    version: text(firstDefined(record, ['version', 'versionName'], '')),
    shortCode: text(firstDefined(record, ['shortCode', 'short_code'], '')),
    instruction: text(firstDefined(record, ['instruction', 'command'], '')),
    slug: normalizeScriptSlug(firstDefined(record, ['shortCode', 'short_code', 'slug', 'shortKey', 'key'], 'a')),
    scheme: text(firstDefined(record, ['scheme', 'urlScheme'], DEFAULT_SCHEME)).toLowerCase() === 'http' ? 'http' : DEFAULT_SCHEME,
    baseDomain: normalizeBaseDomain(firstDefined(record, ['baseDomain', 'domain', 'host'], '')),
    useWildcardDomain,
    enabled: firstDefined(record, ['enabled', 'status'], true) !== false && firstDefined(record, ['status'], 'enabled') !== 'disabled',
    ownerId: firstDefined(record, ['ownerId', 'userId'], undefined),
    ownerName: text(firstDefined(record, ['ownerName', 'username', 'owner'], '')),
    presetParams: parsePresetParams(parameterSnapshot),
    parameterSnapshot,
    billingEnabled,
    billingUseTikuPrice,
    priceMultiplier: Number.isFinite(multiplierRaw) && multiplierRaw >= 0 ? multiplierRaw : 1,
    answerPriceMultiplier: Number.isFinite(multiplierRaw) && multiplierRaw >= 0 ? multiplierRaw : 1,
    // Kept for old API responses; new writes use the multiplier fields above.
    answerPrice: Number.isFinite(answerPriceRaw) && answerPriceRaw >= 0 ? answerPriceRaw : 0,
    reservedFee: Number(firstDefined(record, ['reservedFee', 'reserved_fee'], 0)) || 0,
    totalUses: Number(firstDefined(record, ['totalUses', 'useCount'], 0)) || 0,
    totalAmount: Number(firstDefined(record, ['totalAmount', 'amountUsed'], 0)) || 0,
    createdAt: firstDefined(record, ['createdAt', 'created_at'], ''),
    updatedAt: firstDefined(record, ['updatedAt', 'updated_at'], ''),
  }
}

export function normalizeScriptRows(response) {
  const data = response?.data
  const rows = Array.isArray(data) ? data : (data?.items || data?.records || data?.rows || [])
  return rows.map(normalizeScriptRecord)
}

export function buildScriptListParams(isAdmin) {
  return { scope: isAdmin ? 'all' : 'self' }
}

export function buildScriptDownloadURL(record = {}) {
  if (typeof record.downloadUrl === 'string') return record.downloadUrl
  const normalized = normalizeScriptRecord(record)
  const domain = normalized.baseDomain
  if (!domain || domain.length > 253 || !domain.split('.').every(label => /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(label))) return ''
  if (!/^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(normalized.slug)) return ''
  const host = `${normalized.slug}.${domain}`
  const path = normalized.useWildcardDomain ? '' : `/${normalized.slug}`
  return `${normalized.scheme}://${host}${path}`
}

function isPrivateIPv4(host) {
  const parts = host.split('.')
  if (parts.length !== 4 || parts.some(part => !/^(?:0|[1-9][0-9]{0,2})$/.test(part))) return false
  const octets = parts.map(Number)
  if (octets.some(value => value > 255)) return false
  const [a, b] = octets
  return a === 127 || a === 10 || (a === 172 && b >= 16 && b <= 31)
    || (a === 192 && b === 168) || (a === 169 && b === 254)
}

function isPrivateIPv6(host) {
  if (!host || host.includes('%')) return false
  let name
  try { name = new URL(`http://[${host}]`).hostname } catch { return false }
  if (!name.startsWith('[') || !name.endsWith(']')) return false
  const canonical = name.slice(1, -1)
  if (canonical === '::1') return true
  const first = Number.parseInt(canonical.split(':')[0], 16)
  return Number.isInteger(first) && ((first & 0xfe00) === 0xfc00 || (first & 0xffc0) === 0xfe80)
}

// Mirrors the server's literal-only exception. A public DNS name never becomes
// local merely by resolving to a private address.
export function isPrivateScriptHost(authority) {
  if (typeof authority !== 'string') return false
  const value = authority.trim().toLowerCase()
  if (!value || /[\s"'\\/?#@%]/.test(value)) return false
  const bracketed = /^\[([0-9a-f:.]+)\](?::([0-9]+))?$/.exec(value)
  const plain = bracketed ? null : /^([a-z0-9.-]+)(?::([0-9]+))?$/.exec(value)
  const match = bracketed || plain
  if (!match) return false
  if (match[2] !== undefined && !(Number(match[2]) >= 1 && Number(match[2]) <= 65535)) return false
  if (bracketed) return isPrivateIPv6(bracketed[1])
  const host = match[1].replace(/\.$/, '')
  return host === 'localhost' || host.endsWith('.localhost') || isPrivateIPv4(host)
}

// Automatic long commands use an HTTP path on a private literal only when the
// server did not choose the wildcard root form. Short grants stay HTTPS-only.
export function isLocalHTTPLauncherRecord(record = {}) {
  return record.scheme === 'http' && record.useWildcardDomain !== true && isPrivateScriptHost(record.baseDomain)
}

// The authenticated API constructs the launcher and controls whether the caller
// may receive one. Do not reconstruct executable code from a draft, a URL, or
// the legacy instruction field.
export function isScriptRunConsumed(record = {}) {
  return record.billingMode === 'activation_code' && Boolean(record.runConsumedAt)
}

export function buildScriptCommand(record = {}) {
  if (isScriptRunConsumed(record)) return ''
  const command = typeof record.command === 'string' ? record.command : ''
  if (command.length > 16384) return ''
  if (/^powershell -EncodedCommand [A-Za-z0-9+/]+={0,2}$/.test(command)) return command
  const plain = /^powershell -c "iex\(irm (https?):\/\/((?:[a-z0-9][a-z0-9.-]*|\[[0-9a-f:.]+\])(?::[0-9]+)?)(?:\/[A-Za-z0-9_~.-]+)* -MaximumRedirection 0 -TimeoutSec 15\)"$/.exec(command)
  const withHeader = /^powershell -c "iex\(irm (https?):\/\/((?:[a-z0-9][a-z0-9.-]*|\[[0-9a-f:.]+\])(?::[0-9]+)?)(?:\/[A-Za-z0-9_~.-]+)* -Headers @\{'X-Script-Launcher'='[A-Za-z0-9_-]{43}'\} -MaximumRedirection 0 -TimeoutSec 15\)"$/.exec(command)
  const match = plain || withHeader
  return match && (match[1] === 'https' || isPrivateScriptHost(match[2])) ? command : ''
}

export function buildScriptShortCommand(record = {}, now = Date.now()) {
  if (isScriptRunConsumed(record)) return ''
  const grant = record.shortAuthorization
  if (!['active', 'scheduled', 'paused'].includes(grant?.status)) return ''
  if (grant.expiresAt != null && (!Number.isFinite(Date.parse(grant.expiresAt)) || Date.parse(grant.expiresAt) <= now)) return ''
  if (Number(grant.maxUses) > 0 && Number(grant.usedCount) >= Number(grant.maxUses)) return ''
  const address = String(grant.address || '')
  if (!/^https:\/\/(?:[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?|\[[0-9a-f:.]+\])(?::[0-9]+)?(?:\/[A-Za-z0-9_~.-]+)*$/.test(address)) return ''
  const command = `powershell -c "iex(irm ${address} -MaximumRedirection 0 -TimeoutSec 15)"`
  const legacy = `powershell -c "iex(irm ${address})"`
  return grant.command === command || grant.command === legacy ? grant.command : ''
}

export function isPlaintextHTACommand(command) {
  return typeof command === 'string' && /^mshta http:\/\//i.test(command)
}

export function buildScriptHTACommand(record = {}, options = {}) {
  if (isScriptRunConsumed(record)) return ''
  const raw = typeof record.htaCommand === 'string'
    ? record.htaCommand
    : (typeof record.launcherAuthorization?.htaCommand === 'string' ? record.launcherAuthorization.htaCommand : '')
  if (!raw || raw.length > 16384) return ''
  const match = /^mshta (https?):\/\/((?:[a-z0-9][a-z0-9.-]*|\[[0-9a-f:.]+\])(?::[0-9]+)?)(?:\/[A-Za-z0-9_~.-]+)*\/payload\.hta$/.exec(raw)
  if (!match) return ''
  const allowHttp = options?.allowHttp === true
  return match[1] === 'https' || isPrivateScriptHost(match[2]) || allowHttp ? raw : ''
}

export function buildScriptShortHTACommand(record = {}, options = {}) {
  if (isScriptRunConsumed(record)) return ''
  const now = typeof options === 'number' ? options : (typeof options?.now === 'number' ? options.now : Date.now())
  const allowHttp = typeof options === 'object' && options !== null && options.allowHttp === true
  const grant = record.shortAuthorization
  if (!['active', 'scheduled', 'paused'].includes(grant?.status)) return ''
  if (grant.expiresAt != null && (!Number.isFinite(Date.parse(grant.expiresAt)) || Date.parse(grant.expiresAt) <= now)) return ''
  if (Number(grant.maxUses) > 0 && Number(grant.usedCount) >= Number(grant.maxUses)) return ''
  const address = String(grant.address || '')
  const match = /^https:\/\/((?:[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?|\[[0-9a-f:.]+\])(?::[0-9]+)?)((?:\/[A-Za-z0-9_~.-]+)*)$/.exec(address)
  if (!match) return ''
  const hta = typeof grant.htaCommand === 'string' ? grant.htaCommand : ''
  if (!hta) return ''
  const httpsCommand = `mshta https://${match[1]}${match[2]}/payload.hta`
  if (hta === httpsCommand) return hta
  const httpCommand = `mshta http://${match[1]}${match[2]}/payload.hta`
  return allowHttp && hta === httpCommand ? hta : ''
}

export function buildScriptSavePayload(form = {}) {
  const payload = {
    name: text(form.name),
    description: text(form.description),
    scheme: text(form.scheme).toLowerCase() === 'http' ? 'http' : DEFAULT_SCHEME,
    baseDomain: normalizeBaseDomain(form.baseDomain),
    useWildcardDomain: form.useWildcardDomain !== false,
    enabled: form.enabled !== false,
    presetParams: parsePresetParams(form.presetParams),
    billingEnabled: form.billingEnabled !== false,
    billingUseTikuPrice: form.billingUseTikuPrice !== false,
    useTikuPrice: form.billingUseTikuPrice !== false,
    priceMultiplier: Number.isFinite(Number(form.priceMultiplier ?? form.answerPriceMultiplier)) && Number(form.priceMultiplier ?? form.answerPriceMultiplier) >= 0
      ? Number(form.priceMultiplier ?? form.answerPriceMultiplier)
      : 1,
    answerPriceMultiplier: Number.isFinite(Number(form.priceMultiplier ?? form.answerPriceMultiplier)) && Number(form.priceMultiplier ?? form.answerPriceMultiplier) >= 0
      ? Number(form.priceMultiplier ?? form.answerPriceMultiplier)
      : 1,
    versionId: Number(form.versionId || 0),
    parameters: parsePresetParams(form.presetParams),
  }
  if (form.id !== undefined && form.id !== null && String(form.id) !== '') payload.id = form.id
  return payload
}

export function buildScriptBillingText(record = {}) {
  const normalized = normalizeScriptRecord(record)
  if (!normalized.billingEnabled) return '按原渠道费率'
  return normalized.billingUseTikuPrice ? '与题库一致（1X）' : `独立 ${normalized.priceMultiplier}X 题库标准`
}
