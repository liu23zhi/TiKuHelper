import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { once } from 'node:events';
import { createHash } from 'node:crypto';
import { mkdtemp, mkdir, readFile, rm, writeFile, rename, access, chmod, stat, symlink } from 'node:fs/promises';
import http from 'node:http';
import https from 'node:https';
import tls from 'node:tls';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import test from 'node:test';
import { setTimeout as delay } from 'node:timers/promises';

const repo = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const run = join(repo, 'run');
function execute(binary, args, options = {}) {
  return spawnSync(binary, args, { cwd: repo, encoding: 'utf8', windowsHide: true, timeout: 30000, ...options });
}
function successful(result) {
  assert.equal(result.error, undefined, result.error?.message);
  assert.equal(result.status, 0, `${result.stdout || ''}${result.stderr || ''}`);
  return result.stdout.trim();
}

test('Docker build context excludes operator certificates and Nginx logs', async (t) => {
  const probe = execute('docker', ['version', '--format', '{{.Server.Version}}']);
  if (probe.error?.code === 'ENOENT' || probe.status !== 0) return t.skip('Docker Engine is unavailable');
  const context = await mkdtemp(join(tmpdir(), 'tiku-dockerignore-'));
  const output = join(context, 'output');
  await mkdir(join(context, 'run/nginx/ssl'), { recursive: true });
  await mkdir(join(context, 'run/nginx/logs'), { recursive: true });
  await writeFile(join(context, '.dockerignore'), await readFile(join(repo, '.dockerignore')));
  await writeFile(join(context, 'Dockerfile'), 'FROM scratch\nCOPY . /context\n');
  await writeFile(join(context, 'run/nginx/ssl/private.key'), 'synthetic operator key');
  await writeFile(join(context, 'run/nginx/logs/access.log'), 'synthetic access log');
  await writeFile(join(context, 'retained.txt'), 'must remain');
  const result = execute('docker', ['buildx', 'build', '--file', join(context, 'Dockerfile'), '--output', `type=local,dest=${output}`, context], { timeout: 60000 });
  try {
    successful(result);
    await assert.rejects(access(join(output, 'context/run/nginx/ssl/private.key')));
    await assert.rejects(access(join(output, 'context/run/nginx/logs/access.log')));
    assert.equal(await readFile(join(output, 'context/retained.txt'), 'utf8'), 'must remain');
  } finally {
    await rm(context, { recursive: true, force: true });
  }
});

test('Nginx access log only keeps paths under reserved API prefixes', async () => {
  const config = await readFile(join(repo, 'internal/gateway/templates/tiku-adapter.conf'), 'utf8');
  const map = /map \$uri \$tiku_log_path \{([^}]+)\}/.exec(config)?.[1];
  assert.ok(map);
  assert.match(map, /default\s+"\[public-entry\]";/);
  const patterns = [...map.matchAll(/^\s*~(\S+)\s+\$uri;/gm)].map((match) => new RegExp(match[1]));
  for (const prefix of ['css', 'js', 'img', 'fonts', 'adapter', 'custom']) {
    assert.equal(patterns.some((pattern) => pattern.test(`/${prefix}/private-entry`)), false, prefix);
  }
  assert.ok(patterns.some((pattern) => pattern.test('/api/scripts')));
  assert.ok(patterns.some((pattern) => pattern.test('/adapter-service/scripts')));
});

test('single-container Compose preserves mounts, ports, and graceful shutdown', (t) => {
  const result = execute('docker', ['compose', '-f', join(run, 'docker-compose.yml'), 'config', '--format', 'json']);
  if (result.error?.code === 'ENOENT') return t.skip('Docker Compose CLI is unavailable');
  const compose = JSON.parse(successful(result));
  assert.equal(compose.name, 'tikuhelper');
  assert.deepEqual(Object.keys(compose.services), ['tikuhelper']);
  const backend = compose.services.tikuhelper;
  assert.equal(backend.stop_grace_period, '30s');
  assert.deepEqual(backend.ports.map(({ host_ip, target, published }) => ({ host_ip, target, published })), [
    { host_ip: '127.0.0.1', target: 8060, published: '8060' },
    { host_ip: '::1', target: 8060, published: '8060' },
    { host_ip: undefined, target: 8680, published: '8680' },
    { host_ip: undefined, target: 9043, published: '9043' },
  ]);
  for (const [source, target] of [['data', '/app/data'], ['logs', '/app/logs'], ['nginx/extra-config', '/app/nginx-extra'], ['nginx/ssl', '/etc/nginx/ssl'], ['nginx/html', '/usr/share/nginx/html'], ['nginx/logs', '/var/log/nginx']]) {
    assert.ok(backend.volumes.some((mount) => mount.target === target && resolve(mount.source) === join(run, source)), target);
  }
  const logMount = backend.volumes.find(mount => mount.target === '/app/logs');
  assert.equal(logMount.type, 'bind');
  assert.deepEqual(backend.volumes.filter(m => m.type === 'volume').map(m => [m.source, m.target]),
    [['tiku-esdata', '/var/lib/tiku-elasticsearch']]);
  assert.equal(backend.volumes.some(m => /config[.]yaml|trusted_proxies[.]txt/.test(m.target)), false);
  assert.equal(backend.volumes.some((mount) => mount.target === '/usr/share/nginx/html/Wechat_qc_code.jpg'), false, '二维码必须随 html 目录挂载，避免缺失单文件源被 Docker 创建为目录');
  assert.equal(backend.volumes.some((mount) => mount.target === '/etc/nginx/conf.d'), false);
  assert.deepEqual(backend.healthcheck.test, ['CMD', '/app/container-gateway', '--healthcheck']);
  assert.deepEqual(backend.environment, {TIKU_APP_MODE: '', SQL_DSN: 'sqlite:data/tiku.db', TZ: 'Asia/Shanghai'});
  assert.ok(!Object.keys(backend.environment).some((key) => key.startsWith('EXTENSION_')));
});

