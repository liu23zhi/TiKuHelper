import test from 'node:test'
import assert from 'node:assert/strict'
import {
  buildScriptDomainFromFormat,
  buildScriptDomainForms,
  normalizeScriptDomainFormats,
  normalizeScriptServerAddress,
  readScriptLongAddress,
  isBuiltinScriptHostReserved,
  parseScriptDomainFormat,
  splitScriptDomainForFormat,
  validateScriptDomainSlot,
} from './scriptDomainFormats.mjs'

// 脚本域名格式（诉求 ④ / ⑤）。
//
// 与后端 internal/service/script_domain_format_test.go 一一对应。两处必须同源：
// 若只改一边，表现是「界面能填但后端拒绝」或「界面显示 A、实际存成 B」。
//
// 三个必须显式表态的语义决策（captain 要求写清）：
//   Q2 `*.a.com` **不匹配** `a.com` 本身 —— 严格语义，裸域另配一条 `a.com/*`
//   Q3 `a.com/*` **匹配多层路径**（`a.com/x/y` 命中），但**不匹配**根路径
//   Q1 旧格式在这里返回 null（不静默当成有效值），由调用方报错

test('Q1：旧格式一律解析为 null，绝不悄悄当成有效规则', () => {
  const legacy = [
    'a.com',            // 裸域名（上一版主写法）
    'a.com/a/*',        // 段级 glob
    'a.com/**',         // 多段 glob
    'https://a.com',    // 带 scheme
    'a.com/a/**/x',
    '*.a.com/',         // 尾斜杠
    'a.com/a.com',
  ]
  for (const raw of legacy) {
    assert.equal(parseScriptDomainFormat(raw), null, `${raw} 必须被拒绝`)
  }
})

test('新语法只有两种形态，且 slot 位置由种类决定', () => {
  assert.deepEqual(parseScriptDomainFormat('*.a.com'), { raw: '*.a.com', host: 'a.com', kind: 'wildcard', slot: 'prefix' })
  assert.deepEqual(parseScriptDomainFormat('a.com/*'), { raw: 'a.com/*', host: 'a.com', kind: 'path', slot: 'suffix' })
  // 归一化：大小写与前后空白
  assert.equal(parseScriptDomainFormat('  *.A.COM  ').raw, '*.a.com')
  // 畸形形态
  assert.equal(parseScriptDomainFormat('*a.com')?.raw, '*.a.com')
  for (const raw of ['a.*.a.com', '**.a.com', '*.com', '*.a', '*.a.1', '*.-a.com', '*.a..com', '*.a.com.', '', '   ']) {
    assert.equal(parseScriptDomainFormat(raw), null, `${raw} 必须被拒绝`)
  }
})

test('normalizeScriptDomainFormats 去非法、去重、排序', () => {
  assert.deepEqual(
    normalizeScriptDomainFormats([' *.A.COM ', 'a.com/*', '*.a.com', 'b.com', '  ']),
    ['*.a.com', 'a.com/*'],
  )
})

test('路径通配保留非默认端口并精确回填', () => {
  const raw = 'guangzhou.zelly.cn:10086/*'
  assert.deepEqual(parseScriptDomainFormat(raw), {
    raw, host: 'guangzhou.zelly.cn:10086', kind: 'path', slot: 'suffix',
  })
  assert.equal(buildScriptDomainFromFormat(raw, 'team/path'), 'guangzhou.zelly.cn:10086/team/path')
  assert.equal(splitScriptDomainForFormat(raw, 'guangzhou.zelly.cn:10086/team/path'), 'team/path')
  for (const address of ['guangzhou.zelly.cn/team', 'guangzhou.zelly.cn:10087/team', 'guangzhou.zelly.cn:10086/']) {
    assert.equal(splitScriptDomainForFormat(raw, address), null, address)
  }
})

