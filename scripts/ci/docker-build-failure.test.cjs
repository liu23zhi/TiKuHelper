const { test } = require('node:test')
const assert = require('node:assert/strict')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const { spawnSync } = require('node:child_process')
const { checksums, packageRun, elasticRun } = require('./docker-runtime-contract.cjs')

const root = process.env.TIKU_PROJECT_ROOT || path.resolve(__dirname, '../..')
const source = fs.readFileSync(path.join(root, 'Dockerfile'), 'utf8')
const runtime = source.replace(/\\\r?\n[ \t]*/g, ' ').split(/^FROM /im).at(-1).split(/\r?\n/)

// There is no inherited PATH. Every external command, including cleanup, is a
// fixture shell containing only builtins. -f also keeps the apt glob literal.
const stub = `#!/bin/sh
set -eu
program=\${0##*/}
if [ "$program" = sha512sum ]; then
  read -r digest file
  [ "$digest" = "$EXPECTED_HASH" ] && [ "$file" = /tmp/es.tgz ] || exit 89
fi
if [ "$program" = apt-get ] && [ "$1" = install ]; then
  [ "$DEBIAN_FRONTEND" = noninteractive ] || exit 90
fi
step=$program
if [ "$#" -gt 0 ]; then step="$program $*"; fi
printf '%s\\n' "$step"
if [ "$step" = "$BREAK_AT" ]; then
  printf 'injected failure: %s\\n' "$step" >&2
  exit 41
fi
`

function simulate(approved, arch, failure = '') {
  const matches = runtime.filter(line => line === approved)
  assert.equal(matches.length, 1, 'refuse to execute an unreviewed or missing Dockerfile command')
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'tiku-docker-failure-'))
  try {
    for (const name of ['apt-get', 'update-ca-certificates', 'rm', 'wget', 'sha512sum', 'mkdir', 'tar', 'groupadd', 'useradd', 'chown']) {
      fs.writeFileSync(path.join(dir, name), stub, { mode: 0o700 })
    }
    const result = spawnSync('/bin/sh', ['-f', '-c', matches[0].slice(4)], {
      cwd: dir, encoding: 'utf8', timeout: 10000,
      env: { PATH: dir, BREAK_AT: failure, TARGETARCH: arch, EXPECTED_HASH: checksums[arch] || '' },
    })
    assert.ifError(result.error)
    assert.equal(result.signal, null)
    return result
  } finally {
    fs.rmSync(dir, { recursive: true, force: true })
  }
}

function verify(name, command, arch, steps) {
  for (const [i, step] of steps.entries()) {
    test(name + ' stops on ' + step, () => {
      const result = simulate(command, arch, step)
      assert.equal(result.status, 41)
      assert.equal(result.stdout, steps.slice(0, i + 1).join('\n') + '\n')
      assert.equal(result.stderr, 'injected failure: ' + step + '\n')
    })
  }
  test(name + ' succeeds in the reviewed order', () => {
    const result = simulate(command, arch)
    assert.equal(result.status, 0)
    assert.equal(result.stdout, steps.join('\n') + '\n')
    assert.equal(result.stderr, '')
  })
}

verify('Ubuntu runtime', packageRun, 'amd64', [
  'apt-get update',
  'apt-get install -y --no-install-recommends ca-certificates tzdata nginx wget',
  'update-ca-certificates',
  'rm -rf /var/lib/apt/lists/*',
])
for (const [arch, suffix] of [['amd64', 'x86_64'], ['arm64', 'aarch64']]) {
  verify('Elasticsearch ' + arch, elasticRun, arch, [
    'wget -q -O /tmp/es.tgz https://artifacts.elastic.co/downloads/elasticsearch/elasticsearch-8.19.26-linux-' + suffix + '.tar.gz',
    'sha512sum --check -',
    'mkdir -p /opt/elasticsearch /var/lib/tiku-elasticsearch',
    'tar -xzf /tmp/es.tgz --no-same-owner --strip-components=1 -C /opt/elasticsearch',
    'rm /tmp/es.tgz',
    'mkdir -p /opt/elasticsearch/logs',
    'groupadd --gid 10001 elasticsearch',
    'useradd --uid 10001 --gid 10001 --home-dir /opt/elasticsearch --no-create-home elasticsearch',
    'chown -R 10001:10001 /opt/elasticsearch/config /opt/elasticsearch/logs /var/lib/tiku-elasticsearch',
  ])
}

test('unsupported architecture fails before any download or filesystem command', () => {
  const result = simulate(elasticRun, 'unsupported')
  assert.equal(result.status, 1)
  assert.equal(result.stdout, '')
  assert.equal(result.stderr, 'unsupported architecture: unsupported\n')
})