test('diagnostic log preparation creates a safe root and only repairs an existing one explicitly', async (t) => {
  if (process.platform === 'win32') return t.skip('requires a POSIX filesystem');
  const directory = await mkdtemp(join(tmpdir(), 'tiku-log-preflight-'));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const script = join(directory, 'prepare-log-storage.sh');
  const root = join(directory, 'logs');
  await writeFile(script, await readFile(join(run, 'prepare-log-storage.sh')));
  const invoke = (...args) => execute('sh', [script, ...args]);
  const mode = async path => (await stat(path)).mode & 0o777;

  await chmod(directory, 0o775);
  if (await mode(directory) !== 0o775) return t.skip('test filesystem does not honor chmod');
  const unsafeParent = invoke();
  assert.equal(unsafeParent.status, 1);
  assert.match(unsafeParent.stderr, /部署目录.*允许组或其他用户写入/);
  await assert.rejects(access(root));
  await chmod(directory, 0o700);
  successful(invoke());
  assert.equal(await mode(root), 0o750);
  const existing = join(root, 'existing-receipts-fixture');
  await writeFile(existing, 'must not change', { mode: 0o600 });
  await chmod(root, 0o777);
  if (await mode(root) !== 0o777) return t.skip('test filesystem does not honor chmod');
  const denied = invoke();
  assert.equal(denied.status, 1);
  assert.match(denied.stderr, /0777.*--repair-existing/s);
  assert.equal(await mode(root), 0o777, 'ordinary preparation must not change existing mount permissions');

  successful(invoke('--repair-existing'));
  assert.equal(await mode(root), 0o755, 'only group/other write bits are removed');
  assert.equal(await mode(existing), 0o600);
  assert.equal(await readFile(existing, 'utf8'), 'must not change');
  successful(invoke('--repair-existing'));
  assert.equal(await mode(root), 0o755);

  const outside = join(directory, 'outside');
  await rename(root, join(directory, 'original'));
  await mkdir(outside);
  await chmod(outside, 0o777);
  await symlink(outside, root, 'dir');
  const refused = invoke('--repair-existing');
  assert.equal(refused.status, 1);
  assert.match(refused.stderr, /符号链接/);
  assert.equal(await mode(outside), 0o777, 'a symlink target must not be changed');
});

test('Windows and Linux Compose both bind logs directly without a diagnostic volume', (t) => {
  const result = execute('docker', ['compose', '-f', join(run, 'docker-compose.yml'), 'config', '--format', 'json']);
  if (result.error?.code === 'ENOENT') return t.skip('Docker Compose CLI is unavailable');
  const compose = JSON.parse(successful(result));
  const backend = compose.services.tikuhelper;
  assert.equal(backend.volumes.some(m => m.target === '/app/diagnostics'), false);
  assert.equal(backend.volumes.some(m => m.type === 'volume' && m.target.startsWith('/app/')), false);
  for (const dir of ['logs', 'data']) {
    const mount = backend.volumes.find(m => m.target === '/app/' + dir);
    assert.equal(mount.type, 'bind');
    assert.equal(resolve(mount.source), join(run, dir));
  }
});

test('diagnostic volume imports a shared bind once and survives container replacement', { timeout: 120000 }, async (t) => {
  const image = process.env.TIKU_GATEWAY_TEST_IMAGE;
  if (!image) return t.skip('Set TIKU_GATEWAY_TEST_IMAGE for a real diagnostic volume');
  const directory = await mkdtemp(join(tmpdir(), 'tiku-volume-'));
  const name = 'tiku-diag-' + process.pid + '-' + Date.now();
  const settings = join(directory, 'logs/extension/settings.json');
  const policy = '{"enabled":false,"retention_days":0,"max_size":0,"max_unit":"TB"}';
  await mkdir(dirname(settings), { recursive: true });
  // The application rotates its own logs on restart. Leave the directory
  // owned by the test runner so the fixture can remove its archive.
  await mkdir(join(directory, 'logs/archive'));
  await chmod(join(directory, 'logs/archive'), 0o777);
  await writeFile(settings, policy);
  await chmod(join(directory, 'logs'), 0o777);
  successful(execute('docker', ['volume', 'create', name]));
  t.after(async () => {
    execute('docker', ['rm', '-f', name]);
    successful(execute('docker', ['volume', 'rm', name]));
    await rm(directory, { recursive: true, force: true });
  });
  const args = ['--network', 'none', '--pull=never', '-e', 'SQL_DSN=sqlite:data/fixture.db',
    '--tmpfs', '/app/data', '-v', join(directory, 'logs') + ':/app/logs'];
  const exec = (...cmd) => successful(execute('docker', ['exec', name, ...cmd]));
  const copy = '/app/diagnostics/store/extension/settings.json';
  for (const cold of [false, true]) {
    successful(execute('docker', ['run', '-d', '--name', name, ...args, '-v', name + ':/app/diagnostics', image]));
    await eventually(() => assert.equal(JSON.parse(exec('wget', '-qO-', 'http://127.0.0.1:8060/readyz')).status, 'ready'), 'volume startup');
    assert.equal(exec('stat', '-c', '%a', '/app/diagnostics/store'), '700');
    assert.equal(exec('stat', '-c', '%a', copy), '600');
    assert.equal(exec('cat', copy), policy);
    assert.doesNotMatch(successful(execute('docker', ['logs', name])), /清理扩展诊断日志失败/);
    successful(execute('docker', ['stop', '-t', '15', name]));
    successful(execute('docker', ['rm', name]));
    if (!cold) {
      assert.equal(await readFile(settings, 'utf8'), policy);
      await writeFile(settings, 'retired source must not be re-imported');
    }
  }
});