test('仅路径通配接受有效的十进制端口，HTTPS 默认端口按裸域归一', () => {
  assert.equal(parseScriptDomainFormat('A.COM:00443/*')?.raw, 'a.com/*')
  assert.deepEqual(
    normalizeScriptDomainFormats(['A.COM:00443/*', 'a.com/*', 'a.com:00001/*', 'a.com:65535/*']),
    ['a.com/*', 'a.com:1/*', 'a.com:65535/*'],
  )
  for (const raw of ['a.com:/*', 'a.com:0/*', 'a.com:65536/*', 'a.com:abc/*', 'a.com:+443/*', 'a.com:443:444/*', '*.a.com:10086', '*.a.com:10086/*']) {
    assert.equal(parseScriptDomainFormat(raw), null, `${raw} 必须被拒绝`)
  }
  const maxHost = ['a'.repeat(63), 'b'.repeat(63), 'c'.repeat(63), 'd'.repeat(61)].join('.')
  assert.equal(parseScriptDomainFormat(`${maxHost}:01/*`)?.host, `${maxHost}:1`)
  assert.equal(parseScriptDomainFormat(`${maxHost}:10/*`), null)
})

test('Q2：*.a.com 的 slot 拼在**前面**，且只接受子域内容', () => {
  assert.equal(buildScriptDomainFromFormat('*.a.com', 'x'), 'x.a.com')
  assert.equal(buildScriptDomainFromFormat('*.a.com', 'x.y'), 'x.y.a.com')
  // ⚠️ 变异判据：把拼装顺序改成 `${host}.${slot}` 会让上面两条红。
  for (const slot of ['', '.x', 'x.', 'a..b', '-x', 'x-', 'x/y', 'x y', 'x*']) {
    assert.equal(buildScriptDomainFromFormat('*.a.com', slot), '', `slot=${slot} 必须被拒绝`)
  }
})

test('Q3：a.com/* 的 slot 拼在**后面**，且允许多层路径', () => {
  assert.equal(buildScriptDomainFromFormat('a.com/*', 'p'), 'a.com/p')
  assert.equal(buildScriptDomainFromFormat('a.com/*', 'p/q'), 'a.com/p/q')
  assert.equal(buildScriptDomainFromFormat('a.com/*', 'p/q/r'), 'a.com/p/q/r')
  // 前后斜杠被归一化掉
  assert.equal(buildScriptDomainFromFormat('a.com/*', '/p/q/'), 'a.com/p/q')
  for (const slot of ['', ' ', 'p//q', '../etc', 'p/./q', 'p/../q', 'p*q', 'p q', 'p\\q', 'p?x', 'p#y']) {
    assert.equal(buildScriptDomainFromFormat('a.com/*', slot), '', `slot=${slot} 必须被拒绝`)
  }
})

test('validateScriptDomainSlot 给出的错误文案指向具体原因', () => {
  // 不能只有一句「请填写完整」——用户要能照着改。
  assert.match(validateScriptDomainSlot('wildcard', ''), /填写/)
  assert.match(validateScriptDomainSlot('wildcard', '.x'), /点只能出现在标签之间/)
  assert.match(validateScriptDomainSlot('wildcard', 'x/y'), /字母、数字与连字符/)
  assert.match(validateScriptDomainSlot('path', 'p/../q'), /\. 或 \.\. 段/)
  assert.match(validateScriptDomainSlot('path', 'p*q'), /不能包含/)
  assert.equal(validateScriptDomainSlot('wildcard', 'x'), '')
  assert.equal(validateScriptDomainSlot('path', 'p/q'), '')
})

test('多条格式并存时都能生成（诉求 ⑤「一个脚本可以有多个域名格式」）', () => {
  const result = buildScriptDomainForms([
    { format: '*.a.com', slot: 'x' },
    { format: 'a.com/*', slot: 'p/q' },
  ])
  assert.deepEqual(result.domains, ['x.a.com', 'a.com/p/q'])
  assert.deepEqual(result.errors, [])
})

