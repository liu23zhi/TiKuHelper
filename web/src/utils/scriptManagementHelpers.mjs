const DEFAULT_SCHEME = 'https'

export const SCRIPT_COMMAND_FORMATS = Object.freeze([
  Object.freeze({
    key: 'bootstrapHttp',
    label: '全系统通用（Win7 RTM–Win11 · 默认最高兼容）',
    shortLabel: '全系统通用',
    badge: '默认 · 最高兼容',
    description: '使用 PowerShell 2.0+ 拉取 TikuBootstrap.exe 并执行 SHA-256 校验，后续全程原生 TLS 1.2/1.3 通信',
  }),
  Object.freeze({
    key: 'bootstrapHttps',
    label: 'TLS 1.2 直连（Win7 SP1 / Win8–Win11）',
    shortLabel: 'TLS 1.2 直连',
    badge: 'HTTPS',
    description: '强制 TLS 1.2 下载 TikuBootstrap.exe 并执行 SHA-256 校验',
  }),
  Object.freeze({
    key: 'bootstrapCurl',
    label: 'curl.exe 极简（Win10 1803+ / Win11）',
    shortLabel: 'curl.exe',
    badge: 'Win10+',
    description: '使用 Windows 内置 curl.exe --tlsv1.2 下载 TikuBootstrap.exe 并执行 SHA-256 校验',
  }),
])

export const DEFAULT_SCRIPT_COMMAND_FORMAT = 'bootstrapHttp'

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
  const domain = text(value).replace(/^https?:\/\//i, '').replace(/\/.*$/, '').replace(/\.+$/, '')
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

export function parseParameterSnapshot(value) {
  if (!value) return {}
  if (typeof value === 'object' && !Array.isArray(value)) {
    return { ...value }
  }
  if (Array.isArray(value)) {
    return parsePresetParams(value)
  }
  const raw = text(value)
  if (!raw) return {}
  try {
    const parsed = JSON.parse(raw)
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      return parsed
    }
    if (Array.isArray(parsed)) {
      return parsePresetParams(parsed)
    }
  } catch {
    // Fall through to the friendly KEY=VALUE editor format.
  }
  return parsePresetParams(raw)
}