test('gateway explicitly repairs the diagnostic log bind without touching receipts', async (t) => {
  const image = process.env.TIKU_GATEWAY_TEST_IMAGE;
  if (!image) return t.skip('Set TIKU_GATEWAY_TEST_IMAGE to run the image maintenance command');
  const directory = await mkdtemp(join(tmpdir(), 'tiku-gateway-log-storage-'));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const logs = join(directory, 'logs');
  const journal = join(logs, 'client', '.diagnostic-receipts');
  const db = join(journal, 'journal.sqlite');
  const bytes = Buffer.from('existing receipt bytes');
  const mode = async path => (await stat(path)).mode & 0o777;
  await mkdir(journal, { recursive: true, mode: 0o700 });
  await writeFile(db, bytes, { mode: 0o600 });
  await chmod(logs, 0o777);
  const invoke = (readonly = false) => execute('docker', [
    'run', '--rm', '--pull', 'never', '--network', 'none',
    '--mount', `type=bind,src=${logs},dst=/app/logs${readonly ? ',readonly' : ''}`,
    image, '--repair-log-storage',
  ]);

  const denied = invoke(true);
  assert.equal(denied.status, 1, denied.stdout || denied.stderr);
  assert.match(denied.stderr, /cannot repair diagnostic log storage \/app\/logs/);
  assert.equal(await mode(logs), 0o777);
  assert.match(successful(invoke()), /0777 -> 0755/);
  assert.equal(await mode(logs), 0o755);
  assert.equal(await mode(journal), 0o700);
  assert.equal(await mode(db), 0o600);
  assert.deepEqual(await readFile(db), bytes);
  assert.match(successful(invoke()), /0755 -> 0755/);
});

async function request(port, encrypted = false, headers = {}, path = '/probe', method = 'GET') {
  return new Promise((resolveRequest, reject) => {
    const req = (encrypted ? https : http).request({ hostname: '127.0.0.1', port, path, method, headers, rejectUnauthorized: false, timeout: 1500, agent: false }, (res) => {
      let body = '';
      res.setEncoding('utf8');
      res.on('data', (chunk) => { body += chunk; });
      res.on('end', () => {
        try { assert.equal(res.statusCode, 200, body); resolveRequest(JSON.parse(body)); } catch (error) { reject(error); }
      });
    });
    req.on('timeout', () => req.destroy(new Error('proxy probe timed out')));
    req.on('error', reject);
    req.end();
  });
}
async function eventually(check, message, attempts = 120) {
  let last;
  for (let i = 0; i < attempts; i++) {
    try { return await check(); } catch (error) { last = error; await delay(100); }
  }
  throw new Error(`${message}: ${last?.stack || last}`);
}
async function peerSerial(port, servername) {
  return new Promise((resolvePeer, reject) => {
    const socket = tls.connect({ host: '127.0.0.1', port, servername, rejectUnauthorized: false }, () => {
      const serial = socket.getPeerCertificate().serialNumber;
      socket.end(); resolvePeer(serial);
    });
    socket.setTimeout(1500, () => socket.destroy(new Error('TLS probe timeout')));
    socket.on('error', reject);
  });
}
async function websocket(port) {
  return new Promise((resolveUpgrade, reject) => {
    const req = http.request({ host: '127.0.0.1', port, path: '/probe', headers: { Connection: 'Upgrade', Upgrade: 'websocket' } });
    req.on('upgrade', (res, socket) => { socket.destroy(); resolveUpgrade(res.statusCode); });
    req.on('error', reject); req.setTimeout(2000, () => req.destroy(new Error('WS timeout'))); req.end();
  });
}