test('多条格式的错误必须指出是哪一行，不能只说「填写不完整」', () => {
  const result = buildScriptDomainForms([
    { format: '*.a.com', slot: 'ok' },
    { format: 'a.com/*', slot: '' },
    { format: '', slot: 'x' },
  ])
  assert.deepEqual(result.domains, ['ok.a.com'])
  assert.equal(result.errors.length, 2)
  assert.equal(result.errors[0].index, 1)
  assert.match(result.errors[0].message, /填写/)
  assert.equal(result.errors[1].index, 2)
  assert.match(result.errors[1].message, /请选择域名格式/)
})

test('split 是 build 的逆运算（UI 回填编辑态）', () => {
  const cases = [
    ['*.a.com', 'x.a.com', 'x'],
    ['*.a.com', 'x.y.a.com', 'x.y'],
    ['a.com/*', 'a.com/p', 'p'],
    ['a.com/*', 'a.com/p/q', 'p/q'],
  ]
  for (const [format, domain, wantSlot] of cases) {
    assert.equal(splitScriptDomainForFormat(format, domain), wantSlot, `${format} + ${domain}`)
    assert.equal(buildScriptDomainFromFormat(format, wantSlot), domain, 'roundtrip')
  }
  // 不匹配的域名返回 null，不能返回一个看似合法的槽位
  for (const domain of ['a.com', 'b.com', 'x.a.com.evil.cn', '']) {
    assert.equal(splitScriptDomainForFormat('*.a.com', domain), null, domain)
  }
  // Q2 的另一种表述：裸域不是 `*.a.com` 的槽位
  assert.equal(splitScriptDomainForFormat('*.a.com', 'a.com'), null)
})

test('only built-in local addresses are blocked by public hints; site aliases are checked by the server', () => {
  for (const address of ['https://LOCALHOST.:8443/', 'https://app.localhost/team', 'https://localhost.localdomain/team', 'https://127.123.45.67/team', 'https://0.0.0.0/team', 'https://[::1]/team', 'https://[::]/team', 'https://[::ffff:127.0.0.1]/team', 'https://[::ffff:0.0.0.0]/team']) {
    assert.equal(isBuiltinScriptHostReserved(address), true, address)
  }
  for (const address of ['https://TiKu.example.test.:8443/', 'https://console.example.test:443', 'https://alpha.example.test/', 'https://tikux.example.test/', 'https://alpha.tiku.example.test/', 'https://tiku.example.test/team', 'https://localhost.example.test/team', 'https://console.example.test/team', 'https://192.168.1.10/team', '']) {
    assert.equal(isBuiltinScriptHostReserved(address), false, address)
  }
})

test('the presentation origin accepts domain names and IPs independently of short address templates', () => {
  for (const [input, want] of [
    ['', ''], ['   ', ''],
    ['  HTTPS://Api.Example.test.:443/  ', 'https://api.example.test'],
    ['127.0.0.1:18060', 'https://127.0.0.1:18060'],
    ['192.168.1.1:00443/', 'https://192.168.1.1'],
    ['localhost:8443', 'https://localhost:8443'],
    ['[::1]:443/', 'https://[::1]'],
    ['https://[2001:DB8::0001]:65535/', 'https://[2001:db8::1]:65535'],
    ['[::ffff:192.0.2.1]:8443', 'https://192.0.2.1:8443'],
    ['example.test:1', 'https://example.test:1'],
  ]) assert.equal(normalizeScriptServerAddress(input), want, input)
  assert.equal(parseScriptDomainFormat('https://localhost:8443'), null)
  assert.equal(isBuiltinScriptHostReserved('https://127.0.0.1:18060'), true)
})

