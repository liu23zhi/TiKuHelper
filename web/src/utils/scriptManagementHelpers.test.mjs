import test from 'node:test'
import assert from 'node:assert/strict'
import {
  DEFAULT_SCRIPT_COMMAND_FORMAT,
  SCRIPT_COMMAND_FORMATS,
  buildScriptCommand,
  buildScriptDownloadURL,
  buildScriptHTACommand,
  buildScriptListParams,
  buildScriptSavePayload,
  buildScriptShortCommand,
  buildScriptShortHTACommand,
  formatPresetParams,
  getScriptCommandSet,
  getScriptShortCommandSet,
  isLocalHTTPLauncherRecord,
  isPlaintextHTACommand,
  isPrivateScriptHost,
  isValidBootstrapV2Command,
  normalizeScriptRecord,
  parseParameterSnapshot,
  parsePresetParams,
} from './scriptManagementHelpers.mjs'

function makeV2Command(entryUrl, kind = 'http') {
  const dl = kind === 'curl'
    ? `curl.exe -fsSL --proto =https --tlsv1.2 -o $t $u;`
    : `(New-Object Net.WebClient).DownloadFile($u,$t);`
  return `powershell -NoProfile -ExecutionPolicy Bypass -Command "$e='TikuBootstrap.exe';${dl}& $e --entry '${entryUrl}'"`
}

test('script address prefers the shortest wildcard hostname', () => {
  assert.equal(
    buildScriptDownloadURL({ slug: 'a', baseDomain: 'Example.COM', useWildcardDomain: true }),
    'https://a.example.com',
  )
})

test('script address keeps a path when wildcard domains are unavailable', () => {
  assert.equal(
    buildScriptDownloadURL({ slug: 'a', baseDomain: 'a.com', useWildcardDomain: false }),
    'https://a.a.com/a',
  )
})

test('preset parameters preserve values containing equals signs', () => {
  assert.deepEqual(parsePresetParams('key=abc=123\ncourseId=42'), { key: 'abc=123', courseId: '42' })
  assert.equal(formatPresetParams({ key: 'abc=123', courseId: 42 }), 'key=abc=123\ncourseId=42')
})

test('script list scope only requests all rows for an administrator', () => {
  assert.deepEqual(buildScriptListParams(true), { scope: 'all' })
  assert.deepEqual(buildScriptListParams(false), { scope: 'self' })
})

test('SCRIPT_COMMAND_FORMATS exposes all 3 v2 bootstrap download formats with bootstrapHttp as default', () => {
  assert.equal(DEFAULT_SCRIPT_COMMAND_FORMAT, 'bootstrapHttp')
  assert.deepEqual(SCRIPT_COMMAND_FORMATS.map(f => f.key), ['bootstrapHttp', 'bootstrapHttps', 'bootstrapCurl'])
})

test('v2 commands reject legacy IEX, EncodedCommand, mshta, WindowStyle Hidden, and public HTTP entries', () => {
  assert.equal(isValidBootstrapV2Command(makeV2Command('https://uuid.example.test')), true)
  assert.equal(isValidBootstrapV2Command(makeV2Command('http://127.0.0.1:8060/abc')), true)
  assert.equal(isValidBootstrapV2Command(makeV2Command('http://public.example.test/abc')), false)
  assert.equal(isValidBootstrapV2Command('powershell -EncodedCommand ZgA='), false)
  assert.equal(isValidBootstrapV2Command('powershell -c "iex(irm https://uuid.example.test)"'), false)
  assert.equal(isValidBootstrapV2Command('mshta https://uuid.example.test/payload.hta'), false)
  assert.equal(isValidBootstrapV2Command(makeV2Command('https://uuid.example.test').replace('-NoProfile', '-WindowStyle Hidden')), false)
  assert.equal(isValidBootstrapV2Command(makeV2Command("https://uuid.example.test');calc;('")), false)
})

test('getScriptCommandSet returns all 3 validated v2 formats and blocks consumed or expired grants', () => {
  const entry = 'https://uuid.example.test'
  const commands = {
    defaultFormat: 'bootstrapHttp',
    bootstrapHttp: makeV2Command(entry, 'http'),
    bootstrapHttps: makeV2Command(entry, 'https'),
    bootstrapCurl: makeV2Command(entry, 'curl'),
  }
  const row = {
    command: commands.bootstrapHttp,
    commands,
    launcherAuthorization: { status: 'active', expiresAt: '2027-06-01T00:00:00Z', maxUses: 5, usedCount: 1, commands },
  }
  const now = Date.parse('2027-01-02T00:00:00Z')
  assert.deepEqual(getScriptCommandSet(row, now), commands)
  assert.equal(buildScriptCommand(row, now), commands.bootstrapHttp)
  assert.equal(buildScriptCommand({ ...row, billingMode: 'activation_code', runConsumedAt: '2027-01-01T00:00:00Z' }, now), '')
  assert.equal(buildScriptCommand({ ...row, launcherAuthorization: { ...row.launcherAuthorization, status: 'replacement_required' } }, now), '')
})