test('container gateway forwards headers and WebSocket, safely rotates SNI snapshots, and supervises children', { timeout: 240000 }, async (t) => {
  const image = process.env.TIKU_GATEWAY_TEST_IMAGE;
  if (!image) return t.skip('Set TIKU_GATEWAY_TEST_IMAGE to run isolated real-container regression');
  successful(execute('docker', ['image', 'inspect', image]));
  const directory = await mkdtemp(join(tmpdir(), 'tiku-gateway-'));
  const name = `tiku-gateway-test-${process.pid}-${Date.now()}`;
  const extra = join(directory, 'extra'); const certs = join(directory, 'ssl');
  const qr = join(directory, 'Wechat_qc_code.jpg'); await writeFile(qr, 'operator fixture, must not be served by Nginx');
  await mkdir(extra); await mkdir(certs);
  const fixture = join(directory, process.platform === 'win32' ? 'fixture.exe' : 'fixture');
  const backend = join(directory, 'backend');
  const arch = successful(execute('docker', ['image', 'inspect', '--format', '{{.Architecture}}', image]));
  successful(execute('go', ['build', '-buildvcs=false', '-o', fixture, './internal/gateway/testdata/probe'], { timeout: 150000 }));
  successful(execute('go', ['build', '-buildvcs=false', '-o', backend, './internal/gateway/testdata/probe'], { timeout: 150000, env: { ...process.env, GOOS: 'linux', GOARCH: arch, CGO_ENABLED: '0' } }));
  let running = false;
  let ports = [];
  const ownedPorts = [];
  const readPorts = async () => {
    // Docker can acknowledge restart while the ephemeral loopback mappings are still being recreated.
    const mapped = await eventually(() => {
      const bindings = JSON.parse(successful(execute('docker', ['inspect', '--format', '{{json .NetworkSettings.Ports}}', name])));
      return [8060, 8680, 9043].map((p) => {
        const entry = bindings?.[`${p}/tcp`]?.find((b) => b.HostIp === '127.0.0.1');
        assert.ok(entry && Number(entry.HostPort) > 0, `waiting for owned loopback binding: ${p}`);
        return Number(entry.HostPort);
      });
    }, 'all three ephemeral gateway ports must be available', 60);
    ports = mapped;
    ownedPorts.push(...ports.map((port, i) => [port, i === 2]));
  };
  const removeGateway = () => {
    const state = successful(execute('docker', ['inspect', '--format', '{{.State.Running}}', name]));
    if (state === 'true') successful(execute('docker', ['stop', '--time', '25', name], { timeout: 60000 }));
    successful(execute('docker', ['rm', '-v', name], { timeout: 90000 }));
    running = false;
  };
  t.after(async () => {
    if (running) removeGateway();
    for (const [port, encrypted] of ownedPorts) {
      await assert.rejects(request(port, encrypted), 'owned temporary port must be released');
    }
    await rm(directory, { recursive: true, force: true });
  });
  const setProxyPolicy = raw => successful(execute('docker', ['exec', name, '/app/tiku-adapter', 'set-fixture-proxies', raw]));
  const start = async () => {
    successful(execute('docker', ['run', '-d', '--pull=never', '--name', name, '--tmpfs', '/app/data', '--env', 'SQL_DSN=sqlite:/app/data/proxy-test.db',
      '--mount', `type=bind,source=${extra},target=/app/nginx-extra,readonly`,
      '--mount', `type=bind,source=${qr},target=/usr/share/nginx/html/Wechat_qc_code.jpg,readonly`,
      '--mount', `type=bind,source=${certs},target=/etc/nginx/ssl,readonly`,
      '--mount', `type=bind,source=${backend},target=/app/tiku-adapter,readonly`,
      '-p', '127.0.0.1::8060', '-p', '127.0.0.1::8680', '-p', '127.0.0.1::9043', image]));
    running = true;
    await readPorts();
  };
  const certificate = (stem, names, before, after, serial, kind = 'ec') => successful(execute(fixture, ['cert', certs, stem, names, before, after, kind, String(serial)]));
  await start();
  try {
    await eventually(() => request(ports[0]), 'HTTP-only direct start');
    assert.equal((await request(ports[0])).listen, 8060);
    const direct = await request(ports[0], false, {}, '/api/direct-probe');
    assert.equal(direct.headers.Forwarded, undefined);
    assert.equal(direct.headers['X-Forwarded-For'], undefined);
    await eventually(async () => {
      const data = await request(ports[1], false, { 'X-Forwarded-For':'198.51.100.99' });
      assert.equal(data.headers['X-Forwarded-For'][0], '198.51.100.99');
    }, 'gateway reads its first empty proxy policy from SQLite');
    const accessLog = () => successful(execute('docker', ['exec', name, 'cat', '/var/log/nginx/access.log']));
    assert.doesNotMatch(accessLog(), /direct-probe/);
    await request(ports[1], false, {}, '/api/proxy-probe');
    assert.match(accessLog(), /proxy-probe/);
    assert.match(successful(execute('docker', ['exec', name, '/app/container-gateway', '--healthcheck'])), /HTTP ready; HTTPS 未启用/);
    await eventually(() => assert.rejects(request(ports[2], true)), 'empty certificate directory does not start TLS');
    {
      const port = ports[1];
      const data = await request(port, false, { Host: 'scripts.example:8680', 'X-Forwarded-For': '198.51.100.99, 203.0.113.7', 'X-Forwarded-Proto': 'https', Forwarded: 'for=spoof' });
      assert.equal(data.host, 'scripts.example:8680');
      // Even a mounted QR is decided by the application's Host policy, never Nginx.
      for (const host of ['ordinary.example:8680', 'short.example:8680', 'unknown.example:8680']) {
        const seen = await request(port, false, { Host: host }, '/api/Wechat_qc_code');
        assert.equal(seen.host, host);
        t.diagnostic(`real HTTP: upstream received ${seen.host} for the mounted QR path`);
      }
      assert.equal(data.headers['X-Forwarded-For'][0], '198.51.100.99');
      assert.equal(data.headers['X-Forwarded-Proto'][0], 'http');
      assert.equal(data.headers.Forwarded, undefined);
      const originalPeer = await request(port, false, {}, '/api/agreements/status');
      const agreement = await request(port, false, { 'X-Forwarded-For': '198.51.100.99', Forwarded: 'for=spoof' }, '/api/agreements/status');
      assert.equal(agreement.headers.Forwarded[0], 'by=_tiku_agreement_gateway');
      assert.equal(agreement.headers['X-Forwarded-For'][0], originalPeer.headers['X-Forwarded-For'][0]);
      assert.notEqual(agreement.headers['X-Forwarded-For'][0], '198.51.100.99');
      for (const path of ['/api/extension-logs/status', '/api/extension-logs/status/admission']) {
        for (const method of ['POST', 'OPTIONS']) {
          const status = await request(port, false, { 'X-Forwarded-For': '198.51.100.99' }, path + '?mode=extension', method);
          assert.deepEqual(status.headers.Forwarded, ['by=_tiku_agreement_gateway']);
          assert.deepEqual(status.headers['X-Forwarded-For'], originalPeer.headers['X-Forwarded-For']);
        }
        assert.equal((await request(port, false, {}, path)).headers.Forwarded, undefined);
      }
      assert.equal((await request(port, false, {}, '/api/extension-logs/status/sibling', 'POST')).headers.Forwarded, undefined);
      assert.equal(data.listen, 8061);
    }
    assert.equal(await websocket(ports[1]), 101);
    certificate('old', 'one.example,*.wild.example', '-2h', '2h', 11, 'rsa');
    certificate('new', 'one.example,two.example', '-1h', '1h', 22);
    await rename(join(certs, 'old.certificate'), join(certs, 'fullchain.pem'));
    await rename(join(certs, 'old.private'), join(certs, 'privkey.key'));
	    await eventually(() => assert.match(successful(execute('docker', ['exec', name, '/app/container-gateway', '--healthcheck'])), /HTTP ready/), 'certificate reload health');
    await eventually(async () => assert.equal(await peerSerial(ports[2], 'one.example'), '16'), 'newest exact SAN');
    assert.equal(await peerSerial(ports[2], 'x.wild.example'), '0B');
		assert.equal(await peerSerial(ports[2], 'X.WILD.EXAMPLE'), '0B');
    assert.equal(await peerSerial(ports[2], 'unknown.example'), '0B');
    successful(execute('docker', ['exec', name, 'sh', '-c', 'for key in /run/tiku-gateway/generation-*/*.key; do [ "$(stat -c %a "$key")" = 600 ] || exit 1; done']));
    const tlsData = await request(ports[2], true, { 'X-Forwarded-Proto': 'http' });
    assert.equal(tlsData.headers['X-Forwarded-Proto'][0], 'https');
    for (const path of ['/api/extension-logs/status', '/api/extension-logs/status/admission']) {
      const status = await request(ports[2], true, {}, path + '?mode=native_browser', 'POST');
      assert.deepEqual(status.headers['X-Forwarded-Proto'], ['https']);
      assert.deepEqual(status.headers.Forwarded, ['by=_tiku_agreement_gateway']);
    }
    await writeFile(join(certs, 'new.private'), 'broken key');
    const original = 'server { listen 127.0.0.1:18081; server_name extra.example; return 204; }\n';
    await writeFile(join(extra, 'custom.conf'), `${original}\n# trigger safe reload with an external extension\n`);
    await delay(4000);
    assert.equal(await peerSerial(ports[2], 'one.example'), '16');
    successful(execute('docker', ['exec', name, '/app/container-gateway', '--healthcheck']));
    await writeFile(join(extra, 'custom.conf'), 'invalid_nginx_directive;\n');
    await delay(4000);
    assert.equal(await peerSerial(ports[2], 'one.example'), '16');
    successful(execute('docker', ['exec', name, '/app/container-gateway', '--healthcheck']));
    await writeFile(join(extra, 'custom.conf'), original);
    certificate('replacement', 'one.example', '-10m', '1h', 33);
    await eventually(async () => assert.equal(await peerSerial(ports[2], 'one.example'), '21'), 'actual worker reload accepts replacement SAN');
    await request(ports[1], false, {}, '/css/private-entry-probe');
    const access = successful(execute('docker', ['exec', name, 'cat', '/var/log/nginx/access.log']));
    assert.match(access, /\[public-entry\]/); assert.ok(!access.includes('/css/private-entry-probe'));
    // A restart retains container-local active.conf: startup must not reload a nonexistent master.
    successful(execute('docker', ['restart', '--time', '25', name], { timeout: 60000 }));
    await readPorts();
    await eventually(() => request(ports[1]), 'restart with previous runtime state');
    // Explicit proxy peer trust applies to the original TCP peer, independently of XFF.
    const gateway = JSON.parse(successful(execute('docker', ['inspect', name])))[0].NetworkSettings.Networks.bridge.Gateway;
    removeGateway();
    await rm(certs, { recursive: true }); await mkdir(certs);
    certificate('short-lived', 'expiry.example', '-1m', '10s', 44);
    await start();
    await eventually(() => request(ports[1]), 'gateway with database fixture');
    setProxyPolicy(JSON.stringify([gateway]));
    const forwardedHTTPS = async () => (await request(ports[1], false, { 'X-Forwarded-Proto': 'https' })).headers['X-Forwarded-Proto'][0];
    await eventually(async () => assert.equal(await forwardedHTTPS(), 'https'), 'gateway applies explicitly trusted peer');
    setProxyPolicy('malformed');
    await eventually(() => assert.equal(successful(execute('docker', ['exec', name, 'cat', '/run/tiku-gateway/proxy.status'])), 'failed'),
      'invalid database value reported');
    assert.equal(await forwardedHTTPS(), 'https', 'failed reload retains the previous worker policy');
    setProxyPolicy(JSON.stringify([gateway]));
    const forwarded = await request(ports[1], false, { 'X-Forwarded-Proto': 'https', 'X-Forwarded-For': '203.0.113.9' });
    assert.equal(forwarded.headers['X-Forwarded-Proto'][0], 'https');
    assert.equal(forwarded.headers['X-Forwarded-For'][0], '203.0.113.9');
    const agreement = await request(ports[1], false, { 'X-Forwarded-For': '203.0.113.9' }, '/api/admin/agreements/records');
    assert.equal(agreement.headers.Forwarded[0], 'by=_tiku_agreement_gateway');
    assert.equal(agreement.headers['X-Forwarded-For'][0], '203.0.113.9');
    for (const path of ['/api/extension-logs/status', '/api/extension-logs/status/admission']) {
      for (const method of ['POST', 'OPTIONS']) {
        for (const [xff, want] of [
          ['203.0.113.9', ['203.0.113.9']],
          ['2001:db8::7', ['2001:db8::7']],
          [undefined, undefined],
          ['203.0.113.9, 203.0.113.7', undefined],
          [['203.0.113.9', '203.0.113.9'], undefined],
        ]) {
          const headers = xff === undefined ? {} : { 'X-Forwarded-For': xff };
          const status = await request(ports[1], false, headers, path + '?mode=extension', method);
          assert.deepEqual(status.headers.Forwarded, ['by=_tiku_agreement_gateway']);
          assert.deepEqual(status.headers['X-Forwarded-For'], want);
        }
      }
    }
    await eventually(async () => assert.equal(await peerSerial(ports[2], 'expiry.example'), '2C'), 'short-lived TLS snapshot accepted');
    await eventually(() => assert.match(successful(execute('docker', ['exec', name, '/app/container-gateway', '--healthcheck'])), /HTTP ready; HTTPS 未就绪/), 'natural expiry reports unready TLS', 180);
    await eventually(async () => assert.equal(await peerSerial(ports[2], 'expiry.example'), '2C'), 'expired pair keeps the TLS listener');
    await request(ports[2], true);
    await request(ports[1]);
    certificate('renewed', 'expiry.example', '-1m', '1h', 55);
    await eventually(async () => assert.equal(await peerSerial(ports[2], 'expiry.example'), '37'), 'renewed certificate restores TLS');
    // Kill Nginx only; PID 1 must stop its backend and exit.
    successful(execute('docker', ['exec', name, 'sh', '-c', 'kill -TERM "$(cat /run/tiku-gateway/nginx.pid)"']));
    await eventually(() => assert.equal(successful(execute('docker', ['inspect', '--format', '{{.State.Running}}', name])), 'false'), 'Nginx exit propagation');
  } catch (error) {
    const logs = execute('docker', ['logs', name]);
    error.message += `\ncontainer logs:\n${logs.stdout}\n${logs.stderr}`;
    throw error;
  }
});

