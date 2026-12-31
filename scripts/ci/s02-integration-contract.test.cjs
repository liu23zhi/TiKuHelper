const { test } = require('node:test')
const assert = require('node:assert/strict')
const fs = require('node:fs'), os = require('node:os'), path = require('node:path')
const { spawnSync } = require('node:child_process')
const { root, checkIntegration } = require('./workflow-contract.cjs')
test('S02 runs in the integration job with its locked UI dependencies', () => {
  checkIntegration('test:integration:s02', 'run-s02-persisted-flow.cjs')
})
test('SVG integration runner propagates compiler failure and never proceeds to the native check', () => {
  const temp = fs.mkdtempSync(path.join(os.tmpdir(), 'tikuhelper-s02-runner-contract-'))
  try {
    const fake = path.join(temp, 'go-failure')
    fs.writeFileSync(fake, '#!/bin/sh\nprintf "S02_COMPILE_FAILURE_FIXTURE\\n" >&2\nexit 23\n', { mode: 0o755 })
    const result = spawnSync(process.execPath, [path.join(root, 'web/scripts/run-s02-persisted-flow.cjs')], {
      cwd: root, encoding: 'utf8', timeout: 15000, env: { ...process.env, TIKU_S02_GO_BINARY: fake },
    })
    assert.ifError(result.error)
    assert.equal(result.status, 23)
    assert.match(result.stderr, /S02_COMPILE_FAILURE_FIXTURE/)
    assert.doesNotMatch(result.stdout, /TAP version|PaymentIconPersistedFlow/)
  } finally {
    assert.equal(path.dirname(path.resolve(temp)), path.resolve(os.tmpdir()))
    assert.ok(path.basename(temp).startsWith('tikuhelper-s02-runner-contract-'))
    fs.rmSync(temp, { recursive: true, force: true })
  }
})