test('short commands require an active unexpired server authorization and exact address match', () => {
  const address = 'https://a.muioi.com'
  const commands = {
    defaultFormat: 'bootstrapHttp',
    bootstrapHttp: makeV2Command(address, 'http'),
    bootstrapHttps: makeV2Command(address, 'https'),
    bootstrapCurl: makeV2Command(address, 'curl'),
  }
  const grant = { address, command: commands.bootstrapHttp, commands, status: 'active', expiresAt: '2027-06-01T10:00:00Z', maxUses: 3, usedCount: 1 }
  const now = Date.parse('2027-06-01T09:59:00Z')
  assert.deepEqual(getScriptShortCommandSet({ shortAuthorization: grant }, now), commands)
  assert.equal(buildScriptShortCommand({ shortAuthorization: grant }, now), commands.bootstrapHttp)

  for (const status of ['used', 'disabled', 'expired', 'replacement_required']) {
    assert.equal(buildScriptShortCommand({ shortAuthorization: { ...grant, status } }, now), '')
  }
  assert.equal(buildScriptShortCommand({ shortAuthorization: grant }, Date.parse(grant.expiresAt)), '')
  assert.equal(buildScriptShortCommand({ shortAuthorization: { ...grant, usedCount: 3 } }, now), '')
  assert.equal(buildScriptShortCommand({ shortAuthorization: { ...grant, command: makeV2Command('https://evil.example.test'), commands: null } }, now), '')
})

test('private HTTP automatic launchers stay copyable while public HTTP stays rejected', () => {
  const locator = '123e4567-e89b-12d3-a456-426614174000'
  for (const host of ['127.0.0.1:8060', 'localhost:8680', '10.0.0.8:8060', '192.168.1.8:8060', '[::1]:8680', '[fd00::8]:8060']) {
    assert.equal(isPrivateScriptHost(host), true, host)
    assert.equal(isLocalHTTPLauncherRecord({ scheme: 'http', baseDomain: host, useWildcardDomain: false }), true, host)
    const cmd = makeV2Command(`http://${host}/${locator}`)
    assert.equal(buildScriptCommand({ command: cmd }), cmd, host)
  }
  for (const host of ['console.test:8680', '8.8.8.8:8060', '127.0.0.1.example.com']) {
    assert.equal(isPrivateScriptHost(host), false, host)
    assert.equal(buildScriptCommand({ command: makeV2Command(`http://${host}/${locator}`) }), '', host)
  }
})

test('legacy HTA helpers return empty/false because HTA is permanently retired', () => {
  assert.equal(isPlaintextHTACommand('mshta http://a.example.test'), false)
  assert.equal(buildScriptHTACommand({ htaCommand: 'mshta https://a.example.test' }), '')
  assert.equal(buildScriptShortHTACommand({ shortAuthorization: { address: 'https://a.example.test', htaCommand: 'mshta https://a.example.test', status: 'active' } }), '')
})

test('save payload and normalization keep server parameter contract intact', () => {
  const payload = buildScriptSavePayload({
    name: '助手', versionId: 7, slug: 'a', baseDomain: 'a.com',
    useWildcardDomain: false, presetParams: 'key=secret', billingUseTikuPrice: false, priceMultiplier: 1.25,
  })
  assert.equal(payload.versionId, 7)
  assert.equal(Object.hasOwn(payload, 'instruction'), false)
  assert.equal(Object.hasOwn(payload, 'command'), false)
  assert.deepEqual(payload.parameters, { key: 'secret' })
  const row = normalizeScriptRecord({ billingEnabled: true, billingUseTikuPrice: false, shortCode: 'abc123' })
  assert.equal(row.priceMultiplier, 1)
  assert.equal(row.shortCode, 'abc123')
})

test('parseParameterSnapshot and normalizeScriptRecord preserve JSON primitive, array, and object types from backend parameters string', () => {
  const rawJson = JSON.stringify({
    'script.ui.debugMode': true,
    '--answer-count': 5,
    'common.settings.windows-manual-answer-count': 5,
    'cx.new.study.deepThinking': false,
    selfDestructKeys: ['F8', 'F9'],
    preserved: { enabled: false, count: 4 },
  })
  const parsed = parseParameterSnapshot(rawJson)
  assert.strictEqual(parsed['script.ui.debugMode'], true)
  assert.strictEqual(parsed['--answer-count'], 5)
  assert.strictEqual(parsed['common.settings.windows-manual-answer-count'], 5)
  assert.strictEqual(parsed['cx.new.study.deepThinking'], false)
  assert.deepEqual(parsed.selfDestructKeys, ['F8', 'F9'])
  assert.deepEqual(parsed.preserved, { enabled: false, count: 4 })

  const normalized = normalizeScriptRecord({ id: 9, name: '后端 JSON 脚本', parameters: rawJson })
  assert.strictEqual(normalized.parameterSnapshot['script.ui.debugMode'], true)
  assert.strictEqual(normalized.parameterSnapshot['--answer-count'], 5)
  assert.strictEqual(normalized.parameterSnapshot['common.settings.windows-manual-answer-count'], 5)
  assert.strictEqual(normalized.parameterSnapshot['cx.new.study.deepThinking'], false)
  assert.deepEqual(normalized.parameterSnapshot.selfDestructKeys, ['F8', 'F9'])
  assert.deepEqual(normalized.parameterSnapshot.preserved, { enabled: false, count: 4 })
  // Re-normalizing (e.g. when opening the edit modal) must retain typed values.
  const renormalized = normalizeScriptRecord(normalized)
  assert.strictEqual(renormalized.parameterSnapshot['script.ui.debugMode'], true)
  assert.strictEqual(renormalized.parameterSnapshot['common.settings.windows-manual-answer-count'], 5)
  // parsePresetParams contract remains string-valued.
  assert.strictEqual(normalized.presetParams['--answer-count'], '5')
  assert.strictEqual(normalized.presetParams['script.ui.debugMode'], 'true')

  // Non-JSON KEY=VALUE fallback and empty/primitive inputs.
  assert.deepEqual(parseParameterSnapshot('key=abc=123\ncourseId=42'), { key: 'abc=123', courseId: '42' })
  assert.deepEqual(parseParameterSnapshot(''), {})
  assert.deepEqual(parseParameterSnapshot(null), {})
  assert.deepEqual(parseParameterSnapshot('42'), {})
  assert.deepEqual(parseParameterSnapshot('true'), {})
})