test('production gateway starts a private real backend, preserves admin initialization and writes both logs', { timeout: 180000 }, async (t) => {
  const image = process.env.TIKU_GATEWAY_TEST_IMAGE;
  if (!image) return t.skip('Set TIKU_GATEWAY_TEST_IMAGE to run real backend smoke');
  const directory = await mkdtemp(join(tmpdir(), 'tiku-gateway-backend-'));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const probe = join(directory, 'db-probe');
  const arch = successful(execute('docker', ['image', 'inspect', '--format', '{{.Architecture}}', image]));
  successful(execute('go', ['build', '-buildvcs=false', '-o', probe, './scripts/ci/s04-fixture'], {
    timeout: 150000, env: { ...process.env, GOOS: 'linux', GOARCH: arch, CGO_ENABLED: '0' },
  }));
  const originProbe = join(directory, 'origin-probe');
  successful(execute('go', ['build', '-buildvcs=false', '-o', originProbe, './internal/gateway/testdata/probe'], {
    timeout: 150000, env: { ...process.env, GOOS: 'linux', GOARCH: arch, CGO_ENABLED: '0' },
  }));
  const picture = join(directory, 'Wechat_qc_code.jpg'); await writeFile(picture, '');
  const certs = join(directory, 'ssl'); await mkdir(certs);
  const marker = join(directory, 'fixture-marker');
  await writeFile(marker, 'tikuhelper-s04-synthetic-only\n');
  for (const mode of ['default', 'local']) {
    const name = `tiku-gateway-admin-${mode}-${process.pid}-${Date.now()}`;
    // The built-in S04 helper accepts only a marked synthetic data/fixture.db and compares bcrypt internally.
    const fixturePassword = 'S04-New-Fixture!2026';
    successful(execute('docker', ['run', '-d', '--pull=never', '--network', 'none', '--name', name,
      '--env', 'TIKU_APP_MODE=production', '--env', 'SQL_DSN=sqlite:data/fixture.db',
      '--env', 'EXTENSION_UPDATE_ENABLED=false', '--env', 'EXTENSION_EDGE_ID=', '--env', 'EXTENSION_CHROME_ID=',
      '--tmpfs', '/app/data',
      '--mount', `type=bind,source=${certs},target=/etc/nginx/ssl,readonly`,
      '--mount', `type=bind,source=${originProbe},target=/origin-probe,readonly`,
      '--mount', `type=bind,source=${picture},target=/usr/share/nginx/html/Wechat_qc_code.jpg,readonly`,
      '--mount', `type=bind,source=${marker},target=/app/.s04-fixture,readonly`,
      '--mount', `type=bind,source=${probe},target=/fixture-probe,readonly`,
      image]));
    try {
      assert.equal(successful(execute('docker', ['inspect', '--format', '{{.HostConfig.NetworkMode}}', name])), 'none');
      const exec = (cmd, options = {}) => successful(execute('docker', ['exec', name, ...cmd], options));
      const ready = (port) => JSON.parse(exec(['wget', '-qO-', `http://127.0.0.1:${port}/readyz`]));
      await eventually(() => assert.equal(ready(8061).status, 'ready'), 'private standalone backend readiness', 200);
      assert.equal(ready(8060).status, 'ready');
      assert.equal(ready(8680).status, 'ready');
      const revision = process.env.TIKU_GATEWAY_TEST_REVISION;
      if (revision) {
        const html = exec(['wget', '-qO-', 'http://127.0.0.1:8680/']);
        assert.ok(html.includes(`name="source-revision" content="${revision}"`), 'image must embed the checked-out commit');
      }
      const publicRoute = '/api/public/register-status';
      exec(['wget', '-qO-', 'http://127.0.0.1:8060' + publicRoute]);
      assert.ok(!exec(['cat', '/var/log/nginx/access.log']).includes(publicRoute), 'direct request reached Nginx');
      exec(['wget', '-qO-', 'http://127.0.0.1:8680' + publicRoute]);
      assert.ok(exec(['cat', '/var/log/nginx/access.log']).includes(publicRoute), 'Nginx missed public request');
      assert.match(exec(['/app/container-gateway', '--healthcheck']), /HTTP ready; HTTPS 未启用/);
      if (mode === 'default') {
        const seeded = JSON.parse(exec(['/fixture-probe', 'seed-gateway-hosts', '--db', '/app/data/fixture.db']));
        assert.equal(seeded.ok, true);
        const generated = execute('docker', ['exec', name, '/origin-probe', 'qr-fixture'], { encoding: null });
        assert.equal(generated.status, 0); assert.ok(generated.stdout.length > 32);
        await writeFile(picture, generated.stdout);
        const expectedDigest = createHash('sha256').update(generated.stdout).digest('hex');
        const rows = JSON.parse(exec(['/origin-probe', 'host-matrix']));
        const hosts = ['localhost', '127.0.0.1', 'free.example.test', 'tiku.example.test', 'unknown.invalid', 'a.example.test'];
        const routes = ['GET /', 'GET /api/public/register-status', 'GET /api/Wechat_qc_code', 'HEAD /api/Wechat_qc_code'];
        const expectedRows = hosts.flatMap((host) => routes.map((route) => host + ':8680 ' + route));
        assert.deepEqual(rows.map((r) => r.Host + ' ' + r.Method + ' ' + r.Path).sort(), expectedRows.sort());
        for (const r of rows) {
          const normal = r.Host !== 'a.example.test:8680';
          assert.equal(r.Status, normal ? 200 : 404, `${r.Host} ${r.Method} ${r.Path}`);
          if (normal && r.Path === '/') assert.equal(r.SPA, true);
          else if (normal && r.Path === '/api/public/register-status') assert.equal(r.JSON, true);
          else if (normal) {
            assert.equal(r.Type, 'image/jpeg');
            if (r.Method === 'GET') assert.equal(r.SHA256, expectedDigest); else assert.equal(r.Bytes, 0);
          } else {
            assert.equal(r.SPA, false); assert.notEqual(r.Type, 'image/jpeg');
          }
          t.diagnostic(`real Nginx -> real Go ${r.Host} ${r.Method} ${r.Path}: ${r.Status} ${r.Type || '-'}`);
        }
      }
      const db = (operation) => {
        const report = JSON.parse(exec(['/fixture-probe', operation, '--db', '/app/data/fixture.db']));
        assert.equal(report.ok, true); assert.equal(report.quickCheck, 'ok'); assert.equal(report.userCount, 1);
        assert.equal(report.expectedPasswordMatches, true); assert.equal(report.bcrypt, true);
      };
      if (mode === 'local') {
        db('verify-default');
        const setup = execute('docker', ['exec', '-i', name, '/app/container-gateway', '--init-admin-password'],
          { input: `123456\n${fixturePassword}\n${fixturePassword}\n` });
        successful(setup); // The CLI intentionally writes prompts and its success message to stderr.
        assert.match(setup.stderr, /管理员初始设置完成/);
      }
      db(mode === 'local' ? 'verify-new' : 'verify-default');
      exec(['sh', '-ec', 'test -s /var/log/nginx/access.log; grep -Fq "[public-entry]" /var/log/nginx/access.log; grep -q . /app/logs/Tiku*.txt']);
      successful(execute('docker', ['stop', '--time', '25', name], { timeout: 60000 }));
      assert.equal(successful(execute('docker', ['inspect', '--format', '{{.State.ExitCode}}', name])), '0');
      t.diagnostic(`${mode}: standalone and gateway ready; admin bcrypt/local policy verified; app/Nginx logs nonempty; graceful exit 0`);
    } finally {
      successful(execute('docker', ['rm', '-fv', name], { timeout: 90000 }));
    }
  }
});