export function normalizeScriptRecord(record = {}) {
  const useWildcardDomain = firstDefined(record, ['useWildcardDomain', 'wildcardDomain', 'wildcard'], true) !== false
  const billingEnabled = firstDefined(record, ['billingEnabled', 'enableBilling'], true) !== false
  const billingUseTikuPrice = firstDefined(record, ['billingUseTikuPrice', 'useTikuPrice', 'useTikuBilling', 'tikuBilling'], true) !== false
  const multiplierRaw = Number(firstDefined(record, ['priceMultiplier', 'answerPriceMultiplier', 'answer_multiplier'], 1))
  const rawParameters = firstDefined(record, ['parameterSnapshot', 'presetParams', 'parameters', 'configParams'], {})
  const parameterSnapshot = parseParameterSnapshot(rawParameters)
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

export function isLocalHTTPLauncherRecord(record = {}) {
  return record.scheme === 'http' && record.useWildcardDomain !== true && isPrivateScriptHost(record.baseDomain)
}

export function isScriptRunConsumed(record = {}) {
  return record.billingMode === 'activation_code' && Boolean(record.runConsumedAt)
}

export function isScriptGrantUsable(grant, now = Date.now()) {
  if (!['active', 'scheduled', 'paused'].includes(grant?.status)) return false
  if (grant.expiresAt != null && !(Date.parse(grant.expiresAt) > now)) return false
  return !(Number(grant.maxUses) > 0 && Number(grant.usedCount) >= Number(grant.maxUses))
}

const FORBIDDEN_LEGACY_COMMAND_PATTERN = /iex\s*\(|invoke-expression|-encodedcommand\b|mshta\b|-windowstyle\s+hidden|\bsw_hide\b/i
const V2_ENTRY_PATTERN = /& \$e --entry '(https?):\/\/((?:[a-z0-9][a-z0-9.-]*|\[[0-9a-f:.]+\])(?::[0-9]+)?)((?:\/[A-Za-z0-9_~.-]+)*)'"$/

export function isValidBootstrapV2Command(command, expectedEntryUrl = '') {
  if (typeof command !== 'string' || !command || command.length > 4096) return false
  if (!command.startsWith('powershell -NoProfile -ExecutionPolicy Bypass -Command "')) return false
  if (FORBIDDEN_LEGACY_COMMAND_PATTERN.test(command)) return false
  if (!command.includes('TikuBootstrap.exe')) return false
  for (let i = 0; i < command.length; i += 1) {
    const code = command.charCodeAt(i)
    if (code < 0x20 || code > 0x7e) return false
  }
  const match = V2_ENTRY_PATTERN.exec(command)
  if (!match) return false
  const [, scheme, host, path] = match
  if (/(?:^|\/)\.{1,2}(?:\/|$)/.test(path)) return false
  if (scheme !== 'https' && !isPrivateScriptHost(host)) return false
  const actualEntry = `${scheme}://${host}${path}`
  if (expectedEntryUrl) {
    const normalizedExpected = String(expectedEntryUrl).replace(/\/+$/, '')
    if (actualEntry !== normalizedExpected) return false
  }
  return true
}

function emptyCommandSet() {
  return {
    defaultFormat: DEFAULT_SCRIPT_COMMAND_FORMAT,
    bootstrapHttp: '',
    bootstrapHttps: '',
    bootstrapCurl: '',
  }
}

export function getScriptCommandSet(record = {}, now = Date.now()) {
  const result = emptyCommandSet()
  if (isScriptRunConsumed(record)) return result
  if (record.launcherAuthorization && !isScriptGrantUsable(record.launcherAuthorization, now)) return result
  const src = record.commands || record.launcherAuthorization?.commands || {}
  for (const { key } of SCRIPT_COMMAND_FORMATS) {
    const candidate = typeof src[key] === 'string' ? src[key] : ''
    if (isValidBootstrapV2Command(candidate)) result[key] = candidate
  }
  if (!result.bootstrapHttp && typeof record.command === 'string' && isValidBootstrapV2Command(record.command)) {
    result.bootstrapHttp = record.command
  }
  return result
}

export function getScriptShortCommandSet(record = {}, now = Date.now()) {
  const result = emptyCommandSet()
  if (isScriptRunConsumed(record)) return result
  const grant = record.shortAuthorization
  if (!isScriptGrantUsable(grant, now)) return result
  const address = String(grant.address || '').replace(/\/+$/, '')
  if (!/^https:\/\/(?:[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?|\[[0-9a-f:.]+\])(?::[0-9]+)?(?:\/[A-Za-z0-9_~.-]+)*$/.test(address)) {
    return result
  }
  const src = grant.commands || {}
  for (const { key } of SCRIPT_COMMAND_FORMATS) {
    const candidate = typeof src[key] === 'string' ? src[key] : ''
    if (isValidBootstrapV2Command(candidate, address)) result[key] = candidate
  }
  if (!result.bootstrapHttp && typeof grant.command === 'string' && isValidBootstrapV2Command(grant.command, address)) {
    result.bootstrapHttp = grant.command
  }
  return result
}

export function hasAnyScriptCommand(commandSet) {
  return Boolean(commandSet && (commandSet.bootstrapHttp || commandSet.bootstrapHttps || commandSet.bootstrapCurl))
}

export function buildScriptCommand(record = {}, now = Date.now()) {
  return getScriptCommandSet(record, now).bootstrapHttp
}

export function buildScriptShortCommand(record = {}, now = Date.now()) {
  return getScriptShortCommandSet(record, now).bootstrapHttp
}

// Legacy HTA / plaintext mshta entrypoints are permanently retired (HTTP 410 Gone).
export function isPlaintextHTACommand() {
  return false
}

export function buildScriptHTACommand() {
  return ''
}

export function buildScriptShortHTACommand() {
  return ''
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