test('explicit local HTTP keeps the origin and uses port 80 as its only default', () => {
  for (const [input, want] of [
    ['http://127.0.0.1:8060', 'http://127.0.0.1:8060'],
    [' HTTP://LOCALHOST.:00080/ ', 'http://localhost'],
    ['http://app.localhost:8080', 'http://app.localhost:8080'],
    ['http://127.1.2.3', 'http://127.1.2.3'],
    ['http://10.0.0.8:443', 'http://10.0.0.8:443'],
    ['http://172.16.0.1:8680', 'http://172.16.0.1:8680'],
    ['http://172.31.255.254', 'http://172.31.255.254'],
    ['http://192.168.0.1:080/', 'http://192.168.0.1'],
    ['http://169.254.1.2', 'http://169.254.1.2'],
    ['http://[::1]:8060', 'http://[::1]:8060'],
    ['http://[fd00:0::7]:80', 'http://[fd00::7]'],
    ['http://[fe80::1]:8680/', 'http://[fe80::1]:8680'],
    ['http://[::ffff:10.0.0.8]', 'http://10.0.0.8'],
    ['https://127.0.0.1:80', 'https://127.0.0.1:80'],
  ]) {
    assert.equal(normalizeScriptServerAddress(input), want, input)
    const longAddress = want + '/api/script-long-addresses/7/0123456789abcdef0123456789abcdef'
    assert.equal(readScriptLongAddress({ id: 7, longAddress }, want), longAddress)
    assert.equal(readScriptLongAddress({ id: 7, longAddress }, 'https://old.test'), '')
  }
})

test('the long address setting rejects paths, URL decorations, templates and ambiguous hosts', () => {
  for (const input of [
    undefined, null, 123, {}, '/', 'https://', 'http://site.test', 'ftp://site', '//host',
    'http://localhost.example.test', 'http://local', 'http://192.168.0.1.example.test', 'http://8.8.8.8',
    'http://172.15.255.255', 'http://172.32.0.1', 'http://192.169.1.2', 'http://[2001:db8::1]',
    'http://[::ffff:192.0.2.1]', 'http://[::]', 'http://[::1.]', 'http://0.0.0.0', 'http://127.1', 'http://0177.0.0.1',
    'http://0x7f000001', 'http://example.test@127.0.0.1', 'http://127.0.0.1/path', 'http://[::1]:65536',
    'https://user:pass@host', 'https://@host', 'host?', 'host#', 'site/#fragment', 'site?key=value',
    'a.test/.', 'site//', 'site/../', 'host/api', 'host\\x', '*.host', 'host/*', 'https://ho st',
    '.example', '-host', 'host-', 'host..test', 'host..', 'a'.repeat(64) + '.test',
    '127.1', '0177.0.0.1', '0x7f000001', '999.0.0.1', '0.0.0.0', '[::]', '[::ffff:0:0]',
    '[::1', '::1', '[::1%25zone]', '[::1::1]', 'example%2etest', 'host:', 'host:0',
    'host:65536', 'host:1.5', 'host:-1', 'host:12:34',
  ]) assert.equal(normalizeScriptServerAddress(input), null, String(input))
})

test('only return an API-provided long status address for this exact script and origin', () => {
  const origin = 'https://[2001:db8::8]:8443'
  const longAddress = origin + '/api/script-long-addresses/123/0123456789abcdef0123456789abcdef'
  const row = { id: 123, longAddress }
  assert.equal(readScriptLongAddress(row), longAddress)
  assert.equal(readScriptLongAddress(row, origin), longAddress)
  assert.equal(readScriptLongAddress(row, 'https://old.example.test'), '')
  assert.equal(readScriptLongAddress({ ...row, id: 12 }), '')
  assert.equal(readScriptLongAddress({ id: 123, downloadUrl: longAddress, command: longAddress }), '')
  for (const invalid of [
    origin + '/api/scripts/123/long-address', longAddress.slice(0,-1), longAddress + '?key=ignore', longAddress + '#note', longAddress.replace('/123/', '/0123/'),
    longAddress.replace('https:', 'http:'), longAddress.replace('https://', 'https://user@'),
    longAddress.replace('/api/', '/other/'), longAddress.replace('/api/', '/./api/'),
  ]) assert.equal(readScriptLongAddress({ id: 123, longAddress: invalid }), '')
})