// Docker Desktop can report two different ephemeral ::1 bindings for one
// target when -p uses an omitted host port. Reserve a shared port per target,
// as in Compose, and verify the complete set of bindings before connecting.
async function dualLoopbackPorts(targets) {
  const reservations = [];
  const ports = new Map();
  const reserve = async (host, port) => {
    const server = http.createServer();
    reservations.push(server);
    server.listen({ host, port, ipv6Only: host === '::1' });
    await once(server, 'listening');
    return server.address().port;
  };
  try {
    for (const target of targets) {
      for (let attempt = 0; ; attempt++) {
        const port = await reserve('127.0.0.1', 0);
        try {
          await reserve('::1', port);
          ports.set(target, port);
          break;
        } catch (error) {
          if (error.code !== 'EADDRINUSE' || attempt >= 4) throw error;
        }
      }
    }
    return ports;
  } finally {
    await Promise.all(reservations.filter(s => s.listening).map(s => new Promise(done => s.close(done))));
  }
}

async function startDualLoopback(t, image, name) {
  // WSL and the host OS have different port reservations. Retry only if
  // Docker explicitly rejected the port allocation before the app started.
  for (let attempt = 0; ; attempt++) {
    const ports = await dualLoopbackPorts([8060, 8680]);
    const publish = [...ports].flatMap(([target, port]) => [
      '-p', `127.0.0.1:${port}:${target}`, '-p', `[::1]:${port}:${target}`,
    ]);
    const container = successful(execute('docker', ['create', '--pull=never', '--name', name,
      '--env', 'SQL_DSN=sqlite:data/fixture.db', '--env', 'EXTENSION_UPDATE_ENABLED=false',
      '--env', 'EXTENSION_EDGE_ID=', '--env', 'EXTENSION_CHROME_ID=', '--env', 'TIKU_SQP_ENABLED=false',
      '--tmpfs', '/app/data', ...publish, image], { timeout: 60000 }));
    const remove = () => successful(execute('docker', ['rm', '-fv', container], { timeout: 90000 }));
    const start = execute('docker', ['start', container], { timeout: 60000 });
    if (start.status === 0) {
      t.after(remove);
      return { container, ports };
    }
    remove();
    if (start.error || attempt >= 4 || !/ports are not available|port is already allocated|address already in use/i.test(start.stderr)) {
      successful(start);
    }
    t.diagnostic('Docker could not reserve the host port pair. Selecting fresh loopback ports.');
  }
}

test('host IPv4 and IPv6 loopback publishing reaches Go directly and preserves HTTP boundaries', { timeout: 180000 }, async t => {
  const image = process.env.TIKU_GATEWAY_TEST_IMAGE;
  if (!image) return t.skip('Set TIKU_GATEWAY_TEST_IMAGE to verify dual-stack Docker publication');
  const name = `tiku-dual-stack-${process.pid}-${Date.now()}`;
  const { container, ports } = await startDualLoopback(t, image, name);
  const bindings = JSON.parse(successful(execute('docker', ['inspect', '--format', '{{json .NetworkSettings.Ports}}', container])));
  for (const port of [8061, 9200, 9300]) assert.equal(bindings[port + '/tcp']?.length || 0, 0);
  const access = () => successful(execute('docker', ['exec', container, 'cat', '/var/log/nginx/access.log']));
  const status = (hostname, port, headers = {}) => new Promise((resolveStatus, reject) => {
    const req = http.get({ hostname, port, headers, path: '/api/search/health', timeout: 2500, agent: false }, res => {
      res.resume();
      res.on('end', () => resolveStatus(res.statusCode));
    });
    req.on('error', reject);
    req.on('timeout', () => req.destroy(new Error('loopback request timed out')));
  });
  for (const [target, port] of ports) {
    assert.deepEqual(bindings[target + '/tcp'].map(b => [b.HostIp, Number(b.HostPort)]).sort(),
      [['127.0.0.1', port], ['::1', port]]);
    for (const host of ['127.0.0.1', '::1']) {
      // The unauthenticated private client reaches token validation. A public
      // Host or caller-supplied proxy chain is refused at the transport layer.
      await eventually(async () => assert.equal(await status(host, port), 401), host + ' listener ' + target, 200);
      assert.equal(await status(host, port, { Host: 'public.example.test' }), 403);
      assert.equal(await status(host, port, { 'X-Forwarded-For': '127.0.0.1', 'X-Forwarded-Proto': 'https',
        Forwarded: 'by=_tiku_agreement_gateway', 'X-Tiku-Local-Agreement': '0'.repeat(64) }), 403);
    }
    // Host IPv6 publication may be forwarded to an IPv4 container address.
    // Check the real IPv6 socket separately from inside the container.
    const ready = successful(execute('docker', ['exec', container, 'wget', '--no-proxy', '-qO-', `http://[::1]:${target}/readyz`]));
    assert.equal(JSON.parse(ready).status, 'ready');
    assert.equal(access().includes('/api/search/health'), target === 8680);
    t.diagnostic(`IPv4/IPv6 loopback :${port} -> :${target}: private 401, public/spoof 403, container [::1] ready`);
  }
});
